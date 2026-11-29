package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Per-kind pattern checks of rustc_hir_typeck/src/pat.rs: paths,
// literals, ranges, bindings, structs, tuple structs, tuples, deref, ref
// and slice patterns. Type mismatches use equality where rustc does
// (note_1 of pat.rs) and are internal compiler errors.

// resolvePatStruct resolves the path of a struct pattern (rustc
// resolve_pat_struct).
func (fcx *FnCtxt) resolvePatStruct(pat *hir.Pat, qpath hir.QPath) *resolvedPat {
	variant, patTy := fcx.checkStructPath(qpath, pat.HirId)
	return &resolvedPat{ty: patTy, kind: resolvedStruct, variant: variant}
}

// resolvePatPath resolves and instantiates the path of a path pattern (a
// unit struct/variant, `Self`, or a constant); pathId is the HirId of its
// PatExpr (rustc resolve_pat_path).
func (fcx *FnCtxt) resolvePatPath(pathId hir.HirId, span base.Span, qpath hir.QPath) *resolvedPat {
	res, optTy, segments := fcx.resolveTyAndResFullyQualifiedCall(qpath, pathId, span)
	switch {
	case res.Kind == hir.ResErr:
		base.Bugf("typeck: unresolved path pattern at %v", span)
	case res.IsDef(base.DefAssocFn), res.IsDef(base.DefVariant),
		res.IsDef(base.DefCtor) && res.Def.CtorKind == base.CtorFn:
		base.Bugf("typeck: expected unit struct, unit variant or constant, found %v at %v", res, span)
	case res.Kind == hir.ResSelfCtor:
		t := fcx.tcx.TypeOf(res.DefId)
		if t.Kind() != ty.Adt || !t.AdtDef().IsStruct() {
			base.Bugf("typeck: `Self` pattern of non-struct at %v", span)
		}
		if v := t.AdtDef().NonEnumVariant(); !v.HasCtor || v.CtorKind != base.CtorConst {
			base.Bugf("typeck: `Self` pattern of non-unit struct at %v", span)
		}
	case res.IsDef(base.DefCtor) && res.Def.CtorKind == base.CtorConst,
		res.IsDef(base.DefConst), res.IsDef(base.DefAssocConst), res.IsDef(base.DefConstParam):
	default:
		base.Bugf("typeck: unexpected pattern resolution %v at %v", res, span)
	}
	patTy, _ := fcx.instantiateValuePath(segments, optTy, res, span, span, pathId)
	return &resolvedPat{ty: patTy, kind: resolvedPath, res: res}
}

// checkPatPath checks a path pattern of resolved type against expected
// (rustc check_pat_path): the path's type must be a subtype.
func (fcx *FnCtxt) checkPatPath(span base.Span, r *resolvedPat, expected *ty.Ty) *ty.Ty {
	fcx.demandSuptype(span, expected, r.ty)
	return r.ty
}

// resolvePatTupleStruct resolves the path of a tuple-struct pattern to a
// tuple struct/variant constructor and returns the constructed type
// (rustc resolve_pat_tuple_struct).
func (fcx *FnCtxt) resolvePatTupleStruct(pat *hir.Pat, qpath hir.QPath) *resolvedPat {
	res, optTy, segments := fcx.resolveTyAndResFullyQualifiedCall(qpath, pat.HirId, pat.Span)
	if res.Kind == hir.ResErr {
		base.Bugf("typeck: unresolved tuple struct pattern at %v", pat.Span)
	}
	patTy, res := fcx.instantiateValuePath(segments, optTy, res, pat.Span, pat.Span, pat.HirId)
	if !patTy.IsFn() {
		base.Bugf("typeck: expected tuple struct or tuple variant, found %v at %v", res, pat.Span)
	}
	if !res.IsDef(base.DefCtor) || res.Def.CtorKind != base.CtorFn {
		base.Bugf("typeck: expected tuple struct or tuple variant, found %v at %v", res, pat.Span)
	}
	variant := fcx.expectVariantRes(res)
	// Replace the constructor type with the constructed type.
	var sig *ty.FnSig
	if patTy.Kind() == ty.FnDef {
		sig = fcx.tcx.FnSigInstantiated(patTy.DefId(), patTy.Args())
	} else {
		sig = patTy.FnSig()
	}
	return &resolvedPat{ty: sig.Output(), kind: resolvedTupleStruct, res: res, variant: variant}
}

// expectVariantRes returns the variant a struct, union, variant or
// constructor resolution denotes (rustc TyCtxt::expect_variant_res).
func (fcx *FnCtxt) expectVariantRes(res hir.Res) *ty.VariantDef {
	tcx := fcx.tcx
	switch {
	case res.IsDef(base.DefVariant):
		return tcx.AdtDef(tcx.Parent(res.DefId)).VariantWithId(res.DefId)
	case res.IsDef(base.DefStruct), res.IsDef(base.DefUnion):
		return tcx.AdtDef(res.DefId).NonEnumVariant()
	case res.IsDef(base.DefCtor) && res.Def.CtorOf == base.CtorOfVariant:
		adt := tcx.AdtDef(tcx.Parent(tcx.Parent(res.DefId)))
		return adt.Variant(adt.VariantIndexWithCtorId(res.DefId))
	case res.IsDef(base.DefCtor):
		return tcx.AdtDef(tcx.Parent(res.DefId)).NonEnumVariant()
	}
	base.Bugf("typeck: expect_variant_res used with unexpected res %v", res)
	return nil
}

// checkPatExprUnadjusted computes and records the type of a literal or
// path used as a pattern or range end, before any peeling (rustc
// check_pat_expr_unadjusted). A negated literal needs `Neg`.
func (fcx *FnCtxt) checkPatExprUnadjusted(lt *hir.PatExpr) *ty.Ty {
	var t *ty.Ty
	switch k := lt.Kind.(type) {
	case *hir.PatExprLit:
		t = fcx.checkExprLit(&k.Lit, noExpectation)
		if k.Negated {
			fcx.registerBound(t, fcx.tcx.RequireLangItem(middle.LangItemNeg, lt.Span), fcx.misc(lt.Span))
		}
	case *hir.PatExprPath:
		res, optTy, segments := fcx.resolveTyAndResFullyQualifiedCall(k.QPath, lt.HirId, lt.Span)
		t, _ = fcx.instantiateValuePath(segments, optTy, res, lt.Span, lt.Span, lt.HirId)
	default:
		base.Bugf("typeck: unknown pattern expression %T at %v", lt.Kind, lt.Span)
	}
	fcx.writeTy(lt.HirId, t)
	return t
}

// checkPatLit checks a literal pattern whose type calcAdjustMode recorded
// (rustc check_pat_lit). Byte strings may match slices (and, with
// deref_patterns, arrays and `[u8]`); with deref_patterns string literals
// may match `str`. The literal's type must be a subtype of expected.
func (fcx *FnCtxt) checkPatLit(span base.Span, expr *hir.PatExpr, lit *hir.Lit, expected *ty.Ty) *ty.Ty {
	t := fcx.nodeTy(expr.HirId)
	derefPatterns := fcx.tcx.FeatureEnabled(fcx.bodyDefId.Krate, "deref_patterns")
	patTy := t
	if lit.Kind == hir.LitByteStr {
		exp := fcx.structurallyResolveType(span, expected)
		switch {
		case exp.Kind() == ty.Ref && fcx.deeplyResolveIgnoringRegionsWithObligations(exp.Elem()).IsSlice():
			// `b"...": &[u8]`
			patTy = ty.NewImmRef(ty.NewSlice(ty.Types.U8))
		case exp.Kind() == ty.Array && derefPatterns:
			// `b"...": [u8; N]`
			if t.Kind() != ty.Ref {
				base.Bugf("typeck: byte string literal with non-ref type %v at %v", t, span)
			}
			patTy = t.Elem()
		case exp.Kind() == ty.Slice && derefPatterns:
			// `b"...": [u8]`
			patTy = ty.NewSlice(ty.Types.U8)
		}
	}
	if derefPatterns && lit.Kind == hir.LitStr && fcx.deeplyResolveIgnoringRegionsWithObligations(expected).IsStr() {
		patTy = ty.Types.Str
	}
	// The subtyping goes the opposite way from other patterns: the
	// literal's type must be a subtype of the scrutinee's.
	fcx.demandSuptype(span, expected, patTy)
	return patTy
}

// checkPatRange checks a range pattern: both ends must be numeric or char
// and equal to expected (rustc check_pat_range).
func (fcx *FnCtxt) checkPatRange(span base.Span, lo, hi *hir.PatExpr, expected *ty.Ty) *ty.Ty {
	calcSide := func(e *hir.PatExpr) *ty.Ty {
		if e == nil {
			return nil
		}
		t := fcx.deeplyResolveIgnoringRegionsWithObligations(fcx.checkPatExprUnadjusted(e))
		if !(t.IsNumeric() || t.IsChar() || t.IsTyVar()) {
			base.Bugf("typeck: only `char` and numeric types are allowed in range patterns, found %v at %v", t, e.Span)
		}
		return t
	}
	loTy := calcSide(lo)
	hiTy := calcSide(hi)
	if loTy != nil {
		fcx.demandEqtype(lo.Span, expected, loTy)
	}
	if hiTy != nil {
		fcx.demandEqtype(hi.Span, expected, hiTy)
	}
	t := fcx.structurallyResolveType(span, expected)
	if !(t.IsNumeric() || t.IsChar()) {
		base.Bugf("typeck: only `char` and numeric types are allowed in range patterns, found %v at %v", t, span)
	}
	return t
}

// checkPatIdent checks a binding pattern: it computes the binding mode
// from the annotation and the default binding mode, records it, relates
// the local's type to expected and checks the subpattern (rustc
// check_pat_ident).
func (fcx *FnCtxt) checkPatIdent(pat *hir.Pat, b *hir.PatBinding, expected *ty.Ty, pi patInfo) *ty.Ty {
	defBr := pi.bindingMode
	user := b.Mode
	var bm hir.BindingMode
	switch {
	case user == hir.BindingMut && defBr.Yes:
		if fcx.spanEdition(pat.Span) >= base.Edition2024 && pi.feat&(featRefPatEatOneLayer2024|featRefPatEatOneLayer2024Structural) != 0 {
			if !fcx.tcx.FeatureEnabled(fcx.bodyDefId.Krate, "mut_ref") {
				base.Bugf("typeck: binding cannot be both mutable and by-reference at %v", pat.Span)
			}
			bm = hir.BindingMode{ByRef: defBr, Mut: hir.Mut}
		} else {
			// `mut` resets the binding mode on edition <= 2021.
			bm = hir.BindingMode{ByRef: hir.ByRefNo, Mut: hir.Mut}
		}
	case !user.ByRef.Yes:
		bm = hir.BindingMode{ByRef: defBr, Mut: user.Mut}
	default:
		// Explicit `ref`/`ref mut` overrides the default binding mode.
		bm = user
	}

	// An unpinned by-reference binding behind a pinned reference needs
	// `Unpin`.
	if pi.maxPinnedness == pinnednessCapPinned && bm.ByRef.Yes && bm.ByRef.Pinned == hir.NotPinned {
		fcx.registerBound(expected, fcx.tcx.RequireLangItem(middle.LangItemUnpin, pat.Span), fcx.misc(pat.Span))
	}
	if bm.ByRef.Yes && bm.ByRef.Mutability == hir.Mut && pi.maxRefMutbl == mutblCapWeaklyNot {
		base.Bugf("typeck: cannot borrow as mutable inside an `&` pattern at %v", pat.Span)
	}

	fcx.results.PatBindingModes().Insert(pat.HirId, bm)

	localTy := fcx.localTy(pat.Span, pat.HirId)
	eqTy := expected
	if bm.ByRef.Yes {
		// `ref x` binds `&M T` where T is the expected type (equality
		// instead of subtyping, see note_1).
		eqTy = fcx.newRefTy(pat.Span, bm.ByRef.Pinned, bm.ByRef.Mutability, expected)
	}
	fcx.demandEqtype(pat.Span, eqTy, localTy)

	// All alternatives of an or-pattern agree on the binding's type.
	if b.VarHirId != pat.HirId {
		fcx.demandEqtype(pat.Span, fcx.localTy(pat.Span, b.VarHirId), localTy)
	}
	if b.Sub != nil {
		fcx.checkPat(b.Sub, expected, pi)
	}
	return localTy
}

// checkPatStruct checks a struct pattern of resolved type patTy against
// expected and its fields (rustc check_pat_struct).
func (fcx *FnCtxt) checkPatStruct(pat *hir.Pat, k *hir.PatStruct, patTy *ty.Ty, variant *ty.VariantDef, expected *ty.Ty, pi patInfo) *ty.Ty {
	fcx.demandEqtype(pat.Span, expected, patTy)
	fcx.checkStructPatFields(patTy, pat, variant, k.Fields, pi)
	return patTy
}

// checkStructPatFields resolves each field of a struct pattern to its
// index (recorded with writeFieldIndex) and checks the field patterns
// against the field types (rustc check_struct_pat_fields). The checks for
// missing, unknown and repeated fields only reject invalid programs.
func (fcx *FnCtxt) checkStructPatFields(adtTy *ty.Ty, pat *hir.Pat, variant *ty.VariantDef, fields []*hir.PatField, pi patInfo) {
	if adtTy.Kind() != ty.Adt {
		base.Bugf("typeck: struct pattern of non-ADT type %v at %v", adtTy, pat.Span)
	}
	args := adtTy.Args()
	byName := make(map[string]int, len(variant.Fields))
	for i := len(variant.Fields) - 1; i >= 0; i-- {
		byName[variant.Fields[i].Name] = i
	}
	used := make([]bool, len(variant.Fields))
	for _, field := range fields {
		// The first field of that name is almost always the one; fields
		// whose names differ only by hygiene need the full lookup.
		i, ok := byName[field.Ident.Name]
		if ok {
			adj := fcx.adjustIdent(field.Ident, variant.Def)
			if !fcx.defIdentMatches(variant.Fields[i].Did, variant.Fields[i].Name, adj) {
				i, ok = fcx.findFieldIndex(variant, variant.Def, field.Ident)
			}
		}
		if !ok {
			base.Bugf("typeck: no field `%s` in %s at %v", field.Ident.Name, variant.Name, field.Span)
		}
		if used[i] {
			base.Bugf("typeck: field `%s` bound multiple times at %v", field.Ident.Name, field.Span)
		}
		used[i] = true
		fcx.writeFieldIndex(field.HirId, i)
		fcx.checkPat(field.Pat, fcx.fieldTy(field.Span, &variant.Fields[i], args), pi)
	}
}

// checkPatTupleStruct checks a tuple-struct pattern of resolved type
// patTy against expected and its subpatterns against the field types,
// mapping indices around `..` (rustc check_pat_tuple_struct).
func (fcx *FnCtxt) checkPatTupleStruct(pat *hir.Pat, k *hir.PatTupleStruct, patTy *ty.Ty, variant *ty.VariantDef, expected *ty.Ty, pi patInfo) *ty.Ty {
	fcx.demandEqtype(pat.Span, expected, patTy)
	_, hasDotDot := k.DotDot.Pos()
	n := len(variant.Fields)
	if !(len(k.Pats) == n || len(k.Pats) < n && hasDotDot) {
		base.Bugf("typeck: tuple struct pattern with %d fields for %d at %v", len(k.Pats), n, pat.Span)
	}
	if patTy.Kind() != ty.Adt {
		base.Bugf("typeck: unexpected pattern type %v at %v", patTy, pat.Span)
	}
	args := patTy.Args()
	hir.EnumerateAndAdjust(len(k.Pats), n, k.DotDot, func(fi, i int) {
		sub := k.Pats[i]
		fcx.checkPat(sub, fcx.fieldTy(sub.Span, &variant.Fields[fi], args), pi)
	})
	return patTy
}

// checkPatTuple checks a tuple pattern: expected is equated with a tuple
// of fresh variables, whose length comes from expected when there is a
// `..` (rustc check_pat_tuple).
func (fcx *FnCtxt) checkPatTuple(span base.Span, elems []*hir.Pat, ddpos hir.DotDotPos, expected *ty.Ty, pi patInfo) *ty.Ty {
	expectedLen := len(elems)
	if _, ok := ddpos.Pos(); ok {
		// A known type is required only when `..` is present.
		if t := fcx.structurallyResolveType(span, expected); t.Kind() == ty.Tuple {
			expectedLen = t.TupleFields().Len()
		}
	}
	maxLen := max(expectedLen, len(elems))
	elemTys := make([]*ty.Ty, maxLen)
	for i := range elemTys {
		elemTys[i] = fcx.infcx.NextTyVar(span)
	}
	patTy := ty.NewTup(elemTys...)
	fcx.demandEqtype(span, expected, patTy)
	hir.EnumerateAndAdjust(len(elems), maxLen, ddpos, func(fi, i int) {
		fcx.checkPat(elems[i], elemTys[fi], pi)
	})
	return patTy
}

// checkPatDeref checks an explicit `deref!(p)` pattern (rustc
// check_pat_deref).
func (fcx *FnCtxt) checkPatDeref(span base.Span, inner *hir.Pat, expected *ty.Ty, pi patInfo) *ty.Ty {
	target := fcx.derefPatTarget(span, expected)
	fcx.checkPat(inner, target, pi)
	fcx.registerDerefMutBoundsIfNeeded(span, inner, []*ty.Ty{expected})
	return expected
}

// derefPatTarget requires `source: DerefPure` and returns the normalized
// `<source as Deref>::Target` (rustc deref_pat_target).
func (fcx *FnCtxt) derefPatTarget(span base.Span, source *ty.Ty) *ty.Ty {
	tcx := fcx.tcx
	fcx.registerBound(source, tcx.RequireLangItem(middle.LangItemDerefPure, span), fcx.misc(span))
	target := ty.NewProjection(tcx.RequireLangItem(middle.LangItemDerefTarget, span), ty.NewArgsFromTys(source))
	target = fcx.normalizeTy(span, target)
	return fcx.deeplyResolveIgnoringRegionsWithObligations(target)
}

// registerDerefMutBoundsIfNeeded requires DerefMut of every type in
// derefed when inner binds by `ref mut` (after match ergonomics), as MIR
// building then calls deref_mut (rustc register_deref_mut_bounds_if_needed).
func (fcx *FnCtxt) registerDerefMutBoundsIfNeeded(span base.Span, inner *hir.Pat, derefed []*ty.Ty) {
	if !fcx.results.PatHasRefMutBinding(inner) {
		return
	}
	derefMut := fcx.tcx.RequireLangItem(middle.LangItemDerefMut, span)
	for _, t := range derefed {
		fcx.registerBound(t, derefMut, fcx.misc(span))
	}
}

// checkPatRef checks a reference pattern `&p`/`&mut p`/`&pin p`,
// including whether it consumes a reference inherited from match
// ergonomics under the edition's rules (rustc check_pat_ref).
func (fcx *FnCtxt) checkPatRef(pat *hir.Pat, k *hir.PatRef, expected *ty.Ty, pi patInfo) *ty.Ty {
	inner := k.Sub
	patPinned, patMutbl := k.Pinned, k.Mutbl
	refPatMatchesMutRef := pi.refPatMatchesMutRef()
	if refPatMatchesMutRef && patMutbl == hir.Not {
		// Subpatterns of a `&` pattern matching `&mut` must not bind by
		// `ref mut`.
		pi.maxRefMutbl = pi.maxRefMutbl.capToWeaklyNot()
	}

	expected = fcx.deeplyResolveIgnoringRegionsWithObligations(expected)
	// Decide whether this pattern consumes an inherited reference and
	// resets the default binding mode.
	if inh := pi.bindingMode; inh.Yes && patPinned == inh.Pinned {
		inhMut := inh.Mutability
		switch pi.refPatMatchesInheritedRef(fcx.spanEdition(pat.Span)) {
		case eatOuter:
			if patMutbl > inhMut {
				base.Bugf("typeck: cannot match inherited `&` with `&mut` pattern at %v", pat.Span)
			}
			pi.bindingMode = hir.ByRefNo
			fcx.results.SkippedRefPats().Insert(pat.HirId)
			fcx.checkPat(inner, expected, pi)
			return expected
		case eatInner:
			if expected.Kind() == ty.Ref && patMutbl <= hir.Mutability(expected.Mutbl()) {
				// Match the reference type; keep the inherited reference.
				capM := min(hir.Mutability(expected.Mutbl()), pi.maxRefMutbl.asMutbl())
				pi.bindingMode = pi.bindingMode.CapRefMutability(capM)
			} else {
				// Fall back to matching the inherited reference.
				if patMutbl > inhMut {
					base.Bugf("typeck: cannot match inherited `&` with `&mut` pattern at %v", pat.Span)
				}
				pi.bindingMode = hir.ByRefNo
				fcx.results.SkippedRefPats().Insert(pat.HirId)
				fcx.checkPat(inner, expected, pi)
				return expected
			}
		case eatBothConsiderInherited:
			pi.bindingMode = hir.ByRefNo
			if expected.Kind() == ty.Ref {
				if patMutbl == hir.Mut && inhMut == hir.Mut {
					// A `&mut` pattern matches a reference of any
					// mutability when the inherited reference is `&mut`.
					fcx.checkPat(inner, expected.Elem(), pi)
					return expected
				}
			} else {
				// Only the inherited reference can be matched.
				if patMutbl > inhMut {
					base.Bugf("typeck: cannot match inherited `&` with `&mut` pattern at %v", pat.Span)
				}
				fcx.results.SkippedRefPats().Insert(pat.HirId)
				fcx.checkPat(inner, expected, pi)
				return expected
			}
		case eatBoth:
			// Stable Rust resets the binding mode; a non-reference expected
			// type is an error below.
			pi.bindingMode = hir.ByRefNo
		}
	}

	fcx.checkDereferenceable(pat.Span, expected, inner)
	var refTy, innerTy *ty.Ty
	rTy, rPinned, rMutbl, ok := maybePinnedRef(expected)
	if ok && ((refPatMatchesMutRef && rMutbl >= patMutbl) || rMutbl == patMutbl) && patPinned == rPinned {
		// Take the inner type from expected to avoid needless variables.
		if rMutbl == hir.Not {
			pi.maxRefMutbl = mutblCapNot
		}
		if rPinned == hir.Pinned {
			pi.maxPinnedness = pinnednessCapPinned
		}
		refTy, innerTy = expected, rTy
	} else {
		innerTy = fcx.infcx.NextTyVar(inner.Span)
		refTy = fcx.newRefTy(pat.Span, patPinned, patMutbl, innerTy)
		fcx.demandEqtype(pat.Span, expected, refTy)
	}
	fcx.checkPat(inner, innerTy, pi)
	return refTy
}

// checkDereferenceable rejects binding a trait object by value through a
// `&`/box pattern (rustc check_dereferenceable).
func (fcx *FnCtxt) checkDereferenceable(span base.Span, expected *ty.Ty, inner *hir.Pat) {
	if _, ok := inner.Kind.(*hir.PatBinding); !ok {
		return
	}
	if pointee, ok := fcx.shallowResolve(expected).BuiltinDeref(true); ok && pointee.Kind() == ty.Dynamic {
		base.Bugf("typeck: type %v cannot be dereferenced at %v", expected, span)
	}
}

// checkPatSlice checks a slice pattern `[before.., slice, after..]`
// against an array or slice type; an irrefutable pattern without `..`
// infers an array type for an unknown expected type (rustc
// check_pat_slice).
func (fcx *FnCtxt) checkPatSlice(span base.Span, before []*hir.Pat, slice *hir.Pat, after []*hir.Pat, expected *ty.Ty, pi patInfo) *ty.Ty {
	expected = fcx.deeplyResolveIgnoringRegionsWithObligations(expected)
	irrefutable := pi.decl != nil && !pi.decl.letExpr && pi.decl.els == nil
	if irrefutable && expected.IsTyVar() && slice == nil {
		arr := ty.NewArrayUsize(fcx.infcx.NextTyVar(span), uint64(len(before)))
		fcx.demandEqtype(span, expected, arr)
	}
	expected = fcx.structurallyResolveType(span, expected)

	var elemTy, sliceTy, inferred *ty.Ty
	switch expected.Kind() {
	case ty.Array:
		elemTy = expected.Elem()
		minLen := uint64(len(before) + len(after))
		sliceTy, inferred = fcx.checkArrayPatLen(span, elemTy, expected, slice, expected.ArrayLen(), minLen)
	case ty.Slice:
		elemTy, sliceTy, inferred = expected.Elem(), expected, expected
	default:
		base.Bugf("typeck: expected an array or slice, found %v at %v", expected, span)
	}
	for _, p := range before {
		fcx.checkPat(p, elemTy, pi)
	}
	if slice != nil {
		fcx.checkPat(slice, sliceTy, pi)
	}
	for _, p := range after {
		fcx.checkPat(p, elemTy, pi)
	}
	return inferred
}

// checkArrayPatLen checks the length of an array pattern of minLen fixed
// elements against the array type arrTy and returns the type of the `..`
// subpattern (nil without one) and the possibly inferred array type
// (rustc check_array_pat_len).
func (fcx *FnCtxt) checkArrayPatLen(span base.Span, elemTy, arrTy *ty.Ty, slice *hir.Pat, length *ty.Const, minLen uint64) (*ty.Ty, *ty.Ty) {
	if n, ok := fcx.tryStructurallyResolveConst(span, length).TryToTargetUsize(); ok {
		if slice == nil {
			if minLen != n {
				base.Bugf("typeck: pattern requires %d elements but array has %d at %v", minLen, n, span)
			}
			return nil, arrTy
		}
		if n < minLen {
			base.Bugf("typeck: pattern requires at least %d elements but array has %d at %v", minLen, n, span)
		}
		return ty.NewArrayUsize(elemTy, n-minLen), arrTy
	}
	if slice == nil {
		// Infer the array length from the fixed-length pattern.
		updated := ty.NewArrayUsize(elemTy, minLen)
		fcx.demandEqtype(span, updated, arrTy)
		return nil, updated
	}
	base.Bugf("typeck: cannot pattern-match on an array without a fixed length at %v", span)
	return nil, nil
}
