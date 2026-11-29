package dataflow

import (
	"testing"

	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

func TestDenseLocationMap(t *testing.T) {
	i32 := ty.Types.I32
	b := body(0, []*ty.Ty{i32, i32},
		blk(gotoT(1), storageLive(1), storageDead(1)),
		blk(gotoT(2)),
		blk(ret(), storageLive(1)))
	m := NewDenseLocationMap(b)
	if m.NumPoints() != 6 {
		t.Fatalf("NumPoints = %d, want 6", m.NumPoints())
	}
	for p := PointIndex(0); int(p) < m.NumPoints(); p++ {
		if got := m.PointFromLocation(m.ToLocation(p)); got != p {
			t.Errorf("round trip of %d = %d", p, got)
		}
	}
	checks := []struct {
		got, want PointIndex
		what      string
	}{
		{m.EntryPoint(0), 0, "EntryPoint(bb0)"},
		{m.EntryPoint(1), 3, "EntryPoint(bb1)"},
		{m.EntryPoint(2), 4, "EntryPoint(bb2)"},
		{m.Terminator(0), 2, "Terminator(bb0)"},
		{m.Terminator(1), 3, "Terminator(bb1)"},
		{m.Terminator(2), 5, "Terminator(bb2)"},
		{m.ToBlockStart(5), 4, "ToBlockStart(5)"},
		{m.ToBlockStart(2), 0, "ToBlockStart(2)"},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %d, want %d", c.what, c.got, c.want)
		}
	}
	if l := m.ToLocation(5); l != loc(2, 1) {
		t.Errorf("ToLocation(5) = %v", l)
	}
	if !m.PointInRange(5) || m.PointInRange(6) {
		t.Errorf("PointInRange wrong")
	}
}

func TestDebuginfoLocals(t *testing.T) {
	i32 := ty.Types.I32
	arr := ty.NewArrayUsize(i32, 4)
	b := body(0, []*ty.Ty{i32, arr, ty.Types.Usize, i32}, blk(ret()))
	b.VarDebugInfo = []mir.VarDebugInfo{
		{Name: "a", Place: pl(1, mir.IndexElem(2))},
		{Name: "c", Const: &mir.ConstOperand{}},
	}
	checkSet(t, "debuginfo locals", DebuginfoLocals(b).All(), lcl(1, 2))
}

func TestExcludedLocals(t *testing.T) {
	i32 := ty.Types.I32
	tup := ty.NewTup(i32, i32)
	ref := ty.NewRef(i32, ty.Immut)
	b := body(0, []*ty.Ty{i32, tup, ref, ref, i32, i32},
		blk(ret(),
			// &(_1.0): excludes _1.
			assign(pl(2), &mir.Ref{Kind: mir.BorrowShared, Place: pl(1, fld(0, i32))}),
			// &(*_2): indirect, excludes nothing.
			assign(pl(3), &mir.Ref{Kind: mir.BorrowShared, Place: pl(2, mir.DerefElem)}),
			// &raw const _4: excludes _4.
			assign(pl(3), &mir.RawPtr{Kind: mir.RawPtrConst, Place: pl(4)}),
			// _0 = copy _5: a plain use.
			assign(pl(0), use(cp(pl(5))))))
	checkSet(t, "excluded locals", ExcludedLocals(b).All(), lcl(1, 4))
}

func TestIterFieldsTuple(t *testing.T) {
	e := newTestEnv(t)
	i32, u8 := ty.Types.I32, ty.Types.U8
	type field struct {
		variant    mir.VariantIdx
		hasVariant bool
		field      mir.FieldIdx
		ty         *ty.Ty
	}
	var got []field
	IterFields(e.tcx, ty.TypingEnv{}, ty.NewTup(i32, u8), func(v mir.VariantIdx, hv bool, f mir.FieldIdx, ft *ty.Ty) {
		got = append(got, field{v, hv, f, ft})
	})
	want := []field{{0, false, 0, i32}, {0, false, 1, u8}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("tuple fields = %v, want %v", got, want)
	}
	got = nil
	IterFields(e.tcx, ty.TypingEnv{}, i32, func(v mir.VariantIdx, hv bool, f mir.FieldIdx, ft *ty.Ty) {
		got = append(got, field{v, hv, f, ft})
	})
	if len(got) != 0 {
		t.Errorf("scalar fields = %v", got)
	}
}

func TestFlatSetJoin(t *testing.T) {
	bot, top := FlatSet[int]{}, FlatSetTop[int]()
	one, two := FlatSetOf(1), FlatSetOf(2)
	cases := []struct {
		a, b, want FlatSet[int]
		changed    bool
	}{
		{bot, bot, bot, false},
		{bot, one, one, true},
		{one, bot, one, false},
		{one, one, one, false},
		{one, two, top, true},
		{one, top, top, true},
		{top, one, top, false},
		{top, bot, top, false},
	}
	for _, c := range cases {
		got, changed := c.a.Join(c.b)
		if got != c.want || changed != c.changed {
			t.Errorf("%v.Join(%v) = %v, %v; want %v, %v", c.a, c.b, got, changed, c.want, c.changed)
		}
	}
	double := func(v int) FlatSet[int] { return FlatSetOf(2 * v) }
	if FlatAndThen(one, double) != two || FlatAndThen(top, double) != top || FlatAndThen(bot, double) != bot {
		t.Errorf("FlatAndThen wrong")
	}
}

func TestStateJoin(t *testing.T) {
	type V = FlatSet[int]
	un := NewUnreachableState[V]()
	a := NewReachableState[V]()
	a.setValue(1, FlatSetOf(5))
	if !un.Join(a) || !un.Equal(a) {
		t.Fatalf("joining a reachable state into unreachable must copy it")
	}
	if a.Join(NewUnreachableState[V]()) {
		t.Errorf("joining unreachable changed the state")
	}
	b := NewReachableState[V]()
	b.setValue(1, FlatSetOf(6))
	b.setValue(3, FlatSetOf(7))
	c := a.Clone()
	if !c.Join(b) {
		t.Fatalf("join reported no change")
	}
	if c.getValue(1) != FlatSetTop[int]() || c.getValue(3) != FlatSetOf(7) || c.getValue(2) != (V{}) {
		t.Errorf("join = %v", c.values)
	}
	if c.Join(b) {
		t.Errorf("second join changed the state")
	}
	// Trailing bottoms do not make states differ.
	d := a.Clone()
	d.setValue(9, V{})
	e := a.Clone()
	e.setValue(9, FlatSetOf(1))
	e.setValue(9, V{})
	if !d.Equal(a) || !e.Equal(a) {
		t.Errorf("states differing only in bottoms compare unequal")
	}
	var f State[V]
	f.CloneFrom(b)
	if !f.Equal(b) || !f.IsReachable() {
		t.Errorf("CloneFrom wrong")
	}
	f.MakeReachable()
	if f.getValue(1) != (V{}) || !f.IsReachable() {
		t.Errorf("MakeReachable must reset to bottom")
	}
}
