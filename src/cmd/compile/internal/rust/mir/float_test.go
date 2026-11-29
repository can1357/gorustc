package mir

import (
	"math"
	"testing"

	"cmd/compile/internal/rust/ty"
)

// TestFormatFloat checks against real rustc's MIR output for float
// constants (rustc_apfloat Display).
func TestFormatFloat(t *testing.T) {
	f32 := func(v float32) uint64 { return uint64(math.Float32bits(v)) }
	f64 := math.Float64bits
	cases := []struct {
		bits uint64
		ft   ty.FloatTy
		want string
	}{
		{f32(300.9), ty.F32, "300.899994"},
		{f64(0.1), ty.F64, "0.10000000000000001"},
		{f32(1e20), ty.F32, "1.00000002E+20"},
		{f64(1e300), ty.F64, "1.0000000000000001E+300"},
		{f32(1.0), ty.F32, "1"},
		{f64(1.5e-10), ty.F64, "1.5E-10"},
		{f32(float32(math.Copysign(0, -1))), ty.F32, "-0"},
		{f64(123456789.125), ty.F64, "123456789.125"},
		{f32(16777216.0), ty.F32, "16777216"},
		{f32(0.000001), ty.F32, "9.99999997E-7"},
		{f64(100.0), ty.F64, "100"},
		{f64(1e16), ty.F64, "1.0E+16"},
		{f64(1e15), ty.F64, "1.0E+15"},
		{f64(2.5), ty.F64, "2.5"},
		{f64(math.Inf(-1)), ty.F64, "-inf"},
		{f32(float32(math.NaN())), ty.F32, "NaN"},
	}
	for _, c := range cases {
		if got := FormatFloat(c.bits, 0, c.ft); got != c.want {
			t.Errorf("FormatFloat(%#x, %s) = %s, want %s", c.bits, c.ft.Name(), got, c.want)
		}
	}

}

// TestRustDebugString checks str Debug escaping against rustc 2026-11-08
// (an exhaustive comparison over all code points was run when porting).
func TestRustDebugString(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Aé中🦀e\u0301", `"Aé中🦀e\u{301}"`},
		{" a\tβ\n\u2003c ", `" a\tβ\n\u{2003}c "`},
		{"\x00\x7f\u0085\u00a0\u00ad", `"\0\u{7f}\u{85}\u{a0}\u{ad}"`},
		{"\ufffd\uff9e\ue000\u0378\U000e0001\"\\'", `"�ﾞ\u{e000}\u{378}\u{e0001}\"\\'"`},
	} {
		if got := rustDebugString(c.in); got != c.want {
			t.Errorf("rustDebugString(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}
