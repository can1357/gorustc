package resolve

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// Accessors of a frozen resolver for the lazy stages (late resolution,
// lowering). All are safe for concurrent use once the crate is frozen.

// Owner returns the AST node and context of a HIR owner of the crate (nil
// if def is not an owner).
func (r *Resolver) Owner(def base.DefId) *OwnerInfo {
	if def.Krate != r.Krate {
		base.Bugf("resolve: Owner(%v) asked of crate %s", def, r.Crate.Name)
	}
	if def.Index == 0 {
		return r.rootOwner
	}
	return r.owners.get(def.Index)
}

// ImportRes returns the per-namespace resolution of a single `use` leaf
// (keyed by the NodeId of the `use` item or nested use tree).
func (r *Resolver) ImportRes(id syntax.NodeId) (UseRes, bool) {
	u, ok := r.importRes[id]
	return u, ok
}

// GlobImportRes returns the module a glob import imports from (keyed by
// the glob use tree's NodeId).
func (r *Resolver) GlobImportRes(id syntax.NodeId) (hir.Res, bool) {
	u, ok := r.globImportRes[id]
	return u, ok
}

// ExternCrate returns the crate an `extern crate` item loads.
func (r *Resolver) ExternCrate(def base.DefId) (base.CrateNum, bool) {
	e := r.externCrateMap.get(def.Index)
	return e.c, e.ok
}

// ExpnThatDefined returns the expansion a definition was created in
// (rustc expn_that_defined).
func (r *Resolver) ExpnThatDefined(def base.DefId) base.ExpnId {
	if def.Krate != r.Krate {
		return r.prog.tcx.Fork().ExpnThatDefined(def)
	}
	return r.expnThatDefined.get(def.Index)
}

// MacroRulesScopeOf returns the scope a `macro_rules!` definition creates.
func (r *Resolver) MacroRulesScopeOf(def base.DefId) *MacroRulesScopeRef {
	return r.macroRulesScopes.get(def.Index)
}

// CreateSyntheticConst returns the anon const of kind (one of the
// Synthetic* constants) keyed by NodeId id, creating it under parent on
// first use. Late resolution calls this for the constants rustc's lowering
// creates that depend on resolution results; concurrent callers get the
// same DefId.
func (r *Resolver) CreateSyntheticConst(tcx *middle.Ctxt, kind uint8, id syntax.NodeId, parent base.DefId, span base.Span) base.DefId {
	key := syntheticKey{kind, id}
	r.syntheticMu.Lock()
	defer r.syntheticMu.Unlock()
	if d, ok := r.syntheticConsts[key]; ok {
		return d
	}
	if d, ok := r.lateSynthetic[key]; ok {
		return d
	}
	d := tcx.CreateDef(parent, defPathData(base.DefAnonConst, ""), middle.DefData{Kind: base.DefAnonConst, Span: span})
	if r.lateSynthetic == nil {
		r.lateSynthetic = map[syntheticKey]base.DefId{}
	}
	r.lateSynthetic[key] = d
	return d
}

// LookupSyntheticConst returns a synthetic const created eagerly or by
// CreateSyntheticConst.
func (r *Resolver) LookupSyntheticConst(kind uint8, id syntax.NodeId) (base.DefId, bool) {
	key := syntheticKey{kind, id}
	if d, ok := r.syntheticConsts[key]; ok {
		return d, true
	}
	r.syntheticMu.Lock()
	defer r.syntheticMu.Unlock()
	d, ok := r.lateSynthetic[key]
	return d, ok
}

// IsFrozen reports whether the crate's eager phase has finished.
func (r *Resolver) IsFrozen() bool { return r.frozen }

// Tcx returns the resolver's query handle. It belongs to the goroutine
// running the crate's eager phase; lazy stages must use their own.
func (r *Resolver) Tcx() *middle.Ctxt { return r.tcx }

// ownerIndexes returns the DefIndexes of the crate's HIR owners (crate
// root excluded), in no particular order.
func (r *Resolver) ownerIndexes() []base.DefIndex {
	var out []base.DefIndex
	r.owners.forEach(r.tcx.NumDefs(r.Krate), func(o *OwnerInfo) bool { return o != nil }, func(i base.DefIndex, _ *OwnerInfo) {
		out = append(out, i)
	})
	return out
}

// blockModule returns the anonymous module of block id (nil if the block
// has none).
func (r *Resolver) blockModule(id syntax.NodeId) *Module {
	if isBodyLocal(id) && r.cur == nil {
		base.Bugf("resolve: body-local block %#x without its owner (use BlockModuleIn)", id)
	}
	return r.BlockMap[id]
}
