package collect

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// typeOf is the type_of provider (rustc collect/type_of.rs).
func typeOf(tcx *middle.Ctxt, def base.DefId) *ty.Ty {
	if info, ok := optRpititInfo(tcx, def); ok {
		if info.inImpl {
			return rpititImplType(tcx, def, info)
		}
		return ty.NewOpaque(info.opaque, tcx.IdentityArgs(info.opaque))
	}
	id := tcx.LocalDefIdToHirId(def)
	node := tcx.HirNode(id)
	icxDef := def
	if _, ok := node.(*hir.GenericParam); ok {
		icxDef = tcx.Parent(def)
	}
	icx := NewItemCtxt(tcx, icxDef)
	fnDef := func(fn base.DefId) *ty.Ty { return ty.NewFnDef(fn, tcx.IdentityArgs(def)) }
	lowerNoInfer := func(t *hir.Ty) *ty.Ty {
		if t.IsSuggestableInferTy() {
			base.Bugf("collect: the placeholder `_` is not allowed in the type of %s", tcx.DefPathStr(def))
		}
		return LowerTy(icx, t)
	}
	switch n := node.(type) {
	case *hir.TraitItem:
		switch k := n.Kind.(type) {
		case *hir.TraitItemFn:
			return fnDef(def)
		case *hir.TraitItemConst:
			return lowerNoInfer(k.Ty)
		case *hir.TraitItemType:
			if k.Default == nil {
				base.Bugf("collect: type_of: associated type %s without default", tcx.DefPathStr(def))
			}
			return LowerTy(icx, k.Default)
		}
	case *hir.ImplItem:
		switch k := n.Kind.(type) {
		case *hir.ImplItemFn:
			return fnDef(def)
		case *hir.ImplItemConst:
			return lowerNoInfer(k.Ty)
		case *hir.ImplItemType:
			return LowerTy(icx, k.Ty)
		}
	case *hir.Item:
		switch k := n.Kind.(type) {
		case *hir.ItemStatic:
			return lowerNoInfer(k.Ty)
		case *hir.ItemConst:
			return lowerNoInfer(k.Ty)
		case *hir.ItemTyAlias:
			return LowerTy(icx, k.Ty)
		case *hir.Impl:
			return LowerTy(icx, k.SelfTy)
		case *hir.ItemFn:
			return fnDef(def)
		case *hir.ItemEnum, *hir.ItemStruct, *hir.ItemUnion:
			return ty.NewAdt(tcx.AdtDef(def), tcx.IdentityArgs(def))
		case *hir.ItemGlobalAsm:
			return tcx.Typeck(def).NodeType(id)
		}
		base.Bugf("collect: type_of: unexpected item kind %T", n.Kind)
	case *hir.OpaqueTy:
		return typeOfOpaque(tcx, def, n)
	case *hir.ForeignItem:
		switch k := n.Kind.(type) {
		case *hir.ForeignItemFn:
			return fnDef(def)
		case *hir.ForeignItemStatic:
			return LowerTy(icx, k.Ty)
		case *hir.ForeignItemType:
			return ty.NewForeign(def)
		}
	case *hir.VariantData:
		return ctorOrVariantType(tcx, def, id, n)
	case *hir.Variant:
		return ctorOrVariantType(tcx, def, id, n.Data)
	case *hir.FieldDef:
		return LowerTy(icx, n.Ty)
	case *hir.Expr:
		if _, ok := n.Kind.(*hir.Closure); ok {
			// The typeck facts of the root (possibly from the facts cache,
			// without type-checking it) carry the closure's type.
			if t, ok := tcx.TypeckFacts(def).TypeOf(def); ok {
				return t
			}
			return tcx.Typeck(def).NodeType(id)
		}
	case *hir.AnonConst:
		return anonConstTypeOf(icx, def, id, n)
	case *hir.ConstBlock:
		return tcx.IdentityArgs(def).AsInlineConst().Ty()
	case *hir.GenericParam:
		switch k := n.Kind.(type) {
		case *hir.GenericParamType:
			if k.Default != nil {
				return LowerTy(icx, k.Default)
			}
		case *hir.GenericParamConst:
			t := LowerTy(icx, k.Ty)
			if t.HasParam() && !tcx.FeatureEnabled(def.Krate, "generic_const_parameter_types") {
				base.Bugf("collect: the type of const parameter %s must not depend on other generic parameters", n.Name.Name)
			}
			return t
		}
	}
	base.Bugf("collect: type_of: unexpected node %T for %s", node, tcx.DefPathDebugStr(def))
	return nil
}

// constArgParamType finds the type of the const parameter a generic
// argument c of a resolved path segment instantiates (rustc's former
// const_arg_anon_type_of), for anon consts asked about before the path
// containing them was lowered (which feeds the type). Only parameters
// whose type does not mention other parameters are handled.
func constArgParamType(tcx *middle.Ctxt, c *hir.ConstArg) (*ty.Ty, bool) {
	// Children of a path segment are parented to the node holding the path.
	var segs []*hir.PathSegment
	addQPath := func(q hir.QPath) {
		switch q := q.(type) {
		case *hir.QPathResolved:
			segs = append(segs, q.Path.Segments...)
		case *hir.QPathTypeRelative:
			segs = append(segs, q.Segment)
		}
	}
	switch n := tcx.ParentHirNode(c.HirId).(type) {
	case *hir.Ty:
		if tp, ok := n.Kind.(*hir.TyPath); ok {
			addQPath(tp.QPath)
		}
	case *hir.Expr:
		if ep, ok := n.Kind.(*hir.ExprPath); ok {
			addQPath(ep.QPath)
		}
	case *hir.TraitRef:
		segs = n.Path.Segments
	case *hir.ConstArg:
		if cp, ok := n.Kind.(*hir.ConstArgPath); ok {
			addQPath(cp.QPath)
		}
	}
	var seg *hir.PathSegment
	pos := -1
	for _, sg := range segs {
		if sg.Args == nil {
			continue
		}
		for i, a := range sg.Args.Args {
			if a == hir.GenericArg(c) {
				seg, pos = sg, i
			}
		}
	}
	if seg == nil || seg.Res.Kind != hir.ResDef {
		return nil, false
	}
	def := seg.Res.DefId
	switch seg.Res.Def.Tag {
	case base.DefCtor:
		def = tcx.Parent(def)
		if seg.Res.Def.CtorOf == base.CtorOfVariant {
			def = tcx.Parent(def)
		}
	case base.DefVariant:
		def = tcx.Parent(def)
	case base.DefStruct, base.DefEnum, base.DefUnion, base.DefTrait, base.DefTraitAlias, base.DefTyAlias,
		base.DefFn, base.DefAssocFn, base.DefAssocTy, base.DefAssocConst, base.DefConst, base.DefForeignTy:
	default:
		return nil, false
	}
	g := tcx.GenericsOf(def)
	own := g.OwnParams
	if g.HasSelf && !g.Parent.IsValid() && len(own) > 0 {
		own = own[1:] // a trait's Self is not written
	}
	if pos < 0 || pos >= len(own) || own[pos].Kind != ty.ConstParamKind {
		return nil, false
	}
	t := tcx.TypeOf(own[pos].Def)
	if t.HasParam() {
		return nil, false
	}
	return t, true
}

func ctorOrVariantType(tcx *middle.Ctxt, def base.DefId, id hir.HirId, d *hir.VariantData) *ty.Ty {
	if d.Kind == hir.VariantTuple {
		return ty.NewFnDef(d.CtorDef, tcx.IdentityArgs(def))
	}
	return tcx.TypeOf(tcx.HirGetParentItem(id))
}

// anonConstTypeOf is rustc anon_const_type_of: the type of an array
// length, repeat count, pattern-type bound, discriminant or field default.
// The type of an anonymous const generic argument is recorded when its
// path is lowered (rustc feeds it the same way).
func anonConstTypeOf(icx *ItemCtxt, def base.DefId, id hir.HirId, a *hir.AnonConst) *ty.Ty {
	tcx := icx.tcx
	pid := tcx.ParentHirId(id)
	switch p := tcx.HirNode(pid).(type) {
	case *hir.ConstArg:
		switch q := tcx.ParentHirNode(p.HirId).(type) {
		case *hir.Ty:
			if arr, ok := q.Kind.(*hir.TyArray); ok && arr.Len.HirId == p.HirId {
				return ty.Types.Usize
			}
		case *hir.Expr:
			if r, ok := q.Kind.(*hir.ExprRepeat); ok && r.Count.HirId == p.HirId {
				return ty.Types.Usize
			}
		case *hir.GenericParam:
			// A const parameter default has the parameter's type.
			if c, ok := q.Kind.(*hir.GenericParamConst); ok && c.Default != nil && c.Default.HirId == p.HirId {
				return tcx.TypeOf(q.DefId)
			}
		case *hir.TyPat:
			n := tcx.ParentHirNode(q.HirId)
			if inner, ok := n.(*hir.TyPat); ok {
				n = tcx.ParentHirNode(inner.HirId)
			}
			if t, ok := n.(*hir.Ty); ok {
				if pt, ok := t.Kind.(*hir.TyPattern); ok {
					return LowerTy(icx, pt.Base)
				}
			}
		}
		if t, ok := constArgParamType(tcx, p); ok {
			return t
		}
		// A const argument inside a body (method call turbofish, value
		// paths): type-checking the body lowers it and feeds its type
		// (rustc consults the body's typeck results here too).
		for _, n := range tcx.HirParentIter(p.HirId) {
			if owner, _, ok := hir.AssociatedBody(n); ok {
				root := tcx.TypeckRoot(owner)
				if t, ok := tcx.TypeckFacts(root).TypeOf(def); ok {
					return t
				}
				tcx.Typeck(root)
				if t, ok := middle.TypeOfQuery.Peek(tcx, def); ok {
					return t
				}
				break
			}
		}
		base.Unsupportedf(a.Span, "type_of an anonymous const argument before its path was lowered")
	case *hir.Variant:
		if p.DisrExpr != nil && p.DisrExpr.HirId == id {
			return tcx.AdtDef(tcx.HirGetParentItem(id)).Repr.DiscrType().ToTy()
		}
	case *hir.FieldDef:
		if p.Default != nil && p.Default.HirId == id {
			return tcx.TypeOf(p.DefId)
		}
	}
	base.Bugf("collect: unexpected anon const parent %T in type_of", tcx.HirNode(pid))
	return nil
}

// ---- opaque types ----

// typeOfOpaque returns the hidden type of an opaque type from the type
// check results of its defining scope (rustc type_of_opaque with
// DefiningScopeKind::HirTypeck; there is no borrowck).
func typeOfOpaque(tcx *middle.Ctxt, def base.DefId, o *hir.OpaqueTy) *ty.Ty {
	switch o.Origin.Kind {
	case hir.OriginTyAlias:
		if o.Origin.InAssocTy {
			return findOpaqueTyConstraintsForImplTraitInAssocType(tcx, def)
		}
		return findOpaqueTyConstraintsForTait(tcx, def)
	}
	owner := o.Origin.Parent
	if o.Origin.InTraitOrImpl == hir.RpitTrait && !tcx.Defaultness(owner).HasValue {
		base.Bugf("collect: type of RPITIT %s without definition", tcx.DefPathDebugStr(def))
	}
	if !containsDef(tcx.OpaqueTypesDefinedBy(owner), def) {
		base.Bugf("collect: cannot infer type for stranded opaque type %s", tcx.DefPathDebugStr(def))
	}
	if t, ok := tcx.TypeckFacts(owner).HiddenType(def); ok {
		return t
	}
	return ty.Types.Unit
}

func containsDef(ds []base.DefId, d base.DefId) bool {
	for _, x := range ds {
		if x == d {
			return true
		}
	}
	return false
}

// hasTypeckResults reports whether def's typeck root has a body (rustc
// has_typeck_results).
func hasTypeckResults(tcx *middle.Ctxt, def base.DefId) bool {
	root := tcx.TypeckRoot(def)
	if !tcx.IsHirOwner(root) {
		_, ok := tcx.HirBodyIdOf(root)
		return ok
	}
	n, ok := tcx.HirGetIfLocal(root)
	if !ok {
		return false
	}
	_, ok = hir.NodeBodyId(n)
	return ok
}

type taitLocator struct {
	tcx   *middle.Ctxt
	def   base.DefId
	found *ty.Ty
}

func (l *taitLocator) check(item base.DefId) {
	tcx := l.tcx
	if !hasTypeckResults(tcx, item) || !containsDef(tcx.OpaqueTypesDefinedBy(item), l.def) {
		return
	}
	t, ok := tcx.TypeckFacts(item).HiddenType(l.def)
	if !ok {
		base.Bugf("collect: item %s does not constrain opaque %s", tcx.DefPathStr(item), tcx.DefPathDebugStr(l.def))
	}
	if l.found == nil {
		l.found = t
	} else if l.found != t {
		base.Bugf("collect: concrete type differs from previous defining opaque type use for %s", tcx.DefPathDebugStr(l.def))
	}
}

// findOpaqueTyConstraintsForImplTraitInAssocType is rustc
// find_opaque_ty_constraints_for_impl_trait_in_assoc_type: the items of the
// impl define the opaque.
func findOpaqueTyConstraintsForImplTraitInAssocType(tcx *middle.Ctxt, def base.DefId) *ty.Ty {
	p := def
	for tcx.DefKind(p) == base.DefOpaqueTy {
		p = tcx.Parent(p)
	}
	impl := tcx.Parent(p)
	if tcx.DefKind(impl) != base.DefImpl {
		base.Bugf("collect: impl trait in assoc type outside an impl")
	}
	l := &taitLocator{tcx: tcx, def: def}
	for _, a := range tcx.AssociatedItemDefIds(impl) {
		if k := tcx.AssociatedItem(a).Kind; k == ty.AssocConst || k == ty.AssocFn {
			l.check(a)
		}
	}
	if l.found == nil {
		base.Bugf("collect: unconstrained opaque type %s", tcx.DefPathDebugStr(def))
	}
	return l.found
}

// findOpaqueTyConstraintsForTait is rustc
// find_opaque_ty_constraints_for_tait. rustc checks every item of the
// crate; only items that can define a TAIT are looked at here: those
// carrying `#[define_opaque]` (found from the attributes, without lowering)
// and the body that declares the type alias.
func findOpaqueTyConstraintsForTait(tcx *middle.Ctxt, def base.DefId) *ty.Ty {
	l := &taitLocator{tcx: tcx, def: def}
	alias := def
	for tcx.DefKind(alias) == base.DefOpaqueTy {
		alias = tcx.Parent(alias)
	}
	if p, ok := tcx.OptParent(alias); ok {
		switch tcx.DefKind(p) {
		case base.DefMod, base.DefForeignMod:
		default:
			l.check(tcx.TypeckRoot(p))
		}
	}
	for _, o := range tcx.HirCrateItems(def.Krate).Owners() {
		// `#[define_opaque]` is parsed into the item, not kept as an
		// attribute: lowering records its paths in the owner's attribute map.
		if len(tcx.HirAttrMap(o).DefineOpaque) > 0 {
			l.check(o)
		}
	}
	if l.found == nil {
		base.Bugf("collect: unconstrained opaque type %s", tcx.DefPathDebugStr(def))
	}
	return l.found
}

// rpititImplType infers the type of an RPITIT associated type in an impl
// by matching the impl method's return type against the trait method's
// (rustc collect_return_position_impl_trait_in_trait_tys, restricted to a
// structural match).
func rpititImplType(tcx *middle.Ctxt, def base.DefId, info rpititInfo) *ty.Ty {
	traitAssoc := tcx.AssociatedItem(def).TraitItem
	implFn := info.fn
	traitFn := tcx.AssociatedItem(implFn).TraitItem
	impl := tcx.Parent(implFn)
	tr, _ := tcx.ImplTraitRef(impl)
	args := tcx.IdentityArgs(implFn).RebaseOnto(tcx, impl, tr.Args)
	traitOut := ty.Instantiate(tcx.FnSig(traitFn), args).Output()
	implOut := tcx.FnSig(implFn).Output()
	m := map[base.DefId]*ty.Ty{}
	if !matchRpitit(tcx, traitFn, traitOut, implOut, m) {
		base.Unsupportedf(tcx.DefSpan(implFn), "inferring the `impl Trait` types of %s from a return type that differs structurally from the trait's", tcx.DefPathStr(implFn))
	}
	t, ok := m[traitAssoc]
	if !ok {
		base.Unsupportedf(tcx.DefSpan(implFn), "RPITIT of %s not found in the impl's return type", tcx.DefPathStr(implFn))
	}
	return t
}

func matchRpitit(tcx *middle.Ctxt, traitFn base.DefId, a, b *ty.Ty, m map[base.DefId]*ty.Ty) bool {
	if a == b {
		return true
	}
	if a.Kind() == ty.Alias && a.AliasKind() == ty.Projection {
		if info, ok := optRpititInfo(tcx, a.Alias().Def); ok && !info.inImpl && info.fn == traitFn {
			if prev, ok := m[a.Alias().Def]; ok && prev != b {
				return false
			}
			m[a.Alias().Def] = b
			return true
		}
	}
	if a.Kind() != b.Kind() {
		return false
	}
	matchArgs := func(x, y ty.GenericArgs) bool {
		if x.Len() != y.Len() {
			return false
		}
		for i := range x.Slice() {
			xa, ya := x.At(i), y.At(i)
			if xa.Ty() != nil && ya.Ty() != nil {
				if !matchRpitit(tcx, traitFn, xa.Ty(), ya.Ty(), m) {
					return false
				}
			} else if xa != ya {
				return false
			}
		}
		return true
	}
	switch a.Kind() {
	case ty.Adt, ty.FnDef, ty.Closure, ty.Coroutine, ty.CoroutineClosure, ty.Alias:
		if a.Kind() == ty.Alias && a.AliasKind() != b.AliasKind() {
			return false
		}
		return a.DefId() == b.DefId() && matchArgs(a.Args(), b.Args())
	case ty.Ref, ty.RawPtr:
		return a.Mutbl() == b.Mutbl() && matchRpitit(tcx, traitFn, a.Elem(), b.Elem(), m)
	case ty.Slice:
		return matchRpitit(tcx, traitFn, a.Elem(), b.Elem(), m)
	case ty.Array:
		return a.ArrayLen() == b.ArrayLen() && matchRpitit(tcx, traitFn, a.Elem(), b.Elem(), m)
	case ty.Tuple:
		x, y := a.TupleFields().Slice(), b.TupleFields().Slice()
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if !matchRpitit(tcx, traitFn, x[i], y[i], m) {
				return false
			}
		}
		return true
	case ty.FnPtr:
		x, y := a.FnSig().InputsAndOutput().Slice(), b.FnSig().InputsAndOutput().Slice()
		sa, sb := a.FnSig(), b.FnSig()
		if len(x) != len(y) || sa.Abi() != sb.Abi() || sa.Safety() != sb.Safety() || sa.CVariadic() != sb.CVariadic() {
			return false
		}
		for i := range x {
			if !matchRpitit(tcx, traitFn, x[i], y[i], m) {
				return false
			}
		}
		return true
	}
	return false
}

// ---- opaque_types_defined_by ----

type opaqueCollectionMode uint8

const (
	modeImplTraitInAssocTypes opaqueCollectionMode = iota
	modeTaits
	modeRpitAndAsyncFnOnly
)

// opaqueTypeCollector is rustc_ty_utils OpaqueTypeCollector.
type opaqueTypeCollector struct {
	tcx     *middle.Ctxt
	item    base.DefId
	opaques []base.DefId
	seen    map[base.DefId]bool
	mode    opaqueCollectionMode
}

func (c *opaqueTypeCollector) visit(v ty.GenericArg) { v.VisitWith(c) }

// markSeen records def as visited (the set is allocated on first use: most
// items reach no alias at all).
func (c *opaqueTypeCollector) markSeen(def base.DefId) {
	if c.seen == nil {
		c.seen = map[base.DefId]bool{}
	}
	c.seen[def] = true
}

func (c *opaqueTypeCollector) VisitConst(k *ty.Const) bool {
	if k.Flags()&ty.HasAlias == 0 {
		return false
	}
	return ty.SuperVisitConst(c, k)
}

func (c *opaqueTypeCollector) VisitTy(t *ty.Ty) bool {
	// Only aliases (opaques, free aliases, projections) matter.
	if t.Flags()&ty.HasAlias == 0 {
		return false
	}
	ty.SuperVisitTy(c, t)
	if t.Kind() != ty.Alias {
		return false
	}
	tcx := c.tcx
	a := t.Alias()
	switch a.Kind {
	case ty.Opaque:
		c.visitOpaqueTy(a)
	case ty.Free:
		if c.seen[a.Def] {
			return false
		}
		c.markSeen(a.Def)
		c.visit(ty.TypeArg(ty.Instantiate(tcx.TypeOf(a.Def), a.Args)))
	case ty.Projection:
		if impl, ok := tcx.ImplOfAssoc(c.item); ok && tcx.IsTraitImpl(impl) {
			itr, _ := tcx.ImplTraitRef(impl)
			if a.TraitRef(tcx) != itr {
				return false
			}
			for _, it := range tcx.AssociatedItems(impl).InDefinitionOrder() {
				if t, ok := it.TraitItemDefId(); !ok || t != a.Def {
					continue
				}
				if !tcx.Defaultness(it.Def).IsFinal() {
					continue
				}
				if c.seen[it.Def] {
					return false
				}
				c.markSeen(it.Def)
				args := a.Args.RebaseOnto(tcx, itr.Def, tcx.IdentityArgs(impl))
				c.visit(ty.TypeArg(ty.Instantiate(tcx.TypeOf(it.Def), args)))
				return false
			}
		} else if info, ok := optRpititInfo(tcx, a.Def); ok && !info.inImpl && info.fn == c.item {
			o := ty.Instantiate(tcx.TypeOf(a.Def), a.Args)
			c.visitOpaqueTy(o.Alias())
		}
	}
	return false
}

func (c *opaqueTypeCollector) visitOpaqueTy(a ty.AliasTy) {
	tcx := c.tcx
	if c.seen[a.Def] {
		return
	}
	c.markSeen(a.Def)
	o := tcx.OpaqueTyOrigin(a.Def)
	if o.Kind == hir.OriginTyAlias {
		switch c.mode {
		case modeImplTraitInAssocTypes:
			if !o.InAssocTy {
				return
			}
		case modeTaits:
			if o.InAssocTy {
				return
			}
		case modeRpitAndAsyncFnOnly:
			return
		}
	}
	c.opaques = append(c.opaques, a.Def)
	for _, sp := range tcx.ExplicitItemBounds(a.Def) {
		if sp.Pred.Flags()&ty.HasAlias != 0 {
			sp.Pred.VisitWith(c)
		}
	}
}

// walkTypes visits the types of item's signature (rustc_ty_walk
// walk_types).
func (c *opaqueTypeCollector) walkTypes(item base.DefId) {
	tcx := c.tcx
	// The identity-instantiated predicates (the item's explicit ones, then
	// its parents' predicates_of), visited in place without building the
	// instantiated list.
	var visitPreds func(gp *ty.GenericPredicates)
	visitPreds = func(gp *ty.GenericPredicates) {
		if gp.Parent.IsValid() {
			visitPreds(tcx.PredicatesOf(gp.Parent))
		}
		for _, sp := range gp.Predicates {
			if sp.Pred.Flags()&ty.HasAlias != 0 {
				sp.Pred.VisitWith(c)
			}
		}
	}
	preds := func() { visitPreds(tcx.ExplicitPredicatesOf(item)) }
	alias := func() {
		if t := hir.NodeTy(tcx.HirNodeByDefId(item)); t != nil {
			if t.IsSuggestableInferTy() {
				return
			}
			c.visit(ty.TypeArg(tcx.TypeOf(item)))
		}
		preds()
	}
	switch tcx.DefKind(item) {
	case base.DefAssocFn, base.DefFn:
		d := hir.NodeFnDecl(tcx.HirNodeByDefId(item))
		if d.Output.Ty != nil && d.Output.Ty.IsSuggestableInferTy() {
			return
		}
		sig := tcx.FnSig(item)
		c.visit(ty.TypeArg(sig.Output()))
		for _, in := range sig.Inputs() {
			c.visit(ty.TypeArg(in))
		}
		preds()
	case base.DefTyAlias, base.DefAssocTy, base.DefStatic, base.DefConst, base.DefAssocConst:
		alias()
	case base.DefAnonConst:
		if tcx.AnonConstKindOf(item) != middle.AnonConstNonTypeSystemInline {
			alias()
		}
	case base.DefOpaqueTy:
		for _, sp := range tcx.ExplicitItemBounds(item) {
			if sp.Pred.Flags()&ty.HasAlias != 0 {
				sp.Pred.VisitWith(c)
			}
		}
	case base.DefStruct, base.DefUnion, base.DefEnum:
		t := tcx.TypeOf(item)
		c.visit(ty.TypeArg(t))
		for _, f := range t.AdtDef().AllFields() {
			c.visit(ty.TypeArg(ty.Instantiate(tcx.TypeOf(f.Did), t.Args())))
		}
		preds()
	case base.DefImpl:
		if tr, ok := tcx.ImplTraitRef(item); ok {
			for _, a := range tr.Args.Slice()[1:] {
				c.visit(a)
			}
		}
		c.visit(ty.TypeArg(tcx.TypeOf(item)))
		preds()
	case base.DefTrait, base.DefTraitAlias:
		preds()
	}
}

func (c *opaqueTypeCollector) collectTaitsFromDefinesAttr() {
	tcx := c.tcx
	if !tcx.IsHirOwner(c.item) {
		return
	}
	for _, d := range tcx.HirAttrMap(c.item).DefineOpaque {
		saved := c.mode
		c.mode = modeTaits
		n := len(c.opaques)
		c.walkTypes(d.DefId)
		if n == len(c.opaques) {
			base.Bugf("collect: #[define_opaque] item %s does not contain any opaque types", tcx.DefPathStr(d.DefId))
		}
		c.mode = saved
	}
	c.mode = modeRpitAndAsyncFnOnly
}

type taitInBodyFinder struct {
	hir.VisitorBase
	c *opaqueTypeCollector
}

func (f *taitInBodyFinder) VisitNestedItem(id hir.ItemId) {
	tcx := f.c.tcx
	if tcx.DefKind(id.OwnerId) == base.DefTyAlias {
		f.c.opaques = append(f.c.opaques, tcx.OpaqueTypesDefinedBy(id.OwnerId)...)
	}
}

func (f *taitInBodyFinder) VisitNestedBody(id hir.BodyId) { f.VisitBody(f.c.tcx.HirBody(id)) }

func opaqueTypesDefinedBy(tcx *middle.Ctxt, item base.DefId) []base.DefId {
	switch tcx.DefKind(item) {
	case base.DefClosure, base.DefInlineConst, base.DefSyntheticCoroutineBody:
		return tcx.OpaqueTypesDefinedBy(tcx.Parent(item))
	}
	mode := modeRpitAndAsyncFnOnly
	switch tcx.DefKind(item) {
	case base.DefAssocConst, base.DefAssocFn, base.DefAssocTy:
		mode = modeImplTraitInAssocTypes
	case base.DefTyAlias:
		mode = modeTaits
	}
	c := &opaqueTypeCollector{tcx: tcx, item: item, mode: mode}
	c.collectTaitsFromDefinesAttr()
	c.walkTypes(item)
	switch tcx.DefKind(item) {
	case base.DefAssocFn, base.DefFn, base.DefStatic, base.DefConst, base.DefAssocConst, base.DefAnonConst:
		// TAITs nested in the body: a type alias `= impl Trait` needs
		// `type_alias_impl_trait`, so crates without it have none and the
		// body need not be walked.
		if !tcx.FeatureEnabled(item.Krate, "type_alias_impl_trait") {
			break
		}
		if b := tcx.HirMaybeBodyOwnedBy(item); b != nil {
			f := &taitInBodyFinder{c: c}
			f.Self = f
			f.VisitExpr(b.Value)
		}
	case base.DefAssocTy, base.DefTyAlias, base.DefGlobalAsm:
	default:
		base.Bugf("collect: opaque_types_defined_by not defined for %v %s", tcx.DefKind(item), tcx.DefPathDebugStr(item))
	}
	return c.opaques
}

// ---- nested bodies ----

type nestedBodiesVisitor struct {
	hir.VisitorBase
	tcx    *middle.Ctxt
	root   base.DefId
	bodies []base.DefId
}

func (v *nestedBodiesVisitor) VisitNestedBody(id hir.BodyId) {
	d := v.tcx.HirBodyOwnerDefId(id)
	if v.tcx.TypeckRoot(d) == v.root {
		v.VisitBody(v.tcx.HirBody(id))
		v.bodies = append(v.bodies, d)
	}
}

// nestedBodiesWithin returns the closures and inline consts of a typeck
// root, nested ones before their parents (rustc nested_bodies_within).
func nestedBodiesWithin(tcx *middle.Ctxt, item base.DefId) []base.DefId {
	v := &nestedBodiesVisitor{tcx: tcx, root: item}
	v.Self = v
	v.VisitBody(tcx.HirBodyOwnedBy(item))
	return v.bodies
}
