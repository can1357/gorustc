package syntax

import (
	"testing"

	"cmd/compile/internal/rust/base"
)

func TestKeywordsByEdition(t *testing.T) {
	tests := []struct {
		name                       string
		r2015, r2018, r2021, r2024 bool
	}{
		{"fn", true, true, true, true},
		{"self", true, true, true, true},
		{"_", true, true, true, true},
		{"$crate", true, true, true, true},
		{"yield", true, true, true, true},
		{"macro", true, true, true, true},
		{"async", false, true, true, true},
		{"await", false, true, true, true},
		{"dyn", false, true, true, true},
		{"try", false, true, true, true},
		{"gen", false, false, false, true},
		{"union", false, false, false, false},
		{"macro_rules", false, false, false, false},
		{"safe", false, false, false, false},
		{"raw", false, false, false, false},
		{"foo", false, false, false, false},
		{"'static", false, false, false, false},
	}
	eds := []base.Edition{base.Edition2015, base.Edition2018, base.Edition2021, base.Edition2024}
	for _, tc := range tests {
		want := []bool{tc.r2015, tc.r2018, tc.r2021, tc.r2024}
		for i, ed := range eds {
			if got := IsReservedName(tc.name, ed); got != want[i] {
				t.Errorf("IsReservedName(%q, %s) = %v", tc.name, ed, got)
			}
		}
	}
	if !IsUsedKeywordName("dyn", base.Edition2018) || IsUsedKeywordName("dyn", base.Edition2015) {
		t.Error("dyn used-keyword classification")
	}
	if !IsUnusedKeywordName("gen", base.Edition2024) || IsUnusedKeywordName("gen", base.Edition2021) {
		t.Error("gen unused-keyword classification")
	}
	if !IsUnusedKeywordName("try", base.Edition2018) || IsUsedKeywordName("try", base.Edition2024) {
		t.Error("try classification")
	}
	if !IsWeakKeyword("union") || !IsWeakKeyword("auto") || IsWeakKeyword("fn") {
		t.Error("weak keywords")
	}
	if CanBeRaw("self") || CanBeRaw("_") || CanBeRaw("crate") || !CanBeRaw("fn") || !CanBeRaw("foo") {
		t.Error("CanBeRaw")
	}
	if !IsRawGuess("async", base.Edition2018) || IsRawGuess("async", base.Edition2015) || IsRawGuess("self", base.Edition2021) {
		t.Error("IsRawGuess")
	}
	if IsReservedLifetimeName("static", base.Edition2021) || !IsReservedLifetimeName("fn", base.Edition2021) {
		t.Error("IsReservedLifetimeName")
	}
}

func tok(k TokenKind) Token { return Token{Kind: k} }

func TestGlueAndBreak(t *testing.T) {
	glue := []struct {
		a, b, want TokenKind
	}{
		{TokEq, TokEq, TokEqEq}, {TokEq, TokGt, TokFatArrow}, {TokLt, TokEq, TokLe}, {TokLt, TokLt, TokShl},
		{TokLt, TokLe, TokShlEq}, {TokLt, TokMinus, TokLArrow}, {TokGt, TokEq, TokGe}, {TokGt, TokGt, TokShr},
		{TokGt, TokGe, TokShrEq}, {TokBang, TokEq, TokNe}, {TokPlus, TokEq, TokPlusEq},
		{TokMinus, TokEq, TokMinusEq}, {TokMinus, TokGt, TokRArrow}, {TokStar, TokEq, TokStarEq},
		{TokSlash, TokEq, TokSlashEq}, {TokPercent, TokEq, TokPercentEq}, {TokCaret, TokEq, TokCaretEq},
		{TokAnd, TokEq, TokAndEq}, {TokAnd, TokAnd, TokAndAnd}, {TokOr, TokEq, TokOrEq}, {TokOr, TokOr, TokOrOr},
		{TokShl, TokEq, TokShlEq}, {TokShr, TokEq, TokShrEq}, {TokDot, TokDot, TokDotDot},
		{TokDot, TokDotDot, TokDotDotDot}, {TokDotDot, TokDot, TokDotDotDot}, {TokDotDot, TokEq, TokDotDotEq},
		{TokColon, TokColon, TokPathSep},
	}
	for _, tc := range glue {
		a := Token{Kind: tc.a, Span: base.Span{Lo: 1, Hi: 2}}
		b := Token{Kind: tc.b, Span: base.Span{Lo: 2, Hi: 3}}
		g, ok := a.Glue(b)
		if !ok || g.Kind != tc.want || g.Span != (base.Span{Lo: 1, Hi: 3}) {
			t.Errorf("glue %s %s = %s %v", TokenKindString(a), TokenKindString(b), TokenKindString(g), ok)
		}
	}
	for _, pair := range [][2]TokenKind{{TokEqEq, TokEq}, {TokComma, TokComma}, {TokAndAnd, TokAnd}, {TokPathSep, TokColon}, {TokDotDotDot, TokDot}} {
		if _, ok := tok(pair[0]).Glue(tok(pair[1])); ok {
			t.Errorf("glue %s %s should fail", TokenKindString(tok(pair[0])), TokenKindString(tok(pair[1])))
		}
	}
	lt, _ := Token{Kind: TokSingleQuote}.Glue(NewIdentToken("a", IdentNormal, base.Span{}))
	if lt.Kind != TokLifetime || lt.Name() != "'a" {
		t.Errorf("glue ' a = %v", lt)
	}

	brk := []struct {
		k      TokenKind
		n      int
		a, b   TokenKind
		aLo    base.Pos
		aHi    base.Pos
		bLo    base.Pos
		srcLen base.Pos
	}{
		{TokShr, 1, TokGt, TokGt, 10, 11, 11, 2},
		{TokShl, 1, TokLt, TokLt, 10, 11, 11, 2},
		{TokAndAnd, 1, TokAnd, TokAnd, 10, 11, 11, 2},
		{TokOrOr, 1, TokOr, TokOr, 10, 11, 11, 2},
		{TokGe, 1, TokGt, TokEq, 10, 11, 11, 2},
		{TokShrEq, 1, TokGt, TokGe, 10, 11, 11, 3},
		{TokShrEq, 2, TokShr, TokEq, 10, 12, 12, 3},
		{TokShlEq, 1, TokLt, TokLe, 10, 11, 11, 3},
		{TokDotDotDot, 2, TokDotDot, TokDot, 10, 12, 12, 3},
		{TokDotDotEq, 2, TokDotDot, TokEq, 10, 12, 12, 3},
		{TokPathSep, 1, TokColon, TokColon, 10, 11, 11, 2},
		{TokFatArrow, 1, TokEq, TokGt, 10, 11, 11, 2},
	}
	for _, tc := range brk {
		x := Token{Kind: tc.k, Span: base.Span{Lo: 10, Hi: 10 + tc.srcLen, Ctxt: 7}}
		a, b, ok := x.BreakTwo(tc.n)
		if !ok || a.Kind != tc.a || b.Kind != tc.b || a.Span.Lo != tc.aLo || a.Span.Hi != tc.aHi ||
			b.Span.Lo != tc.bLo || b.Span.Hi != x.Span.Hi || a.Span.Ctxt != 7 || b.Span.Ctxt != 7 {
			t.Errorf("break %s at %d: %s%v %s%v %v", TokenKindString(x), tc.n, TokenKindString(a), a.Span,
				TokenKindString(b), b.Span, ok)
		}
		// Breaking and re-gluing round-trips.
		if g, ok := a.Glue(b); !ok || g.Kind != tc.k {
			t.Errorf("reglue %s: %s", TokenKindString(x), TokenKindString(g))
		}
	}
	if _, _, ok := tok(TokComma).BreakTwo(1); ok {
		t.Error("break , should fail")
	}
}

func TestTokenClassification(t *testing.T) {
	id := func(s string) Token { return NewIdentToken(s, IdentNormal, base.Span{}) }
	raw := func(s string) Token { return NewIdentToken(s, IdentRaw, base.Span{}) }
	ed15, ed21 := base.Edition2015, base.Edition2021
	checks := []struct {
		name string
		got  bool
		want bool
	}{
		{"x can begin expr", id("x").CanBeginExpr(ed21), true},
		{"match can begin expr", id("match").CanBeginExpr(ed21), true},
		{"fn cannot begin expr", id("fn").CanBeginExpr(ed21), false},
		{"r#fn can begin expr", raw("fn").CanBeginExpr(ed21), true},
		{"dyn 2015 is ident, can begin expr", id("dyn").CanBeginExpr(ed15), true},
		{"dyn 2021 cannot begin expr", id("dyn").CanBeginExpr(ed21), false},
		{"self can begin expr", id("self").CanBeginExpr(ed21), true},
		{"# can begin expr", tok(TokPound).CanBeginExpr(ed21), true},
		{"dyn can begin type", id("dyn").CanBeginType(ed21), true},
		{"fn can begin type", id("fn").CanBeginType(ed21), true},
		{"let cannot begin type", id("let").CanBeginType(ed21), false},
		{"? can begin type", tok(TokQuestion).CanBeginType(ed21), true},
		{"<< is path start", tok(TokShl).IsPathStart(ed21), true},
		{"crate is path start", id("crate").IsPathStart(ed21), true},
		{"async 2021 not path start", id("async").IsPathStart(ed21), false},
		{"async 2015 path start", id("async").IsPathStart(ed15), true},
		{"| begins or-pattern", tok(TokOr).CanBeginPattern(NtPatWithOr), true},
		{"| not pat_param", tok(TokOr).CanBeginPattern(NtPatParam), false},
		{"true begins const arg", id("true").CanBeginConstArg(), true},
		{"r#true not const arg", raw("true").CanBeginConstArg(), false},
		{"struct begins item", id("struct").CanBeginItem(), true},
		{"- begins lit", tok(TokMinus).CanBeginLiteralMaybeMinus(), true},
		{"is keyword", id("fn").IsKeyword(KwFn), true},
		{"raw not keyword", raw("fn").IsKeyword(KwFn), false},
		{"case insensitive", id("FN").IsKeywordCase(KwFn, true), true},
		{"punct", tok(TokShrEq).IsPunct(), true},
		{"delims not punct", tok(TokOpenParen).IsPunct(), false},
		{"reserved", id("gen").IsReservedIdent(base.Edition2024), true},
		{"gen 2021 not reserved", id("gen").IsReservedIdent(ed21), false},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s: got %v", c.name, c.got)
		}
	}
	mv := NewInvisibleToken(true, InvisibleOrigin{MetaVar: MetaVarKind{Tag: MetaVarExpr, Expr: NtExpr2021,
		CanBeginLiteralMaybeMinus: true}}, base.Span{})
	if o := mv.Origin(); o.ProcMacro || o.MetaVar.Tag != MetaVarExpr || o.MetaVar.Expr != NtExpr2021 ||
		!o.MetaVar.CanBeginLiteralMaybeMinus || o.MetaVar.CanBeginStringLiteral {
		t.Errorf("invisible origin round trip: %+v", o)
	}
	if !mv.CanBeginExpr(ed21) || !mv.CanBeginLiteralMaybeMinus() || mv.CanBeginStringLiteral() || !mv.IsMetaVarExpr() {
		t.Error("metavar expr classification")
	}
	if nk, ok := NonterminalKindFromName("pat", ed15); !ok || nk.Pat != NtPatParamInferred {
		t.Error("pat in 2015")
	}
	if nk, ok := NonterminalKindFromName("expr", base.Edition2024); !ok || nk.Expr != NtExpr || nk.String() != "expr" {
		t.Error("expr in 2024")
	}
}

func TestLitTokenRoundTrip(t *testing.T) {
	l := Lit{Kind: LitStr, Symbol: "abc", Suffix: "suf"}
	tk := NewLitToken(l, base.Span{})
	if got := tk.Lit(); got != l {
		t.Errorf("lit round trip: %+v", got)
	}
	if TokenKindString(tk) != `"abc"suf` {
		t.Errorf("lit print: %s", TokenKindString(tk))
	}
	l2 := Lit{Kind: LitByteStrRaw, N: 3, Symbol: `a"#b`}
	if got := NewLitToken(l2, base.Span{}).Lit(); got != l2 || l2.String() != `br###"a"#b"###` {
		t.Errorf("raw lit round trip: %+v %s", got, l2.String())
	}
}
