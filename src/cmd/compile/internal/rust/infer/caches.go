package infer

import (
	"maps"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Cache is a map owned by one inference context (rustc's per-infcx
// selection and evaluation caches). The zero value is an empty cache. A
// forked context shares its parent's cache copy-on-write.
type Cache[K comparable, V any] struct {
	m      map[K]V
	shared bool
}

// Get returns the value cached for k.
func (c *Cache[K, V]) Get(k K) (V, bool) {
	v, ok := c.m[k]
	return v, ok
}

// Insert caches v for k.
func (c *Cache[K, V]) Insert(k K, v V) {
	c.own()
	if c.m == nil {
		c.m = make(map[K]V)
	}
	c.m[k] = v
}

// Clear empties the cache.
func (c *Cache[K, V]) Clear() {
	if c.shared {
		c.m, c.shared = nil, false
		return
	}
	clear(c.m)
}

// Len returns the number of entries.
func (c *Cache[K, V]) Len() int { return len(c.m) }

func (c *Cache[K, V]) own() {
	if c.shared {
		c.m = maps.Clone(c.m)
		c.shared = false
	}
}

func (c *Cache[K, V]) shareFrom(src *Cache[K, V]) {
	c.m = src.m
	c.shared, src.shared = true, true
}

// reset empties the cache for reuse by a pooled context.
func (c *Cache[K, V]) reset(keep func(int) bool) {
	if c.shared || !keep(len(c.m)) {
		c.m = nil
	} else {
		clear(c.m)
	}
	c.shared = false
}

// SelectionCacheKey keys the per-context selection and evaluation caches:
// a param env and a predicate freshened with [TypeFreshener].
type SelectionCacheKey struct {
	ParamEnv  ty.ParamEnv
	Predicate *ty.Predicate
}

// ProjectionCacheKey keys the projection cache (rustc ProjectionCacheKey).
type ProjectionCacheKey struct {
	Term     ty.AliasTerm
	ParamEnv ty.ParamEnv
}

// ProjectionCacheEntryKind is the state of a projection cache entry.
type ProjectionCacheEntryKind uint8

const (
	// ProjectionInProgress: normalization of the key has started.
	ProjectionInProgress ProjectionCacheEntryKind = iota
	// ProjectionAmbiguous: normalization was ambiguous.
	ProjectionAmbiguous
	// ProjectionRecur: the key was needed while normalizing itself.
	ProjectionRecur
	// ProjectionError: normalization failed.
	ProjectionError
	// ProjectionNormalizedTerm: normalized to Term.
	ProjectionNormalizedTerm
)

// ProjectionCacheEntry is a projection cache entry (rustc
// ProjectionCacheEntry).
type ProjectionCacheEntry struct {
	Kind ProjectionCacheEntryKind
	// Term is the result of ProjectionNormalizedTerm.
	Term NormalizedTerm
	// Complete is the evaluation result of Term's obligations, valid if
	// HasComplete.
	Complete    middle.EvaluationResult
	HasComplete bool
}

type projUndo struct {
	key     ProjectionCacheKey
	old     ProjectionCacheEntry
	existed bool
}

type projectionCacheStorage struct {
	m      map[ProjectionCacheKey]ProjectionCacheEntry
	log    []projUndo
	shared bool // m is shared with a fork (copy on write)
}

func (s *projectionCacheStorage) own() {
	if s.shared {
		s.m = maps.Clone(s.m)
		s.shared = false
	}
}

func (s *projectionCacheStorage) shareFrom(src *projectionCacheStorage) {
	s.m, s.log = src.m, nil
	s.shared, src.shared = true, true
}

func (s *projectionCacheStorage) reset(keep func(int) bool) {
	if s.shared || !keep(len(s.m)) {
		s.m = nil
	} else {
		clear(s.m)
	}
	clear(s.log)
	s.log = s.log[:0]
	s.shared = false
}

func (s *projectionCacheStorage) rollbackTo(n int) {
	for i := len(s.log) - 1; i >= n; i-- {
		u := s.log[i]
		if u.existed {
			s.m[u.key] = u.old
		} else {
			delete(s.m, u.key)
		}
	}
	clear(s.log[n:])
	s.log = s.log[:n]
}

// ProjectionCache is the snapshotted projection cache of an inference
// context (rustc ProjectionCache). Entries may mention the context's
// variables; they are rolled back with snapshots.
type ProjectionCache struct{ infcx *InferCtxt }

// ProjectionCache returns the context's projection cache.
func (infcx *InferCtxt) ProjectionCache() ProjectionCache { return ProjectionCache{infcx} }

// insert stores e for k and reports whether k was new.
func (c ProjectionCache) insert(k ProjectionCacheKey, e ProjectionCacheEntry) bool {
	if c.infcx.dead != nil {
		c.infcx.dead.check()
	}
	s := &c.infcx.projCache
	s.own()
	if s.m == nil {
		s.m = make(map[ProjectionCacheKey]ProjectionCacheEntry)
	}
	old, existed := s.m[k]
	if c.infcx.openSnapshots > 0 {
		s.log = append(s.log, projUndo{key: k, old: old, existed: existed})
	}
	s.m[k] = e
	return !existed
}

// Get returns the entry for k.
func (c ProjectionCache) Get(k ProjectionCacheKey) (ProjectionCacheEntry, bool) {
	if c.infcx.dead != nil {
		c.infcx.dead.check()
	}
	e, ok := c.infcx.projCache.m[k]
	return e, ok
}

// Clear empties the cache; it must not be called inside a snapshot.
func (c ProjectionCache) Clear() {
	if c.infcx.openSnapshots > 0 {
		base.Bugf("infer: clearing the projection cache inside a snapshot")
	}
	s := &c.infcx.projCache
	if s.shared {
		s.m, s.shared = nil, false
		return
	}
	clear(s.m)
}

// TryStart starts normalizing k: if k already has an entry it is returned
// with ok=false (a cache hit); otherwise k is marked in progress (rustc
// try_start).
func (c ProjectionCache) TryStart(k ProjectionCacheKey) (ProjectionCacheEntry, bool) {
	if e, ok := c.Get(k); ok {
		return e, false
	}
	c.insert(k, ProjectionCacheEntry{Kind: ProjectionInProgress})
	return ProjectionCacheEntry{}, true
}

// InsertTerm records that k normalized to v, unless k is marked as
// recursive (rustc insert_term).
func (c ProjectionCache) InsertTerm(k ProjectionCacheKey, v NormalizedTerm) {
	if e, ok := c.Get(k); ok && e.Kind == ProjectionRecur {
		return
	}
	if c.insert(k, ProjectionCacheEntry{Kind: ProjectionNormalizedTerm, Term: v}) {
		base.Bugf("infer: never started projecting %v", k.Term)
	}
}

// Complete records the evaluation result of k's obligations, dropping them
// if they must apply (rustc complete).
func (c ProjectionCache) Complete(k ProjectionCacheKey, r middle.EvaluationResult) {
	e, ok := c.Get(k)
	if !ok || e.Kind != ProjectionNormalizedTerm {
		return
	}
	t := e.Term
	if r.MustApplyModuloRegions() {
		t.Obligations = nil
	}
	c.insert(k, ProjectionCacheEntry{Kind: ProjectionNormalizedTerm, Term: t, Complete: r, HasComplete: true})
}

// IsComplete returns the recorded evaluation result of k (rustc
// is_complete).
func (c ProjectionCache) IsComplete(k ProjectionCacheKey) (middle.EvaluationResult, bool) {
	e, ok := c.Get(k)
	if !ok || e.Kind != ProjectionNormalizedTerm || !e.HasComplete {
		return 0, false
	}
	return e.Complete, true
}

func (c ProjectionCache) mark(k ProjectionCacheKey, kind ProjectionCacheEntryKind) {
	if c.insert(k, ProjectionCacheEntry{Kind: kind}) {
		base.Bugf("infer: never started projecting %v", k.Term)
	}
}

// Ambiguous records that normalizing k was ambiguous (rustc ambiguous).
func (c ProjectionCache) Ambiguous(k ProjectionCacheKey) { c.mark(k, ProjectionAmbiguous) }

// Recur records that k was required while normalizing k (rustc recur).
func (c ProjectionCache) Recur(k ProjectionCacheKey) { c.mark(k, ProjectionRecur) }

// Error records that normalizing k failed (rustc error).
func (c ProjectionCache) Error(k ProjectionCacheKey) { c.mark(k, ProjectionError) }
