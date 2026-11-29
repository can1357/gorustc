package syntax

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"testing"

	"cmd/compile/internal/rust/base"
)

func lexLit(t *testing.T, src string) Lit {
	t.Helper()
	ts, err := Lex(src, 1, LexOptions{Edition: base.Edition2021, Strip: StripNothing})
	if err != nil {
		t.Fatalf("lex %q: %v", src, err)
	}
	if ts.Len() != 1 || ts.Get(0).Token.Kind != TokLiteral {
		t.Fatalf("lex %q: not a single literal: %s", src, ts.debugString())
	}
	return ts.Get(0).Token.Lit()
}

func litValue(t *testing.T, src string) (LitValue, error) {
	t.Helper()
	return LitValueFromToken(lexLit(t, src))
}

func TestIntLitValues(t *testing.T) {
	maxU128 := base.Uint128{Hi: ^uint64(0), Lo: ^uint64(0)}
	tests := []struct {
		src  string
		want base.Uint128
		ty   LitIntType
	}{
		{"0", base.Uint128{}, LitIntType{}},
		{"1_000_000u32", base.U128From64(1000000), LitIntType{Kind: LitIntUnsigned, Uint: U32}},
		{"0xffi8", base.U128From64(255), LitIntType{Kind: LitIntSigned, Int: I8}},
		{"0o777", base.U128From64(0o777), LitIntType{}},
		{"0b1010_1010", base.U128From64(0xaa), LitIntType{}},
		{"340282366920938463463374607431768211455u128", maxU128, LitIntType{Kind: LitIntUnsigned, Uint: U128}},
		{"0xffff_ffff_ffff_ffff_ffff_ffff_ffff_ffff", maxU128, LitIntType{}},
		{"18446744073709551616", base.Uint128{Hi: 1}, LitIntType{}},
		{"9usize", base.U128From64(9), LitIntType{Kind: LitIntUnsigned, Uint: Usize}},
		{"0x_1", base.U128From64(1), LitIntType{}},
	}
	for _, tc := range tests {
		v, err := litValue(t, tc.src)
		if err != nil {
			t.Errorf("%s: %v", tc.src, err)
			continue
		}
		if v.Kind != LvInt || v.Int != tc.want || v.IntTy != tc.ty {
			t.Errorf("%s: got %+v", tc.src, v)
		}
		if v.String() != stripUnderscores(tc.src) && tc.src[0] != '0' {
			t.Errorf("%s: String() = %s", tc.src, v.String())
		}
	}
	errs := []struct {
		src  string
		kind LitErrorKind
	}{
		{"340282366920938463463374607431768211456", LitErrIntTooLarge},
		{"0x1_0000_0000_0000_0000_0000_0000_0000_0000", LitErrIntTooLarge},
		{"1u7", LitErrInvalidIntSuffix},
		{"0x1f32", LitErrIntTooLarge + 99}, // valid: hex digits, no suffix
		{"0b1f32", LitErrNonDecimalFloat},
		{"1f80", LitErrInvalidFloatSuffix},
		{"\"s\"suf", LitErrInvalidSuffix},
	}
	for _, tc := range errs {
		_, err := litValue(t, tc.src)
		if tc.kind > LitErrIntTooLarge {
			if err != nil {
				t.Errorf("%s: unexpected error %v", tc.src, err)
			}
			continue
		}
		le, ok := err.(*LitError)
		if !ok || le.Kind != tc.kind {
			t.Errorf("%s: got error %v, want kind %d", tc.src, err, tc.kind)
		}
	}
	// `1f32` is an integer token with a float suffix: a float value.
	v, err := litValue(t, "1f32")
	if err != nil || v.Kind != LvFloat || v.Str != "1" || v.FloatTy != (LitFloatType{true, F32}) {
		t.Errorf("1f32: %+v %v", v, err)
	}
}

func TestFloatLitBits(t *testing.T) {
	// Expected bit patterns printed by rustc 1.102.0-nightly for the same
	// literals (f16/f128 use rustc_apfloat, f32/f64 core's parser).
	tests := []struct {
		ty   FloatTy
		src  string
		bits string
	}{
		{F16, "1.0", "3c00"}, {F16, "0.1", "2e66"}, {F16, "65504", "7bff"}, {F16, "65519.99", "7bff"},
		{F16, "6.1e-5", "3ff"}, {F16, "5.96e-8", "1"}, {F16, "2.98e-8", "0"}, {F16, "2.99e-8", "1"},
		{F16, "1e-10", "0"}, {F16, "3.14159", "4248"}, {F16, "0.000061035156", "400"},
		{F128, "1.0", "3fff0000000000000000000000000000"},
		{F128, "0.1", "3ffb999999999999999999999999999a"},
		{F128, "3.141592653589793238462643383279502884197", "4000921fb54442d18469898cc51701b8"},
		{F128, "1e4932", "7ffeae596552b8fded99d037e3d04b75"},
		{F128, "1.18973149535723176508575932662800702e4932", "7ffeffffffffffffffffffffffffffff"},
		{F128, "6.47517511943802511092443895822764655e-4966", "1"},
		{F128, "1e-4970", "0"},
		{F128, "123456789012345678901234567890", "405f8ee90ff6c373e0ee4e3f0ad20000"},
		{F128, "2.5e-4950", "db777b3b4103d"},
		{F64, "1e-400", "0"}, {F64, "4.9e-324", "1"}, {F64, "2.4703282292062328e-324", "1"},
		{F64, "2.4703282292062327e-324", "0"}, {F64, "2.2250738585072011e-308", "fffffffffffff"},
		{F64, "1.7976931348623157e308", "7fefffffffffffff"}, {F64, "0.1", "3fb999999999999a"},
		{F64, "9007199254740993", "4340000000000000"},
		{F32, "1e-46", "0"}, {F32, "1.4e-45", "1"}, {F32, "7.006492e-46", "0"},
		{F32, "3.4028235e38", "7f7fffff"}, {F32, "16777217", "4b800000"}, {F32, "0.1", "3dcccccd"},
	}
	for _, tc := range tests {
		b, ovf, err := FloatLitBits(tc.src, tc.ty)
		got := fmt.Sprintf("%x", b.Big())
		if err != nil || ovf || got != tc.bits {
			t.Errorf("%s as %s: got %s ovf=%v err=%v, want %s", tc.src, tc.ty.Name(), got, ovf, err, tc.bits)
		}
	}
	for _, tc := range []struct {
		ty  FloatTy
		src string
	}{{F16, "65520"}, {F32, "3.4028236e38"}, {F64, "1e309"}, {F128, "1.2e4932"}} {
		b, ovf, err := FloatLitBits(tc.src, tc.ty)
		if err != nil || !ovf {
			t.Errorf("%s as %s: want overflow, got %x %v %v", tc.src, tc.ty.Name(), b.Big(), ovf, err)
		}
	}
	// Hex floats and other non-Rust syntax are rejected.
	for _, s := range []string{"0x1p3", "inf", "nan", "1e", ".5", "1_0", "+1"} {
		if _, _, err := FloatLitBits(s, F64); err == nil {
			t.Errorf("%q accepted as a float literal", s)
		}
	}
	// The generic converter agrees with strconv on random f64/f32 inputs.
	r := rand.New(rand.NewPCG(1, 2))
	for range 20000 {
		var s string
		switch r.IntN(3) {
		case 0:
			s = strconv.FormatFloat(math.Float64frombits(r.Uint64()&^(1<<63)), 'e', r.IntN(20), 64)
		case 1:
			s = fmt.Sprintf("%d.%de%d", r.IntN(1000000), r.IntN(1000000), r.IntN(700)-350)
		default:
			s = fmt.Sprintf("%de-%d", r.Int64(), 300+r.IntN(30))
		}
		if !isRustFloatSyntax(s) {
			continue
		}
		g64, o64 := decimalToIEEE(s, 53, 11)
		w64, _ := strconv.ParseFloat(s, 64)
		if g64.Lo != math.Float64bits(w64) || o64 != math.IsInf(w64, 0) {
			t.Fatalf("f64 %s: generic %x, strconv %x", s, g64.Lo, math.Float64bits(w64))
		}
		g32, _ := decimalToIEEE(s, 24, 8)
		w32, _ := strconv.ParseFloat(s, 32)
		if uint32(g32.Lo) != math.Float32bits(float32(w32)) {
			t.Fatalf("f32 %s: generic %x, strconv %x", s, g32.Lo, math.Float32bits(float32(w32)))
		}
	}
}

func TestStrLitValues(t *testing.T) {
	tests := []struct {
		src  string
		kind LitValueKind
		want string
	}{
		{`"plain"`, LvStr, "plain"},
		{`"a\nb\t\\\"\'\0\x41\u{1F600}\u{e9}"`, LvStr, "a\nb\t\\\"'\x00A\U0001F600\u00e9"},
		{"\"line \\\n    continued\"", LvStr, "line continued"},
		{`r#"raw \n "quoted""#`, LvStr, `raw \n "quoted"`},
		{`b"\xff\x00a"`, LvByteStr, "\xff\x00a"},
		{`br"\x"`, LvByteStr, `\x`},
		{`c"\xff\u{e9}x"`, LvCStr, "\xff\xc3\xa9x\x00"},
		{`cr"a\b"`, LvCStr, "a\\b\x00"},
	}
	for _, tc := range tests {
		v, err := litValue(t, tc.src)
		if err != nil {
			t.Errorf("%s: %v", tc.src, err)
			continue
		}
		got := v.Str
		if v.Kind != LvStr {
			got = string(v.Bytes)
		}
		if v.Kind != tc.kind || got != tc.want {
			t.Errorf("%s: got kind %d %q, want %q", tc.src, v.Kind, got, tc.want)
		}
	}
	for _, tc := range []struct {
		src  string
		want rune
	}{{`'a'`, 'a'}, {`'\''`, '\''}, {`'\u{10FFFF}'`, 0x10FFFF}, {`'é'`, 'é'}, {`'\x7f'`, 0x7f}} {
		v, err := litValue(t, tc.src)
		if err != nil || v.Kind != LvChar || v.Char != tc.want {
			t.Errorf("%s: %+v %v", tc.src, v, err)
		}
	}
	if v, err := litValue(t, `b'\xff'`); err != nil || v.Byte != 0xff {
		t.Errorf("b'\\xff': %+v %v", v, err)
	}
	if got := (&LitValue{Kind: LvStr, Str: "a\"\n\u00e9"}).String(); got != `"a\"\n\u{e9}"` {
		t.Errorf("LitValue.String: %s", got)
	}
	if got := (&LitValue{Kind: LvByteStr, Bytes: []byte{0, 'a', 0xff}}).String(); got != `b"\x00a\xff"` {
		t.Errorf("LitValue.String: %s", got)
	}
}
