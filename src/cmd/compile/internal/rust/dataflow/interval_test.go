package dataflow

import (
	"fmt"
	"strings"
	"testing"
)

func intervalsString(s *IntervalSet[uint32]) string {
	var sb strings.Builder
	s.Intervals(func(a, b uint32) bool {
		fmt.Fprintf(&sb, "[%d,%d]", a, b)
		return true
	})
	return sb.String()
}

// TestIntervalSetInsertRange checks merging of overlapping and adjacent
// ranges (rustc interval tests).
func TestIntervalSetInsertRange(t *testing.T) {
	s := NewIntervalSet[uint32](100)
	steps := []struct {
		lo, hi uint32
		grew   bool
		want   string
	}{
		{10, 20, true, "[10,20]"},
		{30, 40, true, "[10,20][30,40]"},
		{0, 5, true, "[0,5][10,20][30,40]"},
		{12, 15, false, "[0,5][10,20][30,40]"},
		{21, 21, true, "[0,5][10,21][30,40]"},
		{6, 9, true, "[0,21][30,40]"},
		{25, 50, true, "[0,21][25,50]"},
		{60, 70, true, "[0,21][25,50][60,70]"},
		{22, 59, true, "[0,70]"},
		{5, 3, false, "[0,70]"},
	}
	for _, st := range steps {
		if got := s.InsertRange(st.lo, st.hi); got != st.grew {
			t.Errorf("InsertRange(%d,%d) = %v, want %v", st.lo, st.hi, got, st.grew)
		}
		if got := intervalsString(&s); got != st.want {
			t.Fatalf("after InsertRange(%d,%d): %s, want %s", st.lo, st.hi, got, st.want)
		}
	}
}

// TestIntervalSetQueries covers Append/AppendRange coalescing, Contains,
// IntersectsRange, Disjoint and Union.
func TestIntervalSetQueries(t *testing.T) {
	a := NewIntervalSet[uint32](100)
	a.Append(1)
	a.Append(2)
	a.AppendRange(3, 5)
	a.AppendRange(8, 9)
	a.Append(9)
	a.AppendRange(20, 19)
	if got := intervalsString(&a); got != "[1,5][8,9]" {
		t.Fatalf("appends: %s", got)
	}
	for p, want := range map[uint32]bool{0: false, 1: true, 5: true, 6: false, 8: true, 9: true, 10: false} {
		if a.Contains(p) != want {
			t.Errorf("Contains(%d) = %v", p, !want)
		}
	}
	if !a.IntersectsRange(6, 8) || a.IntersectsRange(6, 7) || a.IntersectsRange(10, 50) {
		t.Errorf("IntersectsRange wrong on %s", intervalsString(&a))
	}
	b := NewIntervalSet[uint32](100)
	b.InsertRange(6, 7)
	b.InsertRange(10, 30)
	if !a.Disjoint(&b) || !b.Disjoint(&a) {
		t.Errorf("%s and %s should be disjoint", intervalsString(&a), intervalsString(&b))
	}
	if !b.Union(&a) || intervalsString(&b) != "[1,30]" {
		t.Errorf("union: %s", intervalsString(&b))
	}
	if a.Disjoint(&b) {
		t.Errorf("%s and %s should intersect", intervalsString(&a), intervalsString(&b))
	}

	m := NewSparseIntervalMatrix[uint32, uint32](100)
	if !m.DisjointRows(0, 3) || m.Row(3) != nil {
		t.Errorf("missing rows must be empty")
	}
	m.AppendRange(2, 4, 6)
	m.Append(0, 7)
	if !m.DisjointRows(0, 2) || m.Contains(1, 5) || !m.Contains(2, 5) {
		t.Errorf("matrix rows wrong")
	}
	m.UnionRows(2, 0)
	m.ClearRow(2)
	if got := intervalsString(m.Row(0)); got != "[4,7]" || !m.Row(2).IsEmpty() {
		t.Errorf("UnionRows/ClearRow: row 0 = %s", got)
	}
}
