package syntax

import (
	"testing"
)

// Cases follow rustc-literal-escaper's own tests.
func TestUnescapeChar(t *testing.T) {
	bad := []struct {
		src string
		err EscapeError
	}{
		{"", EscZeroChars},
		{`\`, EscLoneSlash},
		{"\n", EscEscapeOnlyChar},
		{"\t", EscEscapeOnlyChar},
		{"'", EscEscapeOnlyChar},
		{"\r", EscBareCarriageReturn},
		{"spam", EscMoreThanOneChar},
		{`\x0ff`, EscMoreThanOneChar},
		{`\"a`, EscMoreThanOneChar},
		{`\na`, EscMoreThanOneChar},
		{`\\\ra`, EscMoreThanOneChar},
		{`\ra`, EscMoreThanOneChar},
		{`\ta`, EscMoreThanOneChar},
		{`\\a`, EscMoreThanOneChar},
		{`\'a`, EscMoreThanOneChar},
		{`\0a`, EscMoreThanOneChar},
		{`\u{0}x`, EscMoreThanOneChar},
		{"\u0301\u0301", EscMoreThanOneChar},
		{`\v`, EscInvalidEscape},
		{`\💩`, EscInvalidEscape},
		{`\●`, EscInvalidEscape},
		{"\\\r", EscInvalidEscape},
		{`\x`, EscTooShortHexEscape},
		{`\x0`, EscTooShortHexEscape},
		{`\xf`, EscTooShortHexEscape},
		{`\xa`, EscTooShortHexEscape},
		{`\xx`, EscInvalidCharInHexEscape},
		{`\xы`, EscInvalidCharInHexEscape},
		{`\x🦀`, EscInvalidCharInHexEscape},
		{`\xtt`, EscInvalidCharInHexEscape},
		{`\xff`, EscOutOfRangeHexEscape},
		{`\xFF`, EscOutOfRangeHexEscape},
		{`\x80`, EscOutOfRangeHexEscape},
		{`\u`, EscNoBraceInUnicodeEscape},
		{`\u[0123]`, EscNoBraceInUnicodeEscape},
		{`\u{0x}`, EscInvalidCharInUnicodeEscape},
		{`\u{`, EscUnclosedUnicodeEscape},
		{`\u{0000`, EscUnclosedUnicodeEscape},
		{`\u{}`, EscEmptyUnicodeEscape},
		{`\u{_0000}`, EscLeadingUnderscoreUnicodeEscape},
		{`\u{0000000}`, EscOverlongUnicodeEscape},
		{`\u{FFFFFF}`, EscOutOfRangeUnicodeEscape},
		{`\u{ffffff}`, EscOutOfRangeUnicodeEscape},
		{`\u{DC00}`, EscLoneSurrogateUnicodeEscape},
		{`\u{DDDD}`, EscLoneSurrogateUnicodeEscape},
		{`\u{DFFF}`, EscLoneSurrogateUnicodeEscape},
		{`\u{D800}`, EscLoneSurrogateUnicodeEscape},
	}
	for _, tc := range bad {
		if _, err := UnescapeChar(tc.src); err != tc.err {
			t.Errorf("UnescapeChar(%q) = %v, want %v", tc.src, err, tc.err)
		}
	}
	good := []struct {
		src  string
		want rune
	}{
		{"a", 'a'}, {" ", ' '}, {"\u0301", '\u0301'}, {`\"`, '"'}, {`\n`, '\n'}, {`\r`, '\r'},
		{`\t`, '\t'}, {`\\`, '\\'}, {`\'`, '\''}, {`\0`, 0}, {`\x00`, 0}, {`\x5a`, 'Z'},
		{`\x5A`, 'Z'}, {`\x7f`, 0x7f}, {`\u{0}`, 0}, {`\u{000000}`, 0}, {`\u{41}`, 'A'},
		{`\u{0041}`, 'A'}, {`\u{00_41}`, 'A'}, {`\u{4__1__}`, 'A'}, {`\u{1F63b}`, '😻'},
	}
	for _, tc := range good {
		if r, err := UnescapeChar(tc.src); err != EscNone || r != tc.want {
			t.Errorf("UnescapeChar(%q) = %q, %v", tc.src, r, err)
		}
	}
}

func TestUnescapeByte(t *testing.T) {
	bad := []struct {
		src string
		err EscapeError
	}{
		{"", EscZeroChars},
		{`\`, EscLoneSlash},
		{"\n", EscEscapeOnlyChar},
		{"spam", EscMoreThanOneChar},
		{`\v`, EscInvalidEscape},
		{`\x`, EscTooShortHexEscape},
		{`\xx`, EscInvalidCharInHexEscape},
		{"é", EscNonAsciiCharInByte},
		{`\u{0}`, EscUnicodeEscapeInByte},
		{`\u{0x}`, EscInvalidCharInUnicodeEscape},
		{`\u`, EscNoBraceInUnicodeEscape},
	}
	for _, tc := range bad {
		if _, err := UnescapeByte(tc.src); err != tc.err {
			t.Errorf("UnescapeByte(%q) = %v, want %v", tc.src, err, tc.err)
		}
	}
	for _, tc := range []struct {
		src  string
		want byte
	}{{"a", 'a'}, {`\xff`, 0xff}, {`\x80`, 0x80}, {`\0`, 0}, {`\n`, '\n'}} {
		if b, err := UnescapeByte(tc.src); err != EscNone || b != tc.want {
			t.Errorf("UnescapeByte(%q) = %x, %v", tc.src, b, err)
		}
	}
}

func TestUnescapeStr(t *testing.T) {
	type unit struct {
		start, end int
		c          rune
		err        EscapeError
	}
	collect := func(src string) []unit {
		var out []unit
		UnescapeStr(src, func(s, e int, c rune, err EscapeError) { out = append(out, unit{s, e, c, err}) })
		return out
	}
	got := collect("a\\n\\\n  \u00a0b\"")
	want := []unit{
		{0, 1, 'a', EscNone},
		{1, 3, '\n', EscNone},
		{3, 9, 0, EscUnskippedWhitespaceWarning},
		{7, 9, '\u00a0', EscNone},
		{9, 10, 'b', EscNone},
		{10, 11, 0, EscEscapeOnlyChar},
	}
	if len(got) != len(want) {
		t.Fatalf("UnescapeStr: got %v", got)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("unit %d: got %+v want %+v", i, got[i], want[i])
		}
	}
	got = collect("\\\n\n x")
	if len(got) != 2 || got[0].err != EscMultipleSkippedLinesWarning || got[1].c != 'x' {
		t.Errorf("multiple skipped lines: %+v", got)
	}
	// Form feed is not skipped after a backslash-newline.
	got = collect("\\\n\x0cx")
	if len(got) != 3 || got[0].err != EscUnskippedWhitespaceWarning || got[1].c != '\x0c' {
		t.Errorf("form feed: %+v", got)
	}
}

func TestUnescapeCStr(t *testing.T) {
	var units []MixedUnit
	var errs []EscapeError
	UnescapeCStr(`a\xff\u{e9}\0`, func(_, _ int, u MixedUnit, err EscapeError) {
		if err != EscNone {
			errs = append(errs, err)
		} else {
			units = append(units, u)
		}
	})
	want := []MixedUnit{{Char: 'a'}, {HighByte: 0xff, IsHigh: true}, {Char: 'é'}}
	if len(units) != len(want) || len(errs) != 1 || errs[0] != EscNulInCStr {
		t.Fatalf("UnescapeCStr: %+v %v", units, errs)
	}
	for i := range want {
		if units[i] != want[i] {
			t.Errorf("unit %d: %+v", i, units[i])
		}
	}
}

func TestCheckRaw(t *testing.T) {
	var errs []EscapeError
	cb := func(_, _ int, err EscapeError) { errs = append(errs, err) }
	CheckForErrors("a\rb", ModeRawStr, cb)
	CheckForErrors("é", ModeRawByteStr, cb)
	CheckForErrors("a\x00", ModeRawCStr, cb)
	CheckForErrors(`\x`, ModeRawStr, cb)
	want := []EscapeError{EscBareCarriageReturnInRawString, EscNonAsciiCharInByte, EscNulInCStr}
	if len(errs) != len(want) {
		t.Fatalf("raw checks: %v", errs)
	}
	for i := range want {
		if errs[i] != want[i] {
			t.Errorf("raw check %d: %v want %v", i, errs[i], want[i])
		}
	}
}
