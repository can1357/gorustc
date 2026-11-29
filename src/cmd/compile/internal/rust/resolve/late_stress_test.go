package resolve

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/middle"
)

// TestLateResolveSysroot late-resolves every owner of every crate of a std
// program (core, alloc, std and their dependencies) on all cores and
// reports the time per owner. Set GORUSTC_LATE_CRATES=core,alloc to limit
// the crates.
func TestLateResolveSysroot(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	tcx, _ := runEagerSource(t, "fn main() { println!(\"hi\"); }\n", "2021")
	only := map[string]bool{}
	if s := os.Getenv("GORUSTC_LATE_CRATES"); s != "" {
		for _, c := range strings.Split(s, ",") {
			only[c] = true
		}
	}
	var total time.Duration
	var totalOwners int
	for _, c := range tcx.Crates() {
		r := sessionResolver(tcx, c)
		if r == nil || r.AST == nil || (len(only) > 0 && !only[r.Crate.Name]) {
			continue
		}
		owners := allOwners(r)
		var failures atomic.Int32
		var mu sync.Mutex
		var msgs []string
		start := time.Now()
		parallelForTest(tcx, len(owners), func(tcx *middle.Ctxt, i int) {
			defer func() {
				if x := recover(); x != nil {
					ice, ok := x.(*base.ICE)
					if !ok {
						panic(x)
					}
					failures.Add(1)
					loc := ""
					if !ice.Span.IsDummy() {
						loc = " at " + tcx.Sess().Sources.Loc(ice.Span)
					}
					mu.Lock()
					msgs = append(msgs, fmt.Sprintf("%s: %s%s", tcx.DefPathDebugStr(owners[i]), ice.Msg, loc))
					mu.Unlock()
				}
			}()
			r.lateOwner(tcx, owners[i])
		})
		d := time.Since(start)
		total += d
		totalOwners += len(owners)
		t.Logf("%-24s %7d owners %10v  %6.2fµs/owner (wall, %d cores)", r.Crate.Name, len(owners), d.Round(time.Millisecond),
			float64(d.Microseconds())/float64(len(owners)), runtime.GOMAXPROCS(0))
		if failures.Load() > 0 {
			sort.Strings(msgs)
			n := len(msgs)
			if n > 30 {
				msgs = msgs[:30]
			}
			t.Errorf("%s: %d owners failed:\n%s", r.Crate.Name, n, strings.Join(msgs, "\n"))
		}
	}
	t.Logf("total: %d owners in %v", totalOwners, total.Round(time.Millisecond))
}

func parallelForTest(tcx *middle.Ctxt, n int, f func(tcx *middle.Ctxt, i int)) {
	var wg sync.WaitGroup
	var next atomic.Int64
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func(tcx *middle.Ctxt) {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				f(tcx, i)
			}
		}(tcx.Fork())
	}
	wg.Wait()
}

// TestLateImplIndexSysroot checks the header-only impl index of core, alloc
// and std against the traits of the impl headers lowered and collected
// (impl_trait_header).
func TestLateImplIndexSysroot(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	collect.Provide()
	tcx, _ := runEagerSource(t, "fn main() {}\n", "2021")
	for _, c := range tcx.Crates() {
		r := sessionResolver(tcx, c)
		if r == nil || r.AST == nil {
			continue
		}
		switch r.Crate.Name {
		case "core", "alloc", "std":
		default:
			continue
		}
		start := time.Now()
		idx := tcx.TraitImplsByTraitInCrate(c)
		d := time.Since(start)
		n := 0
		for tr, impls := range idx {
			for _, impl := range impls {
				n++
				func() {
					defer func() {
						if x := recover(); x != nil {
							t.Errorf("%s: impl_trait_header of %s: %v", r.Crate.Name, tcx.DefPathDebugStr(impl), x)
						}
					}()
					ref, ok := tcx.ImplTraitRef(impl)
					if !ok || ref.Def != tr {
						t.Errorf("%s: impl %s: index says %s, header says %v", r.Crate.Name, tcx.DefPathDebugStr(impl), tcx.DefPathDebugStr(tr), ref.Def)
					}
					// The second call is served from the cache.
					if cached, ok := r.ImplTraitDefId(tcx, impl); !ok || cached != tr {
						t.Errorf("%s: impl %s: cached trait %v, want %s", r.Crate.Name, tcx.DefPathDebugStr(impl), cached, tcx.DefPathDebugStr(tr))
					}
				}()
			}
		}
		if n != len(tcx.TraitImplsInCrate(c)) {
			t.Errorf("%s: index holds %d impls, crate has %d trait impls", r.Crate.Name, n, len(tcx.TraitImplsInCrate(c)))
		}
		t.Logf("%s: %d trait impls of %d traits indexed in %v", r.Crate.Name, n, len(idx), d.Round(time.Millisecond))
	}
}

// BenchmarkLateResolveCore late-resolves every owner of core on one
// goroutine, from fresh late-resolution tables each iteration (the eager
// phase runs once, outside the timer).
func BenchmarkLateResolveCore(b *testing.B) {
	tcx, _ := runEagerSource(b, "fn main() {}\n", "2021")
	var core *Resolver
	for _, c := range tcx.Crates() {
		if r := sessionResolver(tcx, c); r != nil && r.Crate.Name == "core" {
			core = r
		}
	}
	owners := allOwners(core)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		core.late.Store(newLateCrate(tcx, core))
		for _, d := range owners {
			core.lateOwner(tcx, d)
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(owners)), "ns/owner")
}

// TestLateLowerThroughput late-resolves and lowers every owner of a crate
// (core by default; GORUSTC_LATE_THROUGHPUT=name selects another), in
// parallel on GOMAXPROCS goroutines, as a library compile does before
// encoding the crate's HIR, and reports owners/s, CPU seconds and
// allocation. It only runs with GORUSTC_LATE_THROUGHPUT set.
func TestLateLowerThroughput(t *testing.T) {
	name := os.Getenv("GORUSTC_LATE_THROUGHPUT")
	if name == "" {
		t.Skip("set GORUSTC_LATE_THROUGHPUT=core (or another crate name) to run")
	}
	tcx, _ := runEagerSource(t, "fn main() {}\n", "2021")
	var r *Resolver
	for _, c := range tcx.Crates() {
		if x := sessionResolver(tcx, c); x != nil && x.Crate.Name == name {
			r = x
		}
	}
	if r == nil {
		t.Fatalf("crate %s not loaded", name)
	}
	owners := allOwners(r)
	for _, phase := range []struct {
		name string
		f    func(tcx *middle.Ctxt, d base.DefId)
	}{
		{"late resolution", func(tcx *middle.Ctxt, d base.DefId) { r.lateOwner(tcx, d) }},
		{"lowering (late results cached)", func(tcx *middle.Ctxt, d base.DefId) { middle.HirOwnerQuery.Get(tcx, d) }},
	} {
		runtime.GC()
		var ms0, ms1 runtime.MemStats
		runtime.ReadMemStats(&ms0)
		cpu0 := cpuSeconds()
		start := time.Now()
		parallelForTest(tcx, len(owners), func(tcx *middle.Ctxt, i int) { phase.f(tcx, owners[i]) })
		wall := time.Since(start)
		cpu := cpuSeconds() - cpu0
		runtime.ReadMemStats(&ms1)
		t.Logf("%s, %s: %d owners, wall %v, %.0f owners/s, CPU %.2f s (%.1f µs/owner), alloc %.0f MB, %d objects, GOMAXPROCS %d",
			name, phase.name, len(owners), wall.Round(time.Millisecond), float64(len(owners))/wall.Seconds(), cpu,
			cpu*1e6/float64(len(owners)), float64(ms1.TotalAlloc-ms0.TotalAlloc)/1e6, ms1.Mallocs-ms0.Mallocs, runtime.GOMAXPROCS(0))
	}
}

// cpuSeconds returns the CPU time (user + system) of the process.
func cpuSeconds() float64 {
	var ru syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return float64(ru.Utime.Sec+ru.Stime.Sec) + float64(ru.Utime.Usec+ru.Stime.Usec)/1e6
}

// TestForceLateResolutionClosesDefs checks that ForceLateResolution
// creates the synthetic consts of late resolution: after it, resolving
// every owner again creates no definition.
func TestForceLateResolutionClosesDefs(t *testing.T) {
	src := `
struct A<const N: usize>;
const K: usize = 3;
fn f() -> A<K> { A }
fn main() { let _ = f(); unsafe { let v = std::arch::x86_64::_mm_set1_epi32(1); let _ = std::arch::x86_64::_mm_shuffle_epi32(v, 3); } }
`
	tcx, r := runEagerSource(t, src, "2021")
	r.ForceLateResolution(tcx)
	n := tcx.NumDefs(r.Krate)
	if len(r.lateSynthetic) < 2 {
		t.Errorf("expected the const path argument and legacy const argument anon consts, got %d synthetic defs", len(r.lateSynthetic))
	}
	r.late.Store(newLateCrate(tcx, r))
	r.ForceLateResolution(tcx)
	if m := tcx.NumDefs(r.Krate); m != n {
		t.Errorf("re-resolving created %d definitions", m-n)
	}
}

// sessionResolver returns the in-memory resolver of any crate of the
// session (nil if the crate was not loaded).
func sessionResolver(tcx *middle.Ctxt, c base.CrateNum) *Resolver {
	if c == tcx.LocalCrate() {
		return ProgramOf(tcx).LoadedResolver(c)
	}
	return FrozenResolver(tcx, c)
}

// TestForceLateResolutionDeterministic force-resolves core in two sessions,
// on one and on all cores, and checks that the synthetic definitions late
// resolution creates get the same DefIndexes (metadata must be
// byte-identical across runs).
func TestForceLateResolutionDeterministic(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	run := func(procs int) map[syntheticKey]base.DefIndex {
		old := runtime.GOMAXPROCS(procs)
		defer runtime.GOMAXPROCS(old)
		tcx, _ := runEagerSource(t, "fn main() {}\n", "2021")
		var core *Resolver
		for _, c := range tcx.Crates() {
			if r := sessionResolver(tcx, c); r != nil && r.Crate.Name == "core" {
				core = r
			}
		}
		core.ForceLateResolution(tcx)
		out := map[syntheticKey]base.DefIndex{}
		for k, d := range core.lateSynthetic {
			out[k] = d.Index
		}
		return out
	}
	a, b := run(1), run(max(2, runtime.NumCPU()))
	if len(a) == 0 {
		t.Fatal("core has no synthetic definitions from late resolution")
	}
	if len(a) != len(b) {
		t.Fatalf("%d vs %d synthetic definitions", len(a), len(b))
	}
	for k, d := range a {
		if b[k] != d {
			t.Errorf("synthetic %v: DefIndex %d on one core, %d in parallel", k, d, b[k])
		}
	}
	t.Logf("%d synthetic definitions in core, identical DefIndexes", len(a))
}
