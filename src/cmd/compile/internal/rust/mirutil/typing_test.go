package mirutil

import (
	"slices"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

func TestPlaceTyNestedProjections(t *testing.T) {
	fe := newFidelityEnv(t)
	T := ty.Types
	optU8 := ty.NewAdt(fe.option, ty.NewArgsFromTys(T.U8))
	arr := ty.NewArrayUsize(ty.NewTup(fe.eTy, optU8), 6)
	decls := []mir.LocalDecl{
		mir.NewLocalDecl(T.Unit, base.Span{}),
		mir.NewLocalDecl(ty.NewRef(arr, ty.Immut), base.Span{}),
		mir.NewLocalDecl(T.Usize, base.Span{}),
		mir.NewLocalDecl(ty.NewRef(ty.NewSlice(T.I32), ty.Mut), base.Span{}),
	}
	tc := fe.tcx
	elem := []mir.PlaceElem{mir.DerefElem, mir.IndexElem(2)}
	cases := []struct {
		proj []mir.PlaceElem
		want *ty.Ty
		v    mir.VariantIdx
	}{
		{elem, ty.NewTup(fe.eTy, optU8), NoVariant},
		{append(slices.Clone(elem), mir.FieldElem(0, fe.eTy)), fe.eTy, NoVariant},
		{append(slices.Clone(elem), mir.FieldElem(0, fe.eTy), mir.DowncastElem("B", 1)), fe.eTy, 1},
		{append(slices.Clone(elem), mir.FieldElem(0, fe.eTy), mir.DowncastElem("B", 1), mir.FieldElem(0, T.I64)), T.I64, NoVariant},
		{append(slices.Clone(elem), mir.FieldElem(1, optU8), mir.DowncastElem("Some", 1), mir.FieldElem(0, T.U8)), T.U8, NoVariant},
		{[]mir.PlaceElem{mir.DerefElem, mir.SubsliceElem(1, 2, true)}, ty.NewArrayUsize(ty.NewTup(fe.eTy, optU8), 3), NoVariant},
		{[]mir.PlaceElem{mir.DerefElem, mir.SubsliceElem(1, 4, false)}, ty.NewArrayUsize(ty.NewTup(fe.eTy, optU8), 3), NoVariant},
		{[]mir.PlaceElem{mir.DerefElem, mir.ConstantIndexElem(0, 6, true)}, ty.NewTup(fe.eTy, optU8), NoVariant},
	}
	for i, c := range cases {
		got := PlaceTyOf(tc, decls, mir.NewPlace(1, c.proj...))
		if got.Ty != c.want || got.Variant != c.v {
			t.Errorf("case %d: got %v/%d, want %v/%d", i, got.Ty, got.Variant, c.want, c.v)
		}
	}
	if got := PlaceTyOf(tc, decls, mir.NewPlace(3, mir.DerefElem, mir.SubsliceElem(1, 1, true))); got.Ty != ty.NewSlice(T.I32) {
		t.Errorf("slice subslice: %v", got.Ty)
	}
	// field_ty reads variant field types from the ADT definition.
	if f := FieldTy(tc, optU8, 1, 0); f != T.U8 {
		t.Errorf("FieldTy(Option<u8>, Some, 0) = %v", f)
	}
	if f := FieldTy(tc, fe.sTy, NoVariant, 1); f != T.U8 {
		t.Errorf("FieldTy(S, 1) = %v", f)
	}
	if f := FieldTy(tc, ty.NewTup(T.Bool, T.Char), NoVariant, 1); f != T.Char {
		t.Errorf("FieldTy(tuple) = %v", f)
	}
	if p := ProjectToField(tc, []mir.LocalDecl{mir.NewLocalDecl(fe.sTy, base.Span{})}, mir.PlaceFromLocal(0), 0); p.Projection.At(0).Ty != T.I32 {
		t.Errorf("ProjectToField")
	}
}

func TestCoroutineVariantFieldTypes(t *testing.T) {
	e := newTestEnv(t)
	T := ty.Types
	gen := e.def(e.roots["a"], ty.DPClosure, "", base.DefClosure)
	middle.LangItemsQuery.ProvideFor(e.tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return middle.NewLangItems() })
	pT := ty.NewParam(0, "T")
	e.typeParams(gen, "T")
	conflicts := mir.NewBitMatrix(2, 2)
	conflicts.Insert(0, 1)
	body := mir.NewCfgOnlyBody(nil)
	body.Coroutine = &mir.CoroutineInfo{CoroutineLayout: &mir.CoroutineLayout{
		FieldTys:         []mir.CoroutineSavedTy{{Ty: pT}, {Ty: ty.NewRef(pT, ty.Immut)}},
		VariantFields:    [][]mir.CoroutineSavedLocal{nil, nil, nil, {0, 1}, {1}},
		StorageConflicts: conflicts,
	}}
	middle.OptimizedMirQuery.ProvideFor(e.tcx, func(*middle.Ctxt, base.DefId) *mir.Body { return body })
	args := ty.NewCoroutineArgs(ty.NewArgsFromTys(T.U16), T.Unit, T.Unit, T.I32, T.Unit, ty.NewTup()).Args
	coTy := ty.NewCoroutine(gen, args)
	if l := e.tcx.CoroutineLayout(gen, args); l == nil || !l.StorageConflicts.Contains(0, 1) || l.StorageConflicts.Contains(1, 0) {
		t.Fatalf("coroutine layout")
	}
	if f := FieldTy(e.tcx, coTy, 3, 1); f != ty.NewRef(T.U16, ty.Immut) {
		t.Errorf("Suspend0 field 1 = %v", f)
	}
	decls := []mir.LocalDecl{mir.NewLocalDecl(coTy, base.Span{})}
	got := PlaceTyOf(e.tcx, decls, mir.NewPlace(0, mir.DowncastElem("Suspend1", 4), mir.FieldElem(0, ty.NewRef(T.U16, ty.Immut))))
	if got.Ty != ty.NewRef(T.U16, ty.Immut) {
		t.Errorf("place type %v", got.Ty)
	}
	if mir.CoroutineVariantName(4) != "Suspend1" || mir.CoroutineVariantName(2) != "Panicked" {
		t.Errorf("variant names")
	}
}

func TestRvalueAndOperandTypes(t *testing.T) {
	fe := newFidelityEnv(t)
	T := ty.Types
	tc := fe.tcx
	fe.typeOf[fe.s.Did] = fe.sTy
	decls := []mir.LocalDecl{
		mir.NewLocalDecl(T.I32, base.Span{}),
		mir.NewLocalDecl(T.I32, base.Span{}),
		mir.NewLocalDecl(ty.NewArrayUsize(T.U8, 4), base.Span{}),
	}
	p := mir.PlaceFromLocal
	cases := []struct {
		rv   mir.Rvalue
		want *ty.Ty
	}{
		{&mir.Use{Operand: mir.CopyOf(p(1))}, T.I32},
		{&mir.Repeat{Operand: cint(0, T.U8), Count: ty.NewUsizeConst(8)}, ty.NewArrayUsize(T.U8, 8)},
		{&mir.Ref{Kind: mir.BorrowMut, Place: p(2)}, ty.NewRef(ty.NewArrayUsize(T.U8, 4), ty.Mut)},
		{&mir.RawPtr{Kind: mir.RawPtrConst, Place: p(2).ProjectDeeper(mir.ConstantIndexElem(0, 4, false))}, ty.NewImmPtr(T.U8)},
		{&mir.BinaryOp{Op: mir.BinAddWithOverflow, Lhs: mir.CopyOf(p(0)), Rhs: mir.CopyOf(p(1))}, ty.NewTup(T.I32, T.Bool)},
		{&mir.BinaryOp{Op: mir.BinLe, Lhs: mir.CopyOf(p(0)), Rhs: mir.CopyOf(p(1))}, T.Bool},
		{&mir.BinaryOp{Op: mir.BinShl, Lhs: mir.CopyOf(p(0)), Rhs: cint(1, T.U8)}, T.I32},
		{&mir.UnaryOp{Op: mir.UnNeg, Operand: mir.CopyOf(p(0))}, T.I32},
		{&mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: mir.CopyOf(p(0)), Ty: T.U64}, T.U64},
		{&mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggTuple}, Operands: []mir.Operand{mir.CopyOf(p(0)), cbool(true)}}, ty.NewTup(T.I32, T.Bool)},
		{&mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: T.I32}, Operands: []mir.Operand{mir.CopyOf(p(0))}}, ty.NewArrayUsize(T.I32, 1)},
		{&mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: fe.s.Did, ActiveField: mir.NoField}}, fe.sTy},
		{&mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggRawPtr, Ty: T.U8, Mutbl: ty.Mut}}, ty.NewMutPtr(T.U8)},
	}
	for i, c := range cases {
		if got := RvalueTy(tc, decls, c.rv); got != c.want {
			t.Errorf("case %d: %v, want %v", i, got, c.want)
		}
	}
	op := mir.RuntimeChecksOf(mir.UbChecks)
	if OperandTy(tc, decls, &op) != T.Bool {
		t.Errorf("RuntimeChecks operand type")
	}
}

func TestInstantiateMir(t *testing.T) {
	fe := newFidelityEnv(t)
	T := ty.Types
	pT := ty.NewParam(0, "T")
	optT := ty.NewAdt(fe.option, ty.NewArgsFromTys(pT))
	f := fe.fn(fe.byName["f29_none"], optT, []string{"x"}, pT)
	_2 := f.tmp(ty.NewTup(pT, T.Bool))
	f.block(ret(),
		asg(mir.PlaceFromLocal(_2).ProjectDeeper(mir.FieldElem(0, pT)), use(mv(pl(1)))),
		asg(pl(0), &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: fe.option.Did, Variant: 1, Args: ty.NewArgsFromTys(pT), ActiveField: mir.NoField}, Operands: []mir.Operand{cp(fld(pl(_2), 0, pT))}}),
		asg(pl(_2), use(mir.ConstantOf(&mir.ConstOperand{Const: mir.UnevaluatedOf(mir.UnevaluatedConst{Def: fe.byName["f01_add"], Args: ty.NewArgsFromTys(pT)}, ty.NewTup(pT, T.Bool))}))))
	b := f.body
	if !b.IsPolymorphic {
		t.Fatalf("generic body not polymorphic")
	}
	inst := InstantiateMir(b, ty.NewArgsFromTys(T.U8))
	if inst.IsPolymorphic || inst.HasParam() {
		t.Errorf("instantiated body still generic")
	}
	optU8 := ty.NewAdt(fe.option, ty.NewArgsFromTys(T.U8))
	if inst.LocalDecls[0].Ty != optU8 || inst.LocalDecls[1].Ty != T.U8 {
		t.Errorf("local types %v %v", inst.LocalDecls[0].Ty, inst.LocalDecls[1].Ty)
	}
	s := inst.Block(0).Statements
	if s[0].Place.Projection.At(0).Ty != T.U8 {
		t.Errorf("projection type not instantiated")
	}
	if agg := s[1].Rvalue.(*mir.Aggregate); agg.Kind.Args.TypeAt(0) != T.U8 || agg.Operands[0].Place.Projection.At(0).Ty != T.U8 {
		t.Errorf("aggregate not instantiated")
	}
	if c := s[2].Rvalue.(*mir.Use).Operand.Const.Const; c.Uneval.Args.TypeAt(0) != T.U8 || c.Ty != ty.NewTup(T.U8, T.Bool) {
		t.Errorf("unevaluated constant not instantiated: %v", c.Uneval.Args)
	}
	if b.LocalDecls[1].Ty != pT || b.Block(0).Statements[2].Rvalue.(*mir.Use).Operand.Const.Const.Uneval.Args.TypeAt(0) != pT {
		t.Errorf("original body modified")
	}
}

func provideLayouts(tcx *middle.Ctxt) {
	middle.LayoutOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, k middle.LayoutKey) middle.LayoutResult {
		size := map[*ty.Ty]layout.Size{ty.Types.Bool: 1, ty.Types.U8: 1, ty.Types.I32: 4, ty.Types.U32: 4, ty.Types.Usize: 8, ty.Types.I64: 8}[k.Ty]
		return middle.LayoutResult{Layout: layout.TyAndLayout{Ty: k.Ty, LayoutData: &layout.LayoutData{Size: size}}}
	})
}

func TestConstEvalWrappers(t *testing.T) {
	fe := newFidelityEnv(t)
	tc := fe.tcx
	T := ty.Types
	provideLayouts(tc)
	item := fe.def(fe.roots["a"], ty.DPValueNs, "K", base.DefConst)
	middle.ResolveInstanceRawQuery.ProvideFor(tc, func(_ *middle.Ctxt, k middle.InstanceInput) middle.ResolveInstanceResult {
		if k.Args.HasParam() {
			return middle.ResolveInstanceResult{}
		}
		return middle.ResolveInstanceResult{Instance: ty.NewInstance(k.Def, k.Args), OK: true}
	})
	var asked []mir.GlobalIdInEnv
	middle.EvalToConstValueRawQuery.ProvideFor(tc, func(_ *middle.Ctxt, k mir.GlobalIdInEnv) mir.EvalToConstValueResult {
		asked = append(asked, k)
		return mir.EvalToConstValueResult{Value: mir.ScalarValue(mir.ScalarFromUint(base.U128From64(42), 4))}
	})
	middle.ValTreeToConstValQuery.ProvideFor(tc, func(_ *middle.Ctxt, c *ty.Const) mir.ConstValue {
		s, _ := c.TryToScalar()
		return mir.ScalarValue(mir.ScalarFromInt(s))
	})
	env := ty.FullyMonomorphized
	uv := mir.UnevaluatedOf(mir.UnevaluatedConst{Def: item, Promoted: mir.SomePromoted(1)}, T.U32)
	if b, ok := TryEvalBits(tc, uv, env); !ok || b.Lo != 42 {
		t.Errorf("TryEvalBits(unevaluated) = %v %v", b, ok)
	}
	if len(asked) != 1 || asked[0].Id.Promoted != mir.SomePromoted(1) || asked[0].Id.Instance.DefId() != item {
		t.Errorf("eval query key %v", asked)
	}
	generic := mir.UnevaluatedOf(mir.UnevaluatedConst{Def: item, Args: ty.NewArgsFromTys(ty.NewParam(0, "T"))}, T.U32)
	if _, err := ConstEval(tc, generic, env, base.Span{Lo: 3, Hi: 4}); err == nil || err.Kind != mir.TooGeneric {
		t.Errorf("generic constant: %v", err)
	}
	tyc := mir.TyConstOf(T.Usize, ty.NewUsizeConst(9))
	if v, ok := TryEvalTargetUsize(tc, tyc, env); !ok || v != 9 {
		t.Errorf("ty const usize")
	}
	if _, err := ConstEval(tc, mir.TyConstOf(T.Usize, ty.NewParamConst(0, "N")), env, base.Span{}); err == nil || err.Kind != mir.TooGeneric {
		t.Errorf("param const")
	}
	c := ConstFromBits(tc, base.U128From64(7), env, T.I32)
	if b, ok := c.TryToBits(4); !ok || b.Lo != 7 {
		t.Errorf("ConstFromBits")
	}
	if v, ok := TryEvalBool(tc, mir.BoolConst(true), env); !ok || !v {
		t.Errorf("TryEvalBool")
	}
	middle.ParamEnvNormalizedForPostAnalysisQuery.ProvideFor(tc, func(*middle.Ctxt, base.DefId) ty.ParamEnv { return ty.EmptyParamEnv })
	cv, err := tc.ConstEvalPoly(item)
	if err != nil || cv.Scalar.Int.Data().Lo != 42 {
		t.Errorf("ConstEvalPoly")
	}
}

func TestMonoReachable(t *testing.T) {
	fe := newFidelityEnv(t)
	f := fe.fn(fe.byName["f28_unit"], ty.Types.Unit, nil)
	f.block(switchBool(mir.RuntimeChecksOf(mir.OverflowChecks), 1, 2))
	f.block(ret())
	f.block(gotoB(1))
	inst := ty.NewInstance(fe.byName["f28_unit"], ty.GenericArgs{})
	r := MonoReachable(fe.tcx, inst, 0, f.body)
	if !slices.Equal(r, []bool{true, true, true}) {
		// OverflowChecks is on for crate 0: only the "true" target (bb2) is
		// taken, and bb2 jumps to bb1.
		t.Errorf("reachable %v", r)
	}
	if got := MonoSuccessors(fe.tcx, inst, 0, f.body.Block(0)); !slices.Equal(got, []mir.BasicBlock{2}) {
		t.Errorf("mono successors %v", got)
	}
	if got := MonoReachableReversePostorder(fe.tcx, inst, 0, f.body); !slices.Equal(got, []mir.BasicBlock{0, 2, 1}) {
		t.Errorf("mono rpo %v", got)
	}
	fe.tcx.Crate(0).OverflowChecks = false
	if got := MonoSuccessors(fe.tcx, inst, 0, f.body.Block(0)); !slices.Equal(got, []mir.BasicBlock{1}) {
		t.Errorf("mono successors without overflow checks %v", got)
	}
}
