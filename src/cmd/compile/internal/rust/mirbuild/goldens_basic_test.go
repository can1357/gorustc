package mirbuild_test

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// DSL builders of the golden bodies: operators, calls, drops, loops. Each
// builder mirrors its testdata/src file; typeck adjustments are written
// where rustc's type checker inserts them (see the comments).

const (
	opAdd = hir.BinAdd
	opSub = hir.BinSub
	opMul = hir.BinMul
	opDiv = hir.BinDiv
	opRem = hir.BinRem
	opXor = hir.BinBitXor
	opOr  = hir.BinBitOr
	opShl = hir.BinShl
	opShr = hir.BinShr
	opEq  = hir.BinEq
	opNe  = hir.BinNe
	opLt  = hir.BinLt
	opGt  = hir.BinGt
	opGe  = hir.BinGe
)

func one(name string, def base.DefId) map[string]base.DefId {
	return map[string]base.DefId{name: def}
}

func init() {
	arith := func(e *env) map[string]base.DefId {
		// a + b * 2 - 1
		f := e.fn("arith", T.I32)
		a, b := f.param("a", T.I32), f.param("b", T.I32)
		return one("arith", f.finish(f.block(
			f.bin(opSub, f.bin(opAdd, f.v(a), f.bin(opMul, f.v(b), f.lit(2, T.I32))), f.lit(1, T.I32)))))
	}
	goldenCases["arith_checked"] = arith
	goldenCases["arith_unchecked"] = arith

	goldenCases["div_rem"] = func(e *env) map[string]base.DefId {
		// (a / b) ^ (a % b)
		f := e.fn("div_rem", T.I32)
		a, b := f.param("a", T.I32), f.param("b", T.I32)
		return one("div_rem", f.finish(f.block(
			f.bin(opXor, f.bin(opDiv, f.v(a), f.v(b)), f.bin(opRem, f.v(a), f.v(b))))))
	}

	goldenCases["div_unsigned"] = func(e *env) map[string]base.DefId {
		f := e.fn("div_unsigned", T.U32)
		a, b := f.param("a", T.U32), f.param("b", T.U32)
		return one("div_unsigned", f.finish(f.block(f.bin(opDiv, f.v(a), f.v(b)))))
	}

	goldenCases["shifts"] = func(e *env) map[string]base.DefId {
		// (a << b) | (a >> 3): an unconstrained shift amount is i32.
		f := e.fn("shifts", T.U32)
		a, b := f.param("a", T.U32), f.param("b", T.U32)
		return one("shifts", f.finish(f.block(
			f.bin(opOr, f.bin(opShl, f.v(a), f.v(b)), f.bin(opShr, f.v(a), f.lit(3, T.I32))))))
	}

	goldenCases["unary"] = func(e *env) map[string]base.DefId {
		// (-a, !b, !a)
		f := e.fn("unary", ty.NewTup(T.I32, T.Bool, T.I32))
		a, b := f.param("a", T.I32), f.param("b", T.Bool)
		return one("unary", f.finish(f.block(
			f.tuple(f.un(hir.UnNeg, f.v(a)), f.un(hir.UnNot, f.v(b)), f.un(hir.UnNot, f.v(a))))))
	}

	goldenCases["compound_assign"] = func(e *env) map[string]base.DefId {
		f := e.fn("compound", T.I32)
		a, b := f.paramMut("a", T.I32), f.param("b", T.I32)
		return one("compound", f.finish(f.block(
			f.semi(f.assignOp(hir.AddAssign, f.v(a), f.v(b))),
			f.semi(f.assignOp(hir.MulAssign, f.v(a), f.lit(3, T.I32))),
			f.semi(f.assignOp(hir.ShlAssign, f.v(a), f.lit(1, T.I32))),
			f.semi(f.assignOp(hir.BitXorAssign, f.v(a), f.v(b))),
			f.v(a))))
	}

	goldenCases["logical"] = func(e *env) map[string]base.DefId {
		// a && b || c
		f := e.fn("logical", T.Bool)
		a, b, c := f.param("a", T.Bool), f.param("b", T.Bool), f.param("c", T.Bool)
		return one("logical", f.finish(f.block(f.or(f.and(f.v(a), f.v(b)), f.v(c)))))
	}

	goldenCases["compare"] = func(e *env) map[string]base.DefId {
		f := e.fn("compare", ty.NewTup(T.Bool, T.Bool, T.Bool))
		a, b, x := f.param("a", T.I32), f.param("b", T.I32), f.param("x", T.F64)
		return one("compare", f.finish(f.block(f.tuple(
			f.bin(opLt, f.v(a), f.v(b)),
			f.bin(opNe, f.v(a), f.v(b)),
			f.bin(opGe, f.v(x), f.floatLit("1.5", false, T.F64))))))
	}

	goldenCases["if_else"] = func(e *env) map[string]base.DefId {
		f := e.fn("if_else", T.I32)
		a := f.param("a", T.I32)
		return one("if_else", f.finish(f.block(
			f.if_(f.bin(opGt, f.v(a), f.lit(0, T.I32)), f.block(f.lit(1, T.I32)),
				f.if_(f.bin(opLt, f.v(a), f.lit(0, T.I32)), f.block(f.lit(2, T.I32)), f.block(f.lit(3, T.I32)))))))
	}

	goldenCases["if_no_else"] = func(e *env) map[string]base.DefId {
		f := e.fn("if_no_else", T.I32)
		a := f.param("a", T.I32)
		x := f.localMut("x", T.I32)
		return one("if_no_else", f.finish(f.block(
			f.let_(bind(x), f.lit(0, T.I32)),
			f.semi(f.if_(f.bin(opGt, f.v(a), f.lit(0, T.I32)), f.block(f.semi(f.assign(f.v(x), f.lit(1, T.I32)))), nil)),
			f.v(x))))
	}

	goldenCases["casts"] = func(e *env) map[string]base.DefId {
		f := e.fn("casts", ty.NewTup(T.I64, T.U8, T.F32, T.U32, T.I32))
		a, x, c, b := f.param("a", T.I32), f.param("f", T.F64), f.param("c", T.Char), f.param("b", T.Bool)
		return one("casts", f.finish(f.block(f.tuple(
			f.cast(f.v(a), T.I64), f.cast(f.v(x), T.U8), f.cast(f.v(a), T.F32), f.cast(f.v(c), T.U32), f.cast(f.v(b), T.I32)))))
	}

	goldenCases["call_simple"] = func(e *env) map[string]base.DefId {
		f := e.fn("call_simple", T.I32)
		x := f.param("x", T.I32)
		return one("call_simple", f.finish(f.block(f.call(e.id, f.call(e.id, f.v(x))))))
	}

	goldenCases["call_with_drop"] = func(e *env) map[string]base.DefId {
		f := e.fn("call_with_drop", T.I32)
		d := f.local("d", e.DTy)
		return one("call_with_drop", f.finish(f.block(
			f.let_(bind(d), f.call(e.mk)),
			f.call(e.id, f.field(f.v(d), 0)))))
	}

	goldenCases["drop_order"] = func(e *env) map[string]base.DefId {
		f := e.fn("drop_order", T.Unit)
		a, b, c, x := f.local("a", e.DTy), f.local("b", e.DTy), f.local("c", e.DTy), f.local("e", e.DTy)
		return one("drop_order", f.finish(f.block(
			f.let_(bind(a), f.call(e.mk)),
			f.let_(bind(b), f.call(e.mk)),
			f.semi(f.block(f.let_(bind(c), f.call(e.mk)))),
			f.let_(bind(x), f.call(e.mk)))))
	}

	goldenCases["moves"] = func(e *env) map[string]base.DefId {
		f := e.fn("moves", T.Unit)
		a, b := f.local("a", e.DTy), f.local("b", e.DTy)
		return one("moves", f.finish(f.block(
			f.let_(bind(a), f.call(e.mk)),
			f.let_(bind(b), f.v(a)),
			f.semi(f.call(e.useD, f.v(b))))))
	}

	goldenCases["move_in_branch"] = func(e *env) map[string]base.DefId {
		// The `if` is the body's tail expression.
		f := e.fn("move_in_branch", T.Unit)
		c := f.param("c", T.Bool)
		a := f.local("a", e.DTy)
		return one("move_in_branch", f.finish(f.block(
			f.let_(bind(a), f.call(e.mk)),
			f.if_(f.v(c), f.block(f.semi(f.call(e.useD, f.v(a)))), nil))))
	}

	goldenCases["temps_stmt"] = func(e *env) map[string]base.DefId {
		f := e.fn("temps_stmt", T.I32)
		x := f.local("x", T.I32)
		return one("temps_stmt", f.finish(f.block(
			f.let_(bind(x), f.field(f.call(e.mk), 0)),
			f.semi(f.call(e.id, f.field(f.call(e.mk), 0))),
			f.v(x))))
	}

	goldenCases["temps_extended"] = func(e *env) map[string]base.DefId {
		// `r.0` auto-derefs r.
		f := e.fn("temps_extended", T.I32)
		r := f.local("r", ty.NewImmRef(e.DTy))
		return one("temps_extended", f.finish(f.block(
			f.let_(bind(r), f.ref(f.call(e.mk))),
			f.field(f.autoDeref(f.v(r)), 0))))
	}

	goldenCases["tail_temp"] = func(e *env) map[string]base.DefId {
		f := e.fn("tail_temp", T.I32)
		a := f.local("a", e.DTy)
		return one("tail_temp", f.finish(f.block(
			f.let_(bind(a), f.call(e.mk)),
			f.call(e.id, f.field(f.call(e.mk), 0)))))
	}

	goldenCases["drop_replace"] = func(e *env) map[string]base.DefId {
		f := e.fn("drop_replace", T.Unit)
		a := f.localMut("a", e.DTy)
		return one("drop_replace", f.finish(f.block(
			f.let_(bind(a), f.call(e.mk)),
			f.semi(f.assign(f.v(a), f.call(e.mk))),
			f.semi(f.call(e.useD, f.v(a))))))
	}

	goldenCases["field_assign"] = func(e *env) map[string]base.DefId {
		f := e.fn("field_assign", T.I32)
		p := f.paramMut("p", e.P2Ty)
		return one("field_assign", f.finish(f.block(
			f.semi(f.assign(f.field(f.v(p), 0), f.lit(1, T.I32))),
			f.semi(f.assign(f.field(f.v(p), 1), f.call(e.mk))),
			f.semi(f.assign(f.field(f.field(f.v(p), 1), 0), f.lit(2, T.I32))),
			f.field(f.v(p), 0))))
	}

	goldenCases["return_nested"] = func(e *env) map[string]base.DefId {
		// The `if` is the inner block's tail; its then block diverges
		// (type `!`) and is coerced to `()`.
		f := e.fn("return_nested", T.I32)
		c := f.param("c", T.Bool)
		a, b := f.local("a", e.DTy), f.local("b", e.DTy)
		then := f.block(f.semi(f.ret(f.lit(1, T.I32)))).typed(T.Never)
		return one("return_nested", f.finish(f.block(
			f.let_(bind(a), f.call(e.mk)),
			f.semi(f.block(
				f.let_(bind(b), f.call(e.mk)),
				f.if_(f.v(c), f.neverToAny(then, T.Unit), nil))),
			f.lit(2, T.I32))))
	}

	goldenCases["loop_break_value"] = func(e *env) map[string]base.DefId {
		f := e.fn("loop_break_value", T.I32)
		n := f.paramMut("n", T.I32)
		l := f.label()
		then := f.block(f.semi(f.brk(l, f.v(n)))).typed(T.Never)
		return one("loop_break_value", f.finish(f.block(
			f.loop(l, T.I32,
				f.semi(f.if_(f.bin(opGt, f.v(n), f.lit(10, T.I32)), f.neverToAny(then, T.Unit), nil)),
				f.semi(f.assignOp(hir.AddAssign, f.v(n), f.lit(1, T.I32)))))))
	}

	goldenCases["while_loop"] = func(e *env) map[string]base.DefId {
		f := e.fn("while_loop", T.I32)
		n := f.param("n", T.I32)
		i, s := f.localMut("i", T.I32), f.localMut("s", T.I32)
		return one("while_loop", f.finish(f.block(
			f.let_(bind(i), f.lit(0, T.I32)),
			f.let_(bind(s), f.lit(0, T.I32)),
			f.semi(f.while_(nil, f.bin(opLt, f.v(i), f.v(n)),
				f.semi(f.assignOp(hir.AddAssign, f.v(s), f.v(i))),
				f.semi(f.assignOp(hir.AddAssign, f.v(i), f.lit(1, T.I32))))),
			f.v(s))))
	}

	goldenCases["while_let"] = func(e *env) map[string]base.DefId {
		f := e.fn("while_let", T.I32)
		o := f.paramMut("o", e.OptTy)
		s, v := f.localMut("s", T.I32), f.local("v", T.I32)
		return one("while_let", f.finish(f.block(
			f.let_(bind(s), f.lit(0, T.I32)),
			f.semi(f.whileLet(nil, variant(e.OptTy, 1, fp(0, bind(v))), f.v(o),
				f.semi(f.assignOp(hir.BitXorAssign, f.v(s), f.v(v))),
				f.semi(f.assign(f.v(o), f.unitCtor(e.OptTy, 0))))),
			f.v(s))))
	}

	goldenCases["for_loop"] = func(e *env) map[string]base.DefId {
		f := e.fn("for_loop", T.I32)
		s, x := f.localMut("s", T.I32), f.local("x", T.I32)
		head := f.strct(e.CounterTy, 0, []fe{{0, f.lit(0, T.I32)}}, nil)
		return one("for_loop", f.finish(f.block(
			f.let_(bind(s), f.lit(0, T.I32)),
			f.semi(f.forLoop(nil, bind(x), head, e.CounterTy, T.I32,
				f.semi(f.assignOp(hir.BitXorAssign, f.v(s), f.v(x))))),
			f.v(s))))
	}

	goldenCases["labeled_loops"] = func(e *env) map[string]base.DefId {
		// The inner loop (type `!`) is the tail of the outer loop's body,
		// which must be `()`; the diverging then blocks are coerced too.
		f := e.fn("labeled_loops", T.I32)
		i := f.localMut("i", T.I32)
		outer, inner := f.label(), f.label()
		brk := f.block(f.semi(f.brk(outer, nil))).typed(T.Never)
		cont := f.block(f.semi(f.cont(outer))).typed(T.Never)
		innerLoop := f.loop(inner, T.Never,
			f.semi(f.assignOp(hir.AddAssign, f.v(i), f.lit(1, T.I32))),
			f.semi(f.if_(f.call(e.cond), f.neverToAny(brk, T.Unit), nil)),
			f.if_(f.call(e.cond), f.neverToAny(cont, T.Unit), nil))
		return one("labeled_loops", f.finish(f.block(
			f.let_(bind(i), f.lit(0, T.I32)),
			f.semi(f.loop(outer, T.Unit, f.neverToAny(innerLoop, T.Unit))),
			f.v(i))))
	}

	goldenCases["labeled_block"] = func(e *env) map[string]base.DefId {
		f := e.fn("labeled_block", T.I32)
		c := f.param("c", T.Bool)
		x := f.local("x", T.I32)
		b := f.label()
		then := f.block(f.semi(f.brk(b, f.lit(1, T.I32)))).typed(T.Never)
		return one("labeled_block", f.finish(f.block(
			f.let_(bind(x), f.labeled(b, T.I32,
				f.semi(f.if_(f.v(c), f.neverToAny(then, T.Unit), nil)),
				f.lit(2, T.I32))),
			f.v(x))))
	}

	goldenCases["loop_drop"] = func(e *env) map[string]base.DefId {
		// The loop is the body's tail.
		f := e.fn("loop_drop", T.Unit)
		d := f.local("d", e.DTy)
		l := f.label()
		then := f.block(f.semi(f.brk(l, nil))).typed(T.Never)
		return one("loop_drop", f.finish(f.block(
			f.loop(l, T.Unit,
				f.let_(bind(d), f.call(e.mk)),
				f.semi(f.if_(f.call(e.cond), f.neverToAny(then, T.Unit), nil)),
				f.semi(f.call(e.useD, f.v(d)))))))
	}

	goldenCases["while_drop"] = func(e *env) map[string]base.DefId {
		// The while loop is the body's tail.
		f := e.fn("while_drop", T.Unit)
		n := f.param("n", T.I32)
		i, d := f.localMut("i", T.I32), f.local("_d", e.DTy)
		return one("while_drop", f.finish(f.block(
			f.let_(bind(i), f.lit(0, T.I32)),
			f.while_(nil, f.bin(opLt, f.v(i), f.v(n)),
				f.let_(bind(d), f.call(e.mk)),
				f.semi(f.assignOp(hir.AddAssign, f.v(i), f.lit(1, T.I32)))))))
	}

	goldenCases["never_if"] = func(e *env) map[string]base.DefId {
		// The else block's tail `return 2` is coerced to i32.
		f := e.fn("never_if", T.I32)
		c := f.param("c", T.Bool)
		x := f.local("x", T.I32)
		return one("never_if", f.finish(f.block(
			f.let_(bind(x), f.if_(f.v(c), f.block(f.lit(1, T.I32)), f.block(f.neverToAny(f.ret(f.lit(2, T.I32)), T.I32)))),
			f.v(x))))
	}

	goldenCases["never_loop"] = func(e *env) map[string]base.DefId {
		f := e.fn("never_loop", T.Never)
		return one("never_loop", f.finish(f.block(f.loop(nil, T.Never))))
	}

	goldenCases["never_call"] = func(e *env) map[string]base.DefId {
		// The then block's tail `fail()` is coerced to `()`.
		f := e.fn("never_call", T.I32)
		c := f.param("c", T.Bool)
		return one("never_call", f.finish(f.block(
			f.semi(f.if_(f.v(c), f.block(f.neverToAny(f.call(e.fail), T.Unit)), nil)),
			f.lit(3, T.I32))))
	}

	goldenCases["block_expr"] = func(e *env) map[string]base.DefId {
		f := e.fn("block_expr", T.I32)
		a := f.param("a", T.I32)
		b, c := f.local("b", T.I32), f.local("c", T.I32)
		return one("block_expr", f.finish(f.block(
			f.let_(bind(b), f.block(f.let_(bind(c), f.v(a)), f.v(c))),
			f.v(b))))
	}

	goldenCases["shadowing"] = func(e *env) map[string]base.DefId {
		f := e.fn("shadowing", T.I32)
		a0 := f.param("a", T.I32)
		a1, a2 := f.local("a", T.I32), f.local("a", ty.NewTup(T.I32, T.I32))
		return one("shadowing", f.finish(f.block(
			f.let_(bind(a1), f.v(a0)),
			f.let_(bind(a2), f.tuple(f.v(a1), f.v(a1))),
			f.field(f.v(a2), 1))))
	}

	goldenCases["named_const"] = func(e *env) map[string]base.DefId {
		f := e.fn("named_const", T.I32)
		return one("named_const", f.finish(f.block(f.namedConst(e.constK))))
	}

	goldenCases["str_lit"] = func(e *env) map[string]base.DefId {
		f := e.fn("str_lit", T.StaticStr)
		return one("str_lit", f.finish(f.block(f.strLit("hi"))))
	}

	goldenCases["let_uninit"] = func(e *env) map[string]base.DefId {
		f := e.fn("let_uninit", T.I32)
		c := f.param("c", T.Bool)
		x := f.local("x", T.I32)
		return one("let_uninit", f.finish(f.block(
			f.let_(bind(x), nil),
			f.semi(f.if_(f.v(c),
				f.block(f.semi(f.assign(f.v(x), f.lit(1, T.I32)))),
				f.block(f.semi(f.assign(f.v(x), f.lit(2, T.I32)))))),
			f.v(x))))
	}

	goldenCases["unit_return"] = func(e *env) map[string]base.DefId {
		f := e.fn("unit_return", T.Unit)
		a := f.param("a", T.I32)
		return one("unit_return", f.finish(f.block(f.semi(f.call(e.id, f.v(a))))))
	}

	goldenCases["char_float_lits"] = func(e *env) map[string]base.DefId {
		f := e.fn("char_float_lits", ty.NewTup(T.Char, T.F64, T.F32, T.U64, T.Bool))
		return one("char_float_lits", f.finish(f.block(f.tuple(
			f.charLit('x'), f.floatLit("1.5", false, T.F64), f.floatLit("2.0", true, T.F32), f.lit(7, T.U64), f.boolLit(false)))))
	}

	goldenCases["deref_ptr"] = func(e *env) map[string]base.DefId {
		f := e.fn("deref_ptr", T.I32)
		p := f.param("p", ty.NewImmPtr(T.I32))
		return one("deref_ptr", f.finish(f.block(f.block(f.deref(f.v(p))))))
	}

	goldenCases["refs"] = func(e *env) map[string]base.DefId {
		f := e.fn("refs", T.I32)
		x := f.paramMut("x", T.I32)
		r, s := f.local("r", ty.NewMutRef(T.I32)), f.local("s", ty.NewImmRef(T.I32))
		return one("refs", f.finish(f.block(
			f.let_(bind(r), f.refMut(f.v(x))),
			f.semi(f.assign(f.deref(f.v(r)), f.lit(5, T.I32))),
			f.let_(bind(s), f.ref(f.v(x))),
			f.deref(f.v(s)))))
	}

	goldenCases["raw_borrow"] = func(e *env) map[string]base.DefId {
		f := e.fn("raw_borrow", ty.NewMutPtr(T.I32))
		x := f.paramMut("x", T.I32)
		p, q := f.local("p", ty.NewMutPtr(T.I32)), f.local("_q", ty.NewImmPtr(T.I32))
		return one("raw_borrow", f.finish(f.block(
			f.let_(bind(p), f.raw(ty.Mut, f.v(x))),
			f.let_(bind(q), f.raw(ty.Immut, f.v(x))),
			f.v(p))))
	}

	goldenCases["method_autoref"] = func(e *env) map[string]base.DefId {
		// `s.get()` autorefs the receiver.
		f := e.fn("method_autoref", T.I32)
		s := f.param("s", e.STy)
		return one("method_autoref", f.finish(f.block(f.method(e.sGet, ty.GenericArgs{}, f.autoRef(f.v(s), thir.BorrowShared)))))
	}

	goldenCases["unsize"] = func(e *env) map[string]base.DefId {
		// &[i32; 3] -> &[i32] reborrows, then unsizes.
		f := e.fn("unsize", ty.NewImmRef(ty.NewSlice(T.I32)))
		a := f.param("a", ty.NewImmRef(ty.NewArrayUsize(T.I32, 3)))
		return one("unsize", f.finish(f.block(
			f.unsize(f.autoRef(f.autoDeref(f.v(a)), thir.BorrowShared), ty.NewImmRef(ty.NewSlice(T.I32))))))
	}

	goldenCases["param_pat"] = func(e *env) map[string]base.DefId {
		f := e.fn("param_pat", T.I32)
		a, b := f.local("a", T.I32), f.local("b", T.I32)
		f.paramPat(tuplePat(bind(a), bind(b)), ty.NewTup(T.I32, T.I32))
		return one("param_pat", f.finish(f.block(f.bin(opXor, f.v(a), f.v(b)))))
	}
}
