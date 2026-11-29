package traits

import (
	"fmt"
	"os"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Global selection and evaluation caches (rustc tcx.caches.selection_cache
// and evaluation_cache): keyed by the typing env and a freshened trait
// predicate without inference variables, shared by every goroutine of one
// compilation.

type globalCacheKey struct {
	env  ty.TypingEnv
	pred *ty.Predicate
}

const cacheShards = 64

type shardedMap[V any] struct {
	shards [cacheShards]struct {
		mu sync.RWMutex
		m  map[globalCacheKey]V
	}
}

func shardOf(k globalCacheKey) int {
	h := uint64(k.pred.ID())*0x9e3779b97f4a7c15 ^ uint64(k.env.ParamEnv.CallerBounds.ID())<<17 ^ uint64(k.env.Mode.Kind)
	return int(h>>58) % cacheShards
}

func (s *shardedMap[V]) get(k globalCacheKey) (V, bool) {
	sh := &s.shards[shardOf(k)]
	sh.mu.RLock()
	v, ok := sh.m[k]
	sh.mu.RUnlock()
	return v, ok
}

func (s *shardedMap[V]) insert(k globalCacheKey, v V) {
	sh := &s.shards[shardOf(k)]
	sh.mu.Lock()
	if sh.m == nil {
		sh.m = make(map[globalCacheKey]V)
	}
	if _, ok := sh.m[k]; !ok {
		sh.m[k] = v
	}
	sh.mu.Unlock()
}

// globalCaches are the per-compilation trait caches.
type globalCaches struct {
	selection  shardedMap[selectionResult]
	evaluation shardedMap[EvaluationResult]
	// Statistics (GORUSTC_TRAITS_STATS): lookups, hits, and misses that a
	// key without the crate view would have answered (viewless holds the
	// keys inserted so far with their view erased).
	selStats, evalStats cacheStats
	viewless            shardedMap[struct{}]
}

// statsEnabled turns on global cache statistics (read once at start-up).
var statsEnabled = os.Getenv("GORUSTC_TRAITS_STATS") != ""

type cacheStats struct{ lookups, hits, viewlessHits, crossView atomic.Int64 }

func (c *globalCaches) noteLookup(st *cacheStats, k globalCacheKey, hit bool) {
	st.lookups.Add(1)
	if hit {
		st.hits.Add(1)
		return
	}
	k.env.Mode.View = ty.WholeProgram
	if _, ok := c.viewless.get(k); ok {
		st.viewlessHits.Add(1)
	}
}

func (c *globalCaches) noteInsert(k globalCacheKey) {
	k.env.Mode.View = ty.WholeProgram
	c.viewless.insert(k, struct{}{})
}

// CacheStats reports the global selection and evaluation cache hit rates
// of the compilation, and the rates a cache key without the crate view
// would reach (it would share failures and ambiguity across views, which
// is wrong; the difference is the cost of the view in the key). Counting
// requires GORUSTC_TRAITS_STATS to be set at start-up.
func CacheStats(tcx *middle.Ctxt) string {
	if !statsEnabled {
		return "trait cache statistics are disabled (set GORUSTC_TRAITS_STATS)"
	}
	c := cachesOf(tcx)
	line := func(name string, st *cacheStats) string {
		n, h, v := st.lookups.Load(), st.hits.Load(), st.viewlessHits.Load()
		pct := func(x int64) float64 {
			if n == 0 {
				return 0
			}
			return 100 * float64(x) / float64(n)
		}
		return fmt.Sprintf("%s: %d lookups, %d hits (%.1f%%; %d of them whole-program successes reused in a crate view), without view key %d hits (%.1f%%)\n", name, n, h, pct(h), st.crossView.Load(), h+v, pct(h+v))
	}
	return line("selection cache", &c.selStats) + line("evaluation cache", &c.evalStats)
}

func provideGlobalCaches(*middle.Ctxt, struct{}) any { return new(globalCaches) }

func cachesOf(tcx *middle.Ctxt) *globalCaches {
	return middle.TraitSystemCachesQuery.Get(tcx, struct{}{}).(*globalCaches)
}
