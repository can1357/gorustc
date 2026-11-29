package driver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/metadata"
	"cmd/compile/internal/rust/session"
)

func writeFakeMeta(t *testing.T, path string, h *metadata.Header) {
	if err := os.WriteFile(path, metadata.EncodeHeaderOnly(h), 0o666); err != nil {
		t.Fatal(err)
	}
}

func TestLoadGraphFromMetadataHeaders(t *testing.T) {
	dir := t.TempDir()
	so := sysrootOptions{libDir: "/lib", panic: session.PanicUnwind, threadLocal: true, backtrace: true}
	stamp := targetCfgStamp(so.threadLocal, so.backtrace)
	coreID := stableCrateID("core", false, []string{"gorustc-sysroot"})
	hdr := func(name string, id uint64, deps ...metadata.Dep) *metadata.Header {
		return &metadata.Header{Name: name, StableCrateID: id, BuildID: BuildID(), CfgStamp: stamp, Edition: base.Edition2021,
			Types: []session.CrateType{session.CrateRlib}, RootFileName: "src/lib.rs", ContentHash: [32]byte{byte(id)},
			Deps: append(deps, metadata.Dep{Name: "core", StableCrateID: coreID})}
	}
	dep := func(name string, id uint64) metadata.Dep {
		return metadata.Dep{Name: name, StableCrateID: id, Direct: true}
	}
	deps := filepath.Join(dir, "deps")
	os.MkdirAll(deps, 0o777)
	// c is only reachable through the -L index; an unrelated same-named
	// crate with another stable id lies next to it.
	writeFakeMeta(t, filepath.Join(deps, "libc_crate-3.rmeta"), hdr("c_crate", 3))
	writeFakeMeta(t, filepath.Join(deps, "libc_crate-33.rmeta"), hdr("c_crate", 33))
	aPath := filepath.Join(deps, "liba-1.rmeta")
	writeFakeMeta(t, aPath, hdr("a", 1, dep("c_crate", 3)))
	writeFakeMeta(t, filepath.Join(deps, "liba-1.rlib"), hdr("a", 1, dep("c_crate", 3)))
	bPath := filepath.Join(deps, "libb-2.rmeta")
	writeFakeMeta(t, bPath, hdr("b", 2, dep("c_crate", 3)))
	search := []SearchPath{{PathDependency, deps}}
	root := func() *session.Crate {
		return &session.Crate{Name: "app", Cfg: session.NewCfgSet(), Types: []session.CrateType{session.CrateBin}}
	}
	externs := []ExternFlag{{Name: "a", Path: aPath}, {Name: "a", Path: filepath.Join(deps, "liba-1.rlib")}, {Name: "bee", Path: bPath}}
	g, err := LoadGraph(root(), externs, search, so)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string][]*session.Crate{}
	for i, c := range g.Crates {
		byName[c.Name] = append(byName[c.Name], c)
		for _, x := range c.Externs {
			if int(x.Crate) >= i {
				t.Fatalf("%s depends on later crate %d", c.Name, x.Crate)
			}
		}
	}
	if len(byName["a"]) != 1 || len(byName["c_crate"]) != 1 || byName["c_crate"][0].StableID != 3 {
		t.Fatalf("graph crates: a=%d c=%v", len(byName["a"]), byName["c_crate"])
	}
	a := byName["a"][0]
	if a.Metadata != aPath || a.RootFileName != "src/lib.rs" || a.StableID != 1 || !a.Cfg.HasName("target_thread_local") {
		t.Errorf("crate from header: %+v", a)
	}
	ext := func(c *session.Crate, n string) session.Extern {
		for _, x := range c.Externs {
			if x.Name == n {
				return x
			}
		}
		t.Fatalf("%s has no extern %s: %+v", c.Name, n, c.Externs)
		return session.Extern{}
	}
	if g.Crates[ext(a, "c_crate").Crate] != byName["c_crate"][0] || g.Crates[ext(byName["b"][0], "c_crate").Crate] != byName["c_crate"][0] {
		t.Errorf("diamond through the -L index not unified")
	}
	if c := g.Crates[ext(a, "core").Crate]; !c.IsSysroot || c.Name != "core" {
		t.Errorf("sysroot dependency: %+v", c)
	}
	if g.Crates[ext(g.Crates[g.Root], "bee").Crate] != byName["b"][0] {
		t.Errorf("renamed extern")
	}

	// Two different builds of one crate identity.
	writeFakeMeta(t, filepath.Join(deps, "liba-1.rlib"), &metadata.Header{Name: "a", StableCrateID: 1, BuildID: BuildID(), CfgStamp: stamp, ContentHash: [32]byte{9}})
	if _, err := LoadGraph(root(), externs, search, so); err == nil || !strings.Contains(err.Error(), "two different builds of crate `a`") {
		t.Errorf("conflicting builds: %v", err)
	}
	// Stale: another compiler, another configuration.
	stale := hdr("s", 7)
	stale.BuildID[0] ^= 1
	writeFakeMeta(t, filepath.Join(deps, "libs-7.rmeta"), stale)
	if _, err := LoadGraph(root(), []ExternFlag{{Name: "s", Path: filepath.Join(deps, "libs-7.rmeta")}}, search, so); err == nil || !strings.Contains(err.Error(), "different gorustc or configuration") {
		t.Errorf("stale build id: %v", err)
	}
	other := so
	other.threadLocal = false
	if _, err := LoadGraph(root(), []ExternFlag{{Name: "b", Path: bPath}}, search, other); err == nil || !strings.Contains(err.Error(), "cargo clean -p b") {
		t.Errorf("stale cfg stamp: %v", err)
	}
	// Missing transitive dependency.
	writeFakeMeta(t, filepath.Join(deps, "libm-8.rmeta"), hdr("m", 8, dep("nowhere", 99)))
	if _, err := LoadGraph(root(), []ExternFlag{{Name: "m", Path: filepath.Join(deps, "libm-8.rmeta")}}, search, so); err == nil || !strings.Contains(err.Error(), "`m` depends on `nowhere`") {
		t.Errorf("missing dependency: %v", err)
	}
}
