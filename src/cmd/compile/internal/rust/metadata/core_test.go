package metadata_test

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/metadata"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
)

var installOnce sync.Once

// sysrootSession runs the eager phase of a library crate with source src
// and the sysroot, then closes and lowers the def table of every loaded
// sysroot crate (what a library compile does before encoding). It returns
// the context and the loaded upstream crates in dependency order.
func sysrootSession(t testing.TB, src string) (*middle.Ctxt, []base.CrateNum) {
	t.Helper()
	installOnce.Do(pipeline.Install)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lib.rs"), []byte(src), 0o644); err != nil {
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
	var crates []base.CrateNum
	for _, k := range sess.Graph.Crates {
		if k.Num == sess.Graph.Root || !tcx.CrateLoaded(k.Num) {
			continue
		}
		resolve.ForCrate(tcx, k.Num).ForceLateResolution(tcx)
		collect.ForceCrateDefs(tcx, k.Num)
		lower.LowerCrate(tcx, k.Num, runtime.GOMAXPROCS(0))
		crates = append(crates, k.Num)
	}
	return tcx, crates
}

// encodeAll encodes crates in dependency order.
func encodeAll(t testing.TB, tcx *middle.Ctxt, crates []base.CrateNum) [][]byte {
	t.Helper()
	out := make([][]byte, len(crates))
	for i, c := range crates {
		t0 := time.Now()
		b, err := metadata.Encode(tcx, c)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%-20s encode %v, %d bytes", tcx.CrateName(c), time.Since(t0), len(b))
		out[i] = b
	}
	return out
}

// TestSysroot encodes every crate a std library crate loads, loads them
// into a fresh context and compares every table, every owner and the
// extern providers with the in-memory state. GORUSTC_METADATA_NOSTD=1
// limits it to a #![no_std] crate (core and compiler_builtins).
func TestSysroot(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the eager phase of the sysroot and lowers every owner")
	}
	src := "pub fn f() {}\n"
	if os.Getenv("GORUSTC_METADATA_NOSTD") != "" {
		src = "#![no_std]\n" + src
	}
	tcx, crates := sysrootSession(t, src)
	bs := encodeAll(t, tcx, crates)
	tcx2 := middle.New(tcx.Sess())
	loaded := make([]*metadata.Crate, len(crates))
	for i, c := range crates {
		cr, err := metadata.Load(tcx2, c, bs[i])
		if err != nil {
			t.Fatal(err)
		}
		loaded[i] = cr
	}
	metadata.Register(tcx2)
	for i, c := range crates {
		cr := loaded[i]
		metadata.CheckLoaded(t, tcx, c, cr)
		metadata.CheckOwners(t, tcx, c, cr)
		metadata.CheckProviders(t, tcx, tcx2, c)
		var ms0, ms1 runtime.MemStats
		owners := cr.OwnerDefs()
		runtime.GC()
		runtime.ReadMemStats(&ms0)
		t0 := time.Now()
		for _, o := range owners {
			cr.Owner(o)
		}
		d := time.Since(t0)
		runtime.ReadMemStats(&ms1)
		if n := len(owners); n > 0 {
			t.Logf("%-20s %6d owners, decode %.1f µs/owner, %.1f allocs/owner, %.0f B/owner allocated",
				tcx.CrateName(c), n, float64(d.Microseconds())/float64(n),
				float64(ms1.Mallocs-ms0.Mallocs)/float64(n), float64(ms1.TotalAlloc-ms0.TotalAlloc)/float64(n))
		}
		for _, s := range metadata.SectionSizes(bs[i]) {
			if s.Size > 64<<10 {
				t.Logf("    %-16s %9d", s.Name, s.Size)
			}
		}
	}
}

// TestDeterministic encodes core from two sessions at different
// GOMAXPROCS: the bytes must be identical.
func TestDeterministic(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the eager phase of the sysroot twice")
	}
	src := "#![no_std]\npub fn f() {}\n"
	tcx, crates := sysrootSession(t, src)
	b := encodeAll(t, tcx, crates)
	procs := runtime.GOMAXPROCS(2)
	defer runtime.GOMAXPROCS(procs)
	tcxB, cratesB := sysrootSession(t, src)
	b2 := encodeAll(t, tcxB, cratesB)
	for i := range b {
		if !bytes.Equal(b[i], b2[i]) {
			t.Errorf("%s differs between sessions (GOMAXPROCS %d vs 2): %v", tcx.CrateName(crates[i]), procs, metadata.DiffSections(b[i], b2[i]))
			if o, off, ok := metadata.FirstOwnerDiff(b[i], b2[i]); ok {
				t.Errorf("first OWNERS difference: %s byte %d", tcx.DefPathDebugStr(base.DefId{Krate: crates[i], Index: o}), off)
			}
		}
	}
}
