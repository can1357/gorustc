package procmacro

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// The integration tests build testdata/testmacros.rs with the real rustc
// and run it through rust-analyzer-proc-macro-srv. They are skipped when
// the toolchain is not installed. PROCMACRO_TOOLCHAIN overrides its path.

func toolchainDir() string {
	if d := os.Getenv("PROCMACRO_TOOLCHAIN"); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu")
}

func serverPath() string {
	if p := os.Getenv("PROCMACRO_SERVER"); p != "" {
		return p
	}
	return filepath.Join(toolchainDir(), "libexec/rust-analyzer-proc-macro-srv")
}

var (
	buildOnce sync.Once
	buildDir  string
	buildLib  string
	buildErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if buildDir != "" {
		os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

// testDylib builds the test proc-macro crate once per test binary.
func testDylib(t testing.TB) string {
	t.Helper()
	rustc := filepath.Join(toolchainDir(), "bin/rustc")
	if _, err := os.Stat(rustc); err != nil {
		t.Skipf("toolchain not installed: %v", err)
	}
	if _, err := os.Stat(serverPath()); err != nil {
		t.Skipf("proc-macro server not installed: %v", err)
	}
	buildOnce.Do(func() {
		buildDir, buildErr = os.MkdirTemp("", "procmacro-test")
		if buildErr != nil {
			return
		}
		buildLib = filepath.Join(buildDir, "libtestmacros.so")
		src, _ := filepath.Abs("testdata/testmacros.rs")
		out, err := exec.Command(rustc, "--crate-type", "proc-macro", "--edition", "2021", "-o", buildLib, src).CombinedOutput()
		if err != nil {
			buildErr = fmt.Errorf("rustc: %v\n%s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return buildLib
}

// testEnv is the server base environment: the test process's minus the
// variable the env tests set per request.
func testEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PM_TEST_VAR=") {
			env = append(env, kv)
		}
	}
	return env
}

func newTestPool(t testing.TB, n int, opts PoolOptions) (*Pool, *Library) {
	t.Helper()
	path := testDylib(t)
	if opts.Env == nil {
		opts.Env = testEnv()
	}
	p := NewPoolWithOptions(serverPath(), n, opts)
	t.Cleanup(func() { p.Close() })
	lib, err := p.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return p, lib
}

// pids returns the process ids of the live shared servers.
func (p *Pool) pids() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []int
	for srv := range p.shared {
		if srv.dead == nil {
			out = append(out, srv.cmd.Process.Pid)
		}
	}
	slices.Sort(out)
	return out
}

func text(s syntax.TokenStream) string { return s.String() }

func mustExpand(t testing.TB, lib *Library, req ExpandRequest) syntax.TokenStream {
	t.Helper()
	res, err := lib.Expand(req)
	if err != nil {
		t.Fatalf("expand %s: %v", req.Macro, err)
	}
	return res.Output
}

func TestListMacros(t *testing.T) {
	for _, proto := range []Protocol{ProtocolAuto, ProtocolJSON} {
		p, lib := newTestPool(t, 1, PoolOptions{Protocol: proto})
		want := map[string]MacroKind{
			"Describe": MacroDerive, "wrap": MacroAttr, "identity_attr": MacroAttr, "identity": MacroBang,
			"rebuild": MacroBang, "reverse": MacroBang, "spans": MacroBang, "join2": MacroBang,
			"env_info": MacroBang, "boom": MacroBang, "slow": MacroBang, "noisy": MacroBang,
			"stringify_pm": MacroBang, "show": MacroBang, "record": MacroAttr, "require": MacroAttr,
			"recorded": MacroBang, "abort_process": MacroBang, "register": MacroAttr, "entropy": MacroBang,
		}
		got := map[string]MacroKind{}
		for _, m := range lib.Macros() {
			got[m.Name] = m.Kind
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%v: macros = %v, want %v", proto, got, want)
		}
		if proto == ProtocolAuto && p.Protocol() != ProtocolPostcard {
			t.Errorf("negotiated %v, want postcard", p.Protocol())
		}
		if _, err := p.Load("/nonexistent/libnothing.so"); err == nil {
			t.Errorf("%v: loading a missing library succeeded", proto)
		}
	}
}

const deriveSource = `#[describe(x)]
pub struct Foo<'a, T: Clone, const N: usize> where T: Copy {
    pub a: &'a T,
    b: [u8; N],
    r#type: Vec<Option<T>>,
}`

func TestDerive(t *testing.T) {
	_, lib := newTestPool(t, 1, PoolOptions{})
	sm := base.NewSourceMap()
	_, in := newTestFile(t, sm, "/src/lib.rs", deriveSource)
	cs := base.Span{Lo: 1, Hi: 7, Ctxt: 4}
	out := mustExpand(t, lib, ExpandRequest{Macro: "Describe", Kind: MacroDerive, Input: in, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm})
	want := `impl <'a, T : Clone, const N : usize > Describe for Foo <'a, T, N >
{ fn describe() -> &'static str { "Foo: a, b, r#type" } }`
	if got := text(out); got != want {
		t.Errorf("derive output:\n%s\nwant:\n%s", got, want)
	}
	// Everything came from TokenStream::from_str: call-site spans.
	walk(out, func(tt *syntax.TokenTree) {
		if tt.Group == nil && tt.Token.Span != cs {
			t.Errorf("token %s has span %+v, want call site", syntax.TokenKindString(tt.Token), tt.Token.Span)
		}
	})
}

func walk(s syntax.TokenStream, f func(*syntax.TokenTree)) {
	for i := range s.Trees() {
		tt := s.Get(i)
		f(tt)
		if tt.Group != nil {
			walk(tt.Group.Stream, f)
		}
	}
}

func TestAttributeWrap(t *testing.T) {
	_, lib := newTestPool(t, 1, PoolOptions{})
	sm := base.NewSourceMap()
	_, attr := newTestFile(t, sm, "/a.rs", "tag")
	_, item := newTestFile(t, sm, "/b.rs", "fn f() -> i32 { 1 + 2 }")
	cs := base.Span{Lo: 1, Hi: 3}
	out := mustExpand(t, lib, ExpandRequest{Macro: "wrap", Kind: MacroAttr, Input: item, Attr: attr, CallSite: cs, DefSite: cs, MixedSite: cs})
	if got, want := text(out), `fn f() -> i32 { let __tag = "tag"; let __r = { 1 + 2 }; __r }`; got != want {
		t.Errorf("wrap output %q, want %q", got, want)
	}
	// The original tokens keep their spans: `fn f() -> i32` and the body.
	trees := out.Trees()
	for i := 0; i < 4; i++ {
		if d := diffStreams("", out.Slice(i, i+1), expectedRoundTrip(item.Slice(i, i+1))); d != "" {
			t.Errorf("prefix token %d: %s", i, d)
		}
	}
	body := trees[len(trees)-1].Group.Stream.Trees()
	var orig *syntax.TokenTree
	for i := range body {
		if body[i].Group != nil {
			orig = &body[i]
		}
	}
	origBody := item.Get(item.Len() - 1)
	if orig == nil || orig.Group.DSpan != origBody.Group.DSpan || diffStreams("", orig.Group.Stream, expectedRoundTrip(origBody.Group.Stream)) != "" {
		t.Errorf("wrapped body lost its spans")
	}
}

// TestIdentityRoundTrip checks that tokens a macro passes through come back
// with the kinds, spacing and spans rustc gives them.
func TestIdentityRoundTrip(t *testing.T) {
	for _, proto := range []Protocol{ProtocolPostcard, ProtocolJSON} {
		_, lib := newTestPool(t, 1, PoolOptions{Protocol: proto})
		sm := base.NewSourceMap()
		sm.AddFile("/pad.rs", []byte("pad"), 0, base.Edition2021)
		_, in := newTestFile(t, sm, "/src/lib.rs", richSource)
		// Tokens with a hygiene context and from a second file, `$crate`,
		// and invisible groups (metavariable and proc-macro origin, empty).
		_, in2 := newTestFile(t, sm, "/src/other.rs", "other::path<'x> += 1u8")
		var b syntax.TokenStreamBuilder
		for _, tt := range in2.Trees() {
			tt.Token.Span.Ctxt = 42
			b.Push(tt)
		}
		b.Push(syntax.TokenAlone(syntax.NewIdentToken("$crate", syntax.IdentNormal, base.Span{Lo: 2, Hi: 3, Ctxt: 8})))
		b.PushStream(mvGroup(t, sm, "a * b", syntax.MetaVarExpr))
		pmNone := syntax.Delimiter{Kind: syntax.DelimInvisible, Origin: syntax.InvisibleOrigin{ProcMacro: true}}
		b.Push(syntax.NewDelimitedTree(syntax.DelimSpan{Open: base.Span{Lo: 2, Hi: 2}, Close: base.Span{Lo: 3, Hi: 3}}, syntax.DelimSpacing{}, pmNone, syntax.TokenStream{}))
		in = syntax.Concat(in, b.Build())
		cs := base.Span{Lo: 1, Hi: 4, Ctxt: 3}
		want := expectedRoundTrip(in)
		out := mustExpand(t, lib, ExpandRequest{Macro: "identity", Kind: MacroBang, Input: in, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm})
		if d := diffStreams("", out, want); d != "" {
			t.Errorf("%v identity: %s", proto, d)
		}
		// `Group::set_span(g.span())` gives both delimiters the entire span.
		out = mustExpand(t, lib, ExpandRequest{Macro: "rebuild", Kind: MacroBang, Input: in, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm})
		if d := diffStreams("", out, respanGroups(want)); d != "" {
			t.Errorf("%v rebuild: %s", proto, d)
		}
		out = mustExpand(t, lib, ExpandRequest{Macro: "identity_attr", Kind: MacroAttr, Input: in, Attr: in2, CallSite: cs, DefSite: cs, MixedSite: cs})
		if d := diffStreams("", out, want); d != "" {
			t.Errorf("%v identity_attr: %s", proto, d)
		}
		// Empty input.
		out = mustExpand(t, lib, ExpandRequest{Macro: "identity", Kind: MacroBang, CallSite: cs, DefSite: cs, MixedSite: cs})
		if !out.IsEmpty() {
			t.Errorf("identity of empty input = %q", text(out))
		}
		// A lone group (visible or invisible) survives as a group.
		for _, single := range []syntax.TokenStream{in.Slice(in.Len()-1, in.Len()), mvGroup(t, sm, "x + 1", syntax.MetaVarExpr)} {
			out = mustExpand(t, lib, ExpandRequest{Macro: "identity", Kind: MacroBang, Input: single, CallSite: cs, DefSite: cs, MixedSite: cs})
			if d := diffStreams("", out, expectedRoundTrip(single)); d != "" {
				t.Errorf("%v single group: %s", proto, d)
			}
		}
	}
}

// mvGroup lexes src into an invisible metavariable group.
func mvGroup(t testing.TB, sm *base.SourceMap, src string, tag syntax.MetaVarTag) syntax.TokenStream {
	f, s := newTestFile(t, sm, "/mv.rs", src)
	d := syntax.Delimiter{Kind: syntax.DelimInvisible, Origin: syntax.InvisibleOrigin{MetaVar: syntax.MetaVarKind{Tag: tag}}}
	sp := base.Span{Lo: f.Start, Hi: f.End()}
	return syntax.NewTokenStream([]syntax.TokenTree{syntax.NewDelimitedTree(syntax.DelimSpanFromSingle(sp), syntax.DelimSpacing{}, d, s)})
}

// respanGroups sets every group's delimiter spans to its entire span.
func respanGroups(s syntax.TokenStream) syntax.TokenStream {
	out := append([]syntax.TokenTree(nil), s.Trees()...)
	for i := range out {
		if g := out[i].Group; g != nil {
			out[i] = syntax.NewDelimitedTree(syntax.DelimSpanFromSingle(g.DSpan.Entire()), g.Spacing, g.Delim, respanGroups(g.Stream))
		}
	}
	return syntax.NewTokenStream(out)
}

func TestReverse(t *testing.T) {
	_, lib := newTestPool(t, 1, PoolOptions{})
	sm := base.NewSourceMap()
	_, in := newTestFile(t, sm, "/r.rs", "a b (c d) 'x 1 >>= ::")
	out := mustExpand(t, lib, ExpandRequest{Macro: "reverse", Kind: MacroBang, Input: in})
	// `'x` is two trees for the macro: reversed it is `x '`; `>>=` and
	// `::` are single-char puncts reversed individually and re-glued
	// where their (reversed) jointness allows: `:`(alone) `:`(joint) `=`
	// (no `:=` token), `>`(joint) `>`(joint) -> `>>`.
	if got, want := text(out), ": := >>1 x '(c d) b a"; got != want {
		t.Errorf("reverse = %q, want %q", got, want)
	}
}

func TestSpanClasses(t *testing.T) {
	_, lib := newTestPool(t, 1, PoolOptions{})
	sm := base.NewSourceMap()
	call, _ := newTestFile(t, sm, "/src/main.rs", "spans!(first \"lit\" last)")
	def, _ := newTestFile(t, sm, "/macros/lib.rs", "pub fn spans() {}")
	_, in := newTestFile(t, sm, "/src/input.rs", "first \"literal\" last")
	cs := base.Span{Lo: call.Start, Hi: call.End(), Ctxt: 11}
	ds := base.Span{Lo: def.Start + 7, Hi: def.Start + 12, Ctxt: 12}
	ms := base.Span{Lo: call.Start, Hi: call.End(), Ctxt: 13}
	out := mustExpand(t, lib, ExpandRequest{Macro: "spans", Kind: MacroBang, Input: in, CallSite: cs, DefSite: ds, MixedSite: ms, Sources: sm})
	first, lit, last := in.Get(0).Token.Span, in.Get(1).Token.Span, in.Get(2).Token.Span
	want := map[string]base.Span{
		"call":      cs,
		"mixed":     ms,
		"def":       ds,
		"joined":    {Lo: first.Lo, Hi: last.Hi},
		"resolved":  first.WithCtxt(ms.Ctxt),
		"located":   cs.WithCtxt(first.Ctxt),
		"start":     {Lo: first.Lo, Hi: first.Lo},
		"end":       {Lo: last.Hi, Hi: last.Hi},
		"callstart": {Lo: cs.Lo, Hi: cs.Lo, Ctxt: cs.Ctxt},
		"callend":   {Lo: cs.Hi, Hi: cs.Hi, Ctxt: cs.Ctxt},
		"source":    first,
		"sub":       {Lo: lit.Lo + 1, Hi: lit.Lo + 3},
	}
	trees := out.Trees()
	seen := 0
	for _, tt := range trees {
		if tt.Group != nil || tt.Token.Kind != syntax.TokIdent {
			continue
		}
		name := tt.Token.Name()
		w, ok := want[name]
		if !ok {
			t.Errorf("unexpected ident %s", name)
			continue
		}
		seen++
		if tt.Token.Span != w {
			t.Errorf("%s: span %+v, want %+v", name, tt.Token.Span, w)
		}
	}
	if seen != len(want) {
		t.Errorf("saw %d of %d idents in %q", seen, len(want), text(out))
	}
	tail := trees[len(trees)-4:]
	// Punct('+', Joint, mixed) + Punct('=', Alone, call) glue to `+=`.
	if tok := tail[0].Token; tok.Kind != syntax.TokPlusEq || tok.Span != ms.To(cs) || tail[0].Spacing != syntax.SpacingAlone {
		t.Errorf("glued += = %s %+v", treeDesc(&tail[0]), tok.Span)
	}
	if tok := tail[1].Token; tok.Kind != syntax.TokLiteral || tok.Lit() != (syntax.Lit{Kind: syntax.LitInteger, Symbol: "7", Suffix: "u8"}) || tok.Span != ds {
		t.Errorf("7u8 = %s", treeDesc(&tail[1]))
	}
	// A negative literal becomes `-` (JointHidden) and `5`.
	if tok := tail[2].Token; tok.Kind != syntax.TokMinus || tail[2].Spacing != syntax.SpacingJointHidden || tok.Span != cs {
		t.Errorf("minus = %s", treeDesc(&tail[2]))
	}
	if tok := tail[3].Token; tok.Kind != syntax.TokLiteral || tok.Lit().Symbol != "5" || tok.Span != cs {
		t.Errorf("5 = %s", treeDesc(&tail[3]))
	}
}

func TestJoin(t *testing.T) {
	_, lib := newTestPool(t, 1, PoolOptions{})
	sm := base.NewSourceMap()
	_, a := newTestFile(t, sm, "/a.rs", "x y")
	_, b := newTestFile(t, sm, "/b.rs", "z")
	cs := base.Span{Lo: 1, Hi: 2}
	out := mustExpand(t, lib, ExpandRequest{Macro: "join2", Kind: MacroBang, Input: a, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm})
	if tok := out.Get(0).Token; tok.Name() != "joined" || tok.Span != a.Get(0).Token.Span.To(a.Get(1).Token.Span) {
		t.Errorf("same-file join = %s", treeDesc(out.Get(0)))
	}
	cross := syntax.Concat(a.Slice(0, 1), b)
	out = mustExpand(t, lib, ExpandRequest{Macro: "join2", Kind: MacroBang, Input: cross, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm})
	if tok := out.Get(0).Token; tok.Name() != "nojoin" {
		t.Errorf("cross-file join = %s", treeDesc(out.Get(0)))
	}
}

// unescapeLit returns the value of a string literal token.
func unescapeLit(t testing.TB, tok syntax.Token) string {
	t.Helper()
	var sb strings.Builder
	syntax.UnescapeStr(tok.Lit().Symbol, func(_, _ int, c rune, err syntax.EscapeError) {
		if err.IsFatal() {
			t.Fatalf("bad escape in %q", tok.Lit().Symbol)
		}
		sb.WriteRune(c)
	})
	return sb.String()
}

func envInfo(t testing.TB, lib *Library, req ExpandRequest) map[string]string {
	t.Helper()
	req.Macro, req.Kind = "env_info", MacroBang
	out := mustExpand(t, lib, req)
	m := map[string]string{}
	for _, tt := range out.Trees() {
		k, v, _ := strings.Cut(unescapeLit(t, tt.Token), "=")
		m[k] = v
	}
	return m
}

func TestEnvAndLocation(t *testing.T) {
	p, lib := newTestPool(t, 2, PoolOptions{})
	sm := base.NewSourceMap()
	src := "fn main() {\n    let x = 1;\n    /* é */ env_info!(first second);\n}\n"
	f := sm.AddFile("/proj/src/main.rs", []byte(src), 0, base.Edition2021)
	off := strings.Index(src, "env_info!")
	cs := base.Span{Lo: f.Start + base.Pos(off), Hi: f.Start + base.Pos(strings.Index(src, ";\n}")), Ctxt: 2}
	argOff := strings.Index(src, "first")
	first := base.Span{Lo: f.Start + base.Pos(argOff), Hi: f.Start + base.Pos(argOff+5)}
	in := syntax.NewTokenStream([]syntax.TokenTree{syntax.TokenAlone(syntax.NewIdentToken("first", syntax.IdentNormal, first))})
	dirA, dirB := t.TempDir(), t.TempDir()

	var wg sync.WaitGroup
	results := make([]map[string]string, 8)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dir := dirA
			if i%2 == 1 {
				dir = dirB
			}
			results[i] = envInfo(t, lib, ExpandRequest{Input: in, Env: []EnvVar{{"PM_TEST_VAR", fmt.Sprint("value", i)}}, Cwd: dir, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm})
		}()
	}
	wg.Wait()
	for i, r := range results {
		dir := dirA
		if i%2 == 1 {
			dir = dirB
		}
		if r["var"] != fmt.Sprint("value", i) || r["cwd"] != dir {
			t.Errorf("request %d saw var=%q cwd=%q", i, r["var"], r["cwd"])
		}
	}
	r := results[0]
	// Column 13 in characters (the line has a two-byte é before it).
	wantInfo := map[string]string{
		"file": "/proj/src/main.rs", "local": `Some("/proj/src/main.rs")`, "line": "3", "col": "13",
		"firstline": "3", "firstcol": "23", "src": `Some("first")`,
		"bytes": fmt.Sprintf("%d..%d", argOff, argOff+5),
	}
	for k, v := range wantInfo {
		if r[k] != v {
			t.Errorf("%s = %q, want %q", k, r[k], v)
		}
	}
	// Variables do not leak into later requests on any server.
	for range p.n * 2 {
		if r := envInfo(t, lib, ExpandRequest{Input: in, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm}); r["var"] != "<unset>" {
			t.Errorf("PM_TEST_VAR leaked: %q", r["var"])
		}
	}
	// Without a source map the location queries fail loudly.
	pids := p.pids()
	_, err := lib.Expand(ExpandRequest{Macro: "env_info", Kind: MacroBang, Input: in, CallSite: cs, DefSite: cs, MixedSite: cs})
	if err == nil || !strings.Contains(err.Error(), "needs a source map") {
		t.Errorf("env_info without sources: %v", err)
	}
	// A cancelled sub-request fails only that expansion.
	for range p.n * 2 {
		envInfo(t, lib, ExpandRequest{Input: in, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm})
	}
	if after := p.pids(); fmt.Sprint(after) != fmt.Sprint(pids) {
		t.Errorf("servers restarted after a cancelled sub-request: %v -> %v", pids, after)
	}
}

func TestPanic(t *testing.T) {
	for _, proto := range []Protocol{ProtocolPostcard, ProtocolJSON} {
		_, lib := newTestPool(t, 1, PoolOptions{Protocol: proto})
		_, err := lib.Expand(ExpandRequest{Macro: "boom", Kind: MacroBang})
		var pe *PanicError
		if !errors.As(err, &pe) || !strings.Contains(pe.Message, "boom: the macro exploded") {
			t.Errorf("%v: boom error = %v", proto, err)
		}
		// The server survives a panic.
		if _, err := lib.Expand(ExpandRequest{Macro: "identity", Kind: MacroBang}); err != nil {
			t.Errorf("%v: after panic: %v", proto, err)
		}
		if _, err := lib.Expand(ExpandRequest{Macro: "nonexistent", Kind: MacroBang}); err == nil {
			t.Errorf("%v: unknown macro accepted", proto)
		}
	}
}

func TestConcurrent(t *testing.T) {
	p, lib := newTestPool(t, 4, PoolOptions{})
	sm := base.NewSourceMap()
	_, derive := newTestFile(t, sm, "/d.rs", deriveSource)
	_, rev := newTestFile(t, sm, "/r.rs", "a b c")
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var req ExpandRequest
			var want string
			if i%2 == 0 {
				req = ExpandRequest{Macro: "Describe", Kind: MacroDerive, Input: derive}
				want = `"Foo: a, b, r#type"`
			} else {
				req = ExpandRequest{Macro: "reverse", Kind: MacroBang, Input: rev}
				want = "c b a"
			}
			res, err := lib.Expand(req)
			if err != nil {
				errs <- err
				return
			}
			if !strings.Contains(text(res.Output), want) {
				errs <- fmt.Errorf("request %d: %q", i, text(res.Output))
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if n := len(p.pids()); n < 2 {
		t.Errorf("only %d servers ran", n)
	}
}

func TestKillRecovery(t *testing.T) {
	p, lib := newTestPool(t, 1, PoolOptions{})
	sm := base.NewSourceMap()
	_, ms := newTestFile(t, sm, "/s.rs", "3000")
	before := p.pids()
	if len(before) != 1 {
		t.Fatalf("pids %v", before)
	}
	done := make(chan error)
	go func() {
		_, err := lib.Expand(ExpandRequest{Macro: "slow", Kind: MacroBang, Input: ms})
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	syscall.Kill(before[0], syscall.SIGKILL)
	err := <-done
	var se *ServerError
	if !errors.As(err, &se) || !strings.Contains(se.Error(), "killed") {
		t.Fatalf("expansion on killed server: %v", err)
	}
	// The next request gets a fresh server.
	if _, err := lib.Expand(ExpandRequest{Macro: "identity", Kind: MacroBang}); err != nil {
		t.Fatalf("after kill: %v", err)
	}
	if after := p.pids(); len(after) != 1 || after[0] == before[0] {
		t.Errorf("server not replaced: %v -> %v", before, after)
	}
	// Closing the pool kills the servers.
	pid := p.pids()[0]
	p.Close()
	time.Sleep(100 * time.Millisecond)
	if err := syscall.Kill(pid, 0); err == nil {
		// The zombie is reaped by the wait goroutine; give it a moment.
		time.Sleep(500 * time.Millisecond)
		if err := syscall.Kill(pid, 0); err == nil {
			t.Errorf("server %d survived Close", pid)
		}
	}
	if _, err := lib.Expand(ExpandRequest{Macro: "identity", Kind: MacroBang}); !errors.Is(err, ErrPoolClosed) {
		t.Errorf("expand on closed pool: %v", err)
	}
}

type syncBuf struct {
	mu sync.Mutex
	sb strings.Builder
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.Write(p)
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sb.String()
}

func TestMacroOutputStreams(t *testing.T) {
	for _, proto := range []Protocol{ProtocolPostcard, ProtocolJSON} {
		var stdout, stderr syncBuf
		_, lib := newTestPool(t, 1, PoolOptions{Protocol: proto, Stdout: &stdout, Stderr: &stderr})
		for range 3 {
			out := mustExpand(t, lib, ExpandRequest{Macro: "noisy", Kind: MacroBang})
			if text(out) != "printed" {
				t.Errorf("%v: noisy = %q", proto, text(out))
			}
		}
		if got := strings.Count(stdout.String(), "hello from a noisy macro\n"); got != 3 {
			t.Errorf("%v: stdout = %q", proto, stdout.String())
		}
		if got := strings.Count(stderr.String(), "noisy macro stderr\n"); got != 3 {
			t.Errorf("%v: stderr = %q", proto, stderr.String())
		}
	}
}

type fakeResolver struct{ parent base.Span }

func (r fakeResolver) ParentCallsite(sp base.Span) (base.Span, bool) { return r.parent, true }
func (r fakeResolver) SourceCallsite(sp base.Span) base.Span         { return r.parent }

func TestHygieneQueries(t *testing.T) {
	_, lib := newTestPool(t, 1, PoolOptions{})
	tok := syntax.NewIdentToken("first", syntax.IdentNormal, base.Span{Lo: 10, Hi: 15, Ctxt: 5})
	in := syntax.TokenStreamAlone(tok)
	cs := base.Span{Lo: 1, Hi: 2}
	// Non-root context without a resolver fails loudly.
	_, err := lib.Expand(ExpandRequest{Macro: "spans", Kind: MacroBang, Input: in, CallSite: cs, DefSite: cs, MixedSite: cs})
	if err == nil || !strings.Contains(err.Error(), "hygiene resolver") {
		t.Errorf("source() without resolver: %v", err)
	}
	parent := base.Span{Lo: 100, Hi: 120, Ctxt: 1}
	out := mustExpand(t, lib, ExpandRequest{Macro: "spans", Kind: MacroBang, Input: in, CallSite: cs, DefSite: cs, MixedSite: cs, Resolver: fakeResolver{parent}})
	for _, tt := range out.Trees() {
		if tt.Token.Name() == "source" && tt.Token.Span != parent {
			t.Errorf("source() = %+v, want %+v", tt.Token.Span, parent)
		}
	}
}

// TestDifferentialTokenView compares the token trees a macro observes when
// run through this package with what it observes under rustc for the same
// source text: the `show` macro describes its input, rustc compiles a
// program printing that description.
func TestDifferentialTokenView(t *testing.T) {
	lib := testDylib(t)
	dir := t.TempDir()
	src := "const S: &str = testmacros::show!(\n" + richSource + ");\nfn main() { print!(\"{}\", S) }\n"
	if err := os.WriteFile(filepath.Join(dir, "main.rs"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	rustc := filepath.Join(toolchainDir(), "bin/rustc")
	bin := filepath.Join(dir, "main")
	if out, err := exec.Command(rustc, "--edition", "2021", "--extern", "testmacros="+lib, "-o", bin, filepath.Join(dir, "main.rs")).CombinedOutput(); err != nil {
		t.Fatalf("rustc: %v\n%s", err, out)
	}
	want, err := exec.Command(bin).Output()
	if err != nil || len(want) < 100 {
		t.Fatalf("oracle output %q, %v", want, err)
	}
	_, l := newTestPool(t, 1, PoolOptions{})
	sm := base.NewSourceMap()
	_, in := newTestFile(t, sm, "/src/main.rs", richSource)
	out := mustExpand(t, l, ExpandRequest{Macro: "show", Kind: MacroBang, Input: in})
	if got := unescapeLit(t, out.Get(0).Token); got != string(want) {
		gw, ww := strings.Fields(got), strings.Fields(string(want))
		for i := range min(len(gw), len(ww)) {
			if gw[i] != ww[i] {
				t.Fatalf("token view differs at item %d: got %q, rustc %q\ngot:   %s\nrustc: %s", i, gw[i], ww[i], got, want)
			}
		}
		t.Fatalf("token view differs:\ngot:   %s\nrustc: %s", got, want)
	}
}
