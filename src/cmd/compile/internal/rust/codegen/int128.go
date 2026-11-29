package codegen

import (
	"math"

	"cmd/compile/internal/rust/backend"
)

// This file implements 128-bit integer arithmetic on (lo, hi) pairs of I64
// values. Add, subtract, negate, bitwise operations, shifts, comparisons,
// multiplication and the overflow-checked variants are inline; division,
// remainder and float conversions
// call the compiler-builtins routines (`__udivti3`, `__divti3`,
// `__umodti3`, `__modti3`, `__floattidf`, `__fixdfti`, ...),
// which compiler_builtins exports with the C ABI under those names (and
// which libgcc provides as well). __int128 travels in a register pair in
// the C convention.

func (fx *fnCx) i64c(c int64) backend.Value { return fx.fb.Iconst(backend.I64, c) }

// wconst returns the 128-bit constant (lo, hi).
func (fx *fnCx) wconst(lo, hi uint64) val {
	return val{fx.i64c(int64(lo)), fx.i64c(int64(hi))}
}

func (fx *fnCx) wadd(a, b val) val {
	lo, c := fx.fb.AddCarry(a.lo, b.lo, fx.i64c(0))
	hi, _ := fx.fb.AddCarry(a.hi, b.hi, c)
	return val{lo, hi}
}

func (fx *fnCx) wsub(a, b val) val {
	lo, c := fx.fb.SubBorrow(a.lo, b.lo, fx.i64c(0))
	hi, _ := fx.fb.SubBorrow(a.hi, b.hi, c)
	return val{lo, hi}
}

func (fx *fnCx) wneg(a val) val { return fx.wsub(fx.wconst(0, 0), a) }
func (fx *fnCx) wnot(a val) val { return val{fx.fb.Bnot(a.lo), fx.fb.Bnot(a.hi)} }
func (fx *fnCx) wand(a, b val) val {
	return val{fx.fb.Band(a.lo, b.lo), fx.fb.Band(a.hi, b.hi)}
}
func (fx *fnCx) wor(a, b val) val { return val{fx.fb.Bor(a.lo, b.lo), fx.fb.Bor(a.hi, b.hi)} }
func (fx *fnCx) wxor(a, b val) val {
	return val{fx.fb.Bxor(a.lo, b.lo), fx.fb.Bxor(a.hi, b.hi)}
}

// wmul returns the wrapping product.
func (fx *fnCx) wmul(a, b val) val {
	hi, lo := fx.fb.UmulWide(a.lo, b.lo)
	hi = fx.fb.Iadd(hi, fx.fb.Imul(a.lo, b.hi))
	hi = fx.fb.Iadd(hi, fx.fb.Imul(a.hi, b.lo))
	return val{lo, hi}
}

// wsel returns c ? a : b.
func (fx *fnCx) wsel(c backend.Value, a, b val) val {
	return val{fx.fb.Select(c, a.lo, b.lo), fx.fb.Select(c, a.hi, b.hi)}
}

// shiftAmount returns amt as an I64 masked to 0..127.
func (fx *fnCx) shiftAmount(amt val) backend.Value {
	s := amt.lo
	if s.Type() == backend.Ptr {
		s = fx.fb.PtrToInt(s)
	}
	if s.Type() != backend.I64 {
		s = fx.fb.Uextend(backend.I64, s)
	}
	return fx.fb.Band(s, fx.i64c(127))
}

// wshl returns a << (amt & 127).
func (fx *fnCx) wshl(a val, amt val) val {
	fb := fx.fb
	s := fx.shiftAmount(amt)
	s63 := fb.Band(s, fx.i64c(63))
	big := fb.Icmp(backend.IntUGe, s, fx.i64c(64))
	// s < 64: lo << s, (hi << s) | (lo >> 1 >> (63 - s)).
	lo := fb.Ishl(a.lo, s63)
	carry := fb.Ushr(fb.Ushr(a.lo, fx.i64c(1)), fb.Isub(fx.i64c(63), s63))
	hi := fb.Bor(fb.Ishl(a.hi, s63), carry)
	// s >= 64: 0, lo << (s - 64).
	bigHi := fb.Ishl(a.lo, s63)
	return val{fb.Select(big, fx.i64c(0), lo), fb.Select(big, bigHi, hi)}
}

// wshr returns a >> (amt & 127), arithmetic if signed.
func (fx *fnCx) wshr(a val, amt val, signed bool) val {
	fb := fx.fb
	s := fx.shiftAmount(amt)
	s63 := fb.Band(s, fx.i64c(63))
	big := fb.Icmp(backend.IntUGe, s, fx.i64c(64))
	shr := fb.Ushr
	if signed {
		shr = fb.Sshr
	}
	carry := fb.Ishl(fb.Ishl(a.hi, fx.i64c(1)), fb.Isub(fx.i64c(63), s63))
	lo := fb.Bor(fb.Ushr(a.lo, s63), carry)
	hi := shr(a.hi, s63)
	bigLo := shr(a.hi, s63)
	bigHi := fx.i64c(0)
	if signed {
		bigHi = fb.Sshr(a.hi, fx.i64c(63))
	}
	return val{fb.Select(big, bigLo, lo), fb.Select(big, bigHi, hi)}
}

// wcmp compares two 128-bit values; the result is an I8 0/1.
func (fx *fnCx) wcmp(cc backend.IntCC, a, b val) backend.Value {
	fb := fx.fb
	switch cc {
	case backend.IntEq, backend.IntNe:
		x := fb.Bor(fb.Bxor(a.lo, b.lo), fb.Bxor(a.hi, b.hi))
		return fb.Icmp(cc, x, fx.i64c(0))
	}
	// Ordered: compare the high halves (signed or unsigned), the low
	// halves unsigned when the high halves are equal.
	var lowCC backend.IntCC
	switch cc {
	case backend.IntSLt, backend.IntULt:
		lowCC = backend.IntULt
	case backend.IntSLe, backend.IntULe:
		lowCC = backend.IntULe
	case backend.IntSGt, backend.IntUGt:
		lowCC = backend.IntUGt
	default:
		lowCC = backend.IntUGe
	}
	strict := cc
	switch cc {
	case backend.IntSLe:
		strict = backend.IntSLt
	case backend.IntSGe:
		strict = backend.IntSGt
	case backend.IntULe:
		strict = backend.IntULt
	case backend.IntUGe:
		strict = backend.IntUGt
	}
	hiEq := fb.Icmp(backend.IntEq, a.hi, b.hi)
	return fb.Select(hiEq, fb.Icmp(lowCC, a.lo, b.lo), fb.Icmp(strict, a.hi, b.hi))
}

// waddOverflow returns a+b and whether it overflowed.
func (fx *fnCx) waddOverflow(a, b val, signed bool) (val, backend.Value) {
	fb := fx.fb
	lo, c := fb.AddCarry(a.lo, b.lo, fx.i64c(0))
	hi, c2 := fb.AddCarry(a.hi, b.hi, c)
	if !signed {
		return val{lo, hi}, c2
	}
	x := fb.Band(fb.Bxor(hi, a.hi), fb.Bxor(hi, b.hi))
	return val{lo, hi}, fb.Icmp(backend.IntSLt, x, fx.i64c(0))
}

// wsubOverflow returns a-b and whether it overflowed.
func (fx *fnCx) wsubOverflow(a, b val, signed bool) (val, backend.Value) {
	fb := fx.fb
	lo, c := fb.SubBorrow(a.lo, b.lo, fx.i64c(0))
	hi, c2 := fb.SubBorrow(a.hi, b.hi, c)
	if !signed {
		return val{lo, hi}, c2
	}
	x := fb.Band(fb.Bxor(a.hi, b.hi), fb.Bxor(a.hi, hi))
	return val{lo, hi}, fb.Icmp(backend.IntSLt, x, fx.i64c(0))
}

// wmulFull returns the 256-bit unsigned product of a and b as four
// 64-bit limbs, least significant first.
func (fx *fnCx) wmulFull(a, b val) [4]backend.Value {
	fb := fx.fb
	zero := fx.i64c(0)
	h00, l00 := fb.UmulWide(a.lo, b.lo)
	h01, l01 := fb.UmulWide(a.lo, b.hi)
	h10, l10 := fb.UmulWide(a.hi, b.lo)
	h11, l11 := fb.UmulWide(a.hi, b.hi)
	r1, c1a := fb.AddCarry(h00, l01, zero)
	r1, c1b := fb.AddCarry(r1, l10, zero)
	r2, c2a := fb.AddCarry(h01, h10, c1a)
	r2, c2b := fb.AddCarry(r2, l11, c1b)
	r3 := fb.Iadd(fb.Iadd(h11, fb.Uextend(backend.I64, c2a)), fb.Uextend(backend.I64, c2b))
	return [4]backend.Value{l00, r1, r2, r3}
}

// wmulOverflow returns a*b and whether it overflowed (LLVM's
// [us]mul.with.overflow expansion: the high half of the full product must
// be the extension of the low half).
func (fx *fnCx) wmulOverflow(a, b val, signed bool) (val, backend.Value) {
	fb := fx.fb
	r := fx.wmulFull(a, b)
	lo := val{r[0], r[1]}
	hi := val{r[2], r[3]}
	if !signed {
		return lo, fx.wcmp(backend.IntNe, hi, fx.wconst(0, 0))
	}
	// Signed high half: subtract b if a < 0 and a if b < 0.
	zero := fx.wconst(0, 0)
	aNeg := fb.Icmp(backend.IntSLt, a.hi, fx.i64c(0))
	bNeg := fb.Icmp(backend.IntSLt, b.hi, fx.i64c(0))
	hi = fx.wsub(hi, fx.wsel(aNeg, b, zero))
	hi = fx.wsub(hi, fx.wsel(bNeg, a, zero))
	sign := fb.Sshr(lo.hi, fx.i64c(63))
	return lo, fx.wcmp(backend.IntNe, hi, val{sign, sign})
}

// wdivrem calls the compiler-builtins division routines.
func (fx *fnCx) wdivrem(a, b val, signed, rem bool) val {
	name := "__udivti3"
	switch {
	case signed && rem:
		name = "__modti3"
	case signed:
		name = "__divti3"
	case rem:
		name = "__umodti3"
	}
	p := backend.Pair(backend.I64, backend.I64, 16)
	r := fx.callBuiltin(name, []backend.Param{p, p}, []backend.Type{backend.I64, backend.I64}, a.lo, a.hi, b.lo, b.hi)
	return val{r[0], r[1]}
}

// callBuiltin calls a C-ABI runtime routine.
func (fx *fnCx) callBuiltin(name string, params []backend.Param, results []backend.Type, args ...backend.Value) []backend.Value {
	sym := fx.cx.cFunc(name, backend.NewSignature(backend.CCall, params, results, false))
	return fx.fb.Call(sym, args...)
}

// libmCall calls the libm function name64 (f64) or name32 (f32) on args
// of one float type.
func (fx *fnCx) libmCall(name64, name32 string, args ...backend.Value) backend.Value {
	t := args[0].Type()
	name := name64
	if t == backend.F32 {
		name = name32
	}
	params := make([]backend.Param, len(args))
	for i := range params {
		params[i] = backend.Scalar(t)
	}
	return fx.callBuiltin(name, params, []backend.Type{t}, args...)[0]
}

// wfromInt widens an integer value to 128 bits.
func (fx *fnCx) wfromInt(v backend.Value, signed bool) val {
	if v.Type() == backend.Ptr {
		v = fx.fb.PtrToInt(v)
	}
	var lo backend.Value
	if signed {
		lo = fx.fb.Sextend(backend.I64, v)
		return val{lo, fx.fb.Sshr(lo, fx.i64c(63))}
	}
	lo = fx.fb.Uextend(backend.I64, v)
	return val{lo, fx.i64c(0)}
}

// wtoFloat converts a 128-bit integer to f32/f64.
func (fx *fnCx) wtoFloat(a val, signed bool, t backend.Type) backend.Value {
	name := map[bool]map[backend.Type]string{
		true:  {backend.F64: "__floattidf", backend.F32: "__floattisf"},
		false: {backend.F64: "__floatuntidf", backend.F32: "__floatuntisf"},
	}[signed][t]
	return fx.callBuiltin(name, []backend.Param{backend.Pair(backend.I64, backend.I64, 16)}, []backend.Type{t}, a.lo, a.hi)[0]
}

// wfromFloat converts f32/f64 to a 128-bit integer with Rust `as`
// semantics (rustc cast_float_to_int: NaN gives 0, out-of-range values
// saturate) around the compiler-builtins truncating conversion.
func (fx *fnCx) wfromFloat(f backend.Value, signed bool) val {
	fb := fx.fb
	var name string
	switch {
	case signed && f.Type() == backend.F64:
		name = "__fixdfti"
	case signed:
		name = "__fixsfti"
	case f.Type() == backend.F64:
		name = "__fixunsdfti"
	default:
		name = "__fixunssfti"
	}
	r := fx.callBuiltin(name, []backend.Param{backend.Scalar(f.Type())}, []backend.Type{backend.I64, backend.I64}, f)
	v := val{r[0], r[1]}
	x := f
	if x.Type() == backend.F32 {
		x = fb.Fpromote(x)
	}
	var lo, hi float64
	var minV, maxV val
	if signed {
		lo, hi = -math.Ldexp(1, 127), math.Ldexp(1, 127)
		minV, maxV = fx.wconst(0, 1<<63), fx.wconst(^uint64(0), ^uint64(0)>>1)
	} else {
		lo, hi = 0, math.Ldexp(1, 128)
		minV, maxV = fx.wconst(0, 0), fx.wconst(^uint64(0), ^uint64(0))
	}
	tooSmall := fb.Fcmp(backend.FloatLt, x, fb.Fconst64(lo))
	v = fx.wsel(tooSmall, minV, v)
	v = fx.wsel(fb.Fcmp(backend.FloatGe, x, fb.Fconst64(hi)), maxV, v)
	v = fx.wsel(fb.Fcmp(backend.FloatUno, x, x), fx.wconst(0, 0), v)
	return v
}

// wctlz counts leading zeros (128 for zero) as an I64.
func (fx *fnCx) wctlz(a val) backend.Value {
	fb := fx.fb
	hiZero := fb.Icmp(backend.IntEq, a.hi, fx.i64c(0))
	return fb.Select(hiZero, fb.Iadd(fx.i64c(64), fb.Clz(a.lo)), fb.Clz(a.hi))
}

// wcttz counts trailing zeros (128 for zero) as an I64.
func (fx *fnCx) wcttz(a val) backend.Value {
	fb := fx.fb
	loZero := fb.Icmp(backend.IntEq, a.lo, fx.i64c(0))
	return fb.Select(loZero, fb.Iadd(fx.i64c(64), fb.Ctz(a.hi)), fb.Ctz(a.lo))
}

// wctpop counts set bits as an I64.
func (fx *fnCx) wctpop(a val) backend.Value {
	return fx.fb.Iadd(fx.fb.Popcnt(a.lo), fx.fb.Popcnt(a.hi))
}

func (fx *fnCx) wbswap(a val) val  { return val{fx.fb.Bswap(a.hi), fx.fb.Bswap(a.lo)} }
func (fx *fnCx) wbitrev(a val) val { return val{fx.fb.Bitrev(a.hi), fx.fb.Bitrev(a.lo)} }

// wrotl rotates left by n (modulo 128).
func (fx *fnCx) wrotl(a val, n val) val {
	s := fx.shiftAmount(n)
	neg := fx.fb.Band(fx.fb.Ineg(s), fx.i64c(127))
	return fx.wor(fx.wshl(a, single(s)), fx.wshr(a, single(neg), false))
}

// wrotr rotates right by n (modulo 128).
func (fx *fnCx) wrotr(a val, n val) val {
	s := fx.shiftAmount(n)
	neg := fx.fb.Band(fx.fb.Ineg(s), fx.i64c(127))
	return fx.wor(fx.wshr(a, single(s), false), fx.wshl(a, single(neg)))
}
