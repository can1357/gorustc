// The allocation measurement links the whole pipeline; it is behind a build
// tag so that this package's unit tests do not depend on every other stage
// building.

//go:build thirbuild_alloc

package thirbuild_test

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
)

// TestThirAllocs reports the heap allocations (objects and bytes, exact
// counts from runtime.MemStats, independent of load) of building the THIR
// and the region scope tree of every body of a crate, after type
// checking:
//
//	GORUSTC_THIR_ALLOC_SRC=$ROOT/bench/cases/hello.rs GOMAXPROCS=8 go test -p 4 -count=1 -tags thirbuild_alloc -run TestThirAllocs -v cmd/compile/internal/rust/thirbuild
//
// GORUSTC_THIR_ALLOC_SRC is the root source file (edition 2024 binary);
// GORUSTC_THIR_ALLOC_CRATE names the measured crate (default: the root);
// GORUSTC_THIR_ALLOC_PROFILE writes an exact (MemProfileRate 1) pprof
// allocation profile of the measured section.
func TestThirAllocs(t *testing.T) {
	src := os.Getenv("GORUSTC_THIR_ALLOC_SRC")
	if src == "" {
		t.Skip("set GORUSTC_THIR_ALLOC_SRC=<file.rs> to run")
	}
	src, _ = filepath.Abs(src)
	pipeline.Install()
	dir := t.TempDir()
	args := []string{"--edition", "2024", "--crate-type", "bin", "--crate-name", "measured", "-C", "panic=abort", src}
	sess, err := driver.NewSession(args, os.Environ(), dir)
	if err != nil {
		t.Fatal(err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatal(err)
	}
	krate := sess.Graph.Root
	if name := os.Getenv("GORUSTC_THIR_ALLOC_CRATE"); name != "" {
		found := false
		for _, c := range sess.Graph.Crates {
			if c.Name == name {
				krate, found = c.Num, true
			}
		}
		if !found {
			t.Fatalf("crate %s not loaded", name)
		}
	}
	var defs []base.DefId
	for _, d := range tcx.HirCrateItems(krate).BodyOwners {
		if tcx.HasTypeckResults(d) {
			defs = append(defs, d)
		}
	}
	// Type check first (not measured); bodies whose type check fails are
	// skipped.
	ok := defs[:0]
	for _, d := range defs {
		if func() (good bool) {
			defer func() {
				if recover() != nil {
					good = false
				}
			}()
			tcx.Typeck(d)
			return true
		}() {
			ok = append(ok, d)
		}
	}
	defs = ok
	profile := os.Getenv("GORUSTC_THIR_ALLOC_PROFILE")
	if profile != "" {
		runtime.MemProfileRate = 1
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	failed := 0
	for _, d := range defs {
		func() {
			defer func() {
				if recover() != nil {
					failed++
				}
			}()
			// What MIR building gets: the THIR with its scope tree (older
			// trees: the memoized region_scope_tree query, separately).
			if tcx.ThirBody(d).ScopeTree == nil {
				tcx.RegionScopeTree(d)
			}
		}()
	}
	runtime.ReadMemStats(&after)
	if profile != "" {
		runtime.GC()
		f, err := os.Create(profile)
		if err != nil {
			t.Fatal(err)
		}
		if err := pprof.Lookup("allocs").WriteTo(f, 0); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	n := uint64(len(defs) - failed)
	if n == 0 {
		t.Fatal("no body built")
	}
	objs, bytes := after.Mallocs-before.Mallocs, after.TotalAlloc-before.TotalAlloc
	t.Logf("crate %s: %d bodies (%d failed): %d objects, %d bytes; per body %d objects, %d bytes",
		tcx.CrateName(krate), n, failed, objs, bytes, objs/n, bytes/n)
}
