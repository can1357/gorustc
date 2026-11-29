package syntax

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"cmd/compile/internal/rust/base"
)

// This file ports the semantic literal part of rustc_ast::ast (LitKind,
// LitIntType, LitFloatType) and rustc_ast::util::literal.

// LitValueKind is the tag of a LitValue (rustc's ast::LitKind).
type LitValueKind uint8

const (
	LvStr     LitValueKind = iota // "foo", r"foo"
	LvByteStr                     // b"foo"
	LvCStr                        // c"foo"
	LvByte                        // b'a'
	LvChar                        // 'a'
	LvInt                         // 1u8
	LvFloat                       // 1.0f64
	LvBool                        // true
)

// LitIntKind is the tag of a LitIntType.
type LitIntKind uint8

const (
	LitIntUnsuffixed LitIntKind = iota
	LitIntSigned
	LitIntUnsigned
)

// LitIntType is the suffix type of an integer literal.
type LitIntType struct {
	Kind LitIntKind
	Int  IntTy  // for LitIntSigned
	Uint UintTy // for LitIntUnsigned
}

// LitFloatType is the suffix type of a float literal.
type LitFloatType struct {
	Suffixed bool
	Ty       FloatTy
}

// LitValue is the value of a literal (rustc's ast::LitKind). Fields per
// kind: Str: Str (unescaped), Style. ByteStr: Bytes, Style. CStr: Bytes
// (with the trailing NUL), Style. Byte: Byte. Char: Char. Int: Int,
// IntTy. Float: Str (the symbol with underscores removed), FloatTy.
// Bool: Bool.
type LitValue struct {
	Kind    LitValueKind
	Str     string
	Bytes   []byte
	Style   StrStyle
	Byte    byte
	Char    rune
	Int     base.Uint128
	IntTy   LitIntType
	FloatTy LitFloatType
	Bool    bool
}

// AsStr returns the string of a string literal value.
func (v *LitValue) AsStr() (string, bool) {
	if v.Kind == LvStr {
		return v.Str, true
	}
	return "", false
}

// IsNumeric reports whether v is an integer or float.
func (v *LitValue) IsNumeric() bool { return v.Kind == LvInt || v.Kind == LvFloat }

// IsUnsuffixed reports whether v is a literal that cannot carry a suffix
// or an unsuffixed number.
func (v *LitValue) IsUnsuffixed() bool { return !v.IsSuffixed() }

// IsSuffixed reports whether v is a suffixed integer or float.
func (v *LitValue) IsSuffixed() bool {
	switch v.Kind {
	case LvInt:
		return v.IntTy.Kind != LitIntUnsuffixed
	case LvFloat:
		return v.FloatTy.Suffixed
	}
	return false
}

// TokenLit converts the value back to a token literal kind with the given
// original symbol and suffix (rustc's `MetaItemLit::as_token_lit`).
func (v *LitValue) TokenLit(symbol, suffix string) Lit {
	l := Lit{Symbol: symbol, Suffix: suffix}
	switch v.Kind {
	case LvBool:
		l.Kind = LitBool
	case LvStr:
		l.Kind, l.N = LitStr, v.Style.N
		if v.Style.Raw {
			l.Kind = LitStrRaw
		}
	case LvByteStr:
		l.Kind, l.N = LitByteStr, v.Style.N
		if v.Style.Raw {
			l.Kind = LitByteStrRaw
		}
	case LvCStr:
		l.Kind, l.N = LitCStr, v.Style.N
		if v.Style.Raw {
			l.Kind = LitCStrRaw
		}
	case LvByte:
		l.Kind = LitByte
	case LvChar:
		l.Kind = LitChar
	case LvInt:
		l.Kind = LitInteger
	case LvFloat:
		l.Kind = LitFloat
	}
	return l
}

// String renders the value as rustc's `Display for LitKind`.
func (v *LitValue) String() string {
	switch v.Kind {
	case LvByte:
		return "b'" + escapeASCIIByte(v.Byte) + "'"
	case LvChar:
		return "'" + EscapeCharSymbol(v.Char) + "'"
	case LvStr:
		if v.Style.Raw {
			d := strings.Repeat("#", int(v.Style.N))
			return "r" + d + `"` + v.Str + `"` + d
		}
		return `"` + EscapeStringSymbol(v.Str) + `"`
	case LvByteStr, LvCStr:
		p := "b"
		if v.Kind == LvCStr {
			p = "c"
		}
		b := v.Bytes
		if v.Kind == LvCStr {
			b = b[:len(b)-1]
		}
		if v.Style.Raw {
			d := strings.Repeat("#", int(v.Style.N))
			return p + "r" + d + `"` + string(b) + `"` + d
		}
		return p + `"` + EscapeByteStrSymbol(b) + `"`
	case LvInt:
		s := v.Int.String()
		switch v.IntTy.Kind {
		case LitIntSigned:
			s += v.IntTy.Int.Name()
		case LitIntUnsigned:
			s += v.IntTy.Uint.Name()
		}
		return s
	case LvFloat:
		if v.FloatTy.Suffixed {
			return v.Str + v.FloatTy.Ty.Name()
		}
		return v.Str
	}
	if v.Bool {
		return "true"
	}
	return "false"
}

// LitErrorKind classifies a LitError.
type LitErrorKind uint8

const (
	LitErrInvalidSuffix LitErrorKind = iota
	LitErrInvalidIntSuffix
	LitErrInvalidFloatSuffix
	LitErrNonDecimalFloat
	LitErrIntTooLarge
)

// LitError is an error converting a token literal into a value.
type LitError struct {
	Kind   LitErrorKind
	Suffix string // for the suffix errors
	Base   int    // for NonDecimalFloat and IntTooLarge
	Lit    Lit
}

func (e *LitError) Error() string {
	switch e.Kind {
	case LitErrInvalidSuffix:
		return fmt.Sprintf("suffixes on %s literals are invalid", e.Lit.Kind.Descr())
	case LitErrInvalidIntSuffix:
		return fmt.Sprintf("invalid suffix `%s` for number literal", e.Suffix)
	case LitErrInvalidFloatSuffix:
		return fmt.Sprintf("invalid suffix `%s` for float literal", e.Suffix)
	case LitErrNonDecimalFloat:
		return fmt.Sprintf("%s float literal is not supported", baseName(e.Base))
	}
	return "integer literal is too large"
}

func baseName(b int) string {
	switch b {
	case 16:
		return "hexadecimal"
	case 8:
		return "octal"
	case 2:
		return "binary"
	}
	return "decimal"
}

// LitValueFromToken converts a token literal into its value (rustc's
// `LitKind::from_token_lit`). Char, byte and string bodies must be valid,
// as the lexer guarantees; an invalid body is an internal error.
func LitValueFromToken(l Lit) (LitValue, error) {
	if l.Suffix != "" && !l.Kind.MayHaveSuffix() {
		return LitValue{}, &LitError{Kind: LitErrInvalidSuffix, Suffix: l.Suffix, Lit: l}
	}
	switch l.Kind {
	case LitBool:
		if !IsBoolLitName(l.Symbol) {
			base.Bugf("bool literal %q", l.Symbol)
		}
		return LitValue{Kind: LvBool, Bool: l.Symbol == KwTrue}, nil
	case LitByte:
		b, err := UnescapeByte(l.Symbol)
		if err != EscNone {
			base.Bugf("failed to unescape byte literal %q: %s", l.Symbol, err)
		}
		return LitValue{Kind: LvByte, Byte: b}, nil
	case LitChar:
		c, err := UnescapeChar(l.Symbol)
		if err != EscNone {
			base.Bugf("failed to unescape char literal %q: %s", l.Symbol, err)
		}
		return LitValue{Kind: LvChar, Char: c}, nil
	case LitInteger:
		return integerLit(l)
	case LitFloat:
		return filteredFloatLit(l, stripUnderscores(l.Symbol), 10)
	case LitStr:
		s := l.Symbol
		if strings.IndexByte(s, '\\') >= 0 {
			var sb strings.Builder
			sb.Grow(len(s))
			UnescapeStr(s, func(_, _ int, c rune, err EscapeError) {
				if err == EscNone {
					sb.WriteRune(c)
				} else if err.IsFatal() {
					base.Bugf("failed to unescape string literal %q: %s", l.Symbol, err)
				}
			})
			s = sb.String()
		}
		return LitValue{Kind: LvStr, Str: s}, nil
	case LitStrRaw:
		return LitValue{Kind: LvStr, Str: l.Symbol, Style: StrStyle{Raw: true, N: l.N}}, nil
	case LitByteStr:
		buf := make([]byte, 0, len(l.Symbol))
		UnescapeByteStr(l.Symbol, func(_, _ int, b byte, err EscapeError) {
			if err == EscNone {
				buf = append(buf, b)
			} else if err.IsFatal() {
				base.Bugf("failed to unescape byte string literal %q: %s", l.Symbol, err)
			}
		})
		return LitValue{Kind: LvByteStr, Bytes: buf}, nil
	case LitByteStrRaw:
		return LitValue{Kind: LvByteStr, Bytes: []byte(l.Symbol), Style: StrStyle{Raw: true, N: l.N}}, nil
	case LitCStr:
		buf := make([]byte, 0, len(l.Symbol)+1)
		UnescapeCStr(l.Symbol, func(_, _ int, u MixedUnit, err EscapeError) {
			switch {
			case err == EscNone && u.IsHigh:
				buf = append(buf, u.HighByte)
			case err == EscNone:
				buf = utf8.AppendRune(buf, u.Char)
			case err.IsFatal():
				base.Bugf("failed to unescape C string literal %q: %s", l.Symbol, err)
			}
		})
		return LitValue{Kind: LvCStr, Bytes: append(buf, 0)}, nil
	case LitCStrRaw:
		buf := append([]byte(l.Symbol), 0)
		return LitValue{Kind: LvCStr, Bytes: buf, Style: StrStyle{Raw: true, N: l.N}}, nil
	}
	base.Bugf("LitValueFromToken: literal kind %d", l.Kind)
	return LitValue{}, nil
}

func stripUnderscores(s string) string {
	if strings.IndexByte(s, '_') < 0 {
		return s
	}
	return strings.ReplaceAll(s, "_", "")
}

func filteredFloatLit(l Lit, sym string, radix int) (LitValue, error) {
	if radix != 10 {
		return LitValue{}, &LitError{Kind: LitErrNonDecimalFloat, Base: radix, Lit: l}
	}
	v := LitValue{Kind: LvFloat, Str: sym}
	if l.Suffix != "" {
		v.FloatTy.Suffixed = true
		switch l.Suffix {
		case "f16":
			v.FloatTy.Ty = F16
		case "f32":
			v.FloatTy.Ty = F32
		case "f64":
			v.FloatTy.Ty = F64
		case "f128":
			v.FloatTy.Ty = F128
		default:
			return LitValue{}, &LitError{Kind: LitErrInvalidFloatSuffix, Suffix: l.Suffix, Lit: l}
		}
	}
	return v, nil
}

func integerLit(l Lit) (LitValue, error) {
	s := stripUnderscores(l.Symbol)
	radix := 10
	if len(s) >= 2 && s[0] == '0' {
		switch s[1] {
		case 'x':
			radix = 16
		case 'o':
			radix = 8
		case 'b':
			radix = 2
		}
	}
	var ty LitIntType
	if l.Suffix != "" {
		switch l.Suffix {
		case "isize":
			ty = LitIntType{Kind: LitIntSigned, Int: Isize}
		case "i8":
			ty = LitIntType{Kind: LitIntSigned, Int: I8}
		case "i16":
			ty = LitIntType{Kind: LitIntSigned, Int: I16}
		case "i32":
			ty = LitIntType{Kind: LitIntSigned, Int: I32}
		case "i64":
			ty = LitIntType{Kind: LitIntSigned, Int: I64}
		case "i128":
			ty = LitIntType{Kind: LitIntSigned, Int: I128}
		case "usize":
			ty = LitIntType{Kind: LitIntUnsigned, Uint: Usize}
		case "u8":
			ty = LitIntType{Kind: LitIntUnsigned, Uint: U8}
		case "u16":
			ty = LitIntType{Kind: LitIntUnsigned, Uint: U16}
		case "u32":
			ty = LitIntType{Kind: LitIntUnsigned, Uint: U32}
		case "u64":
			ty = LitIntType{Kind: LitIntUnsigned, Uint: U64}
		case "u128":
			ty = LitIntType{Kind: LitIntUnsigned, Uint: U128}
		default:
			if l.Suffix[0] == 'f' {
				return filteredFloatLit(l, s, radix)
			}
			return LitValue{}, &LitError{Kind: LitErrInvalidIntSuffix, Suffix: l.Suffix, Lit: l}
		}
	}
	digits := s
	if radix != 10 {
		digits = s[2:]
	}
	v, ok := parseUint128(digits, radix)
	if !ok {
		return LitValue{}, &LitError{Kind: LitErrIntTooLarge, Base: radix, Lit: l}
	}
	return LitValue{Kind: LvInt, Int: v, IntTy: ty}, nil
}

// parseUint128 is u128::from_str_radix: digits of the radix, with an
// optional leading `+`; false on an empty string, invalid digit or overflow.
func parseUint128(s string, radix int) (base.Uint128, bool) {
	if len(s) > 0 && s[0] == '+' {
		s = s[1:]
	}
	if s == "" {
		return base.Uint128{}, false
	}
	var v base.Uint128
	for i := range len(s) {
		c := s[i]
		var d uint64
		switch {
		case '0' <= c && c <= '9':
			d = uint64(c - '0')
		case 'a' <= c && c <= 'z':
			d = uint64(c-'a') + 10
		case 'A' <= c && c <= 'Z':
			d = uint64(c-'A') + 10
		default:
			return base.Uint128{}, false
		}
		if d >= uint64(radix) {
			return base.Uint128{}, false
		}
		// v = v*radix + d, failing on overflow past 128 bits.
		loHi, lo := bits.Mul64(v.Lo, uint64(radix))
		hiHi, hiLo := bits.Mul64(v.Hi, uint64(radix))
		hi, carry := bits.Add64(hiLo, loHi, 0)
		if hiHi != 0 || carry != 0 {
			return base.Uint128{}, false
		}
		lo, carry = bits.Add64(lo, d, 0)
		hi, carry = bits.Add64(hi, 0, carry)
		if carry != 0 {
			return base.Uint128{}, false
		}
		v = base.Uint128{Hi: hi, Lo: lo}
	}
	return v, true
}

// isRustFloatSyntax reports whether s (underscores removed) has the shape
// of a Rust decimal float literal symbol: digits, an optional `.` followed
// by optional digits, and an optional exponent with at least one digit.
func isRustFloatSyntax(s string) bool {
	i := 0
	digits := func() int {
		n := 0
		for i < len(s) && '0' <= s[i] && s[i] <= '9' {
			i++
			n++
		}
		return n
	}
	if digits() == 0 {
		return false
	}
	if i < len(s) && s[i] == '.' {
		i++
		digits()
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if digits() == 0 {
			return false
		}
	}
	return i == len(s)
}

// FloatLitBits parses the symbol of a float literal (underscores already
// removed, as in LitValue.Str) as the IEEE 754 type ty with correct
// rounding (round to nearest, ties to even), exactly as rustc evaluates
// float literals. The bit pattern is returned in the low bits (all 128 for
// f128). overflow is set when the value rounds to infinity, which rustc
// reports through the deny-by-default `overflowing_literals` lint; values
// below the smallest subnormal round to zero without error.
func FloatLitBits(sym string, ty FloatTy) (bits base.Uint128, overflow bool, err error) {
	if !isRustFloatSyntax(sym) {
		return base.Uint128{}, false, fmt.Errorf("invalid float literal %q", sym)
	}
	switch ty {
	case F32:
		f, perr := strconv.ParseFloat(sym, 32)
		if perr != nil && !isRangeErr(perr) {
			return base.Uint128{}, false, perr
		}
		f32 := float32(f)
		return base.U128From64(uint64(math.Float32bits(f32))), math.IsInf(float64(f32), 0), nil
	case F64:
		f, perr := strconv.ParseFloat(sym, 64)
		if perr != nil && !isRangeErr(perr) {
			return base.Uint128{}, false, perr
		}
		return base.U128From64(math.Float64bits(f)), math.IsInf(f, 0), nil
	case F16:
		b, ovf := decimalToIEEE(sym, 11, 5)
		return b, ovf, nil
	}
	b, ovf := decimalToIEEE(sym, 113, 15)
	return b, ovf, nil
}

// ParseF64Lit parses a float literal symbol as f64 (see FloatLitBits).
func ParseF64Lit(sym string) (float64, bool, error) {
	b, ovf, err := FloatLitBits(sym, F64)
	return math.Float64frombits(b.Lo), ovf, err
}

// ParseF32Lit parses a float literal symbol as f32 (see FloatLitBits).
func ParseF32Lit(sym string) (float32, bool, error) {
	b, ovf, err := FloatLitBits(sym, F32)
	return math.Float32frombits(uint32(b.Lo)), ovf, err
}

func isRangeErr(err error) bool {
	ne, ok := err.(*strconv.NumError)
	return ok && ne.Err == strconv.ErrRange
}

// decimalToIEEE converts a decimal float string (validated syntax) to an
// IEEE binary format with prec significand bits (including the implicit
// bit) and expBits exponent bits, rounding to nearest even.
func decimalToIEEE(s string, prec, expBits int) (base.Uint128, bool) {
	// Split into integer digits and a decimal exponent.
	var mant strings.Builder
	exp10 := 0
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		mant.WriteByte(s[i])
		i++
	}
	if i < len(s) && s[i] == '.' {
		i++
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			mant.WriteByte(s[i])
			exp10--
			i++
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		neg := false
		if s[i] == '+' || s[i] == '-' {
			neg = s[i] == '-'
			i++
		}
		e := 0
		for ; i < len(s); i++ {
			if e < 1<<20 {
				e = e*10 + int(s[i]-'0')
			}
		}
		if neg {
			e = -e
		}
		exp10 += e
	}
	num, _ := new(big.Int).SetString(mant.String(), 10)
	bias := 1<<(expBits-1) - 1
	emax := bias
	emin := 1 - bias
	infBits := base.U128From64(1).Shl(uint(expBits)).Sub(base.U128From64(1)).Shl(uint(prec - 1))
	if num.Sign() == 0 {
		return base.Uint128{}, false
	}
	// Guard against absurd exponents: anything this far out is zero or inf.
	digits := len(num.String())
	if exp10+digits > 5000 {
		return infBits, true
	}
	if exp10+digits < -5000 {
		return base.Uint128{}, false
	}
	den := big.NewInt(1)
	if exp10 >= 0 {
		num.Mul(num, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exp10)), nil))
	} else {
		den.Exp(big.NewInt(10), big.NewInt(int64(-exp10)), nil)
	}
	// Find e with 2^(prec-1) <= num/den / 2^e < 2^prec.
	e := num.BitLen() - den.BitLen() - (prec - 1)
	scaled := func(e int) (*big.Int, *big.Int) {
		n, d := new(big.Int).Set(num), new(big.Int).Set(den)
		if e >= 0 {
			d.Lsh(d, uint(e))
		} else {
			n.Lsh(n, uint(-e))
		}
		return n, d
	}
	n, d := scaled(e)
	q, r := new(big.Int).QuoRem(n, d, new(big.Int))
	for q.BitLen() > prec {
		e++
		n, d = scaled(e)
		q, r = new(big.Int).QuoRem(n, d, new(big.Int))
	}
	for q.BitLen() < prec {
		e--
		n, d = scaled(e)
		q, r = new(big.Int).QuoRem(n, d, new(big.Int))
	}
	// The value is q*2^e with prec-bit q; its unbiased exponent is
	// e+prec-1. Denormalize below emin.
	if e+prec-1 < emin {
		e = emin - (prec - 1)
		n, d = scaled(e)
		q, r = new(big.Int).QuoRem(n, d, new(big.Int))
	}
	// Round half to even.
	r2 := new(big.Int).Lsh(r, 1)
	if c := r2.Cmp(d); c > 0 || (c == 0 && q.Bit(0) == 1) {
		q.Add(q, big.NewInt(1))
		if q.BitLen() > prec {
			q.Rsh(q, 1)
			e++
		}
	}
	if q.Sign() == 0 {
		return base.Uint128{}, false
	}
	if e+prec-1 > emax {
		return infBits, true
	}
	qv := base.U128FromBig(q)
	if q.BitLen() < prec {
		// Subnormal: biased exponent 0.
		return qv, false
	}
	biased := uint64(e + prec - 1 + bias)
	frac := qv.And(base.U128From64(1).Shl(uint(prec - 1)).Sub(base.U128From64(1)))
	return base.U128From64(biased).Shl(uint(prec - 1)).Or(frac), false
}

// EscapeStringSymbol escapes a string for printing inside double quotes,
// as rustc's `escape_string_symbol` (Rust's `escape_default` on every char
// starting at the first one that needs escaping).
func EscapeStringSymbol(s string) string {
	i := 0
	for ; i < len(s); i++ {
		b := s[i]
		if b == '\\' || b == '\'' || b == '"' || b < 0x20 || b > 0x7e {
			break
		}
	}
	if i == len(s) {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s) + 8)
	sb.WriteString(s[:i])
	for _, c := range s[i:] {
		writeCharEscapeDefault(&sb, c)
	}
	return sb.String()
}

// EscapeCharSymbol escapes a char as Rust's `char::escape_default`.
func EscapeCharSymbol(c rune) string {
	var sb strings.Builder
	writeCharEscapeDefault(&sb, c)
	return sb.String()
}

func writeCharEscapeDefault(sb *strings.Builder, c rune) {
	switch c {
	case '\t':
		sb.WriteString(`\t`)
	case '\r':
		sb.WriteString(`\r`)
	case '\n':
		sb.WriteString(`\n`)
	case '\\', '\'', '"':
		sb.WriteByte('\\')
		sb.WriteByte(byte(c))
	default:
		if c >= 0x20 && c <= 0x7e {
			sb.WriteByte(byte(c))
			return
		}
		sb.WriteString(`\u{`)
		sb.WriteString(strconv.FormatInt(int64(c), 16))
		sb.WriteByte('}')
	}
}

// EscapeByteStrSymbol escapes bytes as Rust's `<[u8]>::escape_ascii`.
func EscapeByteStrSymbol(b []byte) string {
	var sb strings.Builder
	sb.Grow(len(b))
	for _, c := range b {
		sb.WriteString(escapeASCIIByte(c))
	}
	return sb.String()
}

func escapeASCIIByte(c byte) string {
	switch c {
	case '\t':
		return `\t`
	case '\r':
		return `\r`
	case '\n':
		return `\n`
	case '\\', '\'', '"':
		return `\` + string(rune(c))
	}
	if c >= 0x20 && c <= 0x7e {
		return string(rune(c))
	}
	const hex = "0123456789abcdef"
	return `\x` + string([]byte{hex[c>>4], hex[c&15]})
}

// rustDebugStr formats s as Rust's `<str as Debug>::fmt`: double-quoted,
// escaping `"`, `\`, control characters and non-printable characters.
func rustDebugStr(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, c := range s {
		switch c {
		case '\t':
			sb.WriteString(`\t`)
		case '\r':
			sb.WriteString(`\r`)
		case '\n':
			sb.WriteString(`\n`)
		case '\\', '"':
			sb.WriteByte('\\')
			sb.WriteByte(byte(c))
		case 0:
			sb.WriteString(`\0`)
		default:
			if unicode.IsPrint(c) || c == ' ' {
				sb.WriteRune(c)
			} else {
				sb.WriteString(`\u{`)
				sb.WriteString(strconv.FormatInt(int64(c), 16))
				sb.WriteByte('}')
			}
		}
	}
	sb.WriteByte('"')
	return sb.String()
}
