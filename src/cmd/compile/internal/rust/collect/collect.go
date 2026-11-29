package collect

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Item collection providers (rustc_hir_analysis/src/collect.rs,
// rustc_const_eval fn_queries.rs, rustc_ty_utils asyncness).

func init() { providers = append(providers, provideCore) }

func provideCore() {
	middle.GenericsOfQuery.Provide(genericsOf)
	middle.PredicatesOfQuery.Provide(predicatesOf)
	middle.ExplicitPredicatesOfQuery.Provide(explicitPredicatesOf)
	traitExplicitPredicatesAndBoundsQuery.Provide(traitExplicitPredicatesAndBounds)
	middle.ExplicitSuperPredicatesOfQuery.Provide(explicitSuperPredicatesOf)
	middle.ExplicitImpliedPredicatesOfQuery.Provide(explicitImpliedPredicatesOf)
	middle.ExplicitSupertraitsContainingAssocItemQuery.Provide(explicitSupertraitsContainingAssocItem)
	middle.TypeParamPredicatesQuery.Provide(typeParamPredicates)
	middle.ExplicitItemBoundsQuery.Provide(explicitItemBounds)
	middle.ExplicitItemSelfBoundsQuery.Provide(explicitItemSelfBounds)
	middle.ItemBoundsQuery.Provide(itemBounds)
	middle.ItemSelfBoundsQuery.Provide(itemSelfBounds)
	middle.ItemNonSelfBoundsQuery.Provide(itemNonSelfBounds)
	middle.TypeOfQuery.Provide(typeOf)
	middle.ConstParamDefaultQuery.Provide(constParamDefault)
	middle.FnSigQuery.Provide(fnSig)
	middle.AdtDefQuery.Provide(adtDef)
	middle.TraitDefQuery.Provide(traitDef)
	middle.ImplTraitHeaderQuery.Provide(implTraitHeader)
	middle.ConstnessQuery.Provide(constness)
	middle.AsyncnessQuery.Provide(asyncness)
	middle.CoroutineKindQuery.Provide(coroutineKind)
	middle.CoroutineForClosureQuery.Provide(coroutineForClosure)
	middle.AssociatedItemDefIdsQuery.Provide(associatedItemDefIds)
	middle.AssociatedItemQuery.Provide(associatedItem)
	middle.AssociatedItemsQuery.Provide(associatedItems)
	middle.ImplItemImplementorIdsQuery.Provide(implItemImplementorIds)
	middle.AssociatedTypesForImplTraitsInTraitOrImplQuery.Provide(associatedTypesForImplTraitsInTraitOrImpl)
	middle.DefaultnessQuery.Provide(defaultness)
	middle.OpaqueTypesDefinedByQuery.Provide(opaqueTypesDefinedBy)
	middle.NestedBodiesWithinQuery.Provide(nestedBodiesWithin)
	rpititOnceQuery.Provide(func(*middle.Ctxt, base.DefId) *rpititOnce { return &rpititOnce{} })
}

// ---- fn_sig ----

func fnSig(tcx *middle.Ctxt, def base.DefId) *ty.FnSig {
	id := tcx.LocalDefIdToHirId(def)
	icx := NewItemCtxt(tcx, def)
	switch n := tcx.HirNode(id).(type) {
	case *hir.Item:
		if f, ok := n.Kind.(*hir.ItemFn); ok {
			return lowerFnSigNoInferRet(icx, id, &f.Sig, f.Generics)
		}
	case *hir.TraitItem:
		if f, ok := n.Kind.(*hir.TraitItemFn); ok {
			if f.Trait.Provided {
				return lowerFnSigNoInferRet(icx, id, &f.Sig, n.Generics)
			}
			return LowerFnTy(icx, id, f.Sig.Header.SafetyOf(), f.Sig.Header.Abi, f.Sig.Decl, n.Generics, nil)
		}
	case *hir.ImplItem:
		if f, ok := n.Kind.(*hir.ImplItemFn); ok {
			if n.ImplKind.Trait {
				return LowerFnTy(icx, id, f.Sig.Header.SafetyOf(), f.Sig.Header.Abi, f.Sig.Decl, n.Generics, nil)
			}
			return lowerFnSigNoInferRet(icx, id, &f.Sig, n.Generics)
		}
	case *hir.ForeignItem:
		if f, ok := n.Kind.(*hir.ForeignItemFn); ok {
			abi := tcx.HirGetForeignAbi(id)
			return LowerFnTy(icx, id, f.Sig.Header.SafetyOf(), abi, f.Sig.Decl, nil, nil)
		}
	case *hir.VariantData:
		if n.Kind != hir.VariantTuple {
			break
		}
		adt := tcx.HirGetParentItem(id)
		out := tcx.TypeOf(adt)
		inputs := make([]*ty.Ty, len(n.Fields))
		for i, f := range n.Fields {
			inputs[i] = tcx.TypeOf(f.DefId)
		}
		return ty.NewFnSig(inputs, out, false, ty.Safe, ty.AbiRust)
	case *hir.Expr:
		if _, ok := n.Kind.(*hir.Closure); ok {
			base.Bugf("collect: to get the signature of a closure, use its ClosureArgs, not fn_sig")
		}
	}
	base.Bugf("collect: unexpected node in fn_sig(%s)", tcx.DefPathDebugStr(def))
	return nil
}

func lowerFnSigNoInferRet(icx *ItemCtxt, id hir.HirId, sig *hir.FnSig, g *hir.Generics) *ty.FnSig {
	if o := sig.Decl.Output.Ty; o != nil && o.IsSuggestableInferTy() {
		base.Bugf("collect: the placeholder `_` is not allowed in function signature return types (%v)", o.Span)
	}
	return LowerFnTy(icx, id, sig.Header.SafetyOf(), sig.Header.Abi, sig.Decl, g, nil)
}

// ---- adt_def ----

func adtDef(tcx *middle.Ctxt, def base.DefId) *ty.AdtDef {
	it := tcx.HirExpectItem(def)
	repr := reprOptionsOfDef(tcx, def)
	var kind ty.AdtKind
	var variants []ty.VariantDef
	switch k := it.Kind.(type) {
	case *hir.ItemEnum:
		kind = ty.AdtEnum
		dist := uint32(0)
		for _, v := range k.Def.Variants {
			discr := ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: dist}
			if v.DisrExpr != nil {
				dist = 0
				discr = ty.VariantDiscr{Kind: ty.DiscrExplicit, Def: v.DisrExpr.DefId}
			}
			dist++
			variants = append(variants, lowerVariant(tcx, v.DefId, v.Ident.Name, discr, v.Data, kind, def))
		}
	case *hir.ItemStruct:
		kind = ty.AdtStruct
		variants = []ty.VariantDef{lowerVariant(tcx, base.NoDef, k.Ident.Name, ty.VariantDiscr{Kind: ty.DiscrRelative}, k.Data, kind, def)}
	case *hir.ItemUnion:
		kind = ty.AdtUnion
		variants = []ty.VariantDef{lowerVariant(tcx, base.NoDef, k.Ident.Name, ty.VariantDiscr{Kind: ty.DiscrRelative}, k.Data, kind, def)}
	default:
		base.Bugf("collect: %s is not an ADT", tcx.DefPathDebugStr(def))
	}
	var flags ty.AdtFlags
	if kind == ty.AdtEnum && tcx.HasAttr(def, "non_exhaustive") {
		flags |= ty.AdtIsVariantListNonExhaustive
	}
	if tcx.HasAttr(def, "pin_v2") {
		flags |= ty.AdtIsPinProject
	}
	if tcx.HasAttr(def, "fundamental") {
		flags |= ty.AdtIsFundamental
	}
	if l, ok := tcx.AsLangItem(def); ok {
		switch l {
		case middle.LangItemPhantomData:
			flags |= ty.AdtIsPhantomData
		case middle.LangItemOwnedBox:
			flags |= ty.AdtIsBox
		case middle.LangItemManuallyDrop:
			flags |= ty.AdtIsManuallyDrop
		case middle.LangItemMaybeDangling:
			flags |= ty.AdtIsMaybeDangling
		case middle.LangItemUnsafeCell:
			flags |= ty.AdtIsUnsafeCell
		case middle.LangItemUnsafePinned:
			flags |= ty.AdtIsUnsafePinned
		case middle.LangItemPin:
			flags |= ty.AdtIsPin
		case middle.LangItemFieldRepresentingType:
			flags |= ty.AdtIsFieldRepresentingType
		}
	}
	return ty.NewAdtDef(def, kind, variants, repr, flags)
}

// reprOptionsOfDef is rustc repr_options_of_def. The field shuffle seed
// (only used by -Zrandomize-layout) is 0.
func reprOptionsOfDef(tcx *middle.Ctxt, def base.DefId) ty.ReprOptions {
	r, _ := ParseRepr(tcx.Attrs(def))
	if tcx.IsLangItem(def, middle.LangItemOwnedBox) {
		r.Flags |= ty.ReprLinear
	}
	return r
}

func lowerVariant(tcx *middle.Ctxt, variant base.DefId, name string, discr ty.VariantDiscr, d *hir.VariantData, kind ty.AdtKind, parent base.DefId) ty.VariantDef {
	fields := make([]ty.FieldDef, len(d.Fields))
	for i, f := range d.Fields {
		fd := ty.FieldDef{Did: f.DefId, Name: f.Ident.Name, Vis: tcx.Visibility(f.DefId), Safety: lowerSafety(f.Safety), Value: base.NoDef}
		if f.Default != nil {
			fd.Value = f.Default.DefId
		}
		fields[i] = fd
	}
	v := ty.VariantDef{Name: name, Discr: discr, Fields: fields, CtorDef: base.NoDef}
	if variant.IsValid() {
		v.Def = variant
	} else {
		v.Def = parent
	}
	if k, ok := d.CtorKind(); ok {
		v.HasCtor, v.CtorKind, v.CtorDef = true, k, d.CtorDef
	}
	v.FieldListNonExhaustive = (kind == ty.AdtStruct && tcx.HasAttr(parent, "non_exhaustive")) ||
		(variant.IsValid() && tcx.HasAttr(variant, "non_exhaustive"))
	return v
}

// ---- trait_def ----

func traitDef(tcx *middle.Ctxt, def base.DefId) *ty.TraitDef {
	it := tcx.HirExpectItem(def)
	td := &ty.TraitDef{Def: def}
	isAlias := false
	switch k := it.Kind.(type) {
	case *hir.ItemTrait:
		td.Constness = lowerConstness(k.Constness)
		td.HasAutoImpl = k.IsAuto == hir.IsAutoYes
		td.Safety = lowerSafety(k.Safety)
	case *hir.ItemTraitAlias:
		td.Constness = lowerConstness(k.Constness)
		isAlias = true
	default:
		base.Bugf("collect: trait_def of non-trait %s", tcx.DefPathDebugStr(def))
	}
	attrs := tcx.Attrs(def)
	td.ParenSugar = HasAttr(attrs, "rustc_paren_sugar")
	td.IsMarker = !isAlias && HasAttr(attrs, "marker")
	td.IsCoinductive = HasAttr(attrs, "rustc_coinductive") || td.HasAutoImpl
	td.IsFundamental = HasAttr(attrs, "fundamental")
	for _, a := range attrs {
		if !a.HasName("rustc_skip_during_method_dispatch") {
			continue
		}
		l, _ := a.MetaItemList()
		for i := range l {
			switch n, _ := l[i].Name(); n {
			case "array":
				td.SkipArrayDuringMethodDispatch = true
			case "boxed_slice":
				td.SkipBoxedSliceDuringMethodDispatch = true
			}
		}
	}
	switch {
	case HasAttr(attrs, "rustc_allow_lifetime_dependent_specialization"):
		td.SpecializationKind = ty.SpecializationMarker
	case HasAttr(attrs, "rustc_specialization_trait"):
		td.SpecializationKind = ty.SpecializationAlwaysApplicable
	case HasAttr(attrs, "rustc_unsafe_specialization_marker"):
		td.SpecializationKind = ty.SpecializationMarker
	}
	for _, a := range attrs {
		if !a.HasName("rustc_must_implement_one_of") {
			continue
		}
		l, _ := a.MetaItemList()
		for i := range l {
			if n, ok := l[i].Name(); ok {
				td.MustImplementOneOf = append(td.MustImplementOneOf, n)
			}
		}
	}
	td.DenyExplicitImpl = HasAttr(attrs, "rustc_deny_explicit_impl")
	td.ForceDynIncompatible = HasAttr(attrs, "rustc_dyn_incompatible_trait")
	return td
}

// ---- impl headers ----

func implTraitHeader(tcx *middle.Ctxt, def base.DefId) *ty.ImplTraitHeader {
	it := tcx.HirExpectItem(def)
	impl, ok := it.Kind.(*hir.Impl)
	if !ok {
		base.Bugf("collect: impl_trait_header of non-impl %s", tcx.DefPathDebugStr(def))
	}
	if impl.OfTrait == nil {
		return nil
	}
	icx := NewItemCtxt(tcx, def)
	tr := LowerImplTraitRef(icx, impl.OfTrait.TraitRef, tcx.TypeOf(def))
	pol := ty.ImplPositive
	if impl.OfTrait.Polarity == hir.ImplNegative {
		pol = ty.ImplNegative
	}
	return &ty.ImplTraitHeader{
		TraitRef:  tr,
		Polarity:  pol,
		Safety:    lowerSafety(impl.OfTrait.Safety),
		Constness: lowerConstness(impl.Constness),
	}
}

// ---- constness, asyncness, coroutines ----

func constness(tcx *middle.Ctxt, def base.DefId) ty.Constness {
	switch n := tcx.HirNodeByDefId(def).(type) {
	case *hir.VariantData:
		if n.Kind == hir.VariantTuple {
			return ty.ConstnessConst
		}
	case *hir.ForeignItem:
		if _, ok := n.Kind.(*hir.ForeignItemFn); ok {
			return ty.ConstnessNotConst
		}
	case *hir.Expr:
		if c, ok := n.Kind.(*hir.Closure); ok {
			return lowerConstness(c.Constness)
		}
	case *hir.Item:
		switch k := n.Kind.(type) {
		case *hir.Impl:
			return lowerConstness(k.Constness)
		case *hir.ItemFn:
			return lowerConstness(k.Sig.Header.Constness)
		}
	case *hir.ImplItem:
		if f, ok := n.Kind.(*hir.ImplItemFn); ok {
			impl := tcx.Parent(def)
			if n.ImplKind.Trait {
				return tcx.ImplTraitHeader(impl).Constness
			}
			if f.Sig.Header.Constness.IsConst() {
				return ty.ConstnessConst
			}
			return tcx.Constness(impl)
		}
	case *hir.TraitItem:
		if _, ok := n.Kind.(*hir.TraitItemFn); ok {
			if tcx.HasAttr(def, "rustc_non_const_trait_method") {
				return ty.ConstnessNotConst
			}
			return tcx.TraitDef(tcx.Parent(def)).Constness
		}
	}
	base.Bugf("collect: constness of %s, which cannot be const", tcx.DefPathDebugStr(def))
	return 0
}

func asyncness(tcx *middle.Ctxt, def base.DefId) bool {
	sig := hir.NodeFnSig(tcx.HirNodeByDefId(def))
	return sig != nil && sig.Header.IsAsync()
}

// lowerCoroutineKind converts the HIR coroutine kind.
func lowerCoroutineKind(k hir.CoroutineKind) ty.CoroutineKind {
	if !k.Desugared {
		m := ty.Movable
		if k.Mov == hir.Static {
			m = ty.Static
		}
		return ty.CoroutineKind{Tag: ty.PlainCoroutine, Movability: m}
	}
	return ty.CoroutineKind{
		Tag:        ty.DesugaredCoroutine,
		Desugaring: ty.CoroutineDesugaring(k.Desugaring),
		Source:     ty.CoroutineSource(k.Source),
	}
}

func coroutineKind(tcx *middle.Ctxt, def base.DefId) ty.CoroutineKind {
	if e, ok := tcx.HirNodeByDefId(def).(*hir.Expr); ok {
		if c, ok := e.Kind.(*hir.Closure); ok && c.Kind.Tag == hir.ClosureCoroutine {
			return lowerCoroutineKind(c.Kind.Coroutine)
		}
	}
	return ty.CoroutineKind{}
}

func coroutineForClosure(tcx *middle.Ctxt, def base.DefId) base.DefId {
	_, c := tcx.HirExpectClosure(def)
	if c.Kind.Tag != hir.ClosureCoroutineClosure {
		base.Bugf("collect: coroutine_for_closure of a non coroutine-closure")
	}
	inner, ok := tcx.HirBody(c.Body).Value.Kind.(*hir.Closure)
	if !ok || inner.Kind.Tag != hir.ClosureCoroutine {
		base.Bugf("collect: coroutine-closure body is not a coroutine")
	}
	return inner.DefId
}

// ---- const params ----

func constParamDefault(tcx *middle.Ctxt, def base.DefId) *ty.Const {
	p := tcx.HirExpectGenericParam(def)
	k, ok := p.Kind.(*hir.GenericParamConst)
	if !ok || k.Default == nil {
		base.Bugf("collect: const_param_default: expected a const parameter with a default value")
	}
	icx := NewItemCtxt(tcx, tcx.Parent(def))
	return LowerConstArg(icx, k.Default, tcx.TypeOf(def))
}
