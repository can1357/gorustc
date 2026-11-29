package syntax

import (
	"testing"

	"cmd/compile/internal/rust/base"
)

func TestNtIdentToken(t *testing.T) {
	sp := base.Span{Lo: 1, Hi: 4}
	id := base.Ident{Name: "foo", Span: sp}
	nt := NewNtIdentToken(id, IdentNormal)
	plain := NewIdentToken("foo", IdentNormal, sp)
	if !nt.IsInterpolated() || plain.IsInterpolated() {
		t.Fatal("IsInterpolated")
	}
	if nt.Kind != TokIdent || nt.Name() != "foo" || nt.Span != sp || !nt.IsIdentNamed("foo") {
		t.Fatal("NtIdent must behave as a plain identifier")
	}
	if got, _, ok := nt.Ident(); !ok || got != id {
		t.Fatal("Ident()")
	}
	// The transcriber moves the token to the metavariable span; the
	// identifier keeps its own span.
	mv := base.Span{Lo: 10, Hi: 12, Ctxt: 3}
	moved := nt.WithSpan(mv)
	if moved.Span != mv || moved.UninterpolatedSpan() != sp || !moved.IsInterpolated() {
		t.Fatalf("WithSpan on NtIdent: span %v, ident span %v", moved.Span, moved.UninterpolatedSpan())
	}
	if got, _, _ := moved.Ident(); got != id {
		t.Fatalf("Ident() after WithSpan: %v", got)
	}
	if got, _ := moved.NonRawIdent(); got != id {
		t.Fatalf("NonRawIdent() after WithSpan: %v", got)
	}
	if u := moved.Uninterpolate(); u.IsInterpolated() || u.Span != sp || u != plain {
		t.Fatalf("Uninterpolate: %+v", u)
	}
	if !moved.SameKind(nt) {
		t.Fatal("SameKind must ignore the metavariable span")
	}
	other := NewNtIdentToken(base.Ident{Name: "foo", Span: base.Span{Lo: 1, Hi: 4, Ctxt: 9}}, IdentNormal)
	if other.SameKind(nt) {
		t.Fatal("SameKind must compare the identifier's hygiene context")
	}
	if _, ok := NewToken(TokSingleQuote, sp).Glue(moved); ok {
		t.Fatal("' must not glue with an interpolated identifier")
	}
	if nt.SameKind(plain) {
		t.Fatal("SameKind must distinguish NtIdent from Ident")
	}
	lt := NewNtLifetimeToken(base.Ident{Name: "'a", Span: sp}, IdentNormal)
	if !lt.IsInterpolated() || lt.Kind != TokLifetime || lt.Name() != "'a" {
		t.Fatal("NtLifetime")
	}

	ed := func(base.Span) base.Edition { return base.Edition2021 }
	paren := NewDelimitedTree(DelimSpan{}, DelimSpacing{}, Paren, TokenStream{})
	bang := TokenAlone(NewToken(TokBang, sp))
	cases := []struct {
		ts   []TokenTree
		want string
	}{
		{[]TokenTree{TokenAlone(plain), paren}, "foo()"},
		{[]TokenTree{TokenAlone(nt), paren}, "foo ()"},
		{[]TokenTree{TokenAlone(plain), bang, paren}, "foo! ()"},
		{[]TokenTree{TokenAlone(nt), bang, paren}, "foo ! ()"},
		{[]TokenTree{TokenAlone(NewToken(TokDollar, sp)), TokenAlone(plain)}, "$foo"},
		{[]TokenTree{TokenAlone(NewToken(TokDollar, sp)), TokenAlone(nt)}, "$ foo"},
		{[]TokenTree{TokenJointHidden(nt), TokenAlone(plain)}, "foo foo"},
	}
	for _, c := range cases {
		if got := TTsToString(NewTokenStream(c.ts), ed); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

// TestNtIdentParserSpans checks that the parser sees an interpolated
// identifier's metavariable span as the token span (so spans derived from
// prev_token end at `$n`), and its own span in the AST identifier.
func TestNtIdentParserSpans(t *testing.T) {
	sm := base.NewSourceMap()
	src := "impl X {}"
	f := sm.AddFile("t.rs", []byte(src), 0, base.Edition2021)
	ts, err := LexFile(f)
	if err != nil {
		t.Fatal(err)
	}
	identSpan := base.Span{Lo: 1000, Hi: 1001}
	trees := append([]TokenTree(nil), ts.Trees()...)
	mvSpan := trees[1].Token.Span
	trees[1] = TokenAlone(NewNtIdentToken(base.Ident{Name: "X", Span: identSpan}, IdentNormal).WithSpan(mvSpan))
	it, err := NewParser(NewParseSess(sm), NewTokenStream(trees)).ParseItem()
	if err != nil {
		t.Fatal(err)
	}
	impl := it.Kind.(*Impl)
	path := impl.SelfTy.Kind.(*TyPath).Path
	if got := path.Segments[0].Ident.Span; got != identSpan {
		t.Errorf("self type identifier span %v, want the identifier's own span %v", got, identSpan)
	}
	if wc := impl.Generics.WhereClause.Span; wc.Lo != mvSpan.Hi || wc.Hi != mvSpan.Hi {
		t.Errorf("where clause span %v, want empty at the end of the metavariable span %v", wc, mvSpan)
	}
}
