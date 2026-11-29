package mir

import (
	"sync"
	"testing"

	"cmd/compile/internal/rust/ty"
)

func TestPlaceInterning(t *testing.T) {
	a := NewPlace(1, DerefElem, FieldElem(2, ty.Types.U8), IndexElem(3))
	b := PlaceFromLocal(1).Deref().ProjectDeeper(FieldElem(2, ty.Types.U8)).ProjectDeeper(IndexElem(3))
	if a != b {
		t.Fatalf("equal places are not ==")
	}
	m := map[Place]int{a: 1}
	if m[b] != 1 {
		t.Errorf("map lookup")
	}
	if NewPlace(1, DerefElem, FieldElem(2, ty.Types.I8)) == NewPlace(1, DerefElem, FieldElem(2, ty.Types.U8)) {
		t.Errorf("different field types interned together")
	}
	if !a.IsIndirect() || a.IsStableOffset() || !a.IsIndirectFirstProjection() {
		t.Errorf("indirect/stable offset")
	}
	if _, ok := a.AsLocal(); ok {
		t.Errorf("AsLocal of projected place")
	}
	if l, ok := PlaceFromLocal(1).Deref().LocalOrDerefLocal(); !ok || l != 1 {
		t.Errorf("LocalOrDerefLocal")
	}
	base, last, ok := a.LastProjection()
	if !ok || last != IndexElem(3) || base != NewPlace(1, DerefElem, FieldElem(2, ty.Types.U8)) {
		t.Errorf("LastProjection")
	}
	if !base.IsPrefixOf(a) || a.IsPrefixOf(base) || !PlaceFromLocal(1).IsPrefixOf(a) || PlaceFromLocal(2).IsPrefixOf(a) {
		t.Errorf("IsPrefixOf")
	}
	var bases []Place
	var elems []PlaceElem
	a.IterProjections(func(b Place, e PlaceElem) bool {
		bases = append(bases, b)
		elems = append(elems, e)
		return true
	})
	if len(bases) != 3 || bases[0] != PlaceFromLocal(1) || bases[2] != base || elems[1].Field() != 2 {
		t.Errorf("IterProjections %v", bases)
	}
	if ls := a.AccessedLocals(); len(ls) != 2 || ls[1] != 3 {
		t.Errorf("AccessedLocals %v", ls)
	}
	if r := a.AsRef(); r.ToPlace() != a || !base.AsRef().IsPrefixOf(r) {
		t.Errorf("PlaceRef round trip")
	}
	if a.Projection.Prefix(1) != NewProjection(DerefElem) {
		t.Errorf("Prefix")
	}
}

func TestPlaceInterningConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	res := make([]Place, 16)
	for i := range res {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res[i] = NewPlace(4, DowncastElem("Some", 1), FieldElem(0, ty.Types.Bool), SubsliceElem(1, 2, true))
		}()
	}
	wg.Wait()
	for _, p := range res[1:] {
		if p != res[0] {
			t.Fatalf("concurrent interning produced distinct places")
		}
	}
}
