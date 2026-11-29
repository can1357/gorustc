package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/coerce_pointee.rs.

// expandDerivingCoercePointee derives CoercePointee for a smart pointer
// struct: impls of CoercePointeeValidated, DispatchFromDyn and
// CoerceUnsized, the latter two with the `#[pointee]` type parameter `T`
// unsized to a new parameter `__S`.
func expandDerivingCoercePointee(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), _ bool) error {
	d := &nonGenericPointeeDetector{}
	d.VisitItem(d, item)
	if d.err != nil {
		return d.err
	}

	st, ok := item.Kind.(*syntax.ItemStruct)
	if !ok {
		return errorf(span, "`CoercePointee` can only be derived on `struct`s with `#[repr(transparent)]`")
	}
	if st.Data.Kind == syntax.VariantUnit || len(st.Data.Fields) == 0 {
		return errorf(span, "`CoercePointee` can only be derived on `struct`s with at least one field")
	}
	nameIdent, generics := st.Ident, &st.Generics

	selfParams := make([]syntax.GenericArg, len(generics.Params))
	for i, p := range generics.Params {
		selfParams[i] = genericParamToArg(cx, p, p.Span())
	}
	type typeParam struct {
		idx       int
		span      base.Span
		isPointee bool
	}
	var typeParams []typeParam
	for idx, p := range generics.Params {
		if _, ok := p.Kind.(*syntax.GenericParamType); ok {
			typeParams = append(typeParams, typeParam{idx, p.Span(), containsAttrName(p.Attrs, "pointee")})
		}
	}

	var pointeeParamIdx int
	switch len(typeParams) {
	case 0:
		return errorf(span, "`CoercePointee` can only be derived on `struct`s that are generic over at least one type")
	case 1:
		// The only type parameter is the pointee, marked or not.
		pointeeParamIdx = typeParams[0].idx
	default:
		var pointees []typeParam
		for _, tp := range typeParams {
			if tp.isPointee {
				pointees = append(pointees, tp)
			}
		}
		switch len(pointees) {
		case 0:
			return errorf(span, "exactly one generic type parameter must be marked as `#[pointee]` to derive `CoercePointee` traits")
		case 1:
			pointeeParamIdx = pointees[0].idx
		default:
			return errorf(pointees[0].span, "only one type parameter can be marked as `#[pointee]` when deriving `CoercePointee` traits")
		}
	}

	// The type of `self`.
	selfType := cx.TyPath(cx.PathAll(span, []base.Ident{nameIdent}, cloneGenericArgList(selfParams)))

	attrs := []*syntax.Attribute{cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenAutomaticallyDerived})}
	// The validity assertion, checked later by coherence.
	push(cx.ItemTraitImpl(span, CloneAttrs(attrs), genericsWithoutDefaults(generics), syntax.Safety{}, false,
		cx.TraitRef(cx.StdPath(span, "marker", "CoercePointeeValidated")), CloneTy(selfType), nil))
	addImplBlock := func(g syntax.Generics, traitSymbol string, traitArgs []syntax.GenericArg) {
		traitRef := cx.TraitRef(cx.StdPathAll(span, []string{"ops", traitSymbol}, traitArgs))
		push(cx.ItemTraitImpl(span, CloneAttrs(attrs), g, syntax.Safety{}, false, traitRef, CloneTy(selfType), nil))
	}

	// `Self` with the pointee replaced by `__S`: `MyType<'a, __S>`.
	sTy := cx.TyName(span, "__S")
	altSelfParams := selfParams
	altSelfParams[pointeeParamIdx] = CloneTy(sTy)
	altSelfType := cx.TyPath(cx.PathAll(span, []base.Ident{nameIdent}, altSelfParams))

	// Add `Unsize<__S>` to the bounds of the pointee.
	implGenerics := CloneGenerics(generics)
	pointeeTyIdent := generics.Params[pointeeParamIdx].Ident
	pointee := implGenerics.Params[pointeeParamIdx]
	selfBounds := make([]syntax.GenericBound, len(pointee.Bounds))
	for i, b := range pointee.Bounds {
		selfBounds[i] = CloneGenericBound(b)
	}
	if !containsMaybeSizedBound(selfBounds) && !containsMaybeSizedBoundOnPointee(generics.WhereClause.Predicates, pointeeTyIdent.Name) {
		return errorf(pointeeTyIdent.Span, "`derive(CoercePointee)` requires `%s` to be marked `?Sized`", pointeeTyIdent.Name)
	}
	unsize := cx.StdPathAll(span, []string{"marker", "Unsize"}, []syntax.GenericArg{CloneTy(sTy)})
	pointee.Bounds = append(pointee.Bounds, cx.TraitBound(unsize, false))
	// `#[pointee]` is not recognized outside the derive.
	kept := pointee.Attrs[:0]
	for _, a := range pointee.Attrs {
		if !a.HasName("pointee") {
			kept = append(kept, a)
		}
	}
	pointee.Attrs = kept

	// For every bound of another parameter that mentions the pointee, add
	// the same bound with `__S` in its place. Defaults are dropped.
	for idx, param := range implGenerics.Params {
		switch k := param.Kind.(type) {
		case *syntax.GenericParamConst:
			k.Default = nil
		case *syntax.GenericParamType:
			k.Default = nil
		}
		if idx == pointeeParamIdx {
			continue
		}
		for _, b := range generics.Params[idx].Bounds {
			bound := CloneGenericBound(b)
			s := &typeSubstitution{fromName: pointeeTyIdent.Name, toTy: sTy}
			s.VisitParamBound(s, bound, syntax.BoundKindBound)
			if s.rewritten {
				param.Bounds = append(param.Bounds, bound)
			}
		}
	}

	// `__S` gets the bounds of the pointee with `__S` substituted.
	{
		s := &typeSubstitution{fromName: pointeeTyIdent.Name, toTy: sTy}
		for _, b := range selfBounds {
			s.VisitParamBound(s, b, syntax.BoundKindBound)
		}
	}

	// Where predicates that mention the pointee are repeated with `__S`.
	for _, predicate := range generics.WhereClause.Predicates {
		bp, ok := predicate.Kind.(*syntax.WhereBoundPredicate)
		if !ok {
			continue
		}
		s := &typeSubstitution{fromName: pointeeTyIdent.Name, toTy: sTy}
		kind := CloneWherePredicate(&syntax.WherePredicate{Kind: bp}).Kind.(*syntax.WhereBoundPredicate)
		s.visitWhereBoundPredicate(kind)
		if s.rewritten {
			implGenerics.WhereClause.Predicates = append(implGenerics.WhereClause.Predicates, &syntax.WherePredicate{
				Attrs: CloneAttrs(predicate.Attrs),
				Kind:  kind,
				Span:  predicate.Span,
			})
		}
	}

	extraParam := cx.TyParam(ident("__S", span), selfBounds, nil)
	implGenerics.Params = append(implGenerics.Params[:pointeeParamIdx+1],
		append([]*syntax.GenericParam{extraParam}, implGenerics.Params[pointeeParamIdx+1:]...)...)

	addImplBlock(CloneGenerics(&implGenerics), "DispatchFromDyn", []syntax.GenericArg{CloneTy(altSelfType)})
	addImplBlock(implGenerics, "CoerceUnsized", []syntax.GenericArg{altSelfType})
	return nil
}

// cloneGenericArgList deep-copies generic arguments.
func cloneGenericArgList(args []syntax.GenericArg) []syntax.GenericArg {
	out := make([]syntax.GenericArg, len(args))
	for i, a := range args {
		switch a := a.(type) {
		case *syntax.Lifetime:
			out[i] = CloneLifetime(a)
		case *syntax.Ty:
			out[i] = CloneTy(a)
		case *syntax.AnonConst:
			out[i] = CloneAnonConst(a)
		}
	}
	return out
}

// containsMaybeSizedBoundOnPointee is rustc's
// `contains_maybe_sized_bound_on_pointee`.
func containsMaybeSizedBoundOnPointee(predicates []*syntax.WherePredicate, pointee string) bool {
	for _, p := range predicates {
		bp, ok := p.Kind.(*syntax.WhereBoundPredicate)
		if !ok {
			continue
		}
		if name, ok := tySimplePath(bp.BoundedTy); ok && name == pointee && containsMaybeSizedBound(bp.Bounds) {
			return true
		}
	}
	return false
}

// containsMaybeSizedBound reports whether bounds contain `?Sized`.
func containsMaybeSizedBound(bounds []syntax.GenericBound) bool {
	for _, b := range bounds {
		if t, ok := b.(*syntax.PolyTraitRef); ok && t.Modifiers.Polarity.Kind == syntax.BoundMaybe && isSizedMarker(&t.TraitRef.Path) {
			return true
		}
	}
	return false
}

// isSizedMarker is rustc's `is_sized_marker`: `Sized`,
// `core::marker::Sized` or `std::marker::Sized`, optionally global.
func isSizedMarker(path *syntax.Path) bool {
	segs := path.Segments
	is := func(segs []syntax.PathSegment, names ...string) bool {
		if len(segs) != len(names) {
			return false
		}
		for i := range segs {
			if segs[i].Ident.Name != names[i] {
				return false
			}
		}
		return true
	}
	if path.IsGlobal() {
		return is(segs[1:], "core", "marker", "Sized") || is(segs[1:], "std", "marker", "Sized")
	}
	return is(segs, "core", "marker", "Sized") || is(segs, "std", "marker", "Sized") ||
		(len(segs) == 1 && segs[0].Args == nil && segs[0].Ident.Name == "Sized")
}

// typeSubstitution is rustc's TypeSubstitution: replaces the simple path
// type fromName by toTy, recording whether it did.
type typeSubstitution struct {
	syntax.DefaultMutVisitor
	fromName  string
	toTy      *syntax.Ty
	rewritten bool
}

func (s *typeSubstitution) VisitTy(v syntax.MutVisitor, ty *syntax.Ty) {
	if name, ok := tySimplePath(ty); ok && name == s.fromName {
		*ty = *CloneTy(s.toTy)
		s.rewritten = true
		return
	}
	syntax.MutWalkTy(v, ty)
}

// visitWhereBoundPredicate is TypeSubstitution's
// `visit_where_predicate_kind` for a bound predicate.
func (s *typeSubstitution) visitWhereBoundPredicate(bp *syntax.WhereBoundPredicate) {
	var params []*syntax.GenericParam
	for _, p := range bp.BoundGenericParams {
		params = s.FlatMapGenericParam(s, p, params)
	}
	bp.BoundGenericParams = params
	s.VisitTy(s, bp.BoundedTy)
	for _, b := range bp.Bounds {
		s.VisitParamBound(s, b, syntax.BoundKindBound)
	}
}

// nonGenericPointeeDetector is rustc's DetectNonGenericPointeeAttr:
// `#[pointee]` is only allowed on type parameters.
type nonGenericPointeeDetector struct {
	syntax.DefaultVisitor
	err error
}

func (d *nonGenericPointeeDetector) VisitAttribute(_ syntax.Visitor, a *syntax.Attribute) {
	if a.HasName("pointee") && d.err == nil {
		d.err = errorf(a.Span, "the `#[pointee]` attribute may only be used on generic parameters")
	}
}

func (d *nonGenericPointeeDetector) VisitGenericParam(_ syntax.Visitor, p *syntax.GenericParam) {
	e := &pointeeAttrRejecter{}
	switch k := p.Kind.(type) {
	case *syntax.GenericParamType:
		// A default may contain a block expression defining types whose
		// parameters carry `#[pointee]`.
		if k.Default != nil {
			e.VisitTy(e, k.Default)
		}
	default:
		syntax.WalkGenericParam(e, p)
	}
	if d.err == nil {
		d.err = e.err
	}
}

func (d *nonGenericPointeeDetector) VisitTy(_ syntax.Visitor, t *syntax.Ty) {
	e := &pointeeAttrRejecter{}
	e.VisitTy(e, t)
	if d.err == nil {
		d.err = e.err
	}
}

// pointeeAttrRejecter is rustc's AlwaysErrorOnGenericParam.
type pointeeAttrRejecter struct {
	syntax.DefaultVisitor
	err error
}

func (e *pointeeAttrRejecter) VisitAttribute(_ syntax.Visitor, a *syntax.Attribute) {
	if a.HasName("pointee") && e.err == nil {
		e.err = errorf(a.Span, "the `#[pointee]` attribute may only be used on generic parameters")
	}
}
