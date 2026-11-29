package mirbuild_test

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// DSL builders of the golden bodies: pattern matching, closures and
// coroutines, aggregates, indexing.

func init() {
	goldenCases["match_int"] = func(e *env) map[string]base.DefId {
		f := e.fn("match_int", T.I32)
		x := f.param("x", T.I32)
		return one("match_int", f.finish(f.block(f.match(f.v(x), T.I32,
			f.arm(pint(0, T.I32), f.lit(10, T.I32)),
			f.arm(pint(7, T.I32), f.lit(20, T.I32)),
			f.arm(wild(T.I32), f.lit(30, T.I32))))))
	}

	goldenCases["match_bool"] = func(e *env) map[string]base.DefId {
		f := e.fn("match_bool", T.I32)
		b := f.param("b", T.Bool)
		return one("match_bool", f.finish(f.block(f.match(f.v(b), T.I32,
			f.arm(pbool(true), f.lit(1, T.I32)),
			f.arm(pbool(false), f.lit(0, T.I32))))))
	}

	goldenCases["match_enum"] = func(e *env) map[string]base.DefId {
		f := e.fn("match_enum", T.I32)
		x := f.param("e", e.ETy)
		n, cx := f.local("n", T.I32), f.local("x", T.I32)
		return one("match_enum", f.finish(f.block(f.match(f.v(x), T.I32,
			f.arm(variant(e.ETy, 0), f.lit(0, T.I32)),
			f.arm(variant(e.ETy, 1, fp(0, bind(n))), f.v(n)),
			f.arm(variant(e.ETy, 2, fp(0, bind(cx))), f.v(cx))))))
	}

	goldenCases["match_range"] = func(e *env) map[string]base.DefId {
		f := e.fn("match_range", T.I32)
		x := f.param("x", T.U8)
		return one("match_range", f.finish(f.block(f.match(f.v(x), T.I32,
			f.arm(prange(0, 9, true, T.U8), f.lit(1, T.I32)),
			f.arm(prange(10, 20, false, T.U8), f.lit(2, T.I32)),
			f.arm(wild(T.U8), f.lit(3, T.I32))))))
	}

	goldenCases["match_slice"] = func(e *env) map[string]base.DefId {
		// Match ergonomics: the slice patterns are implicitly dereferenced
		// and bind by reference; `..` is a wildcard of the subslice type.
		f := e.fn("match_slice", T.I32)
		sl := ty.NewSlice(T.I32)
		s := f.param("s", ty.NewImmRef(sl))
		a1, a2, b2 := f.localRef("a", T.I32), f.localRef("a", T.I32), f.localRef("b", T.I32)
		return one("match_slice", f.finish(f.block(f.match(f.v(s), T.I32,
			f.arm(derefPat(s.ty, pslice(sl, nil, nil, nil), true), f.lit(0, T.I32)),
			f.arm(derefPat(s.ty, pslice(sl, []*Pat{bind(a1)}, nil, nil), true), f.deref(f.v(a1))),
			f.arm(derefPat(s.ty, pslice(sl, []*Pat{bind(a2)}, wild(sl), []*Pat{bind(b2)}), true),
				f.bin(opXor, f.deref(f.v(a2)), f.deref(f.v(b2))))))))
	}

	goldenCases["slice_rest"] = func(e *env) map[string]base.DefId {
		f := e.fn("slice_rest", ty.NewImmRef(ty.NewSlice(T.I32)))
		sl := ty.NewSlice(T.I32)
		s := f.param("s", ty.NewImmRef(sl))
		rest := f.localRef("rest", sl)
		// `rest @ ..` binds the `..` wildcard; the first arm is coerced to
		// the return type with a reborrow (`&*rest`): its region differs.
		return one("slice_rest", f.finish(f.block(f.match(f.v(s), s.ty,
			f.arm(derefPat(s.ty, pslice(sl, []*Pat{wild(T.I32)}, bindSub(rest, wild(sl)), nil), true),
				f.autoRef(f.autoDeref(f.v(rest)), thir.BorrowShared)),
			f.arm(derefPat(s.ty, pslice(sl, nil, nil, nil), true), f.v(s))))))
	}

	goldenCases["array_pat"] = func(e *env) map[string]base.DefId {
		f := e.fn("array_pat", T.I32)
		arr := ty.NewArrayUsize(T.I32, 4)
		a := f.param("a", arr)
		x, z := f.local("x", T.I32), f.local("z", T.I32)
		return one("array_pat", f.finish(f.block(
			f.let_(parray(arr, []*Pat{bind(x), wild(T.I32)}, wild(ty.NewArrayUsize(T.I32, 1)), []*Pat{bind(z)}), f.v(a)),
			f.bin(opXor, f.v(x), f.v(z)))))
	}

	goldenCases["match_str"] = func(e *env) map[string]base.DefId {
		f := e.fn("match_str", T.I32)
		s := f.param("s", T.StaticStr)
		return one("match_str", f.finish(f.block(f.match(f.v(s), T.I32,
			f.arm(pstr("a"), f.lit(1, T.I32)),
			f.arm(pstr("bc"), f.lit(2, T.I32)),
			f.arm(wild(T.StaticStr), f.lit(3, T.I32))))))
	}

	goldenCases["or_int"] = func(e *env) map[string]base.DefId {
		f := e.fn("or_int", T.I32)
		x := f.param("x", T.I32)
		return one("or_int", f.finish(f.block(f.match(f.v(x), T.I32,
			f.arm(por(T.I32, pint(1, T.I32), pint(2, T.I32), pint(5, T.I32)), f.lit(1, T.I32)),
			f.arm(wild(T.I32), f.lit(0, T.I32))))))
	}

	goldenCases["or_bindings"] = func(e *env) map[string]base.DefId {
		f := e.fn("or_bindings", T.I32)
		x := f.param("e", e.ETy)
		n := f.local("n", T.I32)
		return one("or_bindings", f.finish(f.block(f.match(f.v(x), T.I32,
			f.arm(por(e.ETy, variant(e.ETy, 1, fp(0, bind(n))), variant(e.ETy, 2, fp(0, bind(n)))), f.v(n)),
			f.arm(variant(e.ETy, 0), f.lit(0, T.I32))))))
	}

	goldenCases["match_guard"] = func(e *env) map[string]base.DefId {
		f := e.fn("match_guard", T.I32)
		o := f.param("o", e.OptTy)
		n := f.local("n", T.I32)
		return one("match_guard", f.finish(f.block(f.match(f.v(o), T.I32,
			f.armIf(variant(e.OptTy, 1, fp(0, bind(n))), f.bin(opGt, f.v(n), f.lit(0, T.I32)), f.v(n)),
			f.arm(variant(e.OptTy, 1, fp(0, wild(T.I32))), f.lit(1, T.I32)),
			f.arm(variant(e.OptTy, 0), f.lit(0, T.I32))))))
	}

	goldenCases["let_else"] = func(e *env) map[string]base.DefId {
		// The else block has no tail and diverges: type `!`.
		f := e.fn("let_else", T.I32)
		o := f.param("o", e.OptTy)
		v := f.local("v", T.I32)
		return one("let_else", f.finish(f.block(
			f.letElse(variant(e.OptTy, 1, fp(0, bind(v))), f.v(o), f.block(f.semi(f.ret(f.lit(0, T.I32)))).typed(T.Never)),
			f.v(v))))
	}

	goldenCases["if_let"] = func(e *env) map[string]base.DefId {
		f := e.fn("if_let", T.I32)
		o := f.param("o", e.OptTy)
		v := f.local("v", T.I32)
		return one("if_let", f.finish(f.block(
			f.if_(f.letExpr(variant(e.OptTy, 1, fp(0, bind(v))), f.v(o)), f.block(f.v(v)), f.block(f.lit(0, T.I32))))))
	}

	goldenCases["if_let_chain"] = func(e *env) map[string]base.DefId {
		// `let .. && let .. && x > y` is `(let && let) && x > y`.
		f := e.fn("if_let_chain", T.I32)
		a, b := f.param("a", e.OptTy), f.param("b", e.OptTy)
		x, y := f.local("x", T.I32), f.local("y", T.I32)
		cond := f.and(
			f.and(f.letExpr(variant(e.OptTy, 1, fp(0, bind(x))), f.v(a)), f.letExpr(variant(e.OptTy, 1, fp(0, bind(y))), f.v(b))),
			f.bin(opGt, f.v(x), f.v(y)))
		return one("if_let_chain", f.finish(f.block(
			f.if_(cond, f.block(f.v(x)), f.block(f.lit(0, T.I32))))))
	}

	goldenCases["match_ref_binding"] = func(e *env) map[string]base.DefId {
		f := e.fn("match_ref_binding", T.I32)
		s := f.param("s", ty.NewImmRef(e.STy))
		a := f.localRef("a", T.I32)
		return one("match_ref_binding", f.finish(f.block(f.match(f.deref(f.v(s)), T.I32,
			f.arm(leaf(e.STy, fp(0, bind(a))), f.deref(f.v(a)))))))
	}

	goldenCases["match_ergonomics"] = func(e *env) map[string]base.DefId {
		f := e.fn("match_ergonomics", T.I32)
		o := f.param("o", ty.NewImmRef(e.OptTy))
		n := f.localRef("n", T.I32)
		return one("match_ergonomics", f.finish(f.block(f.match(f.v(o), T.I32,
			f.arm(derefPat(o.ty, variant(e.OptTy, 1, fp(0, bind(n))), true), f.deref(f.v(n))),
			f.arm(derefPat(o.ty, variant(e.OptTy, 0), true), f.lit(0, T.I32))))))
	}

	goldenCases["match_tuple"] = func(e *env) map[string]base.DefId {
		f := e.fn("match_tuple", T.I32)
		t := f.param("t", ty.NewTup(T.Bool, T.Bool))
		return one("match_tuple", f.finish(f.block(f.match(f.v(t), T.I32,
			f.arm(tuplePat(pbool(true), pbool(true)), f.lit(1, T.I32)),
			f.arm(tuplePat(pbool(true), pbool(false)), f.lit(2, T.I32)),
			f.arm(tuplePat(pbool(false), wild(T.Bool)), f.lit(3, T.I32))))))
	}

	goldenCases["try_shaped"] = func(e *env) map[string]base.DefId {
		// The `return b` arm is coerced to the match type.
		f := e.fn("try_shaped", T.I32)
		fl := f.param("f", e.FlowTy)
		v, vi, b := f.local("v", T.I32), f.local("v", T.I32), f.local("b", T.I32)
		return one("try_shaped", f.finish(f.block(
			f.let_(bind(v), f.match(f.v(fl), T.I32,
				f.arm(variant(e.FlowTy, 0, fp(0, bind(vi))), f.v(vi)),
				f.arm(variant(e.FlowTy, 1, fp(0, bind(b))), f.neverToAny(f.ret(f.v(b)), T.I32)))),
			f.bin(opXor, f.v(v), f.lit(1, T.I32)))))
	}

	goldenCases["match_move_drop"] = func(e *env) map[string]base.DefId {
		f := e.fn("match_move_drop", T.I32)
		o := f.param("o", e.DOptTy)
		d := f.local("d", e.DTy)
		return one("match_move_drop", f.finish(f.block(f.match(f.v(o), T.I32,
			f.arm(variant(e.DOptTy, 1, fp(0, bind(d))), f.field(f.v(d), 0)),
			f.arm(variant(e.DOptTy, 0), f.lit(0, T.I32))))))
	}

	goldenCases["closure_by_ref"] = func(e *env) map[string]base.DefId {
		// `|| p.a ^ 1` captures `p.a` by shared reference.
		f := e.fn("closure_by_ref", T.I32)
		p := f.param("p", e.P2Ty)
		c := f.closure(ty.ClosureFn, T.I32, capRef(p, 0))
		cb := c.body
		c.set(cb.bin(opXor, cb.field(cb.v(p), 0), cb.lit(1, T.I32)))
		def := f.finish(f.block(f.callG(e.call0, ty.NewArgsFromTys(c.ty), f.closureExpr(c))))
		return map[string]base.DefId{"closure_by_ref": def, "closure_by_ref-{closure#0}": c.def}
	}

	goldenCases["closure_by_move"] = func(e *env) map[string]base.DefId {
		// `move || p.a` captures `p.a` (Copy) by value.
		f := e.fn("closure_by_move", T.I32)
		p := f.param("p", e.P2Ty)
		c := f.closure(ty.ClosureFn, T.I32, capMove(p, 0))
		cb := c.body
		c.set(cb.field(cb.v(p), 0))
		def := f.finish(f.block(f.callG(e.call0, ty.NewArgsFromTys(c.ty), f.closureExpr(c))))
		return map[string]base.DefId{"closure_by_move": def, "closure_by_move-{closure#0}": c.def}
	}

	goldenCases["closure_mut"] = func(e *env) map[string]base.DefId {
		// `|| n += 1` captures n by mutable reference (FnMut).
		f := e.fn("closure_mut", T.I32)
		n := f.localMut("n", T.I32)
		c := f.closure(ty.ClosureFnMut, T.Unit, capMut(n))
		cb := c.body
		c.set(cb.assignOp(hir.AddAssign, cb.v(n), cb.lit(1, T.I32)))
		def := f.finish(f.block(
			f.let_(bind(n), f.lit(0, T.I32)),
			f.semi(f.callG(e.callMut, ty.NewArgsFromTys(c.ty), f.closureExpr(c))),
			f.v(n)))
		return map[string]base.DefId{"closure_mut": def, "closure_mut-{closure#0}": c.def}
	}

	goldenCases["closure_once"] = func(e *env) map[string]base.DefId {
		// `move || use_d(d)` moves d out of its environment (FnOnce).
		f := e.fn("closure_once", T.Unit)
		d := f.local("d", e.DTy)
		c := f.closure(ty.ClosureFnOnce, T.Unit, capMove(d))
		cb := c.body
		c.set(cb.call(e.useD, cb.v(d)))
		def := f.finish(f.block(
			f.let_(bind(d), f.call(e.mk)),
			f.semi(f.callG(e.callOnce, ty.NewArgsFromTys(c.ty), f.closureExpr(c)))))
		return map[string]base.DefId{"closure_once": def, "closure_once-{closure#0}": c.def}
	}

	goldenCases["coroutine"] = func(e *env) map[string]base.DefId {
		f := e.fn("coroutine", T.Unit)
		c := f.coroutine(T.I32, T.Unit)
		cb := c.body
		c.set(cb.block(cb.semi(cb.yield_(cb.lit(1, T.I32))), cb.semi(cb.yield_(cb.lit(2, T.I32)))))
		def := f.finish(f.block(f.semi(f.callG(e.take, ty.NewArgsFromTys(c.ty), f.closureExpr(c)))))
		return map[string]base.DefId{"coroutine": def, "coroutine-{closure#0}": c.def}
	}

	goldenCases["struct_agg"] = func(e *env) map[string]base.DefId {
		// S { b: true, a }: fields in written order.
		f := e.fn("struct_agg", e.STy)
		a := f.param("a", T.I32)
		return one("struct_agg", f.finish(f.block(f.strct(e.STy, 0, []fe{{1, f.boolLit(true)}, {0, f.v(a)}}, nil))))
	}

	goldenCases["tuple_array_agg"] = func(e *env) map[string]base.DefId {
		f := e.fn("tuple_array_agg", ty.NewTup(ty.NewTup(T.I32, T.Bool), ty.NewArrayUsize(T.I32, 3)))
		a := f.param("a", T.I32)
		return one("tuple_array_agg", f.finish(f.block(f.tuple(
			f.tuple(f.v(a), f.boolLit(true)),
			f.array(T.I32, f.v(a), f.lit(1, T.I32), f.lit(2, T.I32))))))
	}

	goldenCases["repeat"] = func(e *env) map[string]base.DefId {
		f := e.fn("repeat", ty.NewArrayUsize(T.U8, 8))
		a := f.param("a", T.U8)
		return one("repeat", f.finish(f.block(f.repeat(f.v(a), 8))))
	}

	goldenCases["fru"] = func(e *env) map[string]base.DefId {
		f := e.fn("fru", e.S3Ty)
		s := f.param("s", e.S3Ty)
		return one("fru", f.finish(f.block(f.strct(e.S3Ty, 0, []fe{{1, f.lit(1, T.I32)}}, f.v(s)))))
	}

	goldenCases["enum_ctor"] = func(e *env) map[string]base.DefId {
		f := e.fn("enum_ctor", ty.NewTup(e.ETy, e.ETy, e.ETy, e.DTy))
		a := f.param("a", T.I32)
		return one("enum_ctor", f.finish(f.block(f.tuple(
			f.unitCtor(e.ETy, 0),
			f.ctor(e.ETy, 1, f.v(a)),
			f.strct(e.ETy, 2, []fe{{1, f.lit(2, T.I32)}, {0, f.v(a)}}, nil),
			f.ctor(e.DTy, 0, f.v(a))))))
	}

	goldenCases["index_array"] = func(e *env) map[string]base.DefId {
		f := e.fn("index_array", T.I32)
		a, i := f.param("a", ty.NewArrayUsize(T.I32, 4)), f.param("i", T.Usize)
		return one("index_array", f.finish(f.block(f.index(f.v(a), f.v(i)))))
	}

	goldenCases["index_slice"] = func(e *env) map[string]base.DefId {
		// Indexing auto-derefs the reference.
		f := e.fn("index_slice", T.I32)
		s, i := f.param("s", ty.NewImmRef(ty.NewSlice(T.I32))), f.param("i", T.Usize)
		return one("index_slice", f.finish(f.block(f.index(f.autoDeref(f.v(s)), f.v(i)))))
	}

	goldenCases["index_assign"] = func(e *env) map[string]base.DefId {
		f := e.fn("index_assign", T.Unit)
		a, i := f.param("a", ty.NewMutRef(ty.NewArrayUsize(T.I32, 3))), f.param("i", T.Usize)
		return one("index_assign", f.finish(f.block(
			f.semi(f.assign(f.index(f.autoDeref(f.v(a)), f.v(i)), f.lit(7, T.I32))))))
	}
}
