package thirbuild

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

var update = flag.Bool("update", false, "rewrite testdata golden files")

// The THIR tests build the HIR and TypeckResults rustc's type checker
// would produce for the functions of testdata/bodies.rs, lower them, and
// check
//
//   - the printed THIR against golden files (testdata/thir/*.txt), and
//   - the shape of the THIR (the sequence of expression and pattern kinds
//     in print order) against real rustc's -Zunpretty=thir-tree output for
//     the same source (testdata/bodies.thir; TestBodiesOracle regenerates
//     it when the toolchain is installed).
//
// Shape normalization: only the kind names are compared (spans, HirIds,
// DefIds, types and user type annotations differ by construction), and
// patterns inside `Let` expressions are skipped because rustc prints them
// in Debug form on one line.

// world holds the item definitions the bodies refer to.
type world struct {
	p                      *prog
	i32, u8, isize         *ty.Ty
	pAdt, wAdt, vAdt, sAdt *ty.AdtDef
	pTy, wTy, vTy, sTy     *ty.Ty
	eAdt, cAdt, optAdt     *ty.AdtDef
	eTy, cTy               *ty.Ty
	optI32                 *ty.Ty
	get, takes, deref, add base.DefId
	call                   base.DefId
	takesTy                *ty.Ty
}

type variantSpec struct {
	name     string
	fields   []*ty.Ty
	explicit bool
}

// enumWith creates an enum with the given variants (tuple variants when
// fields are given); explicit variants get an anonymous discriminant
// const. nparams type parameters T0.. are declared.
func (p *prog) enumWith(name string, vs ...variantSpec) *ty.AdtDef {
	d := p.item(base.DefEnum, name)
	var defs []ty.VariantDef
	offset := uint32(0)
	for _, s := range vs {
		vd := p.def(d, base.DefVariant, ty.DefPathData{Kind: ty.DPTypeNs, Name: s.name})
		kind := base.CtorConst
		if len(s.fields) > 0 {
			kind = base.CtorFn
		}
		ctor := p.tcx.CreateDef(vd, ty.DefPathData{Kind: ty.DPCtor}, middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfVariant, CtorKind: kind})
		v := ty.VariantDef{Def: vd, Name: s.name, HasCtor: true, CtorDef: ctor, Discr: ty.VariantDiscr{Kind: ty.DiscrRelative}}
		for i := range s.fields {
			fd := p.def(vd, base.DefField, ty.DefPathData{Kind: ty.DPValueNs, Name: string(rune('0' + i))})
			v.Fields = append(v.Fields, ty.FieldDef{Did: fd, Name: string(rune('0' + i))})
		}
		if s.explicit {
			c := p.def(vd, base.DefAnonConst, ty.DefPathData{Kind: ty.DPAnonConst})
			v.Discr = ty.VariantDiscr{Kind: ty.DiscrExplicit, Def: c}
			offset = 0
		} else {
			v.Discr = ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: offset}
		}
		offset++
		defs = append(defs, v)
	}
	adt := ty.NewAdtDef(d, ty.AdtEnum, defs, ty.ReprOptions{}, 0)
	p.adts[d] = adt
	return adt
}

func (p *prog) assocFn(parent base.DefId, name string, t func(self base.DefId) *ty.Ty) base.DefId {
	d := p.def(parent, base.DefAssocFn, ty.DefPathData{Kind: ty.DPValueNs, Name: name})
	p.typeOf[d] = t(d)
	if g := p.gens[parent]; g != nil {
		p.gens[d] = ty.NewGenerics(parent, g.Count(), nil, false)
	}
	return d
}

func newWorld(t *testing.T) *world {
	p := newProg(t)
	w := &world{p: p, i32: ty.Types.I32, u8: ty.Types.U8, isize: ty.Types.Isize}
	w.pAdt, w.pTy = p.structDef("P", "x")
	w.wAdt, w.wTy = p.structDef("W", "0")
	w.vAdt, w.vTy = p.structDef("V", "0")
	w.sAdt, w.sTy = p.structDef("S", "a", "b")
	w.eAdt = p.enumWith("E", variantSpec{name: "A", fields: []*ty.Ty{w.i32}}, variantSpec{name: "B"})
	w.eTy = ty.NewAdt(w.eAdt, ty.GenericArgs{})
	w.cAdt = p.enumWith("C", variantSpec{name: "X"}, variantSpec{name: "Y", explicit: true}, variantSpec{name: "Z"})
	w.cTy = ty.NewAdt(w.cAdt, ty.GenericArgs{})
	w.optAdt = p.enumWith("Option", variantSpec{name: "Some", fields: []*ty.Ty{ty.NewParam(0, "T")}}, variantSpec{name: "None"})
	w.optI32 = ty.NewAdt(w.optAdt, ty.NewArgsFromTys(w.i32))

	impl := p.item(base.DefImpl, "")
	w.get = p.assocFn(impl, "get", func(d base.DefId) *ty.Ty { return ty.NewFnDef(d, ty.GenericArgs{}) })
	w.takes, w.takesTy = p.fnDef("takes", []*ty.Ty{ty.NewImmRef(w.i32)}, w.i32)

	selfArgs := func(d base.DefId) *ty.Ty { return ty.NewFnDef(d, ty.NewArgsFromTys(ty.Types.SelfParam)) }
	derefTrait := p.trait("Deref")
	w.deref = p.assocFn(derefTrait, "deref", selfArgs)
	p.assoc[derefTrait] = ty.NewAssocItems([]*ty.AssocItem{{Def: w.deref, Kind: ty.AssocFn, Name: "deref", HasSelf: true}})
	p.lang.Set(middle.LangItemDeref, derefTrait)

	addTrait := p.trait("Add", "Rhs")
	w.add = p.assocFn(addTrait, "add", func(d base.DefId) *ty.Ty {
		return ty.NewFnDef(d, ty.NewArgsFromTys(ty.Types.SelfParam, ty.NewParam(1, "Rhs")))
	})
	fnTrait := p.trait("Fn", "Args")
	w.call = p.assocFn(fnTrait, "call", func(d base.DefId) *ty.Ty {
		return ty.NewFnDef(d, ty.NewArgsFromTys(ty.Types.SelfParam, ty.NewParam(1, "Args")))
	})
	return w
}

func (b *fb) param(p *hir.Pat) *hir.Param { return &hir.Param{HirId: b.id(), Pat: p, Span: b.sp} }

func (b *fb) qpath(res hir.Res, name string) *hir.QPathResolved {
	seg := hir.NewPathSegment(base.Ident{Name: name, Span: b.sp}, b.id(), res)
	return &hir.QPathResolved{Path: &hir.Path{Span: b.sp, Res: res, Segments: []*hir.PathSegment{seg}}}
}

func ctorRes(v *ty.VariantDef, kind base.CtorKind, of base.CtorOf) hir.Res {
	return hir.DefRes(hir.CtorDefKind(of, kind), v.CtorDef)
}

func sig(out *ty.Ty, in ...*ty.Ty) *ty.FnSig { return ty.NewFnSig(in, out, false, ty.Safe, ty.AbiRust) }

func adj(k ty.Adjust, t *ty.Ty) ty.Adjustment { return ty.Adjustment{Kind: k, Target: t} }

var refNot = ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRef, RefMutbl: ty.AutoBorrowNot})

type body struct {
	name  string
	ed    base.Edition
	build func(w *world, b *fb) (params []*hir.Param, value *hir.Expr, s *ty.FnSig, extra []base.DefId)
}

var bodies = []body{
	// fn arith(a: i32, b: i32) -> i32 { let c = a + b * 2; c - a / b }
	{"arith", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		a, bb := b.bind("a", hir.BindingNone, w.i32), b.bind("b", hir.BindingNone, w.i32)
		c := b.bind("c", hir.BindingNone, w.i32)
		init := b.binary(hir.BinAdd, b.local(a), b.binary(hir.BinMul, b.local(bb), b.lit(2, w.i32), w.i32), w.i32)
		tail := b.binary(hir.BinSub, b.local(c), b.binary(hir.BinDiv, b.local(a), b.local(bb), w.i32), w.i32)
		return []*hir.Param{b.param(a), b.param(bb)}, b.blockE(w.i32, tail, b.let(c, init)), sig(w.i32, w.i32, w.i32), nil
	}},
	// fn method(p: P) -> i32 { p.get() }  (autoref of the receiver)
	{"method", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		p := b.bind("p", hir.BindingNone, w.pTy)
		recv := b.adjust(b.local(p), adj(refNot, ty.NewImmRef(w.pTy)))
		mc := b.ex(&hir.ExprMethodCall{Segment: hir.NewPathSegment(base.Ident{Name: "get", Span: b.sp}, b.id(), hir.ErrRes), Receiver: recv, Span: b.sp}, w.i32)
		b.tr.TypeDependentDefs().Insert(mc.HirId, ty.TypeDependentDef{Kind: hir.Kind(base.DefAssocFn), DefId: w.get})
		return []*hir.Param{b.param(p)}, b.blockE(w.i32, mc), sig(w.i32, w.pTy), nil
	}},
	// fn derefc(w: &W) -> i32 { takes(w) }  (deref coercion &W -> &i32)
	{"derefc", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		wp := b.bind("w", hir.BindingNone, ty.NewImmRef(w.wTy))
		arg := b.adjust(b.local(wp),
			adj(ty.AdjustBuiltinDeref, w.wTy),
			adj(ty.AdjustOverloadedDeref(ty.Immut, b.sp), w.i32),
			adj(refNot, ty.NewImmRef(w.i32)))
		call := b.call(b.fnPath(w.takes), w.i32, arg)
		return []*hir.Param{b.param(wp)}, b.blockE(w.i32, call), sig(w.i32, ty.NewImmRef(w.wTy)), nil
	}},
	// fn clo(a: i32, b: i32) -> i32 { let c1 = || a + 1; let c2 = move || b; c1() + c2() }
	{"clo", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		p := b.p
		a, bb := b.bind("a", hir.BindingNone, w.i32), b.bind("b", hir.BindingNone, w.i32)
		clo0 := p.def(b.def, base.DefClosure, ty.DefPathData{Kind: ty.DPClosure})
		clo1 := p.def(b.def, base.DefClosure, ty.DefPathData{Kind: ty.DPClosure})
		fnPtr := ty.NewFnPtr(sig(w.i32))
		c0Ty := ty.NewClosure(clo0, ty.NewClosureArgs(ty.GenericArgs{}, ty.Types.I8, fnPtr, ty.NewTup(ty.NewImmRef(w.i32))).Args)
		c1Ty := ty.NewClosure(clo1, ty.NewClosureArgs(ty.GenericArgs{}, ty.Types.I8, fnPtr, ty.NewTup(w.i32)).Args)
		mkClosure := func(def base.DefId, cty *ty.Ty, value *hir.Expr, by hir.CaptureBy) *hir.Expr {
			b.bodies[value.HirId.Local] = &hir.Body{Value: value}
			e := b.ex(&hir.Closure{DefId: def, CaptureClause: by, FnDecl: &hir.FnDecl{Splatted: -1}, Body: hir.BodyId{HirId: value.HirId}}, cty)
			b.tr.LiberatedFnSigs().Insert(e.HirId, sig(w.i32))
			return e
		}
		cl0 := mkClosure(clo0, c0Ty, b.binary(hir.BinAdd, b.local(a), b.lit(1, w.i32), w.i32), hir.CaptureByRef)
		cl1 := mkClosure(clo1, c1Ty, b.local(bb), hir.CaptureByValue)
		capture := func(clo base.DefId, v *hir.Pat, k ty.UpvarCapture, mut ty.Mutability) {
			var l ty.RootVariableMinCaptureList
			l.Set(v.HirId, []ty.CapturedPlace{{
				VarIdent:   v.Kind.(*hir.PatBinding).Ident,
				Place:      ty.HirPlace{BaseTy: w.i32, Base: ty.HirPlaceBase{Kind: ty.PlaceUpvar, Upvar: ty.NewUpvarId(v.HirId, clo)}},
				Info:       ty.CaptureInfo{CaptureKindExprId: hir.InvalidHirId, PathExprId: hir.InvalidHirId, CaptureKind: k},
				Mutability: mut,
			}})
			b.tr.SetClosureMinCaptures(clo, &l)
			p.upvars[clo] = middle.NewUpvarMap([]hir.HirId{v.HirId}, []hir.Upvar{{Span: b.sp}})
		}
		capture(clo0, a, ty.ByRefCapture(ty.BorrowImmutable), ty.Immut)
		capture(clo1, bb, ty.UpvarCapture{Kind: ty.CaptureByValue}, ty.Immut)
		c1, c2 := b.bind("c1", hir.BindingNone, c0Ty), b.bind("c2", hir.BindingNone, c1Ty)
		callClosure := func(c *hir.Pat, cty *ty.Ty) *hir.Expr {
			f := b.adjust(b.local(c), adj(refNot, ty.NewImmRef(cty)))
			call := b.call(f, w.i32)
			b.tr.TypeDependentDefs().Insert(call.HirId, ty.TypeDependentDef{Kind: hir.Kind(base.DefAssocFn), DefId: w.call})
			b.tr.NodeArgsTable().Insert(call.HirId, ty.NewArgsFromTys(cty, ty.Types.Unit))
			return call
		}
		tail := b.binary(hir.BinAdd, callClosure(c1, c0Ty), callClosure(c2, c1Ty), w.i32)
		value := b.blockE(w.i32, tail, b.let(c1, cl0), b.let(c2, cl1))
		return []*hir.Param{b.param(a), b.param(bb)}, value, sig(w.i32, w.i32, w.i32), []base.DefId{clo0, clo1}
	}},
	// fn fru(s: S) -> S { S { a: 1, ..s } }
	{"fru", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		s := b.bind("s", hir.BindingNone, w.sTy)
		f := &hir.ExprField{HirId: b.id(), Ident: base.Ident{Name: "a", Span: b.sp}, Expr: b.lit(1, w.i32), Span: b.sp}
		b.tr.FieldIndices().Insert(f.HirId, 0)
		st := b.ex(&hir.ExprStruct{QPath: b.qpath(hir.DefRes(hir.Kind(base.DefStruct), w.sAdt.Did), "S"), Fields: []*hir.ExprField{f},
			Tail: hir.StructTailExpr{Kind: hir.StructTailBase, Base: b.local(s)}}, w.sTy)
		b.tr.FruFieldTypes().Insert(st.HirId, []*ty.Ty{w.i32, w.i32})
		return []*hir.Param{b.param(s)}, b.blockE(w.sTy, st), sig(w.sTy, w.sTy), nil
	}},
	// fn mt(x: E) -> i32 { match x { E::A(n @ 1..=5) | E::A(n @ 10..) if n != 7 => n, E::A(_) => 0, E::B => -1 } }
	{"mt", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		x := b.bind("x", hir.BindingNone, w.eTy)
		va, vb := w.eAdt.Variant(0), w.eAdt.Variant(1)
		resA := ctorRes(va, base.CtorFn, base.CtorOfVariant)
		litPat := func(v uint64) *hir.PatExpr {
			e := &hir.PatExpr{HirId: b.id(), Span: b.sp, Kind: &hir.PatExprLit{Lit: hir.Lit{Kind: hir.LitInt, Int: base.U128From64(v), Span: b.sp}}}
			b.typed(e.HirId, w.i32)
			return e
		}
		rng := func(lo, hi *hir.PatExpr) *hir.Pat {
			return b.pat(&hir.PatRange{Lo: lo, Hi: hi, End: hir.RangeIncluded}, w.i32)
		}
		n1 := b.bind("n", hir.BindingNone, w.i32)
		n1.Kind.(*hir.PatBinding).Sub = rng(litPat(1), litPat(5))
		n2 := b.bind("n", hir.BindingNone, w.i32)
		n2.Kind.(*hir.PatBinding).VarHirId = n1.HirId
		n2.Kind.(*hir.PatBinding).Sub = rng(litPat(10), nil)
		tsA := func(sub *hir.Pat) *hir.Pat {
			return b.pat(&hir.PatTupleStruct{QPath: b.qpath(resA, "A"), Pats: []*hir.Pat{sub}, DotDot: hir.NoDotDot}, w.eTy)
		}
		or := b.pat(&hir.PatOr{Pats: []*hir.Pat{tsA(n1), tsA(n2)}}, w.eTy)
		guard := b.binary(hir.BinNe, b.local(n1), b.lit(7, w.i32), ty.Types.Bool)
		bPath := &hir.PatExpr{HirId: b.id(), Span: b.sp, Kind: &hir.PatExprPath{QPath: b.qpath(ctorRes(vb, base.CtorConst, base.CtorOfVariant), "B")}}
		b.typed(bPath.HirId, w.eTy)
		neg := b.ex(&hir.ExprUnary{Op: hir.UnNeg, Expr: b.lit(1, w.i32)}, w.i32)
		m := b.matchE(b.local(x), w.i32,
			b.arm(or, guard, b.local(n1)),
			b.arm(tsA(b.wild(w.i32)), nil, b.lit(0, w.i32)),
			b.arm(b.pat(bPath, w.eTy), nil, neg))
		return []*hir.Param{b.param(x)}, b.blockE(w.i32, m), sig(w.i32, w.eTy), nil
	}},
	// fn ifl(x: Option<i32>, y: bool) -> i32 { if let Some(v) = x && y { v } else { 0 } }
	{"ifl", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		x, y := b.bind("x", hir.BindingNone, w.optI32), b.bind("y", hir.BindingNone, ty.Types.Bool)
		v := b.bind("v", hir.BindingNone, w.i32)
		somePat := b.pat(&hir.PatTupleStruct{QPath: b.qpath(ctorRes(w.optAdt.Variant(0), base.CtorFn, base.CtorOfVariant), "Some"), Pats: []*hir.Pat{v}, DotDot: hir.NoDotDot}, w.optI32)
		cond := b.binary(hir.BinAnd, b.letE(somePat, b.local(x)), b.local(y), ty.Types.Bool)
		ifE := b.ifE(cond, b.blockE(w.i32, b.local(v)), b.blockE(w.i32, b.lit(0, w.i32)), w.i32)
		return []*hir.Param{b.param(x), b.param(y)}, b.blockE(w.i32, ifE), sig(w.i32, w.optI32, ty.Types.Bool), nil
	}},
	// fn lp() -> i32 { let mut i = 0; 'outer: loop { i += 1; if i > 3 { break 'outer i * 2; } } }
	{"lp", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		i := b.bind("i", hir.BindingMut, w.i32)
		label := &hir.Label{Ident: base.Ident{Name: "'outer", Span: b.sp}}
		brk := b.ex(&hir.ExprBreak{Dest: hir.Destination{Label: label}, Value: b.binary(hir.BinMul, b.local(i), b.lit(2, w.i32), w.i32)}, ty.Types.Never)
		then := b.adjust(b.blockE(ty.Types.Never, nil, b.semi(brk)), adj(ty.AdjustNeverToAnyKind, ty.Types.Unit))
		ifE := b.ifE(b.binary(hir.BinGt, b.local(i), b.lit(3, w.i32), ty.Types.Bool), then, nil, ty.Types.Unit)
		incr := b.ex(&hir.ExprAssignOp{Op: hir.AssignOp{Node: hir.AddAssign, Span: b.sp}, Lhs: b.local(i), Rhs: b.lit(1, w.i32)}, ty.Types.Unit)
		loop := b.ex(&hir.ExprLoop{Body: b.block(ty.Types.Unit, nil, b.semi(incr), b.exprStmt(ifE)), Label: label, Span: b.sp}, w.i32)
		brk.Kind.(*hir.ExprBreak).Dest.TargetId = loop.HirId
		return nil, b.blockE(w.i32, loop, b.let(i, b.lit(0, w.i32))), sig(w.i32), nil
	}},
	// fn idx(a: [i32; 3], s: &[i32]) -> i32 { let x = a[1]; match s { [first, .., last] => *first + *last + x, _ => 0 } }
	{"idx", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		arrTy, sliceTy := ty.NewArrayUsize(w.i32, 3), ty.NewSlice(w.i32)
		a, s := b.bind("a", hir.BindingNone, arrTy), b.bind("s", hir.BindingNone, ty.NewImmRef(sliceTy))
		x := b.bind("x", hir.BindingNone, w.i32)
		index := b.ex(&hir.ExprIndex{Base: b.local(a), Index: b.lit(1, ty.Types.Usize), Span: b.sp}, w.i32)
		first, last := b.bind("first", hir.BindingRef, ty.NewImmRef(w.i32)), b.bind("last", hir.BindingRef, ty.NewImmRef(w.i32))
		slicePat := b.pat(&hir.PatSlice{Before: []*hir.Pat{first}, Slice: b.wild(sliceTy), After: []*hir.Pat{last}}, sliceTy)
		b.tr.PatAdjustments().Insert(slicePat.HirId, []ty.PatAdjustment{{Kind: ty.PatBuiltinDeref, Source: ty.NewImmRef(sliceTy)}})
		sum := b.binary(hir.BinAdd, b.binary(hir.BinAdd, b.deref(b.local(first), w.i32), b.deref(b.local(last), w.i32), w.i32), b.local(x), w.i32)
		m := b.matchE(b.local(s), w.i32, b.arm(slicePat, nil, sum), b.arm(b.wild(ty.NewImmRef(sliceTy)), nil, b.lit(0, w.i32)))
		return []*hir.Param{b.param(a), b.param(s)}, b.blockE(w.i32, m, b.let(x, index)), sig(w.i32, arrTy, ty.NewImmRef(sliceTy)), nil
	}},
	// fn lits(s: &str) -> i32 { let b = b"ab"; let f = 1.5f64; let g = -2.5f32; let c = 'x'; let n = -7i8; match s { "hi" => 1, _ => 0 } }
	{"lits", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		s := b.bind("s", hir.BindingNone, ty.Types.StaticStr)
		bsTy := ty.NewImmRef(ty.NewArrayUsize(w.u8, 2))
		lets := []*hir.Stmt{
			b.let(b.bind("b", hir.BindingNone, bsTy), b.litOf(hir.Lit{Kind: hir.LitByteStr, Str: "ab"}, bsTy)),
			b.let(b.bind("f", hir.BindingNone, ty.Types.F64), b.litOf(hir.Lit{Kind: hir.LitFloat, Str: "1.5", FloatType: hir.LitFloatType{Suffixed: true, Ty: hir.F64}}, ty.Types.F64)),
			b.let(b.bind("g", hir.BindingNone, ty.Types.F32), b.ex(&hir.ExprUnary{Op: hir.UnNeg, Expr: b.litOf(hir.Lit{Kind: hir.LitFloat, Str: "2.5", FloatType: hir.LitFloatType{Suffixed: true, Ty: hir.F32}}, ty.Types.F32)}, ty.Types.F32)),
			b.let(b.bind("c", hir.BindingNone, ty.Types.Char), b.litOf(hir.Lit{Kind: hir.LitChar, Char: 'x'}, ty.Types.Char)),
			b.let(b.bind("n", hir.BindingNone, ty.Types.I8), b.ex(&hir.ExprUnary{Op: hir.UnNeg, Expr: b.litOf(hir.Lit{Kind: hir.LitInt, Int: base.U128From64(7), IntType: hir.LitIntType{Kind: hir.LitIntSigned, Int: hir.I8}}, ty.Types.I8)}, ty.Types.I8)),
		}
		hi := &hir.PatExpr{HirId: b.id(), Span: b.sp, Kind: &hir.PatExprLit{Lit: hir.Lit{Kind: hir.LitStr, Str: "hi", Span: b.sp}}}
		b.typed(hi.HirId, ty.Types.StaticStr)
		m := b.matchE(b.local(s), w.i32, b.arm(b.pat(hi, ty.Types.StaticStr), nil, b.lit(1, w.i32)), b.arm(b.wild(ty.Types.StaticStr), nil, b.lit(0, w.i32)))
		return []*hir.Param{b.param(s)}, b.blockE(w.i32, m, lets...), sig(w.i32, ty.Types.StaticStr), nil
	}},
	// fn casts(x: i32, p: &[u8; 4]) -> u8 { let a = x as u8; let b = x as f64; let c = p as *const u8;
	//     let d = C::Z as isize; let f = takes as fn(&i32) -> i32; a }
	{"casts", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		arr := ty.NewArrayUsize(w.u8, 4)
		x, p := b.bind("x", hir.BindingNone, w.i32), b.bind("p", hir.BindingNone, ty.NewImmRef(arr))
		a := b.bind("a", hir.BindingNone, w.u8)
		pSrc := b.adjust(b.local(p), adj(ty.AdjustBuiltinDeref, arr), adj(ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRawPtr}), ty.NewImmPtr(arr)))
		z := b.path(ctorRes(w.cAdt.Variant(2), base.CtorConst, base.CtorOfVariant), w.cTy, "Z")
		fnPtr := ty.NewFnPtr(sig(w.i32, ty.NewImmRef(w.i32)))
		takes := b.adjust(b.fnPath(w.takes), adj(ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.ReifyFnPointer}), fnPtr))
		b.tr.CoercionCasts().Insert(takes.HirId)
		slRef := ty.NewImmRef(ty.NewSlice(w.u8))
		pUnsize := b.adjust(b.local(p), adj(ty.AdjustBuiltinDeref, arr), adj(refNot, ty.NewImmRef(arr)), adj(ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.Unsize}), slRef))
		b.tr.CoercionCasts().Insert(pUnsize.HirId)
		lets := []*hir.Stmt{
			b.let(a, b.cast(b.local(x), w.u8)),
			b.let(b.bind("b", hir.BindingNone, ty.Types.F64), b.cast(b.local(x), ty.Types.F64)),
			b.let(b.bind("c", hir.BindingNone, ty.NewImmPtr(w.u8)), b.cast(pSrc, ty.NewImmPtr(w.u8))),
			b.let(b.bind("d", hir.BindingNone, w.isize), b.cast(z, w.isize)),
			b.let(b.bind("f", hir.BindingNone, fnPtr), b.cast(takes, fnPtr)),
			// A cast to a type with free regions gets a ValueTypeAscription.
			b.let(b.bind("g", hir.BindingNone, slRef), b.cast(pUnsize, slRef)),
		}
		return []*hir.Param{b.param(x), b.param(p)}, b.blockE(w.u8, b.local(a), lets...), sig(w.u8, w.i32, ty.NewImmRef(arr)), nil
	}},
	// fn ov(a: V, b: V, x: bool) -> V { let y: i32 = if x { 1 } else { return b }; a + b }
	{"ov", base.Edition2024, func(w *world, b *fb) ([]*hir.Param, *hir.Expr, *ty.FnSig, []base.DefId) {
		a, bb, x := b.bind("a", hir.BindingNone, w.vTy), b.bind("b", hir.BindingNone, w.vTy), b.bind("x", hir.BindingNone, ty.Types.Bool)
		ret := b.adjust(b.ex(&hir.ExprRet{Value: b.local(bb)}, ty.Types.Never), adj(ty.AdjustNeverToAnyKind, w.i32))
		ifE := b.ifE(b.local(x), b.blockE(w.i32, b.lit(1, w.i32)), b.blockE(w.i32, ret), w.i32)
		y := b.bind("y", hir.BindingNone, w.i32)
		sum := b.binary(hir.BinAdd, b.local(a), b.local(bb), w.vTy)
		b.tr.TypeDependentDefs().Insert(sum.HirId, ty.TypeDependentDef{Kind: hir.Kind(base.DefAssocFn), DefId: w.add})
		b.tr.NodeArgsTable().Insert(sum.HirId, ty.NewArgsFromTys(w.vTy, w.vTy))
		return []*hir.Param{b.param(a), b.param(bb), b.param(x)}, b.blockE(w.vTy, sum, b.let(y, ifE)), sig(w.vTy, w.vTy, w.vTy, ty.Types.Bool), nil
	}},
}

// shapeOf extracts the sequence of expression and pattern kinds from a
// THIR tree print (ours or rustc's), skipping patterns of Let expressions.
func shapeOf(text string) []string {
	lines := strings.Split(text, "\n")
	ident := regexp.MustCompile(`^[A-Za-z]+`)
	var out []string
	skipIndent := -1
	for i, l := range lines {
		t := strings.TrimSpace(l)
		ind := len(l) - len(strings.TrimLeft(l, " "))
		if skipIndent >= 0 {
			if ind > skipIndent || t == "" {
				continue
			}
			skipIndent = -1
		}
		if t == "pat:" || strings.HasPrefix(t, "pat: Pat {") {
			skipIndent = ind
			continue
		}
		if (t == "kind:" || t == "kind: PatKind {") && i+1 < len(lines) {
			if m := ident.FindString(strings.TrimSpace(lines[i+1])); m != "" {
				out = append(out, m)
			}
		}
	}
	return out
}

// rustcShapes splits rustc's thir-tree output by function.
func rustcShapes(t *testing.T) map[string][]string {
	data, err := os.ReadFile("testdata/bodies.thir")
	if err != nil {
		t.Fatal(err)
	}
	head := regexp.MustCompile(`(?m)^DefId\(\S+ ~ [^:]+::(.*)\):$`)
	idx := head.FindAllStringSubmatchIndex(string(data), -1)
	out := map[string][]string{}
	for i, m := range idx {
		end := len(data)
		if i+1 < len(idx) {
			end = idx[i+1][0]
		}
		out[string(data[m[2]:m[3]])] = shapeOf(string(data[m[1]:end]))
	}
	return out
}

func TestThirBodies(t *testing.T) {
	want := rustcShapes(t)
	for _, bd := range bodies {
		t.Run(bd.name, func(t *testing.T) {
			w := newWorld(t)
			b := w.p.fn(bd.name, bd.ed)
			params, value, s, extra := bd.build(w, b)
			b.finish(params, value, s)
			names := map[base.DefId]string{b.def: bd.name}
			for i, d := range extra {
				names[d] = bd.name + "::{closure#" + string(rune('0'+i)) + "}"
			}
			defs := append([]base.DefId{b.def}, extra...)
			var golden strings.Builder
			for _, d := range defs {
				tree := ThirTree(w.p.tcx, d, thir.PrintConfig{Def: w.p.tcx.DefPathDebugStr, Ty: goldenTy(w.p.tcx)})
				golden.WriteString("DefId(" + names[d] + "):\n" + tree + "\n")
				got := shapeOf(tree)
				if ws, ok := want[names[d]]; !ok {
					t.Errorf("no rustc output for %s", names[d])
				} else if strings.Join(got, " ") != strings.Join(ws, " ") {
					t.Errorf("%s: shape differs from rustc\n got: %s\nwant: %s", names[d], strings.Join(got, " "), strings.Join(ws, " "))
				}
			}
			path := filepath.Join("testdata", "thir", bd.name+".txt")
			if *update {
				os.MkdirAll(filepath.Dir(path), 0o755)
				if err := os.WriteFile(path, []byte(golden.String()), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			old, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update)", err)
			}
			if string(old) != golden.String() {
				t.Errorf("THIR of %s differs from %s (run with -update after checking)", bd.name, path)
			}
		})
	}
}

// TestBodiesOracle regenerates rustc's thir-tree for testdata/bodies.rs
// (when the toolchain is installed) and checks the recorded shapes.
func TestBodiesOracle(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	home, _ := os.UserHomeDir()
	rustc := filepath.Join(home, ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu/bin/rustc")
	if _, err := os.Stat(rustc); err != nil {
		t.Skip("reference rustc not installed")
	}
	out, err := exec.Command(rustc, "-Zunpretty=thir-tree", "--edition", "2024", "testdata/bodies.rs").Output()
	if err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile("testdata/bodies.thir")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(shapeOf(string(out)), " ") != strings.Join(shapeOf(string(old)), " ") {
		t.Errorf("rustc's thir-tree for testdata/bodies.rs changed; regenerate testdata/bodies.thir")
	}
}
