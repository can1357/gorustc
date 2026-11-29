package dataflow

// Port of rustc_index/src/interval.rs (the parts MIR passes use).

import (
	"sort"

	"cmd/compile/internal/rust/base"
)

// interval is an inclusive range [start, end].
type interval struct{ start, end uint32 }

// IntervalSet is a set of indices stored as sorted, non-adjacent inclusive
// intervals (rustc IntervalSet): the end of an interval is at least two
// below the start of the next. It suits sets made of long contiguous runs,
// such as live ranges over program points.
type IntervalSet[I Idx] struct {
	m      []interval
	domain int
}

// NewIntervalSet returns an empty set over indices [0, domain).
func NewIntervalSet[I Idx](domain int) IntervalSet[I] { return IntervalSet[I]{domain: domain} }

// Clear removes every element.
func (s *IntervalSet[I]) Clear() { s.m = s.m[:0] }

// IsEmpty reports whether the set has no element.
func (s *IntervalSet[I]) IsEmpty() bool { return len(s.m) == 0 }

// Intervals calls f with the inclusive bounds of every interval in
// increasing order, stopping when f returns false.
func (s *IntervalSet[I]) Intervals(f func(start, last I) bool) {
	for _, r := range s.m {
		if !f(I(r.start), I(r.end)) {
			return
		}
	}
}

// Insert adds point and reports whether the set grew.
func (s *IntervalSet[I]) Insert(point I) bool { return s.InsertRange(point, point) }

// InsertRange adds the inclusive range [start, end] and reports whether
// the set grew. An empty range (start > end) does nothing.
func (s *IntervalSet[I]) InsertRange(startI, endI I) bool {
	start, end := uint32(startI), uint32(endI)
	if start > end {
		return false
	}
	// The first interval starting non-adjacently after end.
	next := sort.Search(len(s.m), func(i int) bool { return s.m[i].start > end+1 })
	if next == 0 {
		s.m = append(s.m, interval{})
		copy(s.m[1:], s.m)
		s.m[0] = interval{start, end}
		return true
	}
	right := next - 1
	prev := s.m[right]
	if prev.end+1 < start {
		// No overlap: insert after right.
		s.m = append(s.m, interval{})
		copy(s.m[right+2:], s.m[right+1:])
		s.m[right+1] = interval{start, end}
		return true
	}
	if start < prev.start {
		// The first interval ending non-adjacently to start; left <= right.
		left := sort.Search(len(s.m), func(i int) bool { return s.m[i].end+1 >= start })
		s.m[right] = interval{min(s.m[left].start, start), max(prev.end, end)}
		if left != right {
			s.m = append(s.m[:left], s.m[right:]...)
		}
		return true
	}
	if end > prev.end {
		s.m[right].end = end
		return true
	}
	return false
}

// Append adds point, which must not be below any element of the set
// (rustc IntervalSet::append).
func (s *IntervalSet[I]) Append(pointI I) {
	point := uint32(pointI)
	if n := len(s.m); n > 0 {
		last := &s.m[n-1]
		if last.end > point {
			base.Bugf("dataflow: IntervalSet.Append below the last element")
		}
		switch {
		case point == last.end:
		case point == last.end+1:
			last.end = point
		default:
			s.m = append(s.m, interval{point, point})
		}
		return
	}
	s.m = append(s.m, interval{point, point})
}

// AppendRange adds the inclusive range [start, end], whose start must not
// be below any element of the set (rustc IntervalSet::append_range). An
// empty range does nothing.
func (s *IntervalSet[I]) AppendRange(startI, endI I) {
	start, end := uint32(startI), uint32(endI)
	if start > end {
		return
	}
	if n := len(s.m); n > 0 {
		last := &s.m[n-1]
		if last.end > start {
			base.Bugf("dataflow: IntervalSet.AppendRange below the last element")
		}
		if start <= last.end+1 {
			last.end = end
		} else {
			s.m = append(s.m, interval{start, end})
		}
		return
	}
	s.m = append(s.m, interval{start, end})
}

// Contains reports whether needle is in the set.
func (s *IntervalSet[I]) Contains(needleI I) bool {
	needle := uint32(needleI)
	i := sort.Search(len(s.m), func(i int) bool { return s.m[i].start > needle })
	return i > 0 && needle <= s.m[i-1].end
}

// IntersectsRange reports whether any point of the inclusive range
// [start, end] is in the set.
func (s *IntervalSet[I]) IntersectsRange(startI, endI I) bool {
	start, end := uint32(startI), uint32(endI)
	if start > end {
		return false
	}
	i := sort.Search(len(s.m), func(i int) bool { return s.m[i].start > end })
	return i > 0 && start <= s.m[i-1].end
}

// Disjoint reports whether s and o have no element in common.
func (s *IntervalSet[I]) Disjoint(o *IntervalSet[I]) bool {
	i, j := 0, 0
	for i < len(s.m) && j < len(o.m) {
		a, b := s.m[i], o.m[j]
		switch {
		case a.end < b.start:
			i++
		case b.end < a.start:
			j++
		default:
			return false
		}
	}
	return true
}

// Union adds every element of o and reports whether s grew.
func (s *IntervalSet[I]) Union(o *IntervalSet[I]) bool {
	if s.domain != o.domain {
		base.Bugf("dataflow: IntervalSet.Union of different domains")
	}
	if len(s.m) < len(o.m) {
		backup := s.m
		s.m = append([]interval(nil), o.m...)
		grew := false
		for _, r := range backup {
			if s.InsertRange(I(r.start), I(r.end)) {
				grew = true
			}
		}
		return grew
	}
	grew := false
	for _, r := range o.m {
		if s.InsertRange(I(r.start), I(r.end)) {
			grew = true
		}
	}
	return grew
}

// SparseIntervalMatrix is a matrix whose rows are IntervalSets over
// columns [0, columnSize), created on first write (rustc
// SparseIntervalMatrix).
type SparseIntervalMatrix[R, C Idx] struct {
	rows       []IntervalSet[C]
	columnSize int
}

// NewSparseIntervalMatrix returns an empty matrix with columnSize columns.
func NewSparseIntervalMatrix[R, C Idx](columnSize int) *SparseIntervalMatrix[R, C] {
	return &SparseIntervalMatrix[R, C]{columnSize: columnSize}
}

// NumRows returns the number of rows created so far: rows are 0 to
// NumRows()-1 (rustc rows()).
func (m *SparseIntervalMatrix[R, C]) NumRows() int { return len(m.rows) }

// Row returns row r, or nil if it was never created.
func (m *SparseIntervalMatrix[R, C]) Row(r R) *IntervalSet[C] {
	if int(r) >= len(m.rows) {
		return nil
	}
	return &m.rows[r]
}

// ClearRow empties row r if it exists.
func (m *SparseIntervalMatrix[R, C]) ClearRow(r R) {
	if row := m.Row(r); row != nil {
		row.Clear()
	}
}

func (m *SparseIntervalMatrix[R, C]) ensureRow(r R) *IntervalSet[C] {
	for len(m.rows) <= int(r) {
		m.rows = append(m.rows, NewIntervalSet[C](m.columnSize))
	}
	return &m.rows[r]
}

// UnionRows adds row read into row write and reports whether write grew.
func (m *SparseIntervalMatrix[R, C]) UnionRows(read, write R) bool {
	if read == write || m.Row(read) == nil {
		return false
	}
	w := m.ensureRow(write)
	return w.Union(&m.rows[read])
}

// DisjointRows reports whether rows a and b share no column; missing rows
// are empty.
func (m *SparseIntervalMatrix[R, C]) DisjointRows(a, b R) bool {
	ra, rb := m.Row(a), m.Row(b)
	if ra == nil || rb == nil {
		return true
	}
	return ra.Disjoint(rb)
}

// Append adds column point to row r (see IntervalSet.Append).
func (m *SparseIntervalMatrix[R, C]) Append(r R, point C) { m.ensureRow(r).Append(point) }

// AppendRange adds columns [start, end] to row r (see
// IntervalSet.AppendRange).
func (m *SparseIntervalMatrix[R, C]) AppendRange(r R, start, end C) {
	m.ensureRow(r).AppendRange(start, end)
}

// Contains reports whether row r contains column point.
func (m *SparseIntervalMatrix[R, C]) Contains(r R, point C) bool {
	row := m.Row(r)
	return row != nil && row.Contains(point)
}
