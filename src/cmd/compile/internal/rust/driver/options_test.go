package driver

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
)

func mustParse(t *testing.T, args ...string) *Invocation {
	t.Helper()
	inv, err := ParseArgs(args)
	if err != nil {
		t.Fatalf("ParseArgs(%q): %v", args, err)
	}
	return inv
}

// TestParseCargoLibInvocation parses a library invocation as cargo makes it
// (taken from a real cargo run on /work/pi).
func TestParseCargoLibInvocation(t *testing.T) {
	inv := mustParse(t,
		"--crate-name", "omp_diff", "--edition=2024", "crates/diff/src/lib.rs",
		"--error-format=json", "--json=diagnostic-rendered-ansi,artifacts,future-incompat,unused-externs-silent",
		"--crate-type", "lib", "--emit=dep-info,metadata,link", "-Z", "embed-metadata=no",
		"-C", "opt-level=3", "-C", "linker-plugin-lto", "-C", "codegen-units=1",
		"-C", "debuginfo=line-tables-only", "-C", "split-debuginfo=unpacked",
		"--remap-path-scope=all", "--remap-path-prefix=/work/pi=.", "--deny=clippy::suspicious",
		"--warn=clippy::style", "--check-cfg", "cfg(docsrs,test)", "--check-cfg", "cfg(feature, values())",
		"--cfg", `feature="default"`, "-C", "metadata=48db64b789d04f72", "-C", "extra-filename=-b485bf996bd2352b",
		"--out-dir", "/t/out", "--target", "x86_64-unknown-linux-gnu", "-C", "linker=clang", "-C", "strip=symbols",
		"-L", "dependency=/t/deps", "--extern", "xutf=/t/libxutf-1.rmeta", "-Clink-arg=-fuse-ld=mold",
		"-Zshare-generics=y", "-Zthreads=32", "-Z", "checksum-hash-algorithm=blake3", "--cap-lints", "allow",
		"--force-warn=unused_crate_dependencies")
	if inv.CrateName != "omp_diff" || inv.Input != "crates/diff/src/lib.rs" || inv.Edition != base.Edition2024 {
		t.Errorf("name/input/edition: %q %q %v", inv.CrateName, inv.Input, inv.Edition)
	}
	if !reflect.DeepEqual(inv.CrateTypes, []session.CrateType{session.CrateRlib}) {
		t.Errorf("crate types %v", inv.CrateTypes)
	}
	if !inv.hasEmit("dep-info") || !inv.hasEmit("metadata") || !inv.hasEmit("link") || len(inv.Emit) != 3 {
		t.Errorf("emit %v", inv.Emit)
	}
	if inv.ErrorFormat != "json" || !inv.JSONArtifacts {
		t.Errorf("json: %q %v", inv.ErrorFormat, inv.JSONArtifacts)
	}
	if inv.CG.OptLevel != "3" || inv.CG.DebugInfo != 1 || inv.CG.Strip != "symbols" || inv.CG.Linker != "clang" ||
		inv.CG.ExtraFilename != "-b485bf996bd2352b" || !reflect.DeepEqual(inv.CG.Metadata, []string{"48db64b789d04f72"}) ||
		!reflect.DeepEqual(inv.CG.LinkArgs, []string{"-fuse-ld=mold"}) || inv.CG.CodegenUnits != 1 {
		t.Errorf("codegen options %+v", inv.CG)
	}
	if inv.Z.Threads != 32 || inv.Z.ChecksumHashAlgorithm != "blake3" {
		t.Errorf("unstable options %+v", inv.Z)
	}
	if !reflect.DeepEqual(inv.Cfgs, []session.Cfg{{Name: "feature", Value: "default", HasValue: true}}) {
		t.Errorf("cfgs %v", inv.Cfgs)
	}
	if !reflect.DeepEqual(inv.RemapPrefixes, []session.RemapPrefix{{From: "/work/pi", To: "."}}) || inv.RemapScope != "all" {
		t.Errorf("remap %v %q", inv.RemapPrefixes, inv.RemapScope)
	}
	if inv.debugAssertions() || inv.overflowChecks() {
		t.Errorf("opt-level=3 must disable debug assertions and overflow checks")
	}
	outs := inv.outputFilenames()
	if got := outs.path("metadata"); got != "/t/out/libomp_diff-b485bf996bd2352b.rmeta" {
		t.Errorf("metadata path %s", got)
	}
	if got := outs.linkPath(session.CrateRlib); got != "/t/out/libomp_diff-b485bf996bd2352b.rlib" {
		t.Errorf("rlib path %s", got)
	}
	if got := outs.path("dep-info"); got != "/t/out/omp_diff-b485bf996bd2352b.d" {
		t.Errorf("dep-info path %s", got)
	}
}

func TestParseExternForms(t *testing.T) {
	inv := mustParse(t, "-Zunstable-options",
		"--extern", "plain=/p/libplain.rlib",
		"--extern", "nopath",
		"--extern=eq=/p/libeq.rmeta",
		"--extern", "noprelude:np=/p/libnp.rlib",
		"--extern", "priv:pv=/p/libpv.rlib",
		"--extern", "nounused:nu=/p/libnu.rlib",
		"--extern", "noprelude,nounused:both=/p/libboth.rlib",
		"--extern", "priv:privnopath",
		"--extern", "force:f=/p/libf.rlib",
		"--extern", "pm=/p/libpm-1234.so",
		"x.rs")
	want := []ExternFlag{
		{Name: "plain", Path: "/p/libplain.rlib"},
		{Name: "nopath"},
		{Name: "eq", Path: "/p/libeq.rmeta"},
		{Name: "np", Path: "/p/libnp.rlib", NoPrelude: true},
		{Name: "pv", Path: "/p/libpv.rlib", Private: true},
		{Name: "nu", Path: "/p/libnu.rlib", NoUnused: true},
		{Name: "both", Path: "/p/libboth.rlib", NoPrelude: true, NoUnused: true},
		{Name: "privnopath", Private: true},
		{Name: "f", Path: "/p/libf.rlib", Force: true},
		{Name: "pm", Path: "/p/libpm-1234.so"},
	}
	if !reflect.DeepEqual(inv.Externs, want) {
		t.Errorf("externs:\n got %+v\nwant %+v", inv.Externs, want)
	}
	for _, bad := range []string{"noprelude:x", "bogus:x=/a", "my-crate=/a", "1x=/a"} {
		if _, err := ParseArgs([]string{"--extern", bad}); err == nil {
			t.Errorf("--extern %s accepted", bad)
		}
	}
}

func TestParseNativeLibForms(t *testing.T) {
	inv := mustParse(t,
		"-l", "z", "-lfoo", "-l", "dylib=ssl", "-l", "static=ring_core",
		"-l", "static:+whole-archive=wa", "-l", "static:-bundle=nb", "-l", "static:+verbatim=libexact.a",
		"-l", "static:+whole-archive,-bundle=wb", "-l", "dylib:-as-needed=dl", "-l", "framework=Cocoa",
		"x.rs")
	want := []session.NativeLib{
		{Name: "z"},
		{Name: "foo"},
		{Kind: "dylib", Name: "ssl"},
		{Kind: "static", Name: "ring_core"},
		{Kind: "static", Name: "wa", WholeArchive: true},
		{Kind: "static", Name: "nb", NoBundle: true},
		{Kind: "static", Name: "libexact.a", Verbatim: true},
		{Kind: "static", Name: "wb", WholeArchive: true, NoBundle: true},
		{Kind: "dylib", Name: "dl", NoAsNeeded: true},
		{Kind: "framework", Name: "Cocoa"},
	}
	if !reflect.DeepEqual(inv.NativeLibs, want) {
		t.Errorf("libs:\n got %+v\nwant %+v", inv.NativeLibs, want)
	}
	for _, bad := range []string{"weird=x", "dylib:+bundle=x", "static:bundle=x", "static:+whole-archive,+whole-archive=x", "static=", "dylib=a:b"} {
		if _, err := ParseArgs([]string{"-l", bad}); err == nil {
			t.Errorf("-l %s accepted", bad)
		}
	}
}

func TestParseSearchPathForms(t *testing.T) {
	inv := mustParse(t, "-L", "/a", "-Lnative=/b", "-L", "crate=/c", "-L", "dependency=/d",
		"-L", "framework=/e", "-L", "all=/f", "x.rs")
	want := []SearchPath{{PathAll, "/a"}, {PathNative, "/b"}, {PathCrate, "/c"}, {PathDependency, "/d"},
		{PathFramework, "/e"}, {PathAll, "/f"}}
	if !reflect.DeepEqual(inv.SearchPaths, want) {
		t.Errorf("search paths %+v", inv.SearchPaths)
	}
	if _, err := ParseArgs([]string{"-L", "native="}); err == nil {
		t.Errorf("empty -L accepted")
	}
}

func TestArgsFile(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "args")
	os.WriteFile(plain, []byte("--crate-name\nwith space\n--extern\nfoo=/x y/libfoo.rlib\n-C\nopt-level=2\nmain.rs\n"), 0o666)
	shell := filepath.Join(dir, "shellargs")
	os.WriteFile(shell, []byte("--cfg 'feature=\"a b\"' \"--edition=2021\" -L\\ x # comment\n"), 0o666)
	inv := mustParse(t, "@"+plain, "-Zshell-argfiles", "@shell:"+shell)
	if inv.CrateName != "with space" || inv.Input != "main.rs" || inv.CG.OptLevel != "2" || inv.Edition != base.Edition2021 {
		t.Errorf("argsfile: %+v", inv)
	}
	if len(inv.Externs) != 1 || inv.Externs[0].Path != "/x y/libfoo.rlib" {
		t.Errorf("argsfile externs %+v", inv.Externs)
	}
	if !reflect.DeepEqual(inv.Cfgs, []session.Cfg{{Name: "feature", Value: "a b", HasValue: true}}) {
		t.Errorf("shell argsfile cfg %+v", inv.Cfgs)
	}
	if !reflect.DeepEqual(inv.SearchPaths, []SearchPath{{PathAll, " x"}}) {
		t.Errorf("shell argsfile -L %+v", inv.SearchPaths)
	}
	// Without -Zshell-argfiles, @shell:path is a plain file named "shell:path".
	if _, err := ParseArgs([]string{"@shell:" + shell}); err == nil {
		t.Errorf("@shell: accepted without -Zshell-argfiles")
	}
	if _, err := ParseArgs([]string{"@" + filepath.Join(dir, "missing")}); err == nil {
		t.Errorf("missing argsfile accepted")
	}
}

func TestParseMisc(t *testing.T) {
	inv := mustParse(t, "-vV")
	if !inv.Version || !inv.Verbose {
		t.Errorf("-vV: %+v", inv)
	}
	inv = mustParse(t, "--crate-type=lib,cdylib", "--crate-type", "staticlib", "-O", "-g", "--emit", "link=/o/x,dep-info",
		"--print", "cfg", "--print=file-names=/tmp/f", "-Cpanic=abort", "-C", "debug-assertions", "-Coverflow-checks=off",
		"-W", "warnings", "-Awarnings", "-D", "x", "-F", "y", "--color", "always", "--diagnostic-width=80",
		"--sysroot", "/s", "-Z", "gorustc-dump-graph", "-Zub-checks=no", "--test", "-")
	if !reflect.DeepEqual(inv.CrateTypes, []session.CrateType{session.CrateRlib, session.CrateCdylib, session.CrateStaticlib}) {
		t.Errorf("crate types %v", inv.CrateTypes)
	}
	if inv.CG.OptLevel != "3" || inv.CG.DebugInfo != 2 || inv.CG.Panic != "abort" || !inv.debugAssertions() || inv.overflowChecks() || inv.ubChecks() {
		t.Errorf("codegen %+v", inv.CG)
	}
	if !reflect.DeepEqual(inv.Emit, []EmitRequest{{"link", "/o/x"}, {"dep-info", ""}}) {
		t.Errorf("emit %+v", inv.Emit)
	}
	if !reflect.DeepEqual(inv.Prints, []PrintRequest{{"cfg", ""}, {"file-names", "/tmp/f"}}) {
		t.Errorf("prints %+v", inv.Prints)
	}
	if inv.Input != "-" || !inv.Test || !inv.Z.DumpGraph || inv.Sysroot != "/s" {
		t.Errorf("misc %+v", inv)
	}
	if inv.Edition != base.Edition2015 {
		t.Errorf("default edition %v", inv.Edition)
	}

	for _, bad := range [][]string{
		{"--frobnicate"}, {"-Q"}, {"-C", "frobnicate=1"}, {"-C", "ar=x"}, {"-C", "opt-level=4"},
		{"--edition", "2023"}, {"--crate-type", "exe"}, {"--emit", "pdf"}, {"--print", "nonsense"},
		{"a.rs", "b.rs"}, {"--json=artifacts"}, {"--cfg", "1x"}, {"--target"}, {"-C", "panic=maybe"},
	} {
		_, err := ParseArgs(bad)
		if err == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		if bad[0] == "--frobnicate" && !strings.Contains(err.Error(), "frobnicate") {
			t.Errorf("unknown flag error does not name it: %v", err)
		}
	}
}

func TestDelegationRule(t *testing.T) {
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i+1 < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	cases := []struct {
		args []string
		env  func(string) string
		real bool
	}{
		{[]string{"-vV"}, env(), false},
		{[]string{"-vV"}, env("CARGO_CFG_TARGET_ARCH", "x86_64"), false},
		{[]string{"--target", TargetTuple, "lib.rs"}, env("CARGO_CRATE_NAME", "x"), false},
		{[]string{"--target", "aarch64-unknown-linux-gnu", "lib.rs"}, env(), true},
		{[]string{"lib.rs"}, env("CARGO_CRATE_NAME", "build_script_build"), true},
		{[]string{"lib.rs"}, env(), false},
		{[]string{"-", "--print=cfg"}, env(), true},
		{[]string{"-", "--print=cfg", "--target", TargetTuple}, env(), false},
		{[]string{"--target", TargetTuple, "-"}, env("CARGO_CFG_TARGET_ARCH", "x86_64"), true},
	}
	for _, c := range cases {
		inv := mustParse(t, c.args...)
		if got := runsOnRealRustc(inv, c.env); got != c.real {
			t.Errorf("runsOnRealRustc(%q) = %v, want %v", c.args, got, c.real)
		}
	}
}

func TestMirOptions(t *testing.T) {
	inv := mustParse(t, "x.rs")
	if !reflect.DeepEqual(inv.Z.Mir, session.DefaultMirOptions()) {
		t.Errorf("defaults %+v", inv.Z.Mir)
	}
	inv = mustParse(t, "x.rs", "-Zmir-opt-level=3", "-Z", "mir-enable-passes=+GVN,-InstSimplify",
		"-Zmir-enable-passes=-GVN", "-Zinline-mir", "-Zinline-mir-threshold=70", "-Zinline-mir-hint-threshold=200",
		"-Zinline-mir-forwarder-threshold=5", "-Zinline-mir-preserve-debug=no", "-Zcross-crate-inline-threshold=never",
		"-Zmir-move-elimination", "-Zmir-strip-debuginfo=all-locals", "-Zmir_preserve_ub=yes", "-Copt-level=z")
	m := inv.Z.Mir
	want := session.MirOptions{MirOptLevel: 3, MirEnablePasses: []session.PassToggle{{Name: "GVN", On: true}, {Name: "InstSimplify"}, {Name: "GVN"}},
		InlineMir: 1, InlineMirThreshold: 70, InlineMirHintThreshold: 200, InlineMirForwarderThreshold: 5, InlineMirPreserveDebug: 0,
		CrossCrateInlineMode: session.CrossCrateInlineNever, CrossCrateInlineN: 100, MirMoveElimination: true,
		MirStripDebuginfo: "all-locals", MirPreserveUb: true}
	if !reflect.DeepEqual(m, want) {
		t.Errorf("mir options\n got %+v\nwant %+v", m, want)
	}
	if inv.optSizeKind() != 2 || mustParse(t, "-Copt-level=s").optSizeKind() != 1 || mustParse(t, "-O").optSizeKind() != 0 {
		t.Errorf("optSizeKind")
	}
	for _, c := range []struct {
		arg  string
		mode uint8
		n    int
	}{
		{"always", session.CrossCrateInlineAlways, 100}, {"yes", session.CrossCrateInlineAlways, 100}, {"42", session.CrossCrateInlineSometimes, 42},
	} {
		m := mustParse(t, "-Zcross-crate-inline-threshold="+c.arg).Z.Mir
		if m.CrossCrateInlineMode != c.mode || m.CrossCrateInlineN != c.n {
			t.Errorf("cross-crate-inline-threshold=%s: %+v", c.arg, m)
		}
	}
	for _, bad := range []string{"-Zmir-opt-level", "-Zmir-opt-level=x", "-Zmir-enable-passes=GVN", "-Zinline-mir=maybe",
		"-Zcross-crate-inline-threshold=no", "-Zmir-strip-debuginfo=some", "-Zinline-mir-threshold=-1"} {
		if _, err := ParseArgs([]string{bad}); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}
