package dataflow

import (
	"iter"

	"cmd/compile/internal/rust/base"
)

type chunkKind uint8

const (
	// chunkZeros: all bits clear; words is not meaningful.
	chunkZeros chunkKind = iota
	// chunkOnes: all bits set; words is not meaningful.
	chunkOnes
	// chunkMixed: some bits set, some clear; words holds them.
	chunkMixed
)

// chunk is one CHUNK_BITS-sized piece of a ChunkedBitSet (rustc Chunk).
// When kind is chunkMixed, words holds the bits: 0 < onesCount < domainSize,
// and words beyond the chunk's domain are zero. For other kinds words may
// hold a stale buffer kept for reuse (rustc shares the words through an
// Rc instead; Go has no cheap uniqueness check, so buffers are owned by one
// chunk and reused in place).
type chunk struct {
	kind       chunkKind
	domainSize uint16
	onesCount  uint16
	words      *[chunkWords]uint64
}

func (c *chunk) count() int {
	switch c.kind {
	case chunkOnes:
		return int(c.domainSize)
	case chunkMixed:
		return int(c.onesCount)
	}
	return 0
}

// buf returns the chunk's word buffer, allocating one if needed. The
// contents are unspecified.
func (c *chunk) buf() *[chunkWords]uint64 {
	if c.words == nil {
		c.words = new([chunkWords]uint64)
	}
	return c.words
}

// setMixedFrom makes c a Mixed chunk with the words and count of o.
func (c *chunk) setMixedFrom(o *chunk) {
	*c.buf() = *o.words
	c.kind = chunkMixed
	c.onesCount = o.onesCount
}

func (c *chunk) equal(o *chunk) bool {
	if c.kind != o.kind || c.domainSize != o.domainSize {
		return false
	}
	if c.kind == chunkMixed {
		return c.onesCount == o.onesCount && *c.words == *o.words
	}
	return true
}

// ChunkedBitSet is a fixed-size bit set split into chunks of 2048 bits;
// chunks that are all zeros or all ones take no word storage (rustc
// ChunkedBitSet). Use it through MixedBitSet, which picks a DenseBitSet
// for small domains.
type ChunkedBitSet[T Idx] struct {
	domainSize int
	chunks     []chunk
}

func newChunkedBitSet[T Idx](domainSize int, kind chunkKind) *ChunkedBitSet[T] {
	s := &ChunkedBitSet[T]{domainSize: domainSize}
	if domainSize == 0 {
		return s
	}
	n := (domainSize + chunkBits - 1) / chunkBits
	last := domainSize % chunkBits
	if last == 0 {
		last = chunkBits
	}
	s.chunks = make([]chunk, n)
	for i := range s.chunks {
		s.chunks[i] = chunk{kind: kind, domainSize: chunkBits}
	}
	s.chunks[n-1].domainSize = uint16(last)
	return s
}

// NewChunkedBitSet returns an empty set over domainSize elements.
func NewChunkedBitSet[T Idx](domainSize int) *ChunkedBitSet[T] {
	return newChunkedBitSet[T](domainSize, chunkZeros)
}

// NewFilledChunkedBitSet returns a set containing the whole domain.
func NewFilledChunkedBitSet[T Idx](domainSize int) *ChunkedBitSet[T] {
	return newChunkedBitSet[T](domainSize, chunkOnes)
}

// DomainSize returns the domain size.
func (s *ChunkedBitSet[T]) DomainSize() int { return s.domainSize }

func (s *ChunkedBitSet[T]) check(elem T) {
	if int(elem) >= s.domainSize {
		base.Bugf("dataflow: element %d out of bit set domain %d", elem, s.domainSize)
	}
}

func (s *ChunkedBitSet[T]) checkSame(o *ChunkedBitSet[T]) {
	if s.domainSize != o.domainSize {
		base.Bugf("dataflow: bit set domain mismatch %d vs %d", s.domainSize, o.domainSize)
	}
}

// Clear removes all elements.
func (s *ChunkedBitSet[T]) Clear() {
	for i := range s.chunks {
		s.chunks[i].kind = chunkZeros
	}
}

// InsertAll adds the whole domain.
func (s *ChunkedBitSet[T]) InsertAll() {
	for i := range s.chunks {
		s.chunks[i].kind = chunkOnes
	}
}

// Count returns the number of elements.
func (s *ChunkedBitSet[T]) Count() int {
	n := 0
	for i := range s.chunks {
		n += s.chunks[i].count()
	}
	return n
}

// IsEmpty reports whether the set has no elements.
func (s *ChunkedBitSet[T]) IsEmpty() bool {
	for i := range s.chunks {
		if s.chunks[i].kind != chunkZeros {
			return false
		}
	}
	return true
}

// Contains reports whether elem is in the set.
func (s *ChunkedBitSet[T]) Contains(elem T) bool {
	s.check(elem)
	c := &s.chunks[int(elem)/chunkBits]
	switch c.kind {
	case chunkZeros:
		return false
	case chunkOnes:
		return true
	}
	wi, m := wordIndexAndMask(int(elem) % chunkBits)
	return c.words[wi]&m != 0
}

// Insert adds elem and reports whether the set changed.
func (s *ChunkedBitSet[T]) Insert(elem T) bool {
	s.check(elem)
	c := &s.chunks[int(elem)/chunkBits]
	wi, m := wordIndexAndMask(int(elem) % chunkBits)
	switch c.kind {
	case chunkZeros:
		if c.domainSize > 1 {
			w := c.buf()
			*w = [chunkWords]uint64{}
			w[wi] = m
			c.kind, c.onesCount = chunkMixed, 1
		} else {
			c.kind = chunkOnes
		}
		return true
	case chunkOnes:
		return false
	}
	if c.words[wi]&m != 0 {
		return false
	}
	c.onesCount++
	if c.onesCount < c.domainSize {
		c.words[wi] |= m
	} else {
		c.kind = chunkOnes
	}
	return true
}

// Remove deletes elem and reports whether the set changed.
func (s *ChunkedBitSet[T]) Remove(elem T) bool {
	s.check(elem)
	c := &s.chunks[int(elem)/chunkBits]
	wi, m := wordIndexAndMask(int(elem) % chunkBits)
	switch c.kind {
	case chunkZeros:
		return false
	case chunkOnes:
		if c.domainSize > 1 {
			w := c.buf()
			n := numWords(int(c.domainSize))
			for i := range w {
				if i < n {
					w[i] = ^uint64(0)
				} else {
					w[i] = 0
				}
			}
			clearExcessBitsInFinalWord(int(c.domainSize), w[:n])
			w[wi] &^= m
			c.kind, c.onesCount = chunkMixed, c.domainSize-1
		} else {
			c.kind = chunkZeros
		}
		return true
	}
	if c.words[wi]&m == 0 {
		return false
	}
	c.onesCount--
	if c.onesCount > 0 {
		c.words[wi] &^= m
	} else {
		c.kind = chunkZeros
	}
	return true
}

// Gen inserts elem.
func (s *ChunkedBitSet[T]) Gen(elem T) { s.Insert(elem) }

// Kill removes elem.
func (s *ChunkedBitSet[T]) Kill(elem T) { s.Remove(elem) }

// All iterates over the elements in increasing order.
func (s *ChunkedBitSet[T]) All() iter.Seq[T] {
	return func(yield func(T) bool) {
		for ci := range s.chunks {
			c := &s.chunks[ci]
			off := ci * chunkBits
			switch c.kind {
			case chunkOnes:
				for i := range int(c.domainSize) {
					if !yield(T(off + i)) {
						return
					}
				}
			case chunkMixed:
				if !iterWords(c.words[:numWords(int(c.domainSize))], off, yield) {
					return
				}
			}
		}
	}
}

// Union sets s = s | o and reports whether s changed.
func (s *ChunkedBitSet[T]) Union(o *ChunkedBitSet[T]) bool {
	s.checkSame(o)
	changed := false
	for i := range s.chunks {
		sc, oc := &s.chunks[i], &o.chunks[i]
		switch {
		case oc.kind == chunkZeros || sc.kind == chunkOnes:
		case sc.kind == chunkZeros || oc.kind == chunkOnes:
			if oc.kind == chunkMixed {
				sc.setMixedFrom(oc)
			} else {
				sc.kind = oc.kind
			}
			changed = true
		default: // both Mixed
			n := numWords(int(sc.domainSize))
			sw, ow := sc.words[:n], oc.words[:n]
			if *sc.words == *oc.words || !wouldModifyWords(sw, ow, opOr) {
				continue
			}
			updateWords(sw, ow, opOr)
			sc.onesCount = uint16(countOnes(sw))
			if sc.onesCount == sc.domainSize {
				sc.kind = chunkOnes
			}
			changed = true
		}
	}
	return changed
}

// Subtract sets s = s &^ o and reports whether s changed.
func (s *ChunkedBitSet[T]) Subtract(o *ChunkedBitSet[T]) bool {
	s.checkSame(o)
	changed := false
	for i := range s.chunks {
		sc, oc := &s.chunks[i], &o.chunks[i]
		switch {
		case sc.kind == chunkZeros || oc.kind == chunkZeros:
		case oc.kind == chunkOnes:
			sc.kind = chunkZeros
			changed = true
		case sc.kind == chunkOnes: // other Mixed
			n := numWords(int(sc.domainSize))
			w := sc.buf()
			for j := range w {
				if j < n {
					w[j] = ^oc.words[j]
				} else {
					w[j] = 0
				}
			}
			clearExcessBitsInFinalWord(int(sc.domainSize), w[:n])
			sc.kind, sc.onesCount = chunkMixed, sc.domainSize-oc.onesCount
			changed = true
		default: // both Mixed
			n := numWords(int(sc.domainSize))
			sw, ow := sc.words[:n], oc.words[:n]
			if !wouldModifyWords(sw, ow, opAndNot) {
				continue
			}
			updateWords(sw, ow, opAndNot)
			sc.onesCount = uint16(countOnes(sw))
			if sc.onesCount == 0 {
				sc.kind = chunkZeros
			}
			changed = true
		}
	}
	return changed
}

// Clone returns an independent copy.
func (s *ChunkedBitSet[T]) Clone() *ChunkedBitSet[T] {
	c := &ChunkedBitSet[T]{domainSize: s.domainSize, chunks: make([]chunk, len(s.chunks))}
	for i := range s.chunks {
		sc := &s.chunks[i]
		c.chunks[i] = chunk{kind: sc.kind, domainSize: sc.domainSize}
		if sc.kind == chunkMixed {
			c.chunks[i].setMixedFrom(sc)
		}
	}
	return c
}

// CloneFrom overwrites s with o, which must have the same domain size,
// reusing s's chunk buffers.
func (s *ChunkedBitSet[T]) CloneFrom(o *ChunkedBitSet[T]) {
	s.checkSame(o)
	for i := range s.chunks {
		sc, oc := &s.chunks[i], &o.chunks[i]
		if oc.kind == chunkMixed {
			sc.setMixedFrom(oc)
		} else {
			sc.kind = oc.kind
		}
	}
}

// Equal reports whether s and o have the same domain and elements.
func (s *ChunkedBitSet[T]) Equal(o *ChunkedBitSet[T]) bool {
	if s.domainSize != o.domainSize {
		return false
	}
	for i := range s.chunks {
		if !s.chunks[i].equal(&o.chunks[i]) {
			return false
		}
	}
	return true
}

// MixedBitSet is a bit set that is a DenseBitSet for domains of at most
// one chunk and a ChunkedBitSet for larger ones (rustc MixedBitSet).
type MixedBitSet[T Idx] struct {
	large bool
	small DenseBitSet[T]
	big   *ChunkedBitSet[T]
}

// NewMixedBitSet returns an empty set over domainSize elements.
func NewMixedBitSet[T Idx](domainSize int) *MixedBitSet[T] {
	if domainSize <= chunkBits {
		return &MixedBitSet[T]{small: DenseBitSet[T]{domainSize: domainSize, words: make([]uint64, numWords(domainSize))}}
	}
	return &MixedBitSet[T]{large: true, big: NewChunkedBitSet[T](domainSize)}
}

// IsLarge reports whether the set uses the chunked representation.
func (s *MixedBitSet[T]) IsLarge() bool { return s.large }

// DomainSize returns the domain size.
func (s *MixedBitSet[T]) DomainSize() int {
	if s.large {
		return s.big.DomainSize()
	}
	return s.small.DomainSize()
}

// IsEmpty reports whether the set has no elements.
func (s *MixedBitSet[T]) IsEmpty() bool {
	if s.large {
		return s.big.IsEmpty()
	}
	return s.small.IsEmpty()
}

// Count returns the number of elements.
func (s *MixedBitSet[T]) Count() int {
	if s.large {
		return s.big.Count()
	}
	return s.small.Count()
}

// Contains reports whether elem is in the set.
func (s *MixedBitSet[T]) Contains(elem T) bool {
	if s.large {
		return s.big.Contains(elem)
	}
	return s.small.Contains(elem)
}

// Insert adds elem and reports whether the set changed.
func (s *MixedBitSet[T]) Insert(elem T) bool {
	if s.large {
		return s.big.Insert(elem)
	}
	return s.small.Insert(elem)
}

// InsertAll adds the whole domain.
func (s *MixedBitSet[T]) InsertAll() {
	if s.large {
		s.big.InsertAll()
	} else {
		s.small.InsertAll()
	}
}

// Remove deletes elem and reports whether the set changed.
func (s *MixedBitSet[T]) Remove(elem T) bool {
	if s.large {
		return s.big.Remove(elem)
	}
	return s.small.Remove(elem)
}

// Gen inserts elem.
func (s *MixedBitSet[T]) Gen(elem T) { s.Insert(elem) }

// Kill removes elem.
func (s *MixedBitSet[T]) Kill(elem T) { s.Remove(elem) }

// All iterates over the elements in increasing order.
func (s *MixedBitSet[T]) All() iter.Seq[T] {
	if s.large {
		return s.big.All()
	}
	return s.small.All()
}

// Clear removes all elements.
func (s *MixedBitSet[T]) Clear() {
	if s.large {
		s.big.Clear()
	} else {
		s.small.Clear()
	}
}

func (s *MixedBitSet[T]) checkSame(o *MixedBitSet[T]) {
	if s.large != o.large {
		base.Bugf("dataflow: MixedBitSet size mismatch")
	}
}

// Union sets s = s | o and reports whether s changed.
func (s *MixedBitSet[T]) Union(o *MixedBitSet[T]) bool {
	s.checkSame(o)
	if s.large {
		return s.big.Union(o.big)
	}
	return s.small.Union(&o.small)
}

// Subtract sets s = s &^ o and reports whether s changed.
func (s *MixedBitSet[T]) Subtract(o *MixedBitSet[T]) bool {
	s.checkSame(o)
	if s.large {
		return s.big.Subtract(o.big)
	}
	return s.small.Subtract(&o.small)
}

// Join is the lattice join: union.
func (s *MixedBitSet[T]) Join(o *MixedBitSet[T]) bool { return s.Union(o) }

// Clone returns an independent copy.
func (s *MixedBitSet[T]) Clone() *MixedBitSet[T] {
	if s.large {
		return &MixedBitSet[T]{large: true, big: s.big.Clone()}
	}
	return &MixedBitSet[T]{small: *s.small.Clone()}
}

// CloneFrom overwrites s with o, which must have the same representation,
// reusing s's storage.
func (s *MixedBitSet[T]) CloneFrom(o *MixedBitSet[T]) {
	s.checkSame(o)
	if s.large {
		s.big.CloneFrom(o.big)
	} else {
		s.small.CloneFrom(&o.small)
	}
}

// Equal reports whether s and o have the same domain and elements.
func (s *MixedBitSet[T]) Equal(o *MixedBitSet[T]) bool {
	if s.large != o.large {
		return false
	}
	if s.large {
		return s.big.Equal(o.big)
	}
	return s.small.Equal(&o.small)
}
