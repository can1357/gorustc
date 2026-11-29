package mirbuild

import (
	"testing"

	"cmd/compile/internal/rust/ty"
)

func TestParseFloatF16F128(t *testing.T) {
	cases := []struct {
		s      string
		ft     ty.FloatTy
		neg    bool
		hi, lo uint64
	}{
		{"1.0", ty.F16, false, 0, 0x3c00},
		{"0.1", ty.F16, false, 0, 0x2e66},
		{"65504", ty.F16, false, 0, 0x7bff},
		{"65520", ty.F16, false, 0, 0x7c00},
		{"5.96046448e-8", ty.F16, false, 0, 0x0001},
		{"6.1035156e-5", ty.F16, false, 0, 0x0400},
		{"2.5", ty.F16, true, 0, 0xc100},
		{"0.", ty.F16, false, 0, 0},
		{"1e50", ty.F32, false, 0, 0x7f800000},
		{"1e50", ty.F32, true, 0, 0xff800000},
		{"1e400", ty.F64, false, 0, 0x7ff0000000000000},
		{"1e-50", ty.F32, false, 0, 0},
		{"1e10", ty.F16, false, 0, 0x7c00},
		{"1.0", ty.F128, false, 0x3fff000000000000, 0},
		{"3.14159265358979323846264338327950288419716939937510582097494", ty.F128, false, 0x4000921fb54442d1, 0x8469898cc51701b8},
		{"1.18973149535723176508575932662800702e+4932", ty.F128, false, 0x7ffeffffffffffff, 0xffffffffffffffff},
		{"1.92592994438723585305597794258492732e-34", ty.F128, false, 0x3f8f000000000000, 0},
	}
	for _, c := range cases {
		s, ok := parseFloatIntoScalar(c.s, c.ft, c.neg)
		if !ok {
			t.Errorf("%s: parse failed", c.s)
			continue
		}
		if d := s.Data(); d.Hi != c.hi || d.Lo != c.lo {
			t.Errorf("%s (%v): got %#x_%016x, want %#x_%016x", c.s, c.ft, d.Hi, d.Lo, c.hi, c.lo)
		}
	}
}
