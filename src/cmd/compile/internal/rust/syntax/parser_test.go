package syntax

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

// testParser builds token streams from source pieces; mv pieces become
// metavariable groups.
type testParser struct {
	t  *testing.T
	sm *base.SourceMap
	ed base.Edition
}

// grp is a delimited group around pieces.
type grp struct {
	d     Delimiter
	parts []any
}

type mv struct {
	kind MetaVarKind
	src  string
}

func newTP(t *testing.T, ed base.Edition) *testParser {
	return &testParser{t: t, sm: base.NewSourceMap(), ed: ed}
}

func (tp *testParser) lex(src string) TokenStream {
	f := tp.sm.AddFile("t.rs", []byte(src), 0, tp.ed)
	ts, err := LexFile(f)
	if err != nil {
		tp.t.Fatalf("lex %q: %v", src, err)
	}
	return ts
}

func (tp *testParser) stream(parts ...any) TokenStream {
	var b TokenStreamBuilder
	for _, part := range parts {
		switch x := part.(type) {
		case string:
			b.PushStream(tp.lex(x))
		case grp:
			inner := tp.stream(x.parts...)
			b.Push(NewDelimitedTree(DelimSpanFromSingle(inner.Span()), DelimSpacing{}, x.d, inner))
		case mv:
			inner := tp.lex(x.src)
			d := Delimiter{Kind: DelimInvisible, Origin: InvisibleOrigin{MetaVar: x.kind}}
			b.Push(NewDelimitedTree(DelimSpanFromSingle(inner.Span()), DelimSpacing{}, d, inner))
		}
	}
	return b.Build()
}

func (tp *testParser) parser(parts ...any) *Parser {
	return NewParser(NewParseSess(tp.sm), tp.stream(parts...))
}

func TestParseNonterminals(t *testing.T) {
	cases := []struct {
		kind   string
		src    string
		tokens string // expected consumed tokens
		rest   string // first remaining token
	}{
		{"item", "#[a] fn f() {} x", "#[a] fn f() {}", "x"},
		{"block", "{ 1 } x", "{ 1 }", "x"},
		{"stmt", "let x = 1; y", "let x = 1", ";"},
		{"stmt", "foo!(); y", "foo!()", ";"},
		{"pat", "A | B => x", "A | B", "=>"},
		{"pat_param", "A | B => x", "A", "|"},
		{"expr", "a * b + c, x", "a * b + c", ","},
		{"expr", "#[a] x, y", "#[a] x", ","},
		{"expr_2021", "1..2 => x", "1..2", "=>"},
		{"ty", "Vec<u8> = x", "Vec<u8>", "="},
		{"literal", "-1 x", "-1", "x"},
		{"meta", "derive(Debug) x", "derive(Debug)", "x"},
		{"path", "a::b<c>::d x", "a::b<c>::d", "x"},
		{"vis", "pub(crate) x", "pub(crate)", "x"},
		{"vis", "x", "", "x"},
		{"guard", "if a && b => x", "if a && b", "=>"},
	}
	for _, c := range cases {
		tp := newTP(t, base.Edition2024)
		kind, _ := NonterminalKindFromName(c.kind, base.Edition2024)
		p := tp.parser(c.src)
		if !p.NonterminalMayBe(kind) {
			t.Errorf("%s %q: NonterminalMayBe false", c.kind, c.src)
		}
		r, err := p.ParseNonterminal(kind)
		if err != nil {
			t.Errorf("%s %q: %v", c.kind, c.src, err)
			continue
		}
		if got := r.Tokens.String(); got != c.tokens {
			t.Errorf("%s %q: tokens %q, want %q", c.kind, c.src, got, c.tokens)
		}
		if got := TokenKindString(p.Token()); got != c.rest {
			t.Errorf("%s %q: next token %q, want %q", c.kind, c.src, got, c.rest)
		}
		if r.MetaVar.Tag != kind.Tag || r.Node == nil {
			t.Errorf("%s %q: bad result %+v", c.kind, c.src, r)
		}
	}
	// tt, ident, lifetime.
	tp := newTP(t, base.Edition2024)
	p := tp.parser("(a b) foo 'a")
	r, _ := p.ParseNonterminal(NonterminalKind{Tag: MetaVarTT})
	if r.TT.Group == nil || r.TT.Group.Stream.Len() != 2 {
		t.Errorf("tt: %+v", r.TT)
	}
	r, _ = p.ParseNonterminal(NonterminalKind{Tag: MetaVarIdent})
	if r.Ident.Name != "foo" {
		t.Errorf("ident: %+v", r)
	}
	r, _ = p.ParseNonterminal(NonterminalKind{Tag: MetaVarLifetime})
	if r.Ident.Name != "'a" {
		t.Errorf("lifetime: %+v", r)
	}
	// MetaVarKind flags.
	for _, c := range []struct {
		kind, src        string
		litMinus, strLit bool
		isPath, metaForm bool
	}{
		{"expr", `"s"`, true, true, false, false},
		{"expr", "-1", true, false, false, false},
		{"expr", "a", false, false, false, false},
		{"ty", "a::B", false, false, true, false},
		{"ty", "&B", false, false, false, false},
		{"meta", "a = 1", false, false, false, true},
		{"meta", "a = b", false, false, false, false},
	} {
		tp := newTP(t, base.Edition2024)
		kind, _ := NonterminalKindFromName(c.kind, base.Edition2024)
		r, err := tp.parser(c.src).ParseNonterminal(kind)
		if err != nil {
			t.Fatalf("%q: %v", c.src, err)
		}
		m := r.MetaVar
		if m.CanBeginLiteralMaybeMinus != c.litMinus || m.CanBeginStringLiteral != c.strLit ||
			m.IsPath != c.isPath || m.HasMetaForm != c.metaForm {
			t.Errorf("%s %q: metavar %+v", c.kind, c.src, m)
		}
	}
	// Edition-dependent `expr` and `_`.
	tp = newTP(t, base.Edition2024)
	e24, _ := NonterminalKindFromName("expr", base.Edition2024)
	e21, _ := NonterminalKindFromName("expr", base.Edition2021)
	if !tp.parser("_").NonterminalMayBe(e24) || tp.parser("_").NonterminalMayBe(e21) ||
		tp.parser("const { 1 }").NonterminalMayBe(e21) || !tp.parser("const { 1 }").NonterminalMayBe(e24) {
		t.Errorf("expr / expr_2021 begin rules")
	}
}

func TestParseMetaVarReparse(t *testing.T) {
	tp := newTP(t, base.Edition2024)
	exprKind := MetaVarKind{Tag: MetaVarExpr}
	// `a * $e` with $e = `b + c` stays one operand.
	e, err := tp.parser("a * ", mv{exprKind, "b + c"}).ParseExprToEOF()
	if err != nil {
		t.Fatal(err)
	}
	bin, ok := e.Kind.(*ExprBinary)
	if !ok || bin.Op.Kind != BinMul {
		t.Fatalf("got %T", e.Kind)
	}
	if rhs, ok := bin.Rhs.Kind.(*ExprBinary); !ok || rhs.Op.Kind != BinAdd {
		t.Fatalf("rhs %T", bin.Rhs.Kind)
	}
	// `$e.len()` applies to the whole group.
	e, err = tp.parser(mv{exprKind, "a + b"}, ".len()").ParseExprToEOF()
	if err != nil {
		t.Fatal(err)
	}
	if mc, ok := e.Kind.(*MethodCall); !ok || mc.Seg.Ident.Name != "len" {
		t.Fatalf("got %T", e.Kind)
	} else if _, ok := mc.Receiver.Kind.(*ExprBinary); !ok {
		t.Fatalf("receiver %T", mc.Receiver.Kind)
	}
	// Types, patterns, paths, visibilities, items, statements, blocks,
	// literals and meta items.
	ty, err := tp.parser("Vec<", mv{MetaVarKind{Tag: MetaVarTy}, "&u8"}, ">").ParseTyToEOF()
	if err != nil {
		t.Fatal(err)
	}
	arg := ty.Kind.(*TyPath).Path.Segments[0].Args.(*AngleBracketedArgs).Args[0].(*Ty)
	if _, ok := arg.Kind.(*TyRef); !ok {
		t.Errorf("ty arg %T", arg.Kind)
	}
	pat, err := tp.parser(grp{Paren, []any{mv{MetaVarKind{Tag: MetaVarPat, Pat: NtPatWithOr}, "A | B"}, ","}}).ParsePatToEOF()
	if err != nil {
		t.Fatal(err)
	}
	if tup := pat.Kind.(*PatTuple); len(tup.Pats) != 1 {
		t.Errorf("pat tuple %d", len(tup.Pats))
	} else if _, ok := tup.Pats[0].Kind.(*PatOr); !ok {
		t.Errorf("pat %T", tup.Pats[0].Kind)
	}
	items, err := tp.parser(mv{MetaVarKind{Tag: MetaVarVis}, "pub"}, " fn f() {} #[a] ",
		mv{MetaVarKind{Tag: MetaVarItem}, "struct S;"}).ParseItemsToEOF()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Vis.Kind != VisPublic || len(items[1].Attrs) != 1 {
		t.Errorf("items %+v", items)
	}
	stmts, err := tp.parser(mv{MetaVarKind{Tag: MetaVarStmt}, "let x = 1"}, "; ",
		mv{MetaVarKind{Tag: MetaVarBlock}, "{ x }"}).ParseStmtsToEOF()
	if err != nil {
		t.Fatal(err)
	}
	// As in rustc, the `;` after a `$s:stmt` group is an empty statement.
	if len(stmts) != 3 {
		t.Fatalf("stmts %d", len(stmts))
	}
	if _, ok := stmts[0].Kind.(*Local); !ok {
		t.Errorf("stmt0 %T", stmts[0].Kind)
	}
	e, err = tp.parser("-", mv{MetaVarKind{Tag: MetaVarLiteral}, "1"}).ParseExprToEOF()
	if err != nil {
		t.Fatal(err)
	}
	if u, ok := e.Kind.(*ExprUnary); !ok || u.Op != UnNeg {
		t.Errorf("neg literal %T", e.Kind)
	}
	e, err = tp.parser(mv{MetaVarKind{Tag: MetaVarPath}, "a::b"}, "(1)").ParseExprToEOF()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.Kind.(*ExprCall); !ok {
		t.Errorf("path call %T", e.Kind)
	}
	items, err = tp.parser("#", grp{Bracket, []any{mv{MetaVarKind{Tag: MetaVarMeta, HasMetaForm: true}, "inline(always)"}}}, " fn f() {}").ParseItemsToEOF()
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := items[0].Attrs[0].Name(); n != "inline" {
		t.Errorf("meta attr %q", n)
	}
	// A `$p:pat_param` cannot start an or-pattern alternative list by itself,
	// but a `|` after it continues the top-level or-pattern.
	pat, err = tp.parser(mv{MetaVarKind{Tag: MetaVarPat, Pat: NtPatParam}, "A"}, " | B").ParsePatToEOF()
	if err != nil {
		t.Fatal(err)
	}
	if or, ok := pat.Kind.(*PatOr); !ok || len(or.Pats) != 2 {
		t.Errorf("pat_param or %T", pat.Kind)
	}
}

func TestParseTokenCollection(t *testing.T) {
	tp := newTP(t, base.Edition2024)
	src := "/// doc\n#[a(b)] #[c] pub fn f<#[x] T: Copy>(#[y] p: u8) where T: Send { #[z] let q = 1; foo!(); #[w] q }\nstruct S { #[f] a: u8, b: u8 }"
	c, err := tp.parser(src).ParseCrate()
	if err != nil {
		t.Fatal(err)
	}
	f := c.Items[0]
	want := "/// doc\n#[a(b)] #[c] pub fn f<#[x] T: Copy>(#[y] p: u8) where T: Send { #[z] let q = 1; foo!(); #[w] q }"
	if got := tp.sm.Text(f.Tokens.Span()); got != want {
		t.Errorf("item tokens %q", got)
	}
	fn := f.Kind.(*Fn)
	if got := fn.Generics.Params[0].Tokens.String(); got != "#[x] T: Copy" {
		t.Errorf("generic param tokens %q", got)
	}
	if got := fn.Sig.Decl.Inputs[0].Tokens.String(); got != "#[y] p: u8" {
		t.Errorf("param tokens %q", got)
	}
	if got := fn.Generics.WhereClause.Predicates[0].Tokens.String(); got != "T: Send" {
		t.Errorf("where tokens %q", got)
	}
	st := fn.Body.Stmts
	if got := st[0].Tokens.String(); got != "#[z] let q = 1;" {
		t.Errorf("let stmt tokens %q", got)
	}
	if got := st[1].Tokens.String(); got != "foo!();" {
		t.Errorf("mac stmt tokens %q", got)
	}
	tail := st[2].Kind.(*StmtExpr).Expr
	if got := tail.Tokens.String(); got != "#[w] q" {
		t.Errorf("expr tokens %q", got)
	}
	s := c.Items[1].Kind.(*ItemStruct)
	if got := s.Data.Fields[0].Tokens.String(); got != "#[f] a: u8," {
		t.Errorf("field tokens %q", got)
	}
	if got := c.Items[1].Tokens.String(); got != "struct S { #[f] a: u8, b: u8 }" {
		t.Errorf("struct tokens %q", got)
	}
	// An item spanning a whole proc-macro invisible group.
	none := Delimiter{Kind: DelimInvisible, Origin: InvisibleOrigin{ProcMacro: true}}
	items, err := tp.parser(grp{none, []any{"#[a] fn g() {}"}}, " struct T;").ParseItemsToEOF()
	if err != nil {
		t.Fatal(err)
	}
	if ts := items[0].Tokens; ts.Len() != 1 || ts.Get(0).Group == nil {
		t.Errorf("proc-macro group item tokens %s", ts.debugString())
	}
	// Split `>>`: the inner generic argument ends inside the glued token.
	kind, _ := NonterminalKindFromName("ty", base.Edition2024)
	p := tp.parser("Vec<Vec<u8>>")
	p.Bump()
	p.Bump()
	r, err := p.ParseNonterminal(kind)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Tokens.String(); got != "Vec<u8>" {
		t.Errorf("split tokens %q", got)
	}
}

func TestParseEditions(t *testing.T) {
	// 2015: async, dyn, try, gen, await are identifiers.
	tp := newTP(t, base.Edition2015)
	c, err := tp.parser("fn f() { let async = 1; let dyn = 2; let try = 3; let gen = 4; let await = 5; } trait T { fn m(u8); } type B = Box<Trait + Send>; type D = dyn::x;").ParseCrate()
	if err != nil {
		t.Fatal(err)
	}
	ta := c.Items[2].Kind.(*TyAlias)
	tp2 := ta.Ty.Kind.(*TyPath).Path.Segments[0].Args.(*AngleBracketedArgs).Args[0].(*Ty)
	if obj, ok := tp2.Kind.(*TyTraitObject); !ok || obj.Syntax != TraitObjectNone {
		t.Errorf("2015 bare trait object: %T", tp2.Kind)
	}
	if _, ok := c.Items[3].Kind.(*TyAlias).Ty.Kind.(*TyPath); !ok {
		t.Errorf("2015 dyn::x is a path")
	}
	tr := c.Items[1].Kind.(*Trait).Items[0].Kind.(*Fn)
	if _, ok := tr.Sig.Decl.Inputs[0].Pat.Kind.(*PatMissing); !ok {
		t.Errorf("2015 anonymous parameter")
	}
	// 2018+: they are keywords.
	for _, src := range []string{"fn f() { let async = 1; }", "fn f() { let dyn = 1; }", "fn f() { let try = 1; }"} {
		if _, err := newTP(t, base.Edition2018).parser(src).ParseCrate(); err == nil {
			t.Errorf("2018 accepted %q", src)
		}
	}
	if _, err := newTP(t, base.Edition2021).parser("fn f() { let gen = 1; }").ParseCrate(); err != nil {
		t.Errorf("2021 gen identifier: %v", err)
	}
	if _, err := newTP(t, base.Edition2024).parser("fn f() { let gen = 1; }").ParseCrate(); err == nil {
		t.Errorf("2024 accepted gen identifier")
	}
	// async blocks / closures and let chains.
	c, err = newTP(t, base.Edition2024).parser("fn f() { let a = async move { 1 }; let b = async || 1; if let Some(x) = y && let Some(z) = x && z > 1 {} let g = gen { yield 1; }; }").ParseCrate()
	if err != nil {
		t.Fatal(err)
	}
	stmts := c.Items[0].Kind.(*Fn).Body.Stmts
	if _, ok := stmts[0].Kind.(*Local).Init.Kind.(*ExprGen); !ok {
		t.Errorf("async block")
	}
	if _, ok := stmts[1].Kind.(*Local).Init.Kind.(*Closure); !ok {
		t.Errorf("async closure")
	}
	cond := stmts[2].Kind.(*StmtExpr).Expr.Kind.(*ExprIf).Cond.Kind.(*ExprBinary)
	if _, ok := cond.Lhs.Kind.(*ExprBinary).Lhs.Kind.(*ExprLet); !ok {
		t.Errorf("let chain")
	}
	if g := stmts[3].Kind.(*Local).Init.Kind.(*ExprGen); g.Kind != CoroutineGen {
		t.Errorf("gen block")
	}
	// In 2021 `gen { }` is a struct literal / path, not a gen block.
	c, err = newTP(t, base.Edition2021).parser("fn f() { let g = gen { x: 1 }; }").ParseCrate()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Items[0].Kind.(*Fn).Body.Stmts[0].Kind.(*Local).Init.Kind.(*StructExpr); !ok {
		t.Errorf("2021 gen struct literal")
	}
}

func TestParseStatementRules(t *testing.T) {
	tp := newTP(t, base.Edition2024)
	c, err := tp.parser("fn f() { if a {} - 1; match x {} & y; m! {} .f(); { 1 } x }").ParseCrate()
	if err != nil {
		t.Fatal(err)
	}
	st := c.Items[0].Kind.(*Fn).Body.Stmts
	kinds := make([]string, len(st))
	for i, s := range st {
		kinds[i] = strings.TrimPrefix(typeName(s.Kind), "*syntax.")
	}
	want := "StmtExpr StmtSemi StmtExpr StmtSemi StmtSemi StmtExpr StmtExpr"
	if got := strings.Join(kinds, " "); got != want {
		t.Errorf("statement kinds:\n got %s\nwant %s", got, want)
	}
	// Struct literals are not allowed in conditions.
	if _, err := tp.parser("fn f() { if S { x: 1 } == y {} }").ParseCrate(); err == nil {
		t.Errorf("struct literal in condition accepted")
	}
}

func typeName(v any) string {
	switch v.(type) {
	case *StmtExpr:
		return "*syntax.StmtExpr"
	case *StmtSemi:
		return "*syntax.StmtSemi"
	case *Local:
		return "*syntax.Local"
	case *MacCallStmt:
		return "*syntax.MacCallStmt"
	case *StmtItem:
		return "*syntax.StmtItem"
	case *StmtEmpty:
		return "*syntax.StmtEmpty"
	}
	return "?"
}

// TestParseTortureGolden parses the hand-written edge-case files under
// testdata/parser and compares the printed AST with the output of
// `rustc -Zunpretty=normal --edition E` stored next to them (*.pretty).
func TestParseTortureGolden(t *testing.T) {
	files, _ := filepath.Glob("testdata/parser/*.rs")
	if len(files) == 0 {
		t.Fatal("no torture files")
	}
	for _, path := range files {
		ed := base.Edition2024
		if strings.Contains(path, "2015") {
			ed = base.Edition2015
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(path + ".pretty")
		if err != nil {
			t.Fatal(err)
		}
		sm := base.NewSourceMap()
		f := sm.AddFile(path, src, 0, ed)
		krate, err := ParseFile(NewParseSess(sm), f)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		if got := PrintCrate(krate, PrintCrateOptions{SourceMap: sm, File: f, Edition: ed}); got != string(want) {
			t.Errorf("%s: printed AST differs from rustc:\n%s", path, got)
		}
	}
}

// TestParseRemovedPatternSyntax checks that the two pattern forms rustc
// itself rejects at this commit are rejected with rustc's message: `box`
// patterns (rustc: "`box` patterns have been removed", printed back as
// `deref!(..)` by its recovery) and a parenthesized guard pattern as a
// whole match arm (rustc: "unexpected parentheses surrounding `match` arm
// pattern"). Their recovered spellings (`deref!(p)`, `p if g`, and nested
// `Some((p if g))`) parse.
func TestParseRemovedPatternSyntax(t *testing.T) {
	for _, c := range []struct{ src, err string }{
		{"fn f(b: Box<(i32, i32)>) { let box (x, y) = b; }", "box patterns have been removed"},
		{"fn f() { match x { S { box a } => {} } }", "box patterns have been removed"},
		{"fn h(x: i32) -> i32 { match x { (y if y > 0) => y, _ => 0 } }", "unexpected parentheses surrounding `match` arm pattern"},
	} {
		_, err := newTP(t, base.Edition2024).parser(c.src).ParseCrate()
		if err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%q: got %v, want %q", c.src, err, c.err)
		}
	}
	for _, src := range []string{
		"fn f(b: Box<(i32, i32)>) -> i32 { let deref!((x, y)) = b; x + y }",
		"fn h(x: i32) -> i32 { match x { _ if y > 0 => y, Some((y if y > 0)) => y, (y) => 0 } }",
		"fn f(x: Result<i32, Void>) -> i32 { match x { Ok(v) => v, Err(!) , } }",
	} {
		if _, err := newTP(t, base.Edition2024).parser(src).ParseCrate(); err != nil {
			t.Errorf("%q: %v", src, err)
		}
	}
}

// TestParseCfgMetaItemExprMetavar checks that cfg predicates accept meta
// items pasted through `$e:expr` (rustc's AllowExprMetavar::Yes), while
// ordinary meta items do not.
func TestParseCfgMetaItemExprMetavar(t *testing.T) {
	tp := newTP(t, base.Edition2021)
	expr := MetaVarKind{Tag: MetaVarExpr}
	mi, err := tp.parser(mv{expr, "any(true, unix)"}).ParseCfgMetaItemInner()
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := mi.Name(); n != "any" {
		t.Fatalf("got %+v", mi)
	}
	if l, _ := mi.MetaItemList(); len(l) != 2 || l[0].Lit == nil || !l[1].HasName("unix") {
		t.Errorf("list %+v", l)
	}
	mi, err = tp.parser("all", grp{Paren, []any{mv{expr, "unix"}, ", not", grp{Paren, []any{mv{expr, "windows"}}}}}).ParseCfgMetaItemInner()
	if err != nil {
		t.Fatal(err)
	}
	if l, _ := mi.MetaItemList(); len(l) != 2 || !l[0].HasName("unix") {
		t.Errorf("nested list %+v", l)
	}
	mi, err = tp.parser(mv{MetaVarKind{Tag: MetaVarExpr, CanBeginLiteralMaybeMinus: true}, "true"}).ParseCfgMetaItemInner()
	if err != nil || mi.Lit == nil {
		t.Errorf("literal: %+v %v", mi, err)
	}
	if _, err := tp.parser(mv{expr, "any(unix)"}).ParseMetaItemInner(); err == nil {
		t.Errorf("plain meta item accepted an expr metavariable")
	}
}
