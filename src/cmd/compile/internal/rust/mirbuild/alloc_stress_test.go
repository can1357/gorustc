//go:build mirbuild_stress

package mirbuild_test

import (
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mirbuild"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
)

// TestMirBuildAllocs measures the bytes and objects MIR building alone
// allocates per body over every body of a sysroot crate: the THIR of
// every body is built first and the queries mirbuild consults are warmed
// by a first build, then a second, single-threaded build of every body
// is measured with runtime.MemStats (load-independent).
//
//	GORUSTC_MIRBUILD_ALLOCS=alloc go test -tags mirbuild_stress -run TestMirBuildAllocs -v cmd/compile/internal/rust/mirbuild
func TestMirBuildAllocs(t *testing.T) {
	crate := os.Getenv("GORUSTC_MIRBUILD_ALLOCS")
	if crate == "" {
		t.Skip("set GORUSTC_MIRBUILD_ALLOCS=<crate> to run")
	}
	pipeline.Install()
	dir := t.TempDir()
	src := filepath.Join(dir, "stress.rs")
	root := ""
	switch crate {
	case "core":
		root = "#![no_std]\n"
	case "alloc":
		root = "#![no_std]\nextern crate alloc;\n"
	}
	if err := os.WriteFile(src, []byte(root), 0o644); err != nil {
		t.Fatal(err)
	}
	sess, err := driver.NewSession([]string{"--edition", "2024", "--crate-type", "lib", "--crate-name", "stress", "-C", "panic=abort", src}, os.Environ(), dir)
	if err != nil {
		t.Fatal(err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatal(err)
	}
	var defs []base.DefId
	var bodies []middle.ThirBody
	for _, c := range sess.Graph.Crates {
		if c.Name != crate {
			continue
		}
		for _, d := range tcx.HirCrateItems(c.Num).BodyOwners {
			if tcx.DefKind(d) == base.DefCtor || tcx.DefKind(d) == base.DefAnonConst {
				continue
			}
			ok := func() (ok bool) {
				defer func() { ok = recover() == nil }()
				mirbuild.BuildMirFromThir(tcx, d, tcx.ThirBody(d))
				return true
			}()
			if ok {
				defs = append(defs, d)
				bodies = append(bodies, tcx.ThirBody(d))
			}
		}
	}
	if os.Getenv("GORUSTC_MIRBUILD_ALLOCS_PROFILE") != "" {
		runtime.MemProfileRate = 1
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	blocks, stmts, locals := 0, 0, 0
	for i, d := range defs {
		b := mirbuild.BuildMirFromThir(tcx, d, bodies[i])
		blocks += b.BasicBlocks.Len()
		for _, bb := range b.BasicBlocks.All() {
			stmts += len(bb.Statements)
		}
		locals += len(b.LocalDecls)
	}
	runtime.ReadMemStats(&after)
	if p := os.Getenv("GORUSTC_MIRBUILD_ALLOCS_PROFILE"); p != "" {
		runtime.GC()
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		pprof.Lookup("allocs").WriteTo(f, 0)
		f.Close()
		runtime.MemProfileRate = 512 * 1024
	}
	n := float64(len(defs))
	bytes := float64(after.TotalAlloc - before.TotalAlloc)
	objs := float64(after.Mallocs - before.Mallocs)
	t.Logf("%s: %d bodies, %d blocks, %d statements, %d locals: %.0f bytes/body, %.1f objects/body (total %.1f MB, %.0f objects)",
		crate, len(defs), blocks, stmts, locals, bytes/n, objs/n, bytes/1e6, objs)
}
