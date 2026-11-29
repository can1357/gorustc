package codegen

import (
	"testing"

	"cmd/compile/internal/rust/base"
)

// TestDisplayWidth: caller-location columns count display width as
// rustc_span::char_width does (tabs 4, wide 2, combining 0).
func TestDisplayWidth(t *testing.T) {
	for _, c := range []struct {
		s    string
		want int
	}{
		{"\t\t\tpanic", 17},
		{"    x", 5},
		{"é", 1},
		{"e\u0301", 1},
		{"日本", 4},
		{"\x01", 1},
	} {
		if got := base.StrWidth([]byte(c.s)); got != c.want {
			t.Errorf("StrWidth(%q) = %d, want %d", c.s, got, c.want)
		}
	}
}
