package dataflow

import (
	"iter"
	"math/bits"

	"cmd/compile/internal/rust/base"
)

// Idx is the constraint of dense index types stored in bit sets (rustc
// rustc_index::Idx): mir.Local, mir.BasicBlock, MovePathIndex, ...
type Idx interface{ ~uint32 }

const (
	wordBits   = 64
	chunkWords = 32
	chunkBits  = chunkWords * wordBits // 2048 bits
)

func numWords(domainSize int) int { return (domainSize + wordBits - 1) / wordBits }

func wordIndexAndMask(elem int) (int, uint64) {
	return elem / wordBits, 1 << (uint(elem) % wordBits)
}

func clearExcessBitsInFinalWord(domainSize int, words []uint64) {
	if n := domainSize % wordBits; n > 0 {
		words[len(words)-1] &= (1 << uint(n)) - 1
	}
}

func countOnes(words []uint64) int {
	n := 0
	for _, w := range words {
		n += bits.OnesCount64(w)
	}
	return n
}

func maxBit(w uint64) int { return wordBits - 1 - bits.LeadingZeros64(w) }

// updateWords sets lhs[i] = op(lhs[i], rhs[i]) and reports whether any bit
// of lhs changed (rustc update_words).
func updateWords(lhs, rhs []uint64, op func(a, b uint64) uint64) bool {
	if len(lhs) != len(rhs) {
		base.Bugf("dataflow: bitset word count mismatch %d vs %d", len(lhs), len(rhs))
	}
	var changed uint64
	for i, b := range rhs {
		old := lhs[i]
		nw := op(old, b)
		lhs[i] = nw
		changed |= old ^ nw
	}
	return changed != 0
}

// wouldModifyWords reports whether updateWords(lhs, rhs, op) would change
// lhs (rustc would_modify_words).
func wouldModifyWords(lhs, rhs []uint64, op func(a, b uint64) uint64) bool {
	for i, b := range rhs {
		if op(lhs[i], b) != lhs[i] {
			return true
		}
	}
	return false
}

func opOr(a, b uint64) uint64     { return a | b }
func opAndNot(a, b uint64) uint64 { return a &^ b }
func opAnd(a, b uint64) uint64    { return a & b }
func opOrNot(a, b uint64) uint64  { return a | ^b }

// iterWords yields the indices of the set bits of words, offset by base,
// in increasing order (rustc BitIter).
func iterWords[T Idx](words []uint64, base int, yield func(T) bool) bool {
	for wi, w := range words {
		for w != 0 {
			b := bits.TrailingZeros64(w)
			w &= w - 1
			if !yield(T(base + wi*wordBits + b)) {
				return false
			}
		}
	}
	return true
}

// DenseBitSet is a fixed-size bit set with a dense representation (rustc
// DenseBitSet). Element operations panic (Bugf) on values outside the
// domain; binary operations require equal domain sizes.
type DenseBitSet[T Idx] struct {
	domainSize int
	words      []uint64
}

// NewDenseBitSet returns an empty set over a domain of domainSize elements
// (rustc new_empty).
func NewDenseBitSet[T Idx](domainSize int) *DenseBitSet[T] {
	return &DenseBitSet[T]{domainSize: domainSize, words: make([]uint64, numWords(domainSize))}
}

// NewFilledDenseBitSet returns a set containing the whole domain (rustc
// new_filled).
func NewFilledDenseBitSet[T Idx](domainSize int) *DenseBitSet[T] {
	s := NewDenseBitSet[T](domainSize)
	s.InsertAll()
	return s
}

// DomainSize returns the domain size.
func (s *DenseBitSet[T]) DomainSize() int { return s.domainSize }

// Clear removes all elements.
func (s *DenseBitSet[T]) Clear() { clear(s.words) }

// Count returns the number of elements.
func (s *DenseBitSet[T]) Count() int { return countOnes(s.words) }

func (s *DenseBitSet[T]) check(elem T) {
	if int(elem) >= s.domainSize {
		base.Bugf("dataflow: element %d out of bit set domain %d", elem, s.domainSize)
	}
}

func (s *DenseBitSet[T]) checkSame(o *DenseBitSet[T]) {
	if s.domainSize != o.domainSize {
		base.Bugf("dataflow: bit set domain mismatch %d vs %d", s.domainSize, o.domainSize)
	}
}

// Contains reports whether elem is in the set.
func (s *DenseBitSet[T]) Contains(elem T) bool {
	s.check(elem)
	wi, m := wordIndexAndMask(int(elem))
	return s.words[wi]&m != 0
}

// ContainsLoose is Contains that returns false for elements outside the
// domain.
func (s *DenseBitSet[T]) ContainsLoose(elem T) bool {
	return int(elem) < s.domainSize && s.Contains(elem)
}

// Superset reports whether s ⊇ o.
func (s *DenseBitSet[T]) Superset(o *DenseBitSet[T]) bool {
	s.checkSame(o)
	for i, b := range o.words {
		if s.words[i]&b != b {
			return false
		}
	}
	return true
}

// IsEmpty reports whether the set has no elements.
func (s *DenseBitSet[T]) IsEmpty() bool {
	for _, w := range s.words {
		if w != 0 {
			return false
		}
	}
	return true
}

// Insert adds elem and reports whether the set changed.
func (s *DenseBitSet[T]) Insert(elem T) bool {
	s.check(elem)
	wi, m := wordIndexAndMask(int(elem))
	old := s.words[wi]
	s.words[wi] = old | m
	return old&m == 0
}

// InsertRange adds the elements lo..hi (half-open).
func (s *DenseBitSet[T]) InsertRange(lo, hi T) {
	if lo >= hi {
		return
	}
	start, end := int(lo), int(hi)-1
	if end >= s.domainSize {
		base.Bugf("dataflow: range end %d out of bit set domain %d", end, s.domainSize)
	}
	swi, sm := wordIndexAndMask(start)
	ewi, em := wordIndexAndMask(end)
	for wi := swi + 1; wi < ewi; wi++ {
		s.words[wi] = ^uint64(0)
	}
	if swi != ewi {
		s.words[swi] |= ^(sm - 1)
		s.words[ewi] |= em | (em - 1)
	} else {
		s.words[swi] |= em | (em - sm)
	}
}

// InsertAll adds the whole domain.
func (s *DenseBitSet[T]) InsertAll() {
	for i := range s.words {
		s.words[i] = ^uint64(0)
	}
	clearExcessBitsInFinalWord(s.domainSize, s.words)
}

// ContainsAny reports whether any of lo..hi (half-open) is in the set.
func (s *DenseBitSet[T]) ContainsAny(lo, hi T) bool {
	if lo >= hi {
		return false
	}
	start, end := int(lo), int(hi)-1
	if end >= s.domainSize {
		base.Bugf("dataflow: range end %d out of bit set domain %d", end, s.domainSize)
	}
	swi, sm := wordIndexAndMask(start)
	ewi, em := wordIndexAndMask(end)
	if swi == ewi {
		return s.words[swi]&(em|(em-sm)) != 0
	}
	if s.words[swi]&^(sm-1) != 0 {
		return true
	}
	for _, w := range s.words[swi+1 : ewi] {
		if w != 0 {
			return true
		}
	}
	return s.words[ewi]&(em|(em-1)) != 0
}

// Remove deletes elem and reports whether the set changed.
func (s *DenseBitSet[T]) Remove(elem T) bool {
	s.check(elem)
	wi, m := wordIndexAndMask(int(elem))
	old := s.words[wi]
	s.words[wi] = old &^ m
	return old&m != 0
}

// Gen inserts elem (rustc GenKill::gen_).
func (s *DenseBitSet[T]) Gen(elem T) { s.Insert(elem) }

// Kill removes elem (rustc GenKill::kill).
func (s *DenseBitSet[T]) Kill(elem T) { s.Remove(elem) }

// All iterates over the elements in increasing order (rustc iter).
func (s *DenseBitSet[T]) All() iter.Seq[T] {
	return func(yield func(T) bool) { iterWords(s.words, 0, yield) }
}

// FirstSetAtOrAfter returns the smallest element >= elem.
func (s *DenseBitSet[T]) FirstSetAtOrAfter(elem T) (T, bool) {
	s.check(elem)
	wi, m := wordIndexAndMask(int(elem))
	w := s.words[wi] &^ (m - 1)
	for {
		if w != 0 {
			return T(wi*wordBits + bits.TrailingZeros64(w)), true
		}
		wi++
		if wi >= len(s.words) {
			return 0, false
		}
		w = s.words[wi]
	}
}

// LastSetIn returns the largest element in lo..hi (half-open).
func (s *DenseBitSet[T]) LastSetIn(lo, hi T) (T, bool) {
	if lo >= hi {
		return 0, false
	}
	start, end := int(lo), int(hi)-1
	if end >= s.domainSize {
		base.Bugf("dataflow: range end %d out of bit set domain %d", end, s.domainSize)
	}
	swi, _ := wordIndexAndMask(start)
	ewi, em := wordIndexAndMask(end)
	if w := s.words[ewi] & (em | (em - 1)); w != 0 {
		if pos := maxBit(w) + wordBits*ewi; start <= pos {
			return T(pos), true
		}
	}
	for wi := ewi - 1; wi >= swi; wi-- {
		if w := s.words[wi]; w != 0 {
			if pos := maxBit(w) + wordBits*wi; start <= pos {
				return T(pos), true
			}
			break
		}
	}
	return 0, false
}

// UnionNot sets s = s | ^o.
func (s *DenseBitSet[T]) UnionNot(o *DenseBitSet[T]) {
	s.checkSame(o)
	updateWords(s.words, o.words, opOrNot)
	clearExcessBitsInFinalWord(s.domainSize, s.words)
}

// Union sets s = s | o and reports whether s changed.
func (s *DenseBitSet[T]) Union(o *DenseBitSet[T]) bool {
	s.checkSame(o)
	return updateWords(s.words, o.words, opOr)
}

// Subtract sets s = s &^ o and reports whether s changed.
func (s *DenseBitSet[T]) Subtract(o *DenseBitSet[T]) bool {
	s.checkSame(o)
	return updateWords(s.words, o.words, opAndNot)
}

// Intersect sets s = s & o and reports whether s changed.
func (s *DenseBitSet[T]) Intersect(o *DenseBitSet[T]) bool {
	s.checkSame(o)
	return updateWords(s.words, o.words, opAnd)
}

// Join is the lattice join: union (rustc JoinSemiLattice).
func (s *DenseBitSet[T]) Join(o *DenseBitSet[T]) bool { return s.Union(o) }

// Clone returns an independent copy.
func (s *DenseBitSet[T]) Clone() *DenseBitSet[T] {
	return &DenseBitSet[T]{domainSize: s.domainSize, words: append([]uint64(nil), s.words...)}
}

// CloneFrom overwrites s with o, reusing s's storage.
func (s *DenseBitSet[T]) CloneFrom(o *DenseBitSet[T]) {
	s.domainSize = o.domainSize
	if cap(s.words) >= len(o.words) {
		s.words = s.words[:len(o.words)]
	} else {
		s.words = make([]uint64, len(o.words))
	}
	copy(s.words, o.words)
}

// Equal reports whether s and o have the same domain and elements.
func (s *DenseBitSet[T]) Equal(o *DenseBitSet[T]) bool {
	if s.domainSize != o.domainSize {
		return false
	}
	for i, w := range s.words {
		if o.words[i] != w {
			return false
		}
	}
	return true
}

// GrowableBitSet is a dense bit set that grows on insertion (rustc
// GrowableBitSet). The zero value is an empty set.
type GrowableBitSet[T Idx] struct {
	words []uint64
}

// NewGrowableBitSet returns an empty set with room for capacity elements.
func NewGrowableBitSet[T Idx](capacity int) *GrowableBitSet[T] {
	return &GrowableBitSet[T]{words: make([]uint64, 0, numWords(capacity))}
}

func (s *GrowableBitSet[T]) ensureWords(n int) {
	if len(s.words) < n {
		s.words = append(s.words, make([]uint64, n-len(s.words))...)
	}
}

// Insert adds elem and reports whether the set changed.
func (s *GrowableBitSet[T]) Insert(elem T) bool {
	s.ensureWords(numWords(int(elem) + 1))
	wi, m := wordIndexAndMask(int(elem))
	old := s.words[wi]
	s.words[wi] = old | m
	return old&m == 0
}

// Count returns the number of elements.
func (s *GrowableBitSet[T]) Count() int { return countOnes(s.words) }

// IsEmpty reports whether the set has no elements.
func (s *GrowableBitSet[T]) IsEmpty() bool {
	for _, w := range s.words {
		if w != 0 {
			return false
		}
	}
	return true
}

// Contains reports whether elem is in the set.
func (s *GrowableBitSet[T]) Contains(elem T) bool {
	wi, m := wordIndexAndMask(int(elem))
	return wi < len(s.words) && s.words[wi]&m != 0
}

// All iterates over the elements in increasing order.
func (s *GrowableBitSet[T]) All() iter.Seq[T] {
	return func(yield func(T) bool) { iterWords(s.words, 0, yield) }
}

// Union sets s = s | o.
func (s *GrowableBitSet[T]) Union(o *GrowableBitSet[T]) {
	s.ensureWords(len(o.words))
	updateWords(s.words[:len(o.words)], o.words, opOr)
}

// Clone returns an independent copy.
func (s *GrowableBitSet[T]) Clone() *GrowableBitSet[T] {
	return &GrowableBitSet[T]{words: append([]uint64(nil), s.words...)}
}
