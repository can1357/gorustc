package consteval

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// TestEcxFacade drives the stackless interpreter the way GVN and
// DataflowConstProp do.
func TestEcxFacade(t *testing.T) {
	e := newTestEnv(t)
	tt := e.types()
	u8, u32 := ty.Types.U8, ty.Types.U32
	x := NewEcx(e.tcx, ty.PostAnalysisEnv(ty.EmptyParamEnv))
	must := func(ok bool, what string) {
		t.Helper()
		if !ok {
			t.Fatalf("%s failed", what)
		}
	}
	lu8, ok := x.LayoutOf(u8)
	must(ok, "LayoutOf(u8)")
	lu32, _ := x.LayoutOf(u32)

	// Overflowing add returns the pair; unchecked overflow and division
	// by zero fail.
	a, b := ImmTyFromUint(base.U128From64(200), lu8), ImmTyFromInt(100, lu8)
	r, ok := x.BinaryOp(mir.BinAddWithOverflow, a, b)
	must(ok, "AddWithOverflow")
	if imm, _ := r.AsImmediate(); imm.Kind != ImmScalarPair || imm.A.Int.Data().Lo != 44 || imm.B.Int.Data().Lo != 1 {
		t.Errorf("200+100 with overflow = %+v", imm)
	}
	if _, ok := x.BinaryOp(mir.BinAddUnchecked, a, b); ok {
		t.Errorf("unchecked overflow folded")
	}
	if _, ok := x.BinaryOp(mir.BinDiv, a, ImmTyFromInt(0, lu8)); ok {
		t.Errorf("division by zero folded")
	}
	r, ok = x.BinaryOp(mir.BinLt, a, b)
	must(ok, "Lt")
	if s, _ := x.ReadScalar(r); s.Int.Data().Lo != 0 || r.Layout().Ty != ty.Types.Bool {
		t.Errorf("200 < 100 = %v : %v", s, r.Layout().Ty)
	}
	r, ok = x.UnaryOp(mir.UnNeg, ImmTyFromInt(5, lu32))
	must(ok, "Neg")
	if s, _ := x.ReadScalar(r); s.Int.Data().Lo != 0xffff_fffb {
		t.Errorf("-5u32 bits = %#x", s.Int.Data().Lo)
	}
	r, ok = x.IntToIntOrFloat(ImmTyFromInt(-1, lu8), lu32)
	must(ok, "IntToInt")
	if s, _ := x.ReadScalar(r); s.Int.Data().Lo != 255 {
		t.Errorf("255u8 as u32 = %d", s.Int.Data().Lo)
	}

	// Aggregate `Opt::<u32>::Some(7)` built in memory, then its
	// discriminant read back.
	optT := adtTy(tt.opt, u32)
	lopt, _ := x.LayoutOf(optT)
	dst, ok := x.Allocate(lopt)
	must(ok, "Allocate")
	vd, ok := x.ProjectDowncastPlace(dst, 1)
	must(ok, "ProjectDowncastPlace")
	fd, ok := x.ProjectFieldPlace(vd, 0)
	must(ok, "ProjectFieldPlace")
	must(x.CopyOp(ImmTyFromInt(7, lu32), fd), "CopyOp")
	must(x.WriteDiscriminant(1, dst), "WriteDiscriminant")
	id, _, ok := x.PtrTryGetAllocId(dst.Ptr())
	must(ok, "PtrTryGetAllocId")
	must(x.AllocMarkImmutable(id), "AllocMarkImmutable")
	if x.WriteDiscriminant(0, dst) {
		t.Errorf("write to immutable allocation succeeded")
	}
	v, ok := x.ReadDiscriminant(dst.ToOp())
	must(ok, "ReadDiscriminant")
	d, ok := x.DiscriminantForVariant(optT, v)
	must(ok, "DiscriminantForVariant")
	if s, _ := x.ReadScalar(d); v != 1 || s.Int.Data().Lo != 1 {
		t.Errorf("discriminant of Some(7) = variant %d, value %v", v, s)
	}
	f, ok := x.ProjectField(mustOp(x.Project(dst.ToOp(), mir.PlaceElem{Kind: mir.ProjDowncast, Index: 1})), 0)
	must(ok, "Project Some.0")
	if n, _ := x.ReadScalar(f); n.Int.Data().Lo != 7 {
		t.Errorf("Some.0 = %v", n)
	}
	has, ok := x.HasProvenanceInAlloc(id)
	must(ok && !has, "HasProvenanceInAlloc")
	must(x.InternConstAllocForConstprop(id), "InternConstAllocForConstprop")
	if ga := e.tcx.GlobalAlloc(id); ga.Memory == nil || ga.Memory.Mutability != ty.Immut {
		t.Errorf("interned allocation = %+v", ga)
	}

	// InternWithTempAlloc writing a scalar.
	id, ok = x.InternWithTempAlloc(lu32, func(dst MPlaceTy) bool {
		return x.WriteImmediate(Immediate{Kind: ImmScalar, A: scalarFromUint(base.U128From64(0x01020304), 4)}, dst)
	})
	must(ok, "InternWithTempAlloc")
	if b := e.tcx.GlobalAlloc(id).Memory.Bytes; b[0] != 4 || b[3] != 1 {
		t.Errorf("interned bytes = %v", b)
	}

	// A constant item evaluated through the query, and a generic one.
	k, fb := e.newConst(u32)
	fb.block(ret(), asg(pl(0), use(cint(42, u32))))
	fb.done()
	o, ok := x.EvalMirConstant(mir.UnevaluatedOf(mir.UnevaluatedConst{Def: k, Promoted: mir.NoPromoted}, u32))
	must(ok, "EvalMirConstant")
	if s, _ := x.ReadScalar(o); s.Int.Data().Lo != 42 {
		t.Errorf("const = %v", s)
	}
	p0 := ty.NewParam(0, "T0")
	if _, ok := x.EvalMirConstant(mir.UnevaluatedOf(mir.UnevaluatedConst{Def: k, Args: ty.NewArgsFromTys(p0), Promoted: mir.NoPromoted}, u32)); ok {
		t.Errorf("generic constant folded")
	}
	if _, ok := x.LayoutOf(p0); ok {
		t.Errorf("layout of a type parameter")
	}
	if imm, ok := x.ReadImmediateRaw(ImmTyUninit(lu32)); !ok || imm.Kind != ImmUninit {
		t.Errorf("ReadImmediateRaw(uninit) = %+v, %v", imm, ok)
	}
	if _, ok := x.ReadImmediate(ImmTyUninit(lu32)); ok {
		t.Errorf("ReadImmediate(uninit) succeeded")
	}
}

func mustOp(o OpTy, ok bool) OpTy {
	if !ok {
		panic("projection failed")
	}
	return o
}
