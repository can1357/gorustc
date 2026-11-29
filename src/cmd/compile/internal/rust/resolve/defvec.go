package resolve

import (
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// defVec is a table indexed by DefIndex that later definitions can extend
// while earlier entries are read concurrently: the crate's tables are
// complete when its eager phase ends, but forcing a lazy body afterwards
// (F1c) adds the body's definitions while other goroutines read.
//
// Writers are serialized by the caller (the crate's eager phase, then the
// body-forcing lock). An entry is published to readers by whatever hands
// out its DefId (the eager phase's end, a body unit's completion), so a
// reader never reads an entry concurrently with its write; growing the
// chunk directory is the only shared mutation, done with atomic pointers.
type defVec[T any] struct {
	dir atomic.Pointer[[]*defChunk[T]]
}

const defChunkBits = 10

type defChunk[T any] struct {
	v [1 << defChunkBits]T
}

// get returns the entry of i (the zero value if never set).
func (t *defVec[T]) get(i base.DefIndex) T {
	var zero T
	d := t.dir.Load()
	if d == nil {
		return zero
	}
	c := int(i >> defChunkBits)
	if c >= len(*d) || (*d)[c] == nil {
		return zero
	}
	return (*d)[c].v[i&(1<<defChunkBits-1)]
}

// set stores v as the entry of i.
func (t *defVec[T]) set(i base.DefIndex, v T) {
	*t.slot(i) = v
}

// slot returns the entry of i for in-place updates, allocating it.
func (t *defVec[T]) slot(i base.DefIndex) *T {
	c := int(i >> defChunkBits)
	d := t.dir.Load()
	if d == nil || c >= len(*d) {
		var old []*defChunk[T]
		if d != nil {
			old = *d
		}
		n := make([]*defChunk[T], max(c+1, 2*len(old)))
		copy(n, old)
		d = &n
		t.dir.Store(d)
	}
	ch := (*d)[c]
	if ch == nil {
		ch = new(defChunk[T])
		// The directory slice is only replaced, never written in place
		// once published, except for filling a nil chunk slot: publish
		// a copy so concurrent readers see either nil or the chunk.
		n := append([]*defChunk[T](nil), *d...)
		n[c] = ch
		t.dir.Store(&n)
	}
	return &ch.v[i&(1<<defChunkBits-1)]
}

// forEach calls f for every DefIndex below n whose entry satisfies ok.
func (t *defVec[T]) forEach(n int, ok func(T) bool, f func(base.DefIndex, T)) {
	d := t.dir.Load()
	if d == nil {
		return
	}
	for c, ch := range *d {
		if ch == nil {
			continue
		}
		for j := range ch.v {
			i := c<<defChunkBits | j
			if i >= n {
				return
			}
			if ok(ch.v[j]) {
				f(base.DefIndex(i), ch.v[j])
			}
		}
	}
}

// visEntry is a recorded visibility.
type visEntry struct {
	vis ty.Visibility
	set bool
}

// crateEntry is an `extern crate` item's crate.
type crateEntry struct {
	c  base.CrateNum
	ok bool
}
