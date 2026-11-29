package builtinmac

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// faExpander expands in place every invocation, in a parsed test crate, of
// the builtins of format.rs, asm.rs and assert.rs, plus the standard
// library's `panic!` macros that `assert!` with a message expands to (those
// are macro_rules in std/core; faPanic emulates the arms the tests use).
type faExpander struct {
	syntax.DefaultMutVisitor
	t *testing.T
	h *testHost
}

// faBuiltins are the macros faExpander expands with the registry.
var faBuiltins = map[string]bool{
	"format_args": true, "format_args_nl": true, "const_format_args": true,
	"asm": true, "global_asm": true, "naked_asm": true, "assert": true,
}

// expand expands one invocation in position k.
func (x *faExpander) expand(m *syntax.MacCall, k AstFragmentKind) AstFragment {
	name := lastSeg(&m.Path)
	if faBuiltins[name] {
		f, err := x.h.expandBang(name, m.Args.Tokens, m.Span(), k)
		if err != nil {
			x.t.Fatalf("%s: %s!: %v", x.h.sess.SourceMap.Loc(errSpan(err, m.Span())), name, err)
		}
		return f
	}
	return x.faPanic(m, k)
}

func errSpan(err error, def base.Span) base.Span {
	if e, ok := err.(*Error); ok {
		return e.Span
	}
	return def
}

// faPanic emulates core's `panic_2021!` and std's `panic!` (2015 rules)
// for the token shapes the assert tests produce: it renders the output of
// the matching macro_rules arm as text and parses it.
func (x *faExpander) faPanic(m *syntax.MacCall, k AstFragmentKind) AstFragment {
	ts := m.Args.Tokens
	var segs [][]syntax.TokenTree
	var cur []syntax.TokenTree
	for _, tt := range ts.Trees() {
		if tt.Group == nil && tt.Token.Kind == syntax.TokComma {
			segs = append(segs, cur)
			cur = nil
			continue
		}
		cur = append(cur, tt)
	}
	if len(cur) != 0 {
		segs = append(segs, cur)
	}
	str := func(tts []syntax.TokenTree) string {
		return syntax.TTsToString(syntax.NewTokenStream(tts), func(base.Span) base.Edition { return x.h.crate.Edition })
	}
	isFmtDisplay := len(segs) == 2 && len(segs[0]) == 1 && segs[0][0].Group == nil &&
		segs[0][0].Token.Kind == syntax.TokLiteral && segs[0][0].Token.Lit().Symbol == "{}" &&
		segs[0][0].Token.Lit().Kind == syntax.LitStr
	var src string
	switch name := lastSeg(&m.Path); {
	case name == "panic_2021" && isFmtDisplay:
		src = "{ ::core::panicking::panic_display(&" + str(segs[1]) + "); }"
	case name == "panic_2021":
		src = "{ ::core::panicking::panic_fmt(::core::const_format_args!(" + str(ts.Trees()) + ")); }"
	case name == "panic" && len(segs) == 1:
		src = "{ ::std::rt::begin_panic(" + str(segs[0]) + "); }"
	case name == "panic" && isFmtDisplay:
		src = "{ ::std::rt::panic_display(&" + str(segs[1]) + "); }"
	case name == "panic":
		src = "{ ::std::rt::panic_fmt(::core::const_format_args!(" + str(ts.Trees()) + ")); }"
	default:
		x.t.Fatalf("unexpected macro %s!", name)
	}
	f, err := x.h.ParseAstFragment(x.h.lex(src), k, m.Span(), m.Span())
	if err != nil {
		x.t.Fatalf("faPanic %q: %v", src, err)
	}
	return f
}

func (x *faExpander) VisitExpr(v syntax.MutVisitor, e *syntax.Expr) {
	for {
		m, ok := e.Kind.(*syntax.MacCall)
		if !ok {
			break
		}
		attrs := e.Attrs
		*e = *x.expand(m, FragExpr).Expr
		e.Attrs = append(attrs, e.Attrs...)
	}
	syntax.MutWalkExpr(v, e)
}

func (x *faExpander) FlatMapStmt(v syntax.MutVisitor, s *syntax.Stmt, out []*syntax.Stmt) []*syntax.Stmt {
	mac, ok := s.Kind.(*syntax.MacCallStmt)
	if !ok {
		return syntax.MutWalkFlatMapStmt(v, s, out)
	}
	stmts := x.expand(mac.Mac, FragStmts).Stmts
	if mac.Style == syntax.MacStmtSemicolon && len(stmts) != 0 {
		last := stmts[len(stmts)-1]
		switch k := last.Kind.(type) {
		case *syntax.StmtExpr:
			last.Kind = &syntax.StmtSemi{Expr: k.Expr}
		case *syntax.MacCallStmt:
			k.Style = syntax.MacStmtSemicolon
		}
	}
	for _, st := range stmts {
		out = v.FlatMapStmt(v, st, out)
	}
	return out
}

func (x *faExpander) FlatMapItem(v syntax.MutVisitor, it *syntax.Item, out []*syntax.Item) []*syntax.Item {
	if m, ok := it.Kind.(*syntax.MacCall); ok {
		for _, n := range x.expand(m, FragItems).Items {
			out = v.FlatMapItem(v, n, out)
		}
		return out
	}
	v.VisitItem(v, it)
	return append(out, it)
}

// faGolden returns the golden output of testdata/<path> without the lines
// of the standard library injection (which may be interleaved with the
// crate's own inner attributes).
func faGolden(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + strings.TrimSuffix(path, ".rs") + ".expanded")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	var out []string
	i := 0
	for ; i < len(lines); i++ {
		l := lines[i]
		switch {
		case l == "#![feature(prelude_import)]" || l == "#![no_std]" || strings.HasPrefix(l, "extern crate ") ||
			l == "#[prelude_import]" || strings.HasPrefix(l, "use ::std::prelude::") || strings.HasPrefix(l, "use std::prelude::"):
			continue
		case strings.HasPrefix(l, "#![") || strings.HasPrefix(l, "//") || l == "":
			out = append(out, l)
			continue
		}
		break
	}
	return strings.Join(append(out, lines[i:]...), "\n")
}

// runFormatAsmGoldens expands every testdata/<area>/*.rs and compares the
// printed crate with rustc's `-Zunpretty=expanded` output.
func runFormatAsmGoldens(t *testing.T, area string) {
	files, err := filepath.Glob(filepath.Join("testdata", area, "*.rs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("no test inputs in testdata/%s", area)
	}
	for _, f := range files {
		path := area + "/" + filepath.Base(f)
		t.Run(filepath.Base(f), func(t *testing.T) {
			h, krate, f := parseTestFile(t, path)
			x := &faExpander{t: t, h: h}
			x.VisitCrate(x, krate)
			got := printCrateBody(h, krate, f)
			if want := faGolden(t, path); got != want {
				t.Errorf("%s: output differs from rustc:\n%s", path, goldenLineDiff(got, want))
			}
		})
	}
}

func TestFormatArgsGolden(t *testing.T) { runFormatAsmGoldens(t, "format") }

// expandFmt expands format_args!(args) (or another builtin) in an edition
// 2021 crate and returns the host and the result.
func expandFmt(t *testing.T, name, args string) (*testHost, *syntax.Expr, error) {
	t.Helper()
	h := newTestHost(t, base.Edition2021)
	ts := h.lex(args)
	f, err := h.expandBang(name, ts, ts.Span(), FragExpr)
	return h, f.Expr, err
}

func TestFormatArgsErrors(t *testing.T) {
	for _, c := range []struct{ args, msg, at string }{
		{``, "requires at least a format string argument", ""},
		{`"{}", a, b`, "argument never used", "b"},
		{`"{}", a, x = b`, "named argument never used", "b"},
		{`"", a, b`, "multiple unused formatting arguments", "a"},
		{`"{1}", a`, "invalid reference to positional argument 1 (there is 1 argument)", "1"},
		{`"{} {}", a`, "2 positional arguments in format string, but there is 1 argument", "{}"},
		{`"{:.*}", a`, "2 positional arguments in format string, but there is 1 argument", "{:.*}"},
		{`"{3} {7:7$}", a`, "invalid reference to positional arguments 3 and 7 (there is 1 argument)", "3"},
		{`"{x}", x = a, x = b`, "duplicate argument named `x`", "x"},
		{`"{x} {}", x = a, b`, "positional arguments cannot follow named arguments", "b"},
		{`"{:q}", a`, "unknown format trait `q`", "q"},
		{`"{", a`, "invalid format string: expected `}` but string was terminated", ""},
		{`"a}", a`, "invalid format string: unmatched `}` found", "}"},
		{`"{a}", a`, "redundant argument", "a"},
		{`concat!("{a}")`, "there is no argument named `a`", ""},
		{`a`, "format argument must be a string literal", "a"},
		{`"{}" a`, "expected `,`, found `a`", ""},
	} {
		h, _, err := expandFmt(t, "format_args", c.args)
		e, ok := err.(*Error)
		if !ok {
			if err == nil || !strings.Contains(err.Error(), c.msg) {
				t.Errorf("format_args!(%s): got %v, want %q", c.args, err, c.msg)
			}
			continue
		}
		if e.Msg != c.msg {
			t.Errorf("format_args!(%s): got %q, want %q", c.args, e.Msg, c.msg)
		}
		if c.at != "" {
			if got := h.sess.SourceMap.Text(e.Span); got != c.at {
				t.Errorf("format_args!(%s): error at %q, want %q", c.args, got, c.at)
			}
		}
	}
}

func TestFormatArgsRetry(t *testing.T) {
	if _, _, err := expandFmt(t, "format_args", `not_yet_defined!("{}"), 1`); err != ErrRetry {
		t.Fatalf("got %v, want ErrRetry", err)
	}
}

// TestFormatArgsSpans checks the parts of FormatArgs the printer does not
// show: spans, hygiene of captures, the uncooked literal and argument kinds.
func TestFormatArgsSpans(t *testing.T) {
	h, e, err := expandFmt(t, "format_args", `"\n{a} {0:>w$.p$} {b:?}", x, b = y`)
	if err != nil {
		t.Fatal(err)
	}
	text := func(sp base.Span) string { return h.sess.SourceMap.Text(sp) }
	fa := e.Kind.(*syntax.FormatArgs)
	if outer := e.Span.Ctxt.OuterExpn(); !outer.ExpnData().Kind.IsMacro(base.MacroBang, "format_args") ||
		e.Span.WithCtxt(base.RootCtxt).WithDefSiteCtxt(outer).Ctxt != e.Span.Ctxt {
		t.Errorf("expression span not def-site of the expansion")
	}
	if !fa.IsSourceLiteral || text(fa.Span) != `"\n{a} {0:>w$.p$} {b:?}"` {
		t.Errorf("IsSourceLiteral=%v span %q", fa.IsSourceLiteral, text(fa.Span))
	}
	if fa.UncookedFmtStr.Kind != syntax.LitStr || fa.UncookedFmtStr.Symbol != `\n{a} {0:>w$.p$} {b:?}` {
		t.Errorf("uncooked = %+v", fa.UncookedFmtStr)
	}
	args := fa.Arguments.AllArgs()
	var kinds, names []string
	for _, a := range args {
		kinds = append(kinds, [...]string{"normal", "named", "captured"}[a.Kind.Kind])
		names = append(names, text(a.Expr.Span))
		if a.Kind.Kind == syntax.FormatArgCaptured {
			if a.Kind.Ident.Span.Ctxt != fa.Span.Ctxt || text(a.Kind.Ident.Span) != a.Kind.Ident.Name {
				t.Errorf("capture %s: ident span %q", a.Kind.Ident.Name, text(a.Kind.Ident.Span))
			}
		}
	}
	if got := strings.Join(kinds, ","); got != "normal,named,captured,captured,captured" {
		t.Errorf("kinds %s", got)
	}
	if got := strings.Join(names, ","); got != "x,y,a,p,w" {
		t.Errorf("arg exprs %s", got)
	}
	var phs []string
	for _, p := range fa.Template {
		if ph := p.Placeholder; ph != nil {
			phs = append(phs, text(ph.Span.Span)+"@"+text(ph.Argument.Span.Span))
			if o := ph.FormatOptions; o.Width != nil {
				phs = append(phs, "w:"+text(o.Width.Arg.Span.Span), "p:"+text(o.Precision.Arg.Span.Span))
			}
		} else {
			phs = append(phs, strconv.Quote(p.Literal))
		}
	}
	if got := strings.Join(phs, " "); got != `"\n" {a}@a " " {0:>w$.p$}@0 w:w$ p:.p$ " " {b:?}@b` {
		t.Errorf("template %s", got)
	}

	// Precision is resolved before width (rustc's order), so `p` is
	// captured before `w`.

	// format_args_nl! appends "\n" to the value but spans still map into
	// the source literal.
	h, e, err = expandFmt(t, "format_args_nl", `"x {a}"`)
	if err != nil {
		t.Fatal(err)
	}
	fa = e.Kind.(*syntax.FormatArgs)
	if a := fa.Arguments.AllArgs()[0]; !fa.IsSourceLiteral || h.sess.SourceMap.Text(a.Kind.Ident.Span) != "a" ||
		fa.Template[len(fa.Template)-1].Literal != "\n" {
		t.Errorf("format_args_nl: source literal %v, capture span %q", fa.IsSourceLiteral, h.sess.SourceMap.Text(a.Kind.Ident.Span))
	}

	// A format string from a macro is not a source literal.
	_, e, err = expandFmt(t, "format_args", `concat!("{}", "x"), 1`)
	if err != nil {
		t.Fatal(err)
	}
	fa = e.Kind.(*syntax.FormatArgs)
	if fa.IsSourceLiteral || fa.Template[0].Placeholder.Span.Ok || fa.Template[0].Placeholder.Argument.Span.Ok {
		t.Errorf("concat! format string treated as source literal")
	}
}
