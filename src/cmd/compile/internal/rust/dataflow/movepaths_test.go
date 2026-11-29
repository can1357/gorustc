package dataflow

import (
	"slices"
	"testing"

	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// TestGatherMoves checks the move path tree, moves and inits for nested
// field projections, Box derefs (direct and through a deref temp), array
// ConstantIndex and Subslice moves, unions, a type with a Drop impl, a
// reference, and an enum downcast.
func TestGatherMoves(t *testing.T) {
	e := newTestEnv(t)
	i32 := ty.Types.I32
	bi := e.boxOf(i32)
	tup := ty.NewTup(bi, bi)
	sDef := e.adt("S", ty.AdtStruct, 0, fieldsV("S", "a", "b"))
	sTy := ty.NewAdt(sDef, ty.GenericArgs{})
	dDef := e.adt("D", ty.AdtStruct, 0, fieldsV("D", "f"))
	e.dtors[dDef.Did] = true
	dTy := ty.NewAdt(dDef, ty.GenericArgs{})
	uTy := ty.NewAdt(e.adt("U", ty.AdtUnion, 0, fieldsV("U", "x", "y")), ty.GenericArgs{})
	eTy := ty.NewAdt(e.adt("E", ty.AdtEnum, 0, fieldsV("A", "0"), fieldsV("B", "0", "1"), fieldsV("C")), ty.GenericArgs{})
	inner := ty.NewTup(bi, i32)
	boxInner := e.boxOf(inner)

	locals := []*ty.Ty{
		ty.Types.Unit,            // _0
		sTy,                      // _1 arg
		e.boxOf(sTy),             // _2
		ty.NewArrayUsize(bi, 4),  // _3
		bi,                       // _4
		dTy,                      // _5
		uTy,                      // _6
		ty.NewRef(sTy, ty.Immut), // _7
		eTy,                      // _8
		i32,                      // _9
		ty.NewArrayUsize(bi, 2),  // _10
		boxInner,                 // _11 deref temp
		ty.NewTup(boxInner, i32), // _12
	}
	b := body(1, locals, blk(ret(),
		assign(pl(4), use(mv(pl(1, fld(1, tup), fld(0, bi))))),             // 0
		assign(pl(4), use(mv(pl(2, mir.DerefElem, fld(0, bi))))),           // 1
		assign(pl(4), use(mv(pl(3, mir.ConstantIndexElem(1, 4, false))))),  // 2
		assign(pl(10), use(mv(pl(3, mir.SubsliceElem(2, 4, false))))),      // 3
		assign(pl(4), use(mv(pl(5, fld(0, bi))))),                          // 4
		assign(pl(4), use(mv(pl(6, fld(0, bi))))),                          // 5
		assign(pl(4), use(mv(pl(7, mir.DerefElem, fld(0, bi))))),           // 6
		assign(pl(4), use(mv(pl(8, down(0), fld(0, bi))))),                 // 7
		assign(pl(6, fld(1, bi)), use(mv(pl(4)))),                          // 8
		assign(pl(11), &mir.CopyForDeref{Place: pl(12, fld(0, boxInner))}), // 9
		assign(pl(4), use(mv(pl(11, mir.DerefElem, fld(0, bi))))),          // 10
	))
	b.LocalDecls[11].Info.Kind = mir.LocalDerefTemp
	md := GatherMoves(b, e.tcx, droppy)

	wantPaths := []struct {
		place  mir.Place
		parent MovePathIndex
	}{
		{pl(1), NoMovePath},  // 0
		{pl(2), NoMovePath},  // 1
		{pl(3), NoMovePath},  // 2
		{pl(4), NoMovePath},  // 3
		{pl(5), NoMovePath},  // 4
		{pl(6), NoMovePath},  // 5
		{pl(8), NoMovePath},  // 6
		{pl(10), NoMovePath}, // 7
		{pl(12), NoMovePath}, // 8
		{pl(1, fld(1, tup)), 0},
		{pl(1, fld(1, tup), fld(0, bi)), 9},
		{pl(2, mir.DerefElem), 1},
		{pl(2, mir.DerefElem, fld(0, bi)), 11},
		{pl(3, mir.ConstantIndexElem(1, 4, false)), 2},
		{pl(3, mir.ConstantIndexElem(2, 4, false)), 2},
		{pl(3, mir.ConstantIndexElem(3, 4, false)), 2},
		{pl(8, down(0)), 6},
		{pl(8, down(0), fld(0, bi)), 16},
		{pl(12, fld(0, boxInner)), 8},
		{pl(11, mir.DerefElem), 18},
		{pl(11, mir.DerefElem, fld(0, bi)), 19},
	}
	if len(md.MovePaths) != len(wantPaths) {
		t.Fatalf("got %d move paths, want %d: %v", len(md.MovePaths), len(wantPaths), md.MovePaths)
	}
	for i, w := range wantPaths {
		p := md.MovePaths[i]
		if p.Place != w.place || p.Parent != w.parent {
			t.Errorf("mp%d = {%v parent %d}, want {%v parent %d}", i, p.Place.AsRef(), p.Parent, w.place.AsRef(), w.parent)
		}
	}
	children := func(mpi MovePathIndex) []MovePathIndex {
		var out []MovePathIndex
		for c := range md.MovePaths[mpi].Children(md.MovePaths) {
			out = append(out, c)
		}
		return out
	}
	// A new child becomes the first child.
	if got := children(2); !slices.Equal(got, mps(15, 14, 13)) {
		t.Errorf("children(mp2) = %v", got)
	}
	if got := children(0); !slices.Equal(got, mps(9)) {
		t.Errorf("children(mp0) = %v", got)
	}
	if got := children(5); len(got) != 0 {
		t.Errorf("union got children %v", got)
	}
	var parents []MovePathIndex
	for p := range md.MovePaths[20].Parents(md.MovePaths) {
		parents = append(parents, p)
	}
	if !slices.Equal(parents, mps(19, 18, 8)) {
		t.Errorf("parents(mp20) = %v", parents)
	}

	wantMoves := []MoveOut{
		{10, loc(0, 0)}, {12, loc(0, 1)}, {13, loc(0, 2)}, {14, loc(0, 3)}, {15, loc(0, 3)},
		{5, loc(0, 5)}, {17, loc(0, 7)}, {3, loc(0, 8)}, {20, loc(0, 10)},
	}
	if !slices.Equal(md.MoveOuts, wantMoves) {
		t.Errorf("moves = %v, want %v", md.MoveOuts, wantMoves)
	}
	if got := md.LocMap.Get(loc(0, 3)); !slices.Equal(got, []MoveOutIndex{3, 4}) {
		t.Errorf("LocMap[bb0[3]] = %v", got)
	}
	if got := md.LocMap.Get(loc(0, 4)); len(got) != 0 {
		t.Errorf("move out of a Drop type recorded: %v", got)
	}
	if got := md.PathMap[3]; !slices.Equal(got, []MoveOutIndex{7}) {
		t.Errorf("PathMap[mp3] = %v", got)
	}

	wantInits := []Init{
		{Path: 0, Kind: InitDeep, Location: InitLocation{IsArgument: true, Local: 1}},
	}
	for _, i := range []int{0, 1, 2} {
		wantInits = append(wantInits, Init{Path: 3, Kind: InitDeep, Location: InitLocation{Location: loc(0, i)}})
	}
	wantInits = append(wantInits, Init{Path: 7, Kind: InitDeep, Location: InitLocation{Location: loc(0, 3)}})
	for _, i := range []int{4, 5, 6, 7} {
		wantInits = append(wantInits, Init{Path: 3, Kind: InitDeep, Location: InitLocation{Location: loc(0, i)}})
	}
	// The assignment to a union field initializes the union.
	wantInits = append(wantInits, Init{Path: 5, Kind: InitDeep, Location: InitLocation{Location: loc(0, 8)}})
	wantInits = append(wantInits, Init{Path: 3, Kind: InitDeep, Location: InitLocation{Location: loc(0, 10)}})
	if !slices.Equal(md.Inits, wantInits) {
		t.Errorf("inits = %v\nwant %v", md.Inits, wantInits)
	}
	if got := md.InitLocMap.Get(loc(0, 8)); !slices.Equal(got, []InitIndex{9}) {
		t.Errorf("InitLocMap[bb0[8]] = %v", got)
	}
	if got := md.InitLocMap.Get(loc(0, 9)); len(got) != 0 {
		t.Errorf("CopyForDeref recorded an init: %v", got)
	}

	lookups := []struct {
		place mir.Place
		want  LookupResult
	}{
		{pl(1, fld(1, tup), fld(0, bi)), LookupResult{true, 10}},
		{pl(1, fld(0, bi)), LookupResult{false, 0}},
		{pl(9), LookupResult{false, NoMovePath}},
		{pl(7, mir.DerefElem), LookupResult{false, NoMovePath}},
		{pl(3, mir.SubsliceElem(2, 4, false)), LookupResult{false, 2}},
		{pl(3, mir.ConstantIndexElem(1, 4, true)), LookupResult{false, 2}},
		{pl(3, mir.ConstantIndexElem(3, 4, false)), LookupResult{true, 15}},
		{pl(11, mir.DerefElem, fld(0, bi)), LookupResult{true, 20}},
		{pl(11, mir.DerefElem), LookupResult{true, 19}},
		{pl(8, down(1)), LookupResult{false, 6}},
	}
	for _, l := range lookups {
		if got := md.RevLookup.Find(l.place.AsRef()); got != l.want {
			t.Errorf("Find(%v) = %+v, want %+v", l.place.AsRef(), got, l.want)
		}
	}
	if got := md.RevLookup.FindLocal(11); got != 8 {
		t.Errorf("deref temp local maps to %v, want mp8", got)
	}
	if got := md.BaseLocal(20); got != 12 {
		t.Errorf("BaseLocal(mp20) = %v", got)
	}

	var visited []MovePathIndex
	OnAllChildrenBits(md, 8, func(m MovePathIndex) { visited = append(visited, m) })
	if !slices.Equal(visited, mps(8, 18, 19, 20)) {
		t.Errorf("OnAllChildrenBits(mp8) = %v", visited)
	}
	if c, ok := MovePathChildrenMatching(md, 2, func(e mir.PlaceElem) bool {
		return e.Kind == mir.ProjConstantIndex && e.Offset == 1
	}); !ok || c != 13 {
		t.Errorf("MovePathChildrenMatching(mp2, [1]) = %v %v", c, ok)
	}
	if d, ok := md.FindInMovePathOrItsDescendants(1, func(m MovePathIndex) bool { return m == 12 }); !ok || d != 12 {
		t.Errorf("FindInMovePathOrItsDescendants = %v %v", d, ok)
	}

	type effect struct {
		mpi MovePathIndex
		s   DropFlagState
	}
	var effects []effect
	DropFlagEffectsForLocation(b, md, loc(0, 3), func(m MovePathIndex, s DropFlagState) { effects = append(effects, effect{m, s}) })
	if want := []effect{{14, Absent}, {15, Absent}, {7, Present}}; !slices.Equal(effects, want) {
		t.Errorf("DropFlagEffectsForLocation(bb0[3]) = %v, want %v", effects, want)
	}
	effects = nil
	DropFlagEffectsForFunctionEntry(b, md, func(m MovePathIndex, s DropFlagState) { effects = append(effects, effect{m, s}) })
	if want := []effect{{0, Present}, {9, Present}, {10, Present}}; !slices.Equal(effects, want) {
		t.Errorf("DropFlagEffectsForFunctionEntry = %v, want %v", effects, want)
	}
}
