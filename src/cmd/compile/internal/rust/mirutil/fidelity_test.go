package mirutil

import (
	"math"
	"os"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// fidelityEnv holds the definitions of testdata/fidelity.rs.
type fidelityEnv struct {
	*testEnv
	s, e, d, option *ty.AdtDef
	sTy, eTy, dTy   *ty.Ty
}

func newFidelityEnv(t *testing.T) *fidelityEnv {
	e := newTestEnv(t)
	fe := &fidelityEnv{testEnv: e}
	a := e.roots["a"]
	T := ty.Types
	fe.s = e.adt(a, "S", ty.AdtStruct, variant{name: "S", fields: []string{"a", "b"}, tys: []*ty.Ty{T.I32, T.U8}})
	fe.e = e.adt(a, "E", ty.AdtEnum,
		variant{name: "A", hasCtor: true, ctor: base.CtorFn, fields: []string{"0"}, tys: []*ty.Ty{T.U8}},
		variant{name: "B", fields: []string{"x"}, tys: []*ty.Ty{T.I64}},
		variant{name: "C", hasCtor: true, ctor: base.CtorConst})
	fe.d = e.adt(a, "D", ty.AdtStruct, variant{name: "D", hasCtor: true, ctor: base.CtorFn, fields: []string{"0"}, tys: []*ty.Ty{T.I32}})
	fe.sTy, fe.eTy, fe.dTy = ty.NewAdt(fe.s, ty.GenericArgs{}), ty.NewAdt(fe.e, ty.GenericArgs{}), ty.NewAdt(fe.d, ty.GenericArgs{})
	core := e.roots["core"]
	optMod := e.def(core, ty.DPTypeNs, "option", base.DefMod)
	tp := ty.NewParam(0, "T")
	fe.option = e.adt(optMod, "Option", ty.AdtEnum,
		variant{name: "None", hasCtor: true, ctor: base.CtorConst},
		variant{name: "Some", hasCtor: true, ctor: base.CtorFn, fields: []string{"0"}, tys: []*ty.Ty{tp}})
	e.typeParams(fe.option.Did, "T")
	stdOption := e.def(e.roots["std"], ty.DPTypeNs, "option", base.DefMod)
	e.visible[stdOption] = ty.VisibleParent{Parent: e.roots["std"], Name: "option"}
	e.reexport(fe.option.Did, stdOption, "Option", true)
	for _, v := range fe.option.Variants {
		e.generics[v.Def] = ty.NewGenerics(fe.option.Did, 1, nil, false)
	}
	for _, n := range []string{"f01_add", "f03_sub_mul", "f04_div", "f05_rem", "f06_shl", "f07_neg", "f08_not", "f09_cmp",
		"f10_if", "f11_loop", "f12_index", "f13_array", "f14_repeat", "f15_tuple", "f16_struct", "f17_field", "f18_match",
		"f19_enum_ctor", "f20_str", "f21_cast", "f22_ptr", "f23_drop", "f24_call", "f25_call_cleanup", "f26_char",
		"f27_float", "f28_unit", "f29_none", "f30_assign_field", "f31_slice_pat"} {
		e.fnDef(a, n)
	}
	e.typeOf[e.byName["f01_add"]] = ty.NewFnDef(e.byName["f01_add"], ty.GenericArgs{})
	e.typeOf[e.byName["f07_neg"]] = ty.NewFnDef(e.byName["f07_neg"], ty.GenericArgs{})
	return fe
}

func (fe *fidelityEnv) fnOp(name string) mir.Operand {
	return FunctionHandle(fe.tcx, fe.byName[name], ty.GenericArgs{}, base.Span{})
}

func cf64(v float64) mir.Operand {
	return mir.ConstFromScalar(ty.Types.F64, mir.Scalar{Int: ty.NewScalarInt(base.U128From64(math.Float64bits(v)), 8)}, base.Span{})
}

func overflow(op mir.BinOp, a, b mir.Operand) mir.AssertKind {
	return mir.AssertKind{Kind: mir.AssertOverflow, Op: op, A: a, B: b}
}

func tup2(a, b *ty.Ty) *ty.Ty { return ty.NewTup(a, b) }

// fidelityBodies hand-builds the MIR rustc emits for testdata/fidelity.rs
// with -Zmir-opt-level=0 -C overflow-checks=on.
func fidelityBodies(fe *fidelityEnv) map[string]*mir.Body {
	T := ty.Types
	out := map[string]*mir.Body{}
	def := func(n string) base.DefId { return fe.byName[n] }

	{ // f01_add
		f := fe.fn(def("f01_add"), T.I32, []string{"a", "b"}, T.I32, T.I32)
		_3, _4, _5 := f.tmp(T.I32), f.tmp(T.I32), f.tmp(tup2(T.I32, T.Bool))
		f.block(assertK(mv(fld(pl(_5), 1, T.Bool)), false, overflow(mir.BinAdd, mv(pl(_3)), mv(pl(_4))), 1),
			live(_3), asg(pl(_3), use(cp(pl(1)))), live(_4), asg(pl(_4), use(cp(pl(2)))),
			asg(pl(_5), bin(mir.BinAddWithOverflow, cp(pl(_3)), cp(pl(_4)))))
		f.block(ret(), asg(pl(0), use(mv(fld(pl(_5), 0, T.I32)))), dead(_4), dead(_3))
		out["f01_add"] = f.body
	}
	{ // f03_sub_mul
		f := fe.fn(def("f03_sub_mul"), T.I64, []string{"a", "b"}, T.I64, T.I64)
		_3, _4, _5, _6, _7 := f.tmp(T.I64), f.tmp(T.I64), f.tmp(T.I64), f.tmp(tup2(T.I64, T.Bool)), f.tmp(tup2(T.I64, T.Bool))
		f.block(assertK(mv(fld(pl(_6), 1, T.Bool)), false, overflow(mir.BinMul, mv(pl(_4)), mv(pl(_5))), 1),
			live(_3), live(_4), asg(pl(_4), use(cp(pl(1)))), live(_5), asg(pl(_5), use(cp(pl(2)))),
			asg(pl(_6), bin(mir.BinMulWithOverflow, cp(pl(_4)), cp(pl(_5)))))
		f.block(assertK(mv(fld(pl(_7), 1, T.Bool)), false, overflow(mir.BinSub, mv(pl(_3)), cint(1, T.I64)), 2),
			asg(pl(_3), use(mv(fld(pl(_6), 0, T.I64)))), dead(_5), dead(_4),
			asg(pl(_7), bin(mir.BinSubWithOverflow, cp(pl(_3)), cint(1, T.I64))))
		f.block(ret(), asg(pl(0), use(mv(fld(pl(_7), 0, T.I64)))), dead(_3))
		out["f03_sub_mul"] = f.body
	}
	{ // f04_div
		f := fe.fn(def("f04_div"), T.I32, []string{"a", "b"}, T.I32, T.I32)
		_3, _4, _5, _6, _7, _8 := f.tmp(T.I32), f.tmp(T.I32), f.tmp(T.Bool), f.tmp(T.Bool), f.tmp(T.Bool), f.tmp(T.Bool)
		f.block(assertK(mv(pl(_5)), false, mir.AssertKind{Kind: mir.AssertDivisionByZero, A: cp(pl(_3))}, 1),
			live(_3), asg(pl(_3), use(cp(pl(1)))), live(_4), asg(pl(_4), use(cp(pl(2)))),
			asg(pl(_5), bin(mir.BinEq, cp(pl(_4)), cint(0, T.I32))))
		f.block(assertK(mv(pl(_8)), false, overflow(mir.BinDiv, cp(pl(_3)), cp(pl(_4))), 2),
			asg(pl(_6), bin(mir.BinEq, cp(pl(_4)), cint(-1, T.I32))),
			asg(pl(_7), bin(mir.BinEq, cp(pl(_3)), cint(math.MinInt32, T.I32))),
			asg(pl(_8), bin(mir.BinBitAnd, mv(pl(_6)), mv(pl(_7)))))
		f.block(ret(), asg(pl(0), bin(mir.BinDiv, mv(pl(_3)), mv(pl(_4)))), dead(_4), dead(_3))
		out["f04_div"] = f.body
	}
	{ // f05_rem
		f := fe.fn(def("f05_rem"), T.U8, []string{"a", "b"}, T.U8, T.U8)
		_3, _4, _5 := f.tmp(T.U8), f.tmp(T.U8), f.tmp(T.Bool)
		f.block(assertK(mv(pl(_5)), false, mir.AssertKind{Kind: mir.AssertRemainderByZero, A: cp(pl(_3))}, 1),
			live(_3), asg(pl(_3), use(cp(pl(1)))), live(_4), asg(pl(_4), use(cp(pl(2)))),
			asg(pl(_5), bin(mir.BinEq, cp(pl(_4)), cint(0, T.U8))))
		f.block(ret(), asg(pl(0), bin(mir.BinRem, mv(pl(_3)), mv(pl(_4)))), dead(_4), dead(_3))
		out["f05_rem"] = f.body
	}
	{ // f06_shl
		f := fe.fn(def("f06_shl"), T.U32, []string{"a", "b"}, T.U32, T.U32)
		_3, _4, _5 := f.tmp(T.U32), f.tmp(T.U32), f.tmp(T.Bool)
		f.block(assertK(mv(pl(_5)), true, overflow(mir.BinShl, cp(pl(_3)), cp(pl(_4))), 1),
			live(_3), asg(pl(_3), use(cp(pl(1)))), live(_4), asg(pl(_4), use(cp(pl(2)))),
			asg(pl(_5), bin(mir.BinLt, cp(pl(_4)), cint(32, T.U32))))
		f.block(ret(), asg(pl(0), bin(mir.BinShl, mv(pl(_3)), mv(pl(_4)))), dead(_4), dead(_3))
		out["f06_shl"] = f.body
	}
	{ // f07_neg
		f := fe.fn(def("f07_neg"), T.I32, []string{"a"}, T.I32)
		_2, _3 := f.tmp(T.I32), f.tmp(T.Bool)
		f.block(assertK(mv(pl(_3)), false, mir.AssertKind{Kind: mir.AssertOverflowNeg, A: cp(pl(_2))}, 1),
			live(_2), asg(pl(_2), use(cp(pl(1)))), asg(pl(_3), bin(mir.BinEq, cp(pl(_2)), cint(math.MinInt32, T.I32))))
		f.block(ret(), asg(pl(0), un(mir.UnNeg, mv(pl(_2)))), dead(_2))
		out["f07_neg"] = f.body
	}
	{ // f08_not
		f := fe.fn(def("f08_not"), T.Bool, []string{"a"}, T.Bool)
		_2 := f.tmp(T.Bool)
		f.block(ret(), live(_2), asg(pl(_2), use(cp(pl(1)))), asg(pl(0), un(mir.UnNot, mv(pl(_2)))), dead(_2))
		out["f08_not"] = f.body
	}
	{ // f09_cmp
		f := fe.fn(def("f09_cmp"), T.Bool, []string{"a", "b"}, T.U32, T.U32)
		_3, _4, _5, _6 := f.tmp(T.Bool), f.tmp(T.U32), f.tmp(T.U32), f.tmp(T.U32)
		f.block(switchBool(mv(pl(_3)), 2, 1), live(_3), live(_4), asg(pl(_4), use(cp(pl(1)))), live(_5),
			asg(pl(_5), use(cp(pl(2)))), asg(pl(_3), bin(mir.BinLt, mv(pl(_4)), mv(pl(_5)))))
		f.block(gotoB(3), dead(_5), dead(_4), live(_6), asg(pl(_6), use(cp(pl(2)))),
			asg(pl(0), bin(mir.BinNe, mv(pl(_6)), cint(3, T.U32))), dead(_6))
		f.block(gotoB(3), dead(_5), dead(_4), asg(pl(0), use(cbool(false))))
		f.block(ret(), dead(_3))
		out["f09_cmp"] = f.body
	}
	{ // f10_if
		f := fe.fn(def("f10_if"), T.I32, []string{"a"}, T.I32)
		_2, _3 := f.tmp(T.Bool), f.tmp(T.I32)
		f.block(switchBool(mv(pl(_2)), 2, 1), live(_2), live(_3), asg(pl(_3), use(cp(pl(1)))),
			asg(pl(_2), bin(mir.BinGt, mv(pl(_3)), cint(0, T.I32))))
		f.block(gotoB(3), dead(_3), asg(pl(0), use(cint(1, T.I32))))
		f.block(gotoB(3), dead(_3), asg(pl(0), use(cint(2, T.I32))))
		f.block(ret(), dead(_2))
		out["f10_if"] = f.body
	}
	{ // f11_loop
		f := fe.fn(def("f11_loop"), T.U32, []string{"n"}, T.U32)
		s1 := f.scope(mir.OutermostSourceScope)
		_2 := f.tmp(T.U32)
		f.debug("i", _2, s1)
		_3, _4, _5, _6, _7 := f.imm(T.Unit), f.tmp(T.Unit), f.tmp(T.Bool), f.tmp(T.U32), f.tmp(T.U32)
		_8, _9, _10, _11 := f.tmp(tup2(T.U32, T.Bool)), f.tmp(T.Never), f.imm(T.Unit), f.tmp(T.Never)
		_ = _9
		_ = _11
		f.block(gotoB(1), live(_2), asg(pl(_2), use(cint(0, T.U32))), live(_3))
		f.block(switchBool(mv(pl(_5)), 4, 2), live(_5), live(_6), asg(pl(_6), use(cp(pl(_2)))), live(_7),
			asg(pl(_7), use(cp(pl(1)))), asg(pl(_5), bin(mir.BinLt, mv(pl(_6)), mv(pl(_7)))))
		f.block(assertK(mv(fld(pl(_8), 1, T.Bool)), false, overflow(mir.BinAdd, cp(pl(_2)), cint(1, T.U32)), 3),
			dead(_7), dead(_6), asg(pl(_8), bin(mir.BinAddWithOverflow, cp(pl(_2)), cint(1, T.U32))))
		f.block(gotoB(1), asg(pl(_2), use(mv(fld(pl(_8), 0, T.U32)))), asg(pl(_4), use(cunit())), dead(_5))
		f.block(ret(), dead(_7), dead(_6), live(_10), asg(pl(_3), use(cunit())), dead(_10), dead(_5), dead(_3),
			asg(pl(0), use(cp(pl(_2)))), dead(_2))
		out["f11_loop"] = f.body
	}
	sliceU32 := ty.NewRef(ty.NewSlice(T.U32), ty.Immut)
	{ // f12_index
		f := fe.fn(def("f12_index"), T.U32, []string{"v", "i"}, sliceU32, T.Usize)
		_3, _4, _5 := f.imm(T.Usize), f.tmp(T.Usize), f.tmp(T.Bool)
		f.block(assertK(mv(pl(_5)), true, mir.AssertKind{Kind: mir.AssertBoundsCheck, A: mv(pl(_4)), B: cp(pl(_3))}, 1),
			live(_3), asg(pl(_3), use(cp(pl(2)))), asg(pl(_4), un(mir.UnPtrMetadata, cp(pl(1)))),
			asg(pl(_5), bin(mir.BinLt, cp(pl(_3)), cp(pl(_4)))))
		f.block(ret(), asg(pl(0), use(cp(deref(pl(1)).ProjectDeeper(mir.IndexElem(_3))))), dead(_3))
		out["f12_index"] = f.body
	}
	{ // f13_array
		f := fe.fn(def("f13_array"), T.I32, []string{"i"}, T.Usize)
		s1 := f.scope(mir.OutermostSourceScope)
		arr := ty.NewArrayUsize(T.I32, 3)
		_2 := f.imm(arr)
		f.debug("a", _2, s1)
		_3, _4 := f.imm(T.Usize), f.tmp(T.Bool)
		f.block(assertK(mv(pl(_4)), true, mir.AssertKind{Kind: mir.AssertBoundsCheck, A: cint(3, T.Usize), B: cp(pl(_3))}, 1),
			live(_2), asg(pl(_2), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: T.I32}, Operands: []mir.Operand{cint(1, T.I32), cint(2, T.I32), cint(3, T.I32)}}),
			live(_3), asg(pl(_3), use(cp(pl(1)))), asg(pl(_4), bin(mir.BinLt, cp(pl(_3)), cint(3, T.Usize))))
		f.block(ret(), asg(pl(0), use(cp(pl(_2).ProjectDeeper(mir.IndexElem(_3))))), dead(_3), dead(_2))
		out["f13_array"] = f.body
	}
	{ // f14_repeat
		f := fe.fn(def("f14_repeat"), ty.NewArrayUsize(T.U8, 4), nil)
		f.block(ret(), asg(pl(0), &mir.Repeat{Operand: cint(7, T.U8), Count: ty.NewUsizeConst(4)}))
		out["f14_repeat"] = f.body
	}
	{ // f15_tuple
		f := fe.fn(def("f15_tuple"), tup2(T.I32, T.Bool), []string{"a"}, T.I32)
		_2 := f.tmp(T.I32)
		f.block(ret(), live(_2), asg(pl(_2), use(cp(pl(1)))),
			asg(pl(0), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggTuple}, Operands: []mir.Operand{mv(pl(_2)), cbool(true)}}), dead(_2))
		out["f15_tuple"] = f.body
	}
	{ // f16_struct
		f := fe.fn(def("f16_struct"), fe.sTy, []string{"a"}, T.I32)
		_2 := f.tmp(T.I32)
		f.block(ret(), live(_2), asg(pl(_2), use(cp(pl(1)))),
			asg(pl(0), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: fe.s.Did, ActiveField: mir.NoField}, Operands: []mir.Operand{mv(pl(_2)), cint(1, T.U8)}}), dead(_2))
		out["f16_struct"] = f.body
	}
	{ // f17_field
		f := fe.fn(def("f17_field"), T.U8, []string{"s"}, ty.NewRef(fe.sTy, ty.Immut))
		f.block(ret(), asg(pl(0), use(cp(fld(deref(pl(1)), 1, T.U8)))))
		out["f17_field"] = f.body
	}
	{ // f18_match
		f := fe.fn(def("f18_match"), T.I64, []string{"e"}, ty.NewRef(fe.eTy, ty.Immut))
		s1, s2 := f.scope(mir.OutermostSourceScope), f.scope(mir.OutermostSourceScope)
		_2, _3, _4, _5 := f.tmp(T.Isize), f.imm(ty.NewRef(T.U8, ty.Immut)), f.tmp(T.U8), f.imm(ty.NewRef(T.I64, ty.Immut))
		f.debug("x", _3, s1)
		f.debug("x", _5, s2)
		e := deref(pl(1))
		f.block(switchN(mv(pl(_2)), []int64{0, 1, 2}, []mir.BasicBlock{4, 3, 2}, 1), asg(pl(_2), &mir.Discriminant{Place: e}))
		f.block(&mir.Unreachable{})
		f.block(gotoB(5), asg(pl(0), use(cint(0, T.I64))))
		f.block(gotoB(5), live(_5), asg(pl(_5), &mir.Ref{Place: fld(e.ProjectDeeper(mir.DowncastElem("B", 1)), 0, T.I64)}),
			asg(pl(0), use(cp(deref(pl(_5))))), dead(_5))
		f.block(gotoB(5), live(_3), asg(pl(_3), &mir.Ref{Place: fld(e.ProjectDeeper(mir.DowncastElem("A", 0)), 0, T.U8)}),
			live(_4), asg(pl(_4), use(cp(deref(pl(_3))))),
			asg(pl(0), &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: mv(pl(_4)), Ty: T.I64}), dead(_4), dead(_3))
		f.block(ret())
		out["f18_match"] = f.body
	}
	{ // f19_enum_ctor
		f := fe.fn(def("f19_enum_ctor"), fe.eTy, []string{"x"}, T.U8)
		_2 := f.tmp(T.U8)
		f.block(ret(), live(_2), asg(pl(_2), use(cp(pl(1)))),
			asg(pl(0), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: fe.e.Did, Variant: 0, ActiveField: mir.NoField}, Operands: []mir.Operand{mv(pl(_2))}}), dead(_2))
		out["f19_enum_ctor"] = f.body
	}
	{ // f20_str
		f := fe.fn(def("f20_str"), T.StaticStr, nil)
		id := fe.tcx.AllocMap().ReserveAndSetMemoryDedup(mir.AllocationFromBytes([]byte("hi\n"), 1, ty.Immut), 0)
		f.block(ret(), asg(pl(0), use(mir.ConstantOf(&mir.ConstOperand{Const: mir.ValConst(mir.SliceValue(id, 3), T.StaticStr)}))))
		out["f20_str"] = f.body
	}
	{ // f21_cast
		f := fe.fn(def("f21_cast"), T.I64, []string{"a"}, T.U8)
		_2 := f.tmp(T.U8)
		f.block(ret(), live(_2), asg(pl(_2), use(cp(pl(1)))),
			asg(pl(0), &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: mv(pl(_2)), Ty: T.I64}), dead(_2))
		out["f21_cast"] = f.body
	}
	{ // f22_ptr
		f := fe.fn(def("f22_ptr"), ty.NewImmPtr(T.I32), []string{"a"}, ty.NewRef(T.I32, ty.Mut))
		f.block(ret(), asg(pl(0), &mir.RawPtr{Kind: mir.RawPtrConst, Place: deref(pl(1))}))
		out["f22_ptr"] = f.body
	}
	{ // f23_drop
		f := fe.fn(def("f23_drop"), T.I32, []string{"d"}, fe.dTy)
		s1 := f.scope(mir.OutermostSourceScope)
		_2 := f.imm(fe.dTy)
		f.debug("x", _2, s1)
		f.block(&mir.Drop{Place: pl(_2), Target: 1, Unwind: mir.UnwindActionCleanup(2), Drop: mir.NoBlock},
			live(_2), asg(pl(_2), use(mv(pl(1)))), asg(pl(0), use(cp(fld(pl(_2), 0, T.I32)))))
		f.block(ret(), dead(_2))
		f.cleanup(&mir.UnwindResume{})
		out["f23_drop"] = f.body
	}
	{ // f24_call
		f := fe.fn(def("f24_call"), T.I32, []string{"a"}, T.I32)
		_2 := f.tmp(T.I32)
		f.block(call(fe.fnOp("f01_add"), pl(0), 1, mir.UnwindActionContinue, mv(pl(_2)), cint(1, T.I32)),
			live(_2), asg(pl(_2), use(cp(pl(1)))))
		f.block(ret(), dead(_2))
		out["f24_call"] = f.body
	}
	{ // f25_call_cleanup
		f := fe.fn(def("f25_call_cleanup"), T.I32, []string{"d"}, fe.dTy)
		_2 := f.tmp(T.I32)
		f.block(call(fe.fnOp("f07_neg"), pl(0), 1, mir.UnwindActionCleanup(3), mv(pl(_2))),
			live(_2), asg(pl(_2), use(cp(fld(pl(1), 0, T.I32)))))
		f.block(&mir.Drop{Place: pl(1), Target: 2, Unwind: mir.UnwindActionCleanup(4), Drop: mir.NoBlock}, dead(_2))
		f.block(ret())
		f.cleanup(&mir.Drop{Place: pl(1), Target: 4, Unwind: mir.UnwindActionTerminate(mir.TerminateInCleanup), Drop: mir.NoBlock})
		f.cleanup(&mir.UnwindResume{})
		out["f25_call_cleanup"] = f.body
	}
	{ // f26_char
		f := fe.fn(def("f26_char"), T.U32, []string{"c"}, T.Char)
		_2 := f.tmp(T.Char)
		f.block(ret(), live(_2), asg(pl(_2), use(cp(pl(1)))),
			asg(pl(0), &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: mv(pl(_2)), Ty: T.U32}), dead(_2))
		out["f26_char"] = f.body
	}
	{ // f27_float
		f := fe.fn(def("f27_float"), T.F64, []string{"a"}, T.F64)
		_2 := f.tmp(T.F64)
		f.block(ret(), live(_2), asg(pl(_2), use(cp(pl(1)))), asg(pl(0), bin(mir.BinMul, mv(pl(_2)), cf64(2.5))), dead(_2))
		out["f27_float"] = f.body
	}
	{ // f28_unit
		f := fe.fn(def("f28_unit"), T.Unit, nil)
		f.block(ret(), asg(pl(0), use(cunit())))
		out["f28_unit"] = f.body
	}
	{ // f29_none
		optU8 := ty.NewAdt(fe.option, ty.NewArgsFromTys(T.U8))
		f := fe.fn(def("f29_none"), optU8, nil)
		f.block(ret(), asg(pl(0), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: fe.option.Did, Variant: 0, Args: ty.NewArgsFromTys(T.U8), ActiveField: mir.NoField}}))
		out["f29_none"] = f.body
	}
	{ // f30_assign_field
		f := fe.fn(def("f30_assign_field"), T.Unit, []string{"a"}, ty.NewRef(fe.sTy, ty.Mut))
		f.block(ret(), asg(fld(deref(pl(1)), 0, T.I32), use(cint(5, T.I32))), asg(pl(0), use(cunit())))
		out["f30_assign_field"] = f.body
	}
	{ // f31_slice_pat
		sliceU8 := ty.NewRef(ty.NewSlice(T.U8), ty.Immut)
		f := fe.fn(def("f31_slice_pat"), T.U8, []string{"v"}, sliceU8)
		s1 := f.scope(mir.OutermostSourceScope)
		_2, _3, _4, _5 := f.tmp(T.Usize), f.tmp(T.Usize), f.tmp(T.Usize), f.tmp(T.Bool)
		refU8 := ty.NewRef(T.U8, ty.Immut)
		_6, _7, _8, _9, _10 := f.imm(refU8), f.imm(refU8), f.tmp(T.U8), f.tmp(T.U8), f.tmp(tup2(T.U8, T.Bool))
		f.debug("x", _6, s1)
		f.debug("y", _7, s1)
		v := deref(pl(1))
		f.block(switchBool(mv(pl(_5)), 1, 2), asg(pl(_3), un(mir.UnPtrMetadata, cp(pl(1)))), asg(pl(_2), use(mv(pl(_3)))),
			asg(pl(_4), use(cint(2, T.Usize))), asg(pl(_5), bin(mir.BinGe, mv(pl(_2)), mv(pl(_4)))))
		f.block(gotoB(4), asg(pl(0), use(cint(0, T.U8))))
		f.block(assertK(mv(fld(pl(_10), 1, T.Bool)), false, overflow(mir.BinAdd, mv(pl(_8)), mv(pl(_9))), 3),
			live(_6), asg(pl(_6), &mir.Ref{Place: v.ProjectDeeper(mir.ConstantIndexElem(0, 2, false))}),
			live(_7), asg(pl(_7), &mir.Ref{Place: v.ProjectDeeper(mir.ConstantIndexElem(1, 2, true))}),
			live(_8), asg(pl(_8), use(cp(deref(pl(_6))))), live(_9), asg(pl(_9), use(cp(deref(pl(_7))))),
			asg(pl(_10), bin(mir.BinAddWithOverflow, cp(pl(_8)), cp(pl(_9)))))
		f.block(gotoB(4), asg(pl(0), use(mv(fld(pl(_10), 0, T.U8)))), dead(_9), dead(_8), dead(_7), dead(_6))
		f.block(ret())
		out["f31_slice_pat"] = f.body
	}
	{ // <impl at fidelity.rs:5:1: 5:16>::drop
		src, err := os.ReadFile("testdata/fidelity.rs")
		if err != nil {
			fe.t.Fatal(err)
		}
		f := fe.tcx.Sess().Sources.AddFile("fidelity.rs", src, 0, base.Edition2024)
		lo := strings.Index(string(src), "impl Drop for D")
		sp := base.Span{Lo: f.Start + base.Pos(lo), Hi: f.Start + base.Pos(lo+len("impl Drop for D"))}
		impl := fe.tcx.CreateDef(fe.roots["a"], ty.DefPathData{Kind: ty.DPImpl}, middle.DefData{Kind: base.DefImpl, Span: sp, ImplOfTrait: true})
		drop := fe.tcx.CreateDef(impl, ty.DefPathData{Kind: ty.DPValueNs, Name: "drop"}, middle.DefData{Kind: base.DefAssocFn})
		b := fe.fn(drop, T.Unit, []string{"self"}, ty.NewRef(fe.dTy, ty.Mut))
		b.block(ret(), asg(pl(0), use(cunit())))
		out["<impl at fidelity.rs"] = b.body
	}
	return out
}

// splitMirDump splits a `--emit=mir` file into its bodies, keyed by the
// item name of their signature line, keeping the first body of each name
// (the optimized MIR, not the "MIR FOR CTFE" copy). Allocations printed
// after a body stay with it.
func splitMirDump(s string) map[string]string {
	out := map[string]string{}
	var name string
	var cur strings.Builder
	flush := func() {
		if name != "" {
			if _, ok := out[name]; !ok {
				out[name] = cur.String()
			}
		}
		cur.Reset()
		name = ""
	}
	for _, line := range strings.Split(s, "\n") {
		if strings.HasPrefix(line, "fn ") || strings.HasPrefix(line, "const ") {
			flush()
			n := strings.TrimPrefix(strings.TrimPrefix(line, "fn "), "const ")
			if i := strings.IndexAny(n, "(:"); i >= 0 {
				n = n[:i]
			}
			name = n
		}
		if name != "" && !strings.HasPrefix(line, "// MIR FOR CTFE") {
			cur.WriteString(line + "\n")
		}
	}
	flush()
	return out
}

// TestPrinterFidelity compares the printed MIR of hand-built bodies with
// real rustc's output for testdata/fidelity.rs (generated with `rustc
// --crate-type lib --crate-name a --edition 2024 --emit=mir
// -Zmir-opt-level=0 -C overflow-checks=on`) after mir.NormalizeForDiff.
func TestPrinterFidelity(t *testing.T) {
	data, err := os.ReadFile("testdata/fidelity.mir")
	if err != nil {
		t.Fatal(err)
	}
	want := splitMirDump(string(data))
	fe := newFidelityEnv(t)
	bodies := fidelityBodies(fe)
	if len(bodies) < 25 {
		t.Fatalf("only %d bodies", len(bodies))
	}
	for name, b := range bodies {
		w, ok := want[name]
		if !ok {
			t.Errorf("%s: not in rustc output", name)
			continue
		}
		got := mir.NormalizeForDiff(PrintBody(fe.tcx, b))
		exp := mir.NormalizeForDiff(w)
		if got != exp {
			t.Errorf("%s: mismatch\n--- got\n%s--- want\n%s", name, got, exp)
		}
	}
}
