package mir

import (
	"encoding/binary"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

func TestInitMaskRuns(t *testing.T) {
	m := NewInitMask(200, false)
	m.SetRange(10, 20, true)
	m.SetRange(130, 200, true)
	type run struct {
		s, e uint64
		init bool
	}
	var got []run
	m.Runs(0, 200, func(s, e uint64, init bool) bool { got = append(got, run{s, e, init}); return true })
	want := []run{{0, 10, false}, {10, 20, true}, {20, 130, false}, {130, 200, true}}
	if len(got) != len(want) {
		t.Fatalf("runs %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("run %d = %v, want %v", i, got[i], want[i])
		}
	}
	if ok, s, e := m.IsRangeInit(12, 140); ok || s != 20 || e != 130 {
		t.Errorf("IsRangeInit = %v %d %d", ok, s, e)
	}
	if ok, _, _ := m.IsRangeInit(130, 200); !ok {
		t.Errorf("tail not init")
	}
	u := NewInitMask(8, true)
	u.SetRange(0, 8, true)
	if u.blocks != nil || !u.Get(7) {
		t.Errorf("uniform mask materialized")
	}
}

func TestAllocationProvenanceIteration(t *testing.T) {
	a := NewAllocation(40, 8, true, ty.Immut)
	p1, p2, p3 := ProvenanceOf(3), ProvenanceOf(9).AsImmutable(), ProvenanceOf(4)
	binary.LittleEndian.PutUint64(a.Bytes[24:], 16)
	a.Provenance.InsertPtr(24, p2)
	binary.LittleEndian.PutUint64(a.Bytes[0:], 0)
	a.Provenance.InsertPtr(0, p1)
	binary.LittleEndian.PutUint64(a.Bytes[8:], 4)
	a.Provenance.InsertPtr(8, p3)
	type rel struct {
		off    uint64
		prov   CtfeProvenance
		addend uint64
	}
	var got []rel
	a.RelocationIter(func(off uint64, prov CtfeProvenance, addend uint64) { got = append(got, rel{off, prov, addend}) })
	want := []rel{{0, p1, 0}, {8, p3, 4}, {24, p2, 16}}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Errorf("relocations %v", got)
	}
	if got[2].prov.AllocId() != 9 || !got[2].prov.Immutable() || !got[2].prov.SharedRef() {
		t.Errorf("provenance flags")
	}
	if r := a.Provenance.RangePtrs(10, 20); len(r) != 1 || r[0].Offset != 8 {
		t.Errorf("RangePtrs(10,20) = %v", r)
	}
	if r := a.Provenance.RangePtrs(16, 24); len(r) != 0 {
		t.Errorf("RangePtrs(16,24) = %v", r)
	}
	if r := a.Provenance.RangePtrs(0, 40); len(r) != 3 {
		t.Errorf("RangePtrs(0,40) = %v", r)
	}
	if p, ok := a.Provenance.GetPtr(8); !ok || p != p3 {
		t.Errorf("GetPtr")
	}
	c := a.Clone()
	c.Provenance.InsertPtr(32, p1)
	if len(a.Provenance.Ptrs) != 3 {
		t.Errorf("clone shares provenance")
	}
}

func TestAllocMapDedupConcurrent(t *testing.T) {
	m := NewAllocMap()
	inst := ty.NewInstance(base.DefId{Krate: 1, Index: 2}, ty.GenericArgs{})
	other := ty.NewInstance(base.DefId{Krate: 1, Index: 3}, ty.GenericArgs{})
	static := base.DefId{Krate: 0, Index: 5}
	const n = 32
	ids := make([][5]AllocId, n)
	var wg sync.WaitGroup
	for g := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids[g][0] = m.ReserveAndSetFnAlloc(inst, 0)
			ids[g][1] = m.ReserveAndSetFnAlloc(other, 0)
			ids[g][2] = m.ReserveAndSetStaticAlloc(static)
			ids[g][3] = m.ReserveAndSetMemoryDedup(AllocationFromBytes([]byte("hello"), 1, ty.Immut), 0)
			ids[g][4] = m.ReserveAndSetMemoryAlloc(AllocationFromBytes([]byte("hello"), 1, ty.Immut))
		}()
	}
	wg.Wait()
	seen := map[AllocId]bool{}
	for g := range n {
		for k := range 4 {
			if ids[g][k] != ids[0][k] {
				t.Fatalf("goroutine %d got id %v for kind %d, want %v", g, ids[g][k], k, ids[0][k])
			}
		}
		if seen[ids[g][4]] {
			t.Errorf("non-dedup memory alloc id reused")
		}
		seen[ids[g][4]] = true
	}
	if ids[0][0] == ids[0][1] {
		t.Errorf("distinct functions share an id")
	}
	if m.ReserveAndSetFnAlloc(inst, 1) == ids[0][0] {
		t.Errorf("salt ignored")
	}
	a := m.Get(ids[0][2])
	if a.Kind != GlobalStatic || a.Def != static {
		t.Errorf("static alloc %v", a)
	}
	mem := m.Get(ids[0][3]).Memory
	if mem != m.Get(ids[5][4]).Memory {
		t.Errorf("equal memory not interned")
	}
	if _, ok := m.TryGet(AllocId(1 << 40)); ok {
		t.Errorf("dangling id found")
	}
	id := m.Reserve()
	m.SetNestedStatic(id, static)
	if m.Get(id).Kind != GlobalStatic {
		t.Errorf("nested static")
	}
}

func TestScalarsAndConstValues(t *testing.T) {
	s := ScalarFromUint(base.U128From64(300), 2)
	if b, ok := s.TryToBits(2); !ok || b.Lo != 300 {
		t.Errorf("TryToBits")
	}
	if _, ok := s.TryToBits(4); ok {
		t.Errorf("size mismatch accepted")
	}
	if v, ok := ConstValueFromBool(true).TryToBool(); !ok || !v {
		t.Errorf("bool")
	}
	if v, ok := ConstValueFromTargetUsize(7).TryToTargetUsize(); !ok || v != 7 {
		t.Errorf("usize")
	}
	p := ScalarFromPointer(Pointer{Prov: ProvenanceOf(2), Offset: 4})
	if !p.IsPtr || p.Size() != 8 || p.ToPointer().Offset != 4 {
		t.Errorf("pointer scalar")
	}
	if ScalarFromPointer(Pointer{Offset: 9}).IsPtr {
		t.Errorf("provenance-free pointer must be an integer")
	}
	neg := ScalarFromInt128(base.U128FromI64(-1), 1)
	if neg.Int.Data().Lo != 0xff {
		t.Errorf("signed scalar")
	}
	c := UsizeConst(3)
	if b, ok := c.TryToBits(8); !ok || b.Lo != 3 || c.IsRequiredConst() {
		t.Errorf("usize const")
	}
	u := UnevaluatedOf(UnevaluatedConst{Def: base.DefId{Index: 4}, Promoted: SomePromoted(0)}, ty.Types.I32)
	if !u.IsRequiredConst() {
		t.Errorf("unevaluated const not required")
	}
	if pr, ok := u.Uneval.Promoted.Get(); !ok || pr != 0 {
		t.Errorf("promoted")
	}
	if e := (&ErrorHandled{Kind: TooGeneric}).WithSpan(base.Span{Lo: 1, Hi: 2}); e.Span.Lo != 1 {
		t.Errorf("WithSpan")
	}
	var nilErr *ErrorHandled
	if nilErr.WithSpan(base.Span{Lo: 1}) != nil {
		t.Errorf("WithSpan on nil")
	}
}
