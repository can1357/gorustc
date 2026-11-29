package resolve

import (
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/expand"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// Body units (frontend-design §1.5, F1c).
//
// With `-Z gorustc-lazy-bodies` the crate is parsed as a skeleton: a fn
// body or const/static initializer the prescan classifies lazy stays a
// syntax.LazyBody (Fn.Lazy, ConstItem.Lazy, StaticItem.Lazy) through the
// crate's expansion. Each such body is a BodyUnit, keyed by its owner. A
// unit is forced (parsed, expanded, def-collected, its imports resolved)
// at most once, on first demand: ForceBody. Forcing never writes into the
// AST (crate-wide walks run concurrently); the expanded body lives in the
// unit and is reached through FnBody/InitExpr.
//
// A unit is expanded by a body view: a copy of the crate's resolver that
// shares the crate's frozen tables (crateShared, modules, preludes) and
// has its own expansion-time tables and NodeId space. The body's NodeIds
// are body-local: bodyLocalBit | local, numbered from 1 per unit, so they
// never collide with item-level ids but do collide across units. Tables
// keyed by NodeId therefore exist per unit; lookups of body-local ids take
// the owner (the *In accessors) and go to the owner's unit. Definitions
// get crate-wide DefIndexes when the unit is forced: ForceAllBodies forces
// in owner order, which makes them deterministic for library compiles.
//
// Bodies whose prescan names an item-capable macro (the set N, see
// ItemCapableNames) are forced at the end of the crate's eager phase, in
// owner order, before the crate's imports are finalized (rule 6): their
// expansion may produce items (impls) the rest of the crate sees.

// bodyLocalBit tags body-local NodeIds.
const bodyLocalBit syntax.NodeId = 1 << 31

// isBodyLocal reports whether id is a body-local NodeId.
func isBodyLocal(id syntax.NodeId) bool { return id&bodyLocalBit != 0 }

// BodyUnit is one lazily parsed body and everything inside it.
type BodyUnit struct {
	// Owner is the fn, const or static owning the body.
	Owner base.DefId
	// Block is the expanded fn body; Expr the expanded initializer.
	Block *syntax.Block
	Expr  *syntax.Expr
	// Defs are the definitions created inside the body, in creation
	// order; Nested the HIR owners among them.
	Defs   []base.DefId
	Nested []base.DefId

	lazy *syntax.LazyBody
	// ip and ps are the invocation parent and parent scope the body's
	// root is collected and expanded with (the owner's, at the body).
	ip InvocationParent
	ps ParentScope
	// lintId is the owner's NodeId.
	lintId syntax.NodeId
	// eager marks units forced during the crate's eager phase.
	eager bool

	once sync.Once
	done atomic.Bool
	// tcx is the forcing caller's query handle (set while forcing); view
	// the body view expanding the unit (nil once forced).
	tcx  *middle.Ctxt
	view *Resolver

	// The unit's NodeId-keyed tables (body-local ids), frozen once forced.
	nextLocal       syntax.NodeId
	nodeToDef       []base.DefIndex
	blockMap        map[syntax.NodeId]*Module
	importRes       map[syntax.NodeId]UseRes
	globImportRes   map[syntax.NodeId]hir.Res
	syntheticConsts map[syntheticKey]base.DefId
	// lateSynthetic are the unit's synthetic consts created by late
	// resolution (guarded by crateShared.syntheticMu).
	lateSynthetic map[syntheticKey]base.DefId
}

// MacroRulesScopeMarker implements expand.MacroRulesScope.
func (*MacroRulesScopeRef) MacroRulesScopeMarker() {}

// lazyBodiesOn reports whether the session parses skeletons.
func (p *Program) lazyBodiesOn() bool {
	_, ok := p.sess.Opts.ZFlags["gorustc-lazy-bodies"]
	return ok
}

// crateResolver returns the crate's resolver (r itself unless r is a body
// view).
func (r *Resolver) crateResolver() *Resolver {
	if r.crate != nil {
		return r.crate
	}
	return r
}

// noteLazyBody records the unit of a lazy body met by the def collector.
// ip is the invocation parent the body would have been collected with.
func (v *defCollector) noteLazyBody(owner base.DefId, lazy *syntax.LazyBody, ip InvocationParent, lintId syntax.NodeId) {
	r := v.r
	if r.cur != nil {
		base.Bugf("resolve: lazy body inside the body of %v", r.cur.Owner)
	}
	u := &BodyUnit{Owner: owner, lazy: lazy, ip: ip, ps: v.ps, lintId: lintId}
	r.units = append(r.units, u)
	r.unitOf.set(owner.Index, u)
}

// unitFor returns the unit def's body belongs to: its own lazy body or,
// for an owner nested in a forced body, the enclosing unit (nil if none).
func (r *Resolver) unitFor(def base.DefId) *BodyUnit {
	if def.Krate != r.Krate {
		base.Bugf("resolve: unitFor(%v) asked of crate %s", def, r.Crate.Name)
	}
	if u := r.unitOf.get(def.Index); u != nil {
		return u
	}
	if o := r.owners.get(def.Index); o != nil && o.Unit.IsValid() {
		return r.unitOf.get(o.Unit.Index)
	}
	return nil
}

// ForceBody forces the body unit owner belongs to and returns it (nil if
// owner has no lazy body and is not nested in one). Single-flight and safe
// for concurrent use; tcx is the caller's query handle.
func (r *Resolver) ForceBody(tcx *middle.Ctxt, owner base.DefId) *BodyUnit {
	cr := r.crateResolver()
	u := cr.unitFor(owner)
	if u == nil {
		return nil
	}
	cr.force(tcx, u)
	return u
}

// force forces u once.
func (r *Resolver) force(tcx *middle.Ctxt, u *BodyUnit) {
	if u.done.Load() {
		return
	}
	u.once.Do(func() {
		r.forceMu.Lock()
		defer r.forceMu.Unlock()
		r.forceUnit(tcx, u)
		u.done.Store(true)
	})
}

// ForceAllBodies forces every body unit of the crate, in owner order.
func (r *Resolver) ForceAllBodies(tcx *middle.Ctxt) {
	cr := r.crateResolver()
	for _, u := range cr.units {
		cr.force(tcx, u)
	}
}

// FnBody returns the body of fn def: f.Body, or the forced body of its
// lazy unit.
func (r *Resolver) FnBody(def base.DefId, f *syntax.Fn) *syntax.Block {
	if f.Body != nil || f.Lazy == nil {
		return f.Body
	}
	return r.ForceBody(r.prog.tcx.Fork(), def).Block
}

// InitExpr returns the initializer of const/static def: e, or the forced
// initializer of its lazy unit.
func (r *Resolver) InitExpr(def base.DefId, lazy *syntax.LazyBody, e *syntax.Expr) *syntax.Expr {
	if e != nil || lazy == nil {
		return e
	}
	return r.ForceBody(r.prog.tcx.Fork(), def).Expr
}

// forcedBody returns the expanded body of a lazy unit owned by def if it
// was forced (or forced is set), nil otherwise.
func (r *Resolver) forcedUnit(def base.DefId, force bool) *BodyUnit {
	u := r.unitOf.get(def.Index)
	if u == nil || u.Owner != def {
		return nil
	}
	if force {
		r.force(r.prog.tcx.Fork(), u)
	}
	if !u.done.Load() {
		return nil
	}
	return u
}

// EnterBody implements expand.BodyResolver: the body view expanding
// owner's unit.
func (r *Resolver) EnterBody(owner base.DefId, ps expand.ParentScopeData) expand.Resolver {
	cr := r.crateResolver()
	u := cr.unitOf.get(owner.Index)
	if u == nil || u.tcx == nil {
		base.Bugf("resolve: EnterBody(%v) outside of forcing", owner)
	}
	u.view = cr.newBodyView(u.tcx, u)
	return u.view
}

// newBodyView returns the view expanding unit u.
func (r *Resolver) newBodyView(tcx *middle.Ctxt, u *BodyUnit) *Resolver {
	v := new(Resolver)
	*v = *r
	v.tcx = tcx
	v.crate, v.cur = r, u
	v.errs = nil
	v.determinedImports, v.indeterminateImports = nil, nil
	v.BlockMap = map[syntax.NodeId]*Module{}
	v.localModules = nil
	v.astTransformScopes = map[base.ExpnId]*Module{}
	v.procMacroStubs = map[base.DefIndex]bool{}
	v.containersDerivingCopy, v.containersDerivingOrd = map[base.ExpnId]bool{}, map[base.ExpnId]bool{}
	v.invocationParentScopes = map[base.ExpnId]ParentScope{u.ps.Expansion: u.ps}
	v.invocationParents = map[base.ExpnId]InvocationParent{u.ps.Expansion: u.ip}
	v.outputMacroRulesScopes = map[base.ExpnId]*MacroRulesScopeRef{}
	v.helperAttrs = map[base.ExpnId][]helperAttr{}
	v.deriveData = map[base.ExpnId]*deriveData{}
	v.nextNodeId = 0
	v.nodeToDef = nil
	v.implTraitNames = map[syntax.NodeId]string{}
	v.importRes = map[syntax.NodeId]UseRes{}
	v.globImportRes = map[syntax.NodeId]hir.Res{}
	v.globDelegationInvocIds = map[base.ExpnId]bool{}
	v.implUnexpandedInvocations = map[base.DefIndex]map[base.ExpnId]struct{}{}
	v.implBindingKeys = map[base.DefIndex]map[BindingKey]struct{}{}
	v.pendingPatTyConsts = nil
	v.syntheticConsts = map[syntheticKey]base.DefId{}
	v.cycles = nil
	v.delayedVisErrors = nil
	v.placeholderFieldIndices = map[base.ExpnId]int{}
	v.expansionCount = 0
	return v
}

// forceUnit parses and expands u's body and resolves its imports. Called
// with forceMu held, by the crate's resolver.
func (r *Resolver) forceUnit(tcx *middle.Ctxt, u *BodyUnit) {
	if r.bodies == nil {
		base.Bugf("resolve: forcing a body of crate %s without a body expander", r.Crate.Name)
	}
	u.tcx = tcx
	defer func() { u.tcx, u.view = nil, nil }()
	ps := expand.ParentScopeData{
		Module:     expand.ModuleData{ModPath: r.modPath(u.ps.Module)},
		Expansion:  u.ps.Expansion,
		LintNodeId: u.lintId,
		MacroRules: u.ps.MacroRules,
	}
	var err error
	if u.lazy.Group != nil {
		var b *syntax.Block
		if b, err = u.lazy.Parse(r.parseSess); err == nil {
			u.Block, err = r.bodies.ExpandBody(u.Owner, ps, b, u.eager)
		}
	} else {
		var e *syntax.Expr
		if e, err = u.lazy.ParseExpr(r.parseSess); err == nil {
			u.Expr, err = r.bodies.ExpandBodyExpr(u.Owner, ps, e, u.eager)
		}
	}
	v := u.view
	if err != nil {
		if be, ok := err.(*expand.BodyExpansionError); ok {
			base.Bugf("resolve: %v", be)
		}
		sp := u.lazy.Span
		switch e := err.(type) {
		case *expand.Error:
			sp = e.Span
		case *syntax.ParseError:
			sp = e.Span
		}
		r.errorf(sp, "%v", err)
		if v != nil {
			r.absorbView(v)
		}
		return
	}
	v.ResolveImports()
	v.finalizeImports()
	v.reportDelayedVisErrors()
	v.createPendingSyntheticConsts()
	u.nextLocal = v.nextNodeId
	u.nodeToDef = v.nodeToDef
	u.blockMap = v.BlockMap
	u.importRes = v.importRes
	u.globImportRes = v.globImportRes
	u.syntheticConsts = v.syntheticConsts
	for expn, m := range v.astTransformScopes {
		r.bodyAstScopes.Store(expn, m)
	}
	r.absorbView(v)
}

// absorbView folds what a body view collected for the whole crate back
// into the crate's resolver: everything for a unit forced during the eager
// phase (the crate is not frozen yet), only the error count afterwards
// (errors are reported directly then).
func (r *Resolver) absorbView(v *Resolver) {
	r.expansionCount += v.expansionCount
	if r.frozen {
		return
	}
	r.errs = append(r.errs, v.errs...)
	r.refs, r.pathHeadCrates = v.refs, v.pathHeadCrates
	r.implDefs, r.codegenAttrItems, r.linkForeignMods = v.implDefs, v.codegenAttrItems, v.linkForeignMods
	r.langCands, r.diagCands, r.langAttrs, r.diagAttrs = v.langCands, v.diagCands, v.langAttrs, v.diagAttrs
	r.localModules = append(r.localModules, v.localModules...)
	r.cycles = append(r.cycles, v.cycles...)
}

// modPath returns the module path (crate name first) of the closest
// normal module enclosing m, as module_path!() sees it.
func (r *Resolver) modPath(m *Module) []base.Ident {
	var names []string
	for ; m != nil; m = m.Parent {
		if m.Kind == ModuleDef && m.DefKind == base.DefMod && m.DefId.Index != 0 {
			names = append(names, m.Name)
		}
	}
	out := make([]base.Ident, 0, len(names)+1)
	out = append(out, base.Ident{Name: r.Crate.Name})
	for i := len(names) - 1; i >= 0; i-- {
		out = append(out, base.Ident{Name: names[i]})
	}
	return out
}

// ---- NodeId-keyed tables ----

// nextBodyNodeId hands out the next body-local NodeId of the view's unit.
func (r *Resolver) nextBodyNodeId() syntax.NodeId {
	r.nextNodeId++
	if r.nextNodeId >= bodyLocalBit {
		base.Bugf("resolve: body of %v has too many nodes", r.cur.Owner)
	}
	return bodyLocalBit | r.nextNodeId
}

// unitOfOwner returns the unit a body-local id of owner belongs to.
func (r *Resolver) unitOfOwner(owner base.DefId) *BodyUnit {
	cr := r.crateResolver()
	u := cr.unitFor(owner)
	if u == nil {
		base.Bugf("resolve: body-local NodeId asked of %v, which has no lazy body", owner)
	}
	cr.force(r.prog.tcx.Fork(), u)
	return u
}

// OptLocalDefIdIn is OptLocalDefId for a NodeId of owner (item-level or
// body-local).
func (r *Resolver) OptLocalDefIdIn(owner base.DefId, id syntax.NodeId) (base.DefId, bool) {
	if !isBodyLocal(id) {
		return r.crateResolver().OptLocalDefId(id)
	}
	return unitDef(r.Krate, r.unitOfOwner(owner).nodeToDef, id)
}

// LocalDefIdIn is OptLocalDefIdIn for nodes known to have a definition.
func (r *Resolver) LocalDefIdIn(owner base.DefId, id syntax.NodeId) base.DefId {
	d, ok := r.OptLocalDefIdIn(owner, id)
	if !ok {
		base.Bugf("resolve: no definition for NodeId %#x of %v", id, owner)
	}
	return d
}

func unitDef(krate base.CrateNum, tab []base.DefIndex, id syntax.NodeId) (base.DefId, bool) {
	i := int(id &^ bodyLocalBit)
	if i < len(tab) {
		if idx := tab[i]; idx != base.InvalidDefIndex {
			return base.DefId{Krate: krate, Index: idx}, true
		}
	}
	return base.NoDef, false
}

// BlockModuleIn returns the anonymous module of block id of owner.
func (r *Resolver) BlockModuleIn(owner base.DefId, id syntax.NodeId) *Module {
	if !isBodyLocal(id) {
		return r.crateResolver().BlockMap[id]
	}
	return r.unitOfOwner(owner).blockMap[id]
}

// ImportResIn is ImportRes for a `use` of owner.
func (r *Resolver) ImportResIn(owner base.DefId, id syntax.NodeId) (UseRes, bool) {
	if !isBodyLocal(id) {
		return r.crateResolver().ImportRes(id)
	}
	u := r.unitOfOwner(owner)
	res, ok := u.importRes[id]
	return res, ok
}

// GlobImportResIn is GlobImportRes for a glob `use` of owner.
func (r *Resolver) GlobImportResIn(owner base.DefId, id syntax.NodeId) (hir.Res, bool) {
	if !isBodyLocal(id) {
		return r.crateResolver().GlobImportRes(id)
	}
	u := r.unitOfOwner(owner)
	res, ok := u.globImportRes[id]
	return res, ok
}

// SyntheticDefIdIn is SyntheticDefId for a node of owner.
func (r *Resolver) SyntheticDefIdIn(owner base.DefId, kind uint8, id syntax.NodeId) (base.DefId, bool) {
	if !isBodyLocal(id) {
		return r.crateResolver().SyntheticDefId(kind, id)
	}
	u := r.unitOfOwner(owner)
	d, ok := u.syntheticConsts[syntheticKey{kind, id}]
	return d, ok
}

// CreateSyntheticConstIn is CreateSyntheticConst for a node of owner.
func (r *Resolver) CreateSyntheticConstIn(tcx *middle.Ctxt, owner base.DefId, kind uint8, id syntax.NodeId, parent base.DefId, span base.Span) base.DefId {
	if !isBodyLocal(id) {
		return r.crateResolver().CreateSyntheticConst(tcx, kind, id, parent, span)
	}
	u := r.unitOfOwner(owner)
	key := syntheticKey{kind, id}
	if d, ok := u.syntheticConsts[key]; ok {
		return d
	}
	r.syntheticMu.Lock()
	defer r.syntheticMu.Unlock()
	if d, ok := u.lateSynthetic[key]; ok {
		return d
	}
	d := tcx.CreateDef(parent, defPathData(base.DefAnonConst, ""), middle.DefData{Kind: base.DefAnonConst, Span: span})
	if u.lateSynthetic == nil {
		u.lateSynthetic = map[syntheticKey]base.DefId{}
	}
	u.lateSynthetic[key] = d
	return d
}

// LookupSyntheticConstIn is LookupSyntheticConst for a node of owner.
func (r *Resolver) LookupSyntheticConstIn(owner base.DefId, kind uint8, id syntax.NodeId) (base.DefId, bool) {
	if !isBodyLocal(id) {
		return r.crateResolver().LookupSyntheticConst(kind, id)
	}
	u := r.unitOfOwner(owner)
	key := syntheticKey{kind, id}
	if d, ok := u.syntheticConsts[key]; ok {
		return d, true
	}
	r.syntheticMu.Lock()
	defer r.syntheticMu.Unlock()
	d, ok := u.lateSynthetic[key]
	return d, ok
}

// ---- item-capable macro names (prescan channel 6) ----

// ItemCapableNames returns the crate's set N: the names under which a
// macro that can give a body an effect outside itself may be invoked.
// Computed at the end of the crate's eager phase.
func (r *Resolver) ItemCapableNames() func(string) bool {
	n := r.crateResolver().itemCapable
	return func(name string) bool { return n[name] || expand.IsItemCapableBuiltin(name) }
}

// computeItemCapable computes N as a fixpoint over the crate's macro
// definitions and macro imports, starting from the sets of the crates it
// references (which include their re-exports' names) and the bang proc
// macros of proc-macro crates.
func (r *Resolver) computeItemCapable() {
	n := map[string]bool{}
	for _, c := range r.refs {
		if up := frozenResolver(r.prog.tcx, c); up != nil {
			for name := range up.itemCapable {
				n[name] = true
			}
		}
	}
	pred := func(name string) bool { return n[name] || expand.IsItemCapableBuiltin(name) }
	for changed := true; changed; {
		changed = false
		for _, m := range r.localMacroDefs {
			if !n[m.name] && expand.ItemCapableTokens(m.body, pred) {
				n[m.name] = true
				changed = true
			}
		}
		for _, imp := range r.determinedImports {
			if imp.Kind == ImportSingle && n[imp.Source.Name] && !n[imp.Target.Name] {
				n[imp.Target.Name] = true
				changed = true
			}
		}
	}
	r.itemCapable = n
}

// localMacroDef is a macro definition of the crate (for N).
type localMacroDef struct {
	name string
	body syntax.TokenStream
}

// forceEagerUnits forces, in owner order, the units whose prescan invokes
// a macro of N (end of the eager phase, before imports are finalized).
func (r *Resolver) forceEagerUnits() {
	r.computeItemCapable()
	pred := r.ItemCapableNames()
	for _, u := range r.units {
		for _, name := range u.lazy.Prescan.Bang {
			if pred(name) {
				u.eager = true
				r.force(r.tcx, u)
				break
			}
		}
	}
}

// notePathHeadsOf records the extern prelude names a lazy body may use as
// path heads: every identifier not preceded by `.` or `::` (a superset of
// what the body's paths, macro output included, start with).
func (r *Resolver) notePathHeadsOf(ts syntax.TokenStream) {
	prev := syntax.TokenKind(0)
	for _, tt := range ts.Trees() {
		if g := tt.Group; g != nil {
			r.notePathHeadsOf(g.Stream)
			prev = 0
			continue
		}
		t := tt.Token
		if t.Kind == syntax.TokIdent && prev != syntax.TokDot && prev != syntax.TokPathSep {
			r.notePathHead(t.Name())
		}
		prev = t.Kind
	}
}

// sealed reports whether no name can be added to the local module m any
// more: the crate is frozen and m is not a module of the body being
// forced.
func (r *Resolver) sealed(m *Module) bool {
	return r.frozen && (r.cur == nil || m.unit != r.cur)
}

// invocParentScope returns the parent scope of invocation e, looking in
// the crate's tables for a crate-level invocation seen from a body view.
func (r *Resolver) invocParentScope(e base.ExpnId) ParentScope {
	if ps, ok := r.invocationParentScopes[e]; ok || r.crate == nil {
		return ps
	}
	return r.crate.invocationParentScopes[e]
}

// invocationParent is invocParentScope for invocation parents.
func (r *Resolver) invocationParent(e base.ExpnId) (InvocationParent, bool) {
	if ip, ok := r.invocationParents[e]; ok || r.crate == nil {
		return ip, ok
	}
	ip, ok := r.crate.invocationParents[e]
	return ip, ok
}

// helperAttrsOf is invocParentScope for derive helper attributes.
func (r *Resolver) helperAttrsOf(e base.ExpnId) []helperAttr {
	if h, ok := r.helperAttrs[e]; ok || r.crate == nil {
		return h
	}
	return r.crate.helperAttrs[e]
}

// astTransformScope returns the module of an AST pass expansion created by
// the crate's expansion or by forcing one of its bodies.
func (r *Resolver) astTransformScope(e base.ExpnId) (*Module, bool) {
	if m, ok := r.astTransformScopes[e]; ok {
		return m, true
	}
	if r.crate != nil {
		if m, ok := r.crate.astTransformScopes[e]; ok {
			return m, true
		}
	}
	if len(r.units) == 0 {
		return nil, false
	}
	if m, ok := r.bodyAstScopes.Load(e); ok {
		return m.(*Module), true
	}
	return nil, false
}

// outputMacroRulesScope is invocParentScope for the macro_rules scope an
// expanded invocation produced.
func (r *Resolver) outputMacroRulesScope(e base.ExpnId) (*MacroRulesScopeRef, bool) {
	if s, ok := r.outputMacroRulesScopes[e]; ok || r.crate == nil {
		return s, ok
	}
	s, ok := r.crate.outputMacroRulesScopes[e]
	return s, ok
}
