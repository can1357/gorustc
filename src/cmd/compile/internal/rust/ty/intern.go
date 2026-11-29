package ty

import (
	"hash/maphash"
	"math/bits"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
)

// The interner is a set of concurrent hash tables (cmap) keyed by a
// structural hash and split into numShards shards. Each shard is an array
// of buckets holding immutable chain nodes; readers find existing values
// without locking or writing shared memory (atomic loads only), so lookups,
// the overwhelmingly common case, scale with the number of goroutines.
// Inserts take the shard's mutex, recheck, and publish a new chain head;
// growing a shard copies its chains into a new bucket array that replaces
// the old one atomically, leaving the old chains intact for concurrent
// readers. Ids are allocated per shard (shard index in the low bits).

const (
	shardBits   = 8
	numShards   = 1 << shardBits
	maxPerShard = 1<<(32-shardBits) - 1
)

var strSeed = maphash.MakeSeed()

func mix(h, v uint64) uint64 {
	h ^= v
	h *= 0x9E3779B97F4A7C15
	return h ^ (h >> 29)
}

func finish(h uint64) uint64 {
	h ^= h >> 33
	h *= 0xff51afd7ed558ccd
	h ^= h >> 33
	h *= 0xc4ceb9fe1a85ec53
	h ^= h >> 33
	return h
}

func shardOf(h uint64) uint32 { return uint32(h >> (64 - shardBits)) }

// node is an immutable hash chain node.
type node[V any] struct {
	h    uint64
	v    V
	next *node[V]
}

type cshard[V any] struct {
	mu      sync.Mutex
	buckets atomic.Pointer[[]atomic.Pointer[node[V]]]
	count   int
	nextID  uint32
	_       [32]byte
}

// cmap is a concurrent hash table with lock-free reads. Callers compare
// values themselves: get returns the chain of the hash's bucket, which may
// contain other hashes.
type cmap[V any] struct {
	shards [numShards]cshard[V]
}

// get returns the chain that would hold hash h (lock-free).
func (m *cmap[V]) get(h uint64) *node[V] {
	b := m.shards[shardOf(h)].buckets.Load()
	if b == nil {
		return nil
	}
	bs := *b
	return bs[h&uint64(len(bs)-1)].Load()
}

// lock locks the shard of h and returns it; the caller rechecks with
// s.chain(h), then calls s.add and unlocks s.mu.
func (m *cmap[V]) lock(h uint64) *cshard[V] {
	s := &m.shards[shardOf(h)]
	s.mu.Lock()
	return s
}

func (s *cshard[V]) chain(h uint64) *node[V] {
	b := s.buckets.Load()
	if b == nil {
		return nil
	}
	bs := *b
	return bs[h&uint64(len(bs)-1)].Load()
}

// newID allocates an id in the shard of h, which must be s; s.mu must be
// held.
func (s *cshard[V]) newID(h uint64) uint32 {
	s.nextID++
	if s.nextID > maxPerShard {
		base.Bugf("ty: interner id space exhausted")
	}
	return s.nextID<<shardBits | shardOf(h)
}

// add publishes v under hash h; s.mu must be held.
func (s *cshard[V]) add(h uint64, v V) {
	b := s.buckets.Load()
	if b == nil || s.count >= len(*b) {
		s.grow()
		b = s.buckets.Load()
	}
	bs := *b
	slot := &bs[h&uint64(len(bs)-1)]
	slot.Store(&node[V]{h: h, v: v, next: slot.Load()})
	s.count++
}

func (s *cshard[V]) grow() {
	n := 8
	var old []atomic.Pointer[node[V]]
	if b := s.buckets.Load(); b != nil {
		old = *b
		n = 2 * len(old)
	}
	nb := make([]atomic.Pointer[node[V]], n)
	for i := range old {
		for c := old[i].Load(); c != nil; c = c.next {
			slot := &nb[c.h&uint64(n-1)]
			slot.Store(&node[V]{h: c.h, v: c.v, next: slot.Load()})
		}
	}
	s.buckets.Store(&nb)
}

func hashDefId(h uint64, d base.DefId) uint64 {
	return mix(h, uint64(d.Krate)<<32|uint64(d.Index))
}

// ---- types ----

var tyMap cmap[*Ty]

func tyExtHash(ext any) uint64 {
	switch e := ext.(type) {
	case nil, *AdtDef:
		return 0
	case *Const:
		return uint64(e.id)
	case *Pattern:
		return uint64(e.id)
	case *FnSig:
		return uint64(e.id)
	case *listData[ExistentialPredicate]:
		return uint64(e.id)
	case *listData[*Ty]:
		if e == nil {
			return 0
		}
		return uint64(e.id)
	case string:
		return maphash.String(strSeed, e)
	}
	panic("ty: bad ext payload")
}

func tyHash(k *Ty) uint64 { return tyHashParts(k, tyExtHash(k.ext)) }

// tyHashParts is tyHash with the payload's hash given (callers that avoid
// boxing a payload compute it themselves). The fields are multiplied
// independently (no dependency chain) and combined once; finish mixes the
// result.
func tyHashParts(k *Ty, extHash uint64) uint64 {
	var elem uint64
	if k.elem != nil {
		elem = uint64(k.elem.id)
	}
	a := uint64(k.kind)<<8 | uint64(k.sub) | uint64(k.idx)<<32
	b := uint64(k.def.Krate)<<32 | uint64(k.def.Index)
	c := elem | uint64(k.args.ID())<<32
	h := a*0x9E3779B97F4A7C15 ^
		bits.RotateLeft64(b*0xC2B2AE3D27D4EB4F, 17) ^
		bits.RotateLeft64(c*0x165667B19E3779F9, 31) ^
		bits.RotateLeft64(extHash*0xD6E8FEB86659FD93, 47)
	return finish(h)
}

// lookupParamTy returns the interned Param type (idx, name), or nil if it
// was never interned. It is lock-free and allocation-free (the name is not
// boxed).
func lookupParamTy(idx uint32, name string) *Ty {
	k := Ty{kind: Param, idx: idx}
	h := tyHashParts(&k, maphash.String(strSeed, name))
	for n := tyMap.get(h); n != nil; n = n.next {
		if n.h == h && n.v.kind == Param && n.v.idx == idx && n.v.ext.(string) == name {
			return n.v
		}
	}
	return nil
}

func tyEq(a, b *Ty) bool {
	if a.kind != b.kind || a.sub != b.sub || a.idx != b.idx || a.def != b.def ||
		a.elem != b.elem || a.args != b.args {
		return false
	}
	// Adt identity is (def, args); the *AdtDef payload is derived.
	return a.kind == Adt || a.ext == b.ext
}

// internTy returns the canonical type equal to the candidate k. k is not
// retained.
func internTy(k *Ty) *Ty {
	h := tyHash(k)
	for n := tyMap.get(h); n != nil; n = n.next {
		if n.h == h && tyEq(n.v, k) {
			return n.v
		}
	}
	s := tyMap.lock(h)
	defer s.mu.Unlock()
	for n := s.chain(h); n != nil; n = n.next {
		if n.h == h && tyEq(n.v, k) {
			return n.v
		}
	}
	t := new(Ty)
	*t = *k
	t.flags = computeTyFlags(t)
	t.id = s.newID(h)
	s.add(h, t)
	return t
}

// ---- lists ----

// listData is the interned representation of a list. The empty list is
// represented by nil.
type listData[E comparable] struct {
	id    uint32
	flags TypeFlags
	elems []E
}

type listTable[E comparable] struct {
	m        cmap[*listData[E]]
	hashElem func(E) uint64
	flagsOf  func([]E) TypeFlags
}

func eqSlice[E comparable](a, b []E) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// intern returns the canonical list with the given elements. elems is
// copied, never retained.
func (t *listTable[E]) intern(elems []E) *listData[E] {
	if len(elems) == 0 {
		return nil
	}
	h := uint64(len(elems))
	for _, e := range elems {
		h = mix(h, t.hashElem(e))
	}
	h = finish(h)
	for n := t.m.get(h); n != nil; n = n.next {
		if n.h == h && eqSlice(n.v.elems, elems) {
			return n.v
		}
	}
	s := t.m.lock(h)
	defer s.mu.Unlock()
	for n := s.chain(h); n != nil; n = n.next {
		if n.h == h && eqSlice(n.v.elems, elems) {
			return n.v
		}
	}
	l := &listData[E]{elems: append([]E(nil), elems...)}
	l.flags = t.flagsOf(l.elems)
	l.id = s.newID(h)
	s.add(h, l)
	return l
}

// ---- other nodes ----

type keyed[K comparable, N any] struct {
	k K
	n N
}

// nodeTable interns values keyed by a comparable key struct. The caller
// supplies the key's hash and a constructor called (under the shard lock)
// on a miss.
type nodeTable[K comparable, N any] struct {
	m cmap[keyed[K, N]]
}

func (t *nodeTable[K, N]) intern(h uint64, k K, mk func(k K, id uint32) N) N {
	for n := t.m.get(h); n != nil; n = n.next {
		if n.h == h && n.v.k == k {
			return n.v.n
		}
	}
	s := t.m.lock(h)
	defer s.mu.Unlock()
	for n := s.chain(h); n != nil; n = n.next {
		if n.h == h && n.v.k == k {
			return n.v.n
		}
	}
	v := mk(k, s.newID(h))
	s.add(h, keyed[K, N]{k, v})
	return v
}

var (
	argsTable   = listTable[GenericArg]{hashElem: GenericArg.hash, flagsOf: argsFlags}
	tysTable    = listTable[*Ty]{hashElem: func(t *Ty) uint64 { return uint64(t.id) }, flagsOf: tysFlags}
	epsTable    = listTable[ExistentialPredicate]{hashElem: ExistentialPredicate.hash, flagsOf: epsFlags}
	predsTable  = listTable[*Predicate]{hashElem: func(p *Predicate) uint64 { return uint64(p.id) }, flagsOf: predsFlags}
	constsTable = listTable[*Const]{hashElem: func(c *Const) uint64 { return uint64(c.id) }, flagsOf: constsFlags}
	patsTable   = listTable[*Pattern]{hashElem: func(p *Pattern) uint64 { return uint64(p.id) }, flagsOf: patsFlags}
)
