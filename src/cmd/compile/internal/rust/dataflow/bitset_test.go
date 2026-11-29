package dataflow

import (
	"math/rand/v2"
	"slices"
	"testing"
)

type idx uint32

// refSet is a trivially correct model of a bit set.
type refSet []bool

func (r refSet) elems() []idx {
	var out []idx
	for i, b := range r {
		if b {
			out = append(out, idx(i))
		}
	}
	return out
}

func collect(seq func(func(idx) bool)) []idx {
	var out []idx
	seq(func(i idx) bool { out = append(out, i); return true })
	return out
}

func (s *ChunkedBitSet[T]) assertValid(t *testing.T) {
	t.Helper()
	if s.domainSize == 0 {
		if len(s.chunks) != 0 {
			t.Fatalf("empty domain with chunks")
		}
		return
	}
	if (len(s.chunks)-1)*chunkBits > s.domainSize || len(s.chunks)*chunkBits < s.domainSize {
		t.Fatalf("bad chunk count %d for domain %d", len(s.chunks), s.domainSize)
	}
	for i := range s.chunks {
		c := &s.chunks[i]
		if int(c.domainSize) > chunkBits {
			t.Fatalf("chunk domain %d", c.domainSize)
		}
		if c.kind != chunkMixed {
			continue
		}
		if c.onesCount == 0 || c.onesCount >= c.domainSize {
			t.Fatalf("chunk %d: bad ones count %d of %d", i, c.onesCount, c.domainSize)
		}
		if n := countOnes(c.words[:]); n != int(c.onesCount) {
			t.Fatalf("chunk %d: ones count %d but %d bits set", i, c.onesCount, n)
		}
	}
}

func TestDenseBitSetBasics(t *testing.T) {
	s := NewDenseBitSet[idx](130)
	if !s.IsEmpty() || s.Count() != 0 {
		t.Fatal("new set not empty")
	}
	if !s.Insert(3) || s.Insert(3) || !s.Insert(64) || !s.Insert(129) {
		t.Fatal("insert change reporting")
	}
	if got := collect(s.All()); !slices.Equal(got, []idx{3, 64, 129}) {
		t.Fatalf("iter = %v", got)
	}
	if !s.Remove(64) || s.Remove(64) {
		t.Fatal("remove change reporting")
	}
	if f, ok := s.FirstSetAtOrAfter(4); !ok || f != 129 {
		t.Fatalf("FirstSetAtOrAfter(4) = %v %v", f, ok)
	}
	if _, ok := s.FirstSetAtOrAfter(129); !ok {
		t.Fatal("FirstSetAtOrAfter(129)")
	}
	if l, ok := s.LastSetIn(0, 129); !ok || l != 3 {
		t.Fatalf("LastSetIn(0,129) = %v %v", l, ok)
	}
	if _, ok := s.LastSetIn(4, 129); ok {
		t.Fatal("LastSetIn(4,129) found something")
	}
	f := NewFilledDenseBitSet[idx](130)
	if f.Count() != 130 || !f.Superset(s) || s.Superset(f) {
		t.Fatal("filled set")
	}
	o := NewDenseBitSet[idx](130)
	o.InsertRange(60, 70)
	if o.Count() != 10 || !o.ContainsAny(69, 80) || o.ContainsAny(70, 130) || !o.ContainsAny(0, 61) {
		t.Fatalf("range ops: %v", collect(o.All()))
	}
	u := s.Clone()
	if !u.Union(o) || u.Union(o) || u.Count() != 12 {
		t.Fatal("union")
	}
	if !u.Subtract(s) || !u.Equal(o) {
		t.Fatal("subtract")
	}
	if !u.Intersect(s) || !u.IsEmpty() {
		t.Fatal("intersect")
	}
	u.UnionNot(o)
	if u.Count() != 120 || u.Contains(65) || !u.Contains(129) {
		t.Fatalf("union not: %d", u.Count())
	}
	c := NewDenseBitSet[idx](1)
	c.CloneFrom(f)
	if !c.Equal(f) {
		t.Fatal("CloneFrom")
	}
}

// randomOps applies random operations to set and a model, checking after
// each one.
func randomOps[S interface {
	Insert(idx) bool
	Remove(idx) bool
	Contains(idx) bool
	Count() int
	IsEmpty() bool
	InsertAll()
	Clear()
	All() func(func(idx) bool)
}](t *testing.T, rng *rand.Rand, n int, s S, ref refSet, steps int, valid func()) {
	for range steps {
		e := idx(rng.IntN(n))
		switch op := rng.IntN(100); {
		case op < 45:
			if got, want := s.Insert(e), !ref[e]; got != want {
				t.Fatalf("Insert(%d) = %v want %v", e, got, want)
			}
			ref[e] = true
		case op < 90:
			if got, want := s.Remove(e), ref[e]; got != want {
				t.Fatalf("Remove(%d) = %v want %v", e, got, want)
			}
			ref[e] = false
		case op < 93:
			s.InsertAll()
			for i := range ref {
				ref[i] = true
			}
		case op < 96:
			s.Clear()
			clear(ref)
		default:
			if got := collect(s.All()); !slices.Equal(got, ref.elems()) {
				t.Fatalf("iter mismatch")
			}
		}
		valid()
		if s.Contains(e) != ref[e] {
			t.Fatalf("Contains(%d) mismatch", e)
		}
	}
	if got := collect(s.All()); !slices.Equal(got, ref.elems()) {
		t.Fatalf("final iter mismatch")
	}
	if s.Count() != len(ref.elems()) || s.IsEmpty() != (len(ref.elems()) == 0) {
		t.Fatalf("count mismatch")
	}
}

type denseSeq struct{ *DenseBitSet[idx] }

func (d denseSeq) All() func(func(idx) bool) { return d.DenseBitSet.All() }

type chunkedSeq struct{ *ChunkedBitSet[idx] }

func (d chunkedSeq) All() func(func(idx) bool) { return d.ChunkedBitSet.All() }

type mixedSeq struct{ *MixedBitSet[idx] }

func (d mixedSeq) All() func(func(idx) bool) { return d.MixedBitSet.All() }

var testDomains = []int{1, 2, 63, 64, 65, 200, chunkBits - 1, chunkBits, chunkBits + 1, 2*chunkBits + 5, 5000}

func TestRandomOps(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 1))
	for _, n := range testDomains {
		randomOps(t, rng, n, denseSeq{NewDenseBitSet[idx](n)}, make(refSet, n), 3000, func() {})
		c := NewChunkedBitSet[idx](n)
		randomOps(t, rng, n, chunkedSeq{c}, make(refSet, n), 3000, func() { c.assertValid(t) })
		randomOps(t, rng, n, mixedSeq{NewMixedBitSet[idx](n)}, make(refSet, n), 3000, func() {})
	}
}

// fill inserts a random pattern with runs (to produce Zeros/Ones/Mixed
// chunks) into the sets.
func fill(rng *rand.Rand, n int, ref refSet, sets ...interface{ Insert(idx) bool }) {
	for i := 0; i < n; {
		run := 1 + rng.IntN(3000)
		on := rng.IntN(3)
		for j := i; j < i+run && j < n; j++ {
			b := on == 1 || (on == 2 && rng.IntN(2) == 0)
			if b {
				ref[j] = true
				for _, s := range sets {
					s.Insert(idx(j))
				}
			}
		}
		i += run
	}
}

func TestBinaryOps(t *testing.T) {
	rng := rand.New(rand.NewPCG(2, 2))
	for _, n := range testDomains {
		for range 30 {
			ra, rb := make(refSet, n), make(refSet, n)
			ca, cb := NewChunkedBitSet[idx](n), NewChunkedBitSet[idx](n)
			ma, mb := NewMixedBitSet[idx](n), NewMixedBitSet[idx](n)
			da, db := NewDenseBitSet[idx](n), NewDenseBitSet[idx](n)
			fill(rng, n, ra, ca, ma, da)
			fill(rng, n, rb, cb, mb, db)
			if rng.IntN(4) == 0 {
				ca.InsertAll()
				ma.InsertAll()
				da.InsertAll()
				for i := range ra {
					ra[i] = true
				}
			}
			ca.assertValid(t)
			cb.assertValid(t)

			union, sub, inter := make(refSet, n), make(refSet, n), make(refSet, n)
			uChanged, sChanged := false, false
			for i := range ra {
				union[i] = ra[i] || rb[i]
				sub[i] = ra[i] && !rb[i]
				inter[i] = ra[i] && rb[i]
				uChanged = uChanged || (!ra[i] && rb[i])
				sChanged = sChanged || (ra[i] && rb[i])
			}

			cu := ca.Clone()
			if cu.Union(cb) != uChanged || !slices.Equal(collect(cu.All()), union.elems()) {
				t.Fatalf("n=%d chunked union", n)
			}
			cu.assertValid(t)
			cs := NewChunkedBitSet[idx](n)
			cs.CloneFrom(ca)
			if !cs.Equal(ca) {
				t.Fatalf("n=%d chunked CloneFrom", n)
			}
			if cs.Subtract(cb) != sChanged || !slices.Equal(collect(cs.All()), sub.elems()) {
				t.Fatalf("n=%d chunked subtract", n)
			}
			cs.assertValid(t)
			// Reuse a dirtied buffer: CloneFrom over a set with stale words.
			cs.CloneFrom(cb)
			if !cs.Equal(cb) || cs.Count() != len(rb.elems()) {
				t.Fatalf("n=%d chunked CloneFrom reuse", n)
			}
			cs.assertValid(t)

			mu := ma.Clone()
			if mu.Union(mb) != uChanged || !slices.Equal(collect(mu.All()), union.elems()) {
				t.Fatalf("n=%d mixed union", n)
			}
			ms := ma.Clone()
			if ms.Subtract(mb) != sChanged || !slices.Equal(collect(ms.All()), sub.elems()) {
				t.Fatalf("n=%d mixed subtract", n)
			}
			di := da.Clone()
			di.Intersect(db)
			if !slices.Equal(collect(di.All()), inter.elems()) {
				t.Fatalf("n=%d dense intersect", n)
			}
		}
	}
}

func TestChunkTransitions(t *testing.T) {
	n := chunkBits + 10
	s := NewChunkedBitSet[idx](n)
	if len(s.chunks) != 2 || s.chunks[1].domainSize != 10 {
		t.Fatalf("chunk layout %+v", s.chunks)
	}
	s.Insert(5)
	if s.chunks[0].kind != chunkMixed || s.chunks[0].onesCount != 1 || s.chunks[1].kind != chunkZeros {
		t.Fatal("Zeros -> Mixed")
	}
	for i := range 10 {
		s.Insert(idx(chunkBits + i))
	}
	if s.chunks[1].kind != chunkOnes {
		t.Fatal("Mixed -> Ones")
	}
	s.Remove(chunkBits + 3)
	if s.chunks[1].kind != chunkMixed || s.chunks[1].onesCount != 9 {
		t.Fatal("Ones -> Mixed")
	}
	s.Remove(5)
	if s.chunks[0].kind != chunkZeros {
		t.Fatal("Mixed -> Zeros")
	}
	s.assertValid(t)
	one := NewChunkedBitSet[idx](chunkBits + 1)
	one.Insert(chunkBits)
	if one.chunks[1].kind != chunkOnes {
		t.Fatal("single-bit chunk Zeros -> Ones")
	}
	one.Remove(chunkBits)
	if one.chunks[1].kind != chunkZeros {
		t.Fatal("single-bit chunk Ones -> Zeros")
	}
	// Union filling a chunk turns it into Ones; subtracting Ones yields
	// Zeros; subtracting Mixed from Ones yields the complement.
	a, b := NewChunkedBitSet[idx](n), NewChunkedBitSet[idx](n)
	for i := 0; i < chunkBits; i += 2 {
		a.Insert(idx(i))
		b.Insert(idx(i + 1))
	}
	a.Union(b)
	if a.chunks[0].kind != chunkOnes {
		t.Fatal("union to Ones")
	}
	a.Subtract(b)
	if a.chunks[0].kind != chunkMixed || a.chunks[0].onesCount != chunkBits/2 || !a.Contains(0) || a.Contains(1) {
		t.Fatal("Ones minus Mixed")
	}
	a.assertValid(t)
}

func TestMixedBitSetSwitch(t *testing.T) {
	if NewMixedBitSet[idx](chunkBits).IsLarge() {
		t.Fatal("domain of one chunk should be small")
	}
	if !NewMixedBitSet[idx](chunkBits + 1).IsLarge() {
		t.Fatal("domain over one chunk should be large")
	}
}

func TestGrowableBitSet(t *testing.T) {
	var s GrowableBitSet[idx]
	if s.Contains(1000) || !s.IsEmpty() {
		t.Fatal("empty")
	}
	if !s.Insert(1000) || s.Insert(1000) || !s.Contains(1000) || s.Contains(999) {
		t.Fatal("insert")
	}
	o := NewGrowableBitSet[idx](10)
	o.Insert(3)
	o.Insert(5000)
	s.Union(o)
	if got := collect(s.All()); !slices.Equal(got, []idx{3, 1000, 5000}) || s.Count() != 3 {
		t.Fatalf("union %v", got)
	}
}
