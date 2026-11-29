package traits

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Trait-system statistics (GORUSTC_TRAITS_STATS set at start-up): process-
// wide counters of obligations, fast paths, fulfillment passes and the
// global caches. Counting is off (one predictable branch per site)
// otherwise.

type fastPathKind uint8

const (
	fastSized fastPathKind = iota
	fastParamEnv
	fastTriviallyWf
	fastEvalCache
	fastBuiltinCopy
	numFastPaths
)

var fastPathNames = [numFastPaths]string{
	fastSized:       "Sized/MetaSized (trivial sizedness or param-env bound)",
	fastParamEnv:    "exact where-clause in the param env",
	fastTriviallyWf: "WF of a trivially well-formed type",
	fastEvalCache:   "global evaluation cache: definite success",
	fastBuiltinCopy: "builtin Copy/Clone/Sized-like on scalars",
}

type traitStats struct {
	fulfillmentContexts atomic.Int64
	// registered counts RegisterPredicateObligation calls (roots);
	// children counts nested obligations produced by processing.
	registered, children atomic.Int64
	// fast counts obligations decided before a forest node exists (at
	// registration or when produced as children).
	fast [numFastPaths]atomic.Int64
	// nodes counts forest nodes created; dedup counts registrations
	// answered by the forest's done/active caches.
	nodes, dedup atomic.Int64
	// processed counts ProcessObligation calls, stalledSkips the pending
	// nodes skipped because their inference variables did not change,
	// passes the iterations of the forest's outer loop.
	processed, stalledSkips, passes atomic.Int64
	selects, evaluations            atomic.Int64
	// tyVarStalls counts trait obligations stalled without selection
	// because their self type is an unresolved inference variable.
	tyVarStalls atomic.Int64
	// evalCacheShortcuts counts evaluations answered from the global
	// evaluation cache without a selection context.
	evalCacheShortcuts atomic.Int64
	// wfEvaluated counts well-formedness obligations without inference
	// variables decided by one evaluation recorded in the global cache.
	wfEvaluated atomic.Int64

	// slow counts trait obligations that reached selection, per trait.
	slowMu sync.Mutex
	slow   map[base.DefId]int64
	// slowSelf counts slow-path obligations by the kind of their self
	// type (after resolution).
	slowSelf map[string]int64
}

var tstats traitStats

func noteSlowTrait(tp ty.TraitPredicate) {
	k := tp.SelfTy().Kind().String()
	if tp.SelfTy().IsTyVar() {
		k = "TyVar"
	}
	tstats.slowMu.Lock()
	if tstats.slow == nil {
		tstats.slow = map[base.DefId]int64{}
		tstats.slowSelf = map[string]int64{}
	}
	tstats.slow[tp.Def()]++
	tstats.slowSelf[k]++
	tstats.slowMu.Unlock()
}

// WriteStats writes the trait-system statistics of the process and the
// global cache rates of tcx (nothing unless GORUSTC_TRAITS_STATS was set
// at start-up).
func WriteStats(tcx *middle.Ctxt, w io.Writer) {
	if !statsEnabled {
		return
	}
	s := &tstats
	reg, ch := s.registered.Load(), s.children.Load()
	var fast int64
	for i := range s.fast {
		fast += s.fast[i].Load()
	}
	all := reg + ch
	pct := func(a, b int64) float64 {
		if b == 0 {
			return 0
		}
		return 100 * float64(a) / float64(b)
	}
	fmt.Fprintf(w, "traits: %d fulfillment contexts, %d obligations (%d registered, %d nested)\n", s.fulfillmentContexts.Load(), all, reg, ch)
	fmt.Fprintf(w, "traits: decided by fast paths before a forest node: %d (%.1f%%)\n", fast, pct(fast, all))
	for i := range s.fast {
		if n := s.fast[i].Load(); n > 0 {
			fmt.Fprintf(w, "traits:   %-55s %9d (%.1f%%)\n", fastPathNames[i], n, pct(n, all))
		}
	}
	nodes, proc := s.nodes.Load(), s.processed.Load()
	fmt.Fprintf(w, "traits: WF obligations evaluated once and cached globally %d\n", s.wfEvaluated.Load())
	fmt.Fprintf(w, "traits: forest nodes %d, dedup %d, ProcessObligation calls %d (%.2f per node), stalled skips %d, outer passes %d\n",
		nodes, s.dedup.Load(), proc, float64(proc)/float64(max(nodes, 1)), s.stalledSkips.Load(), s.passes.Load())
	fmt.Fprintf(w, "traits: Select calls %d, root evaluations %d, stalled on an inference-variable self type without selection %d, evaluations answered from the global cache without a selection context %d\n", s.selects.Load(), s.evaluations.Load(), s.tyVarStalls.Load(), s.evalCacheShortcuts.Load())
	if tcx != nil {
		io.WriteString(w, strings.ReplaceAll("traits: "+CacheStats(tcx), "\n", "\ntraits: "))
		io.WriteString(w, "\n")
	}
	s.slowMu.Lock()
	var kinds []string
	for k := range s.slowSelf {
		kinds = append(kinds, k)
	}
	sort.Slice(kinds, func(i, j int) bool { return s.slowSelf[kinds[i]] > s.slowSelf[kinds[j]] })
	for _, k := range kinds {
		fmt.Fprintf(w, "traits:   slow path, self type %-20s %9d\n", k, s.slowSelf[k])
	}
	type kv struct {
		def base.DefId
		n   int64
	}
	var top []kv
	for d, n := range s.slow {
		top = append(top, kv{d, n})
	}
	s.slowMu.Unlock()
	sort.Slice(top, func(i, j int) bool { return top[i].n > top[j].n })
	for i, e := range top {
		if i == 15 {
			break
		}
		name := fmt.Sprint(e.def)
		if tcx != nil {
			name = tcx.DefPathStr(e.def)
		}
		fmt.Fprintf(w, "traits:   slow path %-50s %9d\n", name, e.n)
	}
}
