package mirbuild_test

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

// DSL builders of the golden bodies: `#[loop_match]` and ergonomic clones.

func init() {
	goldenCases["loop_match_int"] = func(e *env) map[string]base.DefId {
		// Diverging arm blocks (and the then/else blocks of arm 1) are
		// coerced from `!` to the state type.
		f := e.fn("loop_match_int", T.I32)
		n := f.paramMut("n", T.I32)
		state := f.localMut("state", T.U8)
		a, blk := f.label(), f.label()
		cc := func(v int64) *Expr {
			return f.neverToAny(f.block(f.semi(f.constContinue(blk, f.lit(v, T.U8)))).typed(T.Never), T.U8)
		}
		lm := f.loopMatch(a, blk, func() *Expr { return f.v(state) }, T.U8,
			f.arm(pint(0, T.U8), f.neverToAny(f.block(
				f.semi(f.assignOp(hir.AddAssign, f.v(n), f.lit(1, T.I32))),
				f.semi(f.constContinue(blk, f.lit(1, T.U8)))).typed(T.Never), T.U8)),
			f.arm(pint(1, T.U8), f.block(f.if_(f.bin(opGt, f.v(n), f.lit(3, T.I32)), cc(2), cc(0)))),
			f.arm(wild(T.U8), f.neverToAny(f.brk(a, nil), T.U8)))
		return one("loop_match_int", f.finish(f.block(
			f.let_(bind(state), f.lit(0, T.U8)),
			f.semi(lm),
			f.v(n))))
	}

	goldenCases["loop_match_enum"] = func(e *env) map[string]base.DefId {
		f := e.fn("loop_match_enum", T.I32)
		st := e.adt(e.local, "St", ty.AdtEnum, nil, unitV("A"), unitV("B"), unitV("C"), unitV("Done"))
		e.copyAdts[st.Did] = true
		stTy := ty.NewAdt(st, ty.GenericArgs{})
		n := f.paramMut("n", T.I32)
		state := f.localMut("state", stTy)
		a, blk := f.label(), f.label()
		toDone := f.block(f.semi(f.constContinue(blk, f.unitCtor(stTy, 3)))).typed(T.Never)
		lm := f.loopMatch(a, blk, func() *Expr { return f.v(state) }, stTy,
			f.arm(variant(stTy, 0), f.neverToAny(f.block(f.semi(f.constContinue(blk, f.unitCtor(stTy, 1)))).typed(T.Never), stTy)),
			f.arm(por(stTy, variant(stTy, 1), variant(stTy, 2)), f.neverToAny(f.block(
				f.semi(f.assignOp(hir.AddAssign, f.v(n), f.lit(1, T.I32))),
				f.semi(f.if_(f.bin(opGt, f.v(n), f.lit(3, T.I32)), f.neverToAny(toDone, T.Unit), nil)),
				f.semi(f.constContinue(blk, f.unitCtor(stTy, 2)))).typed(T.Never), stTy)),
			f.arm(variant(stTy, 3), f.neverToAny(f.brk(a, nil), stTy)))
		return one("loop_match_enum", f.finish(f.block(
			f.let_(bind(state), f.unitCtor(stTy, 0)),
			f.semi(lm),
			f.v(n))))
	}

	goldenCases["dot_use"] = func(e *env) map[string]base.DefId {
		// `#[derive(Clone)] struct U(i32); impl UseCloned for U {}`.
		u := e.adt(e.local, "U", ty.AdtStruct, nil, tupleV("U", T.I32))
		e.useCloned[u.Did] = true
		uTy := ty.NewAdt(u, ty.GenericArgs{})
		f := e.fn("dot_use", ty.NewTup(uTy, uTy))
		x := f.param("x", uTy)
		y := f.local("y", uTy)
		return one("dot_use", f.finish(f.block(
			f.let_(bind(y), f.byUse(f.v(x))),
			f.tuple(f.v(x), f.v(y)))))
	}

	goldenCases["lint_scopes"] = func(e *env) map[string]base.DefId {
		// matches!(*x, Some(_)) expands to an attributed match.
		is := e.fn("is_some", T.Bool)
		optU8 := e.optionOf(T.U8)
		x := is.param("x", ty.NewImmRef(optU8))
		isDef := is.finish(is.block(is.match(is.deref(is.v(x)), T.Bool,
			is.arm(variant(optU8, 1, fp(0, wild(T.U8))), is.boolLit(true)),
			is.arm(wild(optU8), is.boolLit(false))).attr("#[allow(non_exhaustive_omitted_patterns)]")))

		f := e.fn("f", T.U8)
		a := f.param("a", T.U8)
		f.paramAttr("#[allow(unused_variables)]")
		b := f.param("b", T.U8)
		c, d, x2 := f.local("c", T.U8), f.local("d", T.U8), f.local("e", T.U8)
		fDef := f.finish(f.block(
			f.let_(bind(c), f.v(a)).attr("#[allow(unused_variables)]"),
			f.let_(bind(d), f.block(
				f.let_(bind(x2), f.v(b)).attr("#[deny(unused)]"),
				f.v(x2))),
			f.match(f.v(d), T.U8,
				f.arm(pint(0, T.U8), f.lit(1, T.U8)),
				f.arm(wild(T.U8), f.block(f.block(f.lit(2, T.U8)).attr("#[allow(unused)]")))).attr("#[warn(dead_code)]")))
		return map[string]base.DefId{"is_some": isDef, "f": fDef}
	}
}
