package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/ty"
)

// Value paths: instantiate_value_path and
// resolve_ty_and_res_fully_qualified_call of rustc's fn_ctxt/_impl.rs.

// instantiateValuePath instantiates the value path `segments` resolved to
// res (selfTy is the qself of a type-relative path, nil otherwise),
// records its generic args and returns its type and final resolution
// (rustc instantiate_value_path).
func (fcx *FnCtxt) instantiateValuePath(segments []*hir.PathSegment, selfTy *LoweredTy, res hir.Res, span, pathSpan base.Span, id hir.HirId) (*ty.Ty, hir.Res) {
	tcx := fcx.tcx
	var rawSelf *ty.Ty
	if selfTy != nil {
		rawSelf = selfTy.Raw
	}

	var genericSegments []collect.GenericPathSegment
	switch res.Kind {
	case hir.ResLocal, hir.ResSelfCtor:
	case hir.ResDef:
		genericSegments = collect.ProbeGenericPathSegments(fcx, segments, rawSelf, res.Def, res.DefId, span)
	default:
		base.Bugf("typeck: instantiate_value_path on %v at %v", res, span)
	}

	// userSelfTy: the impl and qself type to unify for `Foo<T>::method`
	// with an inherent method, or an enum variant through an alias.
	var userImpl base.DefId
	var userSelfTy *ty.Ty
	if res.Kind == hir.ResDef {
		switch {
		case res.Def.Tag == base.DefCtor && res.Def.CtorOf == base.CtorOfVariant && selfTy != nil:
			adt := fcx.ProbeAdt(span, selfTy.Normalized)
			if adt == nil {
				base.Bugf("typeck: variant ctor with non-ADT self type %v", selfTy.Normalized)
			}
			userImpl, userSelfTy = adt.Did, selfTy.Raw
		case res.Def.Tag == base.DefAssocFn || res.Def.Tag == base.DefAssocConst:
			item := tcx.AssociatedItem(res.DefId)
			if item.Container != ty.ContainerTrait && len(segments) == 1 && selfTy != nil {
				userImpl, userSelfTy = tcx.Parent(res.DefId), selfTy.Raw
			}
		}
	}

	if res.Kind == hir.ResLocal {
		t := fcx.localTy(span, res.LocalHirId())
		return fcx.normalizeTy(span, t), res
	}

	hasSelf := len(genericSegments) > 0 && tcx.GenericsOf(genericSegments[len(genericSegments)-1].Def).HasSelf

	var implicitArgs ty.GenericArgs
	hasImplicit := false
	switch {
	case res.Kind == hir.ResDef && res.Def.Tag == base.DefConstParam:
		// The type of a const parameter is in the environment of the
		// parameter itself: use the identity args of its owner.
		implicitArgs, hasImplicit = tcx.IdentityArgs(tcx.Parent(res.DefId)), true
	case res.Kind == hir.ResSelfCtor:
		impl := res.DefId
		lt := fcx.loweredTyFromRaw(span, tcx.TypeOf(impl))
		adt := fcx.ProbeAdt(span, lt.Normalized)
		if adt == nil || !adt.HasCtor() {
			base.Bugf("typeck: the `Self` constructor can only be used with tuple or unit structs (%v)", span)
		}
		v := adt.NonEnumVariant()
		ctor, _ := v.CtorDefId()
		res = hir.DefRes(hir.CtorDefKind(base.CtorOfStruct, v.CtorKind), ctor)
		// user_args_for_adt
		switch {
		case lt.Raw.Kind() == ty.Adt:
			implicitArgs = lt.Raw.Args()
		case lt.Normalized.Kind() == ty.Adt:
			implicitArgs = lt.Normalized.Args()
			userImpl, userSelfTy = lt.Normalized.AdtDef().Did, lt.Raw
		default:
			base.Bugf("typeck: non-adt type %v", lt.Raw)
		}
		hasImplicit = true
	}
	def := res.DefId

	args := implicitArgs
	if !hasImplicit {
		ctx := &ctorGenericArgsCtxt{fcx: fcx, span: span, genericSegments: genericSegments, segments: segments}
		args = collect.LowerGenericArgs(fcx, def, nil, hasSelf, rawSelf, ctx)
	}

	// Normalize only after registering type annotations.
	args = normalizeIn(fcx, span, args)
	fcx.addRequiredObligationsForHir(span, def, args, id)

	tyInst := fcx.normalizeTy(span, tcx.TypeOfInstantiated(def, args))

	if userSelfTy != nil {
		// For `Foo<T>::method` with an inherent method (or a variant
		// through an alias), unify the written self type with the impl
		// type to infer the impl's parameters.
		implTy := fcx.normalizeTy(span, tcx.TypeOfInstantiated(userImpl, args))
		st := fcx.normalizeTy(span, userSelfTy)
		obls, err := fcx.at(fcx.misc(span)).Eq(infer.DefineOpaqueTypes(true), implTy, st)
		if err != nil {
			base.Bugf("typeck: instantiate_value_path: (UFCS) %v was a subtype of %v but now is not?", st, implTy)
		}
		fcx.registerPredicates(obls)
	}

	fcx.writeArgs(id, args)
	return tyInst, res
}

// ctorGenericArgsCtxt supplies the written generic args of each segment of
// a value path (rustc CtorGenericArgsCtxt).
type ctorGenericArgsCtxt struct {
	fcx             *FnCtxt
	span            base.Span
	genericSegments []collect.GenericPathSegment
	segments        []*hir.PathSegment
}

func (c *ctorGenericArgsCtxt) ArgsForDefId(def base.DefId) (*hir.GenericArgs, bool) {
	for _, gs := range c.genericSegments {
		if gs.Def == def {
			seg := c.segments[gs.Index]
			return seg.Args, seg.InferArgs
		}
	}
	return nil, true
}

func (c *ctorGenericArgsCtxt) ProvidedKind(preceding []ty.GenericArg, param *ty.GenericParamDef, arg hir.GenericArg) ty.GenericArg {
	fcx := c.fcx
	switch a := arg.(type) {
	case *hir.Ty:
		if param.Kind == ty.TypeParamKind {
			return ty.TypeArg(fcx.lowerTy(a).Raw)
		}
	case *hir.InferArg:
		if param.Kind == ty.TypeParamKind {
			return ty.TypeArg(fcx.lowerTy(a.ToTy()).Raw)
		}
		return ty.ConstArg(fcx.CtInfer(param, a.Span))
	case *hir.ConstArg:
		if param.Kind == ty.ConstParamKind {
			t := ty.Instantiate(fcx.tcx.TypeOf(param.Def), ty.NewArgs(preceding...))
			return ty.ConstArg(fcx.lowerConstArg(a, t))
		}
	}
	base.Bugf("typeck: mismatched generic argument %T for parameter %s", arg, param.Name)
	return ty.GenericArg{}
}

func (c *ctorGenericArgsCtxt) InferredKind(preceding []ty.GenericArg, param *ty.GenericParamDef, inferArgs bool) ty.GenericArg {
	tcx := c.fcx.tcx
	if !inferArgs {
		if d, ok := tcx.ParamDefault(param); ok {
			return ty.Instantiate(d, ty.NewArgs(preceding...))
		}
	}
	return c.fcx.infcx.VarForDef(c.span, param)
}

// resolveTyAndResFullyQualifiedCall resolves a value qpath: resolved paths
// return their resolution; type-relative paths `<T>::name` are resolved
// through method lookup and recorded as type-dependent defs (rustc
// resolve_ty_and_res_fully_qualified_call).
func (fcx *FnCtxt) resolveTyAndResFullyQualifiedCall(qpath hir.QPath, id hir.HirId, span base.Span) (hir.Res, *LoweredTy, []*hir.PathSegment) {
	switch q := qpath.(type) {
	case *hir.QPathResolved:
		var lt *LoweredTy
		if q.QSelf != nil {
			l := fcx.lowerTy(q.QSelf)
			lt = &l
		}
		return q.Path.Res, lt, q.Path.Segments
	case *hir.QPathTypeRelative:
		// Not fcx.lowerTy: the WF obligation is registered below.
		raw := collect.LowerTy(fcx, q.QSelf)
		lt := fcx.loweredTyFromRaw(span, raw)
		fcx.registerWfObligation(ty.TypeArg(lt.Raw), q.QSelf.Span)
		fcx.selectObligationsWherePossible()
		segs := []*hir.PathSegment{q.Segment}
		if d, ok := fcx.results.TypeDependentDef(id); ok {
			return hir.DefRes(d.Kind, d.DefId), &lt, segs
		}
		kind, def := fcx.resolveFullyQualifiedCall(span, q.Segment.Ident, lt.Normalized, q.QSelf.Span, id)
		fcx.writeResolution(id, kind, def)
		return hir.DefRes(kind, def), &lt, segs
	}
	base.Bugf("typeck: unexpected QPath %T", qpath)
	return hir.Res{}, nil, nil
}
