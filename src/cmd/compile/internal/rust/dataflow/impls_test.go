package dataflow

import (
	"testing"

	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// initExample is rustc's doc example of the initialized-places analyses:
//
//	fn foo(p: bool) {
//	    let a = S; let mut b = S; let c; let d;
//	    if p { drop(a); b = S; } else { drop(b); d = S; }
//	    c = S;
//	}
//
// with the drop calls unwinding to a cleanup block. Locals: _1 p, _2 a,
// _3 b, _4 c, _5 d, _6 the calls' unit results. Move paths: mp0.._3 are
// a, b, c, d.
func initExample(e *testEnv) *mir.Body {
	s := ty.NewAdt(e.adt("S", ty.AdtStruct, 0, fieldsV("S")), ty.GenericArgs{})
	agg := func() mir.Rvalue {
		return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: s.AdtDef().Did, ActiveField: mir.NoField}}
	}
	u := ty.Types.Unit
	return body(1, []*ty.Ty{u, ty.Types.Bool, s, s, s, s, u},
		blk(switchInt(cp(pl(1)), []uint64{0}, []mir.BasicBlock{2}, 1), // bb0
			assign(pl(2), agg()), assign(pl(3), agg())),
		blk(call(pl(6), 3, 6, mv(pl(2)))),   // bb1
		blk(call(pl(6), 4, 6, mv(pl(3)))),   // bb2
		blk(gotoT(5), assign(pl(3), agg())), // bb3
		blk(gotoT(5), assign(pl(5), agg())), // bb4
		blk(ret(), assign(pl(4), agg())),    // bb5
		cleanup(resume()),                   // bb6
	)
}

func TestInitializedPlacesDiamond(t *testing.T) {
	e := newTestEnv(t)
	b := initExample(e)
	md := GatherMoves(b, e.tcx, droppy)
	if len(md.MovePaths) != 4 {
		t.Fatalf("move paths: %v", md.MovePaths)
	}
	a, bb, c, d := MovePathIndex(0), MovePathIndex(1), MovePathIndex(2), MovePathIndex(3)

	inits := NewMaybeInitializedPlaces(e.tcx, b, md).IterateToFixpoint()
	wantInit := [][]MovePathIndex{
		mps(), mps(a, bb), mps(a, bb), mps(bb), mps(a), mps(a, bb, d), mps(a, bb),
	}
	for i, w := range wantInit {
		checkMaybeInit(t, "maybe-init entry "+mir.BasicBlock(i).String(), inits.EntryStates[i], w)
	}
	cur := inits.Cursor(b)
	cur.SeekToBlockEnd(5)
	checkMaybeInit(t, "maybe-init end bb5", cur.Get(), mps(a, bb, c, d))
	cur.SeekBeforePrimaryEffect(loc(1, 0))
	checkMaybeInit(t, "maybe-init before call bb1", cur.Get(), mps(a, bb))
	cur.SeekAfterPrimaryEffect(loc(1, 0))
	checkMaybeInit(t, "maybe-init after call bb1", cur.Get(), mps(bb))

	uninits := NewMaybeUninitializedPlaces(e.tcx, b, md).IterateToFixpoint()
	all := mps(a, bb, c, d)
	wantUninit := [][]MovePathIndex{
		all, mps(c, d), mps(c, d), mps(a, c, d), mps(bb, c, d), all, all,
	}
	for i, w := range wantUninit {
		checkSet(t, "maybe-uninit entry "+mir.BasicBlock(i).String(), uninits.EntryStates[i].All(), w)
	}
	uc := uninits.Cursor(b)
	uc.SeekToBlockEnd(5)
	checkSet(t, "maybe-uninit end bb5", uc.Get().All(), mps(a, bb, d))

	ever := NewEverInitializedPlaces(b, md).IterateToFixpoint()
	wantEver := [][]mir.Local{
		lcl(1), lcl(1, 2, 3), lcl(1, 2, 3), lcl(1, 2, 3), lcl(1, 2, 3), lcl(1, 2, 3, 5), lcl(1, 2, 3),
	}
	for i, w := range wantEver {
		checkSet(t, "ever-init entry "+mir.BasicBlock(i).String(), ever.EntryStates[i].All(), w)
	}

	dInit := md.Inits[md.InitPathMap[d][0]]
	if !InitReachesLocation(b, 5, dInit, loc(5, 0)) || InitReachesLocation(b, 5, dInit, loc(3, 0)) {
		t.Errorf("InitReachesLocation of d")
	}
}

// TestInitializedPlacesPartialMoveLoop: a tuple argument whose field is
// moved out and re-initialized in a loop, then dropped with an unwind
// edge.
//
//	bb0: goto bb1
//	bb1: switchInt(_3) [0: bb3, otherwise: bb2]
//	bb2: _2 = move (_1.0); (_1.0) = move _2; goto bb1
//	bb3: drop(_1) -> [return: bb4, unwind: bb5]
//	bb4: return
//	bb5: resume
func TestInitializedPlacesPartialMoveLoop(t *testing.T) {
	e := newTestEnv(t)
	bi := e.boxOf(ty.Types.I32)
	tup := ty.NewTup(bi, bi)
	b := body(1, []*ty.Ty{ty.Types.Unit, tup, bi, ty.Types.Bool},
		blk(gotoT(1)),
		blk(switchInt(cp(pl(3)), []uint64{0}, []mir.BasicBlock{3}, 2)),
		blk(gotoT(1), assign(pl(2), use(mv(pl(1, fld(0, bi))))), assign(pl(1, fld(0, bi)), use(mv(pl(2))))),
		blk(drop(pl(1), 4, 5)),
		blk(ret()),
		cleanup(resume()),
	)
	md := GatherMoves(b, e.tcx, droppy)
	// mp0 = _1, mp1 = _2, mp2 = _1.0
	if len(md.MovePaths) != 3 || md.MovePaths[2].Place != pl(1, fld(0, bi)) || md.MovePaths[2].Parent != 0 {
		t.Fatalf("move paths: %v", md.MovePaths)
	}
	inits := NewMaybeInitializedPlaces(e.tcx, b, md).IterateToFixpoint()
	for i, w := range [][]MovePathIndex{mps(0, 2), mps(0, 2), mps(0, 2), mps(0, 2), mps(), mps()} {
		checkMaybeInit(t, "maybe-init entry "+mir.BasicBlock(i).String(), inits.EntryStates[i], w)
	}
	cur := inits.Cursor(b)
	cur.SeekAfterPrimaryEffect(loc(2, 0))
	checkMaybeInit(t, "maybe-init after partial move", cur.Get(), mps(0, 1))
	uninits := NewMaybeUninitializedPlaces(e.tcx, b, md).IterateToFixpoint()
	for i, w := range [][]MovePathIndex{mps(1), mps(1), mps(1), mps(1), mps(0, 1, 2), mps(0, 1, 2)} {
		checkSet(t, "maybe-uninit entry "+mir.BasicBlock(i).String(), uninits.EntryStates[i].All(), w)
	}
	ever := NewEverInitializedPlaces(b, md).IterateToFixpoint()
	// The init of _1.0 is not an init of a local; _2's is.
	checkSet(t, "ever-init entry bb1", ever.EntryStates[1].All(), lcl(1, 2))
}

// TestSkippingUnreachableUnwind: the unwind edge of a drop of a fully
// moved place is not taken with SkippingUnreachableUnwind.
func TestSkippingUnreachableUnwind(t *testing.T) {
	e := newTestEnv(t)
	bi := e.boxOf(ty.Types.I32)
	b := body(1, []*ty.Ty{ty.Types.Unit, bi, bi},
		blk(drop(pl(1), 1, 2), assign(pl(2), use(mv(pl(1))))),
		blk(drop(pl(2), 3, 2)),
		cleanup(resume()),
		blk(ret()),
	)
	md := GatherMoves(b, e.tcx, droppy)
	plain := NewMaybeInitializedPlaces(e.tcx, b, md).IterateToFixpoint()
	checkMaybeInit(t, "plain cleanup entry", plain.EntryStates[2], mps(1))
	a := NewMaybeInitializedPlaces(e.tcx, b, md).SkippingUnreachableUnwind()
	skip := a.IterateToFixpoint()
	// bb0's drop of the moved _1 skips its unwind; bb1's drop of the live
	// _2 keeps it.
	checkMaybeInit(t, "skipping cleanup entry", skip.EntryStates[2], mps())
	b2 := body(1, []*ty.Ty{ty.Types.Unit, bi, bi},
		blk(drop(pl(1), 1, 2), assign(pl(2), use(mv(pl(1))))),
		blk(ret()),
		cleanup(resume()),
	)
	md2 := GatherMoves(b2, e.tcx, droppy)
	skip2 := NewMaybeInitializedPlaces(e.tcx, b2, md2).SkippingUnreachableUnwind().IterateToFixpoint()
	checkMaybeInit(t, "skipped cleanup entry", skip2.EntryStates[2], nil)
	if !a.IsUnwindDead(pl(1), skip.EntryStates[1]) || a.IsUnwindDead(pl(2), skip.EntryStates[1]) {
		t.Errorf("IsUnwindDead")
	}

	un := NewDenseBitSet[mir.BasicBlock](3)
	un.Insert(0)
	uninit := NewMaybeUninitializedPlaces(e.tcx, b2, md2).SkippingUnreachableUnwind(un).IterateToFixpoint()
	checkSet(t, "maybe-uninit skipped cleanup entry", uninit.EntryStates[2].All(), mps())
	uninitPlain := NewMaybeUninitializedPlaces(e.tcx, b2, md2).IterateToFixpoint()
	checkSet(t, "maybe-uninit cleanup entry", uninitPlain.EntryStates[2].All(), mps(0))
}

// TestEnumSwitch: a switch on the discriminant of an argument
// `enum E { A(Box<i32>), B(Box<i32>), C }`, moving out of the payload in
// the A and B arms.
func TestEnumSwitch(t *testing.T) {
	e := newTestEnv(t)
	bi := e.boxOf(ty.Types.I32)
	eTy := ty.NewAdt(e.adt("E", ty.AdtEnum, 0, fieldsV("A", "0"), fieldsV("B", "0"), fieldsV("C")), ty.GenericArgs{})
	b := body(1, []*ty.Ty{ty.Types.Unit, eTy, ty.Types.Isize, bi},
		blk(switchInt(mv(pl(2)), []uint64{0, 1}, []mir.BasicBlock{1, 2}, 3),
			assign(pl(2), &mir.Discriminant{Place: pl(1)})),
		blk(gotoT(4), assign(pl(3), use(mv(pl(1, down(0), fld(0, bi)))))),
		blk(gotoT(4), assign(pl(3), use(mv(pl(1, down(1), fld(0, bi)))))),
		blk(gotoT(4)),
		blk(ret()),
	)
	md := GatherMoves(b, e.tcx, droppy)
	// mp0 = _1, mp1 = _3, mp2 = _1 as A, mp3 = (_1 as A).0, mp4 = _1 as B,
	// mp5 = (_1 as B).0
	if len(md.MovePaths) != 6 || md.MovePaths[4].Place != pl(1, down(1)) {
		t.Fatalf("move paths: %v", md.MovePaths)
	}
	inits := NewMaybeInitializedPlaces(e.tcx, b, md).IterateToFixpoint()
	for i, w := range [][]MovePathIndex{mps(0, 2, 3, 4, 5), mps(0, 2, 3), mps(0, 4, 5), mps(0, 2, 3, 4, 5), mps(0, 1, 2, 3, 4, 5)} {
		checkMaybeInit(t, "maybe-init entry "+mir.BasicBlock(i).String(), inits.EntryStates[i], w)
	}
	excl := NewMaybeInitializedPlaces(e.tcx, b, md).ExcludeInactiveInOtherwise().IterateToFixpoint()
	checkMaybeInit(t, "maybe-init (exclude) entry bb3", excl.EntryStates[3], mps(0))
	checkMaybeInit(t, "maybe-init (exclude) entry bb4", excl.EntryStates[4], mps(0, 1, 2, 4))

	uninits := NewMaybeUninitializedPlaces(e.tcx, b, md).IterateToFixpoint()
	checkSet(t, "maybe-uninit entry bb1", uninits.EntryStates[1].All(), mps(1))
	marked := NewMaybeUninitializedPlaces(e.tcx, b, md).MarkInactiveVariantsAsUninit().IterateToFixpoint()
	for i, w := range [][]MovePathIndex{mps(1), mps(1, 4, 5), mps(1, 2, 3), mps(1, 2, 3, 4, 5), mps(1, 2, 3, 4, 5)} {
		checkSet(t, "maybe-uninit (marked) entry "+mir.BasicBlock(i).String(), marked.EntryStates[i].All(), w)
	}
}

// TestLiveness: a loop with a borrow, and a call whose destination is
// defined only on its return edge.
func TestLiveness(t *testing.T) {
	i32 := ty.Types.I32
	add := func(l, r mir.Operand) mir.Rvalue { return &mir.BinaryOp{Op: mir.BinAdd, Lhs: l, Rhs: r} }
	// bb0: _2 = _1; goto bb1
	// bb1: switchInt(_2) [0: bb3, otherwise: bb2]
	// bb2: _3 = Add(_2, _1); _2 = _3; goto bb1
	// bb3: _4 = &_2; _0 = *_4; return
	b := body(1, []*ty.Ty{i32, i32, i32, i32, ty.NewRef(i32, ty.Immut)},
		blk(gotoT(1), assign(pl(2), use(cp(pl(1))))),
		blk(switchInt(cp(pl(2)), []uint64{0}, []mir.BasicBlock{3}, 2)),
		blk(gotoT(1), assign(pl(3), add(cp(pl(2)), cp(pl(1)))), assign(pl(2), use(cp(pl(3))))),
		blk(ret(), assign(pl(4), &mir.Ref{Kind: mir.BorrowShared, Place: pl(2)}), assign(pl(0), use(cp(pl(4, mir.DerefElem))))),
	)
	live := (&MaybeLiveLocals{}).IterateToFixpoint(b)
	for i, w := range [][]mir.Local{lcl(1, 2), lcl(1, 2), lcl(1, 2), lcl()} {
		checkSet(t, "live end "+mir.BasicBlock(i).String(), live.EntryStates[i].All(), w)
	}
	cur := live.Cursor(b)
	cur.SeekToBlockStart(0)
	checkSet(t, "live start bb0", cur.Get().All(), lcl(1))
	cur.SeekToBlockStart(3)
	checkSet(t, "live start bb3", cur.Get().All(), lcl(2))
	cur.SeekBeforePrimaryEffect(loc(3, 1))
	checkSet(t, "live before bb3[1]", cur.Get().All(), lcl(0))
	cur.SeekAfterPrimaryEffect(loc(3, 1))
	checkSet(t, "live after bb3[1]", cur.Get().All(), lcl(4))
	cur.SeekToBlockStart(2)
	checkSet(t, "live start bb2", cur.Get().All(), lcl(1, 2))

	// bb0: _2 = _1; _3 = f(move _2) -> [return: bb1, unwind: bb2]
	// bb1: _0 = _3; return
	// bb2: resume
	c := body(1, []*ty.Ty{i32, i32, i32, i32},
		blk(call(pl(3), 1, 2, mv(pl(2))), assign(pl(2), use(cp(pl(1))))),
		blk(ret(), assign(pl(0), use(cp(pl(3))))),
		cleanup(resume()),
	)
	live = (&MaybeLiveLocals{}).IterateToFixpoint(c)
	checkSet(t, "call live end bb0", live.EntryStates[0].All(), lcl())
	cur = live.Cursor(c)
	cur.SeekToBlockStart(0)
	checkSet(t, "call live start bb0", cur.Get().All(), lcl(1))
	cur.SeekBeforePrimaryEffect(loc(0, 1))
	checkSet(t, "call live before call", cur.Get().All(), lcl())
	cur.SeekAfterPrimaryEffect(loc(0, 1))
	checkSet(t, "call live after call", cur.Get().All(), lcl(2))

	// Transitive liveness: _3 = Add(_2, _1) is dead if _3 is never read.
	d := body(1, []*ty.Ty{i32, i32, i32, i32},
		blk(ret(), assign(pl(2), use(cp(pl(1)))), assign(pl(3), add(cp(pl(2)), cp(pl(1))))),
	)
	none := NewDenseBitSet[mir.Local](4)
	tl := NewMaybeTransitiveLiveLocals(none, none).IterateToFixpoint(d)
	tc := tl.Cursor(d)
	tc.SeekToBlockStart(0)
	checkSet(t, "transitive live start", tc.Get().All(), lcl(0))
	pc := (&MaybeLiveLocals{}).IterateToFixpoint(d).Cursor(d)
	pc.SeekToBlockStart(0)
	checkSet(t, "plain live start", pc.Get().All(), lcl(0, 1))
}

// TestStorageAndBorrows covers storage liveness, borrowed locals and
// requires-storage on one body.
//
//	bb0: StorageLive(_2); _2 = 7; StorageLive(_3); _3 = &_2; switchInt(_1) [0: bb2, otherwise: bb1]
//	bb1: StorageDead(_3); StorageDead(_2); goto bb3
//	bb2: StorageLive(_4); _4 = move _5; goto bb3
//	bb3: return
func TestStorageAndBorrows(t *testing.T) {
	i32 := ty.Types.I32
	b := body(1, []*ty.Ty{ty.Types.Unit, i32, i32, ty.NewRef(i32, ty.Immut), i32, i32},
		blk(switchInt(cp(pl(1)), []uint64{0}, []mir.BasicBlock{2}, 1),
			storageLive(2), assign(pl(2), use(unit())), storageLive(3), assign(pl(3), &mir.Ref{Kind: mir.BorrowShared, Place: pl(2)})),
		blk(gotoT(3), storageDead(3), storageDead(2)),
		blk(gotoT(3), storageLive(4), assign(pl(4), use(mv(pl(5))))),
		blk(ret()),
	)
	always := AlwaysStorageLiveLocals(b)
	checkSet(t, "always live", always.All(), lcl(0, 1, 5))

	sl := NewMaybeStorageLive(always).IterateToFixpoint(b)
	for i, w := range [][]mir.Local{lcl(0, 1, 5), lcl(0, 1, 2, 3, 5), lcl(0, 1, 2, 3, 5), lcl(0, 1, 2, 3, 4, 5)} {
		checkSet(t, "storage live entry "+mir.BasicBlock(i).String(), sl.EntryStates[i].All(), w)
	}
	sd := NewMaybeStorageDead(always).IterateToFixpoint(b)
	for i, w := range [][]mir.Local{lcl(2, 3, 4), lcl(4), lcl(4), lcl(2, 3, 4)} {
		checkSet(t, "storage dead entry "+mir.BasicBlock(i).String(), sd.EntryStates[i].All(), w)
	}
	bl := (&MaybeBorrowedLocals{}).IterateToFixpoint(b)
	for i, w := range [][]mir.Local{lcl(), lcl(2), lcl(2), lcl(2)} {
		checkSet(t, "borrowed entry "+mir.BasicBlock(i).String(), bl.EntryStates[i].All(), w)
	}
	checkSet(t, "BorrowedLocals", BorrowedLocals(b).All(), lcl(2))

	rs := NewMaybeRequiresStorage(b, bl)
	if got := rs.killableLocals.Get(loc(2, 1)); len(got) != 1 || got[0] != 5 {
		t.Errorf("killable at bb2[1] = %v", got)
	}
	if got := rs.killableLocals.Get(loc(3, 0)); len(got) != 1 || got[0] != 0 {
		t.Errorf("killable at return = %v", got)
	}
	res := rs.IterateToFixpoint(b)
	for i, w := range [][]mir.Local{lcl(), lcl(2, 3), lcl(2, 3), lcl(2, 3, 4)} {
		checkSet(t, "requires storage entry "+mir.BasicBlock(i).String(), res.EntryStates[i].All(), w)
	}
	cur := res.Cursor(b)
	cur.SeekBeforePrimaryEffect(loc(0, 4))
	checkSet(t, "requires storage early at borrow", cur.Get().All(), lcl(2, 3))
}

// TestRequiresStorageCall: a call destination needs storage during the
// call and after a successful return only.
func TestRequiresStorageCall(t *testing.T) {
	i32 := ty.Types.I32
	b := body(0, []*ty.Ty{ty.Types.Unit, i32},
		blk(call(pl(1), 1, 2)),
		blk(ret()),
		cleanup(resume()),
	)
	bl := (&MaybeBorrowedLocals{}).IterateToFixpoint(b)
	res := NewMaybeRequiresStorage(b, bl).IterateToFixpoint(b)
	checkSet(t, "return entry", res.EntryStates[1].All(), lcl(1))
	checkSet(t, "cleanup entry", res.EntryStates[2].All(), lcl())
	cur := res.Cursor(b)
	cur.SeekBeforePrimaryEffect(loc(0, 0))
	checkSet(t, "during call", cur.Get().All(), lcl(1))
}
