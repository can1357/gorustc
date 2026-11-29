package hir

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// Unit tests of the HIR pretty-printer on hand-built HIR. The
// differential tests against rustc live in package lower (they need
// lowering to produce HIR).

func pIdent(name string) base.Ident { return base.Ident{Name: name} }

func pPath(names ...string) *Path {
	p := &Path{}
	for _, n := range names {
		p.Segments = append(p.Segments, &PathSegment{Ident: pIdent(n)})
	}
	return p
}

func pExpr(k ExprKind) *Expr { return &Expr{Kind: k} }

func pVar(name string) *Expr { return pExpr(&ExprPath{QPath: &QPathResolved{Path: pPath(name)}}) }

func pInt(v uint64) *Expr {
	return pExpr(&ExprLit{Lit: Lit{Kind: LitInt, Int: base.U128From64(v)}})
}

func pBin(op BinOpKind, l, r *Expr) *Expr {
	return pExpr(&ExprBinary{Op: BinOp{Node: op}, Lhs: l, Rhs: r})
}

func pTy(names ...string) *Ty {
	return &Ty{Kind: &TyPath{QPath: &QPathResolved{Path: pPath(names...)}}}
}

func TestPrettyExprPrecedence(t *testing.T) {
	a, b, c := pVar("a"), pVar("b"), pVar("c")
	tests := []struct {
		e    *Expr
		want string
	}{
		{pBin(BinMul, pBin(BinAdd, a, b), c), "(a + b) * c"},
		{pBin(BinAdd, a, pBin(BinMul, b, c)), "a + b * c"},
		{pBin(BinSub, a, pBin(BinSub, b, c)), "a - (b - c)"},
		{pBin(BinSub, pBin(BinSub, a, b), c), "a - b - c"},
		{pBin(BinEq, pBin(BinLt, a, b), c), "(a < b) == c"},
		{pBin(BinLt, pExpr(&ExprCast{Expr: a, Ty: pTy("i32")}), b), "(a as i32) < b"},
		{pBin(BinShl, pExpr(&ExprCast{Expr: a, Ty: pTy("u8")}), b), "(a as u8) << b"},
		{pExpr(&ExprUnary{Op: UnNeg, Expr: pBin(BinAdd, a, b)}), "-(a + b)"},
		{pExpr(&ExprUnary{Op: UnDeref, Expr: pExpr(&ExprUnary{Op: UnDeref, Expr: a})}), "**a"},
		{pExpr(&ExprAddrOf{Kind: BorrowRaw, Mutbl: Mut, Expr: a}), "&raw mut a"},
		{pExpr(&ExprAddrOf{Kind: BorrowRef, Mutbl: Not, Expr: pBin(BinAdd, a, b)}), "&(a + b)"},
		{pExpr(&ExprFieldAccess{Expr: pBin(BinAdd, a, b), Field: pIdent("x")}), "(a + b).x"},
		{pExpr(&ExprCall{Fn: pExpr(&ExprFieldAccess{Expr: a, Field: pIdent("f")}), Args: []*Expr{b}}), "(a.f)(b)"},
		{pExpr(&ExprAssign{Lhs: a, Rhs: pExpr(&ExprAssign{Lhs: b, Rhs: c})}), "a = b = c"},
		{pExpr(&ExprAssignOp{Op: AssignOp{Node: ShlAssign}, Lhs: a, Rhs: b}), "a <<= b"},
		{pExpr(&ExprRet{Value: pBin(BinAdd, a, b)}), "return a + b"},
		{pExpr(&ExprTup{Elems: []*Expr{a}}), "(a,)"},
		{pExpr(&ExprIndex{Base: pExpr(&ExprCast{Expr: a, Ty: pTy("T")}), Index: b}), "(a as T)[b]"},
		{pExpr(&ExprDropTemps{Expr: a}), "{ let _t = a; _t }"},
	}
	for _, tt := range tests {
		if got := PrettyExpr(nil, tt.e); got != tt.want {
			t.Errorf("PrettyExpr = %q, want %q", got, tt.want)
		}
	}
}

func TestPrettyTyAndPat(t *testing.T) {
	ty := &Ty{Kind: &TyRef{Mutbl: Mut, Elem: &Ty{Kind: &TySlice{Elem: pTy("u8")}}}}
	if got := PrettyTy(ty); got != "&mut [u8]" {
		t.Errorf("PrettyTy = %q", got)
	}
	ptr := &Ty{Kind: &TyPtr{Mutbl: Not, Elem: &Ty{Kind: &TyTup{Elems: []*Ty{pTy("i32")}}}}}
	if got := PrettyTy(ptr); got != "*const (i32,)" {
		t.Errorf("PrettyTy = %q", got)
	}
	bind := func(name string, m BindingMode) *Pat {
		return &Pat{Kind: &PatBinding{Mode: m, Ident: pIdent(name)}}
	}
	tup := &Pat{Kind: &PatTuple{Pats: []*Pat{
		bind("a", BindingMode{Mut: Mut}),
		bind("b", BindingMode{ByRef: ByRef{Yes: true, Mutability: Mut}}),
		{Kind: &PatWild{}},
	}, DotDot: DotDotPos{pos: 2}}}
	// rustc prints no space after `..,`.
	if got := PrettyPat(tup); got != "(mut a, ref mut b, ..,_)" {
		t.Errorf("PrettyPat = %q", got)
	}
}

func TestPrettyLitDisplay(t *testing.T) {
	tests := []struct {
		l    Lit
		want string
	}{
		{Lit{Kind: LitStr, Str: "a\n\"b\""}, `"a\n\"b\""`},
		{Lit{Kind: LitStr, Str: `x\y`, Style: StrStyle{Raw: true, Hashes: 1}}, `r#"x\y"#`},
		{Lit{Kind: LitByteStr, Str: "\x00\xff"}, `b"\x00\xff"`},
		{Lit{Kind: LitCStr, Str: "hi\x00"}, `c"hi\x00"`},
		{Lit{Kind: LitChar, Char: '\''}, `'\''`},
		{Lit{Kind: LitByte, Byte: 'x'}, `b'x'`},
		{Lit{Kind: LitInt, Int: base.U128From64(7), IntType: LitIntType{Kind: LitIntUnsigned, Uint: U8}}, "7u8"},
		{Lit{Kind: LitFloat, Str: "1.5", FloatType: LitFloatType{Suffixed: true, Ty: F32}}, "1.5f32"},
		{Lit{Kind: LitBool, Bool: true}, "true"},
	}
	for _, tt := range tests {
		if got := LitDisplay(&tt.l); got != tt.want {
			t.Errorf("LitDisplay(%v) = %q, want %q", tt.l.Kind, got, tt.want)
		}
	}
}

// TestPrettyExprAnn checks the -Zunpretty=hir,typed hook brackets every
// expression.
func TestPrettyExprAnn(t *testing.T) {
	e := pBin(BinAdd, pVar("a"), pInt(1))
	opts := &PrettyOptions{ExprAnn: func(p *syntax.Printer, _ BodyId, e *Expr, post bool) {
		if post {
			p.Word(")")
		} else {
			p.Word("(")
		}
	}}
	got := prettyToString(nil, opts, func(s *prettyState) { s.printExpr(e) })
	if want := "((a) + (1))"; got != want {
		t.Errorf("annotated = %q, want %q", got, want)
	}
}
