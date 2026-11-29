package codegen

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// End-to-end tests of drops: Drop terminators calling drop glue shims
// (structs, tuples, arrays, slices, enums), drop order, replacing drops,
// explicit drop_in_place calls, empty glue, and virtual drops of trait
// objects through vtable slot 0.

// dropWorld declares `struct Noisy(i32)` with a Drop impl printing
// "drop <n>" and its drop glue.
type dropWorld struct {
	w      *world
	d      *dynEnv
	printf base.DefId
	noisy  *ty.Ty
	glue   ty.Instance
}

func newDropWorld(t *testing.T) *dropWorld {
	w, d := dynWorld(t)
	s := &dropWorld{w: w, d: d, printf: w.printfDecl()}
	i32 := ty.Types.I32
	s.noisy = w.structTy("Noisy", ty.ReprOptions{}, i32)
	drop := w.fnDecl("Noisy_drop", ty.AbiRust, ty.Types.Unit, ty.NewMutRef(s.noisy))
	{
		b := w.body(ty.Types.Unit, ty.NewMutRef(s.noisy))
		pr := b.printer(s.printf, b.bb())
		pr.printf("drop %d\n", cp(b.arg(0), deref, fld(0, i32)))
		b.ret(pr.cur)
		w.define(drop, b.finish(drop))
	}
	d.dropImpl(s.noisy, drop)
	// drop_in_place::<Noisy>: Drop::drop(&mut *p) (the field is an i32).
	s.glue = d.defineDropGlue(s.noisy, func(b *bodyB, bb mir.BasicBlock, self mir.Local) mir.BasicBlock {
		r := b.aggTmp(bb, ty.NewMutRef(s.noisy), aggRefMut(pl(self, deref)))
		next := b.bb()
		b.call(bb, w.fnOp(drop), pl(b.tmp(ty.Types.Unit)), next, mv(r))
		return next
	})
	return s
}

// mk builds a Noisy(n) operand.
func (s *dropWorld) mk(n int64) mir.Operand {
	return mir.ConstFromScalar(s.noisy, mir.ScalarFromUint(base.U128From64(uint64(n)), 4), base.Span{})
}

// TestDropOrder: locals dropped in reverse order, a struct whose glue drops
// its fields in order, a replacing drop before an assignment, an empty
// drop of an integer, and explicit drop_in_place calls (with and without
// glue).
func TestDropOrder(t *testing.T) {
	s := newDropWorld(t)
	w, d := s.w, s.d
	i32, i64 := ty.Types.I32, ty.Types.I64
	pair := w.structTy("Pair", ty.ReprOptions{}, s.noisy, i64, s.noisy)
	d.defineDropGlue(pair, func(b *bodyB, bb mir.BasicBlock, self mir.Local) mir.BasicBlock {
		bb = b.dropTerm(bb, pl(self, deref, fld(0, s.noisy)))
		return b.dropTerm(bb, pl(self, deref, fld(2, s.noisy)))
	})
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		x := b.aggTmp(bb, s.noisy, aggAdt(s.noisy, 0, ci(i32, 1)))
		p := b.aggTmp(bb, pair, aggAdt(pair, 0, aggOp(b, bb, s.noisy, ci(i32, 2)), ci(i64, 0), aggOp(b, bb, s.noisy, ci(i32, 3))))
		y := b.aggTmp(bb, s.noisy, aggAdt(s.noisy, 0, ci(i32, 4)))
		z := b.aggTmp(bb, i64, use_(ci(i64, 9)))
		pr := b.printer(s.printf, bb)
		pr.printf("start\n")
		// x = Noisy(5): drop the old value first.
		next := b.bb()
		b.term(pr.cur, &mir.Drop{Place: pl(x), Target: next, Unwind: mir.UnwindActionContinue, Replace: true, Drop: mir.NoBlock})
		b.assign(next, pl(x), aggAdt(s.noisy, 0, ci(i32, 5)))
		// drop_in_place::<Noisy>(&raw mut t) and drop_in_place::<i64>(&raw mut z).
		tmp := b.aggTmp(next, s.noisy, aggAdt(s.noisy, 0, ci(i32, 6)))
		rp := b.aggTmp(next, ty.NewMutPtr(s.noisy), aggRaw(pl(tmp), ty.Mut))
		dip := d.dropInPlace()
		c1, c2 := b.bb(), b.bb()
		b.call(next, mir.ZeroSizedConstant(ty.NewFnDef(dip, ty.NewArgsFromTys(s.noisy)), base.Span{}), pl(b.tmp(ty.Types.Unit)), c1, cp(rp))
		zp := b.aggTmp(c1, ty.NewMutPtr(i64), aggRaw(pl(z), ty.Mut))
		b.call(c1, mir.ZeroSizedConstant(ty.NewFnDef(dip, ty.NewArgsFromTys(i64)), base.Span{}), pl(b.tmp(ty.Types.Unit)), c2, cp(zp))
		pr = b.printer(s.printf, c2)
		pr.printf("end %ld\n", cp(z))
		cur := b.dropTerm(pr.cur, pl(z))
		cur = b.dropTerm(cur, pl(y))
		cur = b.dropTerm(cur, pl(p))
		cur = b.dropTerm(cur, pl(x))
		b.aggRetI32(cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("start\ndrop 1\ndrop 6\nend 9\ndrop 4\ndrop 2\ndrop 3\ndrop 5\n", 0)
}

// dropSliceGlue builds the loop dropping n elements of type elem at
// pointer base (a `*mut elem`), returning the exit block.
func dropSliceGlue(b *bodyB, bb mir.BasicBlock, elem *ty.Ty, base0 mir.Operand, n mir.Operand) mir.BasicBlock {
	u := ty.Types.Usize
	head, body, done := b.bb(), b.bb(), b.bb()
	i := b.aggTmp(bb, u, use_(aggUsize(0)))
	cnt := b.aggTmp(bb, u, use_(n))
	p0 := b.aggTmp(bb, ty.NewMutPtr(elem), use_(base0))
	b.gotoBB(bb, head)
	c := b.aggTmp(head, ty.Types.Bool, binop(mir.BinLt, cp(i), cp(cnt)))
	b.term(head, mir.NewIf(mv(c), body, done))
	pi := b.aggTmp(body, ty.NewMutPtr(elem), binop(mir.BinOffset, cp(p0), cp(i)))
	b.assign(body, pl(i), binop(mir.BinAdd, cp(i), aggUsize(1)))
	next := b.dropTerm(body, pl(pi, deref))
	b.gotoBB(next, head)
	return done
}

// TestDropArraySliceTuple: drop glue of `[Noisy; 3]`, of the unsized
// `[Noisy]` (a wide `*mut [Noisy]` argument) dropped through `&mut
// [Noisy]`, and of `(Noisy, i32, Noisy)`.
func TestDropArraySliceTuple(t *testing.T) {
	s := newDropWorld(t)
	w, d := s.w, s.d
	i32 := ty.Types.I32
	arr := ty.NewArrayUsize(s.noisy, 3)
	sl := ty.NewSlice(s.noisy)
	tup := ty.NewTup(s.noisy, i32, s.noisy)
	d.defineDropGlue(arr, func(b *bodyB, bb mir.BasicBlock, self mir.Local) mir.BasicBlock {
		p := b.aggTmp(bb, ty.NewMutPtr(s.noisy), aggCast(mir.CastPtrToPtr, cp(self), ty.NewMutPtr(s.noisy)))
		return dropSliceGlue(b, bb, s.noisy, cp(p), aggUsize(3))
	})
	d.defineDropGlue(sl, func(b *bodyB, bb mir.BasicBlock, self mir.Local) mir.BasicBlock {
		n := b.aggTmp(bb, ty.Types.Usize, &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: cp(self)})
		p := b.aggTmp(bb, ty.NewMutPtr(s.noisy), aggCast(mir.CastPtrToPtr, cp(self), ty.NewMutPtr(s.noisy)))
		return dropSliceGlue(b, bb, s.noisy, cp(p), cp(n))
	})
	d.defineDropGlue(tup, func(b *bodyB, bb mir.BasicBlock, self mir.Local) mir.BasicBlock {
		bb = b.dropTerm(bb, pl(self, deref, fld(0, s.noisy)))
		return b.dropTerm(bb, pl(self, deref, fld(2, s.noisy)))
	})
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		a := b.aggTmp(bb, arr, aggArr(s.noisy, s.mk(1), s.mk(2), s.mk(3)))
		a2 := b.aggTmp(bb, ty.NewArrayUsize(s.noisy, 2), aggArr(s.noisy, s.mk(10), s.mk(11)))
		tp := b.aggTmp(bb, tup, aggTup(s.mk(20), ci(i32, 0), s.mk(21)))
		r := b.aggTmp(bb, ty.NewMutRef(ty.NewArrayUsize(s.noisy, 2)), aggRefMut(pl(a2)))
		sr := b.aggTmp(bb, ty.NewMutRef(sl), aggUnsize(mv(r), ty.NewMutRef(sl)))
		cur := b.dropTerm(bb, pl(sr, deref))
		pr := b.printer(s.printf, cur)
		pr.printf("--\n")
		cur = b.dropTerm(pr.cur, pl(tp))
		cur = b.dropTerm(cur, pl(a))
		b.aggRetI32(cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("drop 10\ndrop 11\n--\ndrop 20\ndrop 21\ndrop 1\ndrop 2\ndrop 3\n", 0)
}

// TestDropEnumGlue: the drop glue of `enum E { A(Noisy), B(i32), C(Noisy,
// Noisy) }` switches on the discriminant and drops the active fields.
func TestDropEnumGlue(t *testing.T) {
	s := newDropWorld(t)
	w, d := s.w, s.d
	i32 := ty.Types.I32
	e := w.enumTy("E", ty.ReprOptions{}, []*ty.Ty{s.noisy}, []*ty.Ty{i32}, []*ty.Ty{s.noisy, s.noisy})
	d.defineDropGlue(e, func(b *bodyB, bb mir.BasicBlock, self mir.Local) mir.BasicBlock {
		ba, bc, done := b.bb(), b.bb(), b.bb()
		dv := b.aggTmp(bb, ty.Types.Isize, &mir.Discriminant{Place: pl(self, deref)})
		b.aggSwitch(bb, cp(dv), u128s(0, 2), []mir.BasicBlock{ba, bc}, done)
		n := b.dropTerm(ba, pl(self, deref, mir.DowncastElem("V0", 0), fld(0, s.noisy)))
		b.gotoBB(n, done)
		n = b.dropTerm(bc, pl(self, deref, mir.DowncastElem("V2", 2), fld(0, s.noisy)))
		n = b.dropTerm(n, pl(self, deref, mir.DowncastElem("V2", 2), fld(1, s.noisy)))
		b.gotoBB(n, done)
		return done
	})
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		va := b.aggTmp(bb, e, aggAdt(e, 0, s.mk(1)))
		vb := b.aggTmp(bb, e, aggAdt(e, 1, ci(i32, 2)))
		vc := b.aggTmp(bb, e, aggAdt(e, 2, s.mk(3), s.mk(4)))
		cur := b.dropTerm(bb, pl(vc))
		pr := b.printer(s.printf, cur)
		pr.printf("b\n")
		cur = b.dropTerm(pr.cur, pl(vb))
		pr = b.printer(s.printf, cur)
		pr.printf("a\n")
		cur = b.dropTerm(pr.cur, pl(va))
		b.aggRetI32(cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("drop 3\ndrop 4\nb\na\ndrop 1\n", 0)
}

// TestDropVirtual: dropping `*b.0` of a Box-like `MyBox(*mut dyn Shape)`
// calls the drop glue stored in vtable slot 0 with the data pointer.
func TestDropVirtual(t *testing.T) { dropVirtual(t, false) }

// TestDropVirtualNullGlue: a type without drop glue has a null vtable
// slot 0 (rustc writes null and codegen null-checks it), so the virtual
// drop does nothing.
func TestDropVirtualNullGlue(t *testing.T) {
	dropVirtual(t, true)
}

func dropVirtual(t *testing.T, plainOnly bool) {
	s := newDropWorld(t)
	w, d := s.w, s.d
	i32, i64 := ty.Types.I32, ty.Types.I64
	shape := d.trait("Shape")
	area := d.method(shape, "area", ty.AbiRust, 1, i64, ty.NewImmRef(dynSelf))
	dynShape := d.dyn(shape)
	plain := w.structTy("Plain", ty.ReprOptions{}, i64)
	impl := func(name string, self *ty.Ty, val func(b *bodyB, bb mir.BasicBlock) mir.Operand) base.DefId {
		f := w.fnDecl(name, ty.AbiRust, i64, ty.NewImmRef(self))
		b := w.body(i64, ty.NewImmRef(self))
		bb := b.bb()
		b.assign(bb, pl(0), use_(val(b, bb)))
		b.ret(bb)
		w.define(f, b.finish(f))
		d.impl(area, self, ty.Instance{Def: ty.Item(f)})
		return f
	}
	nArea := impl("Noisy_area", s.noisy, func(b *bodyB, bb mir.BasicBlock) mir.Operand {
		return cp(b.aggTmp(bb, i64, aggCast(mir.CastIntToInt, cp(b.arg(0), deref, fld(0, i32)), i64)))
	})
	pArea := impl("Plain_area", plain, func(b *bodyB, bb mir.BasicBlock) mir.Operand { return cp(b.arg(0), deref, fld(0, i64)) })
	d.vtable(s.noisy, dynShape, d.instEntry(s.glue), 4, 4, d.fnEntry(nArea))
	d.vtable(plain, dynShape, dynNull, 8, 8, d.fnEntry(pArea))
	boxDyn := w.structTy("MyBoxDyn", ty.ReprOptions{}, ty.NewMutPtr(dynShape))
	// fn consume(b: MyBoxDyn) { print area; drop(*b.0) }
	consume := w.fnDecl("consume", ty.AbiRust, ty.Types.Unit, boxDyn)
	{
		b := w.body(ty.Types.Unit, boxDyn)
		bb, bb1 := b.bb(), b.bb()
		r := b.aggTmp(bb, ty.NewImmRef(dynShape), aggRef(pl(b.arg(0), fld(0, ty.NewMutPtr(dynShape)), deref)))
		a := b.tmp(i64)
		b.call(bb, d.methodOp(area, dynShape), pl(a), bb1, mv(r))
		pr := b.printer(s.printf, bb1)
		pr.printf("area %ld\n", cp(a))
		cur := b.dropTerm(pr.cur, pl(b.arg(0), fld(0, ty.NewMutPtr(dynShape)), deref))
		pr = b.printer(s.printf, cur)
		pr.printf("consumed\n")
		b.ret(pr.cur)
		w.define(consume, b.finish(consume))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		x := b.aggTmp(bb, s.noisy, aggAdt(s.noisy, 0, ci(i32, 7)))
		y := b.aggTmp(bb, plain, aggAdt(plain, 0, ci(i64, 8)))
		px := b.aggTmp(bb, ty.NewMutPtr(s.noisy), aggRaw(pl(x), ty.Mut))
		py := b.aggTmp(bb, ty.NewMutPtr(plain), aggRaw(pl(y), ty.Mut))
		dx := b.aggTmp(bb, ty.NewMutPtr(dynShape), aggUnsize(mv(px), ty.NewMutPtr(dynShape)))
		dy := b.aggTmp(bb, ty.NewMutPtr(dynShape), aggUnsize(mv(py), ty.NewMutPtr(dynShape)))
		bb1, bb2 := b.bb(), b.bb()
		if plainOnly {
			b.gotoBB(bb, bb1)
			b.call(bb1, w.fnOp(consume), pl(b.tmp(ty.Types.Unit)), bb2, aggOp(b, bb1, boxDyn, mv(dy)))
		} else {
			b.call(bb, w.fnOp(consume), pl(b.tmp(ty.Types.Unit)), bb1, aggOp(b, bb, boxDyn, mv(dx)))
			b.gotoBB(bb1, bb2)
		}
		b.aggRetI32(bb2, 0)
		w.define(main, b.finish(main))
	}
	if plainOnly {
		w.expect("area 8\nconsumed\n", 0)
		return
	}
	w.expect("area 7\ndrop 7\nconsumed\n", 0)
}
