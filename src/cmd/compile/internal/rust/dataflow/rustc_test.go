package dataflow

import (
	"slices"
	"testing"

	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// TestRustcElaborateDropsFoo runs the analyses of drop elaboration, set
// up as rustc's ElaborateDrops does, on the MIR rustc 1.102.0-nightly
// (f5cedb83a) produces before ElaborateDrops for
//
//	struct S;
//	impl Drop for S { fn drop(&mut self) {} }
//	fn take(_s: S) {}
//	pub fn foo(p: bool) {
//	    let a = S; let mut b = S; let c; let d;
//	    if p { take(a); b = S; } else { take(b); d = S; }
//	    c = S;
//	}
//
// and compares the block entry states with the ones rustc printed with
// -Zdump-mir=foo -Zdump-mir-dataflow (maybe_init/maybe_uninit
// .elaborate_drops.dot).
func TestRustcElaborateDropsFoo(t *testing.T) {
	e := newTestEnv(t)
	sDef := e.adt("S", ty.AdtStruct, 0, fieldsV("S"))
	e.dtors[sDef.Did] = true
	s := ty.NewAdt(sDef, ty.GenericArgs{})
	u, bl := ty.Types.Unit, ty.Types.Bool
	mkS := func() mir.Rvalue {
		return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: sDef.Did, ActiveField: mir.NoField}}
	}
	sl, sd := storageLive, storageDead
	term := func(r mir.BasicBlock) *mir.Drop {
		d := drop(pl(0), r, mir.NoBlock)
		d.Unwind = mir.UnwindActionTerminate(mir.TerminateInCleanup)
		return d
	}
	dropT := func(l mir.Local, r mir.BasicBlock) *mir.Drop { d := term(r); d.Place = pl(l); return d }
	b := body(1, []*ty.Ty{u, bl, s, s, s, s, u, bl, u, s, s, u, s, s, s},
		/* bb0 */ blk(switchInt(mv(pl(7)), []uint64{0}, []mir.BasicBlock{6}, 1),
			sl(2), assign(pl(2), mkS()), sl(3), assign(pl(3), mkS()), sl(4), sl(5), sl(6), sl(7), assign(pl(7), use(cp(pl(1))))),
		/* bb1 */ blk(call(pl(8), 2, 20, mv(pl(9))), sl(8), sl(9), assign(pl(9), use(mv(pl(2))))),
		/* bb2 */ blk(drop(pl(3), 3, 4), sd(9), sd(8), sl(10), assign(pl(10), mkS())),
		/* bb3 */ blk(drop(pl(10), 5, 21), assign(pl(3), use(mv(pl(10))))),
		/* bb4 */ cleanup(dropT(10, 21), assign(pl(3), use(mv(pl(10))))),
		/* bb5 */ blk(gotoT(11), sd(10), assign(pl(6), use(unit()))),
		/* bb6 */ blk(call(pl(11), 7, 19, mv(pl(12))), sl(11), sl(12), assign(pl(12), use(mv(pl(3))))),
		/* bb7 */ blk(drop(pl(5), 8, 9), sd(12), sd(11), sl(13), assign(pl(13), mkS())),
		/* bb8 */ blk(drop(pl(13), 10, 21), assign(pl(5), use(mv(pl(13))))),
		/* bb9 */ cleanup(dropT(13, 21), assign(pl(5), use(mv(pl(13))))),
		/* bb10 */ blk(gotoT(11), sd(13), assign(pl(6), use(unit()))),
		/* bb11 */ blk(drop(pl(4), 12, 13), sd(7), sd(6), sl(14), assign(pl(14), mkS())),
		/* bb12 */ blk(drop(pl(14), 14, 21), assign(pl(4), use(mv(pl(14))))),
		/* bb13 */ cleanup(dropT(14, 21), assign(pl(4), use(mv(pl(14))))),
		/* bb14 */ blk(drop(pl(5), 15, 22), sd(14), assign(pl(0), use(unit()))),
		/* bb15 */ blk(drop(pl(4), 16, 23), sd(5)),
		/* bb16 */ blk(drop(pl(3), 17, 24), sd(4)),
		/* bb17 */ blk(drop(pl(2), 18, mir.NoBlock), sd(3)),
		/* bb18 */ blk(ret(), sd(2)),
		/* bb19 */ cleanup(dropT(12, 21)),
		/* bb20 */ cleanup(dropT(9, 21)),
		/* bb21 */ cleanup(dropT(5, 22)),
		/* bb22 */ cleanup(dropT(4, 23)),
		/* bb23 */ cleanup(dropT(3, 24)),
		/* bb24 */ cleanup(dropT(2, 25)),
		/* bb25 */ cleanup(resume()),
	)
	md := GatherMoves(b, e.tcx, droppy)
	toPaths := func(ls ...mir.Local) []MovePathIndex {
		out := []MovePathIndex{}
		for _, l := range ls {
			out = append(out, md.RevLookup.FindLocal(l))
		}
		slices.Sort(out)
		return out
	}

	inits := NewMaybeInitializedPlaces(e.tcx, b, md).ExcludeInactiveInOtherwise().SkippingUnreachableUnwind()
	ires := inits.IterateToFixpoint()
	wantInit := map[int][]mir.Local{
		0: {}, 1: {2, 3}, 2: {3}, 3: {10}, 4: {10}, 5: {3}, 6: {2, 3}, 7: {2}, 8: {2, 13},
		10: {2, 5}, 11: {2, 3, 5}, 12: {2, 3, 5, 14}, 14: {2, 3, 4, 5}, 15: {2, 3, 4}, 16: {2, 3},
		17: {2}, 18: {}, 19: {2}, 20: {3}, 21: {2, 3}, 22: {2, 3, 4}, 23: {2, 3}, 24: {2}, 25: {},
	}
	for bb := range b.BasicBlocks.Len() {
		w, ok := wantInit[bb]
		var want []MovePathIndex
		if ok {
			want = toPaths(w...)
		}
		checkMaybeInit(t, "maybe_init "+mir.BasicBlock(bb).String(), ires.EntryStates[bb], want)
	}

	// compute_dead_unwinds of rustc's elaborate_drops.rs.
	dead := NewDenseBitSet[mir.BasicBlock](b.BasicBlocks.Len())
	cur := ires.Cursor(b)
	for bbi, bd := range b.BasicBlocks.All() {
		d, ok := bd.Term().Kind.(*mir.Drop)
		if !ok || d.Unwind.Kind != mir.UnwindCleanup {
			continue
		}
		bb := mir.BasicBlock(bbi)
		cur.SeekBeforePrimaryEffect(b.TerminatorLoc(bb))
		if inits.IsUnwindDead(d.Place, cur.Get()) {
			dead.Insert(bb)
		}
	}
	ures := NewMaybeUninitializedPlaces(e.tcx, b, md).MarkInactiveVariantsAsUninit().SkippingUnreachableUnwind(dead).IterateToFixpoint()
	all := []mir.Local{2, 3, 4, 5, 9, 10, 12, 13, 14}
	without := func(ls ...mir.Local) []mir.Local {
		return slices.DeleteFunc(slices.Clone(all), func(l mir.Local) bool { return slices.Contains(ls, l) })
	}
	wantUninit := map[int][]mir.Local{
		0: all, 1: without(2, 3), 2: without(3), 3: without(10), 4: without(10), 5: without(3),
		6: without(2, 3), 7: without(2), 8: without(2, 13), 9: {}, 10: without(2, 5), 11: all,
		12: without(14), 13: {}, 14: without(4), 15: without(4), 16: all, 17: all, 18: all,
		19: without(2), 20: without(3), 21: all, 22: all, 23: all, 24: all, 25: all,
	}
	for bb := range b.BasicBlocks.Len() {
		checkSet(t, "maybe_uninit "+mir.BasicBlock(bb).String(), ures.EntryStates[bb].All(), toPaths(wantUninit[bb]...))
	}
}

// TestRustcElaborateDropsEnum is TestRustcElaborateDropsFoo for
//
//	pub enum E { A(Box<i32>), B(Box<i32>), C }
//	pub fn sw(e: E) -> Option<Box<i32>> {
//	    match e { E::A(x) => Some(x), E::B(y) => Some(y), E::C => None }
//	}
//
// which exercises the SwitchInt edge effects on enum discriminants and
// unreachable unwind edges (rustc's PlaceMention(_1) is not part of this
// MIR).
func TestRustcElaborateDropsEnum(t *testing.T) {
	e := newTestEnv(t)
	bi := e.boxOf(ty.Types.I32)
	eDef := e.adt("E", ty.AdtEnum, 0, fieldsV("A", "0"), fieldsV("B", "0"), fieldsV("C"))
	eTy := ty.NewAdt(eDef, ty.GenericArgs{})
	optDef := e.adt("Option", ty.AdtEnum, 0, fieldsV("None"), fieldsV("Some", "0"))
	opt := ty.NewAdt(optDef, ty.NewArgsFromTys(bi))
	mkOpt := func(v int, ops ...mir.Operand) mir.Rvalue {
		return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: optDef.Did, Variant: mir.VariantIdx(v),
			Args: ty.NewArgsFromTys(bi), ActiveField: mir.NoField}, Operands: ops}
	}
	payload := func(v int) mir.Place { return pl(1, down(v), fld(0, bi)) }
	term := func(l mir.Local, r mir.BasicBlock) *mir.Drop {
		d := drop(pl(l), r, mir.NoBlock)
		d.Unwind = mir.UnwindActionTerminate(mir.TerminateInCleanup)
		return d
	}
	sl, sd := storageLive, storageDead
	b := body(1, []*ty.Ty{opt, eTy, ty.Types.Isize, bi, bi, bi, bi},
		/* bb0 */ blk(switchInt(mv(pl(2)), []uint64{0, 1, 2}, []mir.BasicBlock{4, 3, 2}, 1),
			assign(pl(2), &mir.Discriminant{Place: pl(1)})),
		/* bb1 */ blk(&mir.Unreachable{}),
		/* bb2 */ blk(gotoT(9), assign(pl(0), mkOpt(0))),
		/* bb3 */ blk(drop(pl(6), 7, 11), sl(5), assign(pl(5), use(mv(payload(1)))), sl(6), assign(pl(6), use(mv(pl(5)))),
			assign(pl(0), mkOpt(1, mv(pl(6))))),
		/* bb4 */ blk(drop(pl(4), 5, 12), sl(3), assign(pl(3), use(mv(payload(0)))), sl(4), assign(pl(4), use(mv(pl(3)))),
			assign(pl(0), mkOpt(1, mv(pl(4))))),
		/* bb5 */ blk(drop(pl(3), 6, 13), sd(4)),
		/* bb6 */ blk(gotoT(9), sd(3)),
		/* bb7 */ blk(drop(pl(5), 8, 13), sd(6)),
		/* bb8 */ blk(gotoT(9), sd(5)),
		/* bb9 */ blk(drop(pl(1), 10, mir.NoBlock)),
		/* bb10 */ blk(ret()),
		/* bb11 */ cleanup(term(5, 13)),
		/* bb12 */ cleanup(term(3, 13)),
		/* bb13 */ cleanup(term(1, 14)),
		/* bb14 */ cleanup(resume()),
	)
	md := GatherMoves(b, e.tcx, droppy)
	asB, asA := pl(1, down(1)), pl(1, down(0))
	toPaths := func(ps ...mir.Place) []MovePathIndex {
		out := []MovePathIndex{}
		for _, p := range ps {
			lr := md.RevLookup.Find(p.AsRef())
			if !lr.Exact {
				t.Fatalf("no move path for %v", p.AsRef())
			}
			out = append(out, lr.Path)
		}
		slices.Sort(out)
		return out
	}
	L := func(l mir.Local) mir.Place { return pl(l) }

	inits := NewMaybeInitializedPlaces(e.tcx, b, md).ExcludeInactiveInOtherwise().SkippingUnreachableUnwind()
	ires := inits.IterateToFixpoint()
	wantInit := map[int][]mir.Place{
		0: {L(1), asB, payload(1), asA, payload(0)}, 1: {L(1)}, 2: {L(1)},
		3: {L(1), asB, payload(1)}, 4: {L(1), asA, payload(0)},
		5: {L(0), L(1), asA}, 6: {L(0), L(1), asA}, 7: {L(0), L(1), asB}, 8: {L(0), L(1), asB},
		9: {L(0), L(1), asB, asA}, 10: {L(0)},
	}
	for bb := range b.BasicBlocks.Len() {
		w, ok := wantInit[bb]
		var want []MovePathIndex
		if ok {
			want = toPaths(w...)
		}
		checkMaybeInit(t, "maybe_init "+mir.BasicBlock(bb).String(), ires.EntryStates[bb], want)
	}

	dead := NewDenseBitSet[mir.BasicBlock](b.BasicBlocks.Len())
	cur := ires.Cursor(b)
	for bbi, bd := range b.BasicBlocks.All() {
		d, ok := bd.Term().Kind.(*mir.Drop)
		if !ok || d.Unwind.Kind != mir.UnwindCleanup {
			continue
		}
		bb := mir.BasicBlock(bbi)
		cur.SeekBeforePrimaryEffect(b.TerminatorLoc(bb))
		if inits.IsUnwindDead(d.Place, cur.Get()) {
			dead.Insert(bb)
		}
	}
	ures := NewMaybeUninitializedPlaces(e.tcx, b, md).MarkInactiveVariantsAsUninit().SkippingUnreachableUnwind(dead).IterateToFixpoint()
	locals := []mir.Place{L(3), L(4), L(5), L(6)}
	with := func(ps ...mir.Place) []mir.Place { return append(slices.Clone(locals), ps...) }
	allVariants := []mir.Place{asB, payload(1), asA, payload(0)}
	wantUninit := map[int][]mir.Place{
		0: with(L(0)), 1: with(append([]mir.Place{L(0)}, allVariants...)...), 2: with(append([]mir.Place{L(0)}, allVariants...)...),
		3: with(L(0), asA, payload(0)), 4: with(L(0), asB, payload(1)),
		5: with(asB, payload(1), payload(0)), 6: with(asB, payload(1), payload(0)),
		7: with(payload(1), asA, payload(0)), 8: with(payload(1), asA, payload(0)),
		9: with(allVariants...), 10: with(append([]mir.Place{L(1)}, allVariants...)...),
		11: {}, 12: {}, 13: {L(3), L(5)}, 14: append([]mir.Place{L(1), L(3), L(5)}, allVariants...),
	}
	for bb := range b.BasicBlocks.Len() {
		checkSet(t, "maybe_uninit "+mir.BasicBlock(bb).String(), ures.EntryStates[bb].All(), toPaths(wantUninit[bb]...))
	}
}
