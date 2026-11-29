package thirbuild

import (
	"math"
	"math/big"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Literal constants: rustc_mir_build/src/thir/constant.rs (lit_to_const)
// and parse_float_into_scalar of builder/mod.rs.

// LitToConst converts a literal (negated if neg) to a value tree and its
// type, given the expected type (nil if unknown); ok is false when the
// literal cannot be a type-system constant of that type (rustc
// lit_to_const). derefPatterns enables the `[u8]`/`[u8; N]` byte-string
// forms of feature(deref_patterns). The C-string form needs the CStr lang
// item and is reported as not ok without it.
func LitToConst(tcx *middle.Ctxt, lit *hir.Lit, expected *ty.Ty, neg, derefPatterns bool) (ty.ValTree, *ty.Ty, bool) {
	if expected != nil && expected.Kind() == ty.Error {
		return ty.ValTree{}, nil, false
	}
	trunc := func(n base.Uint128, width ty.UintTy) ty.ScalarInt {
		return ty.NewScalarInt(n, uint8(width.BitWidth()/8))
	}
	switch lit.Kind {
	case hir.LitStr:
		return RawBytesValTree([]byte(lit.Str)), ty.Types.StaticStr, true
	case hir.LitByteStr:
		bytes := []byte(lit.Str)
		if expected != nil {
			switch expected.Kind() {
			case ty.Ref:
				inner := expected.Elem()
				if (inner.Kind() == ty.Slice || inner.Kind() == ty.Array) && inner.Elem() == ty.Types.U8 {
					vt := expected
					if inner.Kind() != ty.Slice {
						vt = ty.NewRef(ty.NewArrayUsize(ty.Types.U8, uint64(len(bytes))), expected.Mutbl())
					}
					return RawBytesValTree(bytes), vt, true
				}
			case ty.Slice, ty.Array:
				if derefPatterns && expected.Elem() == ty.Types.U8 {
					vt := expected
					if expected.Kind() != ty.Slice {
						vt = ty.NewArrayUsize(ty.Types.U8, uint64(len(bytes)))
					}
					return RawBytesValTree(bytes), vt, true
				}
			}
		}
		return RawBytesValTree(bytes), ty.NewArrayUsize(ty.Types.U8, uint64(len(bytes))), true
	case hir.LitByte:
		return ty.LeafValTree(ty.NewScalarInt(base.U128From64(uint64(lit.Byte)), 1)), ty.Types.U8, true
	case hir.LitCStr:
		cstr, ok := tcx.LangItem(middle.LangItemCStr)
		if !ok {
			return ty.ValTree{}, nil, false
		}
		// CStr is a newtype around a byte slice.
		cstrTy := tcx.TypeOf(cstr)
		bytes := RawBytesValTree([]byte(lit.Str))
		vt := ty.BranchValTree(ty.NewValueConst(cstrTy, bytes))
		return vt, ty.NewImmRef(cstrTy), true
	case hir.LitInt:
		n := lit.Int
		switch lit.IntType.Kind {
		case hir.LitIntUnsigned:
			if neg {
				return ty.ValTree{}, nil, false
			}
			u := ty.UintTy(lit.IntType.Uint)
			return ty.LeafValTree(trunc(n, u)), ty.NewUint(u), true
		case hir.LitIntSigned:
			i := ty.IntTy(lit.IntType.Int)
			if neg {
				n = n.Neg()
			}
			return ty.LeafValTree(trunc(n, i.ToUnsigned())), ty.NewInt(i), true
		}
		if expected == nil {
			return ty.ValTree{}, nil, false
		}
		switch expected.Kind() {
		case ty.Uint:
			if neg {
				return ty.ValTree{}, nil, false
			}
			return ty.LeafValTree(trunc(n, expected.UintTy())), expected, true
		case ty.Int:
			// Unsigned negation has the bitwise effect of signed negation.
			if neg {
				n = n.Neg()
			}
			return ty.LeafValTree(trunc(n, expected.IntTy().ToUnsigned())), expected, true
		}
		return ty.ValTree{}, nil, false
	case hir.LitBool:
		return ty.LeafValTree(ty.ScalarIntFromBool(lit.Bool)), ty.Types.Bool, true
	case hir.LitFloat:
		var fty ty.FloatTy
		switch {
		case lit.FloatType.Suffixed:
			fty = ty.FloatTy(lit.FloatType.Ty)
		case expected != nil && expected.Kind() == ty.Float:
			fty = expected.FloatTy()
		default:
			return ty.ValTree{}, nil, false
		}
		bits, ok := ParseFloatIntoScalar(lit.Str, fty, neg)
		if !ok {
			return ty.ValTree{}, nil, false
		}
		return ty.LeafValTree(bits), ty.NewFloat(fty), true
	case hir.LitChar:
		return ty.LeafValTree(ty.ScalarIntFromChar(lit.Char)), ty.Types.Char, true
	}
	return ty.ValTree{}, nil, false
}

// RawBytesValTree is rustc ValTree::from_raw_bytes: a branch of u8 leaves.
func RawBytesValTree(b []byte) ty.ValTree {
	cs := make([]*ty.Const, len(b))
	for i, x := range b {
		cs[i] = ty.NewValueConst(ty.Types.U8, ty.LeafValTree(ty.NewScalarInt(base.U128From64(uint64(x)), 1)))
	}
	return ty.BranchValTree(cs...)
}

// ParseFloatIntoScalar parses the text of a float literal (without
// suffix; underscores allowed) as a value of type fty, negated if neg,
// rounding to nearest-even exactly as rustc's apfloat (rustc
// parse_float_into_scalar).
func ParseFloatIntoScalar(text string, fty ty.FloatTy, neg bool) (ty.ScalarInt, bool) {
	text = strings.ReplaceAll(text, "_", "")
	switch fty {
	case ty.F32:
		f, err := strconv.ParseFloat(text, 32)
		if err != nil && !isRangeErr(err) {
			return ty.ScalarInt{}, false
		}
		if neg {
			f = -f
		}
		return ty.NewScalarInt(base.U128From64(uint64(math.Float32bits(float32(f)))), 4), true
	case ty.F64:
		f, err := strconv.ParseFloat(text, 64)
		if err != nil && !isRangeErr(err) {
			return ty.ScalarInt{}, false
		}
		if neg {
			f = -f
		}
		return ty.NewScalarInt(base.U128From64(math.Float64bits(f)), 8), true
	}
	r, ok := new(big.Rat).SetString(text)
	if !ok {
		return ty.ScalarInt{}, false
	}
	exp, mant := uint(5), uint(10)
	size := uint8(2)
	if fty == ty.F128 {
		exp, mant, size = 15, 112, 16
	}
	bits := roundRatToIEEE(r, exp, mant)
	if neg {
		bits = bits.Or(base.U128From64(1).Shl(exp + mant))
	}
	return ty.NewScalarInt(bits, size), true
}

func isRangeErr(err error) bool {
	ne, ok := err.(*strconv.NumError)
	return ok && ne.Err == strconv.ErrRange
}

// roundRatToIEEE rounds the non-negative rational r to the nearest IEEE-754
// binary value with expBits exponent and mantBits fraction bits (ties to
// even), returning its bit pattern (infinity on overflow).
func roundRatToIEEE(r *big.Rat, expBits, mantBits uint) base.Uint128 {
	if r.Sign() == 0 {
		return base.Uint128{}
	}
	bias := int(1)<<(expBits-1) - 1
	emin := 1 - bias
	maxExp := bias
	num, den := new(big.Int).Set(r.Num()), new(big.Int).Set(r.Denom())
	// e = floor(log2(r)).
	e := num.BitLen() - den.BitLen()
	if new(big.Int).Lsh(den, uint(max(e, 0))).Cmp(new(big.Int).Lsh(num, uint(max(-e, 0)))) > 0 {
		e--
	}
	if e < emin {
		e = emin // subnormal: fixed scale
	}
	// m = r * 2^(mantBits - e), rounded to nearest even.
	shift := int(mantBits) - e
	n, d := num, den
	if shift >= 0 {
		n = new(big.Int).Lsh(num, uint(shift))
	} else {
		d = new(big.Int).Lsh(den, uint(-shift))
	}
	q, rem := new(big.Int).QuoRem(n, d, new(big.Int))
	twice := new(big.Int).Lsh(rem, 1)
	if c := twice.Cmp(d); c > 0 || c == 0 && q.Bit(0) == 1 {
		q.Add(q, big.NewInt(1))
	}
	if q.BitLen() > int(mantBits)+1 {
		// Rounding carried into a new binade.
		q.Rsh(q, 1)
		e++
	}
	if e > maxExp {
		return lowMask(expBits).Shl(mantBits)
	}
	var biased int
	if q.BitLen() <= int(mantBits) {
		biased = 0 // subnormal
	} else {
		biased = e + bias
		q.SetBit(q, int(mantBits), 0)
	}
	return base.U128FromBig(q).Or(base.U128From64(uint64(biased)).Shl(mantBits))
}

func lowMask(n uint) base.Uint128 {
	return base.U128From64(1).Shl(n).Sub(base.U128From64(1))
}
