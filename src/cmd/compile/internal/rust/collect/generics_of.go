package collect

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// genericsOf is the generics_of provider (rustc collect/generics_of.rs).
// Only type and const parameters exist: lifetime parameters vanish (their
// early-bound count is kept in OwnLifetimes for printing), so an opaque
// type has no own parameters and RPITIT associated types inherit exactly
// their method's parameters.
func genericsOf(tcx *middle.Ctxt, def base.DefId) *ty.Generics {
	if info, ok := optRpititInfo(tcx, def); ok {
		return rpititGenerics(tcx, def, info)
	}
	id := tcx.LocalDefIdToHirId(def)
	node := tcx.HirNode(id)

	parent := base.NoDef
	switch n := node.(type) {
	case *hir.ImplItem, *hir.TraitItem, *hir.Variant, *hir.VariantData, *hir.FieldDef:
		parent = tcx.HirGetParentItem(id)
	case *hir.AnonConst:
		parentDid := tcx.Parent(def)
		switch tcx.AnonConstKindOf(def) {
		case middle.AnonConstMCG:
		case middle.AnonConstRepeatExprCount:
			parent = parentDid
		case middle.AnonConstGCE:
			// A GCE anon const in a const parameter's type gets no
			// generics (they would be forward declared); one in a const
			// parameter's default sees the parameters left of it; any
			// other sees its parent's.
			if anonConstInParamTy(tcx, id) {
				break
			}
			if param, ok := optConstParamDefaultParamDefId(tcx, id); ok {
				return constParamDefaultAnonGenerics(tcx, param)
			}
			parent = parentDid
		case middle.AnonConstNonTypeSystemAnon:
			switch tcx.ParentHirNode(id).(type) {
			case *hir.TyPat, *hir.FieldDef:
				parent = parentDid
			}
		case middle.AnonConstNonTypeSystemInline:
			base.Bugf("collect: anon const %s classified as inline in %T", tcx.DefPathDebugStr(def), n)
		}
	case *hir.ConstBlock:
		parent = tcx.TypeckRoot(def)
	case *hir.Expr:
		if _, ok := n.Kind.(*hir.Closure); !ok {
			base.Bugf("collect: generics_of: unexpected expression for %s", tcx.DefPathDebugStr(def))
		}
		parent = tcx.TypeckRoot(def)
	case *hir.OpaqueTy:
		parent = n.Origin.Parent
	case *hir.Item, *hir.ForeignItem, *hir.GenericParam:
	case *hir.Synthetic:
		base.Bugf("collect: synthetic HIR of %s must have its generics_of fed", tcx.DefPathDebugStr(def))
	default:
		base.Bugf("collect: generics_of: unexpected node %T for %s", node, tcx.DefPathDebugStr(def))
	}

	hasSelf := false
	if it, ok := node.(*hir.Item); ok {
		switch it.Kind.(type) {
		case *hir.ItemTrait, *hir.ItemTraitAlias:
			hasSelf = true
		}
	}
	parentCount := 0
	parentHasSelf := false
	if parent.IsValid() {
		pg := tcx.GenericsOf(parent)
		parentHasSelf = pg.HasSelf
		parentCount = pg.Count()
	}
	var hg *hir.Generics
	if g := hir.NodeGenerics(node); g != nil {
		hg = g
	} else {
		hg = hir.EmptyGenerics
	}
	own := make([]ty.GenericParamDef, 0, len(hg.Params)+1)
	next := uint32(parentCount)
	if hasSelf {
		own = append(own, ty.GenericParamDef{Name: "Self", Def: def, Index: 0, Kind: ty.TypeParamKind})
		next = 1
	}
	for _, p := range hg.Params {
		gp := ty.GenericParamDef{Name: p.Name.Name, Def: p.DefId, Index: next, PureWrtDrop: p.PureWrtDrop}
		switch k := p.Kind.(type) {
		case *hir.GenericParamType:
			gp.Kind = ty.TypeParamKind
			gp.HasDefault = k.Default != nil
			gp.Synthetic = k.Synthetic
		case *hir.GenericParamConst:
			gp.Kind = ty.ConstParamKind
			gp.HasDefault = k.Default != nil
		}
		own = append(own, gp)
		next++
	}
	junk := func(n int, name string) {
		for range n {
			own = append(own, ty.GenericParamDef{Name: name, Def: def, Index: next, Kind: ty.TypeParamKind})
			next++
		}
	}
	switch n := node.(type) {
	case *hir.Expr:
		c := n.Kind.(*hir.Closure)
		switch c.Kind.Tag {
		case hir.ClosurePlain:
			junk(3, "")
		case hir.ClosureCoroutine:
			junk(5, "")
		case hir.ClosureCoroutineClosure:
			junk(4, "")
		}
	case *hir.ConstBlock:
		junk(1, "<const_ty>")
	}
	g := ty.NewGenerics(parent, parentCount, own, hasSelf || parentHasSelf)
	// Erased early-bound lifetimes (opaques, closures and anon consts have
	// none in HIR: rustc's duplicated opaque lifetimes are not modelled).
	g.OwnLifetimes = hg.EarlyBoundLifetimes
	return g
}

// anonConstInParamTy reports whether anon const ct occurs in the type of a
// const parameter of the nearest enclosing node with generics (rustc's
// AnonConstInParamTyDetector in generics_of).
func anonConstInParamTy(tcx *middle.Ctxt, ct hir.HirId) bool {
	for _, n := range tcx.HirParentIter(ct) {
		if g := hir.NodeGenerics(n); g != nil {
			v := &anonConstInParamTyDetector{ct: ct}
			v.Self = v
			v.VisitGenerics(g)
			return v.found
		}
	}
	return false
}

// anonConstInParamTyDetector finds anon const ct inside the type of a
// const generic parameter.
type anonConstInParamTyDetector struct {
	hir.VisitorBase
	ct        hir.HirId
	inParamTy bool
	found     bool
}

func (v *anonConstInParamTyDetector) VisitGenericParam(p *hir.GenericParam) {
	c, ok := p.Kind.(*hir.GenericParamConst)
	if !ok || v.found {
		return
	}
	prev := v.inParamTy
	v.inParamTy = true
	hir.VisitTyUnambig(v, c.Ty)
	v.inParamTy = prev
}

func (v *anonConstInParamTyDetector) VisitWherePredicate(p *hir.WherePredicate) {
	if !v.found {
		hir.WalkWherePredicate(v, p)
	}
}

func (v *anonConstInParamTyDetector) VisitAnonConst(c *hir.AnonConst) {
	if v.found {
		return
	}
	if v.inParamTy && c.HirId == v.ct {
		v.found = true
		return
	}
	hir.WalkAnonConst(v, c)
}

// optConstParamDefaultParamDefId returns the const parameter whose default
// is anon const id (rustc hir_opt_const_param_default_param_def_id).
func optConstParamDefaultParamDefId(tcx *middle.Ctxt, id hir.HirId) (base.DefId, bool) {
	constArg := tcx.ParentHirId(id)
	if p, ok := tcx.ParentHirNode(constArg).(*hir.GenericParam); ok {
		if _, ok := p.Kind.(*hir.GenericParamConst); ok {
			return p.DefId, true
		}
	}
	return base.NoDef, false
}

// constParamDefaultAnonGenerics returns the generics of a GCE anon const in
// the default of const parameter param: its item's generics truncated to
// the parameters declared before param, under the item's own parent, so
// that instantiating the default with partially built arguments never
// reads a forward-declared parameter (rustc generics_of, #86580).
func constParamDefaultAnonGenerics(tcx *middle.Ctxt, param base.DefId) *ty.Generics {
	g := tcx.GenericsOf(tcx.Parent(param))
	idx, ok := g.ParamDefIdToIndex[param]
	if !ok {
		base.Bugf("collect: const parameter %s not among its item's own generics", tcx.DefPathDebugStr(param))
	}
	own := append([]ty.GenericParamDef(nil), paramsTo(tcx, g, int(idx))...)
	r := ty.NewGenerics(g.Parent, g.ParentCount, own, g.HasSelf)
	r.OwnLifetimes = g.OwnLifetimes
	return r
}

// paramsTo returns the parameters of g with index below index, from the
// generics that declares parameter index-1 (rustc Generics::params_to).
func paramsTo(tcx *middle.Ctxt, g *ty.Generics, index int) []ty.GenericParamDef {
	for index < g.ParentCount {
		g = tcx.GenericsOf(g.Parent)
	}
	return g.OwnParams[:index-g.ParentCount]
}

// rpititGenerics synthesizes the generics of an RPITIT associated type:
// in a trait, its method's own parameters (the opaque's own parameters are
// lifetimes, which do not exist here); in an impl, the trait-side type's own
// parameters re-indexed under the impl (rustc generics_of RPITIT case and
// associated_type_for_impl_trait_in_impl).
func rpititGenerics(tcx *middle.Ctxt, def base.DefId, info rpititInfo) *ty.Generics {
	if !info.inImpl {
		trait := tcx.Parent(info.fn)
		pg := tcx.GenericsOf(trait)
		fg := tcx.GenericsOf(info.fn)
		own := append([]ty.GenericParamDef(nil), fg.OwnParams...)
		return ty.NewGenerics(trait, pg.Count(), own, tcx.GenericsOf(info.opaque).HasSelf)
	}
	impl := tcx.Parent(def)
	traitItem := tcx.AssociatedItem(def).TraitItem
	tg := tcx.GenericsOf(traitItem)
	pc := tcx.GenericsOf(impl).Count()
	own := append([]ty.GenericParamDef(nil), tg.OwnParams...)
	for i := range own {
		own[i].Index = own[i].Index + uint32(pc) - uint32(tg.ParentCount)
	}
	return ty.NewGenerics(impl, pc, own, false)
}
