package collect

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/session"
)

// foreignMod creates an `extern "abi" {}` block with attributes attrSrc.
func (p *attrsProg) foreignMod(abi hir.ExternAbi, attrSrc string) base.DefId {
	fm := p.def(p.root(0), base.DefForeignMod, "", attrSrc)
	p.owners[fm] = newAttrsHB(fm).finish(&hir.Item{OwnerId: fm, Kind: &hir.ItemForeignMod{Abi: abi}})
	return fm
}

// gorustcCfg is the part of gorustc's target cfg set the probes use.
var gorustcCfg = []session.Cfg{
	{Name: "unix"}, {Name: "target_os", Value: "linux", HasValue: true},
	{Name: "target_pointer_width", Value: "64", HasValue: true}, {Name: "target_family", Value: "unix", HasValue: true},
}

// TestNativeLibrariesProbe mirrors testdata/attrs/nl.rs: the relevant
// libraries must be the crate's own `-l` flags rustc printed (the last
// entries of nl.out; std's come first).
func TestNativeLibrariesProbe(t *testing.T) {
	p := newAttrsProg(t, attrsCrate{name: "nl", features: []string{"link_cfg"}, cfg: gorustcCfg})
	p.foreignMod(hir.AbiC, `#[link(name = "m", cfg(unix))]`)
	p.foreignMod(hir.AbiC, `#[link(name = "never_win", cfg(windows))]`)
	p.foreignMod(hir.AbiC, `#[link(name = "dl", cfg(not(target_feature = "crt-static")))]`)
	p.foreignMod(hir.AbiC, `#[link(name = "pthread", cfg(all(target_os = "linux", any(target_pointer_width = "64", windows))))]`)
	p.foreignMod(hir.AbiRust, `#[link(name = "never_rust")]`)
	p.foreignMod(hir.AbiC, `#[link(name = "util", cfg(any()))]`)
	p.foreignMod(hir.AbiC, `#[link(name = "rt", cfg(all()))]`)
	p.foreignMod(hir.AbiC, ``)

	libs := NativeLibraries(p.tcx, 0)
	var all, relevant []string
	for _, l := range libs {
		all = append(all, l.Name)
		if l.Relevant {
			relevant = append(relevant, "-l"+l.Name)
		}
	}
	if got := strings.Join(all, " "); got != "m never_win dl pthread util rt" {
		t.Errorf("libraries %q", got)
	}
	flags := strings.Fields(attrsReadOut(t, "nl.out")[0])
	if len(flags) < len(relevant) || strings.Join(flags[len(flags)-len(relevant):], " ") != strings.Join(relevant, " ") {
		t.Errorf("relevant %v, rustc linked %v", relevant, flags)
	}
}

func TestNativeLibrariesParse(t *testing.T) {
	p := newAttrsProg(t, attrsCrate{name: "a", cfg: gorustcCfg})
	fm := p.foreignMod(hir.AbiC, `#[link(name = "foo", kind = "static", modifiers = "+whole-archive,-bundle,+verbatim")]
		#[link(name = "bar", kind = "dylib", modifiers = "-as-needed")] #[link(name = "-Wl,--foo", kind = "link-arg")]
		#[link(name = "baz", kind = "raw-dylib", import_name_type = "decorated")]`)
	p.foreignMod(hir.AbiC, `#[link = "dl"]`)
	libs := NativeLibraries(p.tcx, 0)
	if len(libs) != 4 {
		t.Fatalf("libs %+v", libs)
	}
	want := []NativeLib{
		{Name: "foo", Kind: NativeLibStatic, WholeArchive: Yes, Bundle: No, Verbatim: Yes, ForeignModule: fm, Relevant: true},
		{Name: "bar", Kind: NativeLibDylib, AsNeeded: No, ForeignModule: fm, Relevant: true},
		{Name: "-Wl,--foo", Kind: NativeLibLinkArg, ForeignModule: fm, Relevant: true},
		{Name: "baz", Kind: NativeLibRawDylib, ForeignModule: fm, Relevant: true},
	}
	for i := range want {
		if libs[i] != want[i] {
			t.Errorf("lib %d = %+v, want %+v", i, libs[i], want[i])
		}
	}
	w := newAttrsProg(t, attrsCrate{name: "w"})
	w.foreignMod(hir.AbiC, `#[link(wasm_import_module = "env")]`)
	if l := NativeLibraries(w.tcx, 0); len(l) != 1 || l[0].Kind != NativeLibWasmImportModule || l[0].Name != "env" {
		t.Errorf("wasm import module %+v", l)
	}
}

func TestEvalCfg(t *testing.T) {
	set := session.NewCfgSet(gorustcCfg...)
	cases := map[string]bool{
		`unix`: true, `windows`: false, `target_os = "linux"`: true, `target_os = "macos"`: false,
		`not(unix)`: false, `all()`: true, `any()`: false, `all(unix, target_pointer_width = "64")`: true,
		`any(windows, not(target_feature = "crt-static"))`: true, `target_feature = "sse2"`: false,
		`true`: true, `false`: false, `not(any(windows, all(unix, not(unix))))`: true,
	}
	for src, want := range cases {
		attrs := attrsParse(t, `#[x(`+src+`)]`)
		l := attrList(attrs[0])
		e := ParseCfgEntry(&l[0])
		if got := EvalCfg(e, set); got != want {
			t.Errorf("cfg(%s) = %v, want %v (parsed %s)", src, got, want, e)
		}
	}
	attrs := attrsParse(t, `#[x(version("1.80"))]`)
	l := attrList(attrs[0])
	attrsMustUnsupported(t, func() { ParseCfgEntry(&l[0]) })
}
