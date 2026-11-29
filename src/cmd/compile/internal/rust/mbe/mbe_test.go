package mbe

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// fixture holds a source map and session for unit tests. Every snippet is
// lexed as its own source file.
type fixture struct {
	t   testing.TB
	sm  *base.SourceMap
	env *Env
	ed  base.Edition
	n   int
}

func newFixture(t testing.TB, ed base.Edition) *fixture {
	sm := base.NewSourceMap()
	sess := syntax.NewParseSess(sm)
	sess.DefaultEdition = ed
	return &fixture{t: t, sm: sm, env: &Env{Sess: sess, MetavarSpans: NewMetavarSpans()}, ed: ed}
}

func (fx *fixture) lex(src string) syntax.TokenStream {
	fx.n++
	f := fx.sm.AddFile(fmt.Sprintf("<snippet %d>", fx.n), []byte(src), 0, fx.ed)
	ts, err := syntax.LexFile(f)
	if err != nil {
		fx.t.Fatalf("lex %q: %v", src, err)
	}
	return ts
}

func (fx *fixture) compile(name, body string, macroRules bool, attrs ...*syntax.Attribute) *Macro {
	m, err := fx.tryCompile(name, body, macroRules, attrs...)
	if err != nil {
		fx.t.Fatalf("compile %s: %v", name, err)
	}
	return m
}

func (fx *fixture) tryCompile(name, body string, macroRules bool, attrs ...*syntax.Attribute) (*Macro, error) {
	ts := fx.lex(body)
	d, err := DefFromAST(&syntax.MacroDef{Body: &syntax.DelimArgs{Delim: syntax.Brace, Tokens: ts}, MacroRules: macroRules},
		name, ts.Span(), fx.ed, attrs)
	if err != nil {
		return nil, err
	}
	return Compile(d)
}

func (fx *fixture) expn(m *Macro, callSite base.Span) base.ExpnId {
	return base.NewExpn(base.ExpnData{
		Kind:         base.MacroExpnKind(base.MacroBang, m.Name()),
		CallSite:     callSite,
		DefSite:      m.DefSpan(),
		Edition:      m.Edition(),
		MacroDefId:   base.NoDef,
		ParentModule: base.NoDef,
	})
}

func (fx *fixture) str(ts syntax.TokenStream) string {
	return syntax.TTsToString(ts, fx.env.spanEdition)
}

// expand expands m on args (lexed) and returns the output and expansion.
func (fx *fixture) expand(m *Macro, args string) (syntax.TokenStream, base.ExpnId, error) {
	ts := fx.lex(args)
	expn := fx.expn(m, ts.Span())
	out, _, err := m.Expand(fx.env, expn, ts.Span(), ts)
	return out, expn, err
}

func (fx *fixture) mustExpand(m *Macro, args string) (syntax.TokenStream, base.ExpnId) {
	out, expn, err := fx.expand(m, args)
	if err != nil {
		fx.t.Fatalf("expand %s!(%s): %v", m.Name(), args, err)
	}
	return out, expn
}

// flatten returns the tokens of ts in order, descending into groups
// (delimiters included).
func flatten(ts syntax.TokenStream) []syntax.Token {
	var out []syntax.Token
	for _, tt := range ts.Trees() {
		if g := tt.Group; g != nil {
			out = append(out, g.Delim.OpenToken(g.DSpan.Open))
			out = append(out, flatten(g.Stream)...)
			out = append(out, g.Delim.CloseToken(g.DSpan.Close))
			continue
		}
		out = append(out, tt.Token)
	}
	return out
}

func findIdent(t *testing.T, ts syntax.TokenStream, name string) syntax.Token {
	t.Helper()
	for _, tok := range flatten(ts) {
		if tok.IsIdentNamed(name) {
			return tok
		}
	}
	t.Fatalf("identifier %s not found in %s", name, ts)
	return syntax.Token{}
}

func TestAttrAndDeriveRules(t *testing.T) {
	fx := newFixture(t, base.Edition2024)
	attr := fx.compile("my_attr", `
		attr() ($($item:tt)*) => { #[inline] $($item)* };
		attr($name:ident = $v:literal) ($vis:vis fn $f:ident() $body:block) => { $vis fn $f() { let $name = $v; $body } };
		unsafe attr(danger) ($($item:tt)*) => { $($item)* fn extra() {} };
		($x:expr) => { $x };`, true)
	derive := fx.compile("my_derive", `
		derive() ($(#[$m:meta])* $v:vis struct $n:ident $($rest:tt)*) => { impl Marker for $n {} };
		derive() ($v:vis enum $n:ident { $($var:ident),* $(,)? }) => { impl $n { const NAMES: &[&str] = &[$(stringify!($var)),*]; } };`, true)
	if attr.Kinds() != KindBang|KindAttr || derive.Kinds() != KindDerive {
		t.Fatalf("kinds: %v %v", attr.Kinds(), derive.Kinds())
	}
	// Expected outputs are rustc's trace_macros notes.
	attrCases := []struct {
		args, body string
		unsafe     bool
		want       string
	}{
		{"", "fn a() {}", false, "#[inline] fn a() {}"},
		{"z = 5", "pub fn b() { z }", false, "pub fn b () { let z = 5; { z } }"},
		{"danger", "fn c() {}", true, "fn c() {} fn extra() {}"},
	}
	for _, c := range attrCases {
		args, body := fx.lex(c.args), fx.lex(c.body)
		out, rule, err := attr.ExpandAttr(fx.env, fx.expn(attr, body.Span()), body.Span(), c.unsafe, args, body)
		if err != nil {
			t.Fatalf("#[my_attr(%s)]: %v", c.args, err)
		}
		if got := fx.str(out); got != c.want || attr.RuleKind(rule) != RuleAttr {
			t.Errorf("#[my_attr(%s)] %s: got %q (rule %d), want %q", c.args, c.body, got, rule, c.want)
		}
	}
	// Safety must agree with the rule.
	args, body := fx.lex("danger"), fx.lex("fn c() {}")
	if _, _, err := attr.ExpandAttr(fx.env, fx.expn(attr, body.Span()), body.Span(), false, args, body); err == nil ||
		!strings.Contains(err.Error(), "requires `unsafe`") {
		t.Errorf("missing unsafe: err = %v", err)
	}
	deriveCases := []struct{ body, want string }{
		{"#[allow(x)] pub struct S { x: u8 }", "impl Marker for S {}"},
		{"enum E { A, B, }", "impl E { const NAMES : & [& str] = & [stringify! (A), stringify! (B)]; }"},
	}
	for _, c := range deriveCases {
		body := fx.lex(c.body)
		out, _, err := derive.ExpandDerive(fx.env, fx.expn(derive, body.Span()), body.Span(), body)
		if err != nil {
			t.Fatalf("derive on %s: %v", c.body, err)
		}
		if got := fx.str(out); got != c.want {
			t.Errorf("derive on %s: got %q, want %q", c.body, got, c.want)
		}
	}
	// The bang rule is still usable, and attr rules are not tried for it.
	out, _ := fx.mustExpand(attr, "1 + 2")
	if got := fx.str(out); got != "1 + 2" {
		t.Errorf("bang rule: got %q", got)
	}
}

func TestMatchErrors(t *testing.T) {
	fx := newFixture(t, base.Edition2021)
	cases := []struct {
		body, args string
		want       string
	}{
		{"(a) => {}", "a b", "macro `m`: no rules expected the token `b`"},
		{"(a b) => {}", "a", "macro `m`: unexpected end of macro invocation"},
		{"($($i:ident)* $j:ident) => {}", "a b", "local ambiguity when calling macro `m`: multiple parsing options"},
		// The failure reported is the one furthest into the input.
		{"(a b c) => {}; (a x) => {}", "a b d", "macro `m`: no rules expected the token `d`"},
		{"(a b c) => {}; (a b) => {}", "a b c d", "macro `m`: no rules expected the token `d`"},
		{"($e:expr) => {}", "a ;", "macro `m`: no rules expected the token `;`"},
	}
	for _, c := range cases {
		m := fx.compile("m", c.body, true)
		_, _, err := fx.expand(m, c.args)
		if err == nil || err.Error() != c.want {
			t.Errorf("%s with m!(%s): got error %v, want %q", c.body, c.args, err, c.want)
		}
		if _, ok := err.(*MatchError); !ok {
			t.Errorf("%s: error type %T", c.body, err)
		}
	}
	// A fragment that starts but fails to parse is a parse error.
	m := fx.compile("m", "($t:ty) => {}", true)
	if _, _, err := fx.expand(m, "fn(,)"); err == nil {
		t.Errorf("expected a fragment parse error")
	} else if _, ok := err.(*MatchError); ok {
		t.Errorf("fragment parse error reported as match error: %v", err)
	}
}

func TestTranscriptionErrors(t *testing.T) {
	fx := newFixture(t, base.Edition2021)
	cases := []struct {
		body, args, want string
	}{
		{"($($x:ident)*) => { $x }", "a b", "variable `x` is still repeating at this depth"},
		{"($($x:ident)*; $($y:ident)*) => { $($x $y)* }", "a b; c", "meta-variable `x` repeats 2 times, but `y` repeats 1 time"},
		{"($x:ident) => { $(a)* }", "q", "attempted to repeat an expression containing no syntax variables matched as repeating at this depth"},
		{"($($x:ident)*) => { $($x)+ }", "", "this must repeat at least once"},
		{"($($x:ident)*) => { $(${count($x)})* }", "a", "`count` can not be placed inside the innermost repetition"},
		{"($($x:ident)*) => { ${index()} }", "a", "meta-variable expression `index` with depth parameter must be called inside of a macro repetition"},
		{"($($x:ident)*) => { $($x ${len(1)})* }", "a", "depth parameter of meta-variable expression `len` must be less than 1"},
		{"($x:ident) => { ${concat($x, $y)} }", "a", "variable `y` is not recognized in meta-variable expression"},
		{"($x:expr) => { ${concat($x, a)} }", "1", "metavariables of `${concat(..)}` must be of type `ident`, `literal` or `tt`"},
		{"($x:literal) => { ${concat(a, $x)} }", "1f32", "floats are not supported as metavariables of `${concat(..)}`"},
		{"($x:tt) => { ${concat($x, a)} }", "-", "metavariables of `${concat(..)}` must be of type `ident`, `literal` or `tt`"},
		{"($x:literal) => { ${concat($x, a)} }", `"a b"`, "`a ba` is not a valid identifier"},
	}
	for _, c := range cases {
		m := fx.compile("m", c.body, true)
		_, _, err := fx.expand(m, c.args)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s with m!(%s): got %v, want %q", c.body, c.args, err, c.want)
		}
	}
}

func TestCompileErrors(t *testing.T) {
	fx := newFixture(t, base.Edition2021)
	cases := []struct{ body, want string }{
		{"($x) => {}", "missing fragment specifier"},
		{"($x:) => {}", "missing fragment specifier"},
		{"($x:foo) => {}", "invalid fragment specifier `foo`"},
		{"(a) {}", "expected `=>`"},
		{"(a) => b", "macro rhs must be delimited"},
		{"a => {}", "invalid macro matcher"},
		{"", "macros must contain at least one rule"},
		{"(a) => {} (b) => {}", "expected `;` between macro rules"},
		{"($(a)) => {}", "expected one of: `*`, `+`, or `?`"},
		{"($(a),?) => {}", "the `?` macro repetition operator does not take a separator"},
		{"() => { ${foo()} }", "unrecognized meta-variable expression `foo`"},
		{"() => { ${count(x)} }", "must be referenced using a dollar sign"},
		{"() => { ${concat($a)} }", "`concat` must have at least two elements"},
		{"() => { ${index(1u8)} }", "only unsuffixes integer literals"},
		{"(${len()}) => {}", "unexpected token"},
		{"derive(x) () => {}", "`derive` rules do not accept arguments"},
		{"unsafe (a) => {}", "`unsafe` is only supported on `attr` rules"},
		{"(a) => {}; unsafe", "macro definition ended unexpectedly"},
		{"(a) =>", "macro definition ended unexpectedly"},
	}
	for _, c := range cases {
		_, err := fx.tryCompile("m", c.body, true)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("compile %q: got %v, want %q", c.body, err, c.want)
		}
	}
	// macros 2.0 separate rules with commas.
	if _, err := fx.tryCompile("m", "(a) => {}; (b) => {}", false); err == nil || !strings.Contains(err.Error(), "expected `,`") {
		t.Errorf("decl macro with `;`: %v", err)
	}
}

func TestAttributes(t *testing.T) {
	fx := newFixture(t, base.Edition2021)
	var ids syntax.AttrIdGenerator
	sp := base.Span{}
	tr := syntax.MkAttrNameValueStr(&ids, syntax.AttrOuter, "rustc_macro_transparency", "transparent", sp, fx.ed)
	exp := syntax.MkAttrNestedWord(&ids, syntax.AttrOuter, "macro_export", "local_inner_macros", sp, fx.ed)
	m := fx.compile("m", "() => {}", true, tr, exp)
	if m.Transparency() != base.Transparent || !m.LocalInnerMacros() || !m.IsMacroRules() {
		t.Errorf("attributes not applied: %v %v", m.Transparency(), m.LocalInnerMacros())
	}
	if d := fx.compile("d", "() => {}", false); d.Transparency() != base.Opaque || d.IsMacroRules() || d.LocalInnerMacros() {
		t.Errorf("macro 2.0 defaults: %v", d.Transparency())
	}
	if r := fx.compile("r", "() => {}", true); r.Transparency() != base.SemiOpaque {
		t.Errorf("macro_rules default: %v", r.Transparency())
	}
}

// TestHygiene checks the syntax contexts of transcribed tokens.
func TestHygiene(t *testing.T) {
	fx := newFixture(t, base.Edition2021)
	rules := fx.compile("rules", "($x:ident, $e:expr, $t:tt) => { let y = $x + $e + $t; $crate::f(z) }", true)
	out, expn := fx.mustExpand(rules, "a, b * 2, c")
	semi := base.RootCtxt.ApplyMark(expn, base.SemiOpaque)
	for _, name := range []string{"let", "y", "f", "z", "$crate"} {
		if c := findIdent(t, out, name).Span.Ctxt; c != semi {
			t.Errorf("body token %s: ctxt %v, want %v", name, c, semi)
		}
	}
	for _, name := range []string{"a", "b", "c"} {
		if c := findIdent(t, out, name).UninterpolatedSpan().Ctxt; c != base.RootCtxt {
			t.Errorf("argument token %s: ctxt %v, want root", name, c)
		}
	}
	// An interpolated identifier's token span is the marked `$x` span
	// (rustc's NtIdent), while the identifier keeps its own span.
	if a := findIdent(t, out, "a"); a.Span.Ctxt != semi || a.Span == a.UninterpolatedSpan() {
		t.Errorf("ident fragment token span %v (identifier span %v), want the marked metavariable span", a.Span, a.UninterpolatedSpan())
	}
	if !findIdent(t, out, "a").IsInterpolated() || findIdent(t, out, "c").IsInterpolated() {
		t.Errorf("ident fragments must be interpolated, tt fragments not")
	}
	// The expr fragment is wrapped in invisible delimiters spanning `$e`.
	var group *syntax.Delimited
	for _, tt := range out.Trees() {
		if tt.Group != nil && tt.Group.Delim.Kind == syntax.DelimInvisible {
			group = tt.Group
		}
	}
	if group == nil || group.Delim.Origin.MetaVar.Tag != syntax.MetaVarExpr || group.DSpan.Open.Ctxt != semi ||
		group.DSpan.Open != group.DSpan.Close {
		t.Fatalf("expr fragment group: %+v", group)
	}
	// Delimiters from the body are marked.
	for _, tt := range out.Trees() {
		if tt.Group != nil && tt.Group.Delim.Kind == syntax.DelimParen && tt.Group.DSpan.Close.Ctxt != semi {
			t.Errorf("body delimiters not marked")
		}
	}

	// Macros 2.0 are opaque.
	decl := fx.compile("decl", "($x:ident) => { let $x = w; }", false)
	out, expn = fx.mustExpand(decl, "v")
	if c := findIdent(t, out, "w").Span.Ctxt; c != base.RootCtxt.ApplyMark(expn, base.Opaque) {
		t.Errorf("macro 2.0 body ctxt %v", c)
	}
	if c := findIdent(t, out, "v").UninterpolatedSpan().Ctxt; c != base.RootCtxt {
		t.Errorf("macro 2.0 argument ctxt %v", c)
	}

	// A macro defined by a macro: its body tokens carry both marks; tokens
	// the inner macro receives as arguments from the outer expansion keep
	// the outer mark only.
	outer := fx.compile("outer", "($n:ident) => { macro_rules! $n { ($$a:ident) => { fn $$a() { inner_local } }; } $n!(gen); }", true)
	out, e1 := fx.mustExpand(outer, "made")
	m1 := base.RootCtxt.ApplyMark(e1, base.SemiOpaque)
	trees := out.Trees()
	def := trees[3].Group // macro_rules ! made { ... }
	inner, err := Compile(&Def{Name: "made", Span: def.DSpan.Entire(), Body: def.Stream, MacroRules: true,
		Edition: fx.ed, Transparency: base.SemiOpaque})
	if err != nil {
		t.Fatal(err)
	}
	args := trees[6].Group.Stream // made ! (gen)
	e2 := base.NewExpn(base.ExpnData{Kind: base.MacroExpnKind(base.MacroBang, "made"), Parent: e1, CallSite: trees[4].Token.Span,
		Edition: fx.ed, MacroDefId: base.NoDef, ParentModule: base.NoDef})
	out2, _, err := inner.Expand(fx.env, e2, trees[4].Token.Span, args)
	if err != nil {
		t.Fatal(err)
	}
	marks := findIdent(t, out2, "inner_local").Span.Ctxt.Marks()
	if len(marks) != 2 || marks[0] != (base.Mark{Expn: e1, Transparency: base.SemiOpaque}) ||
		marks[1] != (base.Mark{Expn: e2, Transparency: base.SemiOpaque}) {
		t.Errorf("nested definition body marks: %v", marks)
	}
	if c := findIdent(t, out2, "gen").UninterpolatedSpan().Ctxt; c != m1 {
		t.Errorf("argument from outer expansion: ctxt %v, want %v", c, m1)
	}

	// Transparency override.
	var ids syntax.AttrIdGenerator
	tr := syntax.MkAttrNameValueStr(&ids, syntax.AttrOuter, "rustc_macro_transparency", "transparent", base.Span{}, fx.ed)
	tm := fx.compile("tm", "() => { q }", true, tr)
	out, expn = fx.mustExpand(tm, "")
	if c := findIdent(t, out, "q").Span.Ctxt; c != base.RootCtxt.ApplyMark(expn, base.Transparent) {
		t.Errorf("transparent macro ctxt %v", c)
	}

	// Unbound metavariables, metavariable expressions and separators.
	misc := fx.compile("misc", "($($x:ident),*) => { $unbound ${count($x)} ${concat(p, q)} $($x);* }", true)
	out, expn = fx.mustExpand(misc, "a, b")
	semi = base.RootCtxt.ApplyMark(expn, base.SemiOpaque)
	toks := out.Trees()
	if toks[0].Token.Kind != syntax.TokDollar || toks[0].Spacing != syntax.SpacingJointHidden || toks[0].Token.Span.Ctxt != semi ||
		!toks[1].Token.IsIdentNamed("unbound") || toks[1].Token.Span.Ctxt != semi {
		t.Errorf("unbound metavariable: %v", fx.str(out))
	}
	if toks[2].Token.Kind != syntax.TokLiteral || toks[2].Token.Lit().Symbol != "2" || toks[2].Token.Span.Ctxt != semi {
		t.Errorf("count: %v", toks[2].Token)
	}
	if !toks[3].Token.IsIdentNamed("pq") || toks[3].Token.Span.Ctxt != semi {
		t.Errorf("concat: %v", toks[3].Token)
	}
	// rustc emits repetition separators without the expansion mark.
	if toks[5].Token.Kind != syntax.TokSemi || toks[5].Token.Span.Ctxt != base.RootCtxt {
		t.Errorf("separator: %v ctxt %v", toks[5].Token, toks[5].Token.Span.Ctxt)
	}
	for i := range toks {
		if i > 0 && toks[i].Spacing != syntax.SpacingAlone {
			t.Errorf("token %d spacing %v, want Alone", i, toks[i].Spacing)
		}
	}
}

// TestHygieneInterpolatedInBody checks an identifier substituted into the
// body of a macro defined by another macro: when the generated macro
// expands, the identifier's own span gets its mark too (rustc marks the
// inner span of NtIdent), so `let x = 2; m!(m2, x); let x = 3; m2!()`
// resolves to the first `x`.
func TestHygieneInterpolatedInBody(t *testing.T) {
	fx := newFixture(t, base.Edition2021)
	m := fx.compile("m", "($m1:ident, $x:ident, $l:lifetime) => { macro_rules! $m1 { () => { ($x, x, $l) } } }", true)
	out, e1 := fx.mustExpand(m, "m2, x, 'a")
	def := out.Trees()[3].Group
	m2, err := Compile(&Def{Name: "m2", Span: def.DSpan.Entire(), Body: def.Stream, MacroRules: true,
		Edition: fx.ed, Transparency: base.SemiOpaque})
	if err != nil {
		t.Fatal(err)
	}
	call := fx.lex("m2!()").Span()
	e2 := fx.expn(m2, call)
	out2, _, err := m2.Expand(fx.env, e2, call, syntax.TokenStream{})
	if err != nil {
		t.Fatal(err)
	}
	toks := flatten(out2) // ( x , x , 'a )
	argX, bodyX, lt := toks[1], toks[3], toks[5]
	if !argX.IsInterpolated() || !lt.IsInterpolated() || bodyX.IsInterpolated() {
		t.Fatalf("interpolation flags lost: %v %v %v", argX.IsInterpolated(), bodyX.IsInterpolated(), lt.IsInterpolated())
	}
	m2Only := base.RootCtxt.ApplyMark(e2, base.SemiOpaque)
	both := base.RootCtxt.ApplyMark(e1, base.SemiOpaque).ApplyMark(e2, base.SemiOpaque)
	for _, tok := range []syntax.Token{argX, lt} {
		if c := tok.UninterpolatedSpan().Ctxt; c != m2Only {
			t.Errorf("%s: identifier ctxt %v, want %v (marks %v)", tok.Name(), c, m2Only, c.Marks())
		}
		if c := tok.Span.Ctxt; c != both {
			t.Errorf("%s: token ctxt %v, want %v", tok.Name(), c, both)
		}
	}
	if c := bodyX.Span.Ctxt; c != both {
		t.Errorf("body x ctxt %v, want %v", c, both)
	}
}

// TestMetavarSpans checks the relocation of repeatedly substituted `tt`
// fragments.
func TestMetavarSpans(t *testing.T) {
	fx := newFixture(t, base.Edition2021)
	m := fx.compile("m", "($t:tt) => { $t $t }; ($($u:tt)*) => { $($u)* $($u)* }", true)
	out, _ := fx.mustExpand(m, "x")
	first, second := out.Trees()[0].Token, out.Trees()[1].Token
	if first.Span.Lo == second.Span.Lo || first.Span.Ctxt != base.RootCtxt || second.Span.Ctxt != base.RootCtxt {
		t.Errorf("second substitution must be relocated to `$t`, keeping its context: %v %v", first.Span, second.Span)
	}
	if fx.sm.Text(second.Span) != "$t" {
		t.Errorf("relocated span text %q", fx.sm.Text(second.Span))
	}
	out, _ = fx.mustExpand(m, "y z")
	trees := out.Trees()
	if trees[0].Token.Span != trees[2].Token.Span {
		t.Errorf("undelimited sequence substitutions keep their spans")
	}
	// Without a table nothing is relocated.
	fx.env.MetavarSpans = nil
	out, _ = fx.mustExpand(m, "w")
	if out.Trees()[0].Token.Span != out.Trees()[1].Token.Span {
		t.Errorf("relocated without a table")
	}
}

// TestConcurrentExpansion expands one compiled macro from many goroutines.
func TestConcurrentExpansion(t *testing.T) {
	fx := newFixture(t, base.Edition2021)
	m := fx.compile("m", `
		(@acc [$($a:tt)*]) => { [$($a),*] };
		(@acc [$($a:tt)*] $h:tt $($r:tt)*) => { m!(@acc [$h $($a)*] $($r)*) };
		($($i:ident = $e:expr),*) => { $(let $i = $e;)* };`, true)
	inputs := []syntax.TokenStream{fx.lex("@acc [] 1 2 3"), fx.lex("a = 1, b = c + 2"), fx.lex("@acc [x] y")}
	want := make([]string, len(inputs))
	for i, in := range inputs {
		out, _, err := m.Expand(fx.env, fx.expn(m, in.Span()), in.Span(), in)
		if err != nil {
			t.Fatal(err)
		}
		want[i] = fx.str(out)
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 50; k++ {
				i := (g + k) % len(inputs)
				out, _, err := m.Expand(fx.env, fx.expn(m, inputs[i].Span()), inputs[i].Span(), inputs[i])
				if err != nil {
					t.Error(err)
					return
				}
				if got := syntax.TTsToString(out, fx.env.spanEdition); got != want[i] {
					t.Errorf("concurrent expansion %d: %q != %q", i, got, want[i])
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestEmitted(t *testing.T) {
	fx := newFixture(t, base.Edition2021)
	cases := []struct {
		body string
		want Emitted
	}{
		{"($e:expr) => { $e + 1 }", Emitted{}},
		{"($t:ty) => { impl Foo for $t {} }; () => { mod m {} }", Emitted{Keywords: []string{"for", "impl", "mod"}}},
		{"() => { #[derive(Clone)] struct S; #[inline] fn f() {} }",
			Emitted{Keywords: []string{"fn", "struct"}, AttrNames: []string{"derive", "inline"}}},
		{"($e:expr) => { #[allow(non_exhaustive_omitted_patterns)] match $e { _ => true } }",
			Emitted{Keywords: []string{"_", "match", "true"}, AttrNames: []string{"allow"}}},
		{"() => { #[cfg_attr(test, derive(Debug), inline,)] #[unsafe(no_mangle)] #[doc = concat!(\"x\")] fn f() {} }",
			Emitted{Keywords: []string{"fn"}, AttrNames: []string{"cfg_attr", "derive", "doc", "inline", "unsafe"}, Invokes: []string{"concat"}}},
		{"($p:meta, $a:meta) => { #[cfg_attr($p, inline)] #[doc = $a] fn f() {} }", Emitted{Keywords: []string{"fn"}, AttrNames: []string{"cfg_attr", "doc", "inline"}}},
		{"($a:meta) => { #[cfg_attr(test, $a)] fn f() {} }", Emitted{Keywords: []string{"fn"}, AttrNames: []string{"cfg_attr"}, DynamicAttr: true}},
		{"($($a:meta),*) => { #[cfg_attr(test, $($a),*)] fn f() {} }", Emitted{Keywords: []string{"fn"}, AttrNames: []string{"cfg_attr"}, DynamicAttr: true}},
		{"($($m:meta)*) => { $(#[$m])* fn f() {} }", Emitted{Keywords: []string{"fn"}, DynamicAttr: true}},
		{"($a:tt) => { #$a fn f() {} }", Emitted{Keywords: []string{"fn"}, DynamicAttr: true}},
		{"() => { #![no_std] }", Emitted{AttrNames: []string{"no_std"}}},
		{"($m:ident) => { $m!(); other!{} $crate::inner!() }", Emitted{Keywords: []string{"$crate"}, Invokes: []string{"inner", "other"}, DynamicInvoke: true}},
		{"() => { macro_rules! gen { () => {} } }", Emitted{Keywords: []string{"gen", "macro_rules"}, Invokes: []string{"macro_rules"}}},
		{"($x:ident) => { ${concat(im, pl)} ${concat($x, _s)} }", Emitted{Keywords: []string{"impl"}, DynamicIdent: true}},
		{"() => { ${concat(a, b)}!() }", Emitted{DynamicInvoke: true}},
	}
	for _, c := range cases {
		m := fx.compile("m", c.body, true)
		got := m.Emitted()
		norm := func(e *Emitted) Emitted {
			x := *e
			for _, s := range []*[]string{&x.Keywords, &x.AttrNames, &x.Invokes} {
				if len(*s) == 0 {
					*s = nil
				}
			}
			return x
		}
		if g := norm(got); fmt.Sprint(g) != fmt.Sprint(c.want) {
			t.Errorf("%s:\ngot  %+v\nwant %+v", c.body, g, c.want)
		}
	}
}
