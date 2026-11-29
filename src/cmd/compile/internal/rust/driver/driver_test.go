package driver

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"cmd/compile/internal/rust/session"
)

func runInvocation(t *testing.T, wd string, env []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	inv, err := ParseArgs(args)
	if err != nil {
		t.Fatalf("ParseArgs: %v", err)
	}
	var o, e bytes.Buffer
	cx := &compileContext{inv: inv, stdout: &o, stderr: &e, wd: wd, env: env}
	code = cx.run()
	return code, o.String(), e.String()
}

// TestLibraryCompile checks a cargo-style library compile: manifest as
// .rlib and .rmeta, dep-info with env-deps and checksums, and artifact
// notifications in rustc's order.
func TestLibraryCompile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	os.MkdirAll(filepath.Join(src, "sub"), 0o777)
	os.MkdirAll(filepath.Join(dir, "out"), 0o777)
	os.WriteFile(filepath.Join(src, "lib.rs"), []byte("mod sub;\nconst N: &str = env!(\"CARGO_PKG_NAME\");\nconst D: &str = include_str!(\"../README.md\");\n"), 0o666)
	os.WriteFile(filepath.Join(src, "sub", "mod.rs"), []byte("const X: Option<&str> = option_env!(\"UNSET_VAR\");\n"), 0o666)
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("readme"), 0o666)
	env := []string{"CARGO_PKG_NAME=demo", "CARGO_CRATE_NAME=demo"}
	code, _, stderr := runInvocation(t, dir, env,
		"--crate-name", "demo", "--edition=2021", "src/lib.rs", "--error-format=json", "--json=artifacts",
		"--crate-type", "lib", "--emit=dep-info,metadata,link", "-C", "extra-filename=-x1", "--out-dir", "out",
		"--target", TargetTuple, "-Z", "checksum-hash-algorithm=sha256", "--cfg", `feature="std"`, "-C", "metadata=abc")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var kinds []string
	for _, line := range strings.Split(strings.TrimSpace(stderr), "\n") {
		var m map[string]string
		json.Unmarshal([]byte(line), &m)
		if m["$message_type"] != "artifact" {
			t.Fatalf("unexpected stderr line %q", line)
		}
		kinds = append(kinds, m["emit"]+"="+m["artifact"])
	}
	want := []string{"dep-info=out/demo-x1.d", "metadata=out/libdemo-x1.rmeta", "link=out/libdemo-x1.rlib"}
	if strings.Join(kinds, " ") != strings.Join(want, " ") {
		t.Errorf("notifications %v, want %v", kinds, want)
	}
	m, err := ReadManifest(filepath.Join(dir, "out", "libdemo-x1.rmeta"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "demo" || m.RootFile != filepath.Join(src, "lib.rs") || m.RootFileName != "src/lib.rs" || m.WorkDir != dir || len(m.Cfgs) != 1 {
		t.Errorf("manifest %+v", m)
	}
	rlib, _ := os.ReadFile(filepath.Join(dir, "out", "libdemo-x1.rlib"))
	if !IsManifest(rlib) {
		t.Errorf(".rlib is not a manifest")
	}
	d, _ := os.ReadFile(filepath.Join(dir, "out", "demo-x1.d"))
	dep := string(d)
	for _, s := range []string{
		"out/demo-x1.d: src/lib.rs src/sub/mod.rs README.md\n\n",
		"out/libdemo-x1.rlib: src/lib.rs src/sub/mod.rs README.md\n\n",
		"out/libdemo-x1.rmeta: src/lib.rs src/sub/mod.rs README.md\n\n",
		"\nsrc/lib.rs:\nsrc/sub/mod.rs:\nREADME.md:\n",
		"\n# env-dep:CARGO_PKG_NAME=demo\n# env-dep:UNSET_VAR\n",
		"# checksum:sha256=711a6108ba2ce6ca93dd47d6817f2361db10d8ab6eec89460b2dfc2c325efabe file_len:6 README.md\n",
	} {
		if !strings.Contains(dep, s) {
			t.Errorf("dep-info lacks %q:\n%s", s, dep)
		}
	}
}

func TestFinalCompileWithoutPipeline(t *testing.T) {
	if _, err := os.Stat(filepath.Join(libraryDir(toolchainDir()), "std", "src", "lib.rs")); err != nil {
		t.Skip("toolchain sources not installed")
	}
	if pipeline != nil {
		t.Skip("a pipeline is registered")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.rs"), []byte("fn main() {}\n"), 0o666)
	code, stdout, stderr := runInvocation(t, dir, nil, "--edition", "2024", "-O", "main.rs", "-o", "main")
	if code == 0 || stdout != "" || stderr != errNoPipeline+"\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	code, stdout, stderr = runInvocation(t, dir, nil, "--edition", "2024", "main.rs", "-Z", "gorustc-dump-graph")
	if code != 0 {
		t.Fatalf("dump: exit %d: %s", code, stderr)
	}
	var d graphDump
	if err := json.Unmarshal([]byte(stdout), &d); err != nil {
		t.Fatal(err)
	}
	if d.NumCrates != 26 || d.NumSysroot != 25 || len(d.MissingRoots) != 0 || d.Kind != "bin" || d.Output != "main" {
		t.Errorf("dump %+v", d)
	}
	last := d.Crates[len(d.Crates)-1]
	if last.Name != "main" || last.Edition != "2024" || len(last.Externs) != 25 {
		t.Errorf("root crate %+v", last)
	}
}

func TestPrintProbes(t *testing.T) {
	_, out, _ := runInvocation(t, "/", nil, "-", "--crate-name", "___", "--print=file-names", "--target", TargetTuple,
		"--crate-type", "bin", "--crate-type", "rlib", "--crate-type", "dylib", "--crate-type", "cdylib",
		"--crate-type", "staticlib", "--crate-type", "proc-macro", "--print=crate-name", "--print=cfg", "--print=split-debuginfo", "-C", "debug-assertions")
	lines := strings.Split(out, "\n")
	if strings.Join(lines[:7], " ") != "___ lib___.rlib lib___.so lib___.so lib___.a lib___.so ___" {
		t.Errorf("file-names/crate-name: %q", lines[:7])
	}
	for _, want := range []string{"debug_assertions", `panic="unwind"`, "proc_macro", `target_os="linux"`, "ub_checks", "overflow_checks", `target_has_atomic="ptr"`} {
		if !strings.Contains(out, "\n"+want+"\n") {
			t.Errorf("cfg output lacks %s:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\ntarget_thread_local\n") != DefaultTargetThreadLocal {
		t.Errorf("target_thread_local disagrees with DefaultTargetThreadLocal:\n%s", out)
	}
	for _, unwanted := range []string{"target_feature", "target_has_reliable_f16", `target_has_atomic="128"`} {
		if strings.Contains(out, unwanted) {
			t.Errorf("cfg output has %s", unwanted)
		}
	}
	if !strings.HasSuffix(out, "off\npacked\nunpacked\n") {
		t.Errorf("split-debuginfo output: %q", out)
	}
	_, out, _ = runInvocation(t, "/", nil, "-vV")
	id := BuildID()
	if !strings.HasPrefix(out, shortVersion+" (gorustc)\n") || !strings.Contains(out, "\nrelease: "+rustcRelease+"\n") ||
		!strings.HasSuffix(out, "\nLLVM version: "+rustcLLVM+"\ngorustc-build: "+hex.EncodeToString(id[:])+"\n") {
		t.Errorf("-vV: %q", out)
	}
}

func TestNewSessionAndUnpretty(t *testing.T) {
	if _, err := os.Stat(filepath.Join(libraryDir(toolchainDir()), "std", "src", "lib.rs")); err != nil {
		t.Skip("toolchain sources not installed")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "lib.rs"), []byte("pub fn f() {}\n"), 0o666)
	sess, err := NewSession([]string{"--crate-type", "lib", "--edition=2021", "lib.rs", "--crate-name", "mylib"}, []string{"A=b"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	root := sess.Graph.Crate(sess.Graph.Root)
	if root.Name != "mylib" || root.RootFile != filepath.Join(dir, "lib.rs") || root.RootFileName != "lib.rs" || root.WorkDir != dir || root.Env["A"] != "b" ||
		sess.Opts.Kind != session.CrateRlib || len(sess.Graph.Crates) != 26 || sess.Opts.Panic != DefaultPanicStrategy {
		t.Errorf("session root %+v opts %+v", root, sess.Opts)
	}
	if sess.BuildID != BuildID() || root.TargetCfgStamp == 0 || sess.Graph.Crates[0].TargetCfgStamp != root.TargetCfgStamp {
		t.Errorf("BuildID/TargetCfgStamp not filled: %x %x %x", sess.BuildID, root.TargetCfgStamp, sess.Graph.Crates[0].TargetCfgStamp)
	}
	if !root.UbChecks || sess.Graph.Crates[0].UbChecks {
		t.Errorf("UbChecks: root %v (want true at opt-level 0), sysroot %v (want false)", root.UbChecks, sess.Graph.Crates[0].UbChecks)
	}
	if o, _ := NewSession([]string{"--crate-type", "lib", "lib.rs", "-O", "-Zub-checks=yes"}, nil, dir); o == nil || !o.Graph.Crate(o.Graph.Root).UbChecks {
		t.Errorf("-Zub-checks=yes not reflected in Crate.UbChecks")
	}
	if o, _ := NewSession([]string{"--crate-type", "lib", "lib.rs", "-Zcontract-checks"}, nil, dir); o == nil || !o.Graph.Crate(o.Graph.Root).ContractChecks {
		t.Errorf("-Zcontract-checks not reflected in Crate.ContractChecks")
	}
	if o, _ := NewSession([]string{"--crate-type", "lib", "lib.rs", "-Zcontract-checks"}, nil, dir); o == nil || !o.Graph.Crate(o.Graph.Root).Cfg.HasName("contract_checks") {
		t.Errorf("-Zcontract-checks does not set cfg(contract_checks)")
	}
	if root.ContractChecks {
		t.Errorf("ContractChecks defaults to off")
	}
	if _, err := os.Stat(filepath.Join(toolchainDir(), "libexec", "rust-analyzer-proc-macro-srv")); err == nil && sess.Opts.ProcMacroServer == "" {
		t.Errorf("ProcMacroServer not filled")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("NewSession wrote files: %v", ents)
	}

	RegisterUnpretty("test-mode", func(s *session.Session) (string, error) {
		return "root=" + s.Graph.Crate(s.Graph.Root).Name + "\n", nil
	})
	code, out, errOut := runInvocation(t, dir, nil, "--crate-type", "lib", "lib.rs", "-Zunpretty=test-mode")
	if code != 0 || out != "root=lib\n" || errOut != "" {
		t.Errorf("unpretty: %d %q %q", code, out, errOut)
	}
	code, out, errOut = runInvocation(t, dir, nil, "lib.rs", "-Z", "unpretty=hir")
	if code == 0 || out != "" || errOut != "gorustc: -Zunpretty=hir is not available\n" {
		t.Errorf("unregistered unpretty: %d %q %q", code, out, errOut)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("unpretty wrote files: %v", ents)
	}
}

func TestDefaultPanicStrategy(t *testing.T) {
	want := `panic="abort"`
	if DefaultPanicStrategy == session.PanicUnwind {
		want = `panic="unwind"`
	}
	_, out, _ := runInvocation(t, "/", nil, "--print", "cfg", "--target", TargetTuple)
	if !strings.Contains(out, "\n"+want+"\n") {
		t.Errorf("--print cfg disagrees with DefaultPanicStrategy:\n%s", out)
	}
	if mustParse(t, "-Cpanic=unwind").panicStrategy() != session.PanicUnwind || mustParse(t, "-Cpanic=abort").panicStrategy() != session.PanicAbort {
		t.Errorf("-C panic not honoured")
	}
}

// TestTestBuild checks a `--test` compile as cargo issues it for a lib
// target's unit tests.
func TestTestBuild(t *testing.T) {
	if _, err := os.Stat(filepath.Join(libraryDir(toolchainDir()), "std", "src", "lib.rs")); err != nil {
		t.Skip("toolchain sources not installed")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "lib.rs"), []byte("#[test] fn a() {}\n"), 0o666)
	args := []string{"--crate-name", "tt", "--edition=2021", "lib.rs", "--error-format=json", "--json=artifacts",
		"--emit=dep-info,link", "--test", "-C", "metadata=abc", "-C", "extra-filename=-0123", "--out-dir", "deps",
		"--target", TargetTuple, "-Z", "embed-metadata=no", "-Zthreads=8", "-Zunstable-options"}
	sess, err := NewSession(args, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	root := sess.Graph.Crate(sess.Graph.Root)
	if sess.Opts.Kind != session.CrateBin || sess.Opts.Output != "deps/tt-0123" || !sess.Opts.Test || !root.Test ||
		!root.Cfg.HasName("test") || len(root.Types) != 1 || root.Types[0] != session.CrateBin {
		t.Errorf("test session: opts %+v root %+v", sess.Opts, root)
	}
	if sess.Opts.PanicAbortTests || sess.Opts.Panic != session.PanicUnwind {
		t.Errorf("default test build: PanicAbortTests %v, panic %v", sess.Opts.PanicAbortTests, sess.Opts.Panic)
	}
	// rustc: panic=abort tests need -Zpanic-abort-tests.
	if _, err := NewSession(append(args, "-Cpanic=abort"), nil, dir); err == nil || err.Error() != "building tests with panic=abort is not supported without `-Zpanic_abort_tests`" {
		t.Errorf("--test -Cpanic=abort without -Zpanic-abort-tests: %v", err)
	}
	abort, err := NewSession(append(args, "-Cpanic=abort", "-Zpanic-abort-tests"), nil, dir)
	if err != nil || !abort.Opts.PanicAbortTests || abort.Opts.Panic != session.PanicAbort {
		t.Errorf("--test -Cpanic=abort -Zpanic-abort-tests: %v %+v", err, abort)
	}
	if want := map[string]string{"embed-metadata": "no", "threads": "8", "unstable-options": ""}; !reflect.DeepEqual(sess.Opts.ZFlags, want) {
		t.Errorf("ZFlags %v", sess.Opts.ZFlags)
	}
	var testExt *session.Extern
	for i := range root.Externs {
		if root.Externs[i].Name == "test" {
			testExt = &root.Externs[i]
		}
	}
	if testExt == nil || sess.Graph.Crate(testExt.Crate).Name != "test" || !sess.Graph.Crate(testExt.Crate).IsSysroot {
		t.Errorf("root lacks the sysroot test crate: %+v", root.Externs)
	}
	for _, x := range sess.Graph.Crate(testExt.Crate).Externs {
		if x.Name == "getopts" && sess.Graph.Crate(x.Crate).Name != "getopts" {
			t.Errorf("test's getopts extern %+v", x)
		}
	}
	unwind, _ := NewSession(append(args, "-Cpanic=unwind"), nil, dir)
	if unwind.Opts.PanicAbortTests || unwind.Opts.Panic != session.PanicUnwind {
		t.Errorf("-Cpanic=unwind test build: %+v", unwind.Opts)
	}
	_, out, _ := runInvocation(t, dir, nil, "lib.rs", "--crate-type", "lib", "--test", "--print", "file-names", "-C", "extra-filename=-x")
	if out != "lib-x\n" {
		t.Errorf("--test file-names %q", out)
	}
	code, _, stderr := runInvocation(t, dir, nil, args...)
	if code == 0 || !strings.Contains(stderr, errNoPipeline) {
		t.Errorf("--test compile: %d %s", code, stderr)
	}
}

func TestThreadLocalSwitchAndTimings(t *testing.T) {
	has := func(out string) bool { return strings.Contains(out, "\ntarget_thread_local\n") }
	_, out, _ := runInvocation(t, "/", nil, "--print", "cfg", "--target", TargetTuple)
	if has(out) != DefaultTargetThreadLocal {
		t.Errorf("default --print cfg: target_thread_local=%v", has(out))
	}
	_, out, _ = runInvocation(t, "/", nil, "--print", "cfg", "-Zgorustc-target-thread-local")
	if !has(out) {
		t.Errorf("-Z gorustc-target-thread-local not applied")
	}
	_, out, _ = runInvocation(t, "/", []string{"GORUSTC_TARGET_THREAD_LOCAL=1"}, "--print", "cfg")
	if !has(out) {
		t.Errorf("GORUSTC_TARGET_THREAD_LOCAL=1 not applied")
	}
	_, out, _ = runInvocation(t, "/", []string{"GORUSTC_TARGET_THREAD_LOCAL=1"}, "--print", "cfg", "-Zgorustc-target-thread-local=no")
	if has(out) {
		t.Errorf("explicit =no must win over the environment")
	}
	if code, _, _ := runInvocation(t, "/", []string{"GORUSTC_TARGET_THREAD_LOCAL=maybe"}, "--print", "cfg"); code == 0 {
		t.Errorf("bad env value accepted")
	}

	if _, err := os.Stat(filepath.Join(libraryDir(toolchainDir()), "std", "src", "lib.rs")); err != nil {
		t.Skip("toolchain sources not installed")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "lib.rs"), nil, 0o666)
	sess, err := NewSession([]string{"lib.rs", "--crate-type", "lib"}, []string{"GORUSTC_TARGET_THREAD_LOCAL=1", "GORUSTC_TIME_PASSES=1"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range sess.Graph.Crates {
		if !c.Cfg.HasName("target_thread_local") {
			t.Errorf("%s lacks target_thread_local", c.Name)
		}
	}
	if sess.Timings == nil {
		t.Fatalf("GORUSTC_TIME_PASSES=1 did not enable timings")
	}
	done := sess.Timings.Start("phase")
	_ = make([]byte, 1<<20)
	done()
	sess.Timings.Start("phase")()
	var b strings.Builder
	sess.Timings.Report(&b)
	rep := b.String()
	if !strings.Contains(rep, "load crate graph\n") || !strings.Contains(rep, "phase (x2)\n") || !strings.Contains(rep, "total\n") {
		t.Errorf("timings report:\n%s", rep)
	}
	var none *session.Timings
	none.Start("x")()
	none.Report(&b)

	code, _, stderr := runInvocation(t, dir, nil, "lib.rs", "-Zgorustc-time-passes", "-Zgorustc-dump-graph")
	if code != 0 || !strings.Contains(stderr, "load crate graph") || !strings.Contains(stderr, "total") {
		t.Errorf("-Zgorustc-time-passes: %d %q", code, stderr)
	}
}

func TestVersionOverride(t *testing.T) {
	_, out, _ := runInvocation(t, "/", nil, "-V")
	if out != shortVersion+"\n" {
		t.Errorf("-V: %q", out)
	}
	env := []string{"RUSTC_OVERRIDE_VERSION_STRING=1.50.0"}
	_, out, _ = runInvocation(t, "/", env, "-V")
	if out != "rustc 1.50.0\n" {
		t.Errorf("-V with override: %q", out)
	}
	_, out, _ = runInvocation(t, "/", env, "-vV")
	if !strings.HasPrefix(out, "rustc 1.50.0\nbinary: rustc\n") || !strings.Contains(out, "\nrelease: 1.50.0\n") {
		t.Errorf("-vV with override: %q", out)
	}
}

func TestBuildIDAndCacheDir(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	dir, err := CacheDir("x/y")
	if err != nil || dir != filepath.Join(cache, "gorustc", "x", "y") {
		t.Fatalf("CacheDir: %s %v", dir, err)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		t.Fatalf("CacheDir did not create %s", dir)
	}
	exe := filepath.Join(t.TempDir(), "gorustc")
	os.WriteFile(exe, []byte("binary one"), 0o755)
	id1, err := computeBuildID(exe)
	if err != nil || id1 != sha256.Sum256([]byte("binary one")) {
		t.Fatalf("build id %x %v", id1, err)
	}
	memos, _ := os.ReadDir(filepath.Join(cache, "gorustc", "buildid"))
	if len(memos) != 1 {
		t.Fatalf("build id not memoized: %v", memos)
	}
	// The memo is consulted: a planted value for the same identity wins.
	planted := strings.Repeat("ab", 32)
	os.WriteFile(filepath.Join(cache, "gorustc", "buildid", memos[0].Name()), []byte(planted), 0o666)
	if id, _ := computeBuildID(exe); hex.EncodeToString(id[:]) != planted {
		t.Errorf("memo not used")
	}
	// A rebuilt binary (new contents, new mtime) gets a new id.
	os.WriteFile(exe, []byte("binary two, rebuilt"), 0o755)
	later := time.Now().Add(time.Hour)
	os.Chtimes(exe, later, later)
	if id2, _ := computeBuildID(exe); id2 != sha256.Sum256([]byte("binary two, rebuilt")) {
		t.Errorf("rebuilt binary: %x", id2)
	}
	if BuildID() != BuildID() {
		t.Errorf("BuildID not stable within a process")
	}
}

// TestLibraryOutputsFromMetadata checks the output protocol of a real
// library compile: dep-info from the expansion's DepInfo (values as seen
// then), .rmeta with its notification before the .rlib, and the
// metadata-only (`cargo check`) form.
func TestLibraryOutputsFromMetadata(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "out"), 0o777)
	os.WriteFile(filepath.Join(dir, "lib.rs"), []byte("x"), 0o666)
	os.WriteFile(filepath.Join(dir, "inc.txt"), []byte("yy"), 0o666)
	di := &session.DepInfo{Files: []string{"lib.rs", "inc.txt"}, Env: []session.EnvDep{{Name: "A", Value: "seen", Set: true}, {Name: "B"}}}
	run := func(emit string) (string, string) {
		inv := mustParse(t, "--crate-name", "l", "lib.rs", "--crate-type", "lib", "--emit="+emit, "--out-dir", "out",
			"-C", "extra-filename=-h", "--error-format=json", "--json=artifacts", "-Zchecksum-hash-algorithm=blake3")
		var e strings.Builder
		cx := &compileContext{inv: inv, stdout: io.Discard, stderr: &e, wd: dir, env: []string{"A=now"}}
		src, getenv := depInfoSources(di)
		if err := cx.writeLibraryOutputs(inv.outputFilenames(), []session.CrateType{session.CrateRlib}, src, getenv, []byte("META"), []byte("RLIB")); err != nil {
			t.Fatal(err)
		}
		d, _ := os.ReadFile(filepath.Join(dir, "out", "l-h.d"))
		return e.String(), string(d)
	}
	notes, dep := run("dep-info,metadata,link")
	var order []string
	for _, l := range strings.Split(strings.TrimSpace(notes), "\n") {
		var m map[string]string
		json.Unmarshal([]byte(l), &m)
		order = append(order, m["emit"])
	}
	if strings.Join(order, ",") != "dep-info,metadata,link" {
		t.Errorf("notification order %v", order)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "out", "libl-h.rmeta")); string(b) != "META" {
		t.Errorf("rmeta %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "out", "libl-h.rlib")); string(b) != "RLIB" {
		t.Errorf("rlib %q", b)
	}
	for _, want := range []string{"out/l-h.d: lib.rs inc.txt\n", "\n# env-dep:A=seen\n# env-dep:B\n", " file_len:2 inc.txt\n"} {
		if !strings.Contains(dep, want) {
			t.Errorf("dep-info lacks %q:\n%s", want, dep)
		}
	}
	os.Remove(filepath.Join(dir, "out", "libl-h.rlib"))
	notes, _ = run("dep-info,metadata")
	if strings.Contains(notes, `"link"`) {
		t.Errorf("metadata-only compile emitted a link artifact: %s", notes)
	}
	if _, err := os.Stat(filepath.Join(dir, "out", "libl-h.rlib")); !os.IsNotExist(err) {
		t.Errorf("metadata-only compile wrote an rlib")
	}
}
