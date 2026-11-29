package lower

import (
	"slices"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// This file ports the core of rustc_ast_lowering/src/lib.rs: the per-owner
// lowering context, HirId allocation and the shared helpers.

// tryBlockScopeKind is rustc's TryBlockScope.
type tryBlockScopeKind uint8

const (
	tryScopeFunction tryBlockScopeKind = iota
	tryScopeHomogeneous
	tryScopeHeterogeneous
)

type tryBlockScope struct {
	kind  tryBlockScopeKind
	block hir.HirId
}

// loweringContext is rustc's LoweringContext together with its
// PerOwnerLoweringState: it lowers exactly one owner.
type loweringContext struct {
	tcx      *middle.Ctxt
	r        OwnerResolution
	ast      AstOwner // the owner's AST, with its forced lazy body
	owner    base.DefId
	edition  base.Edition
	features *middle.Features

	// HirId allocation.
	counter           hir.ItemLocalId
	identLabelToLocal map[syntax.NodeId]hir.ItemLocalId

	// a allocates the HIR nodes; it is kept with the pooled context, so
	// it is used by one goroutine at a time and reused across owners.
	a *hir.Arena

	// Accumulated outputs, reused across owners: they are copied out
	// (exactly sized) when the owner is built. traitMap is in increasing
	// local id order.
	attrs        map[hir.ItemLocalId][]*syntax.Attribute
	bodies       []*hir.Body
	defineOpaque []hir.DefinedOpaque
	traitMap     []hir.TraitMapEntry

	// Transient state of lower_generics.
	implTraitDefs   []*hir.GenericParam
	implTraitBounds []*hir.WherePredicate
	constDefs       []*hir.GenericParam

	// Body state.
	coroutineKind *hir.CoroutineKind
	taskContext   *hir.HirId
	// moveExprBindings is the stack of `move(...)` states of the enclosing
	// closure-like bodies (nil: a body where `move(...)` is not allowed).
	moveExprBindings []*moveExprState
	// contractEnsures is the postcondition checker `return`s must call
	// while lowering a fn body with an `ensures` contract.
	contractEnsures   *contractEnsures
	tryScope          tryBlockScope
	loopScope         *hir.HirId
	isInLoopCondition bool
	isInDynType       bool

	// synthAnon maps the anon consts lowering synthesizes for legacy const
	// generic arguments to their definitions.
	synthAnon map[*syntax.AnonConst]base.DefId
}

// LowerOwner lowers the HIR owner def of the crate described by r (rustc's
// lower_to_hir). It allocates no definitions and has no side effects
// besides interning (spans of desugarings get fresh expansions).
func LowerOwner(tcx *middle.Ctxt, r Resolver, def base.DefId) *hir.OwnerInfo {
	or := r.Owner(tcx, def)
	lc := contextPool.Get().(*loweringContext)
	defer lc.release()
	*lc = loweringContext{
		tcx:               tcx,
		r:                 or,
		owner:             def,
		edition:           tcx.Edition(def.Krate),
		features:          tcx.CrateFeatures(def.Krate),
		counter:           1,
		identLabelToLocal: lc.identLabelToLocal,
		attrs:             lc.attrs,
		bodies:            lc.bodies,
		traitMap:          lc.traitMap,
		a:                 lc.a,
	}
	ast := or.Ast()
	lc.ast = ast
	var node hir.OwnerNode
	switch ast.Kind {
	case AstOwnerCrate:
		c := ast.Crate
		mod := lc.lowerMod(c.Items, c.Spans)
		lc.lowerAttrs(0, c.Attrs)
		node = &hir.Crate{OwnerId: def, Mod: mod}
	case AstOwnerItem:
		node = lc.lowerItem(ast.Item)
	case AstOwnerTraitItem:
		node = lc.lowerTraitItem(ast.Assoc)
	case AstOwnerImplItem:
		node = lc.lowerImplItem(ast.Assoc)
	case AstOwnerForeignItem:
		node = lc.lowerForeignItem(ast.Foreign)
	default:
		base.Bugf("lower: unknown AST owner kind %d for %v", ast.Kind, def)
	}
	if len(lc.implTraitDefs) != 0 || len(lc.implTraitBounds) != 0 || len(lc.constDefs) != 0 {
		base.Bugf("lower: leftover impl-trait/const params in owner %v", def)
	}
	return hir.NewOwnerInfo(node, int(lc.counter), slices.Clone(lc.bodies), lc.attributeMap(), slices.Clone(lc.traitMap))
}

// attributeMap builds the owner's attribute map from lc.attrs.
func (lc *loweringContext) attributeMap() hir.AttributeMap {
	keys := make([]hir.ItemLocalId, 0, len(lc.attrs))
	for k := range lc.attrs {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	vals := make([][]*syntax.Attribute, len(keys))
	for i, k := range keys {
		vals[i] = lc.attrs[k]
	}
	return hir.NewAttributeMap(keys, vals, lc.defineOpaque)
}

// contextPool recycles lowering contexts with their transient maps and
// their arena across owners.
var contextPool = sync.Pool{New: func() any {
	return &loweringContext{
		identLabelToLocal: map[syntax.NodeId]hir.ItemLocalId{},
		attrs:             map[hir.ItemLocalId][]*syntax.Attribute{},
		a:                 new(hir.Arena),
	}
}}

func (lc *loweringContext) release() {
	clear(lc.identLabelToLocal)
	clear(lc.attrs)
	clear(lc.bodies)
	clear(lc.traitMap)
	*lc = loweringContext{
		identLabelToLocal: lc.identLabelToLocal,
		attrs:             lc.attrs,
		bodies:            lc.bodies[:0],
		traitMap:          lc.traitMap[:0],
		a:                 lc.a,
	}
	contextPool.Put(lc)
}

// setAttrs records the attributes of node id.
func (lc *loweringContext) setAttrs(id hir.ItemLocalId, attrs []*syntax.Attribute) {
	lc.attrs[id] = attrs
}

func (lc *loweringContext) feature(name string) bool { return lc.features.Enabled(name) }

// ---- ids ----

// lowerNodeId allocates a HirId for an AST node (rustc's lower_node_id).
func (lc *loweringContext) lowerNodeId(id syntax.NodeId) hir.HirId {
	if id == syntax.DummyNodeId {
		base.Bugf("lower: lowering a dummy NodeId in %v", lc.owner)
	}
	h := lc.nextId()
	if traits := lc.r.TraitMap(id); traits != nil {
		lc.traitMap = append(lc.traitMap, hir.TraitMapEntry{Local: h.Local, Traits: traits})
	}
	return h
}

// nextId allocates a HirId without an AST node.
func (lc *loweringContext) nextId() hir.HirId {
	h := hir.HirId{Owner: lc.owner, Local: lc.counter}
	lc.counter++
	return h
}

func (lc *loweringContext) localHirId(l hir.ItemLocalId) hir.HirId {
	return hir.HirId{Owner: lc.owner, Local: l}
}

// localDefId returns the definition of an AST node (rustc's local_def_id).
func (lc *loweringContext) localDefId(id syntax.NodeId) base.DefId {
	d, ok := lc.r.DefId(id)
	if !ok {
		base.Bugf("lower: no DefId for node %d in owner %s", id, lc.tcx.DefPathDebugStr(lc.owner))
	}
	return d
}

func (lc *loweringContext) syntheticDefId(kind SyntheticConst, id syntax.NodeId) base.DefId {
	d, ok := lc.r.SyntheticDefId(kind, id)
	if !ok {
		base.Bugf("lower: no synthetic def %d for node %d in owner %s", kind, id, lc.tcx.DefPathDebugStr(lc.owner))
	}
	return d
}

// ---- resolutions ----

func (lc *loweringContext) getPartialRes(id syntax.NodeId) (PartialRes, bool) {
	return lc.r.PartialRes(id)
}

// lowerRes converts a resolver Res to a hir.Res, mapping local bindings to
// their HirIds (rustc's lower_res). Bindings not lowered in this owner
// become Res::Err.
func (lc *loweringContext) lowerRes(r Res) hir.Res {
	if r.R.Kind != hir.ResLocal {
		return r.R
	}
	l, ok := lc.identLabelToLocal[r.Binding]
	if !ok {
		return hir.ErrRes
	}
	return hir.LocalRes(lc.localHirId(l))
}

// expectFullRes returns the full resolution of id, Res::Err if none.
func (lc *loweringContext) expectFullRes(id syntax.NodeId) Res {
	pr, ok := lc.getPartialRes(id)
	if !ok {
		return Res{R: hir.ErrRes}
	}
	if pr.UnresolvedSegments != 0 {
		base.Bugf("lower: unexpected unresolved segments for node %d", id)
	}
	return pr.Base
}

func (lc *loweringContext) fullRes(id syntax.NodeId) (Res, bool) {
	pr, ok := lc.getPartialRes(id)
	if !ok || pr.UnresolvedSegments != 0 {
		return Res{}, false
	}
	return pr.Base, true
}

func (lc *loweringContext) lowerImportRes(id syntax.NodeId) hir.PerNS[hir.Res] {
	per, ok := lc.r.ImportRes(id)
	if !ok || (!per.TypeNS.IsSome() && !per.ValueNS.IsSome() && !per.MacroNS.IsSome()) {
		return hir.PerNS[hir.Res]{TypeNS: hir.ErrRes, ValueNS: hir.ErrRes, MacroNS: hir.ErrRes}
	}
	return per
}

// defKindOf returns the full hir.DefKind (with payload) of a definition.
func defKindOf(tcx *middle.Ctxt, def base.DefId) hir.DefKind {
	d := tcx.DefData(def)
	switch d.Kind {
	case base.DefCtor:
		return hir.CtorDefKind(d.CtorOf, d.CtorKind)
	case base.DefStatic:
		m := hir.Not
		if d.StaticMut {
			m = hir.Mut
		}
		return hir.StaticDefKind(hir.Safe, m, d.StaticNested)
	case base.DefMacro:
		return hir.MacroDefKind(hir.MacroKindsOf(d.MacroKind))
	case base.DefImpl:
		return hir.ImplDefKind(d.ImplOfTrait)
	}
	return hir.Kind(d.Kind)
}

// ---- lang items ----

func (lc *loweringContext) makeLangItemQPath(item middle.LangItem, sp base.Span, args *hir.GenericArgs) hir.QPath {
	return alloc(lc.a.NewQPathResolved(), hir.QPathResolved{Path: lc.makeLangItemPath(item, sp, args)})
}

func (lc *loweringContext) makeLangItemPath(item middle.LangItem, sp base.Span, args *hir.GenericArgs) *hir.Path {
	def := lc.tcx.RequireLangItem(item, sp)
	res := hir.DefRes(defKindOf(lc.tcx, def), def)
	return alloc(lc.a.NewPath(), hir.Path{
		Span: sp,
		Res:  res,
		Segments: []*hir.PathSegment{{
			Ident:     base.Ident{Name: item.Name(), Span: sp},
			HirId:     lc.nextId(),
			Res:       res,
			Args:      args,
			InferArgs: args == nil,
		}},
	})
}

// ---- spans ----

// markSpanWithReason marks sp as produced by a desugaring (rustc's
// mark_span_with_reason; allow_internal_unstable lists are dropped).
func (lc *loweringContext) markSpanWithReason(reason base.DesugaringKind, sp base.Span) base.Span {
	return sp.MarkWithReason(reason, sp.Ctxt.Edition(lc.edition))
}

func shrinkToLo(sp base.Span) base.Span { return base.Span{Lo: sp.Lo, Hi: sp.Lo, Ctxt: sp.Ctxt} }
func shrinkToHi(sp base.Span) base.Span { return base.Span{Lo: sp.Hi, Hi: sp.Hi, Ctxt: sp.Ctxt} }

// withHi and withLo are rustc's Span::with_hi/with_lo: like Span::new they
// swap the bounds when the new one lies on the wrong side (a macro may
// place the condition of a `while` before the loop's own tokens).
func withHi(sp base.Span, hi base.Pos) base.Span {
	return base.Span{Lo: min(sp.Lo, hi), Hi: max(sp.Lo, hi), Ctxt: sp.Ctxt}
}
func withLo(sp base.Span, lo base.Pos) base.Span {
	return base.Span{Lo: min(lo, sp.Hi), Hi: max(lo, sp.Hi), Ctxt: sp.Ctxt}
}
func spanIsEmpty(sp base.Span) bool { return sp.Lo == sp.Hi }

// endPoint is rustc's SourceMap::end_point for ASCII-terminated spans.
func endPoint(sp base.Span) base.Span {
	lo := sp.Lo
	if sp.Hi > sp.Lo {
		lo = sp.Hi - 1
	}
	return base.Span{Lo: lo, Hi: sp.Hi, Ctxt: sp.Ctxt}
}

func spanContains(outer, inner base.Span) bool { return outer.Lo <= inner.Lo && inner.Hi <= outer.Hi }

// findAncestorInSameCtxt walks sp up through macro call sites until it has
// other's context (rustc's Span::find_ancestor_in_same_ctxt).
func findAncestorInSameCtxt(sp, other base.Span) (base.Span, bool) {
	for sp.Ctxt != other.Ctxt {
		if !sp.FromExpansion() {
			return sp, false
		}
		p, ok := sp.ParentCallsite()
		if !ok {
			return sp, false
		}
		sp = p
	}
	return sp, true
}

// findAncestorInside walks sp up through macro call sites until it is
// inside outer (rustc's Span::find_ancestor_inside).
func findAncestorInside(sp, outer base.Span) (base.Span, bool) {
	for !spanContains(outer, sp) {
		p, ok := sp.ParentCallsite()
		if !ok {
			return sp, false
		}
		sp = p
	}
	return sp, true
}

// ---- scopes ----

// withNewScopes is rustc's with_new_scopes: f lowers a nested body (fn,
// closure, const) outside the enclosing loop, try block, loop condition
// and contract.
func (lc *loweringContext) withNewScopes(f func()) {
	savedCond := lc.isInLoopCondition
	lc.isInLoopCondition = false
	savedTry := lc.tryScope
	lc.tryScope = tryBlockScope{}
	savedLoop := lc.loopScope
	lc.loopScope = nil
	savedContract := lc.contractEnsures
	lc.contractEnsures = nil
	f()
	lc.contractEnsures = savedContract
	lc.tryScope = savedTry
	lc.loopScope = savedLoop
	lc.isInLoopCondition = savedCond
}

func (lc *loweringContext) withDynTypeScope(inScope bool, f func()) {
	saved := lc.isInDynType
	lc.isInDynType = inScope
	f()
	lc.isInDynType = saved
}

func (lc *loweringContext) withLoopScope(loopId hir.HirId, f func()) {
	savedCond := lc.isInLoopCondition
	lc.isInLoopCondition = false
	saved := lc.loopScope
	id := loopId
	lc.loopScope = &id
	f()
	lc.loopScope = saved
	lc.isInLoopCondition = savedCond
}

func (lc *loweringContext) withLoopConditionScope(f func()) {
	saved := lc.isInLoopCondition
	lc.isInLoopCondition = true
	f()
	lc.isInLoopCondition = saved
}

func (lc *loweringContext) withTryBlockScope(s tryBlockScope, f func()) {
	saved := lc.tryScope
	lc.tryScope = s
	f()
	lc.tryScope = saved
}

// ---- attributes ----

// lowerAttrs records the attributes of node id (rustc's lower_attrs; the
// attributes stay in AST form, including the synthetic traces of expanded
// `#[cfg]`/`#[cfg_attr]`, which rustc keeps as CfgTrace/CfgAttrTrace).
func (lc *loweringContext) lowerAttrs(id hir.ItemLocalId, attrs []*syntax.Attribute) []*syntax.Attribute {
	if len(attrs) == 0 {
		return nil
	}
	lc.setAttrs(id, attrs)
	return attrs
}

// aliasAttrs makes id share target's attributes.
func (lc *loweringContext) aliasAttrs(id, target hir.ItemLocalId) {
	if a, ok := lc.attrs[target]; ok {
		lc.setAttrs(id, a)
	}
}

// hasAttr reports whether attrs contain a normal attribute with the
// single-segment path name.
func hasAttr(attrs []*syntax.Attribute, name string) bool {
	for _, a := range attrs {
		if a.Kind == syntax.AttrNormal && a.Normal.Item.Path.Is(name) {
			return true
		}
	}
	return false
}

func findAttr(attrs []*syntax.Attribute, name string) *syntax.Attribute {
	for _, a := range attrs {
		if a.Kind == syntax.AttrNormal && a.Normal.Item.Path.Is(name) {
			return a
		}
	}
	return nil
}

// alloc stores v in the arena-allocated p and returns p.
func alloc[T any](p *T, v T) *T {
	*p = v
	return p
}

// pathSegment is hir.NewPathSegment allocated in the arena.
func (lc *loweringContext) pathSegment(ident base.Ident, id hir.HirId, res hir.Res) *hir.PathSegment {
	return alloc(lc.a.NewPathSegment(), hir.PathSegment{Ident: ident, HirId: id, Res: res, InferArgs: true})
}

// oneSegment returns the segment list of a single-segment path.
func (lc *loweringContext) oneSegment(seg *hir.PathSegment) []*hir.PathSegment {
	s := lc.a.SlicePPathSegment(1)
	s[0] = seg
	return s
}

// fnBody returns the body of the owner's fn k: the parsed body or, for a
// lazy body, the forced one; nil for a fn without body.
func (lc *loweringContext) fnBody(k *syntax.Fn) *syntax.Block {
	if k.Body != nil || k.Lazy == nil {
		return k.Body
	}
	if lc.ast.Body == nil {
		base.Bugf("lower: lazy body of %v not forced", lc.owner)
	}
	return lc.ast.Body
}

// constInit returns the body of the owner's const or static (expr, or
// the forced lazy body); nil if it has none.
func (lc *loweringContext) constInit(expr *syntax.Expr, lazy *syntax.LazyBody) *syntax.Expr {
	if expr != nil || lazy == nil {
		return expr
	}
	if lc.ast.Init == nil {
		base.Bugf("lower: lazy initializer of %v not forced", lc.owner)
	}
	return lc.ast.Init
}
