//go:build typeck_stress

package typeck_test

import (
	"os"
	"runtime"
	"runtime/debug"
	"runtime/pprof"
	"strings"
	"syscall"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/typeck"
)

// TestTypeckCrateBench measures the per-body cost of type checking the
// bodies selected like TestTypeckCrateStress, on one goroutine, after
// forcing the HIR and signature queries the bodies read (so lowering and
// collect are not attributed to typeck):
//
//	GORUSTC_TYPECK_STRESS=core go test -tags typeck_stress -run TestTypeckCrateBench -v cmd/compile/internal/rust/typeck
//
// It reports CPU time, allocated bytes and allocated objects per body;
// GORUSTC_TYPECK_BENCH_CPUPROFILE / GORUSTC_TYPECK_BENCH_MEMPROFILE write
// pprof profiles of the measured phase (the memory profile samples every
// 512 bytes). GORUSTC_TYPECK_BENCH_WARMONLY=1 skips the measured loop: the
// difference of two `perf stat -e instructions:u` runs with and without it
// is the instruction count of type checking the bodies.
func TestTypeckCrateBench(t *testing.T) {
	tcx, defs, crate := loadStressBodies(t)
	ok := make([]base.DefId, 0, len(defs))
	for _, d := range defs {
		if warmBody(tcx, d) {
			ok = append(ok, d)
		}
	}
	if os.Getenv("GORUSTC_TYPECK_BENCH_WARMONLY") != "" {
		// Baseline for whole-process counters (perf stat): everything
		// but the measured loop.
		ok = ok[:0]
	}
	if mp := os.Getenv("GORUSTC_TYPECK_BENCH_MEMPROFILE"); mp != "" {
		runtime.MemProfileRate = 512
		defer func() {
			runtime.GC()
			f, err := os.Create(mp)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			pprof.Lookup("allocs").WriteTo(f, 0)
		}()
	}
	if cp := os.Getenv("GORUSTC_TYPECK_BENCH_CPUPROFILE"); cp != "" {
		f, err := os.Create(cp)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		pprof.StartCPUProfile(f)
		defer pprof.StopCPUProfile()
	}
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	cpu0 := cpuTime()
	wall0 := time.Now()
	failed := 0
	for _, d := range ok {
		d := d
		func() {
			defer func() {
				if r := recover(); r != nil {
					if failed < 3 {
						t.Logf("failure in %s: %v\n%s", typeck.SafeDefPathStrForTest(tcx, d), r, debug.Stack())
					}
					failed++
				}
			}()
			tcx.Typeck(d)
		}()
	}
	wall := time.Since(wall0)
	cpu := cpuTime() - cpu0
	runtime.ReadMemStats(&m1)
	n := float64(len(ok))
	t.Logf("%s: %d bodies (%d failed), %.3f ms CPU/body, %.3f ms wall/body, %.0f bytes/body, %.0f objects/body (GC CPU fraction %.2f)",
		crate, len(ok), failed, float64(cpu.Microseconds())/n/1000, float64(wall.Microseconds())/n/1000,
		float64(m1.TotalAlloc-m0.TotalAlloc)/n, float64(m1.Mallocs-m0.Mallocs)/n, m1.GCCPUFraction)
}

// warmBody forces the HIR and signature queries of a body owner; false if
// one of them fails (the body is then left out).
func warmBody(tcx *middle.Ctxt, d base.DefId) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	w := os.Getenv("GORUSTC_TYPECK_BENCH_WARM")
	has := func(s string) bool { return w == "" || strings.Contains(w, s) }
	if has("hir") {
		tcx.HirBodyOwnedBy(d)
	}
	if has("typeof") {
		tcx.TypeOf(d)
	}
	if has("paramenv") {
		tcx.ParamEnv(d)
	}
	if has("fnsig") {
		switch tcx.DefKind(d) {
		case base.DefFn, base.DefAssocFn:
			tcx.FnSig(d)
		}
	}
	return true
}

// cpuTime is the process's user+system CPU time.
func cpuTime() time.Duration {
	var ru syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
