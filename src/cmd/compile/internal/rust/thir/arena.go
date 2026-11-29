package thir

// Per-body allocation (perf design R4). THIR is transient: it lives from
// thir_body until MIR building of the body is done. Its nodes are kept in
// the index-based slices of Thir, and the variant structs of expressions,
// statements and patterns, which the ExprKind/StmtKind/PatKind interfaces
// point to, are carved out of chunks (Slab) instead of being allocated one
// by one. The builder sizes the slices and the first chunks from the
// node counts of the HIR body, using buffers embedded in its own state for
// small bodies, so that a typical body is built with a handful of
// allocations. Everything is released together when the Thir becomes
// garbage.

// Slab hands out pointers to values of type T carved from chunks. A Slab
// is not safe for concurrent use; the zero value is ready (it starts with
// small chunks that double).
type Slab[T any] struct{ chunk []T }

const (
	minSlabChunk = 4
	maxSlabChunk = 4096
)

// Init makes the first chunk hold n values: buf (whose contents are
// overwritten) if n fits its capacity, else a new array of exactly n.
func (s *Slab[T]) Init(buf []T, n int) { s.chunk = Buffer(buf, n) }

// New returns a pointer to a copy of v.
func (s *Slab[T]) New(v T) *T {
	if len(s.chunk) == cap(s.chunk) {
		s.chunk = make([]T, 0, nextChunk(cap(s.chunk)))
	}
	s.chunk = append(s.chunk, v)
	return &s.chunk[len(s.chunk)-1]
}

func nextChunk(c int) int { return min(max(2*c, minSlabChunk), maxSlabChunk) }

// ListSlab hands out slices of T carved from chunks. Each returned slice
// has its capacity equal to its length, so appending to it copies instead
// of overwriting a neighbour. The zero value is ready.
type ListSlab[T any] struct{ chunk []T }

// Init makes the first chunk hold n elements, in buf if it fits.
func (s *ListSlab[T]) Init(buf []T, n int) { s.chunk = Buffer(buf, n) }

// Make returns a zeroed slice of n elements (nil for n == 0).
func (s *ListSlab[T]) Make(n int) []T {
	if n == 0 {
		return nil
	}
	if cap(s.chunk)-len(s.chunk) < n {
		c := nextChunk(cap(s.chunk))
		if n > c/2 {
			// Large lists get their own allocation.
			return make([]T, n)
		}
		s.chunk = make([]T, 0, c)
	}
	l := len(s.chunk)
	s.chunk = s.chunk[:l+n]
	clear(s.chunk[l:])
	return s.chunk[l : l+n : l+n]
}

// Buffer returns an empty slice with room for n elements: buf if n fits
// its capacity, else a new array of capacity n.
func Buffer[T any](buf []T, n int) []T {
	if n <= cap(buf) {
		return buf[:0]
	}
	return make([]T, 0, n)
}
