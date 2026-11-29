package resolve

import (
	"cmp"
	"slices"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// Late resolution: a port of rustc_resolve/src/late.rs (the
// LateResolutionVisitor) and of the rib-based halves of ident.rs,
// restructured from rustc's whole-crate walk into one lazy computation per
// HIR owner (design §5.1).
//
// rustc resolves a nested owner (an item in a function body, an associated
// item, a foreign item) while its walk of the enclosing owner is at that
// item, with the enclosing owner's whole rib stack in place. Here the
// result of an owner records, for every owner nested directly in it, a
// snapshot of the visitor state at that point ([lateEnv]); resolving the
// nested owner starts from that snapshot. Owners whose parent is a module
// start from the module's rib, as in rustc, where the module rib stops
// every rib walk. Results are deterministic, so concurrent computations of
// one owner are harmless: the first stored result wins.

// lateCrate holds the late-resolution tables of one frozen crate.
type lateCrate struct {
	// owners memoizes owner results, indexed by DefIndex.
	owners defSlots[atomic.Pointer[lateOwner]]
	// modEnvs memoizes the environment of the items of a module.
	modEnvs defSlots[atomic.Pointer[lateEnv]]
	// implTraits memoizes ImplTraitDefId: 0 unknown, 1 inherent impl,
	// otherwise 2 + the DefId packed by packDefId.
	implTraits defSlots[atomic.Uint64]
	// traitCache shares traits-in-scope lists between owners.
	traitCache sync.Map // traitCacheKey -> []hir.TraitCandidate
	// deferSynthetic is set while ForceLateResolution resolves owners in
	// parallel: synthetic consts are then only recorded, and created
	// afterwards in owner order.
	deferSynthetic atomic.Bool
	// noMacroRules is the (empty, never mutated) macro_rules scope of the
	// parent scope of late resolution, shared by all owners.
	noMacroRules MacroRulesScopeRef
	// implIndex is the trait -> impls index of the crate.
	implIndexOnce sync.Once
	implIndex     map[base.DefId][]base.DefId
}

type traitCacheKey struct {
	module *Module
	trait  *Module
	ctxt   base.SyntaxCtxt
	name   string
}

// lateTables returns the crate's late-resolution tables, creating them on
// first use.
func (r *Resolver) lateTables(tcx *middle.Ctxt) *lateCrate {
	if lc, ok := r.late.Load().(*lateCrate); ok {
		return lc
	}
	if !r.frozen {
		base.Bugf("resolve: late resolution of crate %d before its eager phase finished", r.Krate)
	}
	r.late.CompareAndSwap(nil, newLateCrate(tcx, r))
	return r.late.Load().(*lateCrate)
}

func newLateCrate(tcx *middle.Ctxt, r *Resolver) *lateCrate {
	return &lateCrate{}
}

// defSlotChunk is the number of slots a defSlots chunk holds.
const defSlotChunk = 1024

// defSlots is a table of slots indexed by DefIndex, allocated a chunk at
// a time on first use: definitions created after the table (body-local
// defs of lazily forced bodies) get slots too, and parts of a crate never
// late-resolved cost nothing. Safe for concurrent use; a slot's address
// never changes.
type defSlots[E any] struct {
	mu  sync.Mutex
	dir atomic.Pointer[[]*[defSlotChunk]E] // copy-on-write under mu
}

// at returns the slot of def index i.
func (s *defSlots[E]) at(i base.DefIndex) *E {
	c := int(i) / defSlotChunk
	if d := s.dir.Load(); d != nil && c < len(*d) {
		if ch := (*d)[c]; ch != nil {
			return &ch[int(i)%defSlotChunk]
		}
	}
	return s.grow(c, i)
}

func (s *defSlots[E]) grow(c int, i base.DefIndex) *E {
	s.mu.Lock()
	defer s.mu.Unlock()
	var old []*[defSlotChunk]E
	if d := s.dir.Load(); d != nil {
		old = *d
	}
	if c < len(old) && old[c] != nil {
		return &old[c][int(i)%defSlotChunk]
	}
	d := make([]*[defSlotChunk]E, max(len(old), c+1))
	copy(d, old)
	d[c] = new([defSlotChunk]E)
	s.dir.Store(&d)
	return &d[c][int(i)%defSlotChunk]
}

// upstreamResolver returns the in-memory resolver of an upstream crate c.
// Late resolution of upstream owners only happens on the encode side
// (in-memory extern providers, metadata encoding), where the crate's
// frozen resolver is available.
func upstreamResolver(tcx *middle.Ctxt, c base.CrateNum) *Resolver {
	r := FrozenResolver(tcx, c)
	if r == nil {
		base.Bugf("resolve: late resolution of crate %d, which has no in-memory resolver", c)
	}
	return r
}

// LoweringResolver returns the [lower.Resolver] of crate krate: the
// expanded AST of its owners with their late resolution results. An
// upstream crate must still have its in-memory resolver.
func LoweringResolver(tcx *middle.Ctxt, krate base.CrateNum) lower.Resolver {
	if krate == tcx.LocalCrate() {
		return loweringResolver{ForCrate(tcx, krate)}
	}
	return loweringResolver{upstreamResolver(tcx, krate)}
}

type loweringResolver struct{ r *Resolver }

func (lr loweringResolver) Owner(tcx *middle.Ctxt, def base.DefId) lower.OwnerResolution {
	return lr.r.LateOwner(tcx, def)
}

// LateOwner returns the late resolution of the HIR owner def (an item,
// trait item, impl item, foreign item or the crate root), computing it on
// first use. It is safe for concurrent use; the result is immutable.
func (r *Resolver) LateOwner(tcx *middle.Ctxt, def base.DefId) lower.OwnerResolution {
	return r.lateOwner(tcx, def)
}

func (r *Resolver) lateOwner(tcx *middle.Ctxt, def base.DefId) *lateOwner {
	if def.Krate != r.Krate {
		return upstreamResolver(tcx, def.Krate).lateOwner(tcx, def)
	}
	slot := r.lateTables(tcx).owners.at(def.Index)
	if o := slot.Load(); o != nil {
		return o
	}
	info := r.Owner(def)
	if info == nil {
		base.Bugf("resolve: %s is not a HIR owner", tcx.DefPathDebugStr(def))
	}
	v := newLateVisitor(tcx, r, info, r.ownerEnv(tcx, info))
	v.resolveOwner()
	slot.CompareAndSwap(nil, v.finish())
	return slot.Load()
}

// OwnerDefs returns every HIR owner of the crate (the crate root
// included), in DefIndex order.
func (r *Resolver) OwnerDefs() []base.DefId {
	idxs := r.ownerIndexes()
	defs := make([]base.DefId, 0, len(idxs)+1)
	defs = append(defs, middle.CrateRoot(r.Krate))
	for _, idx := range idxs {
		defs = append(defs, base.DefId{Krate: r.Krate, Index: idx})
	}
	slices.SortFunc(defs, func(a, b base.DefId) int { return cmp.Compare(a.Index, b.Index) })
	return defs
}

// ForceLateResolution late-resolves every owner of the crate, in parallel
// on all cores. Afterwards every definition late resolution creates (the
// synthetic anon consts of const path arguments and legacy const generic
// arguments) exists: the crate's def table is closed as far as name
// resolution is concerned (design §8.5). The definitions are created after
// the parallel resolution, sequentially in owner order and within an owner
// in resolution order, so their DefIndexes are the same in every run as
// long as no owner of the crate was late-resolved before (call it right
// after the eager phase). An internal error of any owner is re-raised in
// the caller.
func (r *Resolver) ForceLateResolution(tcx *middle.Ctxt) {
	owners := r.OwnerDefs()
	lc := r.lateTables(tcx)
	results := make([]*lateOwner, len(owners))
	lc.deferSynthetic.Store(true)
	func() {
		defer lc.deferSynthetic.Store(false)
		parallelFor(tcx, len(owners), func(tcx *middle.Ctxt, i int) { results[i] = r.lateOwner(tcx, owners[i]) })
	}()
	for i, o := range results {
		for _, s := range o.synth {
			r.CreateSyntheticConst(tcx, uint8(s.kind), s.id, owners[i], s.span)
		}
	}
}

// enclosingOwner returns the nearest HIR owner strictly enclosing def.
func (r *Resolver) enclosingOwner(tcx *middle.Ctxt, def base.DefId) base.DefId {
	p := tcx.Parent(def)
	for p.Index != 0 && r.Owner(p) == nil {
		p = tcx.Parent(p)
	}
	return p
}

// ownerEnv reconstructs the rib stack rustc's visitor has when it starts
// resolving owner info.
func (r *Resolver) ownerEnv(tcx *middle.Ctxt, info *OwnerInfo) *lateEnv {
	if info.Kind == OwnerCrate {
		return r.modEnv(tcx, info.Def)
	}
	parent := tcx.Parent(info.Def)
	if tcx.DefKind(parent) == base.DefMod {
		return r.modEnv(tcx, parent)
	}
	p := r.enclosingOwner(tcx, info.Def)
	env := r.lateOwner(tcx, p).nested[info.NodeId]
	if env == nil {
		base.Bugf("resolve: no late-resolution environment for %s in %s", tcx.DefPathDebugStr(info.Def), tcx.DefPathDebugStr(p))
	}
	return env
}

// modEnv returns the environment of the items of module mod: the module
// rib (which ends every rib walk) plus the visitor state rustc carries into
// the module (the current trait reference and ADT flag).
func (r *Resolver) modEnv(tcx *middle.Ctxt, mod base.DefId) *lateEnv {
	lc := r.lateTables(tcx)
	slot := lc.modEnvs.at(mod.Index)
	if e := slot.Load(); e != nil {
		return e
	}
	m := r.ExpectModule(mod)
	env := &lateEnv{module: m}
	if mod.Index != 0 {
		outer := r.ownerEnv(tcx, r.Owner(mod))
		env.traitRef, env.selfItem = outer.traitRef, outer.selfItem
	}
	rib := []lateRib{{kind: lrModule, module: m}}
	env.ribs = [2][]lateRib{rib, rib}
	slot.CompareAndSwap(nil, env)
	return slot.Load()
}

// lateOwner is the late resolution of one owner; it implements
// [lower.OwnerResolution]. Its tables are sorted by NodeId and read by
// binary search (an owner's NodeIds are not contiguous).
type lateOwner struct {
	r       *Resolver
	info    *OwnerInfo
	partial []resRecord
	rare    []hir.Res
	labels  []labelRecord
	traits  []traitRecord
	// nested holds the starting environment of the owners nested directly
	// in this one (keyed by their NodeId).
	nested map[syntax.NodeId]*lateEnv
	// synth lists the synthetic anon consts the owner needs, in resolution
	// order.
	synth []synthReq
	// released marks the stub ReleaseLateOwner leaves: only nested is kept.
	released bool
}

// ReleaseLateOwner frees the late resolution of the local HIR owner def
// once it has been lowered. Only what late resolution of the owners nested
// in def needs (their starting environments) is kept. Lowering def again
// afterwards is an internal error (its tables are gone). Does nothing if
// def was never late-resolved. Safe for concurrent use.
func (r *Resolver) ReleaseLateOwner(tcx *middle.Ctxt, def base.DefId) {
	if def.Krate != r.Krate {
		base.Bugf("resolve: ReleaseLateOwner of upstream owner %v", def)
	}
	slot := r.lateTables(tcx).owners.at(def.Index)
	if o := slot.Load(); o != nil && !o.released {
		slot.Store(&lateOwner{r: o.r, info: o.info, nested: o.nested, released: true})
	}
}

// live Bugfs if o's tables were released.
func (o *lateOwner) live() {
	if o.released {
		base.Bugf("resolve: late resolution of %v read after ReleaseLateOwner", o.info.Def)
	}
}

// synthReq is a synthetic anon const an owner needs.
type synthReq struct {
	kind lower.SyntheticConst
	id   syntax.NodeId
	span base.Span
}

// resRecord is one recorded path resolution in compact form (36 bytes
// instead of the 72 of a NodeId and a lower.PartialRes). While an owner
// is resolved records are appended in resolution order; ifAbsent marks
// rustc's record_segment_res, which does not overwrite an earlier record.
type resRecord struct {
	id         syntax.NodeId
	binding    syntax.NodeId
	def        base.DefId
	unresolved int32
	// rare is 1 + the index into the owner's rare resolutions of a
	// resolution with a field the compact form does not hold (a name or
	// attribute kind); 0 otherwise.
	rare      int32
	defKind   hir.DefKind
	kind      hir.ResKind
	prim      hir.PrimTy
	traitImpl bool
	ifAbsent  bool
}

// isRare reports whether r has fields a resRecord does not hold.
func isRare(r hir.Res) bool {
	return r.NameStr() != "" || r.Attr != 0 || r.LocalHirId() != (hir.HirId{})
}

// decode returns the resolution a record holds.
func (rec *resRecord) decode(rare []hir.Res) lower.PartialRes {
	var r hir.Res
	if rec.rare != 0 {
		r = rare[rec.rare-1]
	} else {
		r = hir.Res{Kind: rec.kind, Def: rec.defKind, Prim: rec.prim, IsTraitImpl: rec.traitImpl, DefId: rec.def}
	}
	return lower.PartialRes{Base: lower.Res{R: r, Binding: rec.binding}, UnresolvedSegments: int(rec.unresolved)}
}

type labelRecord struct{ id, target syntax.NodeId }

type traitRecord struct {
	id     syntax.NodeId
	traits []hir.TraitCandidate
}

// finishRecords sorts and compacts recs in place and returns the final
// resolution table: one record per NodeId, sorted. The last overwriting
// record of a NodeId wins; an ifAbsent record counts only when it comes
// before every other record.
func finishRecords(recs []resRecord) []resRecord {
	if len(recs) == 0 {
		return nil
	}
	byId := func(a, b resRecord) int { return cmp.Compare(a.id, b.id) }
	if !slices.IsSortedFunc(recs, byId) {
		slices.SortStableFunc(recs, byId)
	}
	n := 0
	for i := 0; i < len(recs); {
		j := i + 1
		cur := recs[i]
		for j < len(recs) && recs[j].id == cur.id {
			if !recs[j].ifAbsent {
				cur = recs[j]
			}
			j++
		}
		recs[n] = cur
		n++
		i = j
	}
	return slices.Clone(recs[:n])
}

func (o *lateOwner) Ast() lower.AstOwner {
	o.live()
	i := o.info
	switch i.Kind {
	case OwnerCrate:
		return lower.AstOwner{Kind: lower.AstOwnerCrate, Crate: i.Crate}
	case OwnerItem:
		return lower.AstOwner{Kind: lower.AstOwnerItem, Item: i.Item}
	case OwnerTraitItem:
		return lower.AstOwner{Kind: lower.AstOwnerTraitItem, Assoc: i.Assoc}
	case OwnerImplItem:
		return lower.AstOwner{Kind: lower.AstOwnerImplItem, Assoc: i.Assoc}
	}
	return lower.AstOwner{Kind: lower.AstOwnerForeignItem, Foreign: i.Foreign}
}

func (o *lateOwner) PartialRes(id syntax.NodeId) (lower.PartialRes, bool) {
	o.live()
	if i, ok := slices.BinarySearchFunc(o.partial, id, func(r resRecord, id syntax.NodeId) int { return cmp.Compare(r.id, id) }); ok {
		return o.partial[i].decode(o.rare), true
	}
	if res, ok := o.r.GlobImportRes(id); ok {
		return lower.PartialRes{Base: lower.Res{R: res}}, true
	}
	return lower.PartialRes{}, false
}

func (o *lateOwner) ImportRes(id syntax.NodeId) (hir.PerNS[hir.Res], bool) { return o.r.ImportRes(id) }

func (o *lateOwner) LabelRes(id syntax.NodeId) (syntax.NodeId, bool) {
	o.live()
	if i, ok := slices.BinarySearchFunc(o.labels, id, func(r labelRecord, id syntax.NodeId) int { return cmp.Compare(r.id, id) }); ok {
		return o.labels[i].target, true
	}
	return 0, false
}

func (o *lateOwner) DefId(id syntax.NodeId) (base.DefId, bool) { return o.r.OptLocalDefId(id) }

func (o *lateOwner) SyntheticDefId(kind lower.SyntheticConst, id syntax.NodeId) (base.DefId, bool) {
	return o.r.LookupSyntheticConst(uint8(kind), id)
}

func (o *lateOwner) TraitMap(id syntax.NodeId) []hir.TraitCandidate {
	o.live()
	if i, ok := slices.BinarySearchFunc(o.traits, id, func(r traitRecord, id syntax.NodeId) int { return cmp.Compare(r.id, id) }); ok {
		return o.traits[i].traits
	}
	return nil
}

// ---- ribs ----

// lateRibKind is rustc's RibKind.
type lateRibKind uint8

const (
	lrNormal lateRibKind = iota
	lrBlock
	lrAssocItem
	lrFnOrCoroutine
	lrMoveExpr
	lrItem
	lrConstantItem
	lrModule
	lrMacroDefinition
	lrForwardGenericParamBan
	lrConstParamTy
	lrInlineAsmSym
)

// containsParams reports whether the rib's bindings are generic parameters
// (macros 2.0 hygiene) rather than locals (macro_rules hygiene).
func (k lateRibKind) containsParams() bool {
	switch k {
	case lrConstParamTy, lrAssocItem, lrItem, lrForwardGenericParamBan:
		return true
	}
	return false
}

func (k lateRibKind) isLabelBarrier() bool { return k == lrFnOrCoroutine || k == lrConstantItem }

// lateRib is one rib. Its bindings are the slice of the namespace's
// binding stack from start up to the next rib's start.
type lateRib struct {
	kind lateRibKind
	// noGenerics marks ConstantItem(ConstantHasGenerics::No).
	noGenerics bool
	// module is the module of Block and Module ribs (nil for a block
	// without items).
	module *Module
	// macroDef is the macro of a MacroDefinition rib.
	macroDef base.DefId
	// firstRib is the first rib of the closure scope of a MoveExpr rib.
	firstRib int32
	start    int32
}

type lateBinding struct {
	key base.IdentKey
	res lower.Res
}

type labelBinding struct {
	key    base.IdentKey
	target syntax.NodeId
}

type moveScope struct {
	some     bool
	firstRib int32
}

// lateEnv is the visitor state an owner's resolution starts from: the
// ribs of the enclosing owners, as an immutable chain of frames. A frame
// holds the ribs its owner had pushed when it took the snapshot; parent
// holds the ribs below them. Rib indexes are absolute: the ribs of the
// parent chain come first (depth and labelDepth count them).
type lateEnv struct {
	parent     *lateEnv
	depth      [2]int32
	labelDepth int32
	ribs       [2][]lateRib
	binds      [2][]lateBinding
	labelRibs  []lateRib
	labelBinds []labelBinding
	moveScopes []moveScope
	// module is the parent scope's module.
	module *Module
	// traitRef is the module of rustc's current_trait_ref.
	traitRef *Module
	// selfItem is rustc's diag_metadata.current_self_item.is_some().
	selfItem bool
	// implOfTrait and selfTyId describe the impl of an impl item.
	implOfTrait bool
	selfTyId    syntax.NodeId
}

// total returns the number of ribs of ns in e and its parents.
func (e *lateEnv) total(ns base.Namespace) int32 {
	if e == nil {
		return 0
	}
	return e.depth[ns] + int32(len(e.ribs[ns]))
}

func (e *lateEnv) labelTotal() int32 {
	if e == nil {
		return 0
	}
	return e.labelDepth + int32(len(e.labelRibs))
}
