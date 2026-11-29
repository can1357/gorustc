package consteval

import (
	"math/big"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Software IEEE 754 binary floating point for the widths Go has no type
// for (f16 = binary16, f128 = binary128), as rustc_apfloat provides them
// to the interpreter. Values are decoded exactly to m·2^e, every operation
// is computed exactly with big integers, and the result is rounded once to
// nearest-even with gradual underflow and overflow to infinity. NaN results
// are the canonical quiet NaN (rustc's const-eval generate_nan). These
// paths are rare; correctness is what matters.

// floatFmt describes an IEEE binary format.
type floatFmt struct {
	prec  int // significand bits, including the implicit bit
	ebits int // exponent bits
}

func fmtOf(fty ty.FloatTy) floatFmt {
	return [...]floatFmt{{11, 5}, {24, 8}, {53, 11}, {113, 15}}[fty]
}

func (f floatFmt) bias() int { return 1<<(f.ebits-1) - 1 }
func (f floatFmt) emin() int { return 1 - f.bias() }
func (f floatFmt) emax() int { return f.bias() }

// isSoftFloat reports the widths computed in software.
func isSoftFloat(fty ty.FloatTy) bool { return fty == ty.F16 || fty == ty.F128 }

type sfKind uint8

const (
	sfZero sfKind = iota
	sfFinite
	sfInf
	sfNaN
)

// softFloat is an exactly decoded float: ±m·2^e for sfFinite (m > 0).
type softFloat struct {
	kind sfKind
	neg  bool
	m    *big.Int
	e    int
}

// decodeFloat decodes the raw bits of an fty value.
func decodeFloat(fty ty.FloatTy, s ty.ScalarInt) softFloat {
	f := fmtOf(fty)
	bits := s.Data()
	width := uint(floatSize(fty)) * 8
	fracBits := uint(f.prec - 1)
	one := base.U128From64(1)
	frac := bits.And(one.Shl(fracBits).Sub(one))
	exp := int(bits.Shr(fracBits).And(one.Shl(uint(f.ebits)).Sub(one)).Lo)
	x := softFloat{neg: !bits.Shr(width - 1).And(one).IsZero()}
	switch {
	case exp == 1<<f.ebits-1:
		x.kind = sfInf
		if !frac.IsZero() {
			x.kind = sfNaN
		}
	case exp == 0 && frac.IsZero():
		x.kind = sfZero
	case exp == 0:
		x.kind, x.m, x.e = sfFinite, frac.Big(), f.emin()-int(fracBits)
	default:
		x.kind, x.m, x.e = sfFinite, frac.Or(one.Shl(fracBits)).Big(), exp-f.bias()-int(fracBits)
	}
	return x
}

// encodeBits assembles sign, biased exponent and fraction.
func encodeBits(fty ty.FloatTy, neg bool, bexp int, frac *big.Int) ty.ScalarInt {
	f := fmtOf(fty)
	v := new(big.Int).Lsh(big.NewInt(int64(bexp)), uint(f.prec-1))
	v.Or(v, frac)
	if neg {
		v.SetBit(v, int(floatSize(fty))*8-1, 1)
	}
	return ty.NewScalarInt(base.U128FromBig(v), floatSize(fty))
}

func softZero(fty ty.FloatTy, neg bool) ty.ScalarInt { return encodeBits(fty, neg, 0, new(big.Int)) }

func softInf(fty ty.FloatTy, neg bool) ty.ScalarInt {
	return encodeBits(fty, neg, 1<<fmtOf(fty).ebits-1, new(big.Int))
}

// canonicalNaN returns the positive quiet NaN of fty.
func canonicalNaN(fty ty.FloatTy) ty.ScalarInt {
	f := fmtOf(fty)
	return encodeBits(fty, false, 1<<f.ebits-1, new(big.Int).Lsh(big.NewInt(1), uint(f.prec-2)))
}

// roundRat rounds ±num/den (num, den > 0) to fty, to nearest-even.
func roundRat(fty ty.FloatTy, neg bool, num, den *big.Int) ty.ScalarInt {
	f := fmtOf(fty)
	fracBits := f.prec - 1
	// k = floor(log2(num/den)).
	k := num.BitLen() - den.BitLen()
	if !ratGEPow2(num, den, k) {
		k--
	}
	e := max(k, f.emin())
	q := e - fracBits // the result is n·2^q
	a, b := new(big.Int).Set(num), new(big.Int).Set(den)
	if q >= 0 {
		b.Lsh(b, uint(q))
	} else {
		a.Lsh(a, uint(-q))
	}
	n, r := new(big.Int).QuoRem(a, b, new(big.Int))
	r.Lsh(r, 1)
	if c := r.Cmp(b); c > 0 || c == 0 && n.Bit(0) == 1 {
		n.Add(n, big.NewInt(1))
	}
	if n.BitLen() > f.prec {
		n.Rsh(n, 1)
		e++
	}
	if e > f.emax() {
		return softInf(fty, neg)
	}
	if n.BitLen() < f.prec {
		// Subnormal (or zero): e is emin.
		return encodeBits(fty, neg, 0, n)
	}
	n.SetBit(n, fracBits, 0)
	return encodeBits(fty, neg, e+f.bias(), n)
}

// ratGEPow2 reports num/den >= 2^k.
func ratGEPow2(num, den *big.Int, k int) bool {
	if k >= 0 {
		return num.Cmp(new(big.Int).Lsh(den, uint(k))) >= 0
	}
	return new(big.Int).Lsh(num, uint(-k)).Cmp(den) >= 0
}

// roundDyadic rounds the exact value ±m·2^e (m >= 0) to fty; zeroNeg is
// the sign of an exactly zero result.
func roundDyadic(fty ty.FloatTy, neg bool, m *big.Int, e int, zeroNeg bool) ty.ScalarInt {
	if m.Sign() == 0 {
		return softZero(fty, zeroNeg)
	}
	if e >= 0 {
		return roundRat(fty, neg, new(big.Int).Lsh(m, uint(e)), big.NewInt(1))
	}
	return roundRat(fty, neg, m, new(big.Int).Lsh(big.NewInt(1), uint(-e)))
}

// signedAligned returns x and y as signed integers scaled to the common
// exponent min(x.e, y.e) (zeros contribute 0).
func signedAligned(x, y softFloat) (*big.Int, *big.Int, int) {
	e := 0
	switch {
	case x.kind == sfFinite && y.kind == sfFinite:
		e = min(x.e, y.e)
	case x.kind == sfFinite:
		e = x.e
	case y.kind == sfFinite:
		e = y.e
	}
	conv := func(v softFloat) *big.Int {
		if v.kind != sfFinite {
			return new(big.Int)
		}
		r := new(big.Int).Lsh(v.m, uint(v.e-e))
		if v.neg {
			r.Neg(r)
		}
		return r
	}
	return conv(x), conv(y), e
}

// softAdd computes x + y rounded to fty.
func softAdd(fty ty.FloatTy, x, y softFloat) ty.ScalarInt {
	switch {
	case x.kind == sfNaN || y.kind == sfNaN:
		return canonicalNaN(fty)
	case x.kind == sfInf && y.kind == sfInf:
		if x.neg != y.neg {
			return canonicalNaN(fty)
		}
		return softInf(fty, x.neg)
	case x.kind == sfInf:
		return softInf(fty, x.neg)
	case y.kind == sfInf:
		return softInf(fty, y.neg)
	}
	a, b, e := signedAligned(x, y)
	s := a.Add(a, b)
	zeroNeg := x.kind == sfZero && y.kind == sfZero && x.neg && y.neg
	return roundDyadic(fty, s.Sign() < 0, s.Abs(s), e, zeroNeg)
}

// softMul computes x · y rounded to fty.
func softMul(fty ty.FloatTy, x, y softFloat) ty.ScalarInt {
	neg := x.neg != y.neg
	switch {
	case x.kind == sfNaN || y.kind == sfNaN:
		return canonicalNaN(fty)
	case x.kind == sfInf || y.kind == sfInf:
		if x.kind == sfZero || y.kind == sfZero {
			return canonicalNaN(fty)
		}
		return softInf(fty, neg)
	case x.kind == sfZero || y.kind == sfZero:
		return softZero(fty, neg)
	}
	return roundDyadic(fty, neg, new(big.Int).Mul(x.m, y.m), x.e+y.e, neg)
}

// softDiv computes x / y rounded to fty.
func softDiv(fty ty.FloatTy, x, y softFloat) ty.ScalarInt {
	neg := x.neg != y.neg
	switch {
	case x.kind == sfNaN || y.kind == sfNaN:
		return canonicalNaN(fty)
	case x.kind == sfInf && y.kind == sfInf, x.kind == sfZero && y.kind == sfZero:
		return canonicalNaN(fty)
	case x.kind == sfInf || y.kind == sfZero:
		return softInf(fty, neg)
	case x.kind == sfZero || y.kind == sfInf:
		return softZero(fty, neg)
	}
	num, den := new(big.Int).Set(x.m), new(big.Int).Set(y.m)
	if d := x.e - y.e; d >= 0 {
		num.Lsh(num, uint(d))
	} else {
		den.Lsh(den, uint(-d))
	}
	return roundRat(fty, neg, num, den)
}

// softRem computes fmod(x, y): x - trunc(x/y)·y, exact, with x's sign.
func softRem(fty ty.FloatTy, x, y softFloat, xbits ty.ScalarInt) ty.ScalarInt {
	switch {
	case x.kind == sfNaN || y.kind == sfNaN, x.kind == sfInf, y.kind == sfZero:
		return canonicalNaN(fty)
	case y.kind == sfInf, x.kind == sfZero:
		return xbits
	}
	e := min(x.e, y.e)
	a := new(big.Int).Lsh(x.m, uint(x.e-e))
	b := new(big.Int).Lsh(y.m, uint(y.e-e))
	return roundDyadic(fty, x.neg, a.Rem(a, b), e, x.neg)
}

// softCompare orders x and y; unordered if either is NaN.
func softCompare(x, y softFloat) (c int, unordered bool) {
	if x.kind == sfNaN || y.kind == sfNaN {
		return 0, true
	}
	if x.kind == sfInf || y.kind == sfInf {
		rank := func(v softFloat) int {
			if v.kind != sfInf {
				return 0
			}
			if v.neg {
				return -1
			}
			return 1
		}
		a, b := rank(x), rank(y)
		switch {
		case a < b:
			return -1, false
		case a > b:
			return 1, false
		}
		return 0, false
	}
	a, b, _ := signedAligned(x, y)
	return a.Cmp(b), false
}

// softFMA computes x·y + z with a single rounding.
func softFMA(fty ty.FloatTy, x, y, z softFloat) ty.ScalarInt {
	if x.kind == sfNaN || y.kind == sfNaN || z.kind == sfNaN {
		return canonicalNaN(fty)
	}
	pneg := x.neg != y.neg
	if x.kind == sfInf || y.kind == sfInf {
		if x.kind == sfZero || y.kind == sfZero || z.kind == sfInf && z.neg != pneg {
			return canonicalNaN(fty)
		}
		return softInf(fty, pneg)
	}
	if z.kind == sfInf {
		return softInf(fty, z.neg)
	}
	p := softFloat{kind: sfZero, neg: pneg}
	if x.kind == sfFinite && y.kind == sfFinite {
		p = softFloat{kind: sfFinite, neg: pneg, m: new(big.Int).Mul(x.m, y.m), e: x.e + y.e}
	}
	a, b, e := signedAligned(p, z)
	s := a.Add(a, b)
	zeroNeg := p.kind == sfZero && z.kind == sfZero && p.neg && z.neg
	return roundDyadic(fty, s.Sign() < 0, s.Abs(s), e, zeroNeg)
}

// softArith is binaryFloatOp's arithmetic for f16/f128.
func softArith(op mir.BinOp, fty ty.FloatTy, l, r ty.ScalarInt) ty.ScalarInt {
	x, y := decodeFloat(fty, l), decodeFloat(fty, r)
	switch op {
	case mir.BinAdd:
		return softAdd(fty, x, y)
	case mir.BinSub:
		y.neg = !y.neg
		return softAdd(fty, x, y)
	case mir.BinMul:
		return softMul(fty, x, y)
	case mir.BinDiv:
		return softDiv(fty, x, y)
	case mir.BinRem:
		return softRem(fty, x, y, l)
	}
	base.Bugf("consteval: invalid float op %s", op.Name())
	return ty.ScalarInt{}
}

// softFromInt converts the integer bi to fty, rounding to nearest-even.
func softFromInt(fty ty.FloatTy, bi *big.Int) ty.ScalarInt {
	if bi.Sign() == 0 {
		return softZero(fty, false)
	}
	return roundRat(fty, bi.Sign() < 0, new(big.Int).Abs(bi), big.NewInt(1))
}

// softConvert converts an src value to dst, rounding to nearest-even.
func softConvert(v ty.ScalarInt, src, dst ty.FloatTy) ty.ScalarInt {
	x := decodeFloat(src, v)
	switch x.kind {
	case sfNaN:
		return canonicalNaN(dst)
	case sfInf:
		return softInf(dst, x.neg)
	case sfZero:
		return softZero(dst, x.neg)
	}
	return roundDyadic(dst, x.neg, x.m, x.e, x.neg)
}

// floatTrunc returns the decoded class of v and, for finite values, its
// value truncated toward zero.
func floatTrunc(fty ty.FloatTy, v ty.ScalarInt) (softFloat, *big.Int) {
	x := decodeFloat(fty, v)
	r := new(big.Int)
	if x.kind == sfFinite {
		if x.e >= 0 {
			r.Lsh(x.m, uint(x.e))
		} else {
			r.Rsh(x.m, uint(-x.e))
		}
		if x.neg {
			r.Neg(r)
		}
	}
	return x, r
}

// softRoundIntegral is floor/ceil/trunc/round/round_ties_even on f16/f128.
func softRoundIntegral(name string, fty ty.FloatTy, v ty.ScalarInt) ty.ScalarInt {
	x := decodeFloat(fty, v)
	switch {
	case x.kind == sfNaN:
		return canonicalNaN(fty)
	case x.kind != sfFinite, x.e >= 0:
		return v
	}
	shift := uint(-x.e)
	ip := new(big.Int).Rsh(x.m, shift)
	frac := new(big.Int).Sub(x.m, new(big.Int).Lsh(ip, shift))
	half := new(big.Int).Lsh(big.NewInt(1), shift-1)
	up := false
	switch name {
	case "floor":
		up = x.neg && frac.Sign() != 0
	case "ceil":
		up = !x.neg && frac.Sign() != 0
	case "round":
		up = frac.Cmp(half) >= 0
	case "round_ties_even":
		c := frac.Cmp(half)
		up = c > 0 || c == 0 && ip.Bit(0) == 1
	}
	if up {
		ip.Add(ip, big.NewInt(1))
	}
	return roundDyadic(fty, x.neg, ip, 0, x.neg)
}

// isNaNBits reports a NaN of fty.
func isNaNBits(fty ty.FloatTy, s ty.ScalarInt) bool {
	return decodeFloat(fty, s).kind == sfNaN
}

// floatCompare orders two fty values; unordered if either is NaN.
func floatCompare(fty ty.FloatTy, l, r ty.ScalarInt) (int, bool) {
	if !isSoftFloat(fty) {
		a, b := floatAsF64(fty, l), floatAsF64(fty, r)
		switch {
		case a != a || b != b:
			return 0, true
		case a < b:
			return -1, false
		case a > b:
			return 1, false
		}
		return 0, false
	}
	return softCompare(decodeFloat(fty, l), decodeFloat(fty, r))
}
