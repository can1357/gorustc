package resolve

import (
	"cmp"
	"slices"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// lateVisitor is rustc's LateResolutionVisitor restricted to one owner.
// Lifetime resolution, diagnostics and lints are not ported (design §1).
//
// The rib stack of a namespace is the visitor's own ribs on top of the
// inherited, immutable frames of env (see [lateEnv]); only the own ribs
// are pushed and popped. Visitors are pooled: everything below out is
// scratch reused across owners.
type lateVisitor struct {
	syntax.DefaultVisitor
	tcx   *middle.Ctxt
	r     *Resolver
	info  *OwnerInfo
	owner base.DefId
	// ps is the parent scope; only its module changes.
	ps       ParentScope
	traitRef *Module
	selfItem bool
	env      *lateEnv
	// baseRibs and baseLabels are the numbers of inherited ribs.
	baseRibs   [2]int32
	baseLabels int32

	out *lateOwner

	ribs       [2][]lateRib
	binds      [2][]lateBinding
	labelRibs  []lateRib
	labelBinds []labelBinding
	moveScopes []moveScope

	// recs, rare, labelRecs and traitRecs collect the owner's results.
	recs      []resRecord
	rare      []hir.Res
	labelRecs []labelRecord
	traitRecs []traitRecord

	// Pattern bindings being collected (rustc's PatternBindings): sets
	// are contiguous ranges of patBinds; patBase is the first set of the
	// pattern being resolved.
	patSets  []patSet
	patBinds []lateBinding
	patBase  int

	segBuf []Segment
	// lastLocal is the binding of the last rib resolution of a local.
	lastLocal syntax.NodeId
	// lastExpr is the resolution of the last path expression resolved.
	lastExprId syntax.NodeId
	lastExpr   lower.PartialRes
	opts       ResolveOpts
	lexical    LexicalResolver
	features   *middle.Features
	moveExpr   bool
}

type patSet struct {
	or    bool
	start int32
}

var lateVisitorPool = sync.Pool{New: func() any {
	v := new(lateVisitor)
	v.opts = ResolveOpts{Late: true, RecordSegment: v.recordSegment}
	v.lexical = v.lexicalFirstSegment
	return v
}}

// newLateVisitor returns a visitor for owner info starting from env. Its
// setup is independent of the depth of env: nothing is copied.
func newLateVisitor(tcx *middle.Ctxt, r *Resolver, info *OwnerInfo, env *lateEnv) *lateVisitor {
	v := lateVisitorPool.Get().(*lateVisitor)
	v.tcx, v.r, v.info, v.owner = tcx, r, info, info.Def
	v.ps = ParentScope{Module: env.module, Expansion: base.RootExpn, MacroRules: &r.lateTables(tcx).noMacroRules}
	v.traitRef, v.selfItem, v.env = env.traitRef, env.selfItem, env
	v.baseRibs = [2]int32{env.total(base.TypeNS), env.total(base.ValueNS)}
	v.baseLabels = env.labelTotal()
	v.out = &lateOwner{r: r, info: info}
	if len(env.moveScopes) != 0 {
		v.moveScopes = append(v.moveScopes[:0], env.moveScopes...)
	}
	v.features = r.features
	v.moveExpr = v.features.Enabled("move_expr")
	return v
}

// finish builds the owner's result tables and returns the visitor to the
// pool.
func (v *lateVisitor) finish() *lateOwner {
	o := v.out
	o.partial = finishRecords(v.recs)
	if len(v.rare) != 0 {
		o.rare = slices.Clone(v.rare)
	}
	if len(v.labelRecs) != 0 {
		o.labels = slices.Clone(v.labelRecs)
		slices.SortFunc(o.labels, func(a, b labelRecord) int { return cmp.Compare(a.id, b.id) })
	}
	if len(v.traitRecs) != 0 {
		o.traits = slices.Clone(v.traitRecs)
		slices.SortFunc(o.traits, func(a, b traitRecord) int { return cmp.Compare(a.id, b.id) })
	}
	v.release()
	return o
}

// release clears the visitor and puts it back into the pool.
func (v *lateVisitor) release() {
	for ns := range v.ribs {
		v.ribs[ns] = v.ribs[ns][:0]
		clear(v.binds[ns])
		v.binds[ns] = v.binds[ns][:0]
	}
	v.labelRibs, v.labelBinds, v.moveScopes = v.labelRibs[:0], v.labelBinds[:0], v.moveScopes[:0]
	clear(v.rare)
	v.rare = v.rare[:0]
	clear(v.traitRecs)
	clear(v.patBinds)
	v.recs, v.labelRecs, v.traitRecs = v.recs[:0], v.labelRecs[:0], v.traitRecs[:0]
	v.patSets, v.patBinds, v.patBase, v.segBuf = v.patSets[:0], v.patBinds[:0], 0, v.segBuf[:0]
	v.tcx, v.r, v.info, v.env, v.out, v.traitRef, v.features = nil, nil, nil, nil, nil, nil, nil
	v.ps = ParentScope{}
	v.lastExpr = lower.PartialRes{}
	lateVisitorPool.Put(v)
}

// record records a path resolution (rustc's record_partial_res).
func (v *lateVisitor) record(id syntax.NodeId, pr lower.PartialRes) {
	v.recs = append(v.recs, v.makeRecord(id, pr, false))
}

// makeRecord encodes a resolution.
func (v *lateVisitor) makeRecord(id syntax.NodeId, pr lower.PartialRes, ifAbsent bool) resRecord {
	r := pr.Base.R
	rec := resRecord{id: id, binding: pr.Base.Binding, unresolved: int32(pr.UnresolvedSegments), ifAbsent: ifAbsent}
	if isRare(r) {
		v.rare = append(v.rare, r)
		rec.rare = int32(len(v.rare))
		return rec
	}
	rec.def, rec.defKind, rec.kind, rec.prim, rec.traitImpl = r.DefId, r.Def, r.Kind, r.Prim, r.IsTraitImpl
	return rec
}

// synthetic requests the anon const rustc's lowering creates for node id
// (see [lower.SyntheticConst]). The request is recorded in the owner's
// result; the definition is created at once, unless the crate is being
// force-resolved, which creates all of them afterwards in owner order so
// that their DefIndexes do not depend on goroutine scheduling.
func (v *lateVisitor) synthetic(kind lower.SyntheticConst, id syntax.NodeId, sp base.Span) {
	v.out.synth = append(v.out.synth, synthReq{kind: kind, id: id, span: sp})
	if !v.r.lateTables(v.tcx).deferSynthetic.Load() {
		v.r.CreateSyntheticConst(v.tcx, uint8(kind), id, v.owner, sp)
	}
}

// snapshot captures the visitor state for an owner nested at this point:
// a frame holding the visitor's own ribs on top of the inherited chain.
func (v *lateVisitor) snapshot() *lateEnv {
	e := &lateEnv{
		module:   v.ps.Module,
		traitRef: v.traitRef,
		selfItem: v.selfItem,
	}
	if len(v.moveScopes) != 0 {
		e.moveScopes = slices.Clone(v.moveScopes)
	}
	if len(v.ribs[0]) == 0 && len(v.ribs[1]) == 0 && len(v.labelRibs) == 0 {
		// Nothing pushed: share the inherited frame.
		b := v.env
		e.parent, e.depth, e.labelDepth = b.parent, b.depth, b.labelDepth
		e.ribs, e.binds, e.labelRibs, e.labelBinds = b.ribs, b.binds, b.labelRibs, b.labelBinds
		return e
	}
	e.parent, e.depth, e.labelDepth = v.env, v.baseRibs, v.baseLabels
	for ns := range v.ribs {
		e.ribs[ns] = slices.Clone(v.ribs[ns])
		e.binds[ns] = slices.Clone(v.binds[ns])
	}
	e.labelRibs = slices.Clone(v.labelRibs)
	e.labelBinds = slices.Clone(v.labelBinds)
	return e
}

func (v *lateVisitor) setNested(id syntax.NodeId, e *lateEnv) {
	if v.out.nested == nil {
		v.out.nested = map[syntax.NodeId]*lateEnv{}
	}
	v.out.nested[id] = e
}

// ---- rib stack ----

func (v *lateVisitor) pushRib(ns base.Namespace, r lateRib) {
	r.start = int32(len(v.binds[ns]))
	v.ribs[ns] = append(v.ribs[ns], r)
}

func (v *lateVisitor) popRib(ns base.Namespace) {
	n := len(v.ribs[ns]) - 1
	v.binds[ns] = v.binds[ns][:v.ribs[ns][n].start]
	v.ribs[ns] = v.ribs[ns][:n]
}

func (v *lateVisitor) withRib(ns base.Namespace, r lateRib, f func()) {
	v.pushRib(ns, r)
	f()
	v.popRib(ns)
}

// bind adds a binding to the innermost rib of ns, which is always one of
// the owner's own ribs.
func (v *lateVisitor) bind(ns base.Namespace, key base.IdentKey, res lower.Res) {
	if len(v.ribs[ns]) == 0 {
		base.Bugf("resolve: binding into an inherited rib")
	}
	v.binds[ns] = append(v.binds[ns], lateBinding{key, res})
}

// totalRibs returns the absolute number of ribs of ns.
func (v *lateVisitor) totalRibs(ns base.Namespace) int32 {
	return v.baseRibs[ns] + int32(len(v.ribs[ns]))
}

// ribIter walks the ribs of one namespace (or the label ribs) from the
// innermost: the visitor's own, then each inherited frame.
type ribIter struct {
	e     *lateEnv
	ribs  []lateRib
	binds []lateBinding
	base  int32
	i     int
	ns    base.Namespace
}

func (v *lateVisitor) ribsFromTop(ns base.Namespace) ribIter {
	return ribIter{e: v.env, ribs: v.ribs[ns], binds: v.binds[ns], base: v.baseRibs[ns], i: len(v.ribs[ns]), ns: ns}
}

// next returns the next rib outward, its bindings and its absolute index.
func (it *ribIter) next() (*lateRib, []lateBinding, int32, bool) {
	for it.i == 0 {
		if it.e == nil {
			return nil, nil, 0, false
		}
		e := it.e
		it.ribs, it.binds, it.base, it.i = e.ribs[it.ns], e.binds[it.ns], e.depth[it.ns], len(e.ribs[it.ns])
		it.e = e.parent
	}
	it.i--
	rib := &it.ribs[it.i]
	end := int32(len(it.binds))
	if it.i+1 < len(it.ribs) {
		end = it.ribs[it.i+1].start
	}
	return rib, it.binds[rib.start:end], it.base + int32(it.i), true
}

// labelIter walks the label ribs from the innermost.
type labelIter struct {
	e     *lateEnv
	ribs  []lateRib
	binds []labelBinding
	i     int
}

func (v *lateVisitor) labelsFromTop() labelIter {
	return labelIter{e: v.env, ribs: v.labelRibs, binds: v.labelBinds, i: len(v.labelRibs)}
}

func (it *labelIter) next() (*lateRib, []labelBinding, bool) {
	for it.i == 0 {
		if it.e == nil {
			return nil, nil, false
		}
		e := it.e
		it.ribs, it.binds, it.i = e.labelRibs, e.labelBinds, len(e.labelRibs)
		it.e = e.parent
	}
	it.i--
	rib := &it.ribs[it.i]
	end := int32(len(it.binds))
	if it.i+1 < len(it.ribs) {
		end = it.ribs[it.i+1].start
	}
	return rib, it.binds[rib.start:end], true
}

func (v *lateVisitor) pushLabelRib(r lateRib) {
	r.start = int32(len(v.labelBinds))
	v.labelRibs = append(v.labelRibs, r)
}

func (v *lateVisitor) popLabelRib() {
	n := len(v.labelRibs) - 1
	v.labelBinds = v.labelBinds[:v.labelRibs[n].start]
	v.labelRibs = v.labelRibs[:n]
}

func (v *lateVisitor) withLabelRib(r lateRib, f func()) {
	v.pushLabelRib(r)
	f()
	v.popLabelRib()
}

func (v *lateVisitor) withSelfRib(ns base.Namespace, res hir.Res, f func()) {
	v.withRib(ns, lateRib{kind: lrNormal}, func() {
		v.bind(ns, base.IdentKey{Name: syntax.KwSelfUpper}, lower.Res{R: res})
		f()
	})
}

func (v *lateVisitor) withStaticRib(f func()) {
	v.withRib(base.ValueNS, lateRib{kind: lrItem}, func() { v.withRib(base.TypeNS, lateRib{kind: lrItem}, f) })
}

// withConstantRib is rustc's with_constant_rib.
func (v *lateVisitor) withConstantRib(isRepeat, hasGenerics bool, f func()) {
	v.pushRib(base.ValueNS, lateRib{kind: lrConstantItem, noGenerics: !hasGenerics})
	v.pushRib(base.TypeNS, lateRib{kind: lrConstantItem, noGenerics: !(hasGenerics || isRepeat)})
	v.pushLabelRib(lateRib{kind: lrConstantItem, noGenerics: !hasGenerics})
	f()
	v.popLabelRib()
	v.popRib(base.TypeNS)
	v.popRib(base.ValueNS)
}

func (v *lateVisitor) withMoveExprScope(some bool, f func()) {
	if !v.moveExpr {
		f()
		return
	}
	v.moveScopes = append(v.moveScopes, moveScope{some: some, firstRib: v.totalRibs(base.ValueNS)})
	f()
	v.moveScopes = v.moveScopes[:len(v.moveScopes)-1]
}

func (v *lateVisitor) withMoveExprInitializer(f func()) {
	n := len(v.moveScopes)
	if n == 0 || !v.moveScopes[n-1].some {
		f()
		return
	}
	top := v.moveScopes[n-1]
	v.moveScopes = v.moveScopes[:n-1]
	v.withRib(base.ValueNS, lateRib{kind: lrMoveExpr, firstRib: top.firstRib}, f)
	v.moveScopes = append(v.moveScopes, top)
}

// ---- owners ----

func (v *lateVisitor) resolveOwner() {
	switch v.info.Kind {
	case OwnerCrate:
	case OwnerItem:
		v.withMoveExprScope(false, func() { v.resolveItem(v.info.Item) })
	case OwnerTraitItem:
		v.resolveTraitItem(v.info.Assoc)
	case OwnerImplItem:
		v.resolveImplItem(v.info.Assoc)
	case OwnerForeignItem:
		v.resolveForeignItem(v.info.Foreign)
	}
}

// VisitItem is reached for items nested in the owner (statement items):
// they are separate owners, resolved from a snapshot of this point.
func (v *lateVisitor) VisitItem(_ syntax.Visitor, it *syntax.Item) {
	if _, ok := it.Kind.(*syntax.MacCall); ok {
		base.Bugf("resolve: unexpanded macro in late resolution")
	}
	e := v.snapshot()
	if v.moveExpr {
		e.moveScopes = append(e.moveScopes, moveScope{})
	}
	v.setNested(it.ID, e)
}

func (v *lateVisitor) VisitForeignItem(_ syntax.Visitor, it *syntax.ForeignItem) {
	v.setNested(it.ID, v.snapshot())
}

func (v *lateVisitor) VisitAssocItem(_ syntax.Visitor, it *syntax.AssocItem, _ syntax.AssocCtxt) {
	base.Bugf("resolve: associated item reached outside its container")
}

func (v *lateVisitor) VisitAttribute(syntax.Visitor, *syntax.Attribute) {}

func (v *lateVisitor) VisitLifetime(syntax.Visitor, *syntax.Lifetime, syntax.LifetimeCtxt) {}

// resolveItem is rustc's resolve_item for the owner item it.
func (v *lateVisitor) resolveItem(it *syntax.Item) {
	switch k := it.Kind.(type) {
	case *syntax.TyAlias:
		v.withGenericParamRib(k.Generics.Params, nil, lrItem, func() { syntax.WalkItem(v, it) })
	case *syntax.Fn:
		v.withGenericParamRib(k.Generics.Params, k.Sig.Decl.Inputs, lrItem, func() { syntax.WalkItem(v, it) })
		v.resolveDefineOpaques(k.DefineOpaque)
	case *syntax.ItemEnum:
		v.resolveAdt(it, &k.Generics)
	case *syntax.ItemStruct:
		v.resolveAdt(it, &k.Generics)
	case *syntax.ItemUnion:
		v.resolveAdt(it, &k.Generics)
	case *syntax.Impl:
		v.resolveImplementation(k)
	case *syntax.Trait:
		v.resolveRestrictionPath(&k.ImplRestriction.Kind)
		v.withGenericParamRib(k.Generics.Params, nil, lrItem, func() {
			v.withSelfRib(base.TypeNS, hir.SelfTyParamRes(v.owner), func() {
				v.VisitGenerics(v, &k.Generics)
				for _, b := range k.Bounds {
					v.VisitParamBound(v, b, syntax.BoundKindSuperTraits)
				}
				e := v.snapshot()
				for _, ai := range k.Items {
					v.setNested(ai.ID, e)
				}
			})
		})
	case *syntax.TraitAlias:
		v.withGenericParamRib(k.Generics.Params, nil, lrItem, func() {
			v.withSelfRib(base.TypeNS, hir.SelfTyParamRes(v.owner), func() {
				v.VisitGenerics(v, &k.Generics)
				for _, b := range k.Bounds {
					v.VisitParamBound(v, b, syntax.BoundKindBound)
				}
			})
		})
	case *syntax.ItemMod:
		// The items of a module are owners starting from the module rib.
	case *syntax.StaticItem:
		v.withStaticRib(func() {
			v.VisitTy(v, k.Ty)
			if k.Expr != nil {
				v.withConstantRib(false, true, func() { v.VisitExpr(v, k.Expr) })
			}
		})
		v.resolveDefineOpaques(k.DefineOpaque)
		v.resolveEii(k.EiiImpl)
	case *syntax.ConstItem:
		v.withGenericParamRib(k.Generics.Params, nil, lrItem, func() {
			v.VisitGenerics(v, &k.Generics)
			v.VisitTy(v, k.Ty)
			v.resolveConstItemRhs(k.Body)
		})
		v.resolveDefineOpaques(k.DefineOpaque)
	case *syntax.ConstBlockItem:
		v.withGenericParamRib(nil, nil, lrItem, func() {
			v.withConstantRib(false, true, func() { v.resolveLabeledBlock(nil, k.Block.ID, k.Block) })
		})
	case *syntax.ItemUse, *syntax.ItemExternCrate:
	case *syntax.ItemMacroDef:
		if d := k.Def.EiiDeclaration; d != nil {
			v.smartResolvePath(it.ID, nil, &d.ForeignItem, pathSource{kind: psExternItemImpl})
		}
	case *syntax.ForeignMod:
		e := v.snapshot()
		for _, fi := range k.Items {
			v.setNested(fi.ID, e)
		}
	case *syntax.InlineAsm:
		v.VisitInlineAsm(v, k)
	case *syntax.Delegation:
		base.Unsupportedf(it.Span, "delegation (`reuse`) items")
	case *syntax.TestBinderConstraints:
		base.Unsupportedf(it.Span, "rustc test binder items")
	default:
		base.Bugf("resolve: unexpected item kind %T in late resolution", k)
	}
}

func (v *lateVisitor) resolveAdt(it *syntax.Item, g *syntax.Generics) {
	old := v.selfItem
	v.selfItem = true
	v.withGenericParamRib(g.Params, nil, lrItem, func() {
		v.withSelfRib(base.TypeNS, hir.SelfTyAliasRes(v.owner, false), func() { syntax.WalkItem(v, it) })
	})
	v.selfItem = old
}

// resolveImplementation is rustc's resolve_implementation for the owner
// impl; the impl items get the environment of rustc's loop over them.
func (v *lateVisitor) resolveImplementation(impl *syntax.Impl) {
	v.withGenericParamRib(impl.Generics.Params, nil, lrItem, func() {
		v.withSelfRib(base.TypeNS, hir.SelfTyParamRes(middle.CrateRoot(v.r.Krate)), func() {
			traitMod, ofTrait := v.resolveImplTraitRef(impl)
			old := v.traitRef
			v.traitRef = traitMod
			v.withSelfRib(base.TypeNS, hir.SelfTyAliasRes(v.owner, traitMod != nil), func() {
				if impl.OfTrait != nil {
					syntax.WalkTraitRef(v, &impl.OfTrait.TraitRef)
				}
				v.VisitTy(v, impl.SelfTy)
				v.VisitGenerics(v, &impl.Generics)
				v.withSelfRib(base.ValueNS, hir.SelfCtorRes(v.owner), func() {
					e := v.snapshot()
					e.implOfTrait = ofTrait
					e.selfTyId = impl.SelfTy.ID
					for _, ai := range impl.Items {
						v.setNested(ai.ID, e)
					}
				})
			})
			v.traitRef = old
		})
	})
}

// resolveImplTraitRef resolves the trait path of a trait impl (rustc's
// with_optional_trait_ref) and returns the trait's module.
func (v *lateVisitor) resolveImplTraitRef(impl *syntax.Impl) (*Module, bool) {
	if impl.OfTrait == nil {
		return nil, false
	}
	tr := &impl.OfTrait.TraitRef
	pr := v.smartResolvePathFragment(nil, v.segments(&tr.Path), pathSource{kind: psTrait}, tr.RefID, tr.Path.Span, true)
	if pr.UnresolvedSegments == 0 {
		if def, ok := pr.Base.R.OptDefId(); ok {
			return v.r.ExpectModule(def), true
		}
	}
	return nil, true
}

func (v *lateVisitor) resolveTraitItem(it *syntax.AssocItem) {
	switch k := it.Kind.(type) {
	case *syntax.ConstItem:
		v.withGenericParamRib(k.Generics.Params, nil, lrAssocItem, func() {
			v.VisitGenerics(v, &k.Generics)
			v.VisitTy(v, k.Ty)
			v.resolveConstItemRhs(k.Body)
		})
		v.resolveDefineOpaques(k.DefineOpaque)
	case *syntax.Fn:
		v.withGenericParamRib(k.Generics.Params, k.Sig.Decl.Inputs, lrAssocItem, func() {
			syntax.WalkAssocItem(v, it, syntax.AssocTrait)
		})
		v.resolveDefineOpaques(k.DefineOpaque)
	case *syntax.TyAlias:
		v.withGenericParamRib(k.Generics.Params, nil, lrAssocItem, func() {
			syntax.WalkAssocItem(v, it, syntax.AssocTrait)
		})
	case *syntax.Delegation:
		base.Unsupportedf(it.Span, "delegation (`reuse`) items")
	default:
		base.Bugf("resolve: unexpected trait item kind %T", k)
	}
}

func (v *lateVisitor) resolveImplItem(it *syntax.AssocItem) {
	ctxt := syntax.AssocInherentImpl
	if v.env.implOfTrait {
		ctxt = syntax.AssocTraitImpl
	}
	switch k := it.Kind.(type) {
	case *syntax.ConstItem:
		v.withGenericParamRib(k.Generics.Params, nil, lrAssocItem, func() {
			v.checkTraitItem(it.ID, k.Ident, base.ValueNS, base.DefAssocConst)
			v.VisitGenerics(v, &k.Generics)
			v.VisitTy(v, k.Ty)
			v.resolveConstItemRhs(k.Body)
		})
		v.resolveDefineOpaques(k.DefineOpaque)
	case *syntax.Fn:
		v.withGenericParamRib(k.Generics.Params, k.Sig.Decl.Inputs, lrAssocItem, func() {
			v.checkTraitItem(it.ID, k.Ident, base.ValueNS, base.DefAssocFn)
			syntax.WalkAssocItem(v, it, ctxt)
		})
		v.resolveDefineOpaques(k.DefineOpaque)
	case *syntax.TyAlias:
		v.withGenericParamRib(k.Generics.Params, nil, lrAssocItem, func() {
			v.checkTraitItem(it.ID, k.Ident, base.TypeNS, base.DefAssocTy)
			syntax.WalkAssocItem(v, it, ctxt)
		})
	case *syntax.Delegation:
		base.Unsupportedf(it.Span, "delegation (`reuse`) items")
	default:
		base.Bugf("resolve: unexpected impl item kind %T", k)
	}
}

// checkTraitItem records the trait item an impl item implements (rustc's
// check_trait_item).
func (v *lateVisitor) checkTraitItem(id syntax.NodeId, ident base.Ident, ns base.Namespace, want base.DefKind) {
	if v.traitRef == nil {
		return
	}
	v.record(id, lower.PartialRes{Base: lower.Res{R: v.r.traitItemRes(v.traitRef, ident, ns, want)}})
}

// traitItemRes is the item of trait module tm an impl item named ident
// implements (rustc check_trait_item): matched by name and namespace,
// hygienically (the ident is normalized to macros 2.0 and adjusted to the
// trait's expansion).
func (r *Resolver) traitItemRes(tm *Module, ident base.Ident, ns base.Namespace, want base.DefKind) hir.Res {
	ctxt := ident.Span.Ctxt
	ctxt.NormalizeToMacros20AndAdjust(tm.Expansion)
	d := r.ModuleBinding(tm, BindingKey{Ident: base.IdentKey{Name: ident.Name, Ctxt: ctxt}, Ns: ns})
	if d == nil {
		base.Bugf("resolve: `%s` is not a member of trait %v", ident.Name, tm.DefId)
	}
	res := d.Res()
	if !res.IsDef(want) {
		base.Bugf("resolve: impl item `%s` does not match the kind of the trait item", ident.Name)
	}
	return res
}

func (v *lateVisitor) resolveForeignItem(fi *syntax.ForeignItem) {
	switch k := fi.Kind.(type) {
	case *syntax.TyAlias:
		v.withGenericParamRib(k.Generics.Params, nil, lrItem, func() { syntax.WalkForeignItem(v, fi) })
	case *syntax.Fn:
		v.withGenericParamRib(k.Generics.Params, nil, lrItem, func() { syntax.WalkForeignItem(v, fi) })
	case *syntax.StaticItem:
		v.withStaticRib(func() { syntax.WalkForeignItem(v, fi) })
	default:
		base.Bugf("resolve: unexpected foreign item kind %T", k)
	}
}

func (v *lateVisitor) resolveDefineOpaques(ps []syntax.OpaquePath) {
	for i := range ps {
		v.smartResolvePath(ps[i].ID, nil, &ps[i].Path, pathSource{kind: psDefineOpaques})
	}
}

func (v *lateVisitor) resolveEii(e *syntax.EiiImpl) {
	if e == nil {
		return
	}
	if e.KnownEiiMacroResolution != nil {
		v.smartResolvePath(e.NodeID, nil, e.KnownEiiMacroResolution, pathSource{kind: psExternItemImpl})
	} else {
		v.smartResolvePath(e.NodeID, nil, &e.EiiMacroPath, pathSource{kind: psMacro})
	}
}

func (v *lateVisitor) resolveRestrictionPath(rk *syntax.RestrictionKind) {
	if rk.Restricted {
		v.smartResolvePath(rk.ID, nil, rk.Path, pathSource{kind: psModule})
	}
}

func (v *lateVisitor) resolveConstItemRhs(body *syntax.Expr) {
	if body != nil {
		v.withConstantRib(false, true, func() { v.VisitExpr(v, body) })
	}
}

// ---- generics ----

// withGenericParamRib is rustc's with_const_and_generic_param_rib: one rib
// per namespace holding the parameters (and the argument-position const
// parameters of a function).
func (v *lateVisitor) withGenericParamRib(params []*syntax.GenericParam, inputs []*syntax.Param, kind lateRibKind, f func()) {
	v.pushRib(base.ValueNS, lateRib{kind: kind})
	v.pushRib(base.TypeNS, lateRib{kind: kind})
	for _, p := range params {
		var ns base.Namespace
		var dk base.DefKind
		switch p.Kind.(type) {
		case *syntax.GenericParamType:
			ns, dk = base.TypeNS, base.DefTyParam
		case *syntax.GenericParamConst:
			ns, dk = base.ValueNS, base.DefConstParam
		default:
			continue
		}
		var res hir.Res
		switch {
		case kind == lrItem || kind == lrAssocItem:
			res = hir.DefRes(hir.Kind(dk), v.r.LocalDefId(p.ID))
		case dk == base.DefTyParam && v.features.Enabled("non_lifetime_binders"):
			res = hir.DefRes(hir.Kind(dk), v.r.LocalDefId(p.ID))
		default:
			res = hir.ErrRes
		}
		v.record(p.ID, lower.PartialRes{Base: lower.Res{R: res}})
		v.bind(ns, p.Ident.Macros20Key(), lower.Res{R: res})
	}
	for _, p := range inputs {
		if !p.HasConstKeyword {
			continue
		}
		id, ok := p.ConstParamIdent()
		if !ok {
			continue
		}
		res := hir.DefRes(hir.Kind(base.DefConstParam), v.r.LocalDefId(p.ID))
		v.record(p.ID, lower.PartialRes{Base: lower.Res{R: res}})
		v.bind(base.ValueNS, id.Macros20Key(), lower.Res{R: res})
	}
	f()
	v.popRib(base.TypeNS)
	v.popRib(base.ValueNS)
}

// pushBanRibs pushes the forward-declaration ban ribs for the parameters
// params[from:] (rustc's forward_ty_ban_rib / forward_const_ban_rib).
func (v *lateVisitor) pushBanRibs(params []*syntax.GenericParam, from int, addSelf, empty bool) {
	v.pushRib(base.TypeNS, lateRib{kind: lrForwardGenericParamBan})
	v.pushRib(base.ValueNS, lateRib{kind: lrForwardGenericParamBan})
	if empty {
		return
	}
	for _, p := range params[from:] {
		key := base.IdentKey{Name: p.Ident.Name}
		switch p.Kind.(type) {
		case *syntax.GenericParamType:
			v.bind(base.TypeNS, key, lower.Res{R: hir.ErrRes})
		case *syntax.GenericParamConst:
			v.bind(base.ValueNS, key, lower.Res{R: hir.ErrRes})
		}
	}
	if addSelf {
		v.bind(base.TypeNS, base.IdentKey{Name: syntax.KwSelfUpper}, lower.Res{R: hir.ErrRes})
	}
}

func (v *lateVisitor) popBanRibs() {
	v.popRib(base.ValueNS)
	v.popRib(base.TypeNS)
}

// visitGenericParams is rustc's visit_generic_params.
func (v *lateVisitor) visitGenericParams(params []*syntax.GenericParam, addSelfUpper bool) {
	gcpt := v.features.Enabled("generic_const_parameter_types")
	for i, p := range params {
		switch k := p.Kind.(type) {
		case *syntax.GenericParamLifetime:
		case *syntax.GenericParamType:
			for _, b := range p.Bounds {
				v.VisitParamBound(v, b, syntax.BoundKindBound)
			}
			if k.Default != nil {
				v.pushBanRibs(params, i, addSelfUpper, false)
				v.VisitTy(v, k.Default)
				v.popBanRibs()
			}
		case *syntax.GenericParamConst:
			v.pushBanRibs(params, i, addSelfUpper, !gcpt)
			v.resolveConstParamType(k.Ty)
			v.popBanRibs()
			if k.Default != nil {
				v.pushBanRibs(params, i, addSelfUpper, false)
				v.resolveAnonConst(k.Default, acConstArg)
				v.popBanRibs()
			}
		}
	}
}

func (v *lateVisitor) resolveConstParamType(t *syntax.Ty) {
	if v.features.Enabled("generic_const_parameter_types") {
		v.VisitTy(v, t)
		return
	}
	v.pushRib(base.TypeNS, lateRib{kind: lrConstParamTy})
	v.pushRib(base.ValueNS, lateRib{kind: lrConstParamTy})
	v.VisitTy(v, t)
	v.popRib(base.ValueNS)
	v.popRib(base.TypeNS)
}

func (v *lateVisitor) VisitGenerics(_ syntax.Visitor, g *syntax.Generics) {
	v.visitGenericParams(g.Params, v.selfItem)
	for _, p := range g.WhereClause.Predicates {
		v.VisitWherePredicate(v, p)
	}
}

func (v *lateVisitor) VisitClosureBinder(_ syntax.Visitor, b *syntax.ClosureBinder) {
	if b.Present {
		v.visitGenericParams(b.GenericParams, v.selfItem)
	}
}

func (v *lateVisitor) VisitWherePredicate(_ syntax.Visitor, p *syntax.WherePredicate) {
	bp, ok := p.Kind.(*syntax.WhereBoundPredicate)
	if !ok {
		syntax.WalkWherePredicate(v, p)
		return
	}
	v.withGenericParamRib(bp.BoundGenericParams, nil, lrNormal, func() {
		v.visitGenericParams(bp.BoundGenericParams, false)
		v.VisitTy(v, bp.BoundedTy)
		for _, b := range bp.Bounds {
			v.VisitParamBound(v, b, syntax.BoundKindBound)
		}
	})
}

func (v *lateVisitor) VisitPolyTraitRef(_ syntax.Visitor, p *syntax.PolyTraitRef) {
	v.withGenericParamRib(p.BoundGenericParams, nil, lrNormal, func() {
		v.visitGenericParams(p.BoundGenericParams, false)
		v.smartResolvePath(p.TraitRef.RefID, nil, &p.TraitRef.Path, pathSource{kind: psTrait, aliasMaybe: true})
		v.VisitTraitRef(v, &p.TraitRef)
	})
}

func (v *lateVisitor) VisitPreciseCapturingArg(_ syntax.Visitor, a syntax.PreciseCapturingArg) {
	pp, ok := a.(*syntax.PreciseCapturingPath)
	if !ok {
		return
	}
	ident := pp.Path.Segments[0].Ident
	ns := base.TypeNS
	if !v.maybeResolvable(ident, base.TypeNS) && v.maybeResolvable(ident, base.ValueNS) {
		ns = base.ValueNS
	}
	v.smartResolvePath(pp.ID, nil, &pp.Path, pathSource{kind: psPreciseCapturingArg, ns: ns})
	syntax.WalkPreciseCapturingArg(v, a)
}

func (v *lateVisitor) VisitGenericArg(_ syntax.Visitor, a syntax.GenericArg) {
	switch k := a.(type) {
	case *syntax.Ty:
		if p, ok := k.Kind.(*syntax.TyPath); ok && p.QSelf == nil && p.Path.IsSingleArglessIdent() {
			ident := p.Path.Segments[0].Ident
			if !v.maybeResolvable(ident, base.TypeNS) && v.maybeResolvable(ident, base.ValueNS) {
				var pr lower.PartialRes
				v.resolveAnonConstManual(true, acConstArg, func() {
					pr = v.smartResolvePath(k.ID, nil, &p.Path, pathSource{kind: psExpr})
					v.VisitPath(v, &p.Path)
				})
				v.maybeCreateConstPathArg(k, pr)
				return
			}
		}
		v.VisitTy(v, k)
	case *syntax.AnonConst:
		v.resolveAnonConst(k, acConstArg)
	}
}

// maybeCreateConstPathArg creates the anon const rustc's lowering creates
// for a type argument that resolved to a value other than a const
// parameter (lower_const_path_to_const_arg).
func (v *lateVisitor) maybeCreateConstPathArg(t *syntax.Ty, pr lower.PartialRes) {
	if pr.UnresolvedSegments != 0 || pr.Base.R.MatchesNs(base.TypeNS) || pr.Base.R.IsDef(base.DefConstParam) {
		return
	}
	v.synthetic(lower.SyntheticConstPathArg, t.ID, t.Span)
}

func (v *lateVisitor) VisitAssocItemConstraint(_ syntax.Visitor, c *syntax.AssocItemConstraint) {
	if c.GenArgs != nil {
		v.VisitGenericArgs(v, c.GenArgs)
	}
	switch k := c.Kind.(type) {
	case *syntax.AssocConstraintEquality:
		switch t := k.Term.(type) {
		case *syntax.Ty:
			v.VisitTy(v, t)
		case *syntax.AnonConst:
			v.resolveAnonConst(t, acConstArg)
		}
	case *syntax.AssocConstraintBound:
		for _, b := range k.Bounds {
			v.VisitParamBound(v, b, syntax.BoundKindBound)
		}
	}
}

func (v *lateVisitor) VisitPathSegment(_ syntax.Visitor, s *syntax.PathSegment) {
	switch a := s.Args.(type) {
	case *syntax.AngleBracketedArgs:
		syntax.WalkGenericArgs(v, a)
	case *syntax.ParenthesizedArgs:
		for _, p := range a.Inputs {
			v.VisitTy(v, p.Ty)
		}
		v.VisitFnRetTy(v, &a.Output)
	}
}

// ---- types ----

func (v *lateVisitor) VisitTy(_ syntax.Visitor, t *syntax.Ty) {
	switch k := t.Kind.(type) {
	case *syntax.TyPath:
		src := pathSource{kind: psType}
		if n := len(k.Path.Segments); n > 0 {
			if _, ok := k.Path.Segments[n-1].Args.(*syntax.ParenthesizedElidedArgs); ok {
				src = pathSource{kind: psReturnTypeNotation}
			}
		}
		v.smartResolvePath(t.ID, k.QSelf, &k.Path, src)
		syntax.WalkTy(v, t)
	case *syntax.TyImplicitSelf:
		res := hir.ErrRes
		var lr lower.Res
		if d, rr, isRib, ok := v.resolveIdentInLexicalScope(base.Ident{Name: syntax.KwSelfUpper}, base.TypeNS, true); ok {
			if isRib {
				lr = rr
			} else {
				res = d.Res()
				lr = lower.Res{R: res}
			}
		} else {
			lr = lower.Res{R: res}
		}
		v.record(t.ID, lower.PartialRes{Base: lr})
		syntax.WalkTy(v, t)
	case *syntax.FnPtrTy:
		v.withGenericParamRib(k.GenericParams, nil, lrNormal, func() {
			v.visitGenericParams(k.GenericParams, false)
			v.resolveFnSignature(nil, k.Decl.Inputs, &k.Decl.Output)
		})
	case *syntax.UnsafeBinderTy:
		v.withGenericParamRib(k.GenericParams, nil, lrNormal, func() {
			v.visitGenericParams(k.GenericParams, false)
			v.VisitTy(v, k.InnerTy)
		})
	case *syntax.TyArray:
		v.VisitTy(v, k.Elem)
		v.resolveAnonConst(k.Len, acArrayLength)
	case *syntax.TyGcaMacro:
		v.resolveAnonConstManual(true, acConstArg, func() { v.resolveExpr(k.Expr) })
	case *syntax.MacCall:
		base.Bugf("resolve: unexpanded type macro")
	default:
		syntax.WalkTy(v, t)
	}
}

func (v *lateVisitor) VisitTyPat(_ syntax.Visitor, t *syntax.TyPattern) {
	switch k := t.Kind.(type) {
	case *syntax.TyPatRange:
		if k.Start != nil {
			v.resolveAnonConst(k.Start, acConstArg)
		}
		if k.End != nil {
			v.resolveAnonConst(k.End, acConstArg)
		}
	case *syntax.TyPatOr:
		for _, p := range k.Pats {
			v.VisitTyPat(v, p)
		}
	}
}

// ---- functions ----

func (v *lateVisitor) VisitFn(_ syntax.Visitor, fk syntax.FnKind, _ []*syntax.Attribute, _ base.Span, _ syntax.NodeId) {
	if fk.Kind == syntax.FnKindFn && (fk.Ctxt.Kind == syntax.FnCtxtForeign || fk.Fn.Body == nil) {
		f := fk.Fn
		v.VisitGenerics(v, &f.Generics)
		v.resolveConstParamTypes(f.Sig.Decl.Inputs)
		v.resolveFnSignature(nil, f.Sig.Decl.Inputs, &f.Sig.Decl.Output)
		return
	}
	if fk.Kind == syntax.FnKindFn {
		v.resolveEii(fk.Fn.EiiImpl)
	}
	v.withRib(base.ValueNS, lateRib{kind: lrFnOrCoroutine}, func() {
		v.withLabelRib(lateRib{kind: lrFnOrCoroutine}, func() {
			if fk.Kind == syntax.FnKindFn {
				f := fk.Fn
				v.VisitGenerics(v, &f.Generics)
				v.resolveConstParamTypes(f.Sig.Decl.Inputs)
				v.resolveFnSignature(f.Sig.Decl.Inputs, f.Sig.Decl.Inputs, &f.Sig.Decl.Output)
				if f.Contract != nil {
					v.VisitContract(v, f.Contract)
				}
				if f.Body != nil {
					v.VisitBlock(v, f.Body)
				}
				return
			}
			c := fk.Closure
			v.VisitClosureBinder(v, &c.Binder)
			v.resolveParams(c.FnDecl.Inputs)
			v.VisitFnRetTy(v, &c.FnDecl.Output)
			v.VisitExpr(v, c.Body)
		})
	})
}

func (v *lateVisitor) resolveConstParamTypes(inputs []*syntax.Param) {
	for _, p := range inputs {
		if p.HasConstKeyword {
			v.resolveConstParamType(p.Ty)
		}
	}
}

// resolveFnSignature is rustc's resolve_fn_signature / resolve_fn_params
// without lifetime elision: the patterns of pats (nil: no patterns) are
// resolved and bound first, then the types of tys and the return type.
// Argument-position const parameters are skipped.
func (v *lateVisitor) resolveFnSignature(pats, tys []*syntax.Param, out *syntax.FnRetTy) {
	v.beginPattern()
	for _, p := range pats {
		if !p.HasConstKeyword {
			v.resolvePattern(p.Pat)
		}
	}
	v.applyPatternBindings()
	for _, p := range tys {
		if !p.HasConstKeyword {
			v.VisitTy(v, p.Ty)
		}
	}
	v.VisitFnRetTy(v, out)
}

func (v *lateVisitor) resolveParams(params []*syntax.Param) {
	v.beginPattern()
	for _, p := range params {
		v.resolvePattern(p.Pat)
	}
	v.applyPatternBindings()
	for _, p := range params {
		v.VisitTy(v, p.Ty)
	}
}

func (v *lateVisitor) VisitInlineAsm(_ syntax.Visitor, a *syntax.InlineAsm) {
	for i := range a.Operands {
		op := &a.Operands[i]
		switch op.Kind {
		case syntax.AsmOperandIn, syntax.AsmOperandInOut:
			v.VisitExpr(v, op.Expr)
		case syntax.AsmOperandOut:
			if op.Expr != nil {
				v.VisitExpr(v, op.Expr)
			}
		case syntax.AsmOperandSplitInOut:
			v.VisitExpr(v, op.Expr)
			if op.OutExpr != nil {
				v.VisitExpr(v, op.OutExpr)
			}
		case syntax.AsmOperandConst:
			v.resolveAnonConst(op.AnonConst, acInlineConst)
		case syntax.AsmOperandSym:
			v.VisitInlineAsmSym(v, op.Sym)
		case syntax.AsmOperandLabel:
			v.VisitBlock(v, op.Block)
		}
	}
}

func (v *lateVisitor) VisitInlineAsmSym(_ syntax.Visitor, s *syntax.InlineAsmSym) {
	v.withRib(base.ValueNS, lateRib{kind: lrInlineAsmSym}, func() {
		v.withRib(base.TypeNS, lateRib{kind: lrInlineAsmSym}, func() {
			v.withLabelRib(lateRib{kind: lrInlineAsmSym}, func() {
				v.smartResolvePath(s.ID, s.QSelf, &s.Path, pathSource{kind: psExpr})
				syntax.WalkInlineAsmSym(v, s)
			})
		})
	})
}

func (v *lateVisitor) VisitVariant(_ syntax.Visitor, vr *syntax.Variant) {
	v.VisitVis(v, &vr.Vis)
	v.VisitVariantData(v, &vr.Data)
	if vr.DisrExpr != nil {
		v.resolveAnonConst(vr.DisrExpr, acEnumDiscriminant)
	}
}

func (v *lateVisitor) VisitFieldDef(_ syntax.Visitor, f *syntax.FieldDef) {
	v.VisitVis(v, &f.Vis)
	if x := f.Extras; x != nil {
		v.resolveRestrictionPath(&x.MutRestriction.Kind)
	}
	v.VisitTy(v, f.Ty)
	if d := f.DefaultValue(); d != nil {
		v.resolveAnonConst(d, acFieldDefault)
	}
}

// ---- anon consts ----

type anonConstKind uint8

const (
	acEnumDiscriminant anonConstKind = iota
	acFieldDefault
	acInlineConst
	acConstArg
	acConstArgRepeat
	acArrayLength
)

func (v *lateVisitor) VisitAnonConst(_ syntax.Visitor, c *syntax.AnonConst) {
	base.Bugf("resolve: anon const without a manual call to resolveAnonConst")
}

func (v *lateVisitor) resolveAnonConst(c *syntax.AnonConst, kind anonConstKind) {
	v.resolveAnonConstManual(c.Value.IsPotentialTrivialConstArg(), kind, func() { v.resolveExpr(c.Value) })
}

// resolveAnonConstManual is rustc's resolve_anon_const_manual.
func (v *lateVisitor) resolveAnonConstManual(trivial bool, kind anonConstKind, f func()) {
	isRepeat := kind == acConstArgRepeat
	hasGenerics := true
	switch kind {
	case acEnumDiscriminant:
		hasGenerics = false
	case acConstArg, acConstArgRepeat, acArrayLength:
		hasGenerics = trivial || v.features.Enabled("generic_const_exprs") || v.features.Enabled("gca")
	}
	v.withConstantRib(isRepeat, hasGenerics, f)
}

// ---- blocks, statements, labels ----

func (v *lateVisitor) VisitBlock(_ syntax.Visitor, b *syntax.Block) {
	orig := v.ps.Module
	mod := v.r.blockModule(b.ID)
	if mod != nil {
		v.pushRib(base.ValueNS, lateRib{kind: lrBlock, module: mod})
		v.pushRib(base.TypeNS, lateRib{kind: lrBlock, module: mod})
		v.ps.Module = mod
	} else {
		v.pushRib(base.ValueNS, lateRib{kind: lrBlock})
	}
	macroRibs := 0
	for _, s := range b.Stmts {
		if si, ok := s.Kind.(*syntax.StmtItem); ok {
			if _, ok := si.Item.Kind.(*syntax.ItemMacroDef); ok {
				macroRibs++
				def := v.r.LocalDefId(si.Item.ID)
				v.pushRib(base.ValueNS, lateRib{kind: lrMacroDefinition, macroDef: def})
				v.pushLabelRib(lateRib{kind: lrMacroDefinition, macroDef: def})
			}
		}
		v.VisitStmt(v, s)
	}
	v.ps.Module = orig
	for ; macroRibs > 0; macroRibs-- {
		v.popRib(base.ValueNS)
		v.popLabelRib()
	}
	v.popRib(base.ValueNS)
	if mod != nil {
		v.popRib(base.TypeNS)
	}
}

func (v *lateVisitor) VisitLocal(_ syntax.Visitor, l *syntax.Local) {
	if l.Ty != nil {
		v.VisitTy(v, l.Ty)
	}
	if l.Init != nil {
		v.VisitExpr(v, l.Init)
		if l.Else != nil {
			v.VisitBlock(v, l.Else)
		}
	}
	v.resolvePatternTop(l.Pat)
}

func (v *lateVisitor) VisitArm(_ syntax.Visitor, a *syntax.Arm) {
	v.withRib(base.ValueNS, lateRib{kind: lrNormal}, func() {
		v.resolvePatternTop(a.Pat)
		if a.Guard != nil {
			v.VisitExpr(v, a.Guard.Cond)
		}
		if a.Body != nil {
			v.VisitExpr(v, a.Body)
		}
	})
}

// macroDef is rustc's Resolver::macro_def: the macro whose expansion
// produced the outermost mark of ctxt that comes from a macro.
func macroDef(ctxt base.SyntaxCtxt) base.DefId {
	for ctxt != base.RootCtxt {
		if d := ctxt.OuterExpnData().MacroDefId; d.IsValid() {
			return d
		}
		ctxt.RemoveMark()
	}
	return base.NoDef
}

// resolveLabel is rustc's resolve_label.
func (v *lateVisitor) resolveLabel(label base.Ident) (syntax.NodeId, bool) {
	crossedBarrier := false
	it := v.labelsFromTop()
	for {
		rib, binds, ok := it.next()
		if !ok {
			return 0, false
		}
		if rib.kind == lrMacroDefinition && rib.macroDef == macroDef(label.Span.Ctxt) {
			label.Span.RemoveMark()
		}
		key := label.MacroRulesKey()
		for j := len(binds) - 1; j >= 0; j-- {
			if binds[j].key == key {
				if crossedBarrier {
					return 0, false
				}
				return binds[j].target, true
			}
		}
		crossedBarrier = crossedBarrier || rib.kind.isLabelBarrier()
	}
}

func (v *lateVisitor) withResolvedLabel(label *syntax.Label, id syntax.NodeId, f func()) {
	if label == nil {
		f()
		return
	}
	v.withLabelRib(lateRib{kind: lrNormal}, func() {
		v.labelBinds = append(v.labelBinds, labelBinding{label.Ident.MacroRulesKey(), id})
		f()
	})
}

func (v *lateVisitor) resolveLabeledBlock(label *syntax.Label, id syntax.NodeId, b *syntax.Block) {
	v.withResolvedLabel(label, id, func() { v.VisitBlock(v, b) })
}

func (v *lateVisitor) recordLabel(id syntax.NodeId, label *syntax.Label) {
	t, ok := v.resolveLabel(label.Ident)
	if !ok {
		panic(&base.ICE{Span: label.Ident.Span, Msg: "late resolution: undeclared or unreachable label `" + label.Ident.Name + "`"})
	}
	v.labelRecs = append(v.labelRecs, labelRecord{id, t})
}

// ---- expressions ----

func (v *lateVisitor) VisitExpr(_ syntax.Visitor, e *syntax.Expr) { v.resolveExpr(e) }

func (v *lateVisitor) VisitMethodReceiverExpr(_ syntax.Visitor, e *syntax.Expr) { v.resolveExpr(e) }

// resolveExpr is rustc's resolve_expr.
func (v *lateVisitor) resolveExpr(e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.ExprPath:
		pr := v.smartResolvePath(e.ID, k.QSelf, &k.Path, pathSource{kind: psExpr})
		syntax.WalkExpr(v, e)
		v.lastExprId, v.lastExpr = e.ID, pr
	case *syntax.StructExpr:
		v.smartResolvePath(e.ID, k.QSelf, &k.Path, pathSource{kind: psStruct})
		if k.QSelf != nil {
			v.VisitTy(v, k.QSelf.Ty)
		}
		v.VisitPath(v, &k.Path)
		for _, f := range k.Fields {
			v.resolveExpr(f.Expr)
		}
		if k.Rest.Kind == syntax.StructRestBase {
			v.resolveExpr(k.Rest.Base)
		}
	case *syntax.ExprBreak:
		if k.Label != nil {
			v.recordLabel(e.ID, k.Label)
		}
		if k.Expr != nil {
			v.resolveExpr(k.Expr)
		}
	case *syntax.ExprContinue:
		if k.Label != nil {
			v.recordLabel(e.ID, k.Label)
		}
	case *syntax.ExprLet:
		v.resolveExpr(k.Expr)
		v.resolvePatternTop(k.Pat)
	case *syntax.ExprIf:
		v.withRib(base.ValueNS, lateRib{kind: lrNormal}, func() {
			v.resolveExpr(k.Cond)
			v.VisitBlock(v, k.Then)
		})
		if k.Else != nil {
			v.resolveExpr(k.Else)
		}
	case *syntax.ExprLoop:
		v.resolveLabeledBlock(k.Label, e.ID, k.Body)
	case *syntax.ExprWhile:
		v.withResolvedLabel(k.Label, e.ID, func() {
			v.withRib(base.ValueNS, lateRib{kind: lrNormal}, func() {
				v.resolveExpr(k.Cond)
				v.VisitBlock(v, k.Body)
			})
		})
	case *syntax.ForLoop:
		v.resolveExpr(k.Iter)
		v.withRib(base.ValueNS, lateRib{kind: lrNormal}, func() {
			v.resolvePatternTop(k.Pat)
			v.resolveLabeledBlock(k.Label, e.ID, k.Body)
		})
	case *syntax.ExprBlock:
		v.resolveLabeledBlock(k.Label, k.Block.ID, k.Block)
	case *syntax.ExprFieldAccess:
		v.recordTraitsInScope(e.ID, k.Ident)
		v.resolveExpr(k.Expr)
	case *syntax.MethodCall:
		v.recordTraitsInScope(e.ID, k.Seg.Ident)
		v.resolveExpr(k.Receiver)
		for _, a := range k.Args {
			v.resolveExpr(a)
		}
		v.VisitPathSegment(v, &k.Seg)
	case *syntax.ExprCall:
		v.resolveExpr(k.Func)
		legacy := v.legacyConstGenericArgs(k.Func)
		for i, a := range k.Args {
			if containsInt(legacy, i) {
				v.synthetic(lower.SyntheticLegacyConstArg, a.ID, a.Span)
				v.resolveAnonConstManual(a.IsPotentialTrivialConstArg(), acConstArg, func() { v.resolveExpr(a) })
			} else {
				v.resolveExpr(a)
			}
		}
	case *syntax.FormatArgs:
		args := k.Arguments.AllArgs()
		for i := range args {
			v.resolveExpr(args[i].Expr)
		}
	case *syntax.ExprMove:
		v.withMoveExprInitializer(func() { syntax.WalkExpr(v, e) })
	case *syntax.Closure:
		v.withMoveExprScope(true, func() {
			if k.Binder.Present {
				v.withGenericParamRib(k.Binder.GenericParams, nil, lrNormal, func() { syntax.WalkExpr(v, e) })
			} else {
				syntax.WalkExpr(v, e)
			}
		})
	case *syntax.ExprGen:
		v.withMoveExprScope(true, func() {
			v.withLabelRib(lateRib{kind: lrFnOrCoroutine}, func() { syntax.WalkExpr(v, e) })
		})
	case *syntax.ExprRepeat:
		v.resolveExpr(k.Elem)
		v.resolveAnonConst(k.Count, acConstArgRepeat)
	case *syntax.ExprConstBlock:
		v.withMoveExprScope(false, func() { v.resolveAnonConst(k.AnonConst, acInlineConst) })
	case *syntax.MacCall:
		base.Bugf("resolve: unexpanded expression macro")
	default:
		syntax.WalkExpr(v, e)
	}
}

func containsInt(xs []int, x int) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

// legacyConstGenericArgs is rustc's legacy_const_generic_args: the
// argument indexes a call of a `#[rustc_legacy_const_generics]` function
// of another crate moves into the generic arguments.
func (v *lateVisitor) legacyConstGenericArgs(callee *syntax.Expr) []int {
	p, ok := callee.Kind.(*syntax.ExprPath)
	if !ok || p.QSelf != nil || p.Path.Segments[len(p.Path.Segments)-1].Args != nil {
		return nil
	}
	pr := v.lastExpr
	if v.lastExprId != callee.ID || pr.UnresolvedSegments != 0 {
		return nil
	}
	def, ok := pr.Base.R.OptDefId()
	if !ok || def.Krate == v.r.Krate || !(pr.Base.R.Def.Tag == base.DefFn || pr.Base.R.Def.Tag == base.DefAssocFn) {
		return nil
	}
	for _, a := range v.tcx.Attrs(def) {
		if a.Kind != syntax.AttrNormal || !a.Normal.Item.Path.Is("rustc_legacy_const_generics") {
			continue
		}
		if a.Normal.Item.Args.Kind != syntax.AttrArgsDelimited {
			base.Bugf("malformed `rustc_legacy_const_generics` attribute")
		}
		var idx []int
		for _, tt := range a.Normal.Item.Args.Delim.Tokens.Trees() {
			if tt.Group != nil || tt.Token.Kind != syntax.TokLiteral {
				continue
			}
			lv, err := syntax.LitValueFromToken(tt.Token.Lit())
			if err != nil || lv.Kind != syntax.LvInt {
				base.Bugf("malformed `rustc_legacy_const_generics` attribute")
			}
			idx = append(idx, int(lv.Int.Lo))
		}
		return idx
	}
	return nil
}

// recordTraitsInScope records the traits in scope for a method call or a
// type-relative value path (rustc's record_traits_in_scope). The lists are
// shared between nodes and owners with the same scope.
func (v *lateVisitor) recordTraitsInScope(id syntax.NodeId, ident base.Ident) {
	key := traitCacheKey{module: v.ps.Module, trait: v.traitRef, ctxt: ident.Span.Ctxt.NormalizeToMacros20(), name: ident.Name}
	lc := v.r.lateTables(v.tcx)
	var traits []hir.TraitCandidate
	if t, ok := lc.traitCache.Load(key); ok {
		traits = t.([]hir.TraitCandidate)
	} else {
		traits = v.r.TraitsInScope(v.traitRef, &v.ps, ident.Span, ident.Name, base.ValueNS, true)
		t, _ := lc.traitCache.LoadOrStore(key, traits)
		traits = t.([]hir.TraitCandidate)
	}
	v.traitRecs = append(v.traitRecs, traitRecord{id, traits})
}

// ---- patterns ----

func (v *lateVisitor) VisitPat(_ syntax.Visitor, p *syntax.Pat) {
	if g, ok := p.Kind.(*syntax.PatGuard); ok {
		v.VisitPat(v, g.Pat)
		return
	}
	if _, ok := p.Kind.(*syntax.MacCall); ok {
		base.Bugf("resolve: unexpanded pattern macro")
	}
	syntax.WalkPat(v, p)
}

// beginPattern starts collecting the bindings of a top-level pattern (or
// of all parameters of a function).
func (v *lateVisitor) beginPattern() {
	v.patSets = append(v.patSets, patSet{start: int32(len(v.patBinds))})
}

// applyPatternBindings adds the collected bindings to the innermost value
// rib (rustc's apply_pattern_bindings) and ends the collection.
func (v *lateVisitor) applyPatternBindings() {
	n := len(v.patSets) - 1
	start := v.patSets[n].start
	v.binds[base.ValueNS] = append(v.binds[base.ValueNS], v.patBinds[start:]...)
	v.patBinds = v.patBinds[:start]
	v.patSets = v.patSets[:n]
}

func (v *lateVisitor) resolvePatternTop(p *syntax.Pat) {
	v.beginPattern()
	v.resolvePattern(p)
	v.applyPatternBindings()
}

// resolvePattern is rustc's resolve_pattern within the current pattern
// collection.
func (v *lateVisitor) resolvePattern(p *syntax.Pat) {
	oldBase := v.patBase
	v.patBase = len(v.patSets) - 1
	v.VisitPat(v, p)
	v.resolvePatternInner(p)
	v.patBase = oldBase
}

func (v *lateVisitor) resolvePatternInner(p *syntax.Pat) {
	p.Walk(func(p *syntax.Pat) bool {
		switch k := p.Kind.(type) {
		case *syntax.PatIdent:
			res, ok := v.tryResolveAsNonBinding(k.Binding, k.Ident, k.Sub != nil)
			if !ok {
				res = v.freshBinding(k.Ident, p.ID)
			}
			v.record(p.ID, lower.PartialRes{Base: res})
		case *syntax.PatTupleStruct:
			v.smartResolvePath(p.ID, k.QSelf, &k.Path, pathSource{kind: psTupleStruct})
		case *syntax.PatPath:
			v.smartResolvePath(p.ID, k.QSelf, &k.Path, pathSource{kind: psPat})
		case *syntax.PatStruct:
			v.smartResolvePath(p.ID, k.QSelf, &k.Path, pathSource{kind: psStruct})
		case *syntax.PatOr:
			v.patSets = append(v.patSets, patSet{or: true, start: int32(len(v.patBinds))})
			for _, alt := range k.Pats {
				v.patSets = append(v.patSets, patSet{start: int32(len(v.patBinds))})
				v.resolvePatternInner(alt)
				v.patSets = v.patSets[:len(v.patSets)-1]
			}
			v.patSets = v.patSets[:len(v.patSets)-1]
			return false
		case *syntax.PatGuard:
			v.patSets = append(v.patSets, patSet{start: int32(len(v.patBinds))})
			v.resolvePatternInner(k.Pat)
			start := v.patSets[len(v.patSets)-1].start
			v.patSets = v.patSets[:len(v.patSets)-1]
			v.withRib(base.ValueNS, lateRib{kind: lrNormal}, func() {
				v.binds[base.ValueNS] = append(v.binds[base.ValueNS], v.patBinds[start:]...)
				v.resolveExpr(k.Guard.Cond)
			})
			return false
		}
		return true
	})
}

// freshBinding is rustc's fresh_binding: a binding already made in an
// enclosing or-pattern alternative is reused.
func (v *lateVisitor) freshBinding(ident base.Ident, id syntax.NodeId) lower.Res {
	key := ident.MacroRulesKey()
	res := lower.Res{R: hir.Res{Kind: hir.ResLocal}, Binding: id}
	found := false
	for i := v.patBase; i < len(v.patSets) && !found; i++ {
		if !v.patSets[i].or {
			continue
		}
		end := int32(len(v.patBinds))
		if i+1 < len(v.patSets) {
			end = v.patSets[i+1].start
		}
		for j := v.patSets[i].start; j < end; j++ {
			if v.patBinds[j].key == key {
				res, found = v.patBinds[j].res, true
				break
			}
		}
	}
	v.patBinds = append(v.patBinds, lateBinding{key, res})
	return res
}

// tryResolveAsNonBinding is rustc's try_resolve_as_non_binding.
func (v *lateVisitor) tryResolveAsNonBinding(bm syntax.BindingMode, ident base.Ident, hasSub bool) (lower.Res, bool) {
	ambiguous := !hasSub && bm == (syntax.BindingMode{})
	d, rr, isRib, ok := v.resolveIdentInLexicalScope(ident, base.ValueNS, false)
	if !ok {
		return lower.Res{}, false
	}
	var res lower.Res
	if isRib {
		res = rr
	} else {
		if ambiguous && d.IsAmbiguityRecursive() {
			return lower.Res{}, false
		}
		res = lower.Res{R: d.Res()}
	}
	r := res.R
	switch {
	case r.Kind == hir.ResSelfCtor, r.IsDef(base.DefCtor) && r.Def.CtorKind == base.CtorConst,
		r.IsDef(base.DefConst), r.IsDef(base.DefAssocConst), r.IsDef(base.DefConstParam):
		if ambiguous {
			return res, true
		}
		return lower.Res{}, false
	case r.IsDef(base.DefCtor), r.IsDef(base.DefStatic), r.IsDef(base.DefFn), r.IsDef(base.DefAssocFn),
		r.Kind == hir.ResLocal, r.Kind == hir.ResErr:
		return lower.Res{}, false
	}
	panic(&base.ICE{Span: ident.Span, Msg: "late resolution: unexpected resolution " + r.String() + " for identifier pattern `" + ident.Name + "`"})
}
