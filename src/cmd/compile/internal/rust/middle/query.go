package middle

import (
	"fmt"
	"hash/maphash"
	"io"
	"math/bits"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"text/tabwriter"
	"time"
	"unsafe"

	"cmd/compile/internal/rust/base"
)

// queryInfo is the type-independent part of a query.
type queryInfo struct {
	name string
	id   int
}

// registry lists the declared queries. Its backing array is static so that
// declaring queries at package initialization allocates nothing; names are
// checked for uniqueness by TestQueryNamesUnique, not at start-up.
var registry struct {
	mu      sync.Mutex
	buf     [1024]*queryInfo
	queries []*queryInfo
	frozen  bool
}

func register(q *queryInfo) {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if registry.frozen {
		base.Bugf("middle: query %s declared after the first middle.New; declare queries as package-level variables", q.name)
	}
	if registry.queries == nil {
		registry.queries = registry.buf[:0]
	}
	q.id = len(registry.queries)
	registry.queries = append(registry.queries, q)
}

func freezeRegistry() []*queryInfo {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	registry.frozen = true
	return registry.queries
}

// Provider computes the value of a query for a key.
type Provider[K comparable, V any] func(tcx *Ctxt, key K) V

// providerSlot holds the per-compilation provider overrides of one query:
// p for local (root-crate or whole-program) keys, ext for keys of upstream
// crates.
type providerSlot struct{ p, ext atomic.Pointer[any] }

// Query is a memoized, typed query. Declare queries as package-level
// variables with [NewQuery].
type Query[K comparable, V any] struct {
	info     queryInfo
	layout   tableLayout
	single   bool
	hash     func(K) uint64 // NewHashedQuery
	provider atomic.Pointer[Provider[K, V]]
	extern   atomic.Pointer[Provider[K, V]]
	recovery atomic.Pointer[Provider[K, V]]
	// keyCrate returns the crate a key belongs to (see KeyCrate); nil for
	// whole-program queries, which never use an extern provider.
	keyCrate func(key any) (base.CrateNum, bool)
}

// CrateKey is implemented by query key types that belong to one crate (for
// example a struct whose first field is a DefId). Such queries dispatch to
// the extern provider for keys of upstream crates (see
// [Query.ProvideExtern]).
type CrateKey interface {
	KeyCrate() base.CrateNum
}

// NewQuery declares a query named name (rustc's query name, used in cycle
// reports and statistics). It must be called during package initialization.
func NewQuery[K comparable, V any](name string) *Query[K, V] {
	q := &Query[K, V]{info: queryInfo{name: name}}
	var k K
	switch any(k).(type) {
	case base.DefId:
		q.keyCrate = func(k any) (base.CrateNum, bool) { return k.(base.DefId).Krate, true }
	case base.CrateNum:
		q.keyCrate = func(k any) (base.CrateNum, bool) { return k.(base.CrateNum), true }
	case CrateKey:
		q.keyCrate = func(k any) (base.CrateNum, bool) { return k.(CrateKey).KeyCrate(), true }
	}
	switch any(k).(type) {
	case base.DefId:
		q.layout = denseDefTable
	case base.CrateNum:
		q.layout = denseCrateTable
	}
	register(&q.info)
	return q
}

// NewHashedQuery declares a query whose structural key is hashed by hash
// instead of by its memory representation. hash should combine the
// interner ids of the key's interned parts (ty.Ty.ID, list ids,
// ty.TypingEnv.Hash) with ty.HashMix; it need not be well distributed (the
// table mixes it), only cheap and consistent with ==. Use it for keys
// holding several interned pointers or padding, where the generic hasher
// dominates the cost of a cache hit.
func NewHashedQuery[K comparable, V any](name string, hash func(K) uint64) *Query[K, V] {
	q := NewQuery[K, V](name)
	if q.layout != sparseTableLayout {
		base.Bugf("middle: NewHashedQuery(%s): DefId and CrateNum keys use dense tables", name)
	}
	q.hash = hash
	return q
}

// tableLayout selects a query's memo table.
type tableLayout uint8

const (
	// sparseTableLayout: a hash table, for structural keys.
	sparseTableLayout tableLayout = iota
	// denseDefTable: per crate, an array indexed by DefIndex.
	denseDefTable
	// denseCrateTable: an array indexed by CrateNum (stored at
	// DefId{Krate: c, Index: 0} of a dense table).
	denseCrateTable
)

// denseKey returns the dense table slot of a DefId or CrateNum key.
func (q *Query[K, V]) denseKey(key *K) base.DefId {
	if q.layout == denseDefTable {
		return *(*base.DefId)(unsafe.Pointer(key))
	}
	return base.DefId{Krate: *(*base.CrateNum)(unsafe.Pointer(key))}
}

// Name returns the query's name.
func (q *Query[K, V]) Name() string { return q.info.name }

// SingleFlight makes concurrent callers that miss on the same key wait for
// the first caller's computation instead of computing the value again
// (rustc's parallel query system). Use it for expensive queries; cheap
// ones are better recomputed. It must be called during package
// initialization, before the first middle.New; it returns q so that
// declarations can chain it:
//
//	var FooQuery = NewQuery[K, V]("foo").SingleFlight()
func (q *Query[K, V]) SingleFlight() *Query[K, V] {
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if registry.frozen {
		base.Bugf("middle: SingleFlight(%s) after the first middle.New", q.info.name)
	}
	q.single = true
	return q
}

// Provide sets the provider used by every compilation (stages call this at
// startup). It may be called at any time; the latest provider wins.
func (q *Query[K, V]) Provide(p Provider[K, V]) { q.provider.Store(&p) }

// ProvideFor overrides the provider for the compilation of tcx only (tests,
// or providers that depend on per-compilation setup). It must happen before
// the query is first used in that compilation.
func (q *Query[K, V]) ProvideFor(tcx *Ctxt, p Provider[K, V]) {
	var a any = p
	tcx.g.overrides[q.info.id].p.Store(&a)
}

// ProvideExtern sets the provider used, in every compilation, for keys
// belonging to a crate other than the root crate (upstream crates served
// from metadata). Keys belong to a crate when the key type is base.DefId
// (def.Krate), base.CrateNum, or implements [CrateKey]; queries with other
// key types are whole-program and always use the local provider. When no
// extern provider is registered, upstream keys use the local provider.
func (q *Query[K, V]) ProvideExtern(p Provider[K, V]) {
	if q.keyCrate == nil {
		base.Bugf("middle: ProvideExtern(%s): the query's key has no crate", q.info.name)
	}
	q.extern.Store(&p)
}

// ProvideExternFor is [Query.ProvideExtern] for the compilation of tcx
// only.
func (q *Query[K, V]) ProvideExternFor(tcx *Ctxt, p Provider[K, V]) {
	if q.keyCrate == nil {
		base.Bugf("middle: ProvideExternFor(%s): the query's key has no crate", q.info.name)
	}
	var a any = p
	tcx.g.overrides[q.info.id].ext.Store(&a)
}

// ExternProviderFor returns the provider currently used for upstream keys
// in the compilation of tcx: the per-compilation extern provider, else the
// global extern provider, else the local provider (nil if none). Callers
// chain providers with it ("serve these crates, delegate the rest").
func (q *Query[K, V]) ExternProviderFor(tcx *Ctxt) Provider[K, V] {
	if a := tcx.g.overrides[q.info.id].ext.Load(); a != nil {
		return (*a).(Provider[K, V])
	}
	if p := q.extern.Load(); p != nil {
		return *p
	}
	return q.getProvider(tcx)
}

// keyCrateOf returns the crate of key; false for whole-program queries.
func (q *Query[K, V]) keyCrateOf(key K) (base.CrateNum, bool) {
	if q.keyCrate == nil {
		return 0, false
	}
	return q.keyCrate(any(key))
}

// hasExtern reports whether an extern provider is registered for q in
// tcx's compilation.
func (q *Query[K, V]) hasExtern(tcx *Ctxt) bool {
	return tcx.g.overrides[q.info.id].ext.Load() != nil || q.extern.Load() != nil
}

// IsPerCrate reports whether the query's keys belong to crates, so that it
// can have an extern provider.
func (q *Query[K, V]) IsPerCrate() bool { return q.keyCrate != nil }

// providerFor returns the provider for key: the extern provider for a key
// of an upstream crate when one is registered, the local provider
// otherwise.
func (q *Query[K, V]) providerFor(tcx *Ctxt, key any) Provider[K, V] {
	if q.keyCrate != nil {
		if c, ok := q.keyCrate(key); ok && c != tcx.LocalCrate() {
			if a := tcx.g.overrides[q.info.id].ext.Load(); a != nil {
				return (*a).(Provider[K, V])
			}
			if p := q.extern.Load(); p != nil {
				return *p
			}
		}
	}
	return q.getProvider(tcx)
}

// SetCycleRecovery sets the value returned (and not memoized) when the
// query is part of a cycle, instead of reporting an internal compiler
// error (rustc's cycle_delay_bug / handle_cycle_error recovery).
func (q *Query[K, V]) SetCycleRecovery(r Provider[K, V]) { q.recovery.Store(&r) }

func (q *Query[K, V]) getProvider(tcx *Ctxt) Provider[K, V] {
	if a := tcx.g.overrides[q.info.id].p.Load(); a != nil {
		return (*a).(Provider[K, V])
	}
	if p := q.provider.Load(); p != nil {
		return *p
	}
	return nil
}

type entry[V any] struct {
	v V
	// deps are the inputs the computation read (dependency recording).
	deps DepSet
}

type memo[K comparable, V any] interface {
	load(k K) *entry[V]
	store(k K, e *entry[V]) *entry[V]
	remove(k K)
}

// table returns the memo table of q in tcx's compilation, creating it on
// first use (tables are allocated lazily: a compilation pays only for the
// queries it uses).
func (q *Query[K, V]) table(tcx *Ctxt) memo[K, V] {
	slot := &tcx.g.tables[q.info.id]
	p := atomic.LoadPointer(slot)
	if p == nil {
		var n unsafe.Pointer
		if q.layout != sparseTableLayout {
			n = unsafe.Pointer(new(denseTable[V]))
		} else {
			n = unsafe.Pointer(newSparseTable[K, V](q.hash))
		}
		if !atomic.CompareAndSwapPointer(slot, nil, n) {
			n = atomic.LoadPointer(slot)
		}
		p = n
	}
	if q.layout != sparseTableLayout {
		return denseMemo[K, V]{(*denseTable[V])(p), q}
	}
	return (*sparseTable[K, V])(p)
}

// Get returns the value of the query for key, computing it with the
// provider on a miss.
func (q *Query[K, V]) Get(tcx *Ctxt, key K) V {
	g := tcx.g
	if e := q.lookup(tcx, &key); e != nil {
		if g.statsOn {
			g.stats[q.info.id].hits.Add(1)
		}
		if g.depsOn {
			tcx.addDeps(e.deps)
		}
		return e.v
	}

	boxed := any(key)
	for i := len(tcx.stack) - 1; i >= 0; i-- {
		if f := &tcx.stack[i]; f.q == &q.info && f.key == boxed {
			if r := q.recovery.Load(); r != nil {
				return (*r)(tcx, key)
			}
			base.Bugf("%s", tcx.cycleReport(i, &q.info, boxed))
		}
	}
	p := q.providerFor(tcx, boxed)
	if p == nil {
		base.Bugf("middle: query %s(%v) has no provider", q.info.name, key)
	}
	if q.single {
		return q.getSingle(tcx, p, key, boxed)
	}
	return q.computeAndStore(tcx, p, key, boxed)
}

// lookup returns the memoized entry of key, or nil (the hit path: no
// allocation, no locks).
func (q *Query[K, V]) lookup(tcx *Ctxt, key *K) *entry[V] {
	p := atomic.LoadPointer(&tcx.g.tables[q.info.id])
	if p == nil {
		return nil
	}
	if q.layout != sparseTableLayout {
		return (*denseTable[V])(p).load(q.denseKey(key))
	}
	return (*sparseTable[K, V])(p).loadp(key)
}

// computeAndStore runs the provider for key and memoizes the result; the
// first stored value wins.
func (q *Query[K, V]) computeAndStore(tcx *Ctxt, p Provider[K, V], key K, boxed any) V {
	v, deps := q.computeDeps(tcx, p, key, boxed)
	return q.table(tcx).store(key, &entry[V]{v: v, deps: deps}).v
}

// compute runs the provider with the query pushed on tcx's stack (see
// computeDeps) and returns its value.
func (q *Query[K, V]) compute(tcx *Ctxt, p Provider[K, V], key K, boxed any) V {
	v, _ := q.computeDeps(tcx, p, key, boxed)
	return v
}

// computeDeps runs the provider with the query pushed on tcx's stack,
// keeping the statistics when they are enabled. When dependency recording
// is on it also returns the inputs the computation read, which are added
// to the caller's frame as well.
func (q *Query[K, V]) computeDeps(tcx *Ctxt, p Provider[K, V], key K, boxed any) (v V, deps DepSet) {
	g := tcx.g
	n := len(tcx.stack)
	tcx.stack = append(tcx.stack, frame{q: &q.info, key: boxed})
	if !g.statsOn && !g.depsOn {
		defer func() {
			tcx.stack[n] = frame{}
			tcx.stack = tcx.stack[:n]
		}()
		return p(tcx, key), DepSet{}
	}
	var start time.Time
	if g.statsOn {
		start = time.Now()
	}
	finished := false
	defer func() {
		if finished && g.depsOn {
			deps = tcx.finishFrame(n)
		}
		var el int64
		if g.statsOn {
			el = int64(time.Since(start))
			s := &g.stats[q.info.id]
			s.misses.Add(1)
			s.nanos.Add(el)
			s.selfNanos.Add(el - tcx.stack[n].childNanos)
		}
		tcx.stack[n] = frame{}
		tcx.stack = tcx.stack[:n]
		if n > 0 {
			tcx.stack[n-1].childNanos += el
			if finished {
				tcx.addDeps(deps)
			}
		}
	}()
	v = p(tcx, key)
	finished = true
	return v, deps
}

// Peek returns the memoized value for key without computing it.
func (q *Query[K, V]) Peek(tcx *Ctxt, key K) (V, bool) {
	if e := q.table(tcx).load(key); e != nil {
		if tcx.g.depsOn {
			tcx.addDeps(e.deps)
		}
		return e.v, true
	}
	var zero V
	return zero, false
}

// Forget drops the memoized value for key, if any, so that its memory can
// be released: a later Get recomputes it with the provider. Readers that
// already obtained the old value keep it. Use it only for values that are
// recomputable and no longer needed (codegen releasing MIR after the code
// of its last instance exists); a query whose provider has side effects
// (stealing) must not be forgotten and recomputed.
func (q *Query[K, V]) Forget(tcx *Ctxt, key K) {
	if atomic.LoadPointer(&tcx.g.tables[q.info.id]) == nil {
		return
	}
	q.table(tcx).remove(key)
}

// Feed stores v as the value for key unless a value is already memoized,
// and returns the memoized value (rustc "feedable" queries: a stage that
// computes a value as a by-product records it).
//
// With dependency recording on, the fed value carries the inputs the
// feeding computation has read so far (a superset of what produced it).
func (q *Query[K, V]) Feed(tcx *Ctxt, key K, v V) V {
	var deps DepSet
	if tcx.g.depsOn {
		deps = tcx.snapshotDeps()
	}
	e := q.table(tcx).store(key, &entry[V]{v: v, deps: deps})
	if tcx.g.depsOn {
		tcx.addDeps(e.deps)
	}
	return e.v
}

type frame struct {
	// q is nil for a Recording scope.
	q   *queryInfo
	key any
	// deps collects the inputs read by the computation (dependency
	// recording only).
	deps depBuilder
	// childNanos is the time spent in nested queries and waits (statistics
	// only).
	childNanos int64
}

func (f *frame) name() string {
	if f.q == nil {
		return "<recording>"
	}
	return f.q.name
}

func (tcx *Ctxt) cycleReport(start int, q *queryInfo, key any) string {
	var b strings.Builder
	b.WriteString("query cycle detected:\n    ")
	for _, f := range tcx.stack[start:] {
		fmt.Fprintf(&b, "%s(%v)\n  -> ", f.name(), f.key)
	}
	fmt.Fprintf(&b, "%s(%v)", q.name, key)
	return b.String()
}

// QueryStack returns the active queries of this handle, outermost first,
// formatted as "name(key)".
func (tcx *Ctxt) QueryStack() []string {
	out := make([]string, len(tcx.stack))
	for i, f := range tcx.stack {
		out[i] = fmt.Sprintf("%s(%v)", f.name(), f.key)
	}
	return out
}

// ---- dense tables (DefId keys) ----

// Per-crate storage is split into geometrically growing chunks: chunk k
// holds 64<<k entries, so a crate with n definitions uses O(n) memory and
// existing entries never move.
const (
	chunkBase  = 64
	chunkShift = 6
	maxChunks  = 27
)

func chunkOf(i uint32) (k int, off uint32) {
	j := i>>chunkShift + 1
	k = bits.Len32(j) - 1
	off = i - chunkBase*((1<<k)-1)
	return
}

type denseCrate[V any] struct {
	mu     sync.Mutex
	chunks [maxChunks]atomic.Pointer[[]atomic.Pointer[entry[V]]]
}

type denseTable[V any] struct {
	mu     sync.Mutex
	crates atomic.Pointer[[]*denseCrate[V]]
}

func (t *denseTable[V]) slot(d base.DefId, create bool) *atomic.Pointer[entry[V]] {
	var c *denseCrate[V]
	if cs := t.crates.Load(); cs != nil && int(d.Krate) < len(*cs) {
		c = (*cs)[d.Krate]
	}
	if c == nil {
		if !create {
			return nil
		}
		c = t.crate(d.Krate)
	}
	k, off := chunkOf(uint32(d.Index))
	ch := c.chunks[k].Load()
	if ch == nil {
		if !create {
			return nil
		}
		c.mu.Lock()
		if ch = c.chunks[k].Load(); ch == nil {
			s := make([]atomic.Pointer[entry[V]], chunkBase<<k)
			ch = &s
			c.chunks[k].Store(ch)
		}
		c.mu.Unlock()
	}
	return &(*ch)[off]
}

func (t *denseTable[V]) crate(n base.CrateNum) *denseCrate[V] {
	t.mu.Lock()
	defer t.mu.Unlock()
	var cs []*denseCrate[V]
	if p := t.crates.Load(); p != nil {
		cs = *p
	}
	if int(n) < len(cs) && cs[n] != nil {
		return cs[n]
	}
	ncs := make([]*denseCrate[V], max(len(cs), int(n)+1))
	copy(ncs, cs)
	ncs[n] = new(denseCrate[V])
	t.crates.Store(&ncs)
	return ncs[n]
}

func (t *denseTable[V]) load(d base.DefId) *entry[V] {
	if !d.IsValid() {
		base.Bugf("middle: query with invalid DefId")
	}
	s := t.slot(d, false)
	if s == nil {
		return nil
	}
	return s.Load()
}

func (t *denseTable[V]) store(d base.DefId, e *entry[V]) *entry[V] {
	if !d.IsValid() {
		base.Bugf("middle: query with invalid DefId")
	}
	s := t.slot(d, true)
	if s.CompareAndSwap(nil, e) {
		return e
	}
	return s.Load()
}

type denseMemo[K comparable, V any] struct {
	t *denseTable[V]
	q *Query[K, V]
}

func (m denseMemo[K, V]) load(k K) *entry[V] { return m.t.load(m.q.denseKey(&k)) }

func (m denseMemo[K, V]) store(k K, e *entry[V]) *entry[V] {
	return m.t.store(m.q.denseKey(&k), e)
}

func (m denseMemo[K, V]) remove(k K) {
	d := m.q.denseKey(&k)
	if !d.IsValid() {
		base.Bugf("middle: query with invalid DefId")
	}
	if s := m.t.slot(d, false); s != nil {
		s.Store(nil)
	}
}

// ---- sparse tables (other keys) ----

// sparseTable is a sharded hash table with lock-free reads: each shard is
// an array of buckets of immutable chain nodes, replaced atomically when it
// grows; writers serialize on the shard mutex.
type sparseTable[K comparable, V any] struct {
	seed maphash.Seed
	hash func(K) uint64
	// words is the key size in 8-byte words for plain-memory keys hashed
	// by memHash, 0 otherwise.
	words  int
	shards [sparseShards]sparseShard[K, V]
}

// The shard is chosen by the hash's high bits and the bucket inside the
// shard by its low bits, so every bucket of a shard is used.
const (
	sparseShardBits = 6
	sparseShards    = 1 << sparseShardBits
)

type sparseNode[K comparable, V any] struct {
	h    uint64
	k    K
	e    *entry[V]
	next *sparseNode[K, V]
}

type sparseShard[K comparable, V any] struct {
	mu      sync.Mutex
	buckets atomic.Pointer[[]atomic.Pointer[sparseNode[K, V]]]
	count   int
	_       [40]byte
}

func newSparseTable[K comparable, V any](hash func(K) uint64) *sparseTable[K, V] {
	t := &sparseTable[K, V]{hash: hash}
	if hash == nil {
		if t.words = memWords[K](); t.words == 0 {
			t.seed = maphash.MakeSeed()
		}
	}
	return t
}

// hashOf hashes k with the table's custom hash (mixed so that both the
// shard bits and the bucket bits are well distributed) or the generic
// hasher.
func (t *sparseTable[K, V]) hashOf(k *K) uint64 {
	if t.words != 0 || t.hash != nil {
		var h uint64
		if t.words != 0 {
			h = memHash(unsafe.Pointer(k), t.words)
		} else {
			h = t.hash(*k)
		}
		h ^= h >> 33
		h *= 0xff51afd7ed558ccd
		h ^= h >> 33
		h *= 0xc4ceb9fe1a85ec53
		return h ^ h>>33
	}
	return maphash.Comparable(t.seed, *k)
}

func (s *sparseShard[K, V]) find(h uint64, k *K) *entry[V] {
	b := s.buckets.Load()
	if b == nil {
		return nil
	}
	bs := *b
	for n := bs[h&uint64(len(bs)-1)].Load(); n != nil; n = n.next {
		if n.h == h && n.k == *k {
			return n.e
		}
	}
	return nil
}

func (t *sparseTable[K, V]) load(k K) *entry[V] { return t.loadp(&k) }

// loadp is load with the key passed by reference (no copies of large
// keys on the hit path).
func (t *sparseTable[K, V]) loadp(k *K) *entry[V] {
	h := t.hashOf(k)
	return t.shards[h>>(64-sparseShardBits)].find(h, k)
}

func (t *sparseTable[K, V]) store(k K, e *entry[V]) *entry[V] {
	h := t.hashOf(&k)
	s := &t.shards[h>>(64-sparseShardBits)]
	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.find(h, &k); old != nil {
		return old
	}
	b := s.buckets.Load()
	if b == nil || s.count >= len(*b) {
		n := 8
		var old []atomic.Pointer[sparseNode[K, V]]
		if b != nil {
			old = *b
			n = 2 * len(old)
		}
		nb := make([]atomic.Pointer[sparseNode[K, V]], n)
		for i := range old {
			for c := old[i].Load(); c != nil; c = c.next {
				slot := &nb[c.h&uint64(n-1)]
				slot.Store(&sparseNode[K, V]{h: c.h, k: c.k, e: c.e, next: slot.Load()})
			}
		}
		s.buckets.Store(&nb)
		b = &nb
	}
	bs := *b
	slot := &bs[h&uint64(len(bs)-1)]
	slot.Store(&sparseNode[K, V]{h: h, k: k, e: e, next: slot.Load()})
	s.count++
	return e
}

// remove drops k's node by republishing its bucket's chain without it;
// readers holding the old chain are unaffected.
func (t *sparseTable[K, V]) remove(k K) {
	h := t.hashOf(&k)
	s := &t.shards[h>>(64-sparseShardBits)]
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.buckets.Load()
	if b == nil {
		return
	}
	slot := &(*b)[h&uint64(len(*b)-1)]
	var prefix []*sparseNode[K, V]
	for n := slot.Load(); n != nil; n = n.next {
		if n.h == h && n.k == k {
			rest := n.next
			for i := len(prefix) - 1; i >= 0; i-- {
				c := prefix[i]
				rest = &sparseNode[K, V]{h: c.h, k: c.k, e: c.e, next: rest}
			}
			slot.Store(rest)
			s.count--
			return
		}
		prefix = append(prefix, n)
	}
}

// ---- statistics ----

type queryStats struct {
	hits, misses atomic.Int64
	nanos        atomic.Int64 // provider time, nested queries included
	selfNanos    atomic.Int64 // provider time minus nested queries and waits
	waits        atomic.Int64 // single-flight callers that waited
	waitNanos    atomic.Int64
}

// EnableQueryStats turns on per-query hit/miss/time counters for this
// compilation. Call it before running queries. middle.New enables them when
// the environment has GORUSTC_QUERY_STATS=1.
func (tcx *Ctxt) EnableQueryStats() {
	if tcx.g.stats == nil {
		tcx.g.stats = make([]queryStats, len(tcx.g.tables))
	}
	tcx.g.statsOn = true
}

// QueryStatsEnabled reports whether statistics are being collected.
func (tcx *Ctxt) QueryStatsEnabled() bool { return tcx.g.statsOn }

// QueryStat is the statistics of one query. Time is the total time spent
// in the provider on misses, nested queries included; Self excludes nested
// queries and single-flight waits. Waits counts callers that waited for
// another goroutine's computation of the same key, WaitTime their total
// waiting time. Racing misses of other queries all count (and compute).
type QueryStat struct {
	Name         string
	Hits, Misses int64
	Waits        int64
	Time, Self   time.Duration
	WaitTime     time.Duration
}

// QueryStats returns the statistics of every query that was used, sorted by
// decreasing self time.
func (tcx *Ctxt) QueryStats() []QueryStat {
	qs := freezeRegistry()
	var out []QueryStat
	for i, q := range qs {
		if tcx.g.stats == nil {
			break
		}
		s := &tcx.g.stats[i]
		h, m, w := s.hits.Load(), s.misses.Load(), s.waits.Load()
		if h == 0 && m == 0 && w == 0 {
			continue
		}
		out = append(out, QueryStat{Name: q.name, Hits: h, Misses: m, Waits: w,
			Time: time.Duration(s.nanos.Load()), Self: time.Duration(s.selfNanos.Load()),
			WaitTime: time.Duration(s.waitNanos.Load())})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Self != out[j].Self {
			return out[i].Self > out[j].Self
		}
		return out[i].Name < out[j].Name
	})
	return out
}

var statsWriters struct {
	mu sync.Mutex
	fs []func(tcx *Ctxt, w io.Writer)
}

// RegisterStatsWriter adds f to the writers WriteQueryStats calls after the
// query table (stages print their own counters with it). f runs only when
// statistics are on.
func RegisterStatsWriter(f func(tcx *Ctxt, w io.Writer)) {
	statsWriters.mu.Lock()
	statsWriters.fs = append(statsWriters.fs, f)
	statsWriters.mu.Unlock()
}

// WriteQueryStats writes the statistics table (GORUSTC_QUERY_STATS=1) to w,
// sorted by self time; it writes nothing when statistics are off.
func (tcx *Ctxt) WriteQueryStats(w io.Writer) {
	if !tcx.g.statsOn {
		return
	}
	st := tcx.QueryStats()
	ms := func(d time.Duration) string { return strconv.FormatFloat(d.Seconds()*1000, 'f', 1, 64) }
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "query\tcalls\thits\tmisses\thit%\twaits\tself ms\ttotal ms\twait ms\t")
	var tot QueryStat
	for _, q := range st {
		calls := q.Hits + q.Misses + q.Waits
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%.1f\t%d\t%s\t%s\t%s\t\n", q.Name, calls, q.Hits, q.Misses,
			100*float64(q.Hits)/float64(max(calls, 1)), q.Waits, ms(q.Self), ms(q.Time), ms(q.WaitTime))
		tot.Hits += q.Hits
		tot.Misses += q.Misses
		tot.Waits += q.Waits
		tot.Self += q.Self
	}
	calls := tot.Hits + tot.Misses + tot.Waits
	fmt.Fprintf(tw, "TOTAL\t%d\t%d\t%d\t%.1f\t%d\t%s\t\t\t\n", calls, tot.Hits, tot.Misses,
		100*float64(tot.Hits)/float64(max(calls, 1)), tot.Waits, ms(tot.Self))
	tw.Flush()
	statsWriters.mu.Lock()
	fs := statsWriters.fs
	statsWriters.mu.Unlock()
	for _, f := range fs {
		f(tcx, w)
	}
}
