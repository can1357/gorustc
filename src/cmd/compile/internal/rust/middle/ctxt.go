// Package middle is the query context of the Rust frontend ("tcx"): the
// definition table, lang items, session data and the memoized queries every
// semantic stage provides and consumes. It is a port of the query system and
// hir map of rustc_middle.
//
// # Ctxt
//
// [*Ctxt] is a cheap per-goroutine handle onto state shared by the whole
// compilation. Pass it as the first parameter named tcx; call [Ctxt.Fork]
// to get a handle for a new goroutine and never share one handle between
// goroutines (it carries the goroutine's active-query stack used for cycle
// detection).
//
// # Queries
//
// A query is a package-level [*Query] value declared with [NewQuery]:
//
//	// in middle/q_typeck.go, owned by the typeck agent:
//	var TypeckQuery = NewQuery[base.DefId, *TypeckResults]("typeck")
//
//	// Typeck returns the type-check results of body (rustc typeck).
//	func (tcx *Ctxt) Typeck(def base.DefId) *TypeckResults { return TypeckQuery.Get(tcx, def) }
//
// and its stage registers the provider at startup:
//
//	middle.TypeckQuery.Provide(typeck)
//
// Queries must be declared at package initialization (as package-level
// variables). Results are memoized per compilation without blocking: two
// goroutines may compute the same key concurrently; the first result stored
// wins and every caller receives the winning value. Providers must therefore
// be deterministic and free of side effects other than interning, and their
// results immutable. Queries keyed by base.DefId use dense per-crate tables;
// other keys use sharded hash maps. A query that (transitively) calls itself
// with the same key on one goroutine is a cycle: it returns the query's
// cycle-recovery value if one was set with [Query.SetCycleRecovery], and
// otherwise reports an internal compiler error listing the query stack.
// Calling a query without a provider is an internal compiler error naming
// the query.
package middle

import (
	"os"
	"sync"
	"sync/atomic"
	"unsafe"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
)

// Ctxt is a per-goroutine handle onto the shared compilation state.
type Ctxt struct {
	g     *global
	stack []frame
	// parent is the handle this one was forked from: a goroutine may wait
	// for the goroutines it forked, so single-flight waiting treats a
	// handle's ancestors as possibly blocked on it.
	parent *Ctxt
	// waitingOn is the single-flight computation this handle is blocked
	// on (guarded by global.waits.mu).
	waitingOn *flight
	// noRecord suspends dependency recording while fingerprints are read.
	noRecord int
}

// global is the state shared by all handles of one compilation.
type global struct {
	sess      *session.Session
	defs      definitions
	tables    []unsafe.Pointer // per query id: *denseTable[V] or *sparseTable[K, V], created on first store
	overrides []providerSlot   // per query id: per-compilation provider overrides
	stats     []queryStats     // per query id; nil unless statistics are on
	flights   []unsafe.Pointer // per query id: *flightTable[K] for single-flight queries, created on first miss
	statsOn   bool
	depsOn    bool // dependency recording (deps.go)
	waits     waitGraph
	cstores   crateStores
	stable    stableIndex
	depSets   [64]depShard // hash-consed dependency sets (deps.go)

	loadedOnce sync.Once
	loaded     []base.CrateNum // deps.go loadedCrates

	stableHasherOnce sync.Once
	stableHasher     *base.StableHasher // owner_fp.go
}

// New creates the query context for a compilation. Every query must have
// been declared (package initialization) before the first call.
func New(sess *session.Session) *Ctxt {
	qs := freezeRegistry()
	g := &global{
		sess:      sess,
		tables:    make([]unsafe.Pointer, len(qs)),
		overrides: make([]providerSlot, len(qs)),
		flights:   make([]unsafe.Pointer, len(qs)),
	}
	if sess != nil && sess.Graph != nil {
		g.cstores.stores = make([]atomic.Pointer[CrateStore], len(sess.Graph.Crates))
	}
	tcx := &Ctxt{g: g}
	if os.Getenv("GORUSTC_QUERY_STATS") == "1" {
		tcx.EnableQueryStats()
	}
	if os.Getenv("GORUSTC_DEPS") == "1" {
		tcx.EnableDeps()
	}
	g.defs.init()
	return tcx
}

// Fork returns a new handle onto the same compilation for use by another
// goroutine. The new handle has an empty query stack.
func (tcx *Ctxt) Fork() *Ctxt { return &Ctxt{g: tcx.g, parent: tcx} }

// Sess returns the session.
func (tcx *Ctxt) Sess() *session.Session { return tcx.g.sess }

// Crate returns the session description of crate c.
func (tcx *Ctxt) Crate(c base.CrateNum) *session.Crate {
	g := tcx.g.sess.Graph
	if g == nil || int(c) >= len(g.Crates) {
		base.Bugf("middle: crate %d not in the crate graph", c)
	}
	return g.Crates[c]
}

// CrateName returns the name of crate c as used in paths.
func (tcx *Ctxt) CrateName(c base.CrateNum) string { return tcx.Crate(c).Name }

// Edition returns the edition of crate c.
func (tcx *Ctxt) Edition(c base.CrateNum) base.Edition { return tcx.Crate(c).Edition }

// Crates returns the numbers of all crates in the graph, in topological
// order (dependencies first).
func (tcx *Ctxt) Crates() []base.CrateNum {
	g := tcx.g.sess.Graph
	if g == nil {
		return nil
	}
	out := make([]base.CrateNum, len(g.Crates))
	for i := range out {
		out[i] = base.CrateNum(i)
	}
	return out
}
