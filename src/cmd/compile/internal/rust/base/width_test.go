package base

import "testing"

// TestCharWidth checks CharWidth against rustc: the expected widths are
// Location::caller().column() differences measured with the nightly
// toolchain on a program placing each character before a #[track_caller]
// call.
func TestCharWidth(t *testing.T) {
	for _, c := range []struct {
		r rune
		w int
	}{
		{0x0061, 1},
		{0x0009, 4},
		{0x00E9, 1},
		{0x0301, 0},
		{0x3042, 2},
		{0x4E2D, 2},
		{0xD55C, 2},
		{0x1F600, 2},
		{0x200B, 0},
		{0x00AD, 0},
		{0xFF21, 2},
		{0xFE0F, 0},
		{0x1160, 0},
		{0x3000, 2},
		{0xFF61, 1},
		{0x2E80, 2},
		{0x1F1E6, 1},
		{0x0300, 0},
		{0x0483, 0},
		{0x1100, 2},
		{0x115F, 2},
		{0x303F, 1},
		{0x3099, 0},
		{0xA960, 2},
		{0x1F600, 2},
		{0x1F680, 2},
		{0x1F9FF, 2},
		{0x1FA70, 2},
		{0x2600, 1},
		{0x231A, 2},
		{0x4DC0, 2},
		{0x20000, 2},
		{0x2FFFE, 1},
		{0x0E31, 0},
		{0x0007, 1},
		{0x001B, 1},
		{0x007F, 1},
		{0x0085, 1},
		{0x00A0, 1},
		{0x2028, 1},
		{0x2060, 0},
		{0xFEFF, 0},
		{0xE0001, 0},
		{0xE0100, 0},
		{0x1F00, 1},
		{0x0600, 1},
		{0x0890, 0},
		{0x17B4, 0},
		{0x180B, 0},
		{0x180E, 0},
		{0x1ABF, 0},
		{0x20DD, 0},
		{0xFF9E, 0},
		{0xFFE0, 2},
		{0x2329, 2},
		{0x232A, 2},
		{0x26A1, 2},
		{0x2E3A, 1},
		{0x3030, 2},
		{0x31E4, 2},
		{0x1F004, 2},
		{0x1F0CF, 2},
		{0x1F18E, 2},
		{0x1F3FB, 2},
		{0x1F4A9, 2},
	} {
		if got := CharWidth(c.r); got != c.w {
			t.Errorf("CharWidth(%U) = %d, want %d", c.r, got, c.w)
		}
	}
	if got := StrWidth([]byte("\tあa\u0301😀")); got != 4+2+1+0+2 {
		t.Errorf("StrWidth = %d, want 9", got)
	}
}
