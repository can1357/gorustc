package driver

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
)

func sampleManifest() *Manifest {
	return &Manifest{
		Name:         "foo",
		RootFile:     "/src/foo/src/lib.rs",
		RootFileName: "src/lib.rs",
		Edition:      base.Edition2021,
		Types:        []session.CrateType{session.CrateRlib, session.CrateDylib},
		Cfgs: []session.Cfg{
			{Name: "feature", Value: "std", HasValue: true},
			{Name: "foo_cfg"},
			{Name: "empty", Value: "", HasValue: true},
		},
		Externs: []ManifestExtern{
			{Name: "bar", Path: "/t/libbar-1.rmeta"},
			{Name: "baz_renamed", Path: "/t/libbaz-2.rlib", NoPrelude: true, Private: true},
			{Name: "lookup"},
		},
		SearchPaths: []SearchPath{{PathDependency, "/t/deps"}, {PathNative, "/t/out"}},
		NativeLibs: []session.NativeLib{
			{Kind: "static", Name: "z", Path: "/t/out/libz.a", WholeArchive: true},
			{Kind: "dylib", Name: "ssl", NoAsNeeded: true, Verbatim: true},
			{Kind: "static", Name: "nb", NoBundle: true},
		},
		Env:             []string{"CARGO_PKG_NAME=foo", "OUT_DIR=/t/out", "EMPTY=", "MULTI=a=b\nc"},
		WorkDir:         "/src/foo",
		StableID:        0xdeadbeefcafef00d,
		OptLevel:        2,
		OptSize:         2,
		DebugAssertions: true,
		OverflowChecks:  true,
		UBChecks:        true,
		ContractChecks:  true,
		Panic:           session.PanicUnwind,
		Remap:           []session.RemapPrefix{{From: "/src", To: "."}},
		RemapScope:      "all",
	}
}

func TestManifestRoundTrip(t *testing.T) {
	m := sampleManifest()
	data := m.Encode()
	got, err := DecodeManifest(data)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, m) {
		t.Errorf("round trip:\n got %+v\nwant %+v", got, m)
	}
	// Truncation anywhere is detected.
	for i := len(manifestMagic); i < len(data); i += 7 {
		if _, err := DecodeManifest(data[:i]); err == nil {
			t.Fatalf("truncated manifest (%d of %d bytes) accepted", i, len(data))
		}
	}
	// Another format version is rejected with a rebuild request.
	bad := append([]byte(manifestMagic), 99)
	if _, err := DecodeManifest(bad); err == nil || !strings.Contains(err.Error(), "rebuild") {
		t.Errorf("version mismatch: %v", err)
	}
	if _, err := DecodeManifest([]byte("\x7fELF....")); err == nil {
		t.Errorf("ELF accepted as manifest")
	}
}

// graphFixture writes manifests for a diamond:
//
//	root -> a, b (renamed to "bee"), d (noprelude), proc_macro (sysroot)
//	a -> c_crate, pm;  b -> c_crate
//
// a is named by both its .rlib and its .rmeta; b's manifest has no path for
// c_crate, which is then found by name through -L dependency=; pm is a host
// proc-macro .so with a sidecar manifest.
func graphFixture(t *testing.T) (dir string, externs []ExternFlag, paths []SearchPath) {
	dir = t.TempDir()
	deps := filepath.Join(dir, "deps")
	os.MkdirAll(deps, 0o777)
	write := func(file string, m *Manifest) string {
		p := filepath.Join(deps, file)
		if err := os.WriteFile(p, m.Encode(), 0o666); err != nil {
			t.Fatal(err)
		}
		return p
	}
	mk := func(name string, id uint64) *Manifest {
		return &Manifest{Name: name, RootFile: filepath.Join(dir, name, "lib.rs"), Edition: base.Edition2021,
			Types: []session.CrateType{session.CrateRlib}, StableID: id, TargetCfgStamp: targetCfgStamp(false, false),
			SearchPaths: []SearchPath{{PathDependency, deps}}, Env: []string{"CARGO_PKG_NAME=" + name}}
	}
	cPath := write("libc_crate-3.rmeta", mk("c_crate", 3))
	write("libc_crate-3.rlib", mk("c_crate", 3))
	so := filepath.Join(deps, "libpm-77.so")
	os.WriteFile(so, []byte("\x7fELF fake shared object"), 0o666)
	pm := mk("pm", 7)
	pm.Types = []session.CrateType{session.CrateProcMacro}
	pm.Edition = base.Edition2018
	os.WriteFile(procMacroSidecarPath(so), pm.Encode(), 0o666)
	aM := mk("a", 1)
	aM.Externs = []ManifestExtern{{Name: "c_crate", Path: cPath}, {Name: "pm", Path: so}}
	aM.NativeLibs = []session.NativeLib{{Kind: "static", Name: "a_native", Path: "/x/liba_native.a"}, {Name: "m"}}
	aM.SearchPaths = append(aM.SearchPaths, SearchPath{PathNative, "/x"})
	aR := write("liba-1.rlib", aM)
	aMeta := write("liba-1.rmeta", aM)
	bM := mk("b", 2)
	bM.Externs = []ManifestExtern{{Name: "c_crate"}}
	bM.NativeLibs = []session.NativeLib{{Kind: "dylib", Name: "m"}, {Kind: "dylib", Name: "ssl"}}
	bP := write("libb-2.rmeta", bM)
	dP := write("libd-4.rlib", mk("d", 4))
	for _, f := range []string{"a", "b", "c_crate", "d", "pm"} {
		os.MkdirAll(filepath.Join(dir, f), 0o777)
		os.WriteFile(filepath.Join(dir, f, "lib.rs"), nil, 0o666)
	}
	externs = []ExternFlag{
		{Name: "a", Path: aR},
		{Name: "a", Path: aMeta},
		{Name: "bee", Path: bP},
		{Name: "d", Path: dP, NoPrelude: true},
		{Name: "proc_macro"},
	}
	return dir, externs, []SearchPath{{PathDependency, deps}}
}

func TestLoadGraph(t *testing.T) {
	dir, externs, paths := graphFixture(t)
	root := &session.Crate{Name: "app", RootFile: filepath.Join(dir, "main.rs"), Cfg: session.NewCfgSet(),
		Types: []session.CrateType{session.CrateBin}, NativeLibs: []session.NativeLib{{Kind: "dylib", Name: "rootlib"}}}
	g, err := LoadGraph(root, externs, paths, sysrootOptions{libDir: "/lib", optLevel: 3, panic: session.PanicAbort})
	if err != nil {
		t.Fatal(err)
	}
	nsys := len(buildSysroot(sysrootOptions{libDir: "/lib"}))
	if nsys != 18 {
		t.Errorf("%d sysroot crates without backtrace and with panic=abort, want 18", nsys)
	}
	byName := map[string]*session.Crate{}
	for i, c := range g.Crates {
		if int(c.Num) != i {
			t.Fatalf("crate %s has num %d at %d", c.Name, c.Num, i)
		}
		if _, dup := byName[c.Name]; dup {
			t.Fatalf("crate %s loaded twice", c.Name)
		}
		byName[c.Name] = c
		if (i < nsys) != c.IsSysroot {
			t.Errorf("crate %d %s: IsSysroot=%v", i, c.Name, c.IsSysroot)
		}
		for _, x := range c.Externs {
			if int(x.Crate) >= i {
				t.Errorf("%s depends on later crate %d", c.Name, x.Crate)
			}
		}
	}
	if len(g.Crates) != nsys+6 {
		t.Errorf("%d crates, want %d", len(g.Crates), nsys+6)
	}
	if g.Root != base.CrateNum(len(g.Crates)-1) || g.Crates[g.Root] != root {
		t.Errorf("root is %d", g.Root)
	}
	ext := func(c *session.Crate) map[string]session.Extern {
		m := map[string]session.Extern{}
		for _, x := range c.Externs {
			m[x.Name] = x
		}
		return m
	}
	rootExt := ext(root)
	if rootExt["a"].Crate != byName["a"].Num || rootExt["bee"].Crate != byName["b"].Num {
		t.Errorf("root externs %+v", root.Externs)
	}
	if !rootExt["d"].NoPrelude || rootExt["a"].NoPrelude {
		t.Errorf("noprelude flags %+v", root.Externs)
	}
	if x := rootExt["proc_macro"]; x.Crate != byName["proc_macro"].Num || x.Implicit || !byName["proc_macro"].IsSysroot {
		t.Errorf("--extern proc_macro without path: %+v", x)
	}
	for _, n := range []string{"core", "std", "alloc", "test", "libc", "hashbrown", "compiler_builtins"} {
		x := rootExt[n]
		if !x.Implicit || !x.NoPrelude || g.Crates[x.Crate].Name != n || !g.Crates[x.Crate].IsSysroot {
			t.Errorf("implicit extern %s: %+v", n, x)
		}
	}
	// Diamond: a and b share one c_crate.
	if ext(byName["a"])["c_crate"].Crate != ext(byName["b"])["c_crate"].Crate {
		t.Errorf("diamond dependency loaded twice")
	}
	pm := byName["pm"]
	if !pm.IsProcMacro() || pm.ProcMacroDylib == "" || pm.Edition != base.Edition2018 || pm.RootFile != filepath.Join(dir, "pm", "lib.rs") {
		t.Errorf("proc macro crate %+v", pm)
	}
	if len(pm.Externs) != 0 {
		t.Errorf("host proc macro has target externs %+v", pm.Externs)
	}
	if !pm.Cfg.HasName("proc_macro") {
		t.Errorf("proc macro lacks cfg(proc_macro)")
	}
	a := byName["a"]
	if a.Env["CARGO_PKG_NAME"] != "a" || !a.Cfg.HasKeyValue("target_os", "linux") || a.Cfg.HasName("target_feature") {
		t.Errorf("crate a env/cfg: %v %v", a.Env, a.Cfg.Atoms())
	}

	libs, err := graphNativeLibs(g)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, l := range libs {
		names = append(names, l.Kind+":"+l.Name)
	}
	// Root first, then dependents before dependencies; repeated dylibs once.
	want := []string{"dylib:rootlib", "dylib:m", "dylib:ssl", "static:a_native", ":m", ":gcc_s", ":util", ":rt", ":pthread", ":dl", ":c"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("native libs\n got %v\nwant %v", names, want)
	}
	if ls := graphLinkSearch(g); !reflect.DeepEqual(ls, []string{"/x"}) {
		t.Errorf("link search %v", ls)
	}
}

func TestLoadGraphErrors(t *testing.T) {
	dir, externs, paths := graphFixture(t)
	root := &session.Crate{Name: "app", Cfg: session.NewCfgSet(), Types: []session.CrateType{session.CrateBin}}
	so := sysrootOptions{libDir: "/lib"}
	if _, err := LoadGraph(root, []ExternFlag{{Name: "missing", Path: filepath.Join(dir, "nope.rlib")}}, paths, so); err == nil {
		t.Errorf("missing extern accepted")
	}
	if _, err := LoadGraph(root, []ExternFlag{{Name: "nothere"}}, paths, so); err == nil {
		t.Errorf("unresolvable extern accepted")
	}
	if _, err := LoadGraph(root, []ExternFlag{{Name: "a", Path: externs[0].Path}, {Name: "a", Path: externs[2].Path}}, paths, so); err == nil {
		t.Errorf("one extern name for two crates accepted")
	}
	// Two different builds of c_crate in the search path make a path-less
	// extern ambiguous.
	other := &Manifest{Name: "c_crate", RootFile: filepath.Join(dir, "c_crate", "lib.rs"), StableID: 33}
	os.WriteFile(filepath.Join(paths[0].Dir, "libc_crate-33.rlib"), other.Encode(), 0o666)
	if _, err := LoadGraph(root, []ExternFlag{{Name: "c_crate"}}, paths, so); err == nil || !strings.Contains(err.Error(), "multiple candidates") {
		t.Errorf("ambiguous extern: %v", err)
	}
	// A crate built from the sysroot sources through cargo (-Zbuild-std).
	std := &Manifest{Name: "std", RootFile: "/lib/std/src/lib.rs", StableID: 9}
	p := filepath.Join(dir, "libstd-9.rlib")
	os.WriteFile(p, std.Encode(), 0o666)
	if _, err := LoadGraph(root, []ExternFlag{{Name: "std", Path: p}}, paths, so); err == nil || !strings.Contains(err.Error(), "build-std") {
		t.Errorf("build-std crate: %v", err)
	}
}

func TestSysrootTable(t *testing.T) {
	for _, bt := range []bool{false, true} {
		crates := buildSysroot(sysrootOptions{libDir: "/L", optLevel: 3, backtrace: bt})
		byName := map[string]*session.Crate{}
		for _, c := range crates {
			byName[c.Name] = c
		}
		std := byName["std"]
		if std.RootFile != "/L/std/src/lib.rs" || std.Edition != base.Edition2024 || std.Env["STD_ENV_ARCH"] != "x86_64" {
			t.Errorf("std: %+v", std)
		}
		v := "/rustc/" + rustcCommit + "/library"
		if got := std.FileNameAt("/L/std/src/io/stdio.rs", session.RemapMacro); got != v+"/std/src/io/stdio.rs" {
			t.Errorf("std file name %s", got)
		}
		if got := std.ImportedFileName("/L/std/src/io/stdio.rs", std.DisplayPath("/L/std/src/io/stdio.rs"), session.RemapMacro); got != "/L/std/src/io/stdio.rs" {
			t.Errorf("std imported file name %s", got)
		}
		hb := byName["hashbrown"]
		if got := hb.FileNameAt("/L/vendor/hashbrown-0.17.1/src/raw.rs", session.RemapMacro); got != "/cargo/registry/25cdd57fae9f0462/hashbrown-0.17.1/src/raw.rs" {
			t.Errorf("hashbrown file name %s", got)
		}
		if got := hb.ImportedFileName("/L/vendor/hashbrown-0.17.1/src/raw.rs", "/L/vendor/hashbrown-0.17.1/src/raw.rs", session.RemapMacro); got != "/cargo/registry/25cdd57fae9f0462/hashbrown-0.17.1/src/raw.rs" {
			t.Errorf("hashbrown imported file name %s", got)
		}
		if got := byName["compiler_builtins"].FileNameAt("/L/compiler-builtins/compiler-builtins/src/lib.rs", session.RemapDiagnostics); got != v+"/compiler-builtins/compiler-builtins/src/lib.rs" {
			t.Errorf("compiler_builtins file name %s", got)
		}
		if !std.Cfg.HasName("backtrace_in_libstd") || !std.Cfg.HasKeyValue("feature", "panic-unwind") {
			t.Errorf("std cfgs %v", std.Cfg.Atoms())
		}
		if std.Cfg.HasKeyValue("feature", "backtrace") != bt || (byName["gimli"] != nil) != bt {
			t.Errorf("backtrace=%v: std feature %v, gimli present %v", bt, std.Cfg.HasKeyValue("feature", "backtrace"), byName["gimli"] != nil)
		}
		for _, panic := range []session.PanicStrategy{session.PanicAbort, session.PanicUnwind} {
			names := map[string]bool{}
			var stdC *session.Crate
			for _, c := range buildSysroot(sysrootOptions{libDir: "/L", backtrace: bt, panic: panic}) {
				names[c.Name] = true
				if c.Name == "std" {
					stdC = c
				}
			}
			if names["panic_unwind"] != (panic == session.PanicUnwind) || !names["panic_abort"] || !stdC.Cfg.HasKeyValue("feature", "panic-unwind") {
				t.Errorf("panic=%v: panic_unwind present %v, std cfg %v", panic, names["panic_unwind"], stdC.Cfg.Atoms())
			}
			want := 18
			if bt {
				want += 6
			}
			if panic == session.PanicUnwind {
				want++
			}
			if len(names) != want {
				t.Errorf("backtrace=%v panic=%v: %d sysroot crates, want %d", bt, panic, len(names), want)
			}
		}
		for _, c := range buildSysroot(sysrootOptions{libDir: "/L", backtrace: bt, panic: session.PanicAbort}) {
			if want := c.Name != "panic_abort"; c.Cfg.HasKeyValue("panic", "unwind") != want {
				t.Errorf("final panic=abort: sysroot crate %s has panic=unwind %v, want %v", c.Name, !want, want)
			}
		}
		if std.MirOptions != nil {
			t.Errorf("std has per-crate MIR options %+v", std.MirOptions)
		}
		if !byName["panic_abort"].Cfg.HasKeyValue("panic", "abort") {
			t.Errorf("panic_abort must be compiled with panic=abort")
		}
		cfgIf := byName["cfg_if"]
		if len(cfgIf.Externs) != 1 || cfgIf.Externs[0].Name != "core" || crates[cfgIf.Externs[0].Crate].Name != "rustc_std_workspace_core" {
			t.Errorf("cfg_if must see rustc-std-workspace-core as `core`: %+v", cfgIf.Externs)
		}
		cb := byName["compiler_builtins"]
		if !cb.Cfg.HasName("optimizations_enabled") || cb.Cfg.HasName("f16_enabled") || !cb.Cfg.HasName("mem_unaligned") {
			t.Errorf("compiler_builtins cfgs %v", cb.Cfg.Atoms())
		}
		for _, c := range crates {
			if c.DebugAssertions || c.OverflowChecks || c.Cfg.HasName("debug_assertions") {
				t.Errorf("%s compiled with debug assertions", c.Name)
			}
		}
	}
	// The table's files exist in the pinned toolchain when it is installed.
	lib := libraryDir(toolchainDir())
	if _, err := os.Stat(lib); err != nil {
		t.Skipf("toolchain sources not installed: %v", err)
	}
	for _, c := range buildSysroot(sysrootOptions{libDir: lib, backtrace: true}) {
		if _, err := os.Stat(c.RootFile); err != nil {
			t.Errorf("sysroot crate %s: %v", c.Name, err)
		}
	}
}

func TestDisplayPath(t *testing.T) {
	rel := &session.Crate{RootFile: "/wd/src/lib.rs", RootFileName: "src/lib.rs", WorkDir: "/wd"}
	abs := &session.Crate{RootFile: "/wd/src/lib.rs", RootFileName: "/wd/src/lib.rs", WorkDir: "/wd"}
	bare := &session.Crate{RootFile: "/wd/t.rs", RootFileName: "t.rs", WorkDir: "/wd"}
	for _, c := range []struct {
		c        *session.Crate
		in, want string
	}{
		{rel, "/wd/src/lib.rs", "src/lib.rs"},
		{rel, "/wd/src/a/b.rs", "src/a/b.rs"},
		{rel, "/wd/other/x.rs", "/wd/other/x.rs"},
		{rel, "/elsewhere/gen.rs", "/elsewhere/gen.rs"},
		{abs, "/wd/src/a.rs", "/wd/src/a.rs"},
		{bare, "/wd/t.rs", "t.rs"},
		{bare, "/wd/m/n.rs", "m/n.rs"},
	} {
		if got := c.c.DisplayPath(c.in); got != c.want {
			t.Errorf("DisplayPath(%s) with root %q = %s, want %s", c.in, c.c.RootFileName, got, c.want)
		}
	}
}

func TestFileNameRemap(t *testing.T) {
	// cargo with trim-paths=all for a workspace member and a registry crate.
	member := &session.Crate{RootFile: "/work/pi/crates/diff/src/lib.rs", RootFileName: "crates/diff/src/lib.rs", WorkDir: "/work/pi",
		RemapPathScope: "all", RemapPathPrefix: []session.RemapPrefix{{From: "/home/r", To: "/cargo/registry/x"}, {From: "/work/pi", To: "."}}}
	if got := member.FileNameAt("/work/pi/crates/diff/src/a/b.rs", session.RemapMacro); got != "crates/diff/src/a/b.rs" {
		t.Errorf("member: %s", got)
	}
	reg := &session.Crate{RootFile: "/home/r/xutf-2.4.0/src/lib.rs", RootFileName: "/home/r/xutf-2.4.0/src/lib.rs", WorkDir: "/home/r/xutf-2.4.0",
		RemapPathScope: "all", RemapPathPrefix: member.RemapPathPrefix}
	if got := reg.FileNameAt("/home/r/xutf-2.4.0/src/lib.rs", session.RemapMacro); got != "/cargo/registry/x/xutf-2.4.0/src/lib.rs" {
		t.Errorf("registry: %s", got)
	}
	// Scope: only diagnostics remapped, file!() keeps the local name.
	reg.RemapPathScope = "diagnostics"
	if got := reg.FileNameAt("/home/r/xutf-2.4.0/src/lib.rs", session.RemapMacro); got != "/home/r/xutf-2.4.0/src/lib.rs" {
		t.Errorf("macro scope not covered: %s", got)
	}
	if got := reg.FileName("/home/r/xutf-2.4.0/src/lib.rs", session.RemapDiagnostics); got != "/cargo/registry/x/xutf-2.4.0/src/lib.rs" {
		t.Errorf("diagnostics scope: %s", got)
	}
	for _, c := range []struct {
		from, to, in, want string
	}{
		{"/a/b", "/x", "/a/b", "/x"},
		{"/a/b", "/x", "/a/bc/d", "/a/bc/d"},
		{"/a/b/", "/x/", "/a/b//c", "/x/c"},
		{"/a", "", "/a/c", "c"},
	} {
		if got := session.RemapPath([]session.RemapPrefix{{From: c.from, To: c.to}}, c.in); got != c.want {
			t.Errorf("RemapPath(%s=%s, %s) = %s, want %s", c.from, c.to, c.in, got, c.want)
		}
	}
	if session.ParseRemapScope("object")&session.RemapDiagnostics != 0 || session.ParseRemapScope("")&session.RemapDiagnostics == 0 || session.ParseRemapScope("macro,debuginfo") != session.RemapMacro|session.RemapDebuginfo {
		t.Errorf("ParseRemapScope")
	}
}

func TestTargetThreadLocal(t *testing.T) {
	dir, externs, paths := graphFixture(t)
	root := &session.Crate{Name: "app", Cfg: session.NewCfgSet(), Types: []session.CrateType{session.CrateBin}}
	// The fixture's manifests were compiled without target_thread_local.
	_, err := LoadGraph(root, externs, paths, sysrootOptions{libDir: "/lib", threadLocal: true})
	if err == nil || !strings.Contains(err.Error(), "stale manifest") || !strings.Contains(err.Error(), "clean the target dir") {
		t.Errorf("stale manifest not detected: %v", err)
	}
	// Manifests from before the stamp existed count as compiled without it.
	m := sampleManifest()
	m.TargetCfgStamp = targetCfgStamp(false, false)
	data := m.Encode()
	v2 := append([]byte(manifestMagic), 2)
	v2 = append(v2, data[len(manifestMagic)+1:]...)
	// Drop the stamp field: it follows Name, RootFile, RootFileName.
	off := len(manifestMagic) + 1
	for range 3 {
		n, w := binary.Uvarint(v2[off:])
		off += w + int(n)
	}
	_, w := binary.Uvarint(v2[off:])
	v2 = append(v2[:off:off], v2[off+w:]...)
	v2 = v2[:len(v2)-1] // ContractChecks, added in version 4
	m.ContractChecks = false
	got, err := DecodeManifest(v2)
	if err != nil || got.TargetCfgStamp != 0 || got.RootFileName != m.RootFileName {
		t.Errorf("v2 manifest: %v %+v", err, got)
	}
	if targetCfgStamp(true, false) == targetCfgStamp(false, false) || targetCfgStamp(true, true) == targetCfgStamp(true, false) {
		t.Errorf("stamp ignores target_thread_local or std backtrace")
	}
	if _, err := LoadGraph(root, externs, paths, sysrootOptions{libDir: "/lib", backtrace: true}); err == nil || !strings.Contains(err.Error(), "stale manifest") {
		t.Errorf("std-backtrace mismatch not detected: %v", err)
	}
	sys := buildSysroot(sysrootOptions{libDir: "/L", threadLocal: true})
	for _, c := range sys {
		if !c.Cfg.HasName("target_thread_local") {
			t.Errorf("sysroot crate %s lacks target_thread_local", c.Name)
		}
	}
	_ = dir
}
