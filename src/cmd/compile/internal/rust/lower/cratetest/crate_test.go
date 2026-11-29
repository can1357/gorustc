package cratetest

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/syntax"
)

// sysrootSession runs the eager phase of a `#![no_std]` library crate with
// the sysroot (core, compiler_builtins, ...) and returns the context and
// the CrateNum of core.
func sysrootSession(t testing.TB) (*middle.Ctxt, base.CrateNum) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lib.rs"), []byte("#![no_std]\npub fn f() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sess, err := driver.NewSession([]string{"--edition=2021", "--crate-type", "lib", "-C", "panic=abort", "lib.rs"},
		os.Environ(), dir)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatalf("eager phase: %v", err)
	}
	for _, c := range sess.Graph.Crates {
		if c.Name == "core" {
			return tcx, c.Num
		}
	}
	t.Fatal("no core in the session")
	return nil, 0
}

// TestLowerCrateCore lowers every owner of core with one worker and with
// all workers in two sessions and checks that the results agree; it logs
// the time and allocation of late resolution and of lowering (owners/s).
// GORUSTC_LOWER_PROFILE=<prefix> writes CPU and allocation profiles of the
// sequential lowering to <prefix>.cpu and <prefix>.mem (allocations
// since <prefix>.mem0: use `go tool pprof -diff_base <prefix>.mem0`).
func TestLowerCrateCore(t *testing.T) {
	if os.Getenv("GORUSTC_LOWER_CRATE") == "" {
		t.Skip("set GORUSTC_LOWER_CRATE=1 (lowers all of core, ~10 CPU-s)")
	}
	dump := func(workers int) []string {
		tcx, core := sysrootSession(t)
		var ms0, ms1, ms2 runtime.MemStats
		runtime.ReadMemStats(&ms0)
		t0 := time.Now()
		items := tcx.HirCrateItems(core)
		ndefs := tcx.NumDefs(core) // hir_crate_items closes the def table
		r := resolve.LoweringResolver(tcx, core)
		for _, d := range items.Owners() {
			r.Owner(tcx, d) // late-resolves every owner (cached)
		}
		t1 := time.Now()
		runtime.ReadMemStats(&ms1)
		prof := os.Getenv("GORUSTC_LOWER_PROFILE")
		if prof != "" && workers == 1 {
			f, err := os.Create(prof + ".cpu")
			if err != nil {
				t.Fatal(err)
			}
			pprof.StartCPUProfile(f)
			runtime.GC()
			f0, err := os.Create(prof + ".mem0")
			if err != nil {
				t.Fatal(err)
			}
			pprof.Lookup("allocs").WriteTo(f0, 0)
			f0.Close()
		}
		owners, infos := lower.LowerCrate(tcx, core, workers)
		t2 := time.Now()
		if prof != "" && workers == 1 {
			pprof.StopCPUProfile()
			runtime.GC() // publish the allocation profile
			f, err := os.Create(prof + ".mem")
			if err != nil {
				t.Fatal(err)
			}
			pprof.Lookup("allocs").WriteTo(f, 0)
			f.Close()
		}
		runtime.ReadMemStats(&ms2)
		if n := tcx.NumDefs(core); n != ndefs {
			t.Errorf("late resolution and lowering created %d definitions after hir_crate_items", n-ndefs)
		}
		t.Logf("workers=%d: %d owners; late resolution %v (%.0f MB), lowering %v (%.0f MB, %.2f M objects, %.0f owners/s)",
			workers, len(owners), t1.Sub(t0), float64(ms1.TotalAlloc-ms0.TotalAlloc)/1e6, t2.Sub(t1),
			float64(ms2.TotalAlloc-ms1.TotalAlloc)/1e6, float64(ms2.Mallocs-ms1.Mallocs)/1e6,
			float64(len(owners))/t2.Sub(t1).Seconds())
		out := make([]string, len(infos))
		for i, info := range infos {
			out[i] = hir.PrintOwnerWith(info.Nodes, hir.PrintOptions{Ids: true})
		}
		return out
	}
	seq := dump(1)
	par := dump(0)
	if len(seq) != len(par) {
		t.Fatalf("owner counts differ: %d vs %d", len(seq), len(par))
	}
	for i := range seq {
		if seq[i] != par[i] {
			t.Fatalf("owner %d lowers differently with parallel workers:\n%s\n---\n%s", i, seq[i], par[i])
		}
	}
}

// TestHirAttrsMatchAst checks, for every definition of core with a HIR
// node, that the HIR attributes of the node (hir_attrs of
// local_def_id_to_hir_id) are the attributes the attrs query reads off the
// AST. Constructors are the exception: as in rustc (lower_variant_data's
// alias_attrs), a constructor's node carries the attributes of its struct
// or variant. Definitions without a HIR node are counted: nested use trees
// (rustc makes them owners of their own; here they live in their use item)
// and anon consts lowered as direct const paths.
func TestHirAttrsMatchAst(t *testing.T) {
	if os.Getenv("GORUSTC_LOWER_CRATE") == "" {
		t.Skip("set GORUSTC_LOWER_CRATE=1 (lowers all of core, ~10 CPU-s)")
	}
	tcx, core := sysrootSession(t)
	lower.LowerCrate(tcx, core, 0)
	noNode := map[base.DefKind]int{}
	for i := range tcx.NumDefs(core) {
		def := base.DefId{Krate: core, Index: base.DefIndex(i)}
		kind := tcx.DefData(def).Kind
		if kind == base.DefLifetimeParam || kind == base.DefCtor {
			continue // lifetimes are erased; constructors alias their parent
		}
		ast := tcx.Attrs(def)
		var got []*syntax.Attribute
		ok := func() (ok bool) {
			defer func() {
				if x := recover(); x != nil {
					ok = false
				}
			}()
			got = tcx.HirAttrs(tcx.LocalDefIdToHirId(def))
			return true
		}()
		if !ok {
			noNode[kind]++
			if len(ast) != 0 {
				t.Errorf("%s (%v): no HIR node, but %d attributes", tcx.DefPathDebugStr(def), kind, len(ast))
			}
			continue
		}
		if !slices.Equal(ast, got) {
			t.Errorf("%s (%v): HIR attributes differ: ast %d, hir %d", tcx.DefPathDebugStr(def), kind, len(ast), len(got))
		}
	}
	for k, n := range noNode {
		t.Logf("%v: %d definitions without a HIR node", k, n)
	}
}
