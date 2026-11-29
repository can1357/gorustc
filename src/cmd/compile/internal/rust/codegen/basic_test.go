package codegen

import (
	"cmd/compile/internal/rust/base"
	"os/exec"
	"strings"
	"testing"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// TestAddPrintf: fn add(a: i32, b: i32) -> i32 { a + b }; main prints add(2, 3).
func TestAddPrintf(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	i32 := ty.Types.I32
	add := w.fnDecl("add", ty.AbiRust, i32, i32, i32)
	{
		b := w.body(i32, i32, i32)
		bb := b.bb()
		b.assign(bb, pl(0), binop(mir.BinAdd, cp(b.arg(0)), cp(b.arg(1))))
		b.ret(bb)
		w.define(add, b.finish(add))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		r := b.tmp(i32)
		next := b.bb()
		b.call(bb, w.fnOp(add), pl(r), next, ci(i32, 2), ci(i32, 3))
		p := b.printer(printf, next)
		p.printf("%d\n", cp(r))
		b.assign(p.cur, pl(0), use_(ci(i32, 7)))
		b.ret(p.cur)
		w.define(main, b.finish(main))
	}
	w.expect("5\n", 7)
}

// TestStructsByValue: ScalarPair and memory structs through calls.
func TestStructsByValue(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	i32, i64 := ty.Types.I32, ty.Types.I64
	pair := w.structTy("Pair", ty.ReprOptions{}, i32, i64)
	big := w.structTy("Big", ty.ReprOptions{}, i64, i64, i64, i32)
	// fn mkpair(a: i32, b: i64) -> Pair { Pair { a, b } }
	mkpair := w.fnDecl("mkpair", ty.AbiRust, pair, i32, i64)
	{
		b := w.body(pair, i32, i64)
		bb := b.bb()
		b.assign(bb, pl(0), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: pair.AdtDef().Did, ActiveField: mir.NoField}, Operands: []mir.Operand{cp(b.arg(0)), cp(b.arg(1))}})
		b.ret(bb)
		w.define(mkpair, b.finish(mkpair))
	}
	// fn grow(x: Big, k: i64) -> Big { Big { f0: x.f0 + k, f1: x.f1 * k, f2: x.f2, f3: x.f3 + 1 } }
	grow := w.fnDecl("grow", ty.AbiRust, big, big, i64)
	{
		b := w.body(big, big, i64)
		bb := b.bb()
		b.assign(bb, pl(0, fld(0, i64)), binop(mir.BinAdd, cp(b.arg(0), fld(0, i64)), cp(b.arg(1))))
		b.assign(bb, pl(0, fld(1, i64)), binop(mir.BinMul, cp(b.arg(0), fld(1, i64)), cp(b.arg(1))))
		b.assign(bb, pl(0, fld(2, i64)), use_(cp(b.arg(0), fld(2, i64))))
		b.assign(bb, pl(0, fld(3, i32)), binop(mir.BinAdd, cp(b.arg(0), fld(3, i32)), ci(i32, 1)))
		b.ret(bb)
		w.define(grow, b.finish(grow))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb0 := b.bb()
		p := b.tmp(pair)
		x := b.tmp(big)
		y := b.tmp(big)
		bb1 := b.bb()
		b.call(bb0, w.fnOp(mkpair), pl(p), bb1, ci(i32, -4), ci(i64, 1<<40))
		b.assign(bb1, pl(x), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: big.AdtDef().Did, ActiveField: mir.NoField}, Operands: []mir.Operand{ci(i64, 10), ci(i64, 20), ci(i64, 30), ci(i32, 40)}})
		bb2 := b.bb()
		b.call(bb1, w.fnOp(grow), pl(y), bb2, mv(x), ci(i64, 3))
		pr := b.printer(printf, bb2)
		pr.printf("%d %ld\n", cp(p, fld(0, i32)), cp(p, fld(1, i64)))
		pr.printf("%ld %ld %ld %d\n", cp(y, fld(0, i64)), cp(y, fld(1, i64)), cp(y, fld(2, i64)), cp(y, fld(3, i32)))
		b.assign(pr.cur, pl(0), use_(ci(i32, 0)))
		b.ret(pr.cur)
		w.define(main, b.finish(main))
	}
	w.expect("-4 1099511627776\n13 60 30 41\n", 0)
}

// TestEnumNiche: enum E { A, B(&i32) } uses the null niche; match via
// discriminant switch.
func TestEnumNiche(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	i32 := ty.Types.I32
	ref := ty.NewImmRef(i32)
	e := w.enumTy("E", ty.ReprOptions{}, nil, []*ty.Ty{ref})
	// fn get(x: E) -> i32 { match x { A => -1, B(r) => *r } }
	get := w.fnDecl("get", ty.AbiRust, i32, e)
	{
		b := w.body(i32, e)
		bb0, bbA, bbB, bbU := b.bb(), b.bb(), b.bb(), b.bb()
		d := b.tmp(ty.Types.Isize)
		b.assign(bb0, pl(d), &mir.Discriminant{Place: pl(b.arg(0))})
		b.term(bb0, &mir.SwitchInt{Discr: cp(d), Targets: mir.NewSwitchTargets(u128s(0, 1), []mir.BasicBlock{bbA, bbB}, bbU)})
		b.assign(bbA, pl(0), use_(ci(i32, -1)))
		b.ret(bbA)
		r := b.tmp(ref)
		b.assign(bbB, pl(r), use_(cp(b.arg(0), mir.DowncastElem("B", 1), fld(0, ref))))
		b.assign(bbB, pl(0), use_(cp(r, deref)))
		b.ret(bbB)
		b.term(bbU, &mir.Unreachable{})
		w.define(get, b.finish(get))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb0 := b.bb()
		v := b.tmp(i32)
		x := b.tmp(e)
		y := b.tmp(e)
		r1, r2 := b.tmp(i32), b.tmp(i32)
		b.assign(bb0, pl(v), use_(ci(i32, 42)))
		rv := b.tmp(ref)
		b.assign(bb0, pl(rv), &mir.Ref{Kind: mir.BorrowShared, Place: pl(v)})
		b.assign(bb0, pl(x), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: e.AdtDef().Did, Variant: 1, ActiveField: mir.NoField}, Operands: []mir.Operand{cp(rv)}})
		b.assign(bb0, pl(y), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: e.AdtDef().Did, Variant: 0, ActiveField: mir.NoField}})
		bb1, bb2 := b.bb(), b.bb()
		b.call(bb0, w.fnOp(get), pl(r1), bb1, mv(x))
		b.call(bb1, w.fnOp(get), pl(r2), bb2, mv(y))
		pr := b.printer(printf, bb2)
		pr.printf("%d %d\n", cp(r1), cp(r2))
		b.assign(pr.cur, pl(0), use_(ci(i32, 0)))
		b.ret(pr.cur)
		w.define(main, b.finish(main))
	}
	w.expect("42 -1\n", 0)
}

// TestTrace checks the codegen trace of one function.
func TestTrace(t *testing.T) {
	w := newWorld(t)
	i32 := ty.Types.I32
	main := w.cMain()
	b := w.body(i32)
	bb := b.bb()
	x := b.tmp(i32)
	b.assign(bb, pl(x), binop(mir.BinMul, ci(i32, 6), ci(i32, 7)))
	b.assign(bb, pl(0), use_(cp(x)))
	b.ret(bb)
	w.define(main, b.finish(main))
	var sb strings.Builder
	w.build(Options{Trace: "main", TraceWriter: &sb})
	got := sb.String()
	for _, want := range []string{"=== codegen main", "_1: i32 = operand [i32]", "bb0:", "_1 = Mul(const 6_i32, const 7_i32)", "return"} {
		if !strings.Contains(got, want) {
			t.Errorf("trace lacks %q:\n%s", want, got)
		}
	}
}

// TestPersonalityDefinedByProgram: under panic=unwind, functions with
// landing pads use the program's own rust_eh_personality definition (std
// defines it as a mono item) instead of redeclaring it.
func TestPersonalityDefinedByProgram(t *testing.T) {
	w := newWorld(t)
	w.tcx.Sess().Opts.Panic = session.PanicUnwind
	i32, i64, ptr := ty.Types.I32, ty.Types.I64, ty.NewMutPtr(ty.Types.U8)
	pers := w.fnDecl("rust_eh_personality", ty.AbiC, i32, i32, i32, i64, ptr, ptr)
	{
		b := w.body(i32, i32, i32, i64, ptr, ptr)
		bb := b.bb()
		b.assign(bb, pl(0), use_(ci(i32, 8)))
		b.ret(bb)
		w.define(pers, b.finish(pers))
	}
	callee := w.fnDecl("callee", ty.AbiRust, i32)
	{
		b := w.body(i32)
		bb := b.bb()
		b.assign(bb, pl(0), use_(ci(i32, 5)))
		b.ret(bb)
		w.define(callee, b.finish(callee))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb0, bb1, cleanup := b.bb(), b.bb(), b.cleanupBB()
		b.term(bb0, &mir.Call{Func: w.fnOp(callee), Destination: pl(0), Target: bb1, Unwind: mir.UnwindActionCleanup(cleanup), CallSource: mir.CallNormal})
		b.ret(bb1)
		b.term(cleanup, &mir.UnwindResume{})
		w.define(main, b.finish(main))
	}
	w.expect("", 5)
}

// TestUnwindDeadInvoke: an invoke in a block the backend proves dead (an
// assert whose condition folds to true, with a cleanup edge) must not
// break exception-table generation.
func TestUnwindDeadInvoke(t *testing.T) {
	w := newWorld(t)
	w.tcx.Sess().Opts.Panic = session.PanicUnwind
	i32, usize := ty.Types.I32, ty.Types.Usize
	bounds := w.fnDecl("panic_bounds_check", ty.AbiRust, ty.Types.Never, usize, usize)
	w.setLang(middle.LangItemPanicBoundsCheck, bounds)
	{
		b := w.body(ty.Types.Never, usize, usize)
		bb := b.bb()
		b.term(bb, &mir.Unreachable{})
		w.define(bounds, b.finish(bounds))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb0, bb1, cleanup := b.bb(), b.bb(), b.cleanupBB()
		x := b.tmp(usize)
		c := b.tmp(ty.Types.Bool)
		b.assign(bb0, pl(x), use_(ci(usize, 0)))
		b.assign(bb0, pl(c), binop(mir.BinLt, cp(x), ci(usize, 12)))
		b.term(bb0, &mir.Assert{Cond: mv(c), Expected: true, Msg: &mir.AssertKind{Kind: mir.AssertBoundsCheck, A: ci(usize, 12), B: cp(x)}, Target: bb1, Unwind: mir.UnwindActionCleanup(cleanup)})
		b.assign(bb1, pl(0), use_(ci(i32, 3)))
		b.ret(bb1)
		b.term(cleanup, &mir.UnwindResume{})
		w.define(main, b.finish(main))
	}
	w.expect("", 3)
}

// TestMutableAllocsDistinct: two `static mut`s pointing to mutable
// allocations with equal contents (`&mut 1`) must get distinct memory,
// although interning shares their *Allocation.
func TestMutableAllocsDistinct(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	i64 := ty.Types.I64
	pi := ty.NewMutPtr(i64)
	cell := func() *mir.Allocation {
		a := mir.NewAllocation(8, 8, true, ty.Mut)
		putU64(a.Bytes, 1)
		a.Mutability = ty.Mut
		return a
	}
	ptrTo := func(id mir.AllocId) *mir.Allocation {
		a := mir.NewAllocation(8, 8, true, ty.Mut)
		a.Provenance.InsertPtr(0, mir.ProvenanceOf(id))
		return a
	}
	am := w.allocMap()
	sa := w.static("PA", pi, true, ptrTo(am.ReserveAndSetMemoryAlloc(cell())))
	sb := w.static("PB", pi, true, ptrTo(am.ReserveAndSetMemoryAlloc(cell())))
	main := w.cMain()
	b := w.body(ty.Types.I32)
	bb := b.bb()
	ra, rb := b.tmp(ty.NewMutPtr(pi)), b.tmp(ty.NewMutPtr(pi))
	pa, pb := b.tmp(pi), b.tmp(pi)
	// ra = &raw mut PA, as a constant pointer to the static.
	staticPtr := func(d base.DefId) mir.Operand {
		id := am.ReserveAndSetStaticAlloc(d)
		return mir.ConstFromScalar(ty.NewMutPtr(pi), mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(id)}), base.Span{})
	}
	b.assign(bb, pl(ra), use_(staticPtr(sa)))
	b.assign(bb, pl(rb), use_(staticPtr(sb)))
	b.assign(bb, pl(pa), use_(cp(ra, deref)))
	b.assign(bb, pl(pb), use_(cp(rb, deref)))
	b.assign(bb, pl(pa, deref), binop(mir.BinAdd, cp(pa, deref), ci(i64, 1)))
	b.assign(bb, pl(pb, deref), binop(mir.BinAdd, cp(pb, deref), ci(i64, 1)))
	p := b.printer(printf, bb)
	p.printf("%lld %lld\n", cp(pa, deref), cp(pb, deref))
	b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
	b.ret(p.cur)
	w.define(main, b.finish(main))
	w.expect("2 2\n", 0)
}

// TestSignedIntToPtr: `(x: i8) as *const ()` sign-extends.
func TestSignedIntToPtr(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	i8t := ty.Types.I8
	vp := ty.NewImmPtr(ty.Types.Unit)
	foo := w.fnDecl("foo", ty.AbiRust, vp, i8t)
	{
		b := w.body(vp, i8t)
		bb := b.bb()
		b.assign(bb, pl(0), &mir.Cast{Kind: mir.SimpleCast(mir.CastPointerWithExposedProvenance), Operand: cp(b.arg(0)), Ty: vp})
		b.ret(bb)
		w.define(foo, b.finish(foo))
	}
	main := w.cMain()
	b := w.body(ty.Types.I32)
	bb0, bb1 := b.bb(), b.bb()
	r := b.tmp(vp)
	b.call(bb0, w.fnOp(foo), pl(r), bb1, ci(i8t, -1))
	p := b.printer(printf, bb1)
	p.printf("%p\n", cp(r))
	b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
	b.ret(p.cur)
	w.define(main, b.finish(main))
	w.expect("0xffffffffffffffff\n", 0)
}

// TestZeroSizedAllocAddress: pointers to zero-sized allocations are the
// dangling address `align` (+offset), in code and in static data.
func TestZeroSizedAllocAddress(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	usize := ty.Types.Usize
	vp := ty.NewImmPtr(ty.Types.Unit)
	am := w.allocMap()
	z1 := am.ReserveAndSetMemoryDedup(mir.NewAllocation(0, 1, true, ty.Immut), 0)
	z4 := am.ReserveAndSetMemoryDedup(mir.NewAllocation(0, 4, true, ty.Immut), 0)
	ptrConst := func(id mir.AllocId, off uint64) mir.Operand {
		return mir.ConstFromScalar(vp, mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(id), Offset: off}), base.Span{})
	}
	cell := mir.NewAllocation(8, 8, true, ty.Immut)
	cell.Provenance.InsertPtr(0, mir.ProvenanceOf(z4))
	st := w.static("ZP", vp, false, cell)
	main := w.cMain()
	b := w.body(ty.Types.I32)
	bb := b.bb()
	a, c, d := b.tmp(usize), b.tmp(usize), b.tmp(usize)
	b.assign(bb, pl(a), &mir.Cast{Kind: mir.SimpleCast(mir.CastPointerExposeProvenance), Operand: ptrConst(z1, 0), Ty: usize})
	b.assign(bb, pl(c), &mir.Cast{Kind: mir.SimpleCast(mir.CastPointerExposeProvenance), Operand: ptrConst(z1, 2), Ty: usize})
	sp := b.tmp(ty.NewImmPtr(vp))
	b.assign(bb, pl(sp), use_(mir.ConstFromScalar(ty.NewImmPtr(vp), mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(am.ReserveAndSetStaticAlloc(st))}), base.Span{})))
	b.assign(bb, pl(d), &mir.Cast{Kind: mir.SimpleCast(mir.CastPointerExposeProvenance), Operand: cp(sp, deref), Ty: usize})
	p := b.printer(printf, bb)
	p.printf("%lu %lu %lu\n", cp(a), cp(c), cp(d))
	b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
	b.ret(p.cur)
	w.define(main, b.finish(main))
	w.expect("1 3 4\n", 0)
}

// TestOptionalOverflowCheckOff: with -C overflow-checks=off for the crate
// a function is generated in, its optional overflow asserts (kept in MIR
// for #[rustc_inherit_overflow_checks] code) are skipped.
func TestOptionalOverflowCheckOff(t *testing.T) {
	w := newWorld(t)
	w.tcx.Crate(w.krate).OverflowChecks = false
	printf := w.printfDecl()
	u8t := ty.Types.U8
	pac := w.fnDecl("panic_const_add_overflow", ty.AbiRust, ty.Types.Never)
	w.setLang(middle.LangItemPanicAddOverflow, pac)
	{
		b := w.body(ty.Types.Never)
		bb := b.bb()
		b.term(bb, &mir.Unreachable{})
		w.define(pac, b.finish(pac))
	}
	main := w.cMain()
	b := w.body(ty.Types.I32)
	bb0, bb1 := b.bb(), b.bb()
	x := b.tmp(u8t)
	r := b.tmp(ty.NewTup(u8t, ty.Types.Bool))
	b.assign(bb0, pl(x), use_(ci(u8t, 255)))
	b.assign(bb0, pl(r), binop(mir.BinAddWithOverflow, cp(x), ci(u8t, 1)))
	b.term(bb0, &mir.Assert{Cond: cp(r, fld(1, ty.Types.Bool)), Expected: false,
		Msg: &mir.AssertKind{Kind: mir.AssertOverflow, Op: mir.BinAdd, A: cp(x), B: ci(u8t, 1)}, Target: bb1, Unwind: mir.UnwindActionContinue})
	p := b.printer(printf, bb1)
	p.printf("%d\n", cp(r, fld(0, u8t)))
	b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
	b.ret(p.cur)
	w.define(main, b.finish(main))
	w.expect("0\n", 0)
}

// TestTrackCallerFnSpan: a #[track_caller] callee sees the span of the
// callee expression (Call.FnSpan, `m` in `s.m()`), not the whole call.
func TestTrackCallerFnSpan(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	exit := aggExitDecl(w)
	loc := aggLocationTy(w)
	src := "fn main() {\n    s.here();\n}\n"
	f := w.tcx.Sess().Sources.AddFile("src/main.rs", []byte(src), w.krate, base.Edition2021)
	at := func(off int) base.Span {
		lo := f.Start + base.Pos(off)
		return base.Span{Lo: lo, Hi: lo + 1}
	}
	here := aggTrackCallerDecl(w, "here", ty.Types.Unit)
	aggLocPrinter(w, printf, exit, false, "here", "here", loc)
	main := w.cMain()
	b := w.body(ty.Types.I32)
	bb, bb1 := b.bb(), b.bb()
	b.aggCallAt(bb, at(16), w.fnOp(here), pl(b.tmp(ty.Types.Unit)), bb1, mir.UnwindActionContinue)
	b.blocks[bb].Terminator.Kind.(*mir.Call).FnSpan = at(18)
	b.assign(bb1, pl(0), use_(ci(ty.Types.I32, 0)))
	b.ret(bb1)
	w.define(main, b.finish(main))
	w.expect("here src/main.rs:2:7\n", 0)
}

// TestStructAggregateIgnoresActiveField: a struct aggregate whose
// ActiveField is not NoField (as constructor shims build it) still
// initializes every field; only unions have an active field.
func TestStructAggregateIgnoresActiveField(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	isz := ty.Types.Isize
	bar := w.structTy("Bar", ty.ReprOptions{}, isz, isz)
	mk := w.fnDecl("mk", ty.AbiRust, bar, isz, isz)
	{
		b := w.body(bar, isz, isz)
		bb := b.bb()
		b.assign(bb, pl(0), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: bar.AdtDef().Did, ActiveField: 0}, Operands: []mir.Operand{mv(b.arg(0)), mv(b.arg(1))}})
		b.ret(bb)
		w.define(mk, b.finish(mk))
	}
	main := w.cMain()
	b := w.body(ty.Types.I32)
	bb0, bb1 := b.bb(), b.bb()
	r := b.tmp(bar)
	b.call(bb0, w.fnOp(mk), pl(r), bb1, ci(isz, 4), ci(isz, 7))
	p := b.printer(printf, bb1)
	p.printf("%ld %ld\n", cp(r, fld(0, isz)), cp(r, fld(1, isz)))
	b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
	b.ret(p.cur)
	w.define(main, b.finish(main))
	w.expect("4 7\n", 0)
}

// TestTailCallDeep: `become` with an indirect (by-pointer) argument
// recursing 10^6 times runs in constant stack, and #[rustc_align(4096)]
// aligns the function.
func TestTailCallDeep(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	u64 := ty.Types.U64
	big := w.structTy("Big", ty.ReprOptions{}, u64, u64, u64, u64)
	rec := w.fnDecl("rec", ty.AbiRust, u64, u64, big)
	w.setAttrs(rec, &middle.CodegenFnAttrs{Alignment: 4096})
	{
		// fn rec(n, b) -> u64 { if n == 0 { b.0 + b.3 } else { become rec(n-1, Big(b.0+1, b.1, b.2, b.3+2)) } }
		b := w.body(u64, u64, big)
		bb0, done, more := b.bb(), b.bb(), b.bb()
		b.term(bb0, &mir.SwitchInt{Discr: cp(b.arg(0)), Targets: mir.NewSwitchTargets(u128s(0), []mir.BasicBlock{done}, more)})
		b.assign(done, pl(0), binop(mir.BinAdd, cp(b.arg(1), fld(0, u64)), cp(b.arg(1), fld(3, u64))))
		b.ret(done)
		n1, nb := b.tmp(u64), b.tmp(big)
		b.assign(more, pl(n1), binop(mir.BinSub, cp(b.arg(0)), ci(u64, 1)))
		b.assign(more, pl(nb, fld(0, u64)), binop(mir.BinAdd, cp(b.arg(1), fld(0, u64)), ci(u64, 1)))
		b.assign(more, pl(nb, fld(1, u64)), use_(cp(b.arg(1), fld(1, u64))))
		b.assign(more, pl(nb, fld(2, u64)), use_(cp(b.arg(1), fld(2, u64))))
		b.assign(more, pl(nb, fld(3, u64)), binop(mir.BinAdd, cp(b.arg(1), fld(3, u64)), ci(u64, 2)))
		b.term(more, &mir.TailCall{Func: w.fnOp(rec), Args: []mir.Spanned[mir.Operand]{{Node: mv(n1)}, {Node: mv(nb)}}})
		w.define(rec, b.finish(rec))
	}
	main := w.cMain()
	b := w.body(ty.Types.I32)
	bb0, bb1 := b.bb(), b.bb()
	x, r := b.tmp(big), b.tmp(u64)
	b.assign(bb0, pl(x), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: big.AdtDef().Did, ActiveField: mir.NoField}, Operands: []mir.Operand{ci(u64, 0), ci(u64, 0), ci(u64, 0), ci(u64, 0)}})
	b.call(bb0, w.fnOp(rec), pl(r), bb1, ci(u64, 1000000), mv(x))
	addr := b.tmp(u64)
	fp := b.tmp(ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{u64, big}, u64, false, ty.Safe, ty.AbiRust)))
	b.assign(bb1, pl(fp), &mir.Cast{Kind: mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.ReifyFnPointer}, mir.CoercionImplicit), Operand: w.fnOp(rec), Ty: b.locals[fp].Ty})
	b.assign(bb1, pl(addr), &mir.Cast{Kind: mir.SimpleCast(mir.CastPointerExposeProvenance), Operand: cp(fp), Ty: u64})
	am := b.tmp(u64)
	b.assign(bb1, pl(am), binop(mir.BinRem, cp(addr), ci(u64, 4096)))
	p := b.printer(printf, bb1)
	p.printf("%llu %llu\n", cp(r), cp(am))
	b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
	b.ret(p.cur)
	w.define(main, b.finish(main))
	exe, _ := w.build(Options{})
	out, err := exec.Command("sh", "-c", "ulimit -s 1024 && "+exe).CombinedOutput()
	if err != nil || string(out) != "3000000 0\n" {
		t.Fatalf("got %q, %v; want \"3000000 0\\n\"", out, err)
	}
}
