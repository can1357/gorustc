package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// This file ports the binary/unary operator parts of rvalue.rs
// (codegen_scalar_binop, codegen_fat_ptr_binop, codegen_scalar_checked_binop).

// isSignedTy reports whether integer operations on t are signed.
func isSignedTy(t *ty.Ty) bool { return t.Kind() == ty.Int }

// codegenBinop evaluates a MIR binary operation.
func (fx *fnCx) codegenBinop(op mir.BinOp, a, b operandRef, l layout.TyAndLayout) operandRef {
	lt := a.layout.Ty
	if a.layout.BackendRepr.Kind == layout.ReprScalarPair && lt.IsAnyPtr() {
		ap, am := fx.loadIfRef(a).pair()
		bp, bm := fx.loadIfRef(b).pair()
		return immOperand(single(fx.fatPtrBinop(op, ap.lo, am.lo, bp.lo, bm.lo)), l)
	}
	if a.kind == opZST {
		// Comparisons of unit-like values.
		switch op {
		case mir.BinEq, mir.BinLe, mir.BinGe:
			return immOperand(fx.boolConst(true), l)
		case mir.BinNe, mir.BinLt, mir.BinGt:
			return immOperand(fx.boolConst(false), l)
		}
		base.Bugf("codegen: %s on zero-sized operands", op.Name())
	}
	av, bv := fx.immOf(a), fx.immOf(b)
	switch op {
	case mir.BinAddWithOverflow, mir.BinSubWithOverflow, mir.BinMulWithOverflow:
		r, o := fx.checkedBinop(op, av, bv, lt)
		return pairOperand(r, single(o), l)
	case mir.BinCmp:
		return immOperand(fx.threeWayCmp(av, bv, lt), l)
	}
	return immOperand(fx.scalarBinop(op, av, bv, lt, b.layout.Ty), l)
}

// intCC returns the comparison condition of op for (un)signed operands.
func intCC(op mir.BinOp, signed bool) backend.IntCC {
	switch op {
	case mir.BinEq:
		return backend.IntEq
	case mir.BinNe:
		return backend.IntNe
	case mir.BinLt:
		if signed {
			return backend.IntSLt
		}
		return backend.IntULt
	case mir.BinLe:
		if signed {
			return backend.IntSLe
		}
		return backend.IntULe
	case mir.BinGt:
		if signed {
			return backend.IntSGt
		}
		return backend.IntUGt
	case mir.BinGe:
		if signed {
			return backend.IntSGe
		}
		return backend.IntUGe
	}
	base.Bugf("codegen: %s is not a comparison", op.Name())
	return 0
}

// floatCC returns the condition of a float comparison (Rust's `!=` is
// unordered-or-not-equal).
func floatCC(op mir.BinOp) backend.FloatCC {
	switch op {
	case mir.BinEq:
		return backend.FloatEq
	case mir.BinNe:
		return backend.FloatUne
	case mir.BinLt:
		return backend.FloatLt
	case mir.BinLe:
		return backend.FloatLe
	case mir.BinGt:
		return backend.FloatGt
	}
	return backend.FloatGe
}

// asInt converts a pointer immediate to I64 (other values unchanged).
func (fx *fnCx) asInt(v backend.Value) backend.Value {
	if v.Type() == backend.Ptr {
		return fx.fb.PtrToInt(v)
	}
	return v
}

// shiftAmt converts a shift amount to the width of lhs type t, masked to
// the bit width (rustc build_masked_shift).
func (fx *fnCx) shiftAmt(rhs val, t backend.Type) backend.Value {
	x := fx.asInt(rhs.lo)
	switch {
	case x.Type().Size() > t.Size():
		x = fx.fb.Ireduce(t, x)
	case x.Type().Size() < t.Size():
		x = fx.fb.Uextend(t, x)
	}
	return fx.fb.Band(x, fx.fb.Iconst(t, t.Bits()-1))
}

// scalarBinop evaluates a non-overflowing binary operation on immediates
// of type lt (rhsTy is the right operand's type, which differs for shifts
// and Offset).
func (fx *fnCx) scalarBinop(op mir.BinOp, a, b val, lt, rhsTy *ty.Ty) val {
	fb := fx.fb
	if lt.IsFloatingPoint() {
		switch op {
		case mir.BinAdd:
			return single(fb.Fadd(a.lo, b.lo))
		case mir.BinSub:
			return single(fb.Fsub(a.lo, b.lo))
		case mir.BinMul:
			return single(fb.Fmul(a.lo, b.lo))
		case mir.BinDiv:
			return single(fb.Fdiv(a.lo, b.lo))
		case mir.BinRem:
			return single(fx.frem(a.lo, b.lo))
		}
		return single(fb.Fcmp(floatCC(op), a.lo, b.lo))
	}
	signed := isSignedTy(lt)
	if a.wide() {
		switch op {
		case mir.BinAdd, mir.BinAddUnchecked:
			return fx.wadd(a, b)
		case mir.BinSub, mir.BinSubUnchecked:
			return fx.wsub(a, b)
		case mir.BinMul, mir.BinMulUnchecked:
			return fx.wmul(a, b)
		case mir.BinDiv:
			return fx.wdivrem(a, b, signed, false)
		case mir.BinRem:
			return fx.wdivrem(a, b, signed, true)
		case mir.BinBitAnd:
			return fx.wand(a, b)
		case mir.BinBitOr:
			return fx.wor(a, b)
		case mir.BinBitXor:
			return fx.wxor(a, b)
		case mir.BinShl, mir.BinShlUnchecked:
			return fx.wshl(a, b)
		case mir.BinShr, mir.BinShrUnchecked:
			return fx.wshr(a, b, signed)
		}
		return single(fx.wcmp(intCC(op, signed), a, b))
	}
	if op == mir.BinOffset {
		pointee, _ := lt.BuiltinDeref(true)
		size := int64(fx.layoutOf(pointee).Size)
		idx := fx.asInt(b.lo)
		if idx.Type().Size() < 8 {
			if isSignedTy(rhsTy) {
				idx = fb.Sextend(backend.I64, idx)
			} else {
				idx = fb.Uextend(backend.I64, idx)
			}
		}
		off := fb.Imul(idx, fx.i64c(size))
		return single(fb.IntToPtr(fb.Iadd(fb.PtrToInt(a.lo), off)))
	}
	x, y := a.lo, b.lo
	switch op {
	case mir.BinShl, mir.BinShlUnchecked:
		return single(fb.Ishl(x, fx.shiftAmt(b, x.Type())))
	case mir.BinShr, mir.BinShrUnchecked:
		amt := fx.shiftAmt(b, x.Type())
		if signed {
			return single(fb.Sshr(x, amt))
		}
		return single(fb.Ushr(x, amt))
	}
	if op.IsComparison() {
		return single(fb.Icmp(intCC(op, signed), fx.asInt(x), fx.asInt(y)))
	}
	switch op {
	case mir.BinAdd, mir.BinAddUnchecked:
		return single(fb.Iadd(x, y))
	case mir.BinSub, mir.BinSubUnchecked:
		return single(fb.Isub(x, y))
	case mir.BinMul, mir.BinMulUnchecked:
		return single(fb.Imul(x, y))
	case mir.BinDiv:
		if signed {
			return single(fb.Sdiv(x, y))
		}
		return single(fb.Udiv(x, y))
	case mir.BinRem:
		if signed {
			return single(fb.Srem(x, y))
		}
		return single(fb.Urem(x, y))
	case mir.BinBitAnd:
		return single(fb.Band(x, y))
	case mir.BinBitOr:
		return single(fb.Bor(x, y))
	case mir.BinBitXor:
		return single(fb.Bxor(x, y))
	}
	base.Bugf("codegen: binary operation %s on %v", op.Name(), lt)
	return val{}
}

// frem computes the float remainder with libm fmod (as LLVM's frem).
func (fx *fnCx) frem(a, b backend.Value) backend.Value {
	name := "fmod"
	if a.Type() == backend.F32 {
		name = "fmodf"
	}
	t := a.Type()
	return fx.callBuiltin(name, []backend.Param{backend.Scalar(t), backend.Scalar(t)}, []backend.Type{t}, a, b)[0]
}

// checkedBinop returns the wrapping result and the overflow flag of
// AddWithOverflow/SubWithOverflow/MulWithOverflow.
func (fx *fnCx) checkedBinop(op mir.BinOp, a, b val, lt *ty.Ty) (val, backend.Value) {
	signed := isSignedTy(lt)
	fb := fx.fb
	if a.wide() {
		switch op {
		case mir.BinAddWithOverflow:
			return fx.waddOverflow(a, b, signed)
		case mir.BinSubWithOverflow:
			return fx.wsubOverflow(a, b, signed)
		}
		return fx.wmulOverflow(a, b, signed)
	}
	var r, o backend.Value
	switch {
	case op == mir.BinAddWithOverflow && signed:
		r, o = fb.SaddOverflow(a.lo, b.lo)
	case op == mir.BinAddWithOverflow:
		r, o = fb.UaddOverflow(a.lo, b.lo)
	case op == mir.BinSubWithOverflow && signed:
		r, o = fb.SsubOverflow(a.lo, b.lo)
	case op == mir.BinSubWithOverflow:
		r, o = fb.UsubOverflow(a.lo, b.lo)
	case signed:
		r, o = fb.SmulOverflow(a.lo, b.lo)
	default:
		r, o = fb.UmulOverflow(a.lo, b.lo)
	}
	return single(r), o
}

// threeWayCmp returns -1, 0 or 1 as an i8 (rustc three-way compare
// lowering of BinOp::Cmp).
func (fx *fnCx) threeWayCmp(a, b val, lt *ty.Ty) val {
	signed := isSignedTy(lt)
	var gt, lt8 backend.Value
	if a.wide() {
		gt = fx.wcmp(intCC(mir.BinGt, signed), a, b)
		lt8 = fx.wcmp(intCC(mir.BinLt, signed), a, b)
	} else if a.lo.Type().IsFloat() {
		gt = fx.fb.Fcmp(backend.FloatGt, a.lo, b.lo)
		lt8 = fx.fb.Fcmp(backend.FloatLt, a.lo, b.lo)
	} else {
		x, y := fx.asInt(a.lo), fx.asInt(b.lo)
		gt = fx.fb.Icmp(intCC(mir.BinGt, signed), x, y)
		lt8 = fx.fb.Icmp(intCC(mir.BinLt, signed), x, y)
	}
	return single(fx.fb.Isub(gt, lt8))
}

// fatPtrBinop compares wide pointers lexicographically by (address,
// metadata) (rustc codegen_fat_ptr_binop).
func (fx *fnCx) fatPtrBinop(op mir.BinOp, ap, am, bp, bm backend.Value) backend.Value {
	fb := fx.fb
	ap, am, bp, bm = fx.asInt(ap), fx.asInt(am), fx.asInt(bp), fx.asInt(bm)
	switch op {
	case mir.BinEq:
		return fb.Band(fb.Icmp(backend.IntEq, ap, bp), fb.Icmp(backend.IntEq, am, bm))
	case mir.BinNe:
		return fb.Bor(fb.Icmp(backend.IntNe, ap, bp), fb.Icmp(backend.IntNe, am, bm))
	case mir.BinLt, mir.BinLe, mir.BinGt, mir.BinGe:
		strict := intCC(map[mir.BinOp]mir.BinOp{mir.BinLe: mir.BinLt, mir.BinGe: mir.BinGt, mir.BinLt: mir.BinLt, mir.BinGt: mir.BinGt}[op], false)
		cc := intCC(op, false)
		return fb.Bor(fb.Icmp(strict, ap, bp), fb.Band(fb.Icmp(backend.IntEq, ap, bp), fb.Icmp(cc, am, bm)))
	}
	base.Bugf("codegen: %s on wide pointers", op.Name())
	return backend.Value{}
}

// codegenUnop evaluates a MIR unary operation.
func (fx *fnCx) codegenUnop(op mir.UnOp, a operandRef, l layout.TyAndLayout) operandRef {
	if op == mir.UnPtrMetadata {
		a = fx.loadIfRef(a)
		if a.kind == opPair {
			return immOperand(a.b, l)
		}
		return zstOperand(l)
	}
	v := fx.immOf(a)
	t := a.layout.Ty
	fb := fx.fb
	switch {
	case op == mir.UnNot && t.IsBool():
		return immOperand(single(fb.Bxor(v.lo, fb.Iconst(backend.I8, 1))), l)
	case op == mir.UnNot && v.wide():
		return immOperand(fx.wnot(v), l)
	case op == mir.UnNot:
		return immOperand(single(fb.Bnot(v.lo)), l)
	case t.IsFloatingPoint():
		return immOperand(single(fb.Fneg(v.lo)), l)
	case v.wide():
		return immOperand(fx.wneg(v), l)
	}
	return immOperand(single(fb.Ineg(v.lo)), l)
}
