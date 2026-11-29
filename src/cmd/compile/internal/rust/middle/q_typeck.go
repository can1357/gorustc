package middle

import (
	"cmp"
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// Queries over body type checking, THIR and region scopes. Closures,
// coroutine bodies and inline consts are type-checked with their typeck
// root (tcx.TypeckRoot); the accessors below redirect to it.

// ThirBody is the result of thir_body: the THIR of a body, its value
// expression and the body's region scope tree (both are dead once MIR
// building of the body is done).
type ThirBody struct {
	Thir      *thir.Thir
	Expr      thir.ExprId
	ScopeTree *ScopeTree
}

var (
	// TypeckRootQuery: the type-check results of a typeck root (rustc
	// typeck_root); providers must return frozen results. Call it through
	// Ctxt.Typeck, which accepts any body owner.
	TypeckRootQuery = NewQuery[base.DefId, *ty.TypeckResults]("typeck_root")
	// RegionScopeTreeQuery: the region scope tree of a body (rustc
	// region_scope_tree, but per body: a closure or inline const has its
	// own tree, rooted at its expression). Like thir_body it is NOT
	// memoized: thir_body computes it and hands it on with the THIR
	// (ThirBody.ScopeTree), so it is freed together with it.
	RegionScopeTreeQuery = NewQuery[base.DefId, *ScopeTree]("region_scope_tree")
	// ClosureTypeinfoQuery: the captures of a closure-like def (rustc
	// closure_typeinfo). Its provider is defined in middle.
	ClosureTypeinfoQuery = NewQuery[base.DefId, *ty.ClosureTypeInfo]("closure_typeinfo")
	// TypeckFactsQuery: the cross-body facts of a typeck root (see
	// TypeckFacts). Call it through Ctxt.TypeckFacts.
	TypeckFactsQuery = NewQuery[base.DefId, *TypeckFacts]("typeck_facts")
	// TypeckFactsCacheQuery: the facts cache of the compilation, nil when
	// off.
	TypeckFactsCacheQuery = NewQuery[struct{}, TypeckFactsCache]("typeck_facts_cache")
	// ThirBodyQuery: builds the THIR of a body owner (rustc thir_body).
	// It is NOT memoized: rustc steals the THIR once MIR is built, and here
	// Ctxt.ThirBody runs the provider on every call instead, so the THIR is
	// garbage once its consumer (MIR building) is done.
	ThirBodyQuery = NewQuery[base.DefId, ThirBody]("thir_body")
)

func init() {
	ClosureTypeinfoQuery.Provide(closureTypeinfo)
}

// closureTypeinfo is rustc's closure_typeinfo provider minus the
// borrowck-only user-provided signature and the diagnostics-only kind
// origin.
func closureTypeinfo(tcx *Ctxt, def base.DefId) *ty.ClosureTypeInfo {
	if !tcx.IsClosureLike(def) {
		base.Bugf("middle: closure_typeinfo of non-closure %v", def)
	}
	return &ty.ClosureTypeInfo{Captures: tcx.Typeck(def).ClosureMinCapturesFlattened(def)}
}

// Typeck returns the type-check results of the body of def, which may be a
// closure or inline const (rustc typeck: typeck_root of the typeck root).
func (tcx *Ctxt) Typeck(def base.DefId) *ty.TypeckResults {
	return TypeckRootQuery.Get(tcx, tcx.TypeckRoot(def))
}

// TypeckFacts are the facts of a typeck root's results that other bodies
// read (perf-design §3.6 "cross-body facts"): type_of of the opaque types
// it defines (their hidden types), of its closures and coroutines (the
// closure type carries kind, signature and upvar types) and of the anon
// consts whose types its lowering fed. Served from the facts cache, they
// let those readers skip type-checking the root. Entries are sorted by
// DefId.
type TypeckFacts struct {
	// HiddenTypes are the hidden types of the opaques the root defines.
	HiddenTypes []DefType
	// Types are type_of of the closure-like defs of the root and of the
	// anon consts its type check fed.
	Types []DefType
}

// DefType is a definition with a type.
type DefType struct {
	Def base.DefId
	Ty  *ty.Ty
}

// HiddenType returns the hidden type of opaque def, if the root defines it.
func (f *TypeckFacts) HiddenType(def base.DefId) (*ty.Ty, bool) {
	return findDefType(f.HiddenTypes, def)
}

// TypeOf returns type_of(def) for a closure-like def of the root or an anon
// const whose type the root's type check fed.
func (f *TypeckFacts) TypeOf(def base.DefId) (*ty.Ty, bool) { return findDefType(f.Types, def) }

func findDefType(l []DefType, def base.DefId) (*ty.Ty, bool) {
	i, ok := slices.BinarySearchFunc(l, def, func(e DefType, d base.DefId) int { return CompareDefIds(e.Def, d) })
	if !ok {
		return nil, false
	}
	return l[i].Ty, true
}

// CompareDefIds orders DefIds by crate, then index.
func CompareDefIds(a, b base.DefId) int {
	if a.Krate != b.Krate {
		return cmp.Compare(a.Krate, b.Krate)
	}
	return cmp.Compare(a.Index, b.Index)
}

// TypeckFactsCache is the store of typeck facts: one entry per typeck
// root, keyed by the root's session-independent identity and the
// compilation's options, valid while the base inputs its type check
// recorded are unchanged. Caches that buffer part of what Store writes
// implement ItemCacheFlusher; the driver calls Flush once at the end.
type TypeckFactsCache interface {
	// Lookup returns the valid entry of root and the dependencies it
	// recorded, if any.
	Lookup(tcx *Ctxt, root base.DefId) (*TypeckFacts, DepSet, bool)
	// Store records f with its dependencies deps as the entry of root.
	Store(tcx *Ctxt, root base.DefId, f *TypeckFacts, deps DepSet)
}

// TypeckFacts returns the cross-body facts of the typeck root of def: a
// valid cache entry when there is one, else extracted from Typeck.
func (tcx *Ctxt) TypeckFacts(def base.DefId) *TypeckFacts {
	return TypeckFactsQuery.Get(tcx, tcx.TypeckRoot(def))
}

// TypeckFactsCache returns the facts cache of the compilation, nil when off.
func (tcx *Ctxt) TypeckFactsCache() TypeckFactsCache {
	return TypeckFactsCacheQuery.Get(tcx, struct{}{})
}

// RegionScopeTree computes the region scope tree of the body of def. Every
// call runs the provider again (see RegionScopeTreeQuery); MIR building
// gets the tree with the THIR instead.
func (tcx *Ctxt) RegionScopeTree(def base.DefId) *ScopeTree {
	return computeUnmemoized(tcx, RegionScopeTreeQuery, def)
}

// ClosureTypeinfo returns the capture information of closure-like def.
func (tcx *Ctxt) ClosureTypeinfo(def base.DefId) *ty.ClosureTypeInfo {
	return ClosureTypeinfoQuery.Get(tcx, def)
}

// ClosureCaptures returns the places captured by def in capture order
// (field order of the closure's upvar tuple); nil if def is not
// closure-like.
func (tcx *Ctxt) ClosureCaptures(def base.DefId) []*ty.CapturedPlace {
	if !tcx.IsClosureLike(def) {
		return nil
	}
	return tcx.ClosureTypeinfo(def).Captures
}

// ThirBody builds and returns the THIR of body owner def. Every call runs
// the provider again (see ThirBodyQuery); callers keep the result as long
// as they need it.
func (tcx *Ctxt) ThirBody(def base.DefId) ThirBody {
	return computeUnmemoized(tcx, ThirBodyQuery, def)
}

// computeUnmemoized runs the provider of q for def without storing the
// result, with cycle detection.
func computeUnmemoized[V any](tcx *Ctxt, q *Query[base.DefId, V], def base.DefId) V {
	p := q.getProvider(tcx)
	if p == nil {
		base.Bugf("middle: query %s(%v) has no provider", q.info.name, def)
	}
	for i := len(tcx.stack) - 1; i >= 0; i-- {
		if f := tcx.stack[i]; f.q == &q.info && f.key == any(def) {
			base.Bugf("%s", tcx.cycleReport(i, &q.info, def))
		}
	}
	return q.compute(tcx, p, def, def)
}

// HasTypeckResults reports whether def has type-check results: its typeck
// root owns a body (rustc has_typeck_results).
func (tcx *Ctxt) HasTypeckResults(def base.DefId) bool {
	return tcx.HirMaybeBodyOwnedBy(tcx.TypeckRoot(def)) != nil
}

// ScopeSpan returns the span of scope s of tree (rustc Scope::span): the
// span of its node, starting after the indexed statement for a remainder
// scope. It is the dummy span if the tree has no root body.
func (tcx *Ctxt) ScopeSpan(s thir.Scope, tree *ScopeTree) base.Span {
	id, ok := tree.ScopeHirId(s)
	if !ok {
		return base.Span{}
	}
	span := tcx.HirSpan(id)
	if s.Data.Kind == thir.ScopeRemainder {
		if blk, ok := tcx.HirNode(id).(*hir.Block); ok {
			// Macro-generated statements may lie outside the block.
			stmt := blk.Stmts[s.Data.FirstStatementIndex].Span
			if span.Lo <= stmt.Lo && stmt.Lo <= span.Hi {
				span.Lo = stmt.Lo
			}
		}
	}
	return span
}
