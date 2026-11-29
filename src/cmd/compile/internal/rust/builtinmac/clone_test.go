package builtinmac

import (
	"bytes"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// Hand-built AST helpers. Every node gets distinct spans and ids so that
// structural equality is meaningful.

var cloneTestID syntax.NodeId

func nid() syntax.NodeId { cloneTestID++; return cloneTestID }

func csp(n int) base.Span {
	return base.Span{Lo: base.Pos(n), Hi: base.Pos(n + 1), Ctxt: base.SyntaxCtxt(n % 3)}
}

func cid(name string, n int) base.Ident { return base.Ident{Name: name, Span: csp(n)} }

func cpath(names ...string) syntax.Path {
	p := syntax.Path{Span: csp(len(names))}
	for i, n := range names {
		p.Segments = append(p.Segments, syntax.PathSegment{Ident: cid(n, i), ID: nid()})
	}
	return p
}

func cty(name string) *syntax.Ty {
	return &syntax.Ty{ID: nid(), Kind: &syntax.TyPath{Path: cpath(name)}, Span: csp(7)}
}

func cexpr(k syntax.ExprKind) *syntax.Expr {
	return &syntax.Expr{ID: nid(), Kind: k, Span: csp(11), Tokens: cTokens()}
}

func cpathExpr(name string) *syntax.Expr { return cexpr(&syntax.ExprPath{Path: cpath(name)}) }

func clit(sym string) *syntax.Expr {
	return cexpr(&syntax.ExprLit{Lit: syntax.Lit{Kind: syntax.LitInteger, Symbol: sym}})
}

func cpat(name string) *syntax.Pat {
	return &syntax.Pat{ID: nid(), Kind: &syntax.PatIdent{Ident: cid(name, 3)}, Span: csp(3)}
}

func cTokens() syntax.TokenStream {
	return syntax.NewTokenStream([]syntax.TokenTree{
		syntax.TokenAlone(syntax.NewIdentToken("a", 0, csp(1))),
		syntax.TokenJoint(syntax.DummyToken()),
	})
}

func cAttrs() []*syntax.Attribute {
	var g syntax.AttrIdGenerator
	return []*syntax.Attribute{
		syntax.MkAttrWord(&g, syntax.AttrOuter, "inline", csp(20), base.Edition2021),
		syntax.MkAttrNestedWord(&g, syntax.AttrOuter, "derive", "Clone", csp(21), base.Edition2021),
		syntax.MkAttrNameValueStr(&g, syntax.AttrOuter, "doc", "text", csp(22), base.Edition2021),
		syntax.MkDocComment(&g, 0, syntax.AttrInner, "doc comment", csp(23)),
		{
			Kind: syntax.AttrSynthetic,
			Synthetic: &syntax.SyntheticAttr{Entry: syntax.CfgEntry{
				Kind: syntax.CfgAll,
				Items: []*syntax.CfgEntry{
					{Name: "unix", Span: csp(24)},
					{Name: "feature", Value: "x", HasValue: true, Version: &syntax.RustcVersion{Major: 1, Minor: 80}},
					{Items: []*syntax.CfgEntry{}},
				},
			}},
			Span: csp(25),
		},
	}
}

func cbound(name string) syntax.GenericBound {
	p := cpath("core", name)
	p.Segments[1].Args = &syntax.AngleBracketedArgs{Span: csp(30), Args: []syntax.AngleBracketedArg{
		cty("T"),
		&syntax.Lifetime{ID: nid(), Ident: cid("'a", 31)},
		&syntax.AnonConst{ID: nid(), Value: clit("3")},
		&syntax.AssocItemConstraint{ID: nid(), Ident: cid("Output", 32),
			Kind: &syntax.AssocConstraintEquality{Term: cty("U")}},
		&syntax.AssocItemConstraint{ID: nid(), Ident: cid("Item", 33),
			Kind: &syntax.AssocConstraintBound{Bounds: []syntax.GenericBound{&syntax.Lifetime{ID: nid()}}}},
	}}
	return &syntax.PolyTraitRef{
		BoundGenericParams: []*syntax.GenericParam{{ID: nid(), Ident: cid("'b", 34), Kind: &syntax.GenericParamLifetime{}}},
		TraitRef:           syntax.TraitRef{Path: p, RefID: nid()},
		Span:               csp(35),
	}
}

func cGenerics() syntax.Generics {
	return syntax.Generics{
		Params: []*syntax.GenericParam{
			{ID: nid(), Ident: cid("'a", 40), Kind: &syntax.GenericParamLifetime{},
				Bounds: []syntax.GenericBound{&syntax.Lifetime{ID: nid(), Ident: cid("'static", 41)}}},
			{ID: nid(), Ident: cid("T", 42), Attrs: cAttrs()[:1], Kind: &syntax.GenericParamType{Default: cty("u8")},
				Bounds: []syntax.GenericBound{cbound("Iterator"), &syntax.PreciseCapturing{
					Args: []syntax.PreciseCapturingArg{&syntax.Lifetime{ID: nid()}, &syntax.PreciseCapturingPath{Path: cpath("T"), ID: nid()}}}}},
			{ID: nid(), Ident: cid("N", 43), Kind: &syntax.GenericParamConst{Ty: cty("usize"),
				Default: &syntax.AnonConst{ID: nid(), Value: clit("4")}}, Tokens: cTokens()},
		},
		WhereClause: syntax.WhereClause{HasWhereToken: true, Predicates: []*syntax.WherePredicate{
			{ID: nid(), Kind: &syntax.WhereBoundPredicate{BoundedTy: cty("T"), Bounds: []syntax.GenericBound{cbound("Clone")}}},
			{ID: nid(), Kind: &syntax.WhereRegionPredicate{Lifetime: syntax.Lifetime{ID: nid()},
				Bounds: []syntax.GenericBound{&syntax.Lifetime{ID: nid()}}}},
		}},
		Span: csp(44),
	}
}

func cBlock(stmts ...*syntax.Stmt) *syntax.Block {
	return &syntax.Block{Stmts: stmts, ID: nid(), Span: csp(50)}
}

func cstmt(k syntax.StmtKind) *syntax.Stmt {
	return &syntax.Stmt{ID: nid(), Kind: k, Span: csp(51), Tokens: cTokens()}
}

func cFnDecl() *syntax.FnDecl {
	return &syntax.FnDecl{
		Inputs: []*syntax.Param{{Attrs: cAttrs()[:1], Ty: cty("i32"), Pat: cpat("x"), ID: nid()}},
		Output: syntax.FnRetTy{Ty: &syntax.Ty{ID: nid(), Kind: &syntax.TyRef{Lifetime: &syntax.Lifetime{ID: nid()}, Elem: cty("str")}}},
	}
}

func cStructItem() *syntax.Item {
	vis := cpath("crate")
	return &syntax.Item{
		Attrs: cAttrs(),
		ID:    nid(),
		Span:  csp(60),
		Vis:   syntax.Visibility{Kind: syntax.VisRestricted, Path: &vis, ID: nid()},
		Kind: &syntax.ItemStruct{
			Ident:    cid("S", 61),
			Generics: cGenerics(),
			Data: syntax.VariantData{Kind: syntax.VariantStruct, CtorID: nid(), Fields: []*syntax.FieldDef{
				{Attrs: cAttrs()[1:2], ID: nid(), Ident: cid("a", 62), Ty: cty("T"),
					Extras: &syntax.FieldDefExtras{Default: &syntax.AnonConst{ID: nid(), Value: clit("0")}}},
				{ID: nid(), Ident: cid("b", 63), Vis: syntax.Visibility{Kind: syntax.VisPublic},
					Ty: &syntax.Ty{ID: nid(), Kind: &syntax.TyArray{Elem: cty("u8"), Len: &syntax.AnonConst{ID: nid(), Value: cpathExpr("N")}}}},
				{ID: nid(), Ident: cid("c", 64), Ty: &syntax.Ty{ID: nid(), Kind: &syntax.FnPtrTy{
					GenericParams: []*syntax.GenericParam{}, Decl: cFnDecl()}}},
				{ID: nid(), Ident: cid("d", 65), Ty: &syntax.Ty{ID: nid(), Kind: &syntax.TyPat{Ty: cty("u32"),
					Pat: &syntax.TyPattern{ID: nid(), Kind: &syntax.TyPatOr{Pats: []*syntax.TyPattern{
						{ID: nid(), Kind: &syntax.TyPatRange{Start: &syntax.AnonConst{ID: nid(), Value: clit("1")}}},
						{ID: nid(), Kind: &syntax.TyPatNotNull{}},
					}}}}}},
			}},
		},
		Tokens: cTokens(),
	}
}

func cFormatArgs() *syntax.FormatArgs {
	fa := &syntax.FormatArgs{
		Span: csp(70),
		Template: []syntax.FormatArgsPiece{
			{Literal: "x = "},
			{Placeholder: &syntax.FormatPlaceholder{Argument: syntax.FormatArgPosition{Index: 0, IndexOK: true},
				FormatOptions: syntax.FormatOptions{Width: &syntax.FormatCount{Literal: 5}, Precision: &syntax.FormatCount{IsArg: true}}}},
			{Placeholder: &syntax.FormatPlaceholder{Argument: syntax.FormatArgPosition{Index: 1, IndexOK: true}}},
		},
		UncookedFmtStr: syntax.Lit{Symbol: "x = {:5.*} {name} {cap}"},
	}
	fa.Arguments.Add(syntax.FormatArgument{OriginalSpan: csp(71), Expr: cpathExpr("x")})
	fa.Arguments.Add(syntax.FormatArgument{Kind: syntax.FormatArgumentKind{Kind: syntax.FormatArgNamed, Ident: cid("name", 72)}, Expr: clit("1")})
	fa.Arguments.Add(syntax.FormatArgument{Kind: syntax.FormatArgumentKind{Kind: syntax.FormatArgCaptured, Ident: cid("cap", 73)}, Expr: cpathExpr("cap")})
	return fa
}

func cExprTree() *syntax.Expr {
	closure := cexpr(&syntax.Closure{
		Binder:          syntax.ClosureBinder{Present: true, GenericParams: []*syntax.GenericParam{{ID: nid(), Kind: &syntax.GenericParamLifetime{}}}},
		CoroutineMarker: &syntax.CoroutineMarker{ClosureID: nid()},
		FnDecl:          cFnDecl(),
		Body:            cexpr(&syntax.ExprBinary{Op: syntax.BinOp{Kind: syntax.BinAdd}, Lhs: cpathExpr("x"), Rhs: clit("1")}),
	})
	asm := cexpr(&syntax.InlineAsm{
		Template:     []syntax.InlineAsmTemplatePiece{{String: "mov "}, {IsPlaceholder: true, OperandIdx: 0}},
		TemplateStrs: []syntax.InlineAsmTemplateStr{{Symbol: "mov {}"}},
		Operands: []syntax.InlineAsmOperand{
			{Kind: syntax.AsmOperandInOut, Reg: syntax.InlineAsmRegOrRegClass{Name: "eax"}, Expr: cpathExpr("a"), OutExpr: cpathExpr("b")},
			{Kind: syntax.AsmOperandConst, AnonConst: &syntax.AnonConst{ID: nid(), Value: clit("2")}},
			{Kind: syntax.AsmOperandSym, Sym: &syntax.InlineAsmSym{ID: nid(), QSelf: &syntax.QSelf{Ty: cty("S")}, Path: cpath("f")}},
			{Kind: syntax.AsmOperandLabel, Block: cBlock()},
		},
		ClobberAbis: []syntax.InlineAsmClobberAbi{{Abi: "C"}},
		LineSpans:   []base.Span{csp(80), csp(81)},
	})
	mac := &syntax.MacCall{Path: cpath("println"), Args: &syntax.DelimArgs{Delim: syntax.Delimiter{}, Tokens: cTokens()}}
	body := cBlock(
		cstmt(&syntax.Local{ID: nid(), Pat: cpat("y"), Ty: cty("i32"), Init: closure, Else: cBlock(), Attrs: cAttrs()[:1]}),
		cstmt(&syntax.StmtSemi{Expr: asm}),
		cstmt(&syntax.MacCallStmt{Mac: mac, Attrs: []*syntax.Attribute{}}),
		cstmt(&syntax.StmtItem{Item: cStructItem()}),
		cstmt(&syntax.StmtEmpty{}),
		cstmt(&syntax.StmtExpr{Expr: cexpr(&syntax.ExprIncludedBytes{Bytes: []byte("bytes")})}),
	)
	arms := []*syntax.Arm{
		{Attrs: cAttrs()[:1], Pat: &syntax.Pat{ID: nid(), Kind: &syntax.PatTupleStruct{Path: cpath("Some"),
			Pats: []*syntax.Pat{cpat("v"), {ID: nid(), Kind: &syntax.PatRest{}}}}},
			Guard: &syntax.Guard{Cond: cexpr(&syntax.ExprLet{Pat: cpat("w"), Expr: cpathExpr("w")})},
			Body:  cexpr(cFormatArgs()), ID: nid()},
	}
	arms = append(arms,
		&syntax.Arm{Pat: &syntax.Pat{ID: nid(), Kind: &syntax.PatStruct{Path: cpath("P"), Fields: []*syntax.PatField{
			{Ident: cid("f", 90), Pat: cpat("f"), IsShorthand: true, ID: nid()}}}},
			Body: cexpr(&syntax.ExprBlock{Block: body, Label: &syntax.Label{Ident: cid("'l", 91)}}), ID: nid()},
		&syntax.Arm{Pat: &syntax.Pat{ID: nid(), Kind: &syntax.PatOr{Pats: []*syntax.Pat{
			{ID: nid(), Kind: &syntax.PatWild{}},
			{ID: nid(), Kind: &syntax.PatRange{Start: clit("0"), End: clit("9")}}}}},
			Body: cexpr(&syntax.StructExpr{Path: cpath("P"), Fields: []*syntax.ExprField{
				{ID: nid(), Ident: cid("f", 92), Expr: cexpr(&syntax.MethodCall{
					Seg: syntax.PathSegment{Ident: cid("m", 93), Args: &syntax.ParenthesizedArgs{
						Inputs: []*syntax.Param{{Ty: cty("A"), ID: nid()}}, Output: syntax.FnRetTy{Ty: cty("B")}}},
					Receiver: cpathExpr("r"), Args: []*syntax.Expr{}})}},
				Rest: syntax.StructRest{Base: cpathExpr("base")}}), ID: nid()},
	)
	e := cexpr(&syntax.ExprMatch{Scrutinee: cexpr(&syntax.ExprCall{Func: cpathExpr("f"), Args: []*syntax.Expr{clit("1"), cexpr(mac)}}), Arms: arms})
	e.Attrs = cAttrs()
	return e
}

func cImplItem() *syntax.Item {
	fn := &syntax.Fn{
		Ident:    cid("f", 100),
		Generics: cGenerics(),
		Sig: syntax.FnSig{Header: syntax.FnHeader{CoroutineMarker: &syntax.CoroutineMarker{ClosureID: nid()}},
			Decl: cFnDecl()},
		Contract:     &syntax.FnContract{Declarations: []*syntax.Stmt{cstmt(&syntax.StmtExpr{Expr: clit("1")})}, Requires: clit("true")},
		DefineOpaque: []syntax.OpaquePath{{ID: nid(), Path: cpath("O")}},
		Body:         cBlock(cstmt(&syntax.StmtExpr{Expr: cexpr(&syntax.ExprRet{Expr: clit("2")})})),
		EiiImpl:      &syntax.EiiImpl{EiiMacroPath: cpath("e"), KnownEiiMacroResolution: &syntax.Path{Segments: []syntax.PathSegment{}}},
	}
	tr := cpath("Trait")
	return &syntax.Item{
		ID: nid(),
		Kind: &syntax.Impl{
			Generics: cGenerics(),
			OfTrait:  &syntax.TraitImplHeader{TraitRef: syntax.TraitRef{Path: tr, RefID: nid()}},
			SelfTy:   &syntax.Ty{ID: nid(), Kind: &syntax.TyTup{Elems: []*syntax.Ty{cty("A"), cty("B")}}},
			Items: []*syntax.AssocItem{
				{ID: nid(), Attrs: cAttrs(), Kind: fn, Tokens: cTokens()},
				{ID: nid(), Kind: &syntax.ConstItem{Ident: cid("C", 101), Generics: cGenerics(), Ty: cty("u8"), Body: clit("3")}},
				{ID: nid(), Kind: &syntax.TyAlias{Ident: cid("T", 102), Bounds: []syntax.GenericBound{cbound("Send")}, Ty: cty("u16"),
					AfterWhereClause: syntax.WhereClause{Predicates: []*syntax.WherePredicate{}}}},
				{ID: nid(), Kind: &syntax.MacCall{Path: cpath("m"), Args: &syntax.DelimArgs{Tokens: cTokens()}}},
				{ID: nid(), Kind: &syntax.Delegation{ID: nid(), Path: cpath("d"), Body: cBlock()}},
				{ID: nid(), Kind: &syntax.DelegationMac{Prefix: cpath("p"), Suffixes: []syntax.DelegationSuffix{{Ident: cid("s", 103)}}}},
			},
		},
	}
}

// checkNoSharing walks a and b (structurally equal values) in parallel and
// reports every pointer, slice backing array or map they share. Immutable
// TokenStream and LitValue contents, []byte and pointers to zero-size
// structs are allowed to be shared.
func checkNoSharing(t *testing.T, a, b reflect.Value, path string, n *int) {
	t.Helper()
	switch a.Kind() {
	case reflect.Pointer:
		if a.IsNil() || b.IsNil() {
			return
		}
		if a.Pointer() == b.Pointer() && a.Type().Elem().Size() != 0 {
			t.Errorf("%s: pointer %s shared", path, a.Type())
			return
		}
		*n++
		checkNoSharing(t, a.Elem(), b.Elem(), path, n)
	case reflect.Interface:
		if a.IsNil() || b.IsNil() {
			return
		}
		checkNoSharing(t, a.Elem(), b.Elem(), path+".("+a.Elem().Type().String()+")", n)
	case reflect.Slice:
		if a.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		if a.Len() > 0 && a.Pointer() == b.Pointer() {
			t.Errorf("%s: backing array of %s shared", path, a.Type())
			return
		}
		for i := range a.Len() {
			checkNoSharing(t, a.Index(i), b.Index(i), path+"["+itoa(i)+"]", n)
		}
	case reflect.Map:
		if a.IsNil() || b.IsNil() {
			return
		}
		if a.Pointer() == b.Pointer() {
			t.Errorf("%s: map %s shared", path, a.Type())
			return
		}
		*n++
		for _, k := range a.MapKeys() {
			checkNoSharing(t, a.MapIndex(k), b.MapIndex(k), path+"[key]", n)
		}
	case reflect.Struct:
		if a.Type() == reflect.TypeFor[syntax.TokenStream]() || a.Type() == reflect.TypeFor[syntax.LitValue]() {
			return
		}
		for i := range a.NumField() {
			checkNoSharing(t, a.Field(i), b.Field(i), path+"."+a.Type().Field(i).Name, n)
		}
	}
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}

func checkClone[T any](t *testing.T, name string, orig, clone T, minPtrs int) {
	t.Helper()
	if !reflect.DeepEqual(orig, clone) {
		t.Fatalf("%s: clone differs from original", name)
	}
	n := 0
	checkNoSharing(t, reflect.ValueOf(orig), reflect.ValueOf(clone), name, &n)
	if n < minPtrs {
		t.Errorf("%s: walked only %d pointers, want at least %d", name, n, minPtrs)
	}
}

func TestCloneStructItem(t *testing.T) {
	it := cStructItem()
	checkClone(t, "item", it, CloneItem(it), 50)
	g := it.Kind.(*syntax.ItemStruct).Generics
	checkClone(t, "generics", g, CloneGenerics(&g), 20)
	checkClone(t, "attrs", it.Attrs, CloneAttrs(it.Attrs), 5)
	p := it.Vis.Path
	checkClone(t, "path", *p, ClonePath(p), 0)
	f := it.Kind.(*syntax.ItemStruct).Data.Fields[0]
	checkClone(t, "field", f, CloneFieldDef(f), 3)
	wp := g.WhereClause.Predicates[0]
	checkClone(t, "where", wp, CloneWherePredicate(wp), 3)
	gp := g.Params[1]
	checkClone(t, "param", gp, CloneGenericParam(gp), 3)
	checkClone(t, "bound", gp.Bounds[0], CloneGenericBound(gp.Bounds[0]), 3)
}

func TestCloneExprTree(t *testing.T) {
	e := cExprTree()
	c := CloneExpr(e)
	checkClone(t, "expr", e, c, 100)

	// The clone's format arguments are rebuilt and still indexable by name.
	fa := c.Kind.(*syntax.ExprMatch).Arms[0].Body.Kind.(*syntax.FormatArgs)
	i, arg, ok := fa.Arguments.ByName("cap")
	if !ok || i != 2 || arg.Expr == e.Kind.(*syntax.ExprMatch).Arms[0].Body.Kind.(*syntax.FormatArgs).Arguments.AllArgs()[2].Expr {
		t.Errorf("ByName(cap) on clone = %d, %v, %v", i, arg, ok)
	}
	if len(fa.Arguments.UnnamedArgs()) != 1 || len(fa.Arguments.NamedArgs()) != 1 || len(fa.Arguments.ExplicitArgs()) != 2 {
		t.Errorf("clone's argument partition differs")
	}

	m := e.Kind.(*syntax.ExprMatch)
	checkClone(t, "arm", m.Arms[0], CloneArm(m.Arms[0]), 10)
	blk := m.Arms[1].Body.Kind.(*syntax.ExprBlock).Block
	checkClone(t, "block", blk, CloneBlock(blk), 50)
	checkClone(t, "stmt", blk.Stmts[0], CloneStmt(blk.Stmts[0]), 10)
	pf := m.Arms[1].Pat.Kind.(*syntax.PatStruct).Fields[0]
	checkClone(t, "patfield", pf, ClonePatField(pf), 2)
	checkClone(t, "pat", m.Arms[2].Pat, ClonePat(m.Arms[2].Pat), 5)
	ef := m.Arms[2].Body.Kind.(*syntax.StructExpr).Fields[0]
	checkClone(t, "exprfield", ef, CloneExprField(ef), 5)
	mac := blk.Stmts[2].Kind.(*syntax.MacCallStmt).Mac
	checkClone(t, "maccall", mac, CloneMacCall(mac), 1)
	decl := blk.Stmts[0].Kind.(*syntax.Local).Init.Kind.(*syntax.Closure).FnDecl
	checkClone(t, "fndecl", decl, CloneFnDecl(decl), 5)
	checkClone(t, "fnparam", decl.Inputs[0], CloneParam(decl.Inputs[0]), 3)
}

func TestCloneImpl(t *testing.T) {
	it := cImplItem()
	checkClone(t, "impl", it, CloneItem(it), 100)
	for i, ai := range it.Kind.(*syntax.Impl).Items {
		checkClone(t, "assoc"+itoa(i), ai, CloneAssocItem(ai), 1)
	}
	fi := &syntax.ForeignItem{ID: nid(), Attrs: cAttrs(), Kind: &syntax.StaticItem{Ident: cid("X", 110), Ty: cty("u8"), Expr: clit("1")}}
	checkClone(t, "foreign", fi, CloneForeignItem(fi), 5)
	cr := &syntax.Crate{ID: nid(), Attrs: cAttrs(), Items: []*syntax.Item{it, cStructItem(), {ID: nid(), Kind: &syntax.ForeignMod{
		Abi: &syntax.StrLit{Symbol: "C"}, Items: []*syntax.ForeignItem{fi}}}}}
	checkClone(t, "crate", cr, CloneCrate(cr), 200)
	v := &syntax.Variant{ID: nid(), Ident: cid("V", 111), Data: syntax.VariantData{Fields: []*syntax.FieldDef{{Ty: cty("u8")}}},
		DisrExpr: &syntax.AnonConst{ID: nid(), Value: clit("1")}}
	checkClone(t, "variant", v, CloneVariant(v), 3)
	ac := &syntax.AnonConst{ID: nid(), Value: cExprTree()}
	checkClone(t, "anonconst", ac, CloneAnonConst(ac), 100)
	lt := &syntax.Lifetime{ID: nid(), Ident: cid("'a", 112)}
	checkClone(t, "lifetime", lt, CloneLifetime(lt), 1)
	tp := it.Kind.(*syntax.Impl).SelfTy
	checkClone(t, "ty", tp, CloneTy(tp), 3)
	pat := &syntax.TyPattern{ID: nid(), Kind: &syntax.TyPatRange{End: &syntax.AnonConst{Value: clit("9")}}}
	checkClone(t, "typattern", pat, CloneTyPattern(pat), 3)
}

func TestCloneNilAndEmpty(t *testing.T) {
	if CloneExpr(nil) != nil || CloneItem(nil) != nil || CloneAttrs(nil) != nil || CloneGenericBound(nil) != nil {
		t.Errorf("nil did not clone to nil")
	}
	// A typed nil pointer inside an interface stays a typed nil pointer.
	e := &syntax.Expr{Kind: (*syntax.ExprArray)(nil)}
	if k, ok := CloneExpr(e).Kind.(*syntax.ExprArray); !ok || k != nil {
		t.Errorf("typed nil kind cloned to %#v", CloneExpr(e).Kind)
	}
	// Nil and empty slices are preserved.
	e = &syntax.Expr{Kind: &syntax.ExprTup{Elems: []*syntax.Expr{}}}
	if c := CloneExpr(e); c.Kind.(*syntax.ExprTup).Elems == nil || c.Attrs != nil {
		t.Errorf("empty/nil slices not preserved: %#v", c)
	}
	if c := CloneAttrs([]*syntax.Attribute{}); c == nil || len(c) != 0 {
		t.Errorf("CloneAttrs(empty) = %#v", c)
	}
}

// cloneGenSyntax parses package syntax's non-test sources.
func cloneGenSyntax(t *testing.T) (*token.FileSet, []*ast.File) {
	dir := filepath.Join("..", "syntax")
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, e := range ents {
		n := e.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		if ok, err := build.Default.MatchFile(dir, n); err != nil || !ok {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, n), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	return fset, files
}

// TestCloneGenCoversMarkers checks that every interface clone in
// clone_gen.go switches over exactly the implementations that package
// syntax declares through marker methods, so a new AST node kind cannot
// silently fall into the Bugf default.
func TestCloneGenCoversMarkers(t *testing.T) {
	_, files := cloneGenSyntax(t)
	ifaces := map[string][]string{} // interface -> unexported methods (incl. embedded)
	embeds := map[string][]string{}
	methods := map[string]map[string]bool{}
	for _, f := range files {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				for _, s := range d.Specs {
					ts, ok := s.(*ast.TypeSpec)
					if !ok {
						continue
					}
					it, ok := ts.Type.(*ast.InterfaceType)
					if !ok {
						continue
					}
					ifaces[ts.Name.Name] = nil
					for _, m := range it.Methods.List {
						if len(m.Names) == 0 {
							if id, ok := m.Type.(*ast.Ident); ok {
								embeds[ts.Name.Name] = append(embeds[ts.Name.Name], id.Name)
							}
						}
						for _, n := range m.Names {
							if !n.IsExported() {
								ifaces[ts.Name.Name] = append(ifaces[ts.Name.Name], n.Name)
							}
						}
					}
				}
			case *ast.FuncDecl:
				if d.Recv == nil || len(d.Recv.List) != 1 {
					continue
				}
				st, ok := d.Recv.List[0].Type.(*ast.StarExpr)
				if !ok {
					continue
				}
				id, ok := st.X.(*ast.Ident)
				if !ok {
					continue
				}
				if methods[id.Name] == nil {
					methods[id.Name] = map[string]bool{}
				}
				methods[id.Name][d.Name.Name] = true
			}
		}
	}
	var markers func(string) []string
	markers = func(i string) []string {
		r := slices.Clone(ifaces[i])
		for _, e := range embeds[i] {
			r = append(r, markers(e)...)
		}
		return r
	}

	gf, err := parser.ParseFile(token.NewFileSet(), "clone_gen.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	funcs := map[string]*ast.FuncDecl{}
	for _, d := range gf.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok {
			funcs[fd.Name.Name] = fd
		}
	}

	for _, want := range []string{"ExprKind", "TyKind", "PatKind", "ItemKind", "AssocItemKind", "ForeignItemKind",
		"StmtKind", "GenericArgs", "AngleBracketedArg", "GenericBound", "GenericParamKind", "WherePredicateKind",
		"AssocItemConstraintKind", "Term", "PreciseCapturingArg", "TyPatKind"} {
		if funcs["clone"+want] == nil {
			t.Errorf("clone_gen.go lacks clone%s", want)
		}
	}

	for iface := range ifaces {
		ms := markers(iface)
		fd := funcs["clone"+iface]
		if len(ms) == 0 || fd == nil {
			continue
		}
		var impls []string
		for typ, has := range methods {
			ok := true
			for _, m := range ms {
				ok = ok && has[m]
			}
			if ok {
				impls = append(impls, typ)
			}
		}
		var cases []string
		ast.Inspect(fd, func(n ast.Node) bool {
			cc, ok := n.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, e := range cc.List {
				if st, ok := e.(*ast.StarExpr); ok {
					if sel, ok := st.X.(*ast.SelectorExpr); ok {
						cases = append(cases, sel.Sel.Name)
					}
				}
			}
			return false
		})
		sort.Strings(impls)
		sort.Strings(cases)
		if !slices.Equal(impls, cases) {
			t.Errorf("clone%s switches over %v, syntax declares implementations %v; rerun internal/clonegen", iface, cases, impls)
		}
		for _, typ := range impls {
			if funcs["clone"+typ] == nil {
				t.Errorf("clone_gen.go lacks clone%s (implements %s)", typ, iface)
			}
		}
	}
}

// TestCloneGenUpToDate reruns the generator and compares its output with
// the checked-in clone_gen.go.
func TestCloneGenUpToDate(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generator run in short mode")
	}
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if _, err := os.Stat(goBin); err != nil {
		t.Skipf("go tool unavailable: %v", err)
	}
	out := filepath.Join(t.TempDir(), "clone_gen.go")
	cmd := exec.Command(goBin, "run", "internal/clonegen/main.go", "-o", out)
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("running clonegen: %v\n%s", err, msg)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("clone_gen.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("clone_gen.go is stale; regenerate with: go run internal/clonegen/main.go")
	}
}
