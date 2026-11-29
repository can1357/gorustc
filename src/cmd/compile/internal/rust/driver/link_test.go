package driver

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"cmd/compile/internal/rust/session"
)

func linkSession(kind session.CrateType, out, tmp string) *session.Session {
	root := &session.Crate{Name: "app", Cfg: session.NewCfgSet(), Types: []session.CrateType{kind}}
	return &session.Session{
		Graph: &session.Graph{Crates: []*session.Crate{root}, Root: 0},
		Opts: session.Options{
			Output:   out,
			Kind:     kind,
			OptLevel: 3,
			Strip:    "symbols",
			TempDir:  tmp,
			NativeLibs: []session.NativeLib{
				{Kind: "static", Name: "wa", Path: "/n/libwa.a", WholeArchive: true},
				{Kind: "static", Name: "plain", Path: "/n/libplain.a"},
				{Kind: "static", Name: "byname", NoBundle: true},
				{Kind: "dylib", Name: "ssl"},
				{Kind: "dylib", Name: "needed", NoAsNeeded: true},
				{Name: "gcc_s"},
				{Name: "c"},
			},
			LinkSearch: []string{"/n"},
			LinkArgs:   []string{"-fuse-ld=bfd", "-Wl,-z,nodelete"},
		},
	}
}

func withFuseLd(t *testing.T, v string) {
	old := fuseLd
	fuseLd = func() string { return v }
	t.Cleanup(func() { fuseLd = old })
}

func TestLinkCommandBin(t *testing.T) {
	withFuseLd(t, "-fuse-ld=mold")
	sess := linkSession(session.CrateBin, "out/app", t.TempDir())
	cmd, err := linkCommand(sess, []string{"a.o", "b.o"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-m64", "a.o", "b.o", "-Wl,--as-needed",
		"-Wl,-Bstatic", "-Wl,--whole-archive", "/n/libwa.a", "-Wl,--no-whole-archive", "/n/libplain.a", "-lbyname",
		"-Wl,-Bdynamic", "-lssl", "-Wl,--no-as-needed", "-lneeded", "-Wl,--as-needed", "-lgcc_s", "-lc",
		"-L", "/n", "-fuse-ld=mold", "-Wl,--eh-frame-hdr", "-Wl,-z,noexecstack", "-o", "out/app",
		"-Wl,--gc-sections", "-pie", "-Wl,-z,relro,-z,now", "-Wl,-O1", "-Wl,--strip-all", "-nodefaultlibs",
		"-fuse-ld=bfd", "-Wl,-z,nodelete"}
	if cmd.Path != "cc" || !reflect.DeepEqual(cmd.Args, want) {
		t.Errorf("bin link command:\n got %s %q\nwant cc %q", cmd.Path, cmd.Args, want)
	}
	sess.Opts.Linker = "clang"
	sess.Opts.Strip = "debuginfo"
	sess.Opts.OptLevel = 0
	sess.Opts.DefaultLinkerLibraries = true
	cmd, _ = linkCommand(sess, nil)
	joined := strings.Join(cmd.Args, " ")
	if cmd.Path != "clang" || !strings.Contains(joined, "-Wl,--strip-debug") || strings.Contains(joined, "-O1") || strings.Contains(joined, "-nodefaultlibs") {
		t.Errorf("linker options not honoured: %s %s", cmd.Path, joined)
	}
}

func TestLinkCommandCdylib(t *testing.T) {
	withFuseLd(t, "")
	tmp := t.TempDir()
	sess := linkSession(session.CrateCdylib, "libapp.so", tmp)
	sess.Opts.ExportedSymbols = []string{"napi_register_module_v1", "foo"}
	cmd, err := linkCommand(sess, []string{"a.o"})
	if err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(tmp, "list")
	if cmd.Args[0] != "-Wl,--version-script="+list || cmd.Args[1] != "-Wl,--no-undefined-version" || cmd.Args[2] != "-m64" {
		t.Errorf("cdylib prefix %q", cmd.Args[:3])
	}
	joined := strings.Join(cmd.Args, " ")
	if !strings.Contains(joined, " -shared ") || strings.Contains(joined, "-pie") || strings.Contains(joined, "-fuse-ld=mold") {
		t.Errorf("cdylib command %s", joined)
	}
	script, _ := os.ReadFile(list)
	if string(script) != "{\n  global:\n    napi_register_module_v1;\n    foo;\n\n  local:\n    *;\n};\n" {
		t.Errorf("version script:\n%s", script)
	}
}

// TestLinkRuns links real objects (compiled from C by the system compiler)
// into an executable and a shared object through Link.
func TestLinkRuns(t *testing.T) {
	if _, err := exec.LookPath("cc"); err != nil {
		t.Skip("no cc")
	}
	dir := t.TempDir()
	cc := func(src, obj string, extra ...string) {
		os.WriteFile(filepath.Join(dir, src), []byte(map[string]string{
			"main.c": "#include <stdio.h>\n#include <math.h>\nint helper(void);\nint main(void){printf(\"hi %d %d\\n\", helper(), (int)sqrt(16.0));return 0;}\n",
			"lib.c":  "int exported(void){return 7;}\nint hidden(void){return 8;}\n",
			"h.c":    "int helper(void){return 42;}\n",
		}[src]), 0o666)
		args := append([]string{"-c", "-fPIC", "-o", filepath.Join(dir, obj), filepath.Join(dir, src)}, extra...)
		if out, err := exec.Command("cc", args...).CombinedOutput(); err != nil {
			t.Fatalf("cc: %v\n%s", err, out)
		}
	}
	cc("main.c", "main.o")
	cc("h.c", "h.o")
	cc("lib.c", "lib.o")
	if out, err := exec.Command("ar", "crs", filepath.Join(dir, "libhelper.a"), filepath.Join(dir, "h.o")).CombinedOutput(); err != nil {
		t.Fatalf("ar: %v\n%s", err, out)
	}
	defaults := []session.NativeLib{{Name: "gcc_s"}, {Name: "util"}, {Name: "rt"}, {Name: "pthread"}, {Name: "m"}, {Name: "dl"}, {Name: "c"}}

	exe := filepath.Join(dir, "app")
	sess := &session.Session{
		Graph: &session.Graph{Crates: []*session.Crate{{Name: "app"}}},
		Opts: session.Options{Output: exe, Kind: session.CrateBin, OptLevel: 2, TempDir: dir,
			NativeLibs: append([]session.NativeLib{{Kind: "static", Name: "helper", Path: filepath.Join(dir, "libhelper.a")}}, defaults...)},
	}
	if err := Link(sess, []string{filepath.Join(dir, "main.o")}, nil); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(exe).CombinedOutput()
	if err != nil || string(out) != "hi 42 4\n" {
		t.Fatalf("running linked executable: %v %q", err, out)
	}

	so := filepath.Join(dir, "libx.so")
	sess.Opts.Output, sess.Opts.Kind = so, session.CrateCdylib
	sess.Opts.NativeLibs = defaults
	sess.Opts.ExportedSymbols = []string{"exported"}
	if err := Link(sess, []string{filepath.Join(dir, "lib.o")}, nil); err != nil {
		t.Fatal(err)
	}
	if nm, err := exec.LookPath("nm"); err == nil {
		syms, _ := exec.Command(nm, "-D", "--defined-only", so).Output()
		if !strings.Contains(string(syms), " exported") || strings.Contains(string(syms), " hidden") {
			t.Errorf("cdylib dynamic symbols:\n%s", syms)
		}
	}

	a := filepath.Join(dir, "libs.a")
	sess.Opts.Output, sess.Opts.Kind = a, session.CrateStaticlib
	sess.Opts.NativeLibs = append([]session.NativeLib{{Kind: "static", Name: "helper", Path: filepath.Join(dir, "libhelper.a")}}, defaults...)
	if err := Link(sess, []string{filepath.Join(dir, "lib.o")}, nil); err != nil {
		t.Fatal(err)
	}
	members, _ := exec.Command("ar", "t", a).Output()
	if m := strings.Fields(string(members)); len(m) != 2 || !strings.Contains(string(members), "lib.o") || !strings.Contains(string(members), "h.o") {
		t.Errorf("staticlib members %q", members)
	}
}
