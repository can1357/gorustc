package codegen

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// vaHelper starts a va_list in C and hands it to the Rust function, with
// enough arguments that both the GPR and the XMM save areas overflow.
const vaHelper = `
#include <stdarg.h>
#include <stdio.h>
extern double rs_vsum(va_list ap);
static double c_call(int n, ...) { va_list ap; va_start(ap, n); double r = rs_vsum(ap); va_end(ap); return r; }
int main(void) {
	printf("%.1f\n", c_call(0, 1L, 0.5, 2L, 1.5, 3L, 2.5, 4L, 3.5, 5L, 4.5, 6L, 5.5, 7L, 6.5, 7.5, 8.5, 9.5));
	return 0;
}
`

// TestVaArg: the va_arg intrinsic reads integer and float arguments from
// the register save area and then from the overflow area.
func TestVaArg(t *testing.T) {
	w := newWorld(t)
	i64, f64 := ty.Types.I64, ty.Types.F64
	apTy := ty.NewMutPtr(ty.NewArrayUsize(ty.Types.U8, 24))
	vaArg := func(out *ty.Ty) mir.Operand {
		d := w.newDef("va_arg_"+out.String(), base.DefFn)
		fnTy := ty.NewFnDef(d, ty.NewArgsFromTys(out))
		w.mu.Lock()
		w.sigs[d] = ty.NewFnSig([]*ty.Ty{apTy}, out, false, ty.Unsafe, ty.AbiRust)
		w.typeOf[d] = fnTy
		w.intrinsics[d] = &ty.IntrinsicDef{Name: "va_arg", MustBeOverridden: true}
		w.mu.Unlock()
		return mir.ZeroSizedConstant(fnTy, base.Span{})
	}
	vi, vf := vaArg(i64), vaArg(f64)
	fn := w.fnDecl("rs_vsum", ty.AbiC, f64, apTy)
	b := w.body(f64, apTy)
	cur := b.bb()
	b.assign(cur, pl(0), use_(cf64(0)))
	// Sequence: 7 longs interleaved with 6 doubles, then 3 more doubles.
	seq := []bool{true, false, true, false, true, false, true, false, true, false, true, false, true, false, false, false}
	for _, isInt := range seq {
		next := b.bb()
		if isInt {
			x := b.tmp(i64)
			b.call(cur, vi, pl(x), next, cp(b.arg(0)))
			xf := b.tmp(f64)
			b.assign(next, pl(xf), &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToFloat), Operand: cp(x), Ty: f64})
			b.assign(next, pl(0), binop(mir.BinAdd, cp(0), cp(xf)))
		} else {
			x := b.tmp(f64)
			b.call(cur, vf, pl(x), next, cp(b.arg(0)))
			b.assign(next, pl(0), binop(mir.BinAdd, cp(0), cp(x)))
		}
		cur = next
	}
	b.ret(cur)
	w.define(fn, b.finish(fn))
	ciCompile(t, w, vaHelper)
	// 1+..+7 = 28; 0.5+..+8.5 = 40.5 (9 terms) → 68.5; plus 9.5 unread.
	w.expect("68.5\n", 0)
}

// TestVariadicDefinition: `unsafe extern "C" fn rs_sum(n: i32, mut ap:
// ...) -> f64` defined in Rust (va_start in the prologue) and called from
// C with integer and float arguments spilling to the stack.
func TestVariadicDefinition(t *testing.T) {
	w := newWorld(t)
	i32, i64, f64 := ty.Types.I32, ty.Types.I64, ty.Types.F64
	vaList := w.structTy("VaList", ty.ReprOptions{Flags: ty.ReprC}, ty.Types.U32, ty.Types.U32, ty.NewMutPtr(ty.Types.U8), ty.NewMutPtr(ty.Types.U8))
	apTy := ty.NewMutRef(vaList)
	vaArg := func(out *ty.Ty) mir.Operand {
		d := w.newDef("va_arg_"+out.String(), base.DefFn)
		fnTy := ty.NewFnDef(d, ty.NewArgsFromTys(out))
		w.mu.Lock()
		w.sigs[d] = ty.NewFnSig([]*ty.Ty{apTy}, out, false, ty.Unsafe, ty.AbiRust)
		w.typeOf[d] = fnTy
		w.intrinsics[d] = &ty.IntrinsicDef{Name: "va_arg", MustBeOverridden: true}
		w.mu.Unlock()
		return mir.ZeroSizedConstant(fnTy, base.Span{})
	}
	vi, vf := vaArg(i64), vaArg(f64)
	fn := w.newDef("rs_sum", base.DefFn)
	w.mu.Lock()
	w.sigs[fn] = ty.NewFnSig([]*ty.Ty{i32}, f64, true, ty.Unsafe, ty.AbiC)
	w.typeOf[fn] = ty.NewFnDef(fn, ty.GenericArgs{})
	w.names[fn] = "rs_sum"
	w.mu.Unlock()
	b := w.body(f64, i32, vaList)
	cur := b.bb()
	ap := b.tmp(apTy)
	b.assign(cur, pl(ap), &mir.Ref{Kind: mir.BorrowMut, Place: pl(b.arg(1))})
	nf := b.tmp(f64)
	b.assign(cur, pl(nf), &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToFloat), Operand: cp(b.arg(0)), Ty: f64})
	b.assign(cur, pl(0), use_(cp(nf)))
	for i := range 16 {
		next := b.bb()
		if i%2 == 0 {
			x, xf := b.tmp(i64), b.tmp(f64)
			b.call(cur, vi, pl(x), next, cp(ap))
			b.assign(next, pl(xf), &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToFloat), Operand: cp(x), Ty: f64})
			b.assign(next, pl(0), binop(mir.BinAdd, cp(0), cp(xf)))
		} else {
			x := b.tmp(f64)
			b.call(cur, vf, pl(x), next, cp(ap))
			b.assign(next, pl(0), binop(mir.BinAdd, cp(0), cp(x)))
		}
		cur = next
	}
	b.ret(cur)
	w.define(fn, b.finish(fn))
	ciCompile(t, w, `
#include <stdio.h>
extern double rs_sum(int n, ...);
int main(void) {
	printf("%.1f\n", rs_sum(100, 1L, 0.5, 2L, 1.5, 3L, 2.5, 4L, 3.5, 5L, 4.5, 6L, 5.5, 7L, 6.5, 8L, 7.5));
	return 0;
}
`)
	// 100 + (1..8 = 36) + (0.5..7.5 = 32) = 168.
	w.expect("168.0\n", 0)
}
