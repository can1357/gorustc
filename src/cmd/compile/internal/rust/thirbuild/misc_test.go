package thirbuild

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// kindCollector records the THIR expression and pattern kinds of a body.
type kindCollector struct {
	thir.VisitorBase
	seen map[string]bool
}

func (k *kindCollector) VisitExpr(e *thir.Expr) {
	k.seen[reflect.TypeOf(e.Kind).Elem().Name()] = true
	if a, ok := e.Kind.(*thir.InlineAsmExpr); ok {
		for _, op := range a.Operands {
			k.seen[reflect.TypeOf(op).Elem().Name()] = true
		}
	}
	if c, ok := e.Kind.(*thir.ClosureExpr); ok {
		for _, u := range c.Upvars {
			k.VisitExpr(k.T.Expr(u))
		}
	}
	thir.WalkExpr(k, e)
}

func (k *kindCollector) VisitPat(p *thir.Pat) {
	k.seen[reflect.TypeOf(p.Kind).Elem().Name()] = true
	thir.WalkPat(k, p)
}

func collectKinds(b middle.ThirBody) map[string]bool {
	k := &kindCollector{seen: map[string]bool{}}
	k.Self, k.T = k, b.Thir
	for i := range b.Thir.Params {
		if p := b.Thir.Params[i].Pat; p != nil {
			k.VisitPat(p)
		}
	}
	k.VisitExpr(b.Thir.Expr(b.Expr))
	return k.seen
}

// TestMiscLowerings lowers a body using the expression forms the rustc
// comparison bodies do not cover:
//
//	fn misc<const N: usize>(x: i32) {
//	    let a = W(1); let b = C::X; let c = N; let d = K; let e = ST; let f = TL;
//	    let g = [0u8; 4]; let h = &raw const x; let i = type_ascribe!(x, i32);
//	    let j = offset_of!(S, b); let k = const { 1 }; let l = x.use;
//	    let m = unwrap_binder!(wrap_binder!(x)); let n = &pin const x; let o = *&x as u8;
//	    asm!("{} {} {} {} {}", in(reg) x, out(reg) _, const 1, sym takes, sym ST, label {});
//	    let p = 'b: { #[const_continue] break 'b 1 };  // with #[loop_match] around it
//	    let q = || (x, s.a);       // captures by ref (x) and by value of a field (s.a)
//	    become takes(&x)
//	}
func TestMiscLowerings(t *testing.T) {
	w := newWorld(t)
	p := w.p
	b := p.fn("misc", base.Edition2024)
	// Generics: const N.
	nDef := p.def(b.def, base.DefConstParam, ty.DefPathData{Kind: ty.DPValueNs, Name: "N"})
	p.gens[b.def] = ty.NewGenerics(base.NoDef, 0, []ty.GenericParamDef{{Name: "N", Def: nDef, Index: 0, Kind: ty.ConstParamKind}}, false)
	kDef := p.item(base.DefConst, "K")
	stDef := p.tcx.CreateDef(p.root, ty.DefPathData{Kind: ty.DPValueNs, Name: "ST"}, middle.DefData{Kind: base.DefStatic})
	tlDef := p.tcx.CreateDef(p.root, ty.DefPathData{Kind: ty.DPValueNs, Name: "TL"}, middle.DefData{Kind: base.DefStatic, StaticMut: true})
	p.typeOf[stDef], p.typeOf[tlDef] = w.i32, w.i32
	middle.CodegenFnAttrsQuery.ProvideFor(p.tcx, func(_ *middle.Ctxt, d base.DefId) *middle.CodegenFnAttrs {
		if d == tlDef {
			return &middle.CodegenFnAttrs{Flags: middle.AttrThreadLocal}
		}
		return &middle.CodegenFnAttrs{}
	})
	offsetOf := p.item(base.DefFn, "offset_of")
	tParam := p.def(offsetOf, base.DefTyParam, ty.DefPathData{Kind: ty.DPTypeNs, Name: "T"})
	p.gens[offsetOf] = ty.NewGenerics(base.NoDef, 0, []ty.GenericParamDef{{Name: "T", Def: tParam, Index: 0, Kind: ty.TypeParamKind}}, false)
	p.typeOf[offsetOf] = ty.NewFnDef(offsetOf, ty.NewArgsFromTys(ty.NewParam(0, "T")))
	p.lang.Set(middle.LangItemOffsetOf, offsetOf)
	pinAdt, _ := p.structDef("Pin", "pointer")
	p.lang.Set(middle.LangItemPin, pinAdt.Did)
	middle.IsUnpinRawQuery.ProvideFor(p.tcx, func(*middle.Ctxt, middle.TyInput) bool { return true })

	x := b.bind("x", hir.BindingNone, w.i32)
	s := b.bind("s", hir.BindingNone, w.sTy)
	var stmts []*hir.Stmt
	let := func(name string, init *hir.Expr) {
		stmts = append(stmts, b.let(b.bind(name, hir.BindingNone, b.tyOf(init)), init))
	}
	// Tuple struct constructor call.
	wCtor := w.wAdt.Variant(0).CtorDef
	ctorPath := b.path(hir.DefRes(hir.CtorDefKind(base.CtorOfStruct, base.CtorFn), wCtor), ty.NewFnDef(wCtor, ty.GenericArgs{}), "W")
	let("a", b.call(ctorPath, w.wTy, b.lit(1, w.i32)))
	let("b", b.path(ctorRes(w.cAdt.Variant(0), base.CtorConst, base.CtorOfVariant), w.cTy, "X"))
	let("c", b.path(hir.DefRes(hir.Kind(base.DefConstParam), nDef), ty.Types.Usize, "N"))
	let("d", b.path(hir.DefRes(hir.Kind(base.DefConst), kDef), w.i32, "K"))
	let("e", b.path(hir.DefRes(hir.StaticDefKind(hir.Safe, hir.Not, false), stDef), w.i32, "ST"))
	let("f", b.path(hir.DefRes(hir.StaticDefKind(hir.Safe, hir.Mut, false), tlDef), w.i32, "TL"))
	arr4 := ty.NewArrayUsize(w.u8, 4)
	let("g", b.ex(&hir.ExprRepeat{Elem: b.lit(0, w.u8), Count: &hir.ConstArg{HirId: b.id(), Kind: &hir.ConstArgInfer{}}}, arr4))
	let("h", b.ex(&hir.ExprAddrOf{Kind: hir.BorrowRaw, Mutbl: hir.Not, Expr: b.local(x)}, ty.NewImmPtr(w.i32)))
	let("i", b.ex(&hir.ExprType{Expr: b.local(x), Ty: b.hirTy()}, w.i32))
	off := b.ex(&hir.ExprOffsetOf{Container: b.hirTy(), Fields: []base.Ident{{Name: "b"}}}, ty.Types.Usize)
	b.tr.OffsetOfData().Insert(off.HirId, []ty.OffsetOfField{{Container: w.sTy, Variant: 0, Field: 1}})
	let("j", off)
	icDef := p.def(b.def, base.DefInlineConst, ty.DefPathData{Kind: ty.DPAnonConst})
	icVal := b.lit(1, w.i32)
	b.bodies[icVal.HirId.Local] = &hir.Body{Value: icVal}
	cb := &hir.ConstBlock{HirId: b.id(), DefId: icDef, Body: hir.BodyId{HirId: icVal.HirId}}
	b.typed(cb.HirId, w.i32)
	let("k", b.ex(cb, w.i32))
	let("l", b.ex(&hir.ExprUse{Expr: b.local(x), Span: b.sp}, w.i32))
	wrap := b.ex(&hir.ExprUnsafeBinderCast{Kind: hir.UnsafeBinderWrap, Expr: b.local(x)}, w.i32)
	let("m", b.ex(&hir.ExprUnsafeBinderCast{Kind: hir.UnsafeBinderUnwrap, Expr: wrap}, w.i32))
	pinTy := ty.NewAdt(pinAdt, ty.NewArgsFromTys(ty.NewImmRef(w.i32)))
	let("n", b.ex(&hir.ExprAddrOf{Kind: hir.BorrowPin, Mutbl: hir.Not, Expr: b.local(x)}, pinTy))
	let("o", b.cast(b.deref(b.ref(b.local(x)), w.i32), w.u8))
	// asm!
	asmConstDef := p.def(b.def, base.DefInlineConst, ty.DefPathData{Kind: ty.DPAnonConst})
	asmConstVal := b.lit(1, w.i32)
	b.bodies[asmConstVal.HirId.Local] = &hir.Body{Value: asmConstVal}
	asmConst := &hir.ConstBlock{HirId: b.id(), DefId: asmConstDef, Body: hir.BodyId{HirId: asmConstVal.HirId}}
	b.typed(asmConst.HirId, w.i32)
	reg := hir.InlineAsmRegOrRegClass{IsClass: true, Name: "reg"}
	asm := &hir.InlineAsm{AsmMacro: hir.AsmMacroAsm, Template: []hir.InlineAsmTemplatePiece{{String: "nop"}},
		Operands: []hir.AsmOperandSpan{
			{Op: &hir.AsmIn{Reg: reg, Expr: b.local(x)}},
			{Op: &hir.AsmOut{Reg: reg, Late: true}},
			{Op: &hir.AsmConst{AnonConst: asmConst}},
			{Op: &hir.AsmSymFn{Expr: b.fnPath(w.takes)}},
			{Op: &hir.AsmSymStatic{QPath: b.qpath(hir.DefRes(hir.StaticDefKind(hir.Safe, hir.Not, false), stDef), "ST"), DefId: stDef}},
			{Op: &hir.AsmLabel{Block: b.block(ty.Types.Unit, nil)}},
		}, Options: hir.AsmNomem}
	stmts = append(stmts, b.semi(b.ex(asm, ty.Types.Unit)))
	// #[loop_match] loop { state = 'blk: { match state { _ => #[const_continue] break 'blk 1 } } }
	state := b.bind("state", hir.BindingMut, w.i32)
	stmts = append(stmts, b.let(state, b.lit(0, w.i32)))
	blkLabel := &hir.Label{Ident: base.Ident{Name: "'blk"}}
	cc := b.ex(&hir.ExprBreak{Dest: hir.Destination{Label: blkLabel}, Value: b.lit(1, w.i32)}, ty.Types.Never)
	b.attrs[cc.HirId.Local] = []string{"const_continue"}
	inner := b.block(w.i32, b.matchE(b.local(state), w.i32, b.arm(b.wild(w.i32), nil, cc)))
	inner.TargetedByBreak = true
	labeled := b.ex(&hir.ExprBlock{Block: inner, Label: blkLabel}, w.i32)
	cc.Kind.(*hir.ExprBreak).Dest.TargetId = labeled.HirId
	assign := b.ex(&hir.ExprAssign{Lhs: b.local(state), Rhs: labeled}, ty.Types.Unit)
	lm := b.ex(&hir.ExprLoop{Body: b.block(ty.Types.Unit, assign), Span: b.sp}, ty.Types.Never)
	b.attrs[lm.HirId.Local] = []string{"loop_match"}
	stmts = append(stmts, b.semi(lm))
	// let q = || (x, s.a);  x by ref, s.a by value (field projection).
	clo := p.def(b.def, base.DefClosure, ty.DefPathData{Kind: ty.DPClosure})
	tupTy := ty.NewTup(w.i32, w.i32)
	cTy := ty.NewClosure(clo, ty.NewClosureArgs(ty.GenericArgs{}, ty.Types.I8, ty.NewFnPtr(sig(tupTy)), ty.NewTup(ty.NewImmRef(w.i32), w.i32)).Args)
	cval := b.tup(tupTy, b.local(x), b.field(b.local(s), "a", 0, w.i32))
	b.bodies[cval.HirId.Local] = &hir.Body{Value: cval}
	cl := b.ex(&hir.Closure{DefId: clo, FnDecl: &hir.FnDecl{Splatted: -1}, Body: hir.BodyId{HirId: cval.HirId}}, cTy)
	b.tr.LiberatedFnSigs().Insert(cl.HirId, sig(tupTy))
	var caps ty.RootVariableMinCaptureList
	none := hir.InvalidHirId
	caps.Set(x.HirId, []ty.CapturedPlace{{VarIdent: base.Ident{Name: "x"},
		Place: ty.HirPlace{BaseTy: w.i32, Base: ty.HirPlaceBase{Kind: ty.PlaceUpvar, Upvar: ty.NewUpvarId(x.HirId, clo)}},
		Info:  ty.CaptureInfo{CaptureKindExprId: none, PathExprId: none, CaptureKind: ty.ByRefCapture(ty.BorrowImmutable)}}})
	caps.Set(s.HirId, []ty.CapturedPlace{{VarIdent: base.Ident{Name: "s"},
		Place: ty.HirPlace{BaseTy: w.sTy, Base: ty.HirPlaceBase{Kind: ty.PlaceUpvar, Upvar: ty.NewUpvarId(s.HirId, clo)},
			Projections: []ty.HirProjection{{Ty: w.i32, Kind: ty.FieldProjection(0, 0)}}},
		Info: ty.CaptureInfo{CaptureKindExprId: none, PathExprId: none, CaptureKind: ty.UpvarCapture{Kind: ty.CaptureByValue}}}})
	b.tr.SetClosureMinCaptures(clo, &caps)
	p.upvars[clo] = middle.NewUpvarMap([]hir.HirId{x.HirId, s.HirId}, []hir.Upvar{{}, {}})
	let("q", cl)
	tail := b.ex(&hir.ExprBecome{Expr: b.call(b.fnPath(w.takes), w.i32, b.ref(b.local(x)))}, ty.Types.Never)
	b.finish([]*hir.Param{b.param(x), b.param(s)}, b.blockE(ty.Types.Unit, tail, stmts...), sig(ty.Types.Unit, w.i32, w.sTy))

	body := p.tcx.ThirBody(b.def)
	seen := collectKinds(body)
	for _, k := range []string{"AdtExpr", "ExprConstParam", "ExprNamedConst", "ExprStaticRef", "ExprThreadLocalRef",
		"ExprRepeat", "ExprRawBorrow", "ExprPlaceTypeAscription", "ExprCall", "ExprNonHirLiteral", "ExprZstLiteral",
		"ExprConstBlock", "ExprByUse", "ExprWrapUnsafeBinder", "ExprValueUnwrapUnsafeBinder", "ExprCast",
		"InlineAsmExpr", "AsmIn", "AsmOut", "AsmConst", "AsmSymFn", "AsmSymStatic", "AsmLabel",
		"ExprLoopMatch", "ExprConstContinue", "ClosureExpr", "ExprField", "ExprBecome", "ExprBorrow", "ExprDeref"} {
		if !seen[k] {
			t.Errorf("misc body lacks %s", k)
		}
	}
	tree := ThirTree(p.tcx, b.def, thir.PrintConfig{Def: p.tcx.DefPathDebugStr, Ty: goldenTy(p.tcx)}) +
		ThirTree(p.tcx, clo, thir.PrintConfig{Def: p.tcx.DefPathDebugStr, Ty: goldenTy(p.tcx)})
	// The closure body refers to the captured field through an upvar.
	if !collectKinds(p.tcx.ThirBody(clo))["ExprUpvarRef"] {
		t.Error("closure body has no UpvarRef")
	}
	path := filepath.Join("testdata", "thir", "misc.txt")
	if *update {
		os.WriteFile(path, []byte(tree), 0o644)
	}
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if string(old) != tree {
		t.Errorf("THIR of misc differs from %s", path)
	}
	var kinds []string
	for k := range seen {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	t.Logf("kinds: %s", strings.Join(kinds, " "))
}

// TestSavesUserProvidedTy checks rustc's can_contain_user_lifetime_bounds
// for cast types: parameters count (`ptr as *const T`), plain types do not.
func TestSavesUserProvidedTy(t *testing.T) {
	c := &cx{}
	never := &hir.Ty{Kind: &hir.TyNever{}}
	if !c.savesUserProvidedTy(never, ty.NewImmPtr(ty.NewParam(0, "T"))) {
		t.Errorf("*const T: want a user type annotation")
	}
	if c.savesUserProvidedTy(never, ty.NewImmPtr(ty.Types.I32)) {
		t.Errorf("*const i32: want no user type annotation")
	}
	if !c.savesUserProvidedTy(never, ty.NewImmRef(ty.Types.I32)) {
		t.Errorf("&i32: want a user type annotation")
	}
}
