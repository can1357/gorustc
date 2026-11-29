package expand

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/procmacro"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

var update = flag.Bool("update", false, "regenerate golden files with the real rustc")

// toolchain returns the reference rustc toolchain directory.
func toolchain() string {
	if tc := os.Getenv("TC"); tc != "" {
		return tc
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu")
}

// testCfg is the cfg set tests use; goldens are produced by rustc with
// the same `--cfg` flags (see rustcExpanded), and tests only use
// predicates on which gorustc's target cfgs agree with rustc's.
func testCfg(extra ...session.Cfg) *session.CfgSet {
	s := session.NewCfgSet(
		session.Cfg{Name: "unix"},
		session.Cfg{Name: "target_os", Value: "linux", HasValue: true},
		session.Cfg{Name: "target_family", Value: "unix", HasValue: true},
		session.Cfg{Name: "target_arch", Value: "x86_64", HasValue: true},
		session.Cfg{Name: "target_pointer_width", Value: "64", HasValue: true},
		session.Cfg{Name: "target_endian", Value: "little", HasValue: true},
		session.Cfg{Name: "target_env", Value: "gnu", HasValue: true},
		session.Cfg{Name: "target_vendor", Value: "unknown", HasValue: true},
		session.Cfg{Name: "debug_assertions"},
		session.Cfg{Name: "feature", Value: "a", HasValue: true},
		session.Cfg{Name: "feature", Value: "b", HasValue: true},
		session.Cfg{Name: "foo"},
	)
	for _, c := range extra {
		s.Add(c)
	}
	return s
}

// rustcCfgFlags are the `--cfg` flags matching testCfg's non-target atoms.
var rustcCfgFlags = []string{"--cfg", `feature="a"`, "--cfg", `feature="b"`, "--cfg", "foo"}

// rustcExpanded runs `rustc -Zunpretty=expanded` on file.
func rustcExpanded(t testing.TB, file string, edition string, extra ...string) string {
	return rustcExpandedIn(t, filepath.Dir(file), file, edition, extra...)
}

// rustcExpandedIn runs `rustc -Zunpretty=expanded` on file (as given) in
// directory dir.
func rustcExpandedIn(t testing.TB, dir, file string, edition string, extra ...string) string {
	args := append([]string{"-Zunpretty=expanded", "--edition", edition, "--crate-type", "lib"}, rustcCfgFlags...)
	args = append(args, extra...)
	args = append(args, file)
	cmd := exec.Command(filepath.Join(toolchain(), "bin/rustc"), args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		msg := ""
		if ee, ok := err.(*exec.ExitError); ok {
			msg = string(ee.Stderr)
		}
		t.Fatalf("rustc %v: %v\n%s", args, err, msg)
	}
	return string(out)
}

// testCrate describes a test crate.
type testCrate struct {
	root       string
	edition    base.Edition
	cfg        *session.CfgSet
	shouldTest bool
	types      []session.CrateType
	env        map[string]string
	setup      func(r *fakeResolver)
	name       string
	workDir    string
	pmSession  *procmacro.Session
	// rootName is the root as given to rustc (default: relative to
	// workDir); remap are `--remap-path-prefix` pairs.
	rootName string
	remap    []session.RemapPrefix
	// num is the crate's number and sm a source map shared with other
	// test crates (default: crate 0 in a fresh source map).
	num base.CrateNum
	sm  *base.SourceMap
	// inspect, if set, receives the crate's ExtCtxt before expansion.
	inspect func(*ExtCtxt)
	// prepare, if set, sees the parsed crate before expansion.
	prepare func(*syntax.Crate)
	// skeleton parses in skeleton mode (Config.LazyBodies).
	skeleton bool
	// configure, if set, adjusts the expansion config.
	configure func(*Config)
}

// expandFile parses and expands the crate rooted at tc.root with the fake
// resolver and returns the expansion result, the source map and the
// resolver.
func expandFile(t testing.TB, tc testCrate) (*Result, *base.SourceMap, *fakeResolver, error) {
	t.Helper()
	sm := tc.sm
	if sm == nil {
		sm = base.NewSourceMap()
	}
	sess := syntax.NewParseSess(sm)
	sess.DefaultEdition = tc.edition
	if tc.cfg == nil {
		tc.cfg = testCfg()
	}
	workDir := tc.workDir
	if workDir == "" {
		workDir = filepath.Dir(tc.root)
	}
	types := tc.types
	if types == nil {
		types = []session.CrateType{session.CrateRlib}
	}
	name := tc.name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(tc.root), ".rs")
	}
	krate := &session.Crate{Num: tc.num, Name: name, RootFile: tc.root, Edition: tc.edition, Cfg: tc.cfg,
		WorkDir: workDir, Env: tc.env, Types: types}
	rootName := tc.rootName
	if rootName == "" {
		rootName, _ = filepath.Rel(workDir, tc.root)
	}
	krate.RootFileName = rootName
	krate.RemapPathPrefix = tc.remap
	f, err := sm.LoadNamedFile(RootDisplayName(krate), tc.root, tc.num, tc.edition)
	if err != nil {
		t.Fatal(err)
	}
	var ast *syntax.Crate
	if tc.skeleton {
		ast, err = syntax.ParseFileSkeleton(sess, f)
	} else {
		ast, err = syntax.ParseFile(sess, f)
	}
	if err != nil {
		return nil, sm, nil, err
	}
	if tc.prepare != nil {
		tc.prepare(ast)
	}
	r := newFakeResolver(t, krate)
	if tc.setup != nil {
		tc.setup(r)
	}
	pre, err := PreConfigureAttrs(sess, krate, ast.Attrs)
	if err != nil {
		return nil, sm, r, err
	}
	cfg := Config{Sess: sess, Crate: krate, Resolver: r, ShouldTest: tc.shouldTest, ProcMacroSession: tc.pmSession,
		LazyBodies: tc.skeleton}
	if tc.configure != nil {
		tc.configure(&cfg)
	}
	res, err := configureAndExpand(cfg, ast, pre, tc.inspect)
	return res, sm, r, err
}

// printExpanded renders an expanded crate as `-Zunpretty=expanded`.
func printExpanded(res *Result, sm *base.SourceMap, root string) string {
	var file *base.SourceFile
	if f := sm.File(res.Crate.Spans.InnerSpan.Lo); f != nil {
		file = f
	}
	krate := res.Crate
	if !syntax.ContainsAttrName(krate.Attrs, "no_core") {
		// rustc fakes up `#![feature(prelude_import)]` when printing.
		g := &syntax.AttrIdGenerator{}
		c := *krate
		c.Attrs = append([]*syntax.Attribute{syntax.MkAttrNestedWord(g, syntax.AttrInner, "feature", "prelude_import",
			base.Span{}, base.Edition2021)}, krate.Attrs...)
		krate = &c
	}
	return syntax.PrintCrate(krate, syntax.PrintCrateOptions{SourceMap: sm, File: file,
		Edition: base.Edition2021, DollarCrateName: dollarCrateName})
}

// writeTree writes files (path -> content) below dir.
func writeTree(t testing.TB, dir string, files map[string]string) {
	t.Helper()
	for p, c := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// expandSource expands a single-file crate given as source text.
func expandSource(t testing.TB, src string, setup func(*fakeResolver)) (string, *Result, *fakeResolver, error) {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "lib.rs")
	writeTree(t, dir, map[string]string{"lib.rs": src})
	res, sm, r, err := expandFile(t, testCrate{root: root, edition: base.Edition2021, setup: setup})
	if err != nil {
		return "", nil, r, err
	}
	return printExpanded(res, sm, root), res, r, nil
}

// diffLines returns a short description of the first difference.
func diffLines(want, got string) string {
	wl, gl := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range max(len(wl), len(gl)) {
		var w, g string
		if i < len(wl) {
			w = wl[i]
		}
		if i < len(gl) {
			g = gl[i]
		}
		if w != g {
			return "line " + strconv.Itoa(i+1) + ":\n want: " + w + "\n  got: " + g
		}
	}
	return ""
}
