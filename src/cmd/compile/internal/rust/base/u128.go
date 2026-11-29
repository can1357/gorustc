package base

import (
	"math/big"
	"math/bits"
)

// Uint128 is a 128-bit bit pattern. It represents every Rust integer value
// (signed values are stored sign-extended to 128 bits), literal values,
// discriminants and scalar constants.
type Uint128 struct {
	Hi, Lo uint64
}

// U128From64 zero-extends v.
func U128From64(v uint64) Uint128 { return Uint128{Lo: v} }

// U128FromI64 sign-extends v.
func U128FromI64(v int64) Uint128 {
	if v < 0 {
		return Uint128{Hi: ^uint64(0), Lo: uint64(v)}
	}
	return Uint128{Lo: uint64(v)}
}

// IsZero reports whether u == 0.
func (u Uint128) IsZero() bool { return u.Hi == 0 && u.Lo == 0 }

// FitsU64 reports whether u is representable as a uint64.
func (u Uint128) FitsU64() bool { return u.Hi == 0 }

// Add returns u+v modulo 2^128.
func (u Uint128) Add(v Uint128) Uint128 {
	lo, c := bits.Add64(u.Lo, v.Lo, 0)
	hi, _ := bits.Add64(u.Hi, v.Hi, c)
	return Uint128{hi, lo}
}

// Sub returns u-v modulo 2^128.
func (u Uint128) Sub(v Uint128) Uint128 {
	lo, b := bits.Sub64(u.Lo, v.Lo, 0)
	hi, _ := bits.Sub64(u.Hi, v.Hi, b)
	return Uint128{hi, lo}
}

// Neg returns -u modulo 2^128.
func (u Uint128) Neg() Uint128 { return Uint128{}.Sub(u) }

// Mul returns u*v modulo 2^128.
func (u Uint128) Mul(v Uint128) Uint128 {
	hi, lo := bits.Mul64(u.Lo, v.Lo)
	hi += u.Hi*v.Lo + u.Lo*v.Hi
	return Uint128{hi, lo}
}

// And, Or, Xor and Not are the bitwise operations.
func (u Uint128) And(v Uint128) Uint128 { return Uint128{u.Hi & v.Hi, u.Lo & v.Lo} }
func (u Uint128) Or(v Uint128) Uint128  { return Uint128{u.Hi | v.Hi, u.Lo | v.Lo} }
func (u Uint128) Xor(v Uint128) Uint128 { return Uint128{u.Hi ^ v.Hi, u.Lo ^ v.Lo} }
func (u Uint128) Not() Uint128          { return Uint128{^u.Hi, ^u.Lo} }

// Shl returns u<<n for n in [0,128); larger n yields 0.
func (u Uint128) Shl(n uint) Uint128 {
	switch {
	case n == 0:
		return u
	case n < 64:
		return Uint128{u.Hi<<n | u.Lo>>(64-n), u.Lo << n}
	case n < 128:
		return Uint128{u.Lo << (n - 64), 0}
	}
	return Uint128{}
}

// Shr returns the logical shift u>>n for n in [0,128); larger n yields 0.
func (u Uint128) Shr(n uint) Uint128 {
	switch {
	case n == 0:
		return u
	case n < 64:
		return Uint128{u.Hi >> n, u.Lo>>n | u.Hi<<(64-n)}
	case n < 128:
		return Uint128{0, u.Hi >> (n - 64)}
	}
	return Uint128{}
}

// Sar returns the arithmetic shift of u (as an i128) by n.
func (u Uint128) Sar(n uint) Uint128 {
	if int64(u.Hi) >= 0 {
		return u.Shr(n)
	}
	if n >= 128 {
		return Uint128{^uint64(0), ^uint64(0)}
	}
	return u.Not().Shr(n).Not()
}

// Cmp compares u and v as unsigned integers, returning -1, 0 or +1.
func (u Uint128) Cmp(v Uint128) int {
	switch {
	case u.Hi != v.Hi:
		if u.Hi < v.Hi {
			return -1
		}
		return 1
	case u.Lo != v.Lo:
		if u.Lo < v.Lo {
			return -1
		}
		return 1
	}
	return 0
}

// CmpSigned compares u and v as i128 values.
func (u Uint128) CmpSigned(v Uint128) int {
	if (int64(u.Hi) < 0) != (int64(v.Hi) < 0) {
		if int64(u.Hi) < 0 {
			return -1
		}
		return 1
	}
	return u.Cmp(v)
}

// Truncate keeps the low `bits` bits of u (bits in [0,128]).
func (u Uint128) Truncate(bits uint) Uint128 {
	if bits >= 128 {
		return u
	}
	return u.Shl(128 - bits).Shr(128 - bits)
}

// SignExtend interprets the low `bits` bits of u as a signed integer and
// sign-extends it to 128 bits.
func (u Uint128) SignExtend(bits uint) Uint128 {
	if bits == 0 || bits >= 128 {
		return u
	}
	return u.Shl(128 - bits).Sar(128 - bits)
}

// Big returns u as an unsigned big integer.
func (u Uint128) Big() *big.Int {
	b := new(big.Int).SetUint64(u.Hi)
	b.Lsh(b, 64)
	return b.Or(b, new(big.Int).SetUint64(u.Lo))
}

// BigSigned returns u interpreted as an i128.
func (u Uint128) BigSigned() *big.Int {
	if int64(u.Hi) >= 0 {
		return u.Big()
	}
	return new(big.Int).Neg(u.Neg().Big())
}

// U128FromBig returns b modulo 2^128 (two's complement for negative b).
func U128FromBig(b *big.Int) Uint128 {
	neg := b.Sign() < 0
	m := new(big.Int).Abs(b)
	lo := new(big.Int).And(m, new(big.Int).SetUint64(^uint64(0))).Uint64()
	hi := new(big.Int).Rsh(m, 64)
	hi.And(hi, new(big.Int).SetUint64(^uint64(0)))
	u := Uint128{hi.Uint64(), lo}
	if neg {
		return u.Neg()
	}
	return u
}

// DivMod returns the unsigned quotient and remainder u/v, u%v. It panics if
// v is zero.
func (u Uint128) DivMod(v Uint128) (q, r Uint128) {
	if v.IsZero() {
		panic("base.Uint128: division by zero")
	}
	if u.Hi == 0 && v.Hi == 0 {
		return Uint128{Lo: u.Lo / v.Lo}, Uint128{Lo: u.Lo % v.Lo}
	}
	bq, br := new(big.Int).QuoRem(u.Big(), v.Big(), new(big.Int))
	return U128FromBig(bq), U128FromBig(br)
}

// DivModSigned returns the truncating signed quotient and remainder of u and
// v interpreted as i128, wrapping on MIN / -1. It panics if v is zero.
func (u Uint128) DivModSigned(v Uint128) (q, r Uint128) {
	if v.IsZero() {
		panic("base.Uint128: division by zero")
	}
	bq, br := new(big.Int).QuoRem(u.BigSigned(), v.BigSigned(), new(big.Int))
	return U128FromBig(bq), U128FromBig(br)
}

// String formats u as an unsigned decimal number.
func (u Uint128) String() string {
	if u.Hi == 0 {
		return new(big.Int).SetUint64(u.Lo).String()
	}
	return u.Big().String()
}
