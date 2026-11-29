package collect

import (
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Associated items (rustc_ty_utils/src/assoc.rs), including the
// associated types synthesized for return-position `impl Trait` in traits
// and their impls (RPITIT).

// rpititOnce guards the creation of the RPITIT definitions of one trait or
// impl. The query below memoizes one guard per trait/impl: concurrent
// computations of the guard race harmlessly (the first stored wins and
// every caller gets it), and the definitions are created exactly once
// under its sync.Once, so their DefIds are deterministic.
type rpititOnce struct {
	once sync.Once
	m    map[base.DefId][]base.DefId
}

var rpititOnceQuery = middle.NewQuery[base.DefId, *rpititOnce]("collect_rpitit_once")

// rpititInfo describes a synthesized RPITIT associated type (rustc
// ImplTraitInTraitData).
type rpititInfo struct {
	inImpl bool
	// fn is the method whose return type contains the `impl Trait`.
	fn base.DefId
	// opaque is the opaque type (trait side only).
	opaque base.DefId
}

// optRpititInfo returns the RPITIT data of def if it is a synthesized
// associated type (rustc opt_rpitit_info).
func optRpititInfo(tcx *middle.Ctxt, def base.DefId) (rpititInfo, bool) {
	d := tcx.DefData(def)
	if d.Kind != base.DefAssocTy || d.Path.Data.Kind != ty.DPAnonAssocTy {
		return rpititInfo{}, false
	}
	it := tcx.AssociatedItem(def)
	switch it.Rpitit {
	case ty.RpititTrait:
		return rpititInfo{fn: it.RpititFn, opaque: it.RpititOpaque}, true
	case ty.RpititImpl:
		return rpititInfo{inImpl: true, fn: it.RpititFn}, true
	}
	return rpititInfo{}, false
}

// IsImplTraitInTrait reports whether def is a synthesized RPITIT
// associated type (rustc is_impl_trait_in_trait).
func IsImplTraitInTrait(tcx *middle.Ctxt, def base.DefId) bool {
	_, ok := optRpititInfo(tcx, def)
	return ok
}

func associatedItemDefIds(tcx *middle.Ctxt, def base.DefId) []base.DefId {
	it := tcx.HirExpectItem(def)
	var refs []base.DefId
	switch k := it.Kind.(type) {
	case *hir.ItemTrait:
		for _, r := range k.Items {
			refs = append(refs, r.OwnerId)
		}
	case *hir.Impl:
		for _, r := range k.Items {
			refs = append(refs, r.OwnerId)
		}
	case *hir.ItemTraitAlias:
		return nil
	default:
		base.Bugf("collect: associated_item_def_ids of non-trait/impl %s", tcx.DefPathDebugStr(def))
	}
	rpitits := tcx.AssociatedTypesForImplTraitsInTraitOrImpl(def)
	out := make([]base.DefId, 0, len(refs))
	for _, r := range refs {
		out = append(out, r)
		out = append(out, rpitits[r]...)
	}
	return out
}

func associatedItems(tcx *middle.Ctxt, def base.DefId) *ty.AssocItems {
	if tcx.TraitIsAlias(def) {
		return ty.NewAssocItems(nil)
	}
	ids := tcx.AssociatedItemDefIds(def)
	items := make([]*ty.AssocItem, len(ids))
	for i, id := range ids {
		items[i] = tcx.AssociatedItem(id)
	}
	return ty.NewAssocItems(items)
}

func implItemImplementorIds(tcx *middle.Ctxt, impl base.DefId) map[base.DefId]base.DefId {
	m := map[base.DefId]base.DefId{}
	for _, it := range tcx.AssociatedItems(impl).InDefinitionOrder() {
		if t, ok := it.TraitItemDefId(); ok {
			m[t] = it.Def
		}
	}
	return m
}

// fnHasSelfParameter reports whether the first parameter is named `self`
// (rustc fn_has_self_parameter).
func fnHasSelfParameter(tcx *middle.Ctxt, def base.DefId, g *hir.Generics) bool {
	idents := fnArgIdents(tcx, def)
	if len(idents) == 0 || idents[0] == nil || idents[0].Name != "self" {
		return false
	}
	for _, p := range g.Params {
		if c, ok := p.Kind.(*hir.GenericParamConst); ok && c.HasArgPos && c.ArgPos == 0 {
			return false
		}
	}
	return true
}

// fnArgIdents returns the parameter names of a fn (rustc fn_arg_idents).
func fnArgIdents(tcx *middle.Ctxt, def base.DefId) []*base.Ident {
	switch n := tcx.HirNodeByDefId(def).(type) {
	case *hir.TraitItem:
		if f, ok := n.Kind.(*hir.TraitItemFn); ok && !f.Trait.Provided {
			return f.Trait.ParamIdents
		}
	case *hir.ForeignItem:
		if f, ok := n.Kind.(*hir.ForeignItemFn); ok {
			return f.ParamIdents
		}
	}
	b, ok := tcx.HirBodyIdOf(def)
	if !ok {
		return nil
	}
	return tcx.HirBodyParamIdents(b)
}

func init() {
	providers = append(providers, func() { middle.AssocItemHeaderQuery.Provide(assocItemHeaderFromHir) })
}

// assocItemHeaderFromHir is the fallback assoc_item_header provider for
// compilations without a resolver: it lowers the item's HIR owner (body
// included), which the resolver's AST-based provider avoids.
func assocItemHeaderFromHir(tcx *middle.Ctxt, def base.DefId) middle.AssocItemHeader {
	h := middle.AssocItemHeader{TraitItem: base.NoDef}
	switch n := tcx.HirNodeByDefId(def).(type) {
	case *hir.TraitItem:
		h.Name, h.Defaultness = n.Ident.Name, n.Defaultness
		switch n.Kind.(type) {
		case *hir.TraitItemConst:
			h.Kind = ty.AssocConst
		case *hir.TraitItemFn:
			h.Kind = ty.AssocFn
			h.HasSelf = fnHasSelfParameter(tcx, def, n.Generics)
		case *hir.TraitItemType:
			h.Kind = ty.AssocType
		}
	case *hir.ImplItem:
		h.Name, h.Defaultness = n.Ident.Name, hir.DefaultnessFinal
		if n.ImplKind.Trait {
			h.Defaultness = n.ImplKind.Defaultness
			h.TraitItem = n.ImplKind.TraitItemDefId
		}
		switch n.Kind.(type) {
		case *hir.ImplItemConst:
			h.Kind = ty.AssocConst
		case *hir.ImplItemFn:
			h.Kind = ty.AssocFn
			h.HasSelf = fnHasSelfParameter(tcx, def, n.Generics)
		case *hir.ImplItemType:
			h.Kind = ty.AssocType
		}
	default:
		base.Bugf("collect: assoc_item_header of %s: not a trait or impl item", tcx.DefPathDebugStr(def))
	}
	if h.Kind == ty.AssocFn {
		if out, ok := tcx.HirGetFnOutput(def); ok {
			v := &rpitVisitor{}
			v.Self = v
			v.VisitFnRetTy(out)
			for _, o := range v.opaques {
				h.RpitOpaques = append(h.RpitOpaques, o.DefId)
			}
		}
	}
	return h
}

// implOfTraitDefId returns the trait implemented by impl, from the impl's
// HIR owner (header only: item bodies live in their own owners).
func implOfTraitDefId(tcx *middle.Ctxt, impl base.DefId) (base.DefId, bool) {
	k, ok := tcx.HirExpectItem(impl).Kind.(*hir.Impl)
	if !ok || k.OfTrait == nil {
		return base.NoDef, false
	}
	return k.OfTrait.TraitRef.TraitDefId()
}

func associatedItem(tcx *middle.Ctxt, def base.DefId) *ty.AssocItem {
	h := tcx.AssocItemHeader(def)
	a := &ty.AssocItem{Def: def, Name: h.Name, Kind: h.Kind, HasSelf: h.HasSelf, TraitItem: base.NoDef, RpititFn: base.NoDef, RpititOpaque: base.NoDef}
	parent := tcx.Parent(def)
	switch d := tcx.DefData(parent); {
	case d.Kind == base.DefTrait:
		a.Container = ty.ContainerTrait
	case d.Kind == base.DefImpl && d.ImplOfTrait:
		a.Container = ty.ContainerTraitImpl
		// The trait item late resolution matched (hygienically); providers
		// that do not record it fall back to an unhygienic match by name
		// and namespace.
		if h.TraitItem.IsValid() {
			a.TraitItem = h.TraitItem
		} else if trait, ok := implOfTraitDefId(tcx, parent); ok {
			if ti := tcx.AssociatedItems(trait).FindByNameAndNamespace(h.Name, a.Namespace()); ti != nil {
				a.TraitItem = ti.Def
			}
		}
	case d.Kind == base.DefImpl:
		a.Container = ty.ContainerInherentImpl
	default:
		base.Bugf("collect: associated_item of %s: not a trait or impl item", tcx.DefPathDebugStr(def))
	}
	return a
}

// defaultness is the defaultness provider (rustc_ty_utils defaultness):
// trait items are Default (with a value if provided) unless `final`,
// impl items and impls are Final unless `default`.
func defaultness(tcx *middle.Ctxt, def base.DefId) ty.Defaultness {
	conv := func(d hir.Defaultness) ty.Defaultness {
		return ty.Defaultness{Default: d.IsDefault(), HasValue: d.HasValue()}
	}
	switch tcx.DefKind(def) {
	case base.DefImpl:
		if impl, ok := tcx.HirExpectItem(def).Kind.(*hir.Impl); ok {
			if impl.OfTrait != nil {
				return conv(impl.OfTrait.Defaultness)
			}
			return conv(hir.DefaultnessFinal)
		}
	case base.DefAssocFn, base.DefAssocConst, base.DefAssocTy:
		return conv(tcx.AssocItemHeader(def).Defaultness)
	}
	base.Bugf("collect: defaultness of %s", tcx.DefPathDebugStr(def))
	return ty.Defaultness{}
}

// associatedTypesForImplTraitsInTraitOrImpl maps every method of a trait
// or trait impl to the RPITIT associated types synthesized for the `impl
// Trait`s of its return type, creating them on first use (rustc
// associated_types_for_impl_traits_in_trait_or_impl).
func associatedTypesForImplTraitsInTraitOrImpl(tcx *middle.Ctxt, def base.DefId) map[base.DefId][]base.DefId {
	g := rpititOnceQuery.Get(tcx, def)
	g.once.Do(func() { g.m = createRpitits(tcx, def) })
	return g.m
}

type rpitVisitor struct {
	hir.VisitorBase
	opaques []*hir.OpaqueTy
}

func (v *rpitVisitor) VisitOpaqueTy(o *hir.OpaqueTy) {
	v.opaques = append(v.opaques, o)
	hir.WalkOpaqueTy(v, o)
}

func createRpitits(tcx *middle.Ctxt, def base.DefId) map[base.DefId][]base.DefId {
	m := map[base.DefId][]base.DefId{}
	it := tcx.HirExpectItem(def)
	switch k := it.Kind.(type) {
	case *hir.ItemTrait:
		for _, r := range k.Items {
			fn := r.OwnerId
			if tcx.DefKind(fn) != base.DefAssocFn {
				continue
			}
			h := tcx.AssocItemHeader(fn)
			var defs []base.DefId
			for _, o := range h.RpitOpaques {
				defs = append(defs, createTraitRpitit(tcx, def, fn, o, h.Name))
			}
			m[fn] = defs
		}
	case *hir.Impl:
		if k.OfTrait == nil {
			return m
		}
		trait, ok := k.OfTrait.TraitRef.TraitDefId()
		if !ok {
			return m
		}
		inTrait := tcx.AssociatedTypesForImplTraitsInTraitOrImpl(trait)
		for _, r := range k.Items {
			fn := r.OwnerId
			if tcx.DefKind(fn) != base.DefAssocFn {
				continue
			}
			ti, ok := tcx.AssociatedItem(fn).TraitItemDefId()
			if !ok {
				m[fn] = nil
				continue
			}
			var defs []base.DefId
			for _, tr := range inTrait[ti] {
				defs = append(defs, createImplRpitit(tcx, def, fn, tr))
			}
			m[fn] = defs
		}
	default:
		base.Bugf("collect: associated_types_for_impl_traits_in_trait_or_impl of %s", tcx.DefPathDebugStr(def))
	}
	return m
}

// feedSynthetic records the per-definition facts rustc feeds for a
// synthesized associated type.
func feedSynthetic(tcx *middle.Ctxt, def base.DefId, item *ty.AssocItem, fn base.DefId) {
	middle.HirOwnerQuery.Feed(tcx, def, &hir.OwnerInfo{Nodes: hir.NewSyntheticOwner(def)})
	middle.AssociatedItemQuery.Feed(tcx, def, item)
	middle.VisibilityQuery.Feed(tcx, def, tcx.Visibility(fn))
	middle.DefaultnessQuery.Feed(tcx, def, tcx.Defaultness(fn))
}

func createTraitRpitit(tcx *middle.Ctxt, trait, fn, opaque base.DefId, fnName string) base.DefId {
	def := tcx.CreateDef(trait, ty.DefPathData{Kind: ty.DPAnonAssocTy, Name: fnName},
		middle.DefData{Kind: base.DefAssocTy, Span: tcx.DefData(opaque).Span})
	feedSynthetic(tcx, def, &ty.AssocItem{
		Def: def, Kind: ty.AssocType, Container: ty.ContainerTrait, TraitItem: base.NoDef,
		Rpitit: ty.RpititTrait, RpititFn: fn, RpititOpaque: opaque,
	}, fn)
	return def
}

// createImplRpitit synthesizes the impl-side RPITIT of fn for trait
// RPITIT traitAssoc. It is spanned at fn (rustc uses the return type's
// span, which would need fn's HIR owner).
func createImplRpitit(tcx *middle.Ctxt, impl, fn base.DefId, traitAssoc base.DefId) base.DefId {
	key := tcx.DefKey(traitAssoc)
	def := tcx.CreateDef(impl, key.Data.Data, middle.DefData{Kind: base.DefAssocTy, Span: tcx.DefData(fn).Span})
	feedSynthetic(tcx, def, &ty.AssocItem{
		Def: def, Kind: ty.AssocType, Container: ty.ContainerTraitImpl, TraitItem: traitAssoc,
		Rpitit: ty.RpititImpl, RpititFn: fn, RpititOpaque: base.NoDef,
	}, fn)
	return def
}
