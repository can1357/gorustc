package consteval

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// This file ports the scalar arithmetic of rustc_const_eval: operator.rs
// (binary_int_op, binary_bool_op, binary_char_op, binary_float_op, unary_op),
// cast.rs (int_to_int_or_float, float_to_float_or_int) and the numeric parts
// of intrinsics.rs, with the const-eval machine's deterministic choices: NaN
// results are always the preferred (positive quiet, zero payload) NaN,
// fmuladd always fuses, and min/max of equal operands picks the left one.

// Canonical NaN bit patterns (rustc Machine::generate_nan default, F::NAN).
const (
	canonicalNaN32 = 0x7fc00000
	canonicalNaN64 = 0x7ff8000000000000
)

// u128Bool is the 1-byte scalar of b.
func u128Bool(b bool) ty.ScalarInt { return ty.ScalarIntFromBool(b) }

// orderingScalar returns core::cmp::Ordering for c (-1, 0, 1) as an i8 scalar.
func orderingScalar(c int) ty.ScalarInt {
	return ty.NewScalarInt(base.U128FromI64(int64(c)), 1)
}

// scalarBits returns the bit width of s.
func scalarBits(s ty.ScalarInt) uint { return uint(s.Size()) * 8 }

// signBit reports whether bit w-1 of v is set.
func signBit(v base.Uint128, w uint) bool {
	return !v.Shr(w - 1).And(base.U128From64(1)).IsZero()
}

// binaryIntOp is rustc InterpCx::binary_int_op on raw scalars. lSigned and
// rSigned are the operand signedness; shifts may have a different rhs type.
// Comparisons return a bool scalar, BinCmp the Ordering as an i8 scalar.
// overflow is the overflow flag of arithmetic ops; ub is a non-empty rustc UB
// message when the operation is undefined (division by zero, MIN / -1,
// overflowing unchecked ops).
func binaryIntOp(op mir.BinOp, l ty.ScalarInt, lSigned bool, r ty.ScalarInt, rSigned bool) (res ty.ScalarInt, overflow bool, ub string) {
	size := l.Size()
	w := scalarBits(l)

	switch op {
	case mir.BinShl, mir.BinShlUnchecked, mir.BinShr, mir.BinShrUnchecked:
		// The modulus is a power of two, so rem_euclid is a mask for both
		// signed and unsigned shift amounts.
		amount := uint(r.Data().Lo & uint64(w-1))
		var outOfRange bool
		if rSigned {
			s := r.Signed()
			outOfRange = s.Hi != 0 || s.Lo != uint64(amount)
		} else {
			d := r.Data()
			outOfRange = d.Hi != 0 || d.Lo != uint64(amount)
		}
		left := op == mir.BinShl || op == mir.BinShlUnchecked
		var v base.Uint128
		switch {
		case left:
			v = l.Data().Shl(amount)
		case lSigned:
			v = l.Signed().Sar(amount)
		default:
			v = l.Data().Shr(amount)
		}
		res = ty.NewScalarInt(v, size)
		if outOfRange && (op == mir.BinShlUnchecked || op == mir.BinShrUnchecked) {
			name := "unchecked_shr"
			if left {
				name = "unchecked_shl"
			}
			var shown string
			if rSigned {
				shown = r.Signed().BigSigned().String()
			} else {
				shown = r.Data().String()
			}
			return res, false, fmt.Sprintf("overflowing shift by %s in `%s`", shown, name)
		}
		return res, false, ""
	}

	if l.Size() != r.Size() || lSigned != rSigned {
		base.Bugf("consteval: asymmetric binary op %s on %d/%v and %d/%v", op.Name(), l.Size(), lSigned, r.Size(), rSigned)
	}

	switch op {
	case mir.BinEq:
		return u128Bool(l.Data() == r.Data()), false, ""
	case mir.BinNe:
		return u128Bool(l.Data() != r.Data()), false, ""
	case mir.BinBitAnd:
		return ty.NewScalarInt(l.Data().And(r.Data()), size), false, ""
	case mir.BinBitOr:
		return ty.NewScalarInt(l.Data().Or(r.Data()), size), false, ""
	case mir.BinBitXor:
		return ty.NewScalarInt(l.Data().Xor(r.Data()), size), false, ""
	case mir.BinLt, mir.BinLe, mir.BinGt, mir.BinGe, mir.BinCmp:
		var c int
		if lSigned {
			c = l.Signed().CmpSigned(r.Signed())
		} else {
			c = l.Data().Cmp(r.Data())
		}
		switch op {
		case mir.BinLt:
			return u128Bool(c < 0), false, ""
		case mir.BinLe:
			return u128Bool(c <= 0), false, ""
		case mir.BinGt:
			return u128Bool(c > 0), false, ""
		case mir.BinGe:
			return u128Bool(c >= 0), false, ""
		}
		return orderingScalar(c), false, ""
	case mir.BinDiv, mir.BinRem:
		if r.Data().IsZero() {
			if op == mir.BinDiv {
				return res, false, "dividing by zero"
			}
			return res, false, "calculating the remainder with a divisor of zero"
		}
		var q, m base.Uint128
		if lSigned {
			minV := base.U128From64(1).Shl(w - 1)
			if l.Data() == minV && r.Data() == base.U128From64(1).Shl(w).Sub(base.U128From64(1)).Truncate(w) {
				if op == mir.BinDiv {
					return res, false, "overflow in signed division (dividing MIN by -1)"
				}
				return res, false, "overflow in signed remainder (dividing MIN by -1)"
			}
			q, m = l.Signed().DivModSigned(r.Signed())
		} else {
			q, m = l.Data().DivMod(r.Data())
		}
		if op == mir.BinDiv {
			return ty.NewScalarInt(q, size), false, ""
		}
		return ty.NewScalarInt(m, size), false, ""
	}

	var intrinsic string
	switch op {
	case mir.BinAdd, mir.BinAddWithOverflow, mir.BinAddUnchecked:
		a, b := l.Data(), r.Data()
		v := a.Add(b).Truncate(w)
		if lSigned {
			overflow = signBit(a.Xor(v).And(b.Xor(v)), w)
		} else {
			overflow = v.Cmp(a) < 0
		}
		res, intrinsic = ty.NewScalarInt(v, size), "unchecked_add"
	case mir.BinSub, mir.BinSubWithOverflow, mir.BinSubUnchecked:
		a, b := l.Data(), r.Data()
		v := a.Sub(b).Truncate(w)
		if lSigned {
			overflow = signBit(a.Xor(b).And(a.Xor(v)), w)
		} else {
			overflow = a.Cmp(b) < 0
		}
		res, intrinsic = ty.NewScalarInt(v, size), "unchecked_sub"
	case mir.BinMul, mir.BinMulWithOverflow, mir.BinMulUnchecked:
		res, overflow = mulOverflow(l, r, lSigned)
		intrinsic = "unchecked_mul"
	default:
		base.Bugf("consteval: invalid integer binary op %s", op.Name())
	}
	if overflow && (op == mir.BinAddUnchecked || op == mir.BinSubUnchecked || op == mir.BinMulUnchecked) {
		return res, overflow, fmt.Sprintf("arithmetic overflow in `%s`", intrinsic)
	}
	return res, overflow, ""
}

// mulOverflow returns the wrapping product of l and r and whether the exact
// product does not fit the operand type.
func mulOverflow(l, r ty.ScalarInt, signed bool) (ty.ScalarInt, bool) {
	size := l.Size()
	w := scalarBits(l)
	if w <= 64 {
		// The exact product of two values of at most 64 bits fits in 128.
		if signed {
			p := l.Signed().Mul(r.Signed())
			return ty.NewScalarInt(p, size), p.Truncate(w).SignExtend(w) != p
		}
		p := l.Data().Mul(r.Data())
		return ty.NewScalarInt(p, size), !p.Shr(w).IsZero()
	}
	var a, b *big.Int
	if signed {
		a, b = l.Signed().BigSigned(), r.Signed().BigSigned()
	} else {
		a, b = l.Data().Big(), r.Data().Big()
	}
	p := new(big.Int).Mul(a, b)
	wrapped := ty.NewScalarInt(base.U128FromBig(new(big.Int).And(p, maxU128Big())), size)
	var back *big.Int
	if signed {
		back = wrapped.Signed().BigSigned()
	} else {
		back = wrapped.Data().Big()
	}
	return wrapped, back.Cmp(p) != 0
}

// maxU128Big returns 2^128-1.
func maxU128Big() *big.Int {
	return new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 128), big.NewInt(1))
}

// binaryBoolOp is rustc binary_bool_op.
func binaryBoolOp(op mir.BinOp, l, r bool) bool {
	switch op {
	case mir.BinEq:
		return l == r
	case mir.BinNe:
		return l != r
	case mir.BinLt:
		return !l && r
	case mir.BinLe:
		return !l || r
	case mir.BinGt:
		return l && !r
	case mir.BinGe:
		return l || !r
	case mir.BinBitAnd:
		return l && r
	case mir.BinBitOr:
		return l || r
	case mir.BinBitXor:
		return l != r
	}
	base.Bugf("consteval: invalid bool op %s", op.Name())
	return false
}

// binaryCharOp is rustc binary_char_op: comparisons yield a bool scalar and
// BinCmp the Ordering as an i8 scalar.
func binaryCharOp(op mir.BinOp, l, r uint32) ty.ScalarInt {
	switch op {
	case mir.BinEq:
		return u128Bool(l == r)
	case mir.BinNe:
		return u128Bool(l != r)
	case mir.BinLt:
		return u128Bool(l < r)
	case mir.BinLe:
		return u128Bool(l <= r)
	case mir.BinGt:
		return u128Bool(l > r)
	case mir.BinGe:
		return u128Bool(l >= r)
	case mir.BinCmp:
		switch {
		case l < r:
			return orderingScalar(-1)
		case l > r:
			return orderingScalar(1)
		}
		return orderingScalar(0)
	}
	base.Bugf("consteval: invalid char op %s", op.Name())
	return ty.ScalarInt{}
}

// floatSize returns the byte size of fty.
func floatSize(fty ty.FloatTy) uint8 {
	return [...]uint8{2, 4, 8, 16}[fty]
}

// f32Val and f64Val decode raw float bits.
func f32Val(s ty.ScalarInt) float32 { return math.Float32frombits(uint32(s.Data().Lo)) }
func f64Val(s ty.ScalarInt) float64 { return math.Float64frombits(s.Data().Lo) }

// fromF32 and fromF64 encode a result, replacing any NaN by the canonical
// NaN (rustc adjust_nan with the default generate_nan).
func fromF32(f float32) ty.ScalarInt {
	if f != f {
		return ty.NewScalarInt(base.U128From64(canonicalNaN32), 4)
	}
	return ty.NewScalarInt(base.U128From64(uint64(math.Float32bits(f))), 4)
}

func fromF64(f float64) ty.ScalarInt {
	if f != f {
		return ty.NewScalarInt(base.U128From64(canonicalNaN64), 8)
	}
	return ty.NewScalarInt(base.U128From64(math.Float64bits(f)), 8)
}

// floatAsF64 widens an f32/f64 scalar to float64 exactly.
func floatAsF64(fty ty.FloatTy, s ty.ScalarInt) float64 {
	if fty == ty.F32 {
		return float64(f32Val(s))
	}
	return f64Val(s)
}

// fromF64As encodes the float64 f (exactly representable in fty, or NaN) as fty.
func fromF64As(fty ty.FloatTy, f float64) ty.ScalarInt {
	if fty == ty.F32 {
		return fromF32(float32(f))
	}
	return fromF64(f)
}

// binaryFloatOp is rustc binary_float_op: comparisons give a bool scalar,
// arithmetic the IEEE result bits with NaN results canonicalized.
func binaryFloatOp(op mir.BinOp, fty ty.FloatTy, l, r ty.ScalarInt) ty.ScalarInt {
	switch op {
	case mir.BinEq, mir.BinNe, mir.BinLt, mir.BinLe, mir.BinGt, mir.BinGe:
		c, unord := floatCompare(fty, l, r)
		switch op {
		case mir.BinEq:
			return u128Bool(!unord && c == 0)
		case mir.BinNe:
			return u128Bool(unord || c != 0)
		case mir.BinLt:
			return u128Bool(!unord && c < 0)
		case mir.BinLe:
			return u128Bool(!unord && c <= 0)
		case mir.BinGt:
			return u128Bool(!unord && c > 0)
		}
		return u128Bool(!unord && c >= 0)
	}
	if isSoftFloat(fty) {
		return softArith(op, fty, l, r)
	}
	if fty == ty.F32 {
		a, b := f32Val(l), f32Val(r)
		switch op {
		case mir.BinAdd:
			return fromF32(float32(a + b))
		case mir.BinSub:
			return fromF32(float32(a - b))
		case mir.BinMul:
			return fromF32(float32(a * b))
		case mir.BinDiv:
			return fromF32(float32(a / b))
		case mir.BinRem:
			// fmod is exact, so computing it on the widened values and
			// narrowing loses nothing.
			return fromF32(float32(math.Mod(float64(a), float64(b))))
		}
	} else {
		a, b := f64Val(l), f64Val(r)
		switch op {
		case mir.BinAdd:
			return fromF64(float64(a + b))
		case mir.BinSub:
			return fromF64(float64(a - b))
		case mir.BinMul:
			return fromF64(float64(a * b))
		case mir.BinDiv:
			return fromF64(float64(a / b))
		case mir.BinRem:
			return fromF64(math.Mod(a, b))
		}
	}
	base.Bugf("consteval: invalid float op %s", op.Name())
	return ty.ScalarInt{}
}

// unaryIntOp is rustc unary_op on integers: UnNot and wrapping UnNeg.
func unaryIntOp(op mir.UnOp, v ty.ScalarInt, signed bool) ty.ScalarInt {
	switch op {
	case mir.UnNot:
		return ty.NewScalarInt(v.Data().Not(), v.Size())
	case mir.UnNeg:
		return ty.NewScalarInt(v.Data().Neg(), v.Size())
	}
	base.Bugf("consteval: invalid integer unary op %s", op.Name())
	return ty.ScalarInt{}
}

// signMask returns the sign bit of a float of fty.
func signMask(fty ty.FloatTy) base.Uint128 {
	return base.U128From64(1).Shl(uint(floatSize(fty))*8 - 1)
}

// negFloat flips the sign bit of v (no NaN adjustment).
func negFloat(fty ty.FloatTy, v ty.ScalarInt) ty.ScalarInt {
	return ty.NewScalarInt(v.Data().Xor(signMask(fty)), floatSize(fty))
}

// castIntToInt is an integer as-cast: sign/zero-extend or truncate.
func castIntToInt(v ty.ScalarInt, srcSigned bool, dstSize uint8) ty.ScalarInt {
	if srcSigned {
		return ty.NewScalarInt(v.Signed(), dstSize)
	}
	return ty.NewScalarInt(v.Data(), dstSize)
}

// castIntToFloat is an int-to-float as-cast, rounding to nearest-even.
func castIntToFloat(v ty.ScalarInt, srcSigned bool, dst ty.FloatTy) ty.ScalarInt {
	if isSoftFloat(dst) {
		if srcSigned {
			return softFromInt(dst, v.Signed().BigSigned())
		}
		return softFromInt(dst, v.Data().Big())
	}
	if v.Size() <= 8 {
		// Go converts 64-bit integers with a single correctly rounded step.
		if srcSigned {
			i := int64(v.Signed().Lo)
			if dst == ty.F32 {
				return fromF32(float32(i))
			}
			return fromF64(float64(i))
		}
		u := v.Data().Lo
		if dst == ty.F32 {
			return fromF32(float32(u))
		}
		return fromF64(float64(u))
	}
	var bi *big.Int
	if srcSigned {
		bi = v.Signed().BigSigned()
	} else {
		bi = v.Data().Big()
	}
	bf := new(big.Float).SetPrec(128).SetMode(big.ToNearestEven).SetInt(bi)
	if dst == ty.F32 {
		f, _ := bf.Float32()
		return fromF32(f)
	}
	f, _ := bf.Float64()
	return fromF64(f)
}

// castFloatToInt is a float-to-int as-cast: truncate toward zero,
// saturating at the destination bounds, NaN to 0.
func castFloatToInt(v ty.ScalarInt, src ty.FloatTy, dstSize uint8, dstSigned bool) ty.ScalarInt {
	x, bi := floatTrunc(src, v)
	w := uint(dstSize) * 8
	var lo, hi base.Uint128 // bounds as raw bits
	if dstSigned {
		hi = base.U128From64(1).Shl(w - 1).Sub(base.U128From64(1))
		lo = base.U128From64(1).Shl(w - 1)
	} else {
		hi = base.U128From64(1).Shl(w).Sub(base.U128From64(1))
		if w == 128 {
			hi = base.Uint128{Hi: math.MaxUint64, Lo: math.MaxUint64}
		}
	}
	switch x.kind {
	case sfNaN:
		return ty.NewScalarInt(base.Uint128{}, dstSize)
	case sfInf:
		if x.neg {
			return ty.NewScalarInt(lo, dstSize)
		}
		return ty.NewScalarInt(hi, dstSize)
	}
	var hiB, loB *big.Int
	if dstSigned {
		hiB = ty.NewScalarInt(hi, dstSize).Signed().BigSigned()
		loB = ty.NewScalarInt(lo, dstSize).Signed().BigSigned()
	} else {
		hiB, loB = hi.Big(), new(big.Int)
	}
	switch {
	case bi.Cmp(hiB) > 0:
		return ty.NewScalarInt(hi, dstSize)
	case bi.Cmp(loB) < 0:
		return ty.NewScalarInt(lo, dstSize)
	}
	if bi.Sign() < 0 {
		bi.And(bi, maxU128Big())
	}
	return ty.NewScalarInt(base.U128FromBig(bi), dstSize)
}

// castFloatToFloat is a float-to-float as-cast, rounding to nearest-even;
// NaN becomes the canonical NaN. A cast to the same type keeps the bits.
func castFloatToFloat(v ty.ScalarInt, src, dst ty.FloatTy) ty.ScalarInt {
	if src == dst {
		return v
	}
	if isSoftFloat(src) || isSoftFloat(dst) {
		return softConvert(v, src, dst)
	}
	f := floatAsF64(src, v)
	if dst == ty.F32 {
		return fromF32(float32(f))
	}
	return fromF64(f)
}

// numericIntrinsic is rustc numeric_intrinsic. The count intrinsics return a
// u32; bswap and bitreverse keep v's size. The caller rejects zero inputs to
// the *_nonzero variants (UB "`ctlz_nonzero` called on 0") before calling.
func numericIntrinsic(name string, v ty.ScalarInt, signed bool) ty.ScalarInt {
	d := v.Data()
	w := scalarBits(v)
	extra := 128 - w
	u32 := func(n int) ty.ScalarInt { return ty.NewScalarInt(base.U128From64(uint64(n)), 4) }
	switch name {
	case "ctpop":
		return u32(bits.OnesCount64(d.Hi) + bits.OnesCount64(d.Lo))
	case "ctlz", "ctlz_nonzero":
		n := bits.LeadingZeros64(d.Hi)
		if d.Hi == 0 {
			n += bits.LeadingZeros64(d.Lo)
		}
		return u32(n - int(extra))
	case "cttz", "cttz_nonzero":
		n := bits.TrailingZeros64(d.Lo)
		if d.Lo == 0 {
			n += bits.TrailingZeros64(d.Hi)
		}
		if n > int(w) {
			n = int(w)
		}
		return u32(n)
	case "bswap":
		s := d.Shl(extra)
		return ty.NewScalarInt(base.Uint128{Hi: bits.ReverseBytes64(s.Lo), Lo: bits.ReverseBytes64(s.Hi)}, v.Size())
	case "bitreverse":
		s := d.Shl(extra)
		return ty.NewScalarInt(base.Uint128{Hi: bits.Reverse64(s.Lo), Lo: bits.Reverse64(s.Hi)}, v.Size())
	}
	base.Bugf("consteval: not a numeric intrinsic: %s", name)
	return ty.ScalarInt{}
}

// saturatingArith is rustc saturating_arith for op BinAdd or BinSub.
func saturatingArith(op mir.BinOp, l, r ty.ScalarInt, signed bool) ty.ScalarInt {
	wop, ok := op.WrappingToOverflowing()
	if !ok || (op != mir.BinAdd && op != mir.BinSub) {
		base.Bugf("consteval: saturating op %s", op.Name())
	}
	res, overflow, _ := binaryIntOp(wop, l, signed, r, signed)
	if !overflow {
		return res
	}
	w := scalarBits(l)
	one := base.U128From64(1)
	if signed {
		if !signBit(l.Data(), w) {
			return ty.NewScalarInt(one.Shl(w-1).Sub(one), l.Size())
		}
		return ty.NewScalarInt(one.Shl(w-1), l.Size())
	}
	if op == mir.BinAdd {
		return ty.NewScalarInt(base.Uint128{Hi: math.MaxUint64, Lo: math.MaxUint64}, l.Size())
	}
	return ty.NewScalarInt(base.Uint128{}, l.Size())
}

// rotateIntrinsic is rotate_left / rotate_right; shift is taken modulo the
// bit width.
func rotateIntrinsic(left bool, v ty.ScalarInt, shift uint32) ty.ScalarInt {
	w := scalarBits(v)
	s := uint(shift) % w
	if !left {
		s = (w - s) % w
	}
	d := v.Data()
	return ty.NewScalarInt(d.Shl(s).Or(d.Shr((w-s)%128)), v.Size())
}

// funnelShift is rustc funnel_shift (unchecked_funnel_shl/shr): the
// concatenation a:b shifted by shift, keeping the high (left) or low (right)
// half. ub is set when shift is not below the bit width.
func funnelShift(left bool, a, b ty.ScalarInt, shift uint32) (ty.ScalarInt, string) {
	w := scalarBits(a)
	if uint(shift) >= w {
		dir := "right"
		if left {
			dir = "left"
		}
		return ty.ScalarInt{}, fmt.Sprintf("overflowing shift by %d in %s funnel shift", shift, dir)
	}
	s := uint(shift)
	inv := w - s
	// Shifts by 128 yield zero in base.Uint128, matching unbounded shifts.
	var v base.Uint128
	if left {
		v = a.Data().Shl(s).Or(b.Data().Shr(inv))
	} else {
		v = a.Data().Shl(inv).Or(b.Data().Shr(s))
	}
	return ty.NewScalarInt(v, a.Size()), ""
}

// exactDiv is rustc exact_div: UB when the division has a remainder, the
// divisor is zero, or it is MIN / -1.
func exactDiv(l, r ty.ScalarInt, signed bool) (ty.ScalarInt, string) {
	rem, _, ub := binaryIntOp(mir.BinRem, l, signed, r, signed)
	if ub != "" {
		return ty.ScalarInt{}, ub
	}
	if !rem.Data().IsZero() {
		return ty.ScalarInt{}, fmt.Sprintf("exact_div: %s cannot be divided by %s without remainder",
			formatInt(l, signed), formatInt(r, signed))
	}
	q, _, ub := binaryIntOp(mir.BinDiv, l, signed, r, signed)
	return q, ub
}

// formatInt prints s as a decimal of its signedness.
func formatInt(s ty.ScalarInt, signed bool) string {
	if signed {
		return s.Signed().BigSigned().String()
	}
	return s.Data().String()
}

// floatIntrinsic evaluates the float intrinsic name (without type suffix) on
// fty-typed raw bits. ok is false for unknown names. fabs and copysign work
// for every width; f16/f128 use the software implementation.
func floatIntrinsic(name string, fty ty.FloatTy, args ...ty.ScalarInt) (ty.ScalarInt, bool) {
	size := floatSize(fty)
	switch name {
	case "fabs":
		return ty.NewScalarInt(args[0].Data().And(signMask(fty).Not()), size), true
	case "copysign":
		m := signMask(fty)
		return ty.NewScalarInt(args[0].Data().And(m.Not()).Or(args[1].Data().And(m)), size), true
	case "floor", "ceil", "trunc", "round", "round_ties_even":
		if isSoftFloat(fty) {
			return softRoundIntegral(name, fty, args[0]), true
		}
		x := floatAsF64(fty, args[0])
		var f float64
		switch name {
		case "floor":
			f = math.Floor(x)
		case "ceil":
			f = math.Ceil(x)
		case "trunc":
			f = math.Trunc(x)
		case "round":
			f = math.Round(x)
		default:
			f = math.RoundToEven(x)
		}
		return fromF64As(fty, f), true
	case "minimum", "maximum", "minimum_number_nsz", "maximum_number_nsz":
		return floatMinMax(name, fty, args[0], args[1]), true
	case "fadd_algebraic":
		return binaryFloatOp(mir.BinAdd, fty, args[0], args[1]), true
	case "fsub_algebraic":
		return binaryFloatOp(mir.BinSub, fty, args[0], args[1]), true
	case "fmul_algebraic":
		return binaryFloatOp(mir.BinMul, fty, args[0], args[1]), true
	case "fdiv_algebraic":
		return binaryFloatOp(mir.BinDiv, fty, args[0], args[1]), true
	case "frem_algebraic":
		return binaryFloatOp(mir.BinRem, fty, args[0], args[1]), true
	case "fma", "fmuladd":
		// The const-eval machine always fuses fmuladd.
		return fusedMulAdd(fty, args[0], args[1], args[2]), true
	}
	return ty.ScalarInt{}, false
}

// floatMinMax is rustc float_minmax with the const-eval machine: IEEE
// minimum/maximum, or minNum/maxNum where equal operands (±0) yield the left
// one; NaN results are canonical.
func floatMinMax(name string, fty ty.FloatTy, l, r ty.ScalarInt) ty.ScalarInt {
	c, unord := floatCompare(fty, l, r)
	aNaN, bNaN := unord && isNaNBits(fty, l), unord && isNaNBits(fty, r)
	nsz := name == "minimum_number_nsz" || name == "maximum_number_nsz"
	if nsz && !unord && c == 0 {
		return l
	}
	isMin := name == "minimum" || name == "minimum_number_nsz"
	m := signMask(fty)
	isZero := func(s ty.ScalarInt) bool { return s.Data().And(m.Not()).IsZero() }
	signbit := func(s ty.ScalarInt) bool { return !s.Data().And(m).IsZero() }
	var pickL bool
	switch {
	case nsz && aNaN:
		pickL = false
	case nsz && bNaN:
		pickL = true
	case aNaN:
		pickL = true
	case bNaN:
		pickL = false
	case isZero(l) && isZero(r) && signbit(l) != signbit(r):
		pickL = signbit(l) == isMin
	case isMin:
		pickL = c <= 0
	default:
		pickL = c >= 0
	}
	res := r
	if pickL {
		res = l
	}
	if isNaNBits(fty, res) {
		return canonicalNaN(fty)
	}
	return res
}

// fusedMulAdd computes a*b+c with a single rounding.
func fusedMulAdd(fty ty.FloatTy, a, b, c ty.ScalarInt) ty.ScalarInt {
	if isSoftFloat(fty) {
		return softFMA(fty, decodeFloat(fty, a), decodeFloat(fty, b), decodeFloat(fty, c))
	}
	if fty == ty.F64 {
		return fromF64(math.FMA(f64Val(a), f64Val(b), f64Val(c)))
	}
	x, y, z := float64(f32Val(a)), float64(f32Val(b)), float64(f32Val(c))
	// The f32 product is exact in float64.
	p := float64(x * y)
	if math.IsInf(p, 0) || math.IsNaN(p) || math.IsInf(z, 0) || math.IsNaN(z) {
		return fromF32(float32(float64(p + z)))
	}
	if p == 0 || z == 0 {
		// One addend is zero: float64 addition is exact here (or gives the
		// IEEE signed-zero result), so a single narrowing is correct.
		return fromF32(float32(float64(p + z)))
	}
	s := new(big.Float).SetPrec(1100).Add(new(big.Float).SetFloat64(p), new(big.Float).SetFloat64(z))
	if s.Sign() == 0 {
		return fromF32(0)
	}
	f, _ := s.Float32()
	return fromF32(f)
}
