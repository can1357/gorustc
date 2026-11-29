package collect

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Predicates of items (rustc collect/clauses_of.rs, formerly
// predicates_of.rs). Outlives predicates do not exist; `[const]` bounds are
// plain trait bounds and const conditions are not computed.

// traitExplicitPredicatesAndBoundsQuery memoizes the where clauses of a
// trait including the bounds on its associated types (rustc
// trait_explicit_clauses_and_bounds).
var traitExplicitPredicatesAndBoundsQuery = middle.NewQuery[base.DefId, *ty.GenericPredicates]("collect_trait_explicit_predicates_and_bounds")

// predSet is an insertion-ordered set of spanned predicates (rustc
// FxIndexSet<(Clause, Span)>).
type predSet struct {
	list []ty.SpannedPredicate
	seen map[ty.SpannedPredicate]bool
}

func (s *predSet) add(ps ...ty.SpannedPredicate) {
	if s.seen == nil {
		s.seen = map[ty.SpannedPredicate]bool{}
	}
	for _, p := range ps {
		if !s.seen[p] {
			s.seen[p] = true
			s.list = append(s.list, p)
		}
	}
}

func predicatesOf(tcx *middle.Ctxt, def base.DefId) *ty.GenericPredicates {
	r := tcx.ExplicitPredicatesOf(def)
	if tcx.IsTrait(def) {
		preds := make([]ty.SpannedPredicate, len(r.Predicates), len(r.Predicates)+1)
		copy(preds, r.Predicates)
		preds = append(preds, ty.SpannedPredicate{Pred: ty.IdentityTraitRef(tcx, def).ToPredicate()})
		return &ty.GenericPredicates{Parent: r.Parent, Predicates: preds}
	}
	return r
}

func explicitPredicatesOf(tcx *middle.Ctxt, def base.DefId) *ty.GenericPredicates {
	if tcx.DefKind(def) == base.DefTrait {
		all := traitExplicitPredicatesAndBoundsQuery.Get(tcx, def)
		identity := tcx.IdentityArgs(def)
		isAssocItemTy := func(t *ty.Ty) bool {
			if t.Kind() != ty.Alias || t.AliasKind() != ty.Projection {
				return false
			}
			a := t.Alias()
			return a.Args == identity && !IsImplTraitInTrait(tcx, a.Def) && tcx.Parent(a.Def) == def
		}
		var kept []ty.SpannedPredicate
		for _, sp := range all.Predicates {
			switch sp.Pred.Kind() {
			case ty.PredTrait:
				if isAssocItemTy(sp.Pred.Trait().SelfTy()) {
					continue
				}
			case ty.PredProjection:
				if isAssocItemTy(sp.Pred.Projection().SelfTy()) {
					continue
				}
			}
			kept = append(kept, sp)
		}
		if len(kept) == len(all.Predicates) {
			return all
		}
		return &ty.GenericPredicates{Parent: all.Parent, Predicates: kept}
	}
	if tcx.DefKind(def) == base.DefAnonConst && tcx.FeatureEnabled(def.Krate, "generic_const_exprs") {
		if param, ok := optConstParamDefaultParamDefId(tcx, tcx.LocalDefIdToHirId(def)); ok {
			return constParamDefaultAnonPredicates(tcx, def, param)
		}
	}
	return gatherExplicitPredicatesOf(tcx, def)
}

// constParamDefaultAnonPredicates returns the predicates of a GCE anon
// const in the default of const parameter param: its generics' parent is
// its item's parent (see constParamDefaultAnonGenerics), so it takes its
// item's predicates here, minus the ConstArgHasType clauses of the
// parameters from param on (rustc explicit_clauses_of, #106994).
func constParamDefaultAnonPredicates(tcx *middle.Ctxt, def, param base.DefId) *ty.GenericPredicates {
	item := tcx.Parent(def)
	pp := tcx.ExplicitPredicatesOf(item)
	idx, ok := tcx.GenericsOf(item).ParamDefIdToIndex[param]
	if !ok {
		base.Bugf("collect: const parameter %s not among its item's own generics", tcx.DefPathDebugStr(param))
	}
	kept := make([]ty.SpannedPredicate, 0, len(pp.Predicates))
	for _, sp := range pp.Predicates {
		if sp.Pred.Kind() == ty.PredConstArgHasType {
			ct, _ := sp.Pred.ConstArgHasType()
			if ct.Kind() != ty.ConstParam {
				base.Bugf("collect: ConstArgHasType of non-parameter const %v in predicates of %s", ct, tcx.DefPathDebugStr(item))
			}
			if ct.ParamConst().Index >= idx {
				continue
			}
		}
		kept = append(kept, sp)
	}
	return &ty.GenericPredicates{Parent: pp.Parent, Predicates: kept}
}

// gatherExplicitPredicatesOf is rustc gather_explicit_clauses_of.
func gatherExplicitPredicatesOf(tcx *middle.Ctxt, def base.DefId) *ty.GenericPredicates {
	if info, ok := optRpititInfo(tcx, def); ok {
		if !info.inImpl {
			fnPreds := tcx.ExplicitPredicatesOf(info.fn)
			return &ty.GenericPredicates{Parent: tcx.Parent(def), Predicates: fnPreds.InstantiateOwn(tcx.IdentityArgs(def))}
		}
		traitItem := tcx.AssociatedItem(def).TraitItem
		impl := tcx.Parent(info.fn)
		tr, _ := tcx.ImplTraitRef(impl)
		args := tcx.IdentityArgs(def).RebaseOnto(tcx, impl, tr.Args)
		return &ty.GenericPredicates{Parent: impl, Predicates: tcx.ExplicitPredicatesOf(traitItem).InstantiateOwn(args)}
	}
	id := tcx.LocalDefIdToHirId(def)
	node := tcx.HirNode(id)
	icx := NewItemCtxt(tcx, def)
	var set predSet
	hg := hir.NodeGenerics(node)
	if hg == nil {
		hg = hir.EmptyGenerics
	}
	var defaultImplTraitRef *ty.TraitRef
	if it, ok := node.(*hir.Item); ok {
		var selfBounds []*hir.PolyTraitRef
		isTrait := false
		switch k := it.Kind.(type) {
		case *hir.Impl:
			if k.OfTrait != nil && k.OfTrait.Defaultness.IsDefault() {
				tr, _ := tcx.ImplTraitRef(def)
				defaultImplTraitRef = &tr
			}
		case *hir.ItemTrait:
			selfBounds, isTrait = k.Bounds, true
		case *hir.ItemTraitAlias:
			selfBounds, isTrait = k.Bounds, true
		}
		if isTrait {
			var bounds []ty.SpannedPredicate
			LowerBounds(icx, ty.Types.SelfParam, selfBounds, &bounds, FilterAllPreds)
			AddImplicitBounds(icx, &bounds, ty.Types.SelfParam, selfBounds, ImpliedBoundsContext{Kind: ImpliedTraitDef, Def: def}, it.Span, true)
			set.add(bounds...)
		}
	}
	g := tcx.GenericsOf(def)
	if defaultImplTraitRef != nil {
		set.add(ty.SpannedPredicate{Pred: defaultImplTraitRef.ToPredicate(), Span: tcx.DefSpan(def)})
	}
	for _, p := range hg.Params {
		switch p.Kind.(type) {
		case *hir.GenericParamType:
			pt := LowerTyParam(tcx, p.DefId)
			var bounds []ty.SpannedPredicate
			AddImplicitBounds(icx, &bounds, pt, nil, ImpliedBoundsContext{Kind: ImpliedTyParam, Def: p.DefId, Where: hg.Predicates}, p.Span, true)
			set.add(bounds...)
		case *hir.GenericParamConst:
			ct := LowerConstParam(tcx, p.DefId)
			set.add(ty.SpannedPredicate{Pred: ty.NewConstArgHasType(ct, tcx.TypeOf(p.DefId)), Span: p.Span})
		}
	}
	for _, wp := range hg.Predicates {
		wherePredicateClauses(icx, wp, &set)
	}
	if tcx.FeatureEnabled(def.Krate, "generic_const_exprs") {
		set.add(constEvaluatablePredicatesOf(tcx, def, id, node, set.list)...)
	}
	preds := set.list
	if it, ok := node.(*hir.Item); ok {
		if impl, ok := it.Kind.(*hir.Impl); ok {
			selfTy := tcx.TypeOf(def)
			var trp *ty.TraitRef
			if impl.OfTrait != nil {
				tr, _ := tcx.ImplTraitRef(def)
				trp = &tr
			}
			setupConstrainingPredicates(tcx, preds, trp, parametersForImpl(tcx, selfTy, trp))
		}
	}
	return &ty.GenericPredicates{Parent: g.Parent, Predicates: preds}
}

// constEvaluatablePredicatesOf returns a ConstEvaluatable clause for every
// anonymous constant in clauses, in the trait ref and self type of an
// impl, and in the signature of a function, in that order (rustc
// const_evaluatable_clauses_of).
func constEvaluatablePredicatesOf(tcx *middle.Ctxt, def base.DefId, id hir.HirId, node hir.Node, clauses []ty.SpannedPredicate) []ty.SpannedPredicate {
	c := &constCollector{tcx: tcx, krate: def.Krate}
	for _, sp := range clauses {
		sp.Pred.VisitWith(c)
	}
	if it, ok := node.(*hir.Item); ok {
		if impl, ok := it.Kind.(*hir.Impl); ok {
			if impl.OfTrait != nil {
				tr, _ := tcx.ImplTraitRef(def)
				tr.VisitWith(c)
			}
			tcx.TypeOf(def).VisitWith(c)
		}
	}
	if tcx.HirFnSigByHirId(id) != nil {
		tcx.FnSig(def).VisitWith(c)
	}
	return c.set.list
}

// constCollector gathers the ConstEvaluatable clauses of the anonymous
// constants it visits (rustc's ConstCollector). It does not look inside the
// arguments of an unevaluated constant.
type constCollector struct {
	tcx   *middle.Ctxt
	krate base.CrateNum
	set   predSet
}

func (c *constCollector) VisitTy(t *ty.Ty) bool {
	if t.Flags()&ty.HasCtProjection == 0 {
		return false
	}
	return ty.SuperVisitTy(c, t)
}

func (c *constCollector) VisitConst(ct *ty.Const) bool {
	if ct.Kind() != ty.ConstUnevaluated {
		return false
	}
	def := ct.Unevaluated().Def
	// Only anonymous constants: an unevaluated const item or associated
	// const in a type is a direct (`type const`) const, for which no
	// evaluatable clause is required. Const parameter defaults are checked
	// where they are instantiated.
	if c.tcx.DefKind(def) != base.DefAnonConst || c.isConstParamDefault(def) {
		return false
	}
	c.set.add(ty.SpannedPredicate{Pred: ty.NewConstEvaluatable(ct), Span: c.tcx.DefSpan(def)})
	return false
}

// isConstParamDefault reports whether anon const def of the item's crate
// is the default of a const parameter (rustc is_const_param_default; rustc
// only knows the HIR of the local crate).
func (c *constCollector) isConstParamDefault(def base.DefId) bool {
	if def.Krate != c.krate {
		return false
	}
	for _, n := range c.tcx.HirParentIter(c.tcx.LocalDefIdToHirId(def)) {
		if _, ok := n.(*hir.ConstArg); ok {
			continue
		}
		if p, ok := n.(*hir.GenericParam); ok {
			_, ok := p.Kind.(*hir.GenericParamConst)
			return ok
		}
		return false
	}
	return false
}

// wherePredicateClauses lowers one where clause (rustc
// where_predicate_clauses).
func wherePredicateClauses(icx *ItemCtxt, wp *hir.WherePredicate, set *predSet) {
	t := lowerTyMaybeReturnTypeNotation(icx, wp.BoundedTy)
	// `where Ty:` keeps Ty around as a WF clause; lifetime-only bounds
	// (`&'a T: 'b`) lower to outlives clauses, which are not modelled.
	if len(wp.Bounds) == 0 && !wp.HasLifetimeBounds && t.Kind() != ty.Param {
		set.add(ty.SpannedPredicate{Pred: ty.NewWellFormed(ty.TypeTerm(t)), Span: wp.BoundedTy.Span})
	}
	var bounds []ty.SpannedPredicate
	LowerBounds(icx, t, wp.Bounds, &bounds, FilterAllPreds)
	set.add(bounds...)
}

// lowerTyMaybeReturnTypeNotation lowers the bounded type of a where clause;
// return type notation (`T::method(..): Send`) is not supported.
func lowerTyMaybeReturnTypeNotation(cx HirTyLowerer, t *hir.Ty) *ty.Ty {
	if p, ok := t.Kind.(*hir.TyPath); ok {
		var seg *hir.PathSegment
		switch q := p.QPath.(type) {
		case *hir.QPathResolved:
			seg = q.Path.LastSegment()
		case *hir.QPathTypeRelative:
			seg = q.Segment
		}
		if seg != nil && seg.Args != nil && seg.Args.Parenthesized == hir.ParenReturnTypeNotation {
			base.Unsupportedf(t.Span, "return type notation in where clauses")
		}
	}
	return LowerTy(cx, t)
}

func traitExplicitPredicatesAndBounds(tcx *middle.Ctxt, def base.DefId) *ty.GenericPredicates {
	if tcx.DefKind(def) != base.DefTrait {
		base.Bugf("collect: trait_explicit_clauses_and_bounds of non-trait")
	}
	return gatherExplicitPredicatesOf(tcx, def)
}

func explicitSuperPredicatesOf(tcx *middle.Ctxt, trait base.DefId) []ty.SpannedPredicate {
	return impliedPredicatesWithFilter(tcx, trait, FilterSelfPreds)
}

func explicitSupertraitsContainingAssocItem(tcx *middle.Ctxt, k middle.TraitAssocName) []ty.SpannedPredicate {
	return impliedPredicatesWithFilter(tcx, k.Trait, PredicateFilter{Kind: FilterSelfTraitThatDefines, AssocName: k.Name})
}

func explicitImpliedPredicatesOf(tcx *middle.Ctxt, trait base.DefId) []ty.SpannedPredicate {
	f := PredicateFilter{Kind: FilterSelfAndAssociatedTypeBounds}
	if tcx.TraitIsAlias(trait) {
		f = FilterAllPreds
	}
	return impliedPredicatesWithFilter(tcx, trait, f)
}

// impliedPredicatesWithFilter lowers a trait's supertrait bounds and the
// where clauses on `Self` (rustc implied_clauses_with_filter).
func impliedPredicatesWithFilter(tcx *middle.Ctxt, trait base.DefId, filter PredicateFilter) []ty.SpannedPredicate {
	it := tcx.HirExpectItem(trait)
	var hg *hir.Generics
	var supers []*hir.PolyTraitRef
	switch k := it.Kind.(type) {
	case *hir.ItemTrait:
		hg, supers = k.Generics, k.Bounds
	case *hir.ItemTraitAlias:
		hg, supers = k.Generics, k.Bounds
	default:
		base.Bugf("collect: super predicates of non-trait %s", tcx.DefPathDebugStr(trait))
	}
	icx := NewItemCtxt(tcx, trait)
	var bounds []ty.SpannedPredicate
	LowerBounds(icx, ty.Types.SelfParam, supers, &bounds, filter)
	AddImplicitBounds(icx, &bounds, ty.Types.SelfParam, supers, ImpliedBoundsContext{Kind: ImpliedTraitDef, Def: trait}, it.Span, true)
	return append(bounds, probeTyParamBoundsInGenerics(icx, hg, trait, filter)...)
}

// probeTyParamBoundsInGenerics lowers the where clauses of hg bounding
// param (all of them for FilterAll, with the implicit parameter bounds)
// (rustc probe_ty_param_bounds_in_generics).
func probeTyParamBoundsInGenerics(icx *ItemCtxt, hg *hir.Generics, param base.DefId, filter PredicateFilter) []ty.SpannedPredicate {
	tcx := icx.tcx
	var bounds []ty.SpannedPredicate
	if filter.Kind == FilterAll {
		for _, p := range hg.Params {
			if _, ok := p.Kind.(*hir.GenericParamType); ok {
				pt := LowerTyParam(tcx, p.DefId)
				AddImplicitBounds(icx, &bounds, pt, nil, ImpliedBoundsContext{Kind: ImpliedTyParam, Def: p.DefId, Where: hg.Predicates}, p.Span, true)
			}
		}
	}
	for _, wp := range hg.Predicates {
		if !wp.IsParamBound(param) && filter.Kind != FilterAll {
			continue
		}
		t := lowerTyMaybeReturnTypeNotation(icx, wp.BoundedTy)
		LowerBounds(icx, t, wp.Bounds, &bounds, filter)
	}
	return bounds
}

// typeParamPredicates returns the bounds `param: Trait` in scope in item
// whose trait may define an associated item named k.Name (rustc
// type_param_clauses).
func typeParamPredicates(tcx *middle.Ctxt, k middle.TypeParamPredicatesKey) []ty.SpannedPredicate {
	if info, ok := optRpititInfo(tcx, k.Item); ok {
		if info.inImpl {
			base.Bugf("collect: lowering bounds on an RPITIT in an impl")
		}
		return tcx.TypeParamPredicates(info.opaque, k.Param, k.Name)
	}
	owner := tcx.HirTyParamOwner(k.Param)
	var result []ty.SpannedPredicate
	if k.Item != owner {
		if p := tcx.GenericsOf(k.Item).Parent; p.IsValid() {
			result = tcx.TypeParamPredicates(p, k.Param, k.Name)
		}
	}
	node := tcx.HirNodeByDefId(k.Item)
	hg := hir.NodeGenerics(node)
	if hg == nil {
		return result
	}
	out := append([]ty.SpannedPredicate(nil), result...)
	if it, ok := node.(*hir.Item); ok {
		if _, isTrait := it.Kind.(*hir.ItemTrait); isTrait && k.Param == k.Item {
			out = append(out, ty.SpannedPredicate{Pred: ty.IdentityTraitRef(tcx, k.Item).ToPredicate(), Span: it.Span})
		}
	}
	icx := NewItemCtxt(tcx, k.Item)
	return append(out, probeTyParamBoundsInGenerics(icx, hg, k.Param, PredicateFilter{Kind: FilterSelfTraitThatDefines, AssocName: k.Name})...)
}

// ---- constrained generic parameters ----

// parametersFor returns the parameters occurring in v; without
// includeNonConstraining only those that v determines (projections,
// opaques and unevaluated consts are not injective) (rustc parameters_for).
func parametersFor(tcx *middle.Ctxt, v ty.GenericArg, includeNonConstraining bool) []uint32 {
	if !includeNonConstraining {
		if t := v.Ty(); t != nil {
			v = ty.TypeArg(ExpandFreeAliasTys(tcx, t))
		}
	}
	c := &paramCollector{includeNonConstraining: includeNonConstraining}
	v.VisitWith(c)
	return c.params
}

type paramCollector struct {
	params                 []uint32
	includeNonConstraining bool
}

func (c *paramCollector) VisitTy(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Alias:
		if !c.includeNonConstraining {
			if t.AliasKind() == ty.Free {
				base.Bugf("collect: unexpected free alias type %v", t)
			}
			return false
		}
	case ty.Param:
		c.params = append(c.params, t.ParamTy().Index)
	}
	return ty.SuperVisitTy(c, t)
}

func (c *paramCollector) VisitConst(k *ty.Const) bool {
	switch k.Kind() {
	case ty.ConstUnevaluated:
		if !c.includeNonConstraining {
			return false
		}
	case ty.ConstParam:
		c.params = append(c.params, k.ParamConst().Index)
	}
	return ty.SuperVisitConst(c, k)
}

func argsParams(tcx *middle.Ctxt, args ty.GenericArgs, include bool) []uint32 {
	var out []uint32
	for _, a := range args.Slice() {
		out = append(out, parametersFor(tcx, a, include)...)
	}
	return out
}

// parametersForImpl returns the parameters constrained by an impl header
// (rustc parameters_for_impl).
func parametersForImpl(tcx *middle.Ctxt, selfTy *ty.Ty, tr *ty.TraitRef) map[uint32]bool {
	var ps []uint32
	if tr != nil {
		ps = argsParams(tcx, tr.Args, false)
	} else {
		ps = parametersFor(tcx, ty.TypeArg(selfTy), false)
	}
	m := make(map[uint32]bool, len(ps))
	for _, p := range ps {
		m[p] = true
	}
	return m
}

// setupConstrainingPredicates moves projection predicates that constrain
// parameters before their uses, in place (rustc
// setup_constraining_clauses).
func setupConstrainingPredicates(tcx *middle.Ctxt, preds []ty.SpannedPredicate, tr *ty.TraitRef, input map[uint32]bool) {
	i := 0
	for changed := true; changed; {
		changed = false
		for j := i; j < len(preds); j++ {
			p := preds[j].Pred
			if p.Kind() != ty.PredProjection {
				continue
			}
			proj := p.Projection()
			if tr != nil && proj.Alias.Kind == ty.ProjectionTy && *tr == proj.Alias.TraitRef(tcx) {
				continue
			}
			ready := true
			for _, q := range argsParams(tcx, proj.Alias.Args, true) {
				if !input[q] {
					ready = false
					break
				}
			}
			if !ready {
				continue
			}
			for _, q := range parametersFor(tcx, proj.Term.Arg(), false) {
				input[q] = true
			}
			preds[i], preds[j] = preds[j], preds[i]
			i++
			changed = true
		}
	}
}

// ---- item bounds ----

func explicitItemBounds(tcx *middle.Ctxt, def base.DefId) []ty.SpannedPredicate {
	return explicitItemBoundsWithFilter(tcx, def, FilterAllPreds)
}

func explicitItemSelfBounds(tcx *middle.Ctxt, def base.DefId) []ty.SpannedPredicate {
	return explicitItemBoundsWithFilter(tcx, def, FilterSelfPreds)
}

// explicitItemBoundsWithFilter is rustc explicit_item_bounds_with_filter.
func explicitItemBoundsWithFilter(tcx *middle.Ctxt, def base.DefId, filter PredicateFilter) []ty.SpannedPredicate {
	if info, ok := optRpititInfo(tcx, def); ok {
		if info.inImpl {
			base.Bugf("collect: RPITIT in impl has no item bounds")
		}
		o := tcx.HirExpectOpaqueTy(info.opaque)
		return associatedTypeBounds(tcx, def, o.Bounds, o.Span, filter)
	}
	switch n := tcx.HirNodeByDefId(def).(type) {
	case *hir.TraitItem:
		if k, ok := n.Kind.(*hir.TraitItemType); ok {
			return associatedTypeBounds(tcx, def, k.Bounds, n.Span, filter)
		}
	case *hir.OpaqueTy:
		itemTy := ty.NewOpaque(def, tcx.IdentityArgs(def))
		bounds := opaqueTypeBounds(tcx, def, n.Bounds, itemTy, n.Span, filter)
		if (n.Origin.Kind == hir.OriginFnReturn || n.Origin.Kind == hir.OriginAsyncFn) && n.Origin.InTraitOrImpl == hir.RpitTrait {
			f := &assocTyToOpaque{tcx: tcx, fn: n.Origin.Parent}
			for i := range bounds {
				bounds[i].Pred = bounds[i].Pred.FoldWith(f)
			}
		}
		return bounds
	case *hir.Item:
		if _, ok := n.Kind.(*hir.ItemTyAlias); ok {
			return nil
		}
	}
	base.Bugf("collect: item_bounds of %s", tcx.DefPathDebugStr(def))
	return nil
}

// associatedTypeBounds is rustc associated_type_bounds: the bounds written
// on an associated type plus the trait's `where Self::Assoc: Bound`
// clauses.
func associatedTypeBounds(tcx *middle.Ctxt, assoc base.DefId, hirBounds []*hir.PolyTraitRef, span base.Span, filter PredicateFilter) []ty.SpannedPredicate {
	itemTy := ty.NewProjection(assoc, tcx.IdentityArgs(assoc))
	icx := NewItemCtxt(tcx, assoc)
	var bounds []ty.SpannedPredicate
	LowerBounds(icx, itemTy, hirBounds, &bounds, filter)
	AddImplicitBounds(icx, &bounds, itemTy, hirBounds, ImpliedBoundsContext{Kind: ImpliedAssocTypeOrImplTrait}, span, true)
	trait := tcx.Parent(assoc)
	traitPreds := traitExplicitPredicatesAndBoundsQuery.Get(tcx, trait)
	itemTraitRef := ty.IdentityTraitRef(tcx, trait)
	for _, sp := range traitPreds.Predicates {
		if keepAssocBound(tcx, filter, itemTraitRef, assoc, sp.Pred) {
			bounds = append(bounds, sp)
		}
	}
	return bounds
}

// keepAssocBound is rustc remap_gat_vars_and_recurse_into_nested_projections
// without bound variables: a clause whose (nested) self type is the
// associated type applied to the trait's identity arguments; clauses naming
// the GAT with own type/const arguments cannot be item bounds.
func keepAssocBound(tcx *middle.Ctxt, filter PredicateFilter, itemTraitRef ty.TraitRef, assoc base.DefId, p *ty.Predicate) bool {
	var t *ty.Ty
	switch p.Kind() {
	case ty.PredTrait:
		t = p.Trait().SelfTy()
	case ty.PredProjection:
		t = p.Projection().SelfTy()
	default:
		return false
	}
	for {
		if t.Kind() != ty.Alias || t.AliasKind() != ty.Projection {
			return false
		}
		a := t.Alias()
		if a.Def == assoc && a.TraitRef(tcx) == itemTraitRef {
			return a.Args.Len() == itemTraitRef.Args.Len()
		}
		if filter.Kind != FilterAll {
			return false
		}
		t = a.SelfTy()
	}
}

// opaqueTypeBounds is rustc opaque_type_bounds.
func opaqueTypeBounds(tcx *middle.Ctxt, opaque base.DefId, hirBounds []*hir.PolyTraitRef, itemTy *ty.Ty, span base.Span, filter PredicateFilter) []ty.SpannedPredicate {
	icx := NewItemCtxt(tcx, opaque)
	var bounds []ty.SpannedPredicate
	LowerBounds(icx, itemTy, hirBounds, &bounds, filter)
	AddImplicitBounds(icx, &bounds, itemTy, hirBounds, ImpliedBoundsContext{Kind: ImpliedAssocTypeOrImplTrait}, span, true)
	return bounds
}

// assocTyToOpaque maps RPITIT projections of method fn back to their
// opaque types (rustc AssocTyToOpaque).
type assocTyToOpaque struct {
	tcx *middle.Ctxt
	fn  base.DefId
}

func (f *assocTyToOpaque) FoldTy(t *ty.Ty) *ty.Ty {
	if t.Kind() == ty.Alias && t.AliasKind() == ty.Projection {
		a := t.Alias()
		if info, ok := optRpititInfo(f.tcx, a.Def); ok && !info.inImpl && info.fn == f.fn {
			return ty.Instantiate(f.tcx.TypeOf(a.Def), a.Args)
		}
	}
	return ty.SuperFoldTy(f, t)
}

func (f *assocTyToOpaque) FoldConst(c *ty.Const) *ty.Const { return ty.SuperFoldConst(f, c) }

func spannedPreds(sps []ty.SpannedPredicate) []*ty.Predicate {
	out := make([]*ty.Predicate, len(sps))
	for i, sp := range sps {
		out[i] = sp.Pred
	}
	return out
}

func itemBounds(tcx *middle.Ctxt, def base.DefId) ty.Clauses {
	return ty.NewClauses(middle.Elaborate(tcx, spannedPreds(tcx.ExplicitItemBounds(def)))...)
}

func itemSelfBounds(tcx *middle.Ctxt, def base.DefId) ty.Clauses {
	return ty.NewClauses(middle.ElaborateOnlySelf(tcx, spannedPreds(tcx.ExplicitItemSelfBounds(def)))...)
}

func itemNonSelfBounds(tcx *middle.Ctxt, def base.DefId) ty.Clauses {
	all := tcx.ItemBounds(def).Slice()
	own := map[*ty.Predicate]bool{}
	for _, p := range tcx.ItemSelfBounds(def).Slice() {
		own[p] = true
	}
	var out []*ty.Predicate
	seen := map[*ty.Predicate]bool{}
	for _, p := range all {
		if !own[p] && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return ty.NewClauses(out...)
}
