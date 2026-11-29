package mir

import (
	"math/big"
	"strings"

	"cmd/compile/internal/rust/ty"
)

// floatSemantics returns the significand precision (including the implicit
// bit) and exponent width of an IEEE float type.
func floatSemantics(ft ty.FloatTy) (precision, expBits uint) {
	switch ft {
	case ty.F16:
		return 11, 5
	case ty.F32:
		return 24, 8
	case ty.F64:
		return 53, 11
	}
	return 113, 15
}

// FormatFloat formats the IEEE value with raw bits (of type ft) as
// rustc_apfloat's Display does with default width and precision (a port of
// LLVM's IEEEFloat::toString with FormatPrecision 0, FormatMaxPadding 3,
// TruncateZero): enough significant digits to round-trip
// (`2 + precision*59/196`), round-half-up on decimal digits, scientific
// notation `d.dddE+x` when the plain form would need more than 3 padding
// zeros or more digits than that precision. Infinities print as `inf` and
// `-inf`, NaNs as `NaN`. This is how MIR prints float constants
// (`300.899994f32`, `1.0E+16f64`).
func FormatFloat(bits uint64, bitsHi uint64, ft ty.FloatTy) string {
	precision, expBits := floatSemantics(ft)
	width := precision + expBits // total bits: implicit bit replaced by the sign
	raw := new(big.Int).Lsh(new(big.Int).SetUint64(bitsHi), 64)
	raw.Or(raw, new(big.Int).SetUint64(bits))
	mantBits := precision - 1
	mant := new(big.Int).And(raw, new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), mantBits), big.NewInt(1)))
	biased := new(big.Int).Rsh(raw, mantBits)
	biased.And(biased, big.NewInt(int64(1)<<expBits-1))
	neg := raw.Bit(int(width)-1) == 1
	bias := int(1)<<(expBits-1) - 1
	maxExp := int(1)<<expBits - 1

	var sb strings.Builder
	e := int(biased.Int64())
	switch {
	case e == maxExp && mant.Sign() == 0:
		if neg {
			return "-inf"
		}
		return "inf"
	case e == maxExp:
		return "NaN"
	}
	if neg {
		sb.WriteByte('-')
	}
	if e == 0 && mant.Sign() == 0 {
		sb.WriteByte('0')
		return sb.String()
	}
	sig := new(big.Int).Set(mant)
	var exp int
	if e == 0 {
		exp = 1 - bias - int(mantBits)
	} else {
		sig.SetBit(sig, int(mantBits), 1)
		exp = e - bias - int(mantBits)
	}
	formatPrecision := int(2 + precision*59/196)

	// Ignore trailing binary zeros.
	tz := int(sig.TrailingZeroBits())
	exp += tz
	sig.Rsh(sig, uint(tz))

	// Change the exponent from 2^e to 10^e.
	switch {
	case exp > 0:
		sig.Lsh(sig, uint(exp))
		exp = 0
	case exp < 0:
		sig.Mul(sig, new(big.Int).Exp(big.NewInt(5), big.NewInt(int64(-exp)), nil))
	}

	// Drop decimal digits that cannot matter (LLVM's APInt
	// AdjustToPrecision: a truncating division).
	if bitsN, bitsRequired := sig.BitLen(), (formatPrecision*196+58)/59; bitsN > bitsRequired {
		if tens := (bitsN - bitsRequired) * 59 / 196; tens > 0 {
			exp += tens
			sig.Quo(sig, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(tens)), nil))
		}
	}

	// Digits, least significant first, without trailing zeros.
	dec := sig.String()
	buf := make([]byte, 0, len(dec))
	inTrail := true
	for i := len(dec) - 1; i >= 0; i-- {
		if inTrail && dec[i] == '0' {
			exp++
			continue
		}
		inTrail = false
		buf = append(buf, dec[i])
	}

	// Round to formatPrecision digits (round half up).
	if n := len(buf); n > formatPrecision {
		first := n - formatPrecision
		if buf[first-1] < '5' {
			for first < n && buf[first] == '0' {
				first++
			}
			exp += first
			buf = buf[first:]
		} else {
			for i := first; i != n; i++ {
				if buf[i] == '9' {
					first++
				} else {
					buf[i]++
					break
				}
			}
			exp += first
			if first == n {
				buf = []byte{'1'}
			} else {
				buf = buf[first:]
			}
		}
	}

	const maxPadding = 3
	nd := len(buf)
	scientific := false
	if exp >= 0 {
		scientific = exp > maxPadding || nd+exp > formatPrecision
	} else if msd := exp + nd - 1; msd < 0 {
		scientific = -msd > maxPadding
	}
	if scientific {
		exp += nd - 1
		sb.WriteByte(buf[nd-1])
		sb.WriteByte('.')
		if nd == 1 {
			sb.WriteByte('0')
		} else {
			for i := nd - 2; i >= 0; i-- {
				sb.WriteByte(buf[i])
			}
		}
		sb.WriteByte('E')
		if exp >= 0 {
			sb.WriteByte('+')
		} else {
			sb.WriteByte('-')
			exp = -exp
		}
		sb.WriteString(itoa(exp))
		return sb.String()
	}
	if exp >= 0 {
		for i := nd - 1; i >= 0; i-- {
			sb.WriteByte(buf[i])
		}
		sb.WriteString(strings.Repeat("0", exp))
		return sb.String()
	}
	whole := exp + nd
	i := 0
	if whole > 0 {
		for ; i != whole; i++ {
			sb.WriteByte(buf[nd-i-1])
		}
		sb.WriteByte('.')
	} else {
		sb.WriteString("0.")
		sb.WriteString(strings.Repeat("0", -whole))
	}
	for ; i != nd; i++ {
		sb.WriteByte(buf[nd-i-1])
	}
	return sb.String()
}
