package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Casts: a port of rustc_hir_typeck/src/cast.rs. Every cast error is an
// invalid program (rustc reports all of them as hard errors), so they are
// internal errors here; the checks are still performed in rustc order for
// their inference side effects.

// CastKind is the kind of a valid non-coercion cast (rustc CastKind).
type CastKind uint8

const (
	PtrPtrCast CastKind = iota
	PtrAddrCast
	AddrPtrCast
	NumericCast
	EnumCast
	PrimIntCast
	U8CharCast
	ArrayPtrCast
	FnPtrPtrCast
	FnPtrAddrCast
)

// castCheck is a deferred `expr as T` check (rustc CastCheck).
type castCheck struct {
	expr     *hir.Expr
	exprTy   *ty.Ty
	castTy   *ty.Ty
	castSpan base.Span
	span     base.Span
}

// newCastCheck creates the check of `expr as castTy` (rustc
// CastCheck::new); casts to obviously unsized types are rejected now.
func (fcx *FnCtxt) newCastCheck(expr *hir.Expr, exprTy, castTy *ty.Ty, castSpan, span base.Span) *castCheck {
	switch castTy.Kind() {
	case ty.Dynamic, ty.Slice:
		base.Bugf("typeck: cast to unsized type %v at %v", castTy, span)
	}
	return &castCheck{expr: expr, exprTy: exprTy, castTy: castTy, castSpan: castSpan, span: span}
}

// pointerKindTag is the variant of a [pointerKind].
type pointerKindTag uint8

const (
	// pkThin: no metadata (sized or extern type).
	pkThin pointerKindTag = iota
	// pkVTable: a trait object.
	pkVTable
	// pkLength: a slice or str.
	pkLength
	// pkOfAlias: the metadata of an alias type.
	pkOfAlias
	// pkOfParam: the metadata of a type parameter.
	pkOfParam
)

// pointerKind is the kind of metadata of a pointer (rustc PointerKind);
// comparable with ==.
type pointerKind struct {
	tag   pointerKindTag
	preds ty.ExistentialPredicates
	alias ty.AliasTy
	param ty.ParamTy
}

// typeIsSizedModuloRegions reports whether t is known to be Sized.
func (fcx *FnCtxt) typeIsSizedModuloRegions(t *ty.Ty) bool {
	sized := fcx.tcx.RequireLangItem(middle.LangItemSized, base.Span{})
	return traits.TypeKnownToMeetBoundModuloRegions(fcx.infcx, fcx.paramEnv, t, sized)
}

// pointerKind returns the kind of metadata of a pointer to t; false if t
// is not known yet (rustc pointer_kind).
func (fcx *FnCtxt) pointerKind(t *ty.Ty, span base.Span) (pointerKind, bool) {
	t = fcx.deeplyResolveIgnoringRegions(t)
	if fcx.typeIsSizedModuloRegions(t) {
		return pointerKind{tag: pkThin}, true
	}
	t = fcx.deeplyResolveIgnoringRegionsWithObligations(t)
	switch t.Kind() {
	case ty.Slice, ty.Str:
		return pointerKind{tag: pkLength}, true
	case ty.Dynamic:
		return pointerKind{tag: pkVTable, preds: t.Preds()}, true
	case ty.Adt:
		if t.AdtDef().IsStruct() {
			fields := t.AdtDef().NonEnumVariant().Fields
			if len(fields) == 0 {
				return pointerKind{tag: pkThin}, true
			}
			return fcx.pointerKind(fcx.fieldTy(span, &fields[len(fields)-1], t.Args()), span)
		}
	case ty.Tuple:
		fields := t.TupleFields().Slice()
		if len(fields) == 0 {
			return pointerKind{tag: pkThin}, true
		}
		return fcx.pointerKind(fields[len(fields)-1], span)
	case ty.Foreign:
		return pointerKind{tag: pkThin}, true
	case ty.Alias:
		return pointerKind{tag: pkOfAlias, alias: t.Alias()}, true
	case ty.Param:
		return pointerKind{tag: pkOfParam, param: t.ParamTy()}, true
	case ty.Infer:
		return pointerKind{}, false
	}
	base.Bugf("typeck: %v should be sized but is not at %v", t, span)
	return pointerKind{}, false
}

// castTyKind is rustc's CastTy: the cast-relevant class of a type.
type castTyKind uint8

const (
	ctInt castTyKind = iota
	ctCEnum
	ctBool
	ctChar
	ctFloat
	ctFnPtr
	ctPtr
)

// castTyFrom classifies t (rustc CastTy::from_ty); for ctPtr it also
// returns the pointee and mutability.
func castTyFrom(t *ty.Ty) (k castTyKind, pointee *ty.Ty, m ty.Mutability, ok bool) {
	switch t.Kind() {
	case ty.Bool:
		return ctBool, nil, 0, true
	case ty.Char:
		return ctChar, nil, 0, true
	case ty.Int, ty.Uint:
		return ctInt, nil, 0, true
	case ty.Float:
		return ctFloat, nil, 0, true
	case ty.Infer:
		switch t.InferTy().Kind {
		case ty.IntVar:
			return ctInt, nil, 0, true
		case ty.FloatVar:
			return ctFloat, nil, 0, true
		}
	case ty.Adt:
		if d := t.AdtDef(); d.IsEnum() && d.IsPayloadfree() {
			return ctCEnum, nil, 0, true
		}
	case ty.RawPtr:
		return ctPtr, t.Elem(), t.Mutbl(), true
	case ty.FnPtr:
		return ctFnPtr, nil, 0, true
	}
	return 0, nil, 0, false
}

// check performs the cast check after fallback: a coercion cast is
// recorded in CoercionCasts, other casts are validated (rustc
// CastCheck::check).
func (c *castCheck) check(fcx *FnCtxt) {
	c.exprTy = fcx.structurallyResolveType(c.expr.Span, c.exprTy)
	c.castTy = fcx.deeplyResolveIgnoringRegionsWithObligations(c.castTy)
	if c.castTy.IsTyVar() {
		base.Bugf("typeck: type annotations needed for cast at %v", c.castSpan)
	}
	if !fcx.typeIsSizedModuloRegions(c.castTy) && c.castTy.Flags()&ty.HasTyInfer == 0 {
		base.Bugf("typeck: cast to unsized type %v at %v", c.castTy, c.span)
	}
	if _, err := fcx.coerce(c.expr, c.exprTy, c.castTy, false, fcx.cause(c.expr.Span, infer.CauseExprAssignable)); err == nil {
		// Raw pointer to raw pointer casts stay casts: their pointees may
		// differ only in regions, which typeck cannot see.
		if !(c.exprTy.IsUnsafePtr() && c.castTy.IsUnsafePtr()) {
			fcx.results.SetCoercionCast(c.expr.HirId.Local)
		}
		return
	}
	c.doCheck(fcx)
}

func (c *castCheck) fail(why string) CastKind {
	base.Bugf("typeck: invalid cast of %v as %v at %v: %s", c.exprTy, c.castTy, c.span, why)
	return 0
}

// doCheck validates a non-coercion cast and returns its kind (rustc
// CastCheck::do_check).
func (c *castCheck) doCheck(fcx *FnCtxt) CastKind {
	tFrom, mE, _, okFrom := castTyFrom(c.exprTy)
	tCast, mC, mCMut, okCast := castTyFrom(c.castTy)
	if !okCast {
		return c.fail("non-scalar cast")
	}
	if !okFrom {
		switch c.exprTy.Kind() {
		case ty.FnDef:
			f := fcx.normalizeSig(c.expr.Span, fcx.tcx.FnSigInstantiated(c.exprTy.DefId(), c.exprTy.Args()))
			if _, err := fcx.coerce(c.expr, c.exprTy, ty.NewFnPtr(f), false, fcx.cause(c.expr.Span, infer.CauseExprAssignable)); err != nil {
				return c.fail("fn item not coercible to fn pointer: " + err.Error())
			}
			tFrom = ctFnPtr
		case ty.Ref:
			innerTy, mutbl := c.exprTy.Elem(), c.exprTy.Mutbl()
			if tCast == ctPtr {
				if !fcx.typeIsSizedModuloRegions(mC) {
					return c.fail("illegal cast")
				}
				return c.checkRefCast(fcx, innerTy, mutbl, mC, mCMut)
			}
			return c.fail("reference cast needs deref or pointer")
		default:
			return c.fail("non-scalar cast")
		}
	}
	if c.exprTy.Kind() == ty.Adt {
		adt := c.exprTy.AdtDef()
		if adt.Did.Krate != fcx.bodyDefId.Krate {
			for i := range adt.Variants {
				if adt.Variants[i].IsFieldListNonExhaustive() {
					return c.fail("cast of foreign enum with non-exhaustive variant")
				}
			}
		}
	}
	switch {
	case tCast == ctCEnum || tCast == ctFnPtr:
		return c.fail("non-scalar cast")
	case tCast == ctBool:
		return c.fail("cast to bool")
	case tFrom == ctInt && tCast == ctChar && c.exprTy == ty.NewUint(ty.U8):
		return U8CharCast
	case tCast == ctChar:
		return c.fail("cast to char")
	case (tFrom == ctBool || tFrom == ctCEnum || tFrom == ctChar) && tCast == ctFloat:
		return c.fail("needs cast via int")
	case (tFrom == ctBool || tFrom == ctCEnum || tFrom == ctChar || tFrom == ctFloat) && tCast == ctPtr,
		(tFrom == ctPtr || tFrom == ctFnPtr) && tCast == ctFloat:
		return c.fail("illegal cast")
	case tFrom == ctPtr && tCast == ctPtr:
		return c.checkPtrPtrCast(fcx, mE, mC)
	case tFrom == ctPtr && tCast == ctInt:
		return c.checkPtrAddrCast(fcx, mE)
	case tFrom == ctFnPtr && tCast == ctInt:
		return FnPtrAddrCast
	case tFrom == ctInt && tCast == ctPtr:
		return c.checkAddrPtrCast(fcx, mC)
	case tFrom == ctFnPtr && tCast == ctPtr:
		return c.checkFptrPtrCast(fcx, mC)
	case tFrom == ctCEnum && tCast == ctInt:
		return c.checkEnumCast(fcx)
	case (tFrom == ctChar || tFrom == ctBool) && tCast == ctInt:
		return PrimIntCast
	case (tFrom == ctInt || tFrom == ctFloat) && (tCast == ctInt || tCast == ctFloat):
		return NumericCast
	}
	return c.fail("unexpected cast classes")
}

// withoutAutoTraits returns the trait object type with only the
// principal and projections of preds.
func withoutAutoTraits(preds ty.ExistentialPredicates) *ty.Ty {
	var eps []ty.ExistentialPredicate
	for _, p := range preds.Slice() {
		if p.Kind != ty.ExAutoTrait {
			eps = append(eps, p)
		}
	}
	return ty.NewDynamic(ty.NewExistentialPredicates(eps...))
}

// checkPtrPtrCast checks a ptr-ptr cast: the metadata kinds must match
// (rustc check_ptr_ptr_cast).
func (c *castCheck) checkPtrPtrCast(fcx *FnCtxt, src, dst *ty.Ty) CastKind {
	srcKind, srcOk := fcx.pointerKind(src, c.span)
	dstKind, dstOk := fcx.pointerKind(dst, c.span)
	if !dstOk {
		return c.fail("unknown cast pointer kind")
	}
	if dstKind.tag == pkThin {
		return PtrPtrCast
	}
	if !srcOk {
		return c.fail("unknown cast pointer kind")
	}
	switch {
	case srcKind.tag == pkThin:
		return c.fail("sized to unsized pointer cast")
	case srcKind.tag == pkVTable && dstKind.tag == pkVTable:
		srcPrincipal, hasSrc := srcKind.preds.Principal()
		_, hasDst := dstKind.preds.Principal()
		switch {
		case hasSrc && hasDst:
			tcx := fcx.tcx
			srcObj := withoutAutoTraits(srcKind.preds)
			dstObj := withoutAutoTraits(dstKind.preds)
			obls, err := fcx.at(fcx.misc(c.span)).Eq(infer.DefineOpaqueTypes(true), srcObj, dstObj)
			if err != nil {
				return c.fail("differing trait object kinds")
			}
			fcx.registerPredicates(obls)
			srcAuto := srcKind.preds.AutoTraits()
			for _, d := range tcx.SupertraitDefIds(srcPrincipal.Def) {
				if tcx.TraitIsAuto(d) {
					srcAuto = append(srcAuto, d)
				}
			}
			for _, d := range dstKind.preds.AutoTraits() {
				found := false
				for _, s := range srcAuto {
					if s == d {
						found = true
						break
					}
				}
				if !found {
					return c.fail("pointer cast adds auto trait")
				}
			}
			return PtrPtrCast
		case !hasSrc && !hasDst:
			return PtrPtrCast
		}
		return c.fail("differing trait object kinds")
	case srcKind == dstKind:
		return PtrPtrCast
	}
	return c.fail("differing pointer metadata kinds")
}

// checkFptrPtrCast: a fn pointer casts only to a thin pointer.
func (c *castCheck) checkFptrPtrCast(fcx *FnCtxt, cast *ty.Ty) CastKind {
	k, ok := fcx.pointerKind(cast, c.span)
	if ok && k.tag == pkThin {
		return FnPtrPtrCast
	}
	return c.fail("fn pointer to non-thin pointer")
}

// checkPtrAddrCast: only thin pointers cast to integers.
func (c *castCheck) checkPtrAddrCast(fcx *FnCtxt, expr *ty.Ty) CastKind {
	k, ok := fcx.pointerKind(expr, c.span)
	if ok && k.tag == pkThin {
		return PtrAddrCast
	}
	return c.fail("wide pointer to address")
}

// checkRefCast is the array-ptr cast `&[T; N] as *const T` (rustc
// check_ref_cast): the reference is coerced to `*const [T; N]` and the
// element type equated with the target pointee.
func (c *castCheck) checkRefCast(fcx *FnCtxt, exprTy *ty.Ty, exprMut ty.Mutability, castTy *ty.Ty, castMut ty.Mutability) CastKind {
	exprTy = fcx.deeplyResolveIgnoringRegionsWithObligations(exprTy)
	castTy = fcx.deeplyResolveIgnoringRegionsWithObligations(castTy)
	if exprMut >= castMut && exprTy.Kind() == ty.Array && fcx.canEq(exprTy.Elem(), castTy) {
		arrayPtr := ty.NewPtr(exprTy, exprMut)
		if _, err := fcx.coerce(c.expr, c.exprTy, arrayPtr, false, fcx.cause(c.expr.Span, infer.CauseExprAssignable)); err != nil {
			base.Bugf("typeck: could not cast from reference to array to pointer to array (%v to %v)", c.exprTy, arrayPtr)
		}
		fcx.demandEqtype(c.span, exprTy.Elem(), castTy)
		return ArrayPtrCast
	}
	return c.fail("illegal reference cast")
}

// canEq reports whether a and b can be equated, without side effects.
func (fcx *FnCtxt) canEq(a, b *ty.Ty) bool {
	return infer.ProbeValue(fcx.infcx, func(infer.Snapshot) bool {
		_, err := fcx.at(fcx.misc(base.Span{})).Eq(infer.DefineOpaqueTypes(true), a, b)
		return err == nil
	})
}

// checkAddrPtrCast: integers cast only to thin pointers.
func (c *castCheck) checkAddrPtrCast(fcx *FnCtxt, cast *ty.Ty) CastKind {
	k, ok := fcx.pointerKind(cast, c.span)
	if ok && k.tag == pkThin {
		return AddrPtrCast
	}
	return c.fail("integer to wide pointer")
}

// checkEnumCast: enums with a destructor can't be cast.
func (c *castCheck) checkEnumCast(fcx *FnCtxt) CastKind {
	if fcx.tcx.AdtDestructor(c.exprTy.AdtDef().Did) != nil {
		return c.fail("cast of enum implementing Drop")
	}
	return EnumCast
}
