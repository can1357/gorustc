package codegen

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// End-to-end tests of aggregates: structs, tuples, arrays and slices by
// value and by reference, bounds and overflow checks, enums with direct
// tags and niches, unions, raw and wide pointers, #[track_caller]. The
// helpers prefixed `agg` are shared by the dyn/drop/unwind/runtime/stress
// test files.

// ---------------------------------------------------------------------------
// Shared helpers

// aggWorld returns a new world whose is_sized_raw answers structurally:
// the harness has no `Sized` lang item for the trait solver, and layouts
// of pointers to str, slices and trait objects ask whether the pointee is
// sized.
func aggWorld(t testing.TB) *world {
	w := newWorld(t)
	middle.IsSizedRawQuery.ProvideFor(w.tcx, func(tcx *middle.Ctxt, k middle.TyInput) bool {
		return aggIsSized(tcx, k.Ty)
	})
	return w
}

// aggIsSized reports whether a type of the test worlds is sized.
func aggIsSized(tcx *middle.Ctxt, t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Str, ty.Slice, ty.Dynamic, ty.Foreign:
		return false
	case ty.Tuple:
		f := t.TupleFields()
		return f.Len() == 0 || aggIsSized(tcx, f.At(f.Len()-1))
	case ty.Adt:
		a := t.AdtDef()
		if !a.IsStruct() {
			return true
		}
		fs := a.NonEnumVariant().Fields
		return len(fs) == 0 || aggIsSized(tcx, ty.Instantiate(tcx.TypeOf(fs[len(fs)-1].Did), t.Args()))
	}
	return true
}

// aggAdt builds variant v of ADT t from ops.
func aggAdt(t *ty.Ty, v int, ops ...mir.Operand) mir.Rvalue {
	return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: t.AdtDef().Did, Variant: mir.VariantIdx(v), Args: t.Args(), ActiveField: mir.NoField}, Operands: ops}
}

// aggUnion builds union t with field f initialized to op.
func aggUnion(t *ty.Ty, f int, op mir.Operand) mir.Rvalue {
	return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: t.AdtDef().Did, Args: t.Args(), ActiveField: mir.FieldIdx(f)}, Operands: []mir.Operand{op}}
}

// aggTup builds a tuple.
func aggTup(ops ...mir.Operand) mir.Rvalue {
	return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggTuple, ActiveField: mir.NoField}, Operands: ops}
}

// aggArr builds an array of elem.
func aggArr(elem *ty.Ty, ops ...mir.Operand) mir.Rvalue {
	return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: elem, ActiveField: mir.NoField}, Operands: ops}
}

// aggRef is `&p`, aggRefMut `&mut p`, aggRaw `&raw const p`.
func aggRef(p mir.Place) mir.Rvalue    { return &mir.Ref{Kind: mir.BorrowShared, Place: p} }
func aggRefMut(p mir.Place) mir.Rvalue { return &mir.Ref{Kind: mir.BorrowMut, Place: p} }
func aggRaw(p mir.Place, m ty.Mutability) mir.Rvalue {
	return &mir.RawPtr{Kind: mir.RawPtrKindFrom(m), Place: p}
}

// aggCast is a simple cast rvalue.
func aggCast(k mir.CastKindTag, op mir.Operand, t *ty.Ty) mir.Rvalue {
	return &mir.Cast{Kind: mir.SimpleCast(k), Operand: op, Ty: t}
}

// aggCoerce is a pointer coercion rvalue.
func aggCoerce(k ty.PointerCoercionKind, op mir.Operand, t *ty.Ty) mir.Rvalue {
	return &mir.Cast{Kind: mir.PointerCoercionCast(ty.PointerCoercion{Kind: k}, mir.CoercionImplicit), Operand: op, Ty: t}
}

// aggUnsize is an unsizing coercion of op to t.
func aggUnsize(op mir.Operand, t *ty.Ty) mir.Rvalue { return aggCoerce(ty.Unsize, op, t) }

// aggUsize returns a usize constant.
func aggUsize(v int64) mir.Operand { return ci(ty.Types.Usize, v) }

// aggTmp assigns rv to a new temporary of type t in bb and returns it.
func (b *bodyB) aggTmp(bb mir.BasicBlock, t *ty.Ty, rv mir.Rvalue) mir.Local {
	l := b.tmp(t)
	b.assign(bb, pl(l), rv)
	return l
}

// aggI32 converts an integer operand of type from to an i32 temporary
// (for printing with %d).
func (b *bodyB) aggI32(bb mir.BasicBlock, op mir.Operand, from *ty.Ty) mir.Operand {
	if from == ty.Types.I32 {
		return op
	}
	return cp(b.aggTmp(bb, ty.Types.I32, aggCast(mir.CastIntToInt, op, ty.Types.I32)))
}

// aggCallAt terminates bb with a call whose terminator has span sp.
func (b *bodyB) aggCallAt(bb mir.BasicBlock, sp base.Span, fn mir.Operand, dest mir.Place, target mir.BasicBlock, unwind mir.UnwindAction, args ...mir.Operand) {
	b.call(bb, fn, dest, target, args...)
	t := b.blocks[bb].Terminator
	t.SourceInfo.Span = sp
	t.Kind.(*mir.Call).Unwind = unwind
}

// aggNever is a destination for diverging calls.
func (b *bodyB) aggNever() mir.Place { return pl(b.tmp(ty.Types.Never)) }

// aggRetI32 stores v into the return place and returns from bb.
func (b *bodyB) aggRetI32(bb mir.BasicBlock, v int64) {
	b.assign(bb, pl(0), use_(ci(ty.Types.I32, v)))
	b.ret(bb)
}

// aggExitDecl declares libc `exit(i32) -> !`.
func aggExitDecl(w *world) base.DefId {
	return w.foreignFn("exit", false, ty.Types.Never, ty.Types.I32)
}

// aggStub defines `fn name(inputs) -> !` printing format with its
// arguments (each converted for printf: integers narrower than 32 bits to
// i32) and exiting with code.
func aggStub(w *world, printf, exit base.DefId, name, format string, code int64, inputs ...*ty.Ty) base.DefId {
	d := w.fnDecl(name, ty.AbiRust, ty.Types.Never, inputs...)
	b := w.body(ty.Types.Never, inputs...)
	bb := b.bb()
	var args []mir.Operand
	for i, in := range inputs {
		op := cp(b.arg(i))
		if intSize(in) < 4 && (in.Kind() == ty.Int || in.Kind() == ty.Uint || in.Kind() == ty.Bool) {
			op = b.aggI32(bb, op, in)
		}
		args = append(args, op)
	}
	p := b.printer(printf, bb)
	p.printf(format, args...)
	b.call(p.cur, w.fnOp(exit), b.aggNever(), mir.NoBlock, ci(ty.Types.I32, code))
	w.define(d, b.finish(d))
	return d
}

// aggCObj compiles C source src with `cc -c` and links the object into
// w's program.
func aggCObj(w *world, name, src string, flags ...string) {
	w.t.Helper()
	dir := w.t.TempDir()
	c := filepath.Join(dir, name+".c")
	o := filepath.Join(dir, name+".o")
	if err := os.WriteFile(c, []byte(src), 0o644); err != nil {
		w.t.Fatal(err)
	}
	args := append([]string{"-c", "-O1", "-o", o, c}, flags...)
	if out, err := exec.Command("cc", args...).CombinedOutput(); err != nil {
		w.t.Fatalf("cc %s: %v\n%s", name, err, out)
	}
	w.extraObjs = append(w.extraObjs, o)
}

// aggDiscrs serves explicit enum discriminants through a per-world
// eval_to_const_value_raw provider.
type aggDiscrs struct {
	w    *world
	mu   sync.Mutex
	vals map[base.DefId]mir.Scalar
}

func aggNewDiscrs(w *world) *aggDiscrs {
	d := &aggDiscrs{w: w, vals: map[base.DefId]mir.Scalar{}}
	middle.EvalToConstValueRawQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, k mir.GlobalIdInEnv) mir.EvalToConstValueResult {
		d.mu.Lock()
		defer d.mu.Unlock()
		s, ok := d.vals[k.Id.Instance.DefId()]
		if !ok {
			base.Bugf("test: no constant value for %v", k.Id.Instance)
		}
		return mir.EvalToConstValueResult{Value: mir.ScalarValue(s)}
	})
	return d
}

// enum declares an enum with an explicit discriminant per variant
// (truncated to the repr's integer size).
func (d *aggDiscrs) enum(name string, repr ty.ReprOptions, discrs []int64, variants ...[]*ty.Ty) *ty.Ty {
	w := d.w
	size := repr.DiscrType().Fixed.Size()
	if repr.DiscrType().Pointer {
		size = 8
	}
	ed := w.newDef(name, base.DefEnum)
	var vs []ty.VariantDef
	for i, fs := range variants {
		vd := w.tcx.CreateDef(ed, ty.DefPathData{Kind: ty.DPTypeNs, Name: fmt.Sprintf("V%d", i)}, middle.DefData{Kind: base.DefVariant})
		c := w.tcx.CreateDef(vd, ty.DefPathData{Kind: ty.DPAnonConst}, middle.DefData{Kind: base.DefAnonConst})
		u := base.U128From64(uint64(discrs[i]))
		if discrs[i] < 0 {
			u.Hi = ^uint64(0)
		}
		d.mu.Lock()
		d.vals[c] = mir.ScalarFromUint(u.Truncate(uint(size)*8), size)
		d.mu.Unlock()
		v := ty.VariantDef{Name: fmt.Sprintf("V%d", i), Def: vd, Discr: ty.VariantDiscr{Kind: ty.DiscrExplicit, Def: c}}
		for j, f := range fs {
			v.Fields = append(v.Fields, w.fieldDef(vd, fmt.Sprintf("f%d", j), f))
		}
		vs = append(vs, v)
	}
	return w.adt(ed, ty.AdtEnum, vs, repr, 0)
}

// aggReprInt returns `repr(<int>)`.
func aggReprInt(i ty.Integer, signed bool) ty.ReprOptions {
	return ty.ReprOptions{Int: ty.IntegerType{Fixed: i, Signed: signed}, HasInt: true}
}

// aggSwitch switches on an integer operand.
func (b *bodyB) aggSwitch(bb mir.BasicBlock, op mir.Operand, vals []base.Uint128, targets []mir.BasicBlock, otherwise mir.BasicBlock) {
	b.term(bb, &mir.SwitchInt{Discr: op, Targets: mir.NewSwitchTargets(vals, targets, otherwise)})
}

// aggBoundsStub defines the `panic_bounds_check(index, len) -> !` lang
// item printing rustc's message and exiting with 101.
func aggBoundsStub(w *world, printf, exit base.DefId) base.DefId {
	u := ty.Types.Usize
	return aggStub(w, printf, exit, "panic_bounds_check", "index out of bounds: the len is %2$zu but the index is %1$zu\n", 101, u, u)
}

// aggBoundsCheck appends `n = len; c = Lt(idx, n); assert(c, bounds)` to
// bb, continuing in a new block that it returns.
func (b *bodyB) aggBoundsCheck(bb mir.BasicBlock, idx mir.Operand, length mir.Operand) mir.BasicBlock {
	n := b.aggTmp(bb, ty.Types.Usize, use_(length))
	c := b.aggTmp(bb, ty.Types.Bool, binop(mir.BinLt, idx, cp(n)))
	next := b.bb()
	b.term(bb, &mir.Assert{Cond: mv(c), Expected: true, Msg: &mir.AssertKind{Kind: mir.AssertBoundsCheck, A: mv(n), B: idx}, Target: next, Unwind: mir.UnwindActionContinue})
	return next
}

// ---------------------------------------------------------------------------
// Structs and tuples

// TestAggScalarPairRef: a ScalarPair struct mutated through &mut and read
// through &, a (u8, u16) tuple swapped by value.
func TestAggScalarPairRef(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, i64, u8, u16 := ty.Types.I32, ty.Types.I64, ty.Types.U8, ty.Types.U16
	p := w.structTy("P", ty.ReprOptions{}, i32, i64)
	unit := ty.Types.Unit
	// fn bump(p: &mut P, k: i64) { p.a += 1; p.b *= k }
	bump := w.fnDecl("bump", ty.AbiRust, unit, ty.NewMutRef(p), i64)
	{
		b := w.body(unit, ty.NewMutRef(p), i64)
		bb := b.bb()
		b.assign(bb, pl(b.arg(0), deref, fld(0, i32)), binop(mir.BinAdd, cp(b.arg(0), deref, fld(0, i32)), ci(i32, 1)))
		b.assign(bb, pl(b.arg(0), deref, fld(1, i64)), binop(mir.BinMul, cp(b.arg(0), deref, fld(1, i64)), cp(b.arg(1))))
		b.ret(bb)
		w.define(bump, b.finish(bump))
	}
	// fn sum(p: &P) -> i64 { p.a as i64 + p.b }
	sum := w.fnDecl("sum", ty.AbiRust, i64, ty.NewImmRef(p))
	{
		b := w.body(i64, ty.NewImmRef(p))
		bb := b.bb()
		a := b.aggTmp(bb, i64, aggCast(mir.CastIntToInt, cp(b.arg(0), deref, fld(0, i32)), i64))
		b.assign(bb, pl(0), binop(mir.BinAdd, cp(a), cp(b.arg(0), deref, fld(1, i64))))
		b.ret(bb)
		w.define(sum, b.finish(sum))
	}
	tin, tout := ty.NewTup(u8, u16), ty.NewTup(u16, u8)
	// fn swap(t: (u8, u16)) -> (u16, u8) { (t.1, t.0) }
	swap := w.fnDecl("swap", ty.AbiRust, tout, tin)
	{
		b := w.body(tout, tin)
		bb := b.bb()
		b.assign(bb, pl(0), aggTup(cp(b.arg(0), fld(1, u16)), cp(b.arg(0), fld(0, u8))))
		b.ret(bb)
		w.define(swap, b.finish(swap))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		x := b.aggTmp(bb, p, aggAdt(p, 0, ci(i32, 5), ci(i64, 7)))
		r := b.aggTmp(bb, ty.NewMutRef(p), aggRefMut(pl(x)))
		bb1 := b.bb()
		b.call(bb, w.fnOp(bump), pl(b.tmp(unit)), bb1, mv(r), ci(i64, 3))
		s := b.tmp(i64)
		rs := b.aggTmp(bb1, ty.NewImmRef(p), aggRef(pl(x)))
		bb2 := b.bb()
		b.call(bb1, w.fnOp(sum), pl(s), bb2, mv(rs))
		tt := b.aggTmp(bb2, tin, aggTup(ci(u8, 200), ci(u16, 60000)))
		sw := b.tmp(tout)
		bb3 := b.bb()
		b.call(bb2, w.fnOp(swap), pl(sw), bb3, mv(tt))
		pr := b.printer(printf, bb3)
		pr.printf("%d %ld\n", cp(x, fld(0, i32)), cp(x, fld(1, i64)))
		pr.printf("%ld\n", cp(s))
		pr.printf("%d %d\n", b.aggI32(pr.cur, cp(sw, fld(0, u16)), u16), b.aggI32(pr.cur, cp(sw, fld(1, u8)), u8))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("6 21\n27\n60000 200\n", 0)
}

// TestAggSret: 40-byte structs returned through sret and passed by
// pointer (moved and copied), nested in another struct.
func TestAggSret(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, i64, u8 := ty.Types.I32, ty.Types.I64, ty.Types.U8
	big := w.structTy("Big", ty.ReprOptions{}, i64, i64, i64, i64, i32)
	outer := w.structTy("Outer", ty.ReprOptions{}, big, u8)
	f := func(i int) mir.PlaceElem {
		if i == 4 {
			return fld(4, i32)
		}
		return fld(i, i64)
	}
	// fn mk(s: i64) -> Big { Big { s, 2s, 3s, 4s, s as i32 + 1 } }
	mk := w.fnDecl("mk", ty.AbiRust, big, i64)
	{
		b := w.body(big, i64)
		bb := b.bb()
		s := cp(b.arg(0))
		m2 := b.aggTmp(bb, i64, binop(mir.BinMul, s, ci(i64, 2)))
		m3 := b.aggTmp(bb, i64, binop(mir.BinMul, s, ci(i64, 3)))
		m4 := b.aggTmp(bb, i64, binop(mir.BinMul, s, ci(i64, 4)))
		n := b.aggTmp(bb, i32, aggCast(mir.CastIntToInt, s, i32))
		n1 := b.aggTmp(bb, i32, binop(mir.BinAdd, cp(n), ci(i32, 1)))
		b.assign(bb, pl(0), aggAdt(big, 0, s, cp(m2), cp(m3), cp(m4), cp(n1)))
		b.ret(bb)
		w.define(mk, b.finish(mk))
	}
	// fn combine(a: Big, b: &Big) -> Big
	combine := w.fnDecl("combine", ty.AbiRust, big, big, ty.NewImmRef(big))
	{
		b := w.body(big, big, ty.NewImmRef(big))
		bb := b.bb()
		a, r := b.arg(0), b.arg(1)
		b.assign(bb, pl(0, f(0)), binop(mir.BinAdd, cp(a, f(0)), cp(r, deref, f(3))))
		b.assign(bb, pl(0, f(1)), binop(mir.BinSub, cp(a, f(1)), cp(r, deref, f(2))))
		b.assign(bb, pl(0, f(2)), binop(mir.BinMul, cp(a, f(2)), cp(r, deref, f(1))))
		b.assign(bb, pl(0, f(3)), use_(cp(a, f(3))))
		b.assign(bb, pl(0, f(4)), binop(mir.BinAdd, cp(a, f(4)), cp(r, deref, f(4))))
		b.ret(bb)
		w.define(combine, b.finish(combine))
	}
	// fn clobber(a: Big) -> i64 { a.f0 = 999; a.f0 + a.f1 }
	clobber := w.fnDecl("clobber", ty.AbiRust, i64, big)
	{
		b := w.body(i64, big)
		bb := b.bb()
		b.assign(bb, pl(b.arg(0), f(0)), use_(ci(i64, 999)))
		b.assign(bb, pl(0), binop(mir.BinAdd, cp(b.arg(0), f(0)), cp(b.arg(0), f(1))))
		b.ret(bb)
		w.define(clobber, b.finish(clobber))
	}
	// fn retag(o: Outer, t: u8) -> Outer { Outer { inner: o.inner, tag: o.tag + t } }
	retag := w.fnDecl("retag", ty.AbiRust, outer, outer, u8)
	{
		b := w.body(outer, outer, u8)
		bb := b.bb()
		t := b.aggTmp(bb, u8, binop(mir.BinAdd, cp(b.arg(0), fld(1, u8)), cp(b.arg(1))))
		b.assign(bb, pl(0), aggAdt(outer, 0, mv(b.arg(0), fld(0, big)), cp(t)))
		b.ret(bb)
		w.define(retag, b.finish(retag))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb0 := b.bb()
		x, y, z := b.tmp(big), b.tmp(big), b.tmp(big)
		bb1, bb2, bb3, bb4, bb5 := b.bb(), b.bb(), b.bb(), b.bb(), b.bb()
		b.call(bb0, w.fnOp(mk), pl(x), bb1, ci(i64, 10))
		b.call(bb1, w.fnOp(mk), pl(y), bb2, ci(i64, 3))
		ry := b.aggTmp(bb2, ty.NewImmRef(big), aggRef(pl(y)))
		b.call(bb2, w.fnOp(combine), pl(z), bb3, cp(x), mv(ry))
		c := b.tmp(i64)
		b.call(bb3, w.fnOp(clobber), pl(c), bb4, cp(x))
		o := b.aggTmp(bb4, outer, aggAdt(outer, 0, mv(z), ci(u8, 40)))
		o2 := b.tmp(outer)
		b.call(bb4, w.fnOp(retag), pl(o2), bb5, mv(o), ci(u8, 2))
		pr := b.printer(printf, bb5)
		pr.printf("%ld %ld %ld %ld %d\n", cp(o2, fld(0, big), f(0)), cp(o2, fld(0, big), f(1)), cp(o2, fld(0, big), f(2)), cp(o2, fld(0, big), f(3)), cp(o2, fld(0, big), f(4)))
		pr.printf("%ld %ld %d\n", cp(c), cp(x, f(0)), b.aggI32(pr.cur, cp(o2, fld(1, u8)), u8))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("22 11 180 40 15\n1019 10 42\n", 0)
}

// TestAggNestedTuple: nested tuples by value, partial moves and field
// writes through nested projections.
func TestAggNestedTuple(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, i64, f64, b8 := ty.Types.I32, ty.Types.I64, ty.Types.F64, ty.Types.Bool
	inner := ty.NewTup(i32, f64)
	outer := ty.NewTup(inner, i64, b8, ty.Types.Unit)
	// fn twist(t: ((i32, f64), i64, bool, ())) -> (i64, (i32, f64))
	res := ty.NewTup(i64, inner)
	twist := w.fnDecl("twist", ty.AbiRust, res, outer)
	{
		b := w.body(res, outer)
		bb, bt, bf := b.bb(), b.bb(), b.bb()
		b.term(bb, mir.NewIf(cp(b.arg(0), fld(2, b8)), bt, bf))
		b.assign(bt, pl(b.arg(0), fld(0, inner), fld(0, i32)), binop(mir.BinMul, cp(b.arg(0), fld(0, inner), fld(0, i32)), ci(i32, 10)))
		b.gotoBB(bt, bf)
		b.assign(bf, pl(0), aggTup(cp(b.arg(0), fld(1, i64)), mv(b.arg(0), fld(0, inner))))
		b.ret(bf)
		w.define(twist, b.finish(twist))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		in := b.aggTmp(bb, inner, aggTup(ci(i32, 7), cf64(2.5)))
		o := b.aggTmp(bb, outer, aggTup(mv(in), ci(i64, -9), cbool(true), mir.ZeroSizedConstant(ty.Types.Unit, base.Span{})))
		r1 := b.tmp(res)
		bb1 := b.bb()
		b.call(bb, w.fnOp(twist), pl(r1), bb1, cp(o))
		b.assign(bb1, pl(o, fld(2, b8)), use_(cbool(false)))
		b.assign(bb1, pl(o, fld(0, inner), fld(1, f64)), binop(mir.BinMul, cp(o, fld(0, inner), fld(1, f64)), cf64(4)))
		r2 := b.tmp(res)
		bb2 := b.bb()
		b.call(bb1, w.fnOp(twist), pl(r2), bb2, mv(o))
		pr := b.printer(printf, bb2)
		pr.printf("%ld %d %g\n", cp(r1, fld(0, i64)), cp(r1, fld(1, inner), fld(0, i32)), cp(r1, fld(1, inner), fld(1, f64)))
		pr.printf("%ld %d %g\n", cp(r2, fld(0, i64)), cp(r2, fld(1, inner), fld(0, i32)), cp(r2, fld(1, inner), fld(1, f64)))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("-9 70 2.5\n-9 7 10\n", 0)
}

// ---------------------------------------------------------------------------
// Arrays and slices

// TestAggArrayIndexBounds: arrays indexed by a variable behind a bounds
// check; the out-of-range index calls the panic_bounds_check lang item.
func TestAggArrayIndexBounds(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	exit := aggExitDecl(w)
	w.setLang(middle.LangItemPanicBoundsCheck, aggBoundsStub(w, printf, exit))
	i32, i64, u := ty.Types.I32, ty.Types.I64, ty.Types.Usize
	arr := ty.NewArrayUsize(i64, 5)
	// fn get(a: &[i64; 5], i: usize) -> i64 { a[i] }
	get := w.fnDecl("get", ty.AbiRust, i64, ty.NewImmRef(arr), u)
	{
		b := w.body(i64, ty.NewImmRef(arr), u)
		bb := b.bb()
		ok := b.aggBoundsCheck(bb, cp(b.arg(1)), aggUsize(5))
		b.assign(ok, pl(0), use_(cp(b.arg(0), deref, mir.IndexElem(b.arg(1)))))
		b.ret(ok)
		w.define(get, b.finish(get))
	}
	// fn set(a: &mut [i64; 5], i: usize, v: i64) { a[i] = v }
	set := w.fnDecl("set", ty.AbiRust, ty.Types.Unit, ty.NewMutRef(arr), u, i64)
	{
		b := w.body(ty.Types.Unit, ty.NewMutRef(arr), u, i64)
		bb := b.bb()
		ok := b.aggBoundsCheck(bb, cp(b.arg(1)), aggUsize(5))
		b.assign(ok, pl(b.arg(0), deref, mir.IndexElem(b.arg(1))), use_(cp(b.arg(2))))
		b.ret(ok)
		w.define(set, b.finish(set))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		a := b.aggTmp(bb, arr, aggArr(i64, ci(i64, 10), ci(i64, 20), ci(i64, 30), ci(i64, 40), ci(i64, 50)))
		// a[i] = a[i] * 3 for i = 3 by a local index.
		i := b.aggTmp(bb, u, use_(aggUsize(3)))
		ok := b.aggBoundsCheck(bb, cp(i), aggUsize(5))
		b.assign(ok, pl(a, mir.IndexElem(i)), binop(mir.BinMul, cp(a, mir.IndexElem(i)), ci(i64, 3)))
		ra := b.aggTmp(ok, ty.NewMutRef(arr), aggRefMut(pl(a)))
		n1 := b.bb()
		b.call(ok, w.fnOp(set), pl(b.tmp(ty.Types.Unit)), n1, mv(ra), aggUsize(0), ci(i64, -1))
		cur := n1
		var vs []mir.Local
		for _, idx := range []int64{0, 3, 4, 7} {
			r := b.aggTmp(cur, ty.NewImmRef(arr), aggRef(pl(a)))
			v := b.tmp(i64)
			next := b.bb()
			b.call(cur, w.fnOp(get), pl(v), next, mv(r), aggUsize(idx))
			vs = append(vs, v)
			cur = next
			if idx == 4 {
				pr := b.printer(printf, cur)
				pr.printf("%ld %ld %ld\n", cp(vs[0]), cp(vs[1]), cp(vs[2]))
				cur = pr.cur
			}
		}
		pr := b.printer(printf, cur)
		pr.printf("unreachable %ld\n", cp(vs[3]))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("-1 120 50\nindex out of bounds: the len is 5 but the index is 7\n", 101)
}

// TestAggSliceIndex: `&[i32; 4]` unsized to `&[i32]`, its length read
// with PtrMetadata, a loop summing the elements, writes through
// `&mut [i32]`, and an out-of-bounds index.
func TestAggSliceIndex(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	exit := aggExitDecl(w)
	w.setLang(middle.LangItemPanicBoundsCheck, aggBoundsStub(w, printf, exit))
	i32, u := ty.Types.I32, ty.Types.Usize
	sl := ty.NewSlice(i32)
	arr := ty.NewArrayUsize(i32, 4)
	// fn sum(s: &[i32]) -> i32 { let mut acc = 0; let mut i = 0; while i < s.len() { acc += s[i]; i += 1 } acc }
	sum := w.fnDecl("sum", ty.AbiRust, i32, ty.NewImmRef(sl))
	{
		b := w.body(i32, ty.NewImmRef(sl))
		bb0, head, body, done := b.bb(), b.bb(), b.bb(), b.bb()
		acc := b.aggTmp(bb0, i32, use_(ci(i32, 0)))
		i := b.aggTmp(bb0, u, use_(aggUsize(0)))
		n := b.aggTmp(bb0, u, &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: cp(b.arg(0))})
		b.gotoBB(bb0, head)
		c := b.aggTmp(head, ty.Types.Bool, binop(mir.BinLt, cp(i), cp(n)))
		b.term(head, mir.NewIf(mv(c), body, done))
		ok := b.aggBoundsCheck(body, cp(i), cp(n))
		b.assign(ok, pl(acc), binop(mir.BinAdd, cp(acc), cp(b.arg(0), deref, mir.IndexElem(i))))
		b.assign(ok, pl(i), binop(mir.BinAdd, cp(i), aggUsize(1)))
		b.gotoBB(ok, head)
		b.assign(done, pl(0), use_(cp(acc)))
		b.ret(done)
		w.define(sum, b.finish(sum))
	}
	// fn scale(s: &mut [i32], k: i32) { for x in s { *x *= k } } (by index)
	scale := w.fnDecl("scale", ty.AbiRust, ty.Types.Unit, ty.NewMutRef(sl), i32)
	{
		b := w.body(ty.Types.Unit, ty.NewMutRef(sl), i32)
		bb0, head, body, done := b.bb(), b.bb(), b.bb(), b.bb()
		i := b.aggTmp(bb0, u, use_(aggUsize(0)))
		n := b.aggTmp(bb0, u, &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: cp(b.arg(0))})
		b.gotoBB(bb0, head)
		c := b.aggTmp(head, ty.Types.Bool, binop(mir.BinLt, cp(i), cp(n)))
		b.term(head, mir.NewIf(mv(c), body, done))
		ok := b.aggBoundsCheck(body, cp(i), cp(n))
		b.assign(ok, pl(b.arg(0), deref, mir.IndexElem(i)), binop(mir.BinMul, cp(b.arg(0), deref, mir.IndexElem(i)), cp(b.arg(1))))
		b.assign(ok, pl(i), binop(mir.BinAdd, cp(i), aggUsize(1)))
		b.gotoBB(ok, head)
		b.ret(done)
		w.define(scale, b.finish(scale))
	}
	// fn at(s: &[i32], i: usize) -> i32 { s[i] }
	at := w.fnDecl("at", ty.AbiRust, i32, ty.NewImmRef(sl), u)
	{
		b := w.body(i32, ty.NewImmRef(sl), u)
		bb := b.bb()
		n := b.aggTmp(bb, u, &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: cp(b.arg(0))})
		ok := b.aggBoundsCheck(bb, cp(b.arg(1)), cp(n))
		b.assign(ok, pl(0), use_(cp(b.arg(0), deref, mir.IndexElem(b.arg(1)))))
		b.ret(ok)
		w.define(at, b.finish(at))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		a := b.aggTmp(bb, arr, aggArr(i32, ci(i32, 1), ci(i32, 2), ci(i32, 3), ci(i32, 4)))
		ra := b.aggTmp(bb, ty.NewImmRef(arr), aggRef(pl(a)))
		s := b.aggTmp(bb, ty.NewImmRef(sl), aggUnsize(mv(ra), ty.NewImmRef(sl)))
		n := b.aggTmp(bb, u, &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: cp(s)})
		s1, s2, e := b.tmp(i32), b.tmp(i32), b.tmp(i32)
		bb1, bb2, bb3, bb4 := b.bb(), b.bb(), b.bb(), b.bb()
		b.call(bb, w.fnOp(sum), pl(s1), bb1, cp(s))
		ma := b.aggTmp(bb1, ty.NewMutRef(arr), aggRefMut(pl(a)))
		ms := b.aggTmp(bb1, ty.NewMutRef(sl), aggUnsize(mv(ma), ty.NewMutRef(sl)))
		b.call(bb1, w.fnOp(scale), pl(b.tmp(ty.Types.Unit)), bb2, mv(ms), ci(i32, -3))
		ra2 := b.aggTmp(bb2, ty.NewImmRef(arr), aggRef(pl(a)))
		s3 := b.aggTmp(bb2, ty.NewImmRef(sl), aggUnsize(mv(ra2), ty.NewImmRef(sl)))
		b.call(bb2, w.fnOp(sum), pl(s2), bb3, cp(s3))
		pr := b.printer(printf, bb3)
		pr.printf("%zu %d %d %d\n", cp(n), cp(s1), cp(s2), cp(a, mir.ConstantIndexElem(3, 4, false)))
		b.call(pr.cur, w.fnOp(at), pl(e), bb4, cp(s3), aggUsize(4))
		pr = b.printer(printf, bb4)
		pr.printf("unreachable %d\n", cp(e))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("4 10 -30 -12\nindex out of bounds: the len is 4 but the index is 4\n", 101)
}

// TestAggConstIndexSubslice: constant indices from both ends and
// subslices of arrays (sized result) and slices (from the end).
func TestAggConstIndexSubslice(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, u := ty.Types.I32, ty.Types.Usize
	arr := ty.NewArrayUsize(i32, 6)
	sl := ty.NewSlice(i32)
	// fn ends(s: &[i32]) -> (i32, i32, usize, i32): s[1], s[len-2], len of s[1..len-1], sum of s[1..len-1][0] and [last]
	res := ty.NewTup(i32, i32, u, i32)
	ends := w.fnDecl("ends", ty.AbiRust, res, ty.NewImmRef(sl))
	{
		b := w.body(res, ty.NewImmRef(sl))
		bb := b.bb()
		s := b.arg(0)
		mid := b.aggTmp(bb, ty.NewImmRef(sl), aggRef(pl(s, deref, mir.SubsliceElem(1, 1, true))))
		n := b.aggTmp(bb, u, &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: cp(mid)})
		x := b.aggTmp(bb, i32, binop(mir.BinAdd, cp(mid, deref, mir.ConstantIndexElem(0, 2, false)), cp(mid, deref, mir.ConstantIndexElem(1, 2, true))))
		b.assign(bb, pl(0), aggTup(cp(s, deref, mir.ConstantIndexElem(1, 4, false)), cp(s, deref, mir.ConstantIndexElem(2, 4, true)), cp(n), cp(x)))
		b.ret(bb)
		w.define(ends, b.finish(ends))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		a := b.aggTmp(bb, arr, aggArr(i32, ci(i32, 1), ci(i32, 2), ci(i32, 3), ci(i32, 4), ci(i32, 5), ci(i32, 6)))
		// Array subslices: a[1..3] is [i32; 2]; a[2..len-1] (from end) is [i32; 3].
		sub := b.aggTmp(bb, ty.NewArrayUsize(i32, 2), use_(cp(a, mir.SubsliceElem(1, 3, false))))
		sub2 := b.aggTmp(bb, ty.NewImmRef(ty.NewArrayUsize(i32, 3)), aggRef(pl(a, mir.SubsliceElem(2, 1, true))))
		ra := b.aggTmp(bb, ty.NewImmRef(arr), aggRef(pl(a)))
		s := b.aggTmp(bb, ty.NewImmRef(sl), aggUnsize(mv(ra), ty.NewImmRef(sl)))
		r := b.tmp(res)
		bb1 := b.bb()
		b.call(bb, w.fnOp(ends), pl(r), bb1, mv(s))
		pr := b.printer(printf, bb1)
		pr.printf("%d %d %d %d\n", cp(a, mir.ConstantIndexElem(1, 6, false)), cp(a, mir.ConstantIndexElem(1, 6, true)), cp(a, mir.ConstantIndexElem(2, 6, true)), cp(a, mir.ConstantIndexElem(5, 6, false)))
		pr.printf("%d %d %d %d %d\n", cp(sub, mir.ConstantIndexElem(0, 2, false)), cp(sub, mir.ConstantIndexElem(1, 2, false)),
			cp(sub2, deref, mir.ConstantIndexElem(0, 3, false)), cp(sub2, deref, mir.ConstantIndexElem(1, 3, false)), cp(sub2, deref, mir.ConstantIndexElem(2, 3, false)))
		pr.printf("%d %d %zu %d\n", cp(r, fld(0, i32)), cp(r, fld(1, i32)), cp(r, fld(2, u)), cp(r, fld(3, i32)))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("2 6 5 6\n2 3 3 4 5\n2 5 4 7\n", 0)
}

// TestAggArrayRepeat: `[x; N]` repeats, small arrays by value in
// registers and larger ones by pointer, returned arrays.
func TestAggArrayRepeat(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, i64, u16 := ty.Types.I32, ty.Types.I64, ty.Types.U16
	a3 := ty.NewArrayUsize(u16, 3)
	a2 := ty.NewArrayUsize(i64, 2)
	a8 := ty.NewArrayUsize(i64, 8)
	// fn rev3(a: [u16; 3]) -> [u16; 3]
	rev3 := w.fnDecl("rev3", ty.AbiRust, a3, a3)
	{
		b := w.body(a3, a3)
		bb := b.bb()
		ix := func(i uint64) mir.Operand { return cp(b.arg(0), mir.ConstantIndexElem(i, 3, false)) }
		b.assign(bb, pl(0), aggArr(u16, ix(2), ix(1), ix(0)))
		b.ret(bb)
		w.define(rev3, b.finish(rev3))
	}
	// fn pair(x: i64) -> [i64; 2] { [x, -x] }
	pair := w.fnDecl("pair", ty.AbiRust, a2, i64)
	{
		b := w.body(a2, i64)
		bb := b.bb()
		n := b.aggTmp(bb, i64, &mir.UnaryOp{Op: mir.UnNeg, Operand: cp(b.arg(0))})
		b.assign(bb, pl(0), aggArr(i64, cp(b.arg(0)), cp(n)))
		b.ret(bb)
		w.define(pair, b.finish(pair))
	}
	// fn total(a: [i64; 8]) -> i64 (sum by loop)
	total := w.fnDecl("total", ty.AbiRust, i64, a8)
	{
		b := w.body(i64, a8)
		bb0, head, body, done := b.bb(), b.bb(), b.bb(), b.bb()
		u := ty.Types.Usize
		acc := b.aggTmp(bb0, i64, use_(ci(i64, 0)))
		i := b.aggTmp(bb0, u, use_(aggUsize(0)))
		b.gotoBB(bb0, head)
		c := b.aggTmp(head, ty.Types.Bool, binop(mir.BinLt, cp(i), aggUsize(8)))
		b.term(head, mir.NewIf(mv(c), body, done))
		// Elements are weighted by their index to catch misplaced stores.
		ii := b.aggTmp(body, i64, aggCast(mir.CastIntToInt, cp(i), i64))
		i1 := b.aggTmp(body, i64, binop(mir.BinAdd, cp(ii), ci(i64, 1)))
		x := b.aggTmp(body, i64, binop(mir.BinMul, cp(b.arg(0), mir.IndexElem(i)), cp(i1)))
		b.assign(body, pl(acc), binop(mir.BinAdd, cp(acc), cp(x)))
		b.assign(body, pl(i), binop(mir.BinAdd, cp(i), aggUsize(1)))
		b.gotoBB(body, head)
		b.assign(done, pl(0), use_(cp(acc)))
		b.ret(done)
		w.define(total, b.finish(total))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		x := b.aggTmp(bb, a3, aggArr(u16, ci(u16, 1), ci(u16, 65535), ci(u16, 300)))
		r := b.tmp(a3)
		p := b.tmp(a2)
		bb1, bb2, bb3 := b.bb(), b.bb(), b.bb()
		b.call(bb, w.fnOp(rev3), pl(r), bb1, cp(x))
		b.call(bb1, w.fnOp(pair), pl(p), bb2, ci(i64, 1<<33))
		rep := b.aggTmp(bb2, a8, &mir.Repeat{Operand: ci(i64, 7), Count: ty.NewUsizeConst(8)})
		b.assign(bb2, pl(rep, mir.ConstantIndexElem(7, 8, false)), use_(ci(i64, 100)))
		tot := b.tmp(i64)
		b.call(bb2, w.fnOp(total), pl(tot), bb3, cp(rep))
		pr := b.printer(printf, bb3)
		ix := func(l mir.Local, i uint64) mir.Operand {
			return b.aggI32(pr.cur, cp(l, mir.ConstantIndexElem(i, 3, false)), u16)
		}
		pr.printf("%d %d %d\n", ix(r, 0), ix(r, 1), ix(r, 2))
		pr.printf("%ld %ld\n", cp(p, mir.ConstantIndexElem(0, 2, false)), cp(p, mir.ConstantIndexElem(1, 2, false)))
		pr.printf("%ld %ld\n", cp(tot), cp(rep, mir.ConstantIndexElem(0, 8, false)))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	// total = 7*(1+..+7) + 100*8 = 196 + 800.
	w.expect("300 65535 1\n8589934592 -8589934592\n996 7\n", 0)
}

// ---------------------------------------------------------------------------
// Enums

// TestAggEnumReprU8: `#[repr(u8)] enum E { A = 3, B(u32) = 10, C = 200 }`:
// discriminant reads, SetDiscriminant after a field write, the raw tag
// byte, and matching through SwitchInt.
func TestAggEnumReprU8(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, u8, u32 := ty.Types.I32, ty.Types.U8, ty.Types.U32
	ds := aggNewDiscrs(w)
	e := ds.enum("E", aggReprInt(ty.IntegerI8, false), []int64{3, 10, 200}, nil, []*ty.Ty{u32}, nil)
	// fn val(e: &E) -> i32 { match *e { A => -1, B(x) => x as i32, C => -3 } }
	val := w.fnDecl("val", ty.AbiRust, i32, ty.NewImmRef(e))
	{
		b := w.body(i32, ty.NewImmRef(e))
		bb, ba, bb_, bc, bu := b.bb(), b.bb(), b.bb(), b.bb(), b.bb()
		d := b.aggTmp(bb, u8, &mir.Discriminant{Place: pl(b.arg(0), deref)})
		b.aggSwitch(bb, cp(d), u128s(3, 10, 200), []mir.BasicBlock{ba, bb_, bc}, bu)
		b.aggRetI32(ba, -1)
		b.assign(bb_, pl(0), aggCast(mir.CastIntToInt, cp(b.arg(0), deref, mir.DowncastElem("V1", 1), fld(0, u32)), i32))
		b.ret(bb_)
		b.aggRetI32(bc, -3)
		b.term(bu, &mir.Unreachable{})
		w.define(val, b.finish(val))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		ea := b.aggTmp(bb, e, aggAdt(e, 0))
		eb := b.aggTmp(bb, e, aggAdt(e, 1, ci(u32, 77)))
		ec := b.aggTmp(bb, e, aggAdt(e, 2))
		// es = C; then es.B.0 = 5; SetDiscriminant(es, B).
		es := b.aggTmp(bb, e, aggAdt(e, 2))
		b.assign(bb, pl(es, mir.DowncastElem("V1", 1), fld(0, u32)), use_(ci(u32, 5)))
		b.stmt(bb, mir.NewSetDiscriminant(si0, pl(es), 1))
		cur := bb
		var vs, dsc []mir.Operand
		for _, x := range []mir.Local{ea, eb, ec, es} {
			r := b.aggTmp(cur, ty.NewImmRef(e), aggRef(pl(x)))
			v := b.tmp(i32)
			next := b.bb()
			b.call(cur, w.fnOp(val), pl(v), next, mv(r))
			vs = append(vs, cp(v))
			d := b.aggTmp(next, u8, &mir.Discriminant{Place: pl(x)})
			dsc = append(dsc, b.aggI32(next, cp(d), u8))
			cur = next
		}
		// The tag byte of C through a pointer cast.
		rp := b.aggTmp(cur, ty.NewImmPtr(e), aggRaw(pl(ec), ty.Immut))
		bp := b.aggTmp(cur, ty.NewImmPtr(u8), aggCast(mir.CastPtrToPtr, cp(rp), ty.NewImmPtr(u8)))
		tag := b.aggI32(cur, cp(bp, deref), u8)
		pr := b.printer(printf, cur)
		pr.printf("%d %d %d %d\n", vs...)
		pr.printf("%d %d %d %d\n", dsc...)
		pr.printf("%d\n", tag)
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("-1 77 -3 5\n3 10 200 10\n200\n", 0)
}

// TestAggEnumNegI32: `#[repr(i32)] enum N { Neg(i64) = -5, Zero = 0,
// Pos(u8) = 7 }`: negative discriminants read, switched on and widened.
func TestAggEnumNegI32(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, i64, u8 := ty.Types.I32, ty.Types.I64, ty.Types.U8
	ds := aggNewDiscrs(w)
	n := ds.enum("N", aggReprInt(ty.IntegerI32, true), []int64{-5, 0, 7}, []*ty.Ty{i64}, nil, []*ty.Ty{u8})
	// fn f(n: N) -> i64 { match n { Neg(x) => x * 2, Zero => 0, Pos(b) => b as i64 + 1000 } }
	f := w.fnDecl("f", ty.AbiRust, i64, n)
	{
		b := w.body(i64, n)
		bb, bn, bz, bp, bu := b.bb(), b.bb(), b.bb(), b.bb(), b.bb()
		d := b.aggTmp(bb, i32, &mir.Discriminant{Place: pl(b.arg(0))})
		b.aggSwitch(bb, cp(d), []base.Uint128{base.U128From64(0xFFFFFFFB), base.U128From64(0), base.U128From64(7)}, []mir.BasicBlock{bn, bz, bp}, bu)
		b.assign(bn, pl(0), binop(mir.BinMul, cp(b.arg(0), mir.DowncastElem("V0", 0), fld(0, i64)), ci(i64, 2)))
		b.ret(bn)
		b.assign(bz, pl(0), use_(ci(i64, 0)))
		b.ret(bz)
		x := b.aggTmp(bp, i64, aggCast(mir.CastIntToInt, cp(b.arg(0), mir.DowncastElem("V2", 2), fld(0, u8)), i64))
		b.assign(bp, pl(0), binop(mir.BinAdd, cp(x), ci(i64, 1000)))
		b.ret(bp)
		b.term(bu, &mir.Unreachable{})
		w.define(f, b.finish(f))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		vals := []mir.Local{
			b.aggTmp(bb, n, aggAdt(n, 0, ci(i64, -21))),
			b.aggTmp(bb, n, aggAdt(n, 1)),
			b.aggTmp(bb, n, aggAdt(n, 2, ci(u8, 255))),
		}
		cur := bb
		var rs, ds64 []mir.Operand
		for _, v := range vals {
			d := b.aggTmp(cur, i32, &mir.Discriminant{Place: pl(v)})
			d64 := b.aggTmp(cur, i64, aggCast(mir.CastIntToInt, cp(d), i64))
			ds64 = append(ds64, cp(d64))
			r := b.tmp(i64)
			next := b.bb()
			b.call(cur, w.fnOp(f), pl(r), next, cp(v))
			rs = append(rs, cp(r))
			cur = next
		}
		pr := b.printer(printf, cur)
		pr.printf("%ld %ld %ld\n", rs...)
		pr.printf("%ld %ld %ld\n", ds64...)
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("-42 0 1255\n-5 0 7\n", 0)
}

// TestAggEnumNicheBool: `enum E { A(bool), B, C, D }` stores B, C, D in
// the niche of the bool (bytes 2, 3, 4); the raw byte is observed by
// transmute and the variants are matched.
func TestAggEnumNicheBool(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, u8, b8 := ty.Types.I32, ty.Types.U8, ty.Types.Bool
	e := w.enumTy("E", ty.ReprOptions{}, []*ty.Ty{b8}, nil, nil, nil)
	// fn class(e: E) -> i32 { match e { A(b) => b as i32, B => 10, C => 20, D => 30 } }
	class := w.fnDecl("class", ty.AbiRust, i32, e)
	{
		b := w.body(i32, e)
		bb, ba, bb_, bc, bd, bu := b.bb(), b.bb(), b.bb(), b.bb(), b.bb(), b.bb()
		d := b.aggTmp(bb, ty.Types.Isize, &mir.Discriminant{Place: pl(b.arg(0))})
		b.aggSwitch(bb, cp(d), u128s(0, 1, 2, 3), []mir.BasicBlock{ba, bb_, bc, bd}, bu)
		b.assign(ba, pl(0), aggCast(mir.CastIntToInt, cp(b.arg(0), mir.DowncastElem("V0", 0), fld(0, b8)), i32))
		b.ret(ba)
		b.aggRetI32(bb_, 10)
		b.aggRetI32(bc, 20)
		b.aggRetI32(bd, 30)
		b.term(bu, &mir.Unreachable{})
		w.define(class, b.finish(class))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		vals := []mir.Local{
			b.aggTmp(bb, e, aggAdt(e, 0, cbool(false))),
			b.aggTmp(bb, e, aggAdt(e, 0, cbool(true))),
			b.aggTmp(bb, e, aggAdt(e, 1)),
			b.aggTmp(bb, e, aggAdt(e, 2)),
			b.aggTmp(bb, e, aggAdt(e, 3)),
		}
		cur := bb
		var raw, cls []mir.Operand
		for _, v := range vals {
			r := b.aggTmp(cur, u8, aggCast(mir.CastTransmute, cp(v), u8))
			raw = append(raw, b.aggI32(cur, cp(r), u8))
			c := b.tmp(i32)
			next := b.bb()
			b.call(cur, w.fnOp(class), pl(c), next, cp(v))
			cls = append(cls, cp(c))
			cur = next
		}
		pr := b.printer(printf, cur)
		pr.printf("%d %d %d %d %d\n", raw...)
		pr.printf("%d %d %d %d %d\n", cls...)
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("0 1 2 3 4\n0 1 10 20 30\n", 0)
}

// TestAggEnumNicheField: the niche of a bool inside a multi-field variant
// (`enum F { X(u32, bool, u16), Y, Z }`) and the char niche of
// `enum O { S(char), N }`.
func TestAggEnumNicheField(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, u32, u16, b8, ch := ty.Types.I32, ty.Types.U32, ty.Types.U16, ty.Types.Bool, ty.Types.Char
	f := w.enumTy("F", ty.ReprOptions{}, []*ty.Ty{u32, b8, u16}, nil, nil)
	o := w.enumTy("O", ty.ReprOptions{}, []*ty.Ty{ch}, nil)
	// fn fx(f: &F) -> i32 { match *f { X(a, b, c) => a + b + c, Y => -1, Z => -2 } }
	fx := w.fnDecl("fx", ty.AbiRust, i32, ty.NewImmRef(f))
	{
		b := w.body(i32, ty.NewImmRef(f))
		bb, bx, by, bz, bu := b.bb(), b.bb(), b.bb(), b.bb(), b.bb()
		d := b.aggTmp(bb, ty.Types.Isize, &mir.Discriminant{Place: pl(b.arg(0), deref)})
		b.aggSwitch(bb, cp(d), u128s(0, 1, 2), []mir.BasicBlock{bx, by, bz}, bu)
		dc := mir.DowncastElem("V0", 0)
		a := b.aggTmp(bx, i32, aggCast(mir.CastIntToInt, cp(b.arg(0), deref, dc, fld(0, u32)), i32))
		bv := b.aggTmp(bx, i32, aggCast(mir.CastIntToInt, cp(b.arg(0), deref, dc, fld(1, b8)), i32))
		c := b.aggTmp(bx, i32, aggCast(mir.CastIntToInt, cp(b.arg(0), deref, dc, fld(2, u16)), i32))
		ab := b.aggTmp(bx, i32, binop(mir.BinAdd, cp(a), cp(bv)))
		b.assign(bx, pl(0), binop(mir.BinAdd, cp(ab), cp(c)))
		b.ret(bx)
		b.aggRetI32(by, -1)
		b.aggRetI32(bz, -2)
		b.term(bu, &mir.Unreachable{})
		w.define(fx, b.finish(fx))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		fs := []mir.Local{
			b.aggTmp(bb, f, aggAdt(f, 0, ci(u32, 1000), cbool(true), ci(u16, 20))),
			b.aggTmp(bb, f, aggAdt(f, 1)),
			b.aggTmp(bb, f, aggAdt(f, 2)),
		}
		cur := bb
		var rs []mir.Operand
		for _, v := range fs {
			r := b.aggTmp(cur, ty.NewImmRef(f), aggRef(pl(v)))
			x := b.tmp(i32)
			next := b.bb()
			b.call(cur, w.fnOp(fx), pl(x), next, mv(r))
			rs = append(rs, cp(x))
			cur = next
		}
		os := b.aggTmp(cur, o, aggAdt(o, 0, mir.ConstFromScalar(ch, mir.ScalarFromUint(base.U128From64('Z'), 4), base.Span{})))
		on := b.aggTmp(cur, o, aggAdt(o, 1))
		rs = append(rs, cp(b.aggTmp(cur, u32, aggCast(mir.CastTransmute, cp(os), u32))))
		rs = append(rs, cp(b.aggTmp(cur, u32, aggCast(mir.CastTransmute, cp(on), u32))))
		dn := b.aggTmp(cur, ty.Types.Isize, &mir.Discriminant{Place: pl(on)})
		ds := b.aggTmp(cur, ty.Types.Isize, &mir.Discriminant{Place: pl(os)})
		rs = append(rs, cp(ds), cp(dn))
		pr := b.printer(printf, cur)
		pr.printf("%d %d %d %u %u %ld %ld\n", rs...)
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("1021 -1 -2 90 4294967295 0 1\n", 0)
}

// ---------------------------------------------------------------------------
// Unions, raw and wide pointers

// TestAggUnion: a union written through one field and read through the
// others (`union U { i: u32, f: f32, b: [u8; 4] }`), passed by value.
func TestAggUnion(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, u32, f32, u8 := ty.Types.I32, ty.Types.U32, ty.Types.F32, ty.Types.U8
	ud := w.newDef("U", base.DefUnion)
	a4 := ty.NewArrayUsize(u8, 4)
	un := w.adt(ud, ty.AdtUnion, []ty.VariantDef{{Name: "U", Def: ud, Fields: []ty.FieldDef{
		w.fieldDef(ud, "i", u32), w.fieldDef(ud, "f", f32), w.fieldDef(ud, "b", a4)}}}, ty.ReprOptions{}, 0)
	// fn flip(u: U) -> U { U { i: u.i ^ 0x80000000 } }
	flip := w.fnDecl("flip", ty.AbiRust, un, un)
	{
		b := w.body(un, un)
		bb := b.bb()
		x := b.aggTmp(bb, u32, binop(mir.BinBitXor, cp(b.arg(0), fld(0, u32)), ci(u32, 0x80000000)))
		b.assign(bb, pl(0), aggUnion(un, 0, cp(x)))
		b.ret(bb)
		w.define(flip, b.finish(flip))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		one := mir.ConstFromScalar(f32, mir.ScalarFromUint(base.U128From64(0x3fc00000), 4), base.Span{}) // 1.5
		u := b.aggTmp(bb, un, aggUnion(un, 1, one))
		r := b.tmp(un)
		bb1 := b.bb()
		b.call(bb, w.fnOp(flip), pl(r), bb1, cp(u))
		f64v := b.aggTmp(bb1, ty.Types.F64, aggCast(mir.CastFloatToFloat, cp(r, fld(1, f32)), ty.Types.F64))
		// Write a byte through the array view.
		b.assign(bb1, pl(u, fld(2, a4), mir.ConstantIndexElem(0, 4, false)), use_(ci(u8, 0x11)))
		pr := b.printer(printf, bb1)
		pr.printf("%u %d %g\n", cp(u, fld(0, u32)), b.aggI32(pr.cur, cp(u, fld(2, a4), mir.ConstantIndexElem(3, 4, false)), u8), cp(f64v))
		pr.printf("%x\n", cp(u, fld(0, u32)))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("1069547537 63 -1.5\n3fc00011\n", 0)
}

// TestAggStrRawPtr: `&str` constants, their length through PtrMetadata,
// the data pointer through a ptr-to-ptr cast, pointer offsets, and wide
// raw pointers built from (data, len) with AggRawPtr.
func TestAggStrRawPtr(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	i32, u8, u, str := ty.Types.I32, ty.Types.U8, ty.Types.Usize, ty.Types.Str
	sref := ty.NewImmRef(str)
	// fn sub(s: &str, from: usize, n: usize) -> &str (unchecked)
	sub := w.fnDecl("sub", ty.AbiRust, sref, sref, u, u)
	{
		b := w.body(sref, sref, u, u)
		bb := b.bb()
		p := b.aggTmp(bb, ty.NewImmPtr(u8), aggCast(mir.CastPtrToPtr, cp(b.arg(0)), ty.NewImmPtr(u8)))
		q := b.aggTmp(bb, ty.NewImmPtr(u8), binop(mir.BinOffset, cp(p), cp(b.arg(1))))
		raw := b.aggTmp(bb, ty.NewImmPtr(str), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggRawPtr, Ty: ty.NewImmPtr(str), Mutbl: ty.Immut, ActiveField: mir.NoField}, Operands: []mir.Operand{cp(q), cp(b.arg(2))}})
		b.assign(bb, pl(0), aggRef(pl(raw, deref)))
		b.ret(bb)
		w.define(sub, b.finish(sub))
	}
	// fn show(s: &str) { printf("[%.*s] %zu\n", len, ptr, len) }
	show := w.fnDecl("show", ty.AbiRust, ty.Types.Unit, sref)
	{
		b := w.body(ty.Types.Unit, sref)
		bb := b.bb()
		n := b.aggTmp(bb, u, &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: cp(b.arg(0))})
		n32 := b.aggTmp(bb, i32, aggCast(mir.CastIntToInt, cp(n), i32))
		p := b.aggTmp(bb, ty.NewImmPtr(u8), aggCast(mir.CastPtrToPtr, cp(b.arg(0)), ty.NewImmPtr(u8)))
		pr := b.printer(printf, bb)
		pr.printf("[%.*s] %zu\n", cp(n32), cp(p), cp(n))
		b.ret(pr.cur)
		w.define(show, b.finish(show))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb := b.bb()
		s := b.aggTmp(bb, sref, use_(w.strConst("hello, world")))
		t1 := b.tmp(sref)
		bb1, bb2, bb3 := b.bb(), b.bb(), b.bb()
		b.call(bb, w.fnOp(show), pl(b.tmp(ty.Types.Unit)), bb1, cp(s))
		b.call(bb1, w.fnOp(sub), pl(t1), bb2, cp(s), aggUsize(7), aggUsize(5))
		b.call(bb2, w.fnOp(show), pl(b.tmp(ty.Types.Unit)), bb3, cp(t1))
		// First byte through a deref of the thin pointer.
		p := b.aggTmp(bb3, ty.NewImmPtr(u8), aggCast(mir.CastPtrToPtr, cp(t1), ty.NewImmPtr(u8)))
		pr := b.printer(printf, bb3)
		pr.printf("%c\n", b.aggI32(pr.cur, cp(p, deref), u8))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}
	w.expect("[hello, world] 12\n[world] 5\nw\n", 0)
}

// ---------------------------------------------------------------------------
// Panics: overflow checks and #[track_caller]

// TestAggOverflowAsserts: each checked operation that overflows calls its
// panic_const_* lang item.
func TestAggOverflowAsserts(t *testing.T) {
	i32 := ty.Types.I32
	cases := []struct {
		name string
		item middle.LangItem
		msg  string
		// build appends the checked operation of x and y to bb and returns
		// the continuation and the result.
		build func(b *bodyB, bb mir.BasicBlock, x, y mir.Operand) (mir.BasicBlock, mir.Operand)
		x, y  int64
		want  string
	}{
		{"add", middle.LangItemPanicAddOverflow, "attempt to add with overflow", aggChecked(mir.BinAddWithOverflow, mir.BinAdd), 2147483600, 47, "2147483647\n"},
		{"sub", middle.LangItemPanicSubOverflow, "attempt to subtract with overflow", aggChecked(mir.BinSubWithOverflow, mir.BinSub), -2147483600, 48, "-2147483648\n"},
		{"mul", middle.LangItemPanicMulOverflow, "attempt to multiply with overflow", aggChecked(mir.BinMulWithOverflow, mir.BinMul), 65536, 32767, "2147418112\n"},
		{"div", middle.LangItemPanicDivZero, "attempt to divide by zero", aggCheckedDiv, 100, 0, ""},
		{"neg", middle.LangItemPanicNegOverflow, "attempt to negate with overflow", aggCheckedNeg, -2147483647, 0, "2147483647\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := aggWorld(t)
			printf := w.printfDecl()
			exit := aggExitDecl(w)
			w.setLang(c.item, aggStub(w, printf, exit, "panic_const_"+c.name, c.msg+"\n", 101))
			// fn op(x: i32, y: i32) -> i32 (checked)
			op := w.fnDecl("op", ty.AbiRust, i32, i32, i32)
			{
				b := w.body(i32, i32, i32)
				bb := b.bb()
				next, r := c.build(b, bb, cp(b.arg(0)), cp(b.arg(1)))
				b.assign(next, pl(0), use_(r))
				b.ret(next)
				w.define(op, b.finish(op))
			}
			main := w.cMain()
			{
				b := w.body(i32)
				bb := b.bb()
				cur := bb
				x, y := c.x, c.y
				if c.name == "div" {
					// A good division first.
					r := b.tmp(i32)
					next := b.bb()
					b.call(cur, w.fnOp(op), pl(r), next, ci(i32, 100), ci(i32, 7))
					pr := b.printer(printf, next)
					pr.printf("%d\n", cp(r))
					cur = pr.cur
				} else {
					r := b.tmp(i32)
					next := b.bb()
					b.call(cur, w.fnOp(op), pl(r), next, ci(i32, x), ci(i32, y))
					pr := b.printer(printf, next)
					pr.printf("%d\n", cp(r))
					cur = pr.cur
					if c.name == "mul" {
						y++
					} else {
						x += aggOverflowNudge(c.name)
					}
				}
				r := b.tmp(i32)
				next := b.bb()
				b.call(cur, w.fnOp(op), pl(r), next, ci(i32, x), ci(i32, y))
				pr := b.printer(printf, next)
				pr.printf("unreachable %d\n", cp(r))
				b.aggRetI32(pr.cur, 0)
				w.define(main, b.finish(main))
			}
			want := c.want
			if c.name == "div" {
				want = "14\n"
			}
			w.expect(want+c.msg+"\n", 101)
		})
	}
}

// aggOverflowNudge is added to the first operand to make the operation of
// a case overflow.
func aggOverflowNudge(name string) int64 {
	switch name {
	case "add":
		return 1
	case "sub", "neg":
		return -1
	}
	return 0
}

// aggChecked returns a builder of `r = op(x, y)` checked with an overflow
// assert.
func aggChecked(withOv, op mir.BinOp) func(b *bodyB, bb mir.BasicBlock, x, y mir.Operand) (mir.BasicBlock, mir.Operand) {
	return func(b *bodyB, bb mir.BasicBlock, x, y mir.Operand) (mir.BasicBlock, mir.Operand) {
		i32 := ty.Types.I32
		t := b.aggTmp(bb, ty.NewTup(i32, ty.Types.Bool), binop(withOv, x, y))
		next := b.bb()
		b.term(bb, &mir.Assert{Cond: cp(t, fld(1, ty.Types.Bool)), Expected: false, Msg: &mir.AssertKind{Kind: mir.AssertOverflow, Op: op, A: x, B: y}, Target: next, Unwind: mir.UnwindActionContinue})
		return next, cp(t, fld(0, i32))
	}
}

// aggCheckedDiv is `x / y` with the division-by-zero assert (the
// overflow assert of MIN / -1 is omitted).
func aggCheckedDiv(b *bodyB, bb mir.BasicBlock, x, y mir.Operand) (mir.BasicBlock, mir.Operand) {
	i32 := ty.Types.I32
	z := b.aggTmp(bb, ty.Types.Bool, binop(mir.BinEq, y, ci(i32, 0)))
	next := b.bb()
	b.term(bb, &mir.Assert{Cond: mv(z), Expected: false, Msg: &mir.AssertKind{Kind: mir.AssertDivisionByZero, A: x}, Target: next, Unwind: mir.UnwindActionContinue})
	return next, cp(b.aggTmp(next, i32, binop(mir.BinDiv, x, y)))
}

// aggCheckedNeg is `-x` with the negation overflow assert.
func aggCheckedNeg(b *bodyB, bb mir.BasicBlock, x, _ mir.Operand) (mir.BasicBlock, mir.Operand) {
	i32 := ty.Types.I32
	m := b.aggTmp(bb, ty.Types.Bool, binop(mir.BinEq, x, ci(i32, -2147483648)))
	next := b.bb()
	b.term(bb, &mir.Assert{Cond: mv(m), Expected: false, Msg: &mir.AssertKind{Kind: mir.AssertOverflowNeg, A: x}, Target: next, Unwind: mir.UnwindActionContinue})
	return next, cp(b.aggTmp(next, i32, &mir.UnaryOp{Op: mir.UnNeg, Operand: x}))
}

// aggLocationTy declares the `panic_location` lang item struct
// `Location { file: &str, line: u32, col: u32 }` (the layout the harness'
// const_caller_location fake writes).
func aggLocationTy(w *world) *ty.Ty {
	loc := w.structTy("Location", ty.ReprOptions{}, ty.NewImmRef(ty.Types.Str), ty.Types.U32, ty.Types.U32)
	w.setLang(middle.LangItemPanicLocation, loc.AdtDef().Did)
	return loc
}

// aggLocPrinter defines a function with symbol sym and signature
// (inputs..., &Location) printing "label file:line:col" (and its integer
// inputs) and, if diverge, calling exit(101). Declaring a
// #[track_caller] function with the same symbol and the signature without
// the location makes callers pass the implicit location argument to it.
func aggLocPrinter(w *world, printf, exit base.DefId, diverge bool, sym, label string, loc *ty.Ty, inputs ...*ty.Ty) {
	out := ty.Types.Unit
	if diverge {
		out = ty.Types.Never
	}
	all := append(append([]*ty.Ty(nil), inputs...), ty.NewImmRef(loc))
	d := w.fnDecl(sym+"$impl", ty.AbiRust, out, all...)
	w.mu.Lock()
	w.names[d] = sym
	w.mu.Unlock()
	b := w.body(out, all...)
	bb := b.bb()
	l := b.arg(len(inputs))
	str := ty.NewImmRef(ty.Types.Str)
	n := b.aggTmp(bb, ty.Types.Usize, &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: cp(l, deref, fld(0, str))})
	n32 := b.aggTmp(bb, ty.Types.I32, aggCast(mir.CastIntToInt, cp(n), ty.Types.I32))
	p := b.aggTmp(bb, ty.NewImmPtr(ty.Types.U8), aggCast(mir.CastPtrToPtr, cp(l, deref, fld(0, str)), ty.NewImmPtr(ty.Types.U8)))
	format := label + " %.*s:%u:%u"
	args := []mir.Operand{cp(n32), cp(p), cp(l, deref, fld(1, ty.Types.U32)), cp(l, deref, fld(2, ty.Types.U32))}
	for i := range inputs {
		format += " %zu"
		args = append(args, cp(b.arg(i)))
	}
	pr := b.printer(printf, bb)
	pr.printf(format+"\n", args...)
	if diverge {
		b.call(pr.cur, w.fnOp(exit), b.aggNever(), mir.NoBlock, ci(ty.Types.I32, 101))
	} else {
		b.ret(pr.cur)
	}
	w.define(d, b.finish(d))
}

// aggTrackCallerDecl declares (without defining) a #[track_caller]
// function with symbol sym.
func aggTrackCallerDecl(w *world, sym string, out *ty.Ty, inputs ...*ty.Ty) base.DefId {
	d := w.fnDecl(sym, ty.AbiRust, out, inputs...)
	w.setAttrs(d, &middle.CodegenFnAttrs{Flags: middle.AttrTrackCaller})
	return d
}

// TestAggTrackCaller: #[track_caller] functions receive the caller's
// location: direct calls, a #[track_caller] caller forwarding its own
// location, and the panic_bounds_check lang item called by an Assert.
func TestAggTrackCaller(t *testing.T) {
	w := aggWorld(t)
	printf := w.printfDecl()
	exit := aggExitDecl(w)
	loc := aggLocationTy(w)
	u, i32 := ty.Types.Usize, ty.Types.I32
	src := "fn main() {\n    here();\n      fwd();\n  let x = a[i];\n}\n"
	f := w.tcx.Sess().Sources.AddFile("src/main.rs", []byte(src), w.krate, base.Edition2021)
	at := func(line, col int) base.Span {
		off := 0
		for l := 1; l < line; l++ {
			for src[off] != '\n' {
				off++
			}
			off++
		}
		lo := f.Start + base.Pos(off+col-1)
		return base.Span{Lo: lo, Hi: lo + 1}
	}
	// here(): #[track_caller] printing its location.
	here := aggTrackCallerDecl(w, "here", ty.Types.Unit)
	aggLocPrinter(w, printf, exit, false, "here", "here", loc)
	// panic_bounds_check(index, len): #[track_caller] lang item.
	pbc := aggTrackCallerDecl(w, "pbc", ty.Types.Never, u, u)
	w.setLang(middle.LangItemPanicBoundsCheck, pbc)
	aggLocPrinter(w, printf, exit, true, "pbc", "bounds", loc, u, u)
	// #[track_caller] fn fwd() { here() }: here sees fwd's caller.
	fwd := w.fnDecl("fwd", ty.AbiRust, ty.Types.Unit)
	w.setAttrs(fwd, &middle.CodegenFnAttrs{Flags: middle.AttrTrackCaller})
	{
		b := w.body(ty.Types.Unit)
		bb, bb1 := b.bb(), b.bb()
		b.aggCallAt(bb, at(1, 1), w.fnOp(here), pl(b.tmp(ty.Types.Unit)), bb1, mir.UnwindActionContinue)
		b.ret(bb1)
		w.define(fwd, b.finish(fwd))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb, bb1, bb2 := b.bb(), b.bb(), b.bb()
		b.aggCallAt(bb, at(2, 5), w.fnOp(here), pl(b.tmp(ty.Types.Unit)), bb1, mir.UnwindActionContinue)
		b.aggCallAt(bb1, at(3, 7), w.fnOp(fwd), pl(b.tmp(ty.Types.Unit)), bb2, mir.UnwindActionContinue)
		arr := ty.NewArrayUsize(i32, 2)
		a := b.aggTmp(bb2, arr, aggArr(i32, ci(i32, 1), ci(i32, 2)))
		i := b.aggTmp(bb2, u, use_(aggUsize(9)))
		ok := b.aggBoundsCheck(bb2, cp(i), aggUsize(2))
		b.blocks[bb2].Terminator.SourceInfo.Span = at(4, 11)
		b.assign(ok, pl(0), use_(cp(a, mir.IndexElem(i))))
		b.ret(ok)
		w.define(main, b.finish(main))
	}
	w.expect("here src/main.rs:2:5\nhere src/main.rs:3:7\nbounds src/main.rs:4:11 9 2\n", 101)
}
