package syntax

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// This file ports rustc-literal-escaper 0.0.8: validation and unescaping of
// char, byte, string, byte string and C string literals.

// EscapeError is an error or warning found while unescaping a literal.
// EscNone means no error.
type EscapeError uint8

const (
	EscNone EscapeError = iota
	// EscZeroChars: expected 1 char, but 0 were found.
	EscZeroChars
	// EscMoreThanOneChar: expected 1 char, but more than 1 were found.
	EscMoreThanOneChar
	// EscLoneSlash: escaped '\' character without continuation.
	EscLoneSlash
	// EscInvalidEscape: invalid escape character (e.g. '\z').
	EscInvalidEscape
	// EscBareCarriageReturn: raw '\r' encountered.
	EscBareCarriageReturn
	// EscBareCarriageReturnInRawString: raw '\r' in a raw string.
	EscBareCarriageReturnInRawString
	// EscEscapeOnlyChar: unescaped character that must be escaped.
	EscEscapeOnlyChar
	// EscTooShortHexEscape: e.g. '\x1'.
	EscTooShortHexEscape
	// EscInvalidCharInHexEscape: e.g. '\xz'.
	EscInvalidCharInHexEscape
	// EscOutOfRangeHexEscape: e.g. '\xFF' in a char/string.
	EscOutOfRangeHexEscape
	// EscNoBraceInUnicodeEscape: '\u' not followed by '{'.
	EscNoBraceInUnicodeEscape
	// EscInvalidCharInUnicodeEscape: non-hex digit in '\u{..}'.
	EscInvalidCharInUnicodeEscape
	// EscEmptyUnicodeEscape: '\u{}'.
	EscEmptyUnicodeEscape
	// EscUnclosedUnicodeEscape: e.g. '\u{12'.
	EscUnclosedUnicodeEscape
	// EscLeadingUnderscoreUnicodeEscape: '\u{_12}'.
	EscLeadingUnderscoreUnicodeEscape
	// EscOverlongUnicodeEscape: more than 6 digits in '\u{..}'.
	EscOverlongUnicodeEscape
	// EscLoneSurrogateUnicodeEscape: e.g. '\u{DFFF}'.
	EscLoneSurrogateUnicodeEscape
	// EscOutOfRangeUnicodeEscape: e.g. '\u{FFFFFF}'.
	EscOutOfRangeUnicodeEscape
	// EscUnicodeEscapeInByte: unicode escape in a byte literal.
	EscUnicodeEscapeInByte
	// EscNonAsciiCharInByte: non-ASCII char in a byte (string) literal.
	EscNonAsciiCharInByte
	// EscNulInCStr: `\0` (or a NUL char) in a C string literal.
	EscNulInCStr
	// EscUnskippedWhitespaceWarning: after `\`-newline, whitespace that is
	// not skipped follows.
	EscUnskippedWhitespaceWarning
	// EscMultipleSkippedLinesWarning: `\`-newline skips multiple lines.
	EscMultipleSkippedLinesWarning
)

var escapeErrorMsgs = [...]string{
	EscNone:                           "no error",
	EscZeroChars:                      "empty character literal",
	EscMoreThanOneChar:                "character literal may only contain one codepoint",
	EscLoneSlash:                      "invalid trailing slash in literal",
	EscInvalidEscape:                  "unknown character escape",
	EscBareCarriageReturn:             "bare CR not allowed in string, use `\\r` instead",
	EscBareCarriageReturnInRawString:  "bare CR not allowed in raw string",
	EscEscapeOnlyChar:                 "character constant must be escaped",
	EscTooShortHexEscape:              "numeric character escape is too short",
	EscInvalidCharInHexEscape:         "invalid character in numeric character escape",
	EscOutOfRangeHexEscape:            "out of range hex escape",
	EscNoBraceInUnicodeEscape:         "incorrect unicode escape sequence",
	EscInvalidCharInUnicodeEscape:     "invalid character in unicode escape",
	EscEmptyUnicodeEscape:             "empty unicode escape",
	EscUnclosedUnicodeEscape:          "unterminated unicode escape",
	EscLeadingUnderscoreUnicodeEscape: "invalid start of unicode escape: `_`",
	EscOverlongUnicodeEscape:          "overlong unicode escape",
	EscLoneSurrogateUnicodeEscape:     "invalid unicode character escape",
	EscOutOfRangeUnicodeEscape:        "invalid unicode character escape",
	EscUnicodeEscapeInByte:            "unicode escape in byte string",
	EscNonAsciiCharInByte:             "non-ASCII character in byte literal",
	EscNulInCStr:                      "null characters in C string literals are not supported",
	EscUnskippedWhitespaceWarning:     "whitespace symbol is not skipped",
	EscMultipleSkippedLinesWarning:    "multiple lines skipped by escaped newline",
}

// String returns rustc's message for the error.
func (e EscapeError) String() string { return escapeErrorMsgs[e] }

// IsFatal reports whether e is an error rather than a warning.
func (e EscapeError) IsFatal() bool {
	return e != EscNone && e != EscUnskippedWhitespaceWarning && e != EscMultipleSkippedLinesWarning
}

// Mode is the kind of literal being unescaped.
type Mode uint8

const (
	ModeChar Mode = iota
	ModeByte
	ModeStr
	ModeRawStr
	ModeByteStr
	ModeRawByteStr
	ModeCStr
	ModeRawCStr
)

// MixedUnit is a unit of a C string: a char (ASCII or Unicode, never NUL)
// or a high byte from a `\x80`..`\xff` escape.
type MixedUnit struct {
	Char     rune
	HighByte byte
	IsHigh   bool
}

// unit is the per-mode unescaping strategy.
type unitKind uint8

const (
	unitChar unitKind = iota
	unitByte
	unitCStr
)

// unitResult is a unescaped unit; which field is valid depends on the mode.
type unitResult struct {
	c    rune
	b    byte
	high bool
}

func char2unit(k unitKind, c rune) (unitResult, EscapeError) {
	switch k {
	case unitByte:
		if c < utf8.RuneSelf {
			return unitResult{b: byte(c)}, EscNone
		}
		return unitResult{}, EscNonAsciiCharInByte
	case unitCStr:
		if c == 0 {
			return unitResult{}, EscNulInCStr
		}
	}
	return unitResult{c: c}, EscNone
}

func hex2unit(k unitKind, b byte) (unitResult, EscapeError) {
	switch k {
	case unitChar:
		if b < utf8.RuneSelf {
			return unitResult{c: rune(b)}, EscNone
		}
		return unitResult{}, EscOutOfRangeHexEscape
	case unitByte:
		return unitResult{b: b}, EscNone
	}
	if b == 0 {
		return unitResult{}, EscNulInCStr
	}
	if b < utf8.RuneSelf {
		return unitResult{c: rune(b)}, EscNone
	}
	return unitResult{b: b, high: true}, EscNone
}

func simpleEscape(c rune) (byte, bool) {
	switch c {
	case '"':
		return '"', true
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case '\\':
		return '\\', true
	case '\'':
		return '\'', true
	}
	return 0, false
}

func hexDigit(c rune) (uint32, bool) {
	switch {
	case '0' <= c && c <= '9':
		return uint32(c - '0'), true
	case 'a' <= c && c <= 'f':
		return uint32(c-'a') + 10, true
	case 'A' <= c && c <= 'F':
		return uint32(c-'A') + 10, true
	}
	return 0, false
}

// chars is a cursor over a UTF-8 string.
type chars struct {
	s string
	i int
}

func (c *chars) next() (rune, bool) {
	if c.i >= len(c.s) {
		return 0, false
	}
	r := rune(c.s[c.i])
	if r < utf8.RuneSelf {
		c.i++
		return r, true
	}
	r, n := utf8.DecodeRuneInString(c.s[c.i:])
	c.i += n
	return r, true
}

// unescape1 unescapes what follows a backslash.
func unescape1(k unitKind, cs *chars) (unitResult, EscapeError) {
	c, ok := cs.next()
	if !ok {
		return unitResult{}, EscLoneSlash
	}
	if c == '0' {
		if k == unitCStr {
			return unitResult{}, EscNulInCStr
		}
		return unitResult{}, EscNone
	}
	if b, ok := simpleEscape(c); ok {
		if k == unitByte {
			return unitResult{b: b}, EscNone
		}
		return unitResult{c: rune(b)}, EscNone
	}
	switch c {
	case 'x':
		b, err := hexEscape(cs)
		if err != EscNone {
			return unitResult{}, err
		}
		return hex2unit(k, b)
	case 'u':
		v, err := unicodeEscape(cs)
		if err != EscNone {
			return unitResult{}, err
		}
		switch {
		case v > unicode.MaxRune:
			err = EscOutOfRangeUnicodeEscape
		case 0xD800 <= v && v <= 0xDFFF:
			err = EscLoneSurrogateUnicodeEscape
		}
		switch k {
		case unitByte:
			return unitResult{}, EscUnicodeEscapeInByte
		case unitCStr:
			if err != EscNone {
				return unitResult{}, err
			}
			return char2unit(k, rune(v))
		}
		if err != EscNone {
			return unitResult{}, err
		}
		return unitResult{c: rune(v)}, EscNone
	}
	return unitResult{}, EscInvalidEscape
}

func hexEscape(cs *chars) (byte, EscapeError) {
	hi, ok := cs.next()
	if !ok {
		return 0, EscTooShortHexEscape
	}
	h, ok := hexDigit(hi)
	if !ok {
		return 0, EscInvalidCharInHexEscape
	}
	lo, ok := cs.next()
	if !ok {
		return 0, EscTooShortHexEscape
	}
	l, ok := hexDigit(lo)
	if !ok {
		return 0, EscInvalidCharInHexEscape
	}
	return byte(h*16 + l), EscNone
}

func unicodeEscape(cs *chars) (uint32, EscapeError) {
	if c, ok := cs.next(); !ok || c != '{' {
		return 0, EscNoBraceInUnicodeEscape
	}
	c, ok := cs.next()
	if !ok {
		return 0, EscUnclosedUnicodeEscape
	}
	var value uint32
	switch c {
	case '_':
		return 0, EscLeadingUnderscoreUnicodeEscape
	case '}':
		return 0, EscEmptyUnicodeEscape
	default:
		d, ok := hexDigit(c)
		if !ok {
			return 0, EscInvalidCharInUnicodeEscape
		}
		value = d
	}
	nDigits := 1
	for {
		c, ok := cs.next()
		switch {
		case !ok:
			return 0, EscUnclosedUnicodeEscape
		case c == '_':
			continue
		case c == '}':
			if nDigits > 6 {
				return 0, EscOverlongUnicodeEscape
			}
			return value, EscNone
		}
		d, ok := hexDigit(c)
		if !ok {
			return 0, EscInvalidCharInUnicodeEscape
		}
		nDigits++
		if nDigits > 6 {
			continue
		}
		value = value*16 + d
	}
}

// unescapeSingle unescapes a single-quoted literal body.
func unescapeSingle(k unitKind, src string) (unitResult, int, EscapeError) {
	cs := chars{s: src}
	c, ok := cs.next()
	if !ok {
		return unitResult{}, cs.i, EscZeroChars
	}
	var res unitResult
	var err EscapeError
	switch c {
	case '\\':
		res, err = unescape1(k, &cs)
	case '\n', '\t', '\'':
		err = EscEscapeOnlyChar
	case '\r':
		err = EscBareCarriageReturn
	default:
		res, err = char2unit(k, c)
	}
	if err != EscNone {
		return unitResult{}, cs.i, err
	}
	if _, more := cs.next(); more {
		return unitResult{}, cs.i, EscMoreThanOneChar
	}
	return res, cs.i, EscNone
}

// UnescapeChar unescapes the body of a char literal (without quotes).
func UnescapeChar(src string) (rune, EscapeError) {
	r, _, err := unescapeSingle(unitChar, src)
	return r.c, err
}

// UnescapeByte unescapes the body of a byte literal (without quotes).
func UnescapeByte(src string) (byte, EscapeError) {
	r, _, err := unescapeSingle(unitByte, src)
	return r.b, err
}

// unescapeDouble unescapes a double-quoted literal body, reporting each
// unit (or error) with its byte range in src.
func unescapeDouble(k unitKind, src string, cb func(start, end int, u unitResult, err EscapeError)) {
	cs := chars{s: src}
	for {
		start := cs.i
		c, ok := cs.next()
		if !ok {
			return
		}
		var res unitResult
		var err EscapeError
		switch c {
		case '\\':
			if cs.i < len(src) && src[cs.i] == '\n' {
				cs.i++
				skipASCIIWhitespace(&cs, start, cb)
				continue
			}
			res, err = unescape1(k, &cs)
		case '"':
			err = EscEscapeOnlyChar
		case '\r':
			err = EscBareCarriageReturn
		default:
			res, err = char2unit(k, c)
		}
		cb(start, cs.i, res, err)
	}
}

// skipASCIIWhitespace skips the whitespace after a `\`-newline (except form
// feed), warning about multiple lines and unskipped Unicode whitespace.
func skipASCIIWhitespace(cs *chars, start int, cb func(start, end int, u unitResult, err EscapeError)) {
	rest := cs.s[cs.i:]
	n := 0
	for n < len(rest) {
		b := rest[n]
		if b != ' ' && b != '\t' && b != '\n' && b != '\r' {
			break
		}
		n++
	}
	end := start + 2 + n
	for i := range n {
		if rest[i] == '\n' {
			cb(start, end, unitResult{}, EscMultipleSkippedLinesWarning)
			break
		}
	}
	cs.i += n
	if cs.i < len(cs.s) {
		r, size := utf8.DecodeRuneInString(cs.s[cs.i:])
		if isRustWhitespaceChar(r) {
			cb(start, end+size, unitResult{}, EscUnskippedWhitespaceWarning)
		}
	}
}

// isRustWhitespaceChar is Rust's `char::is_whitespace` (White_Space).
func isRustWhitespaceChar(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\v', '\f', '\r':
		return true
	}
	if r < utf8.RuneSelf {
		return false
	}
	return unicode.Is(unicode.White_Space, r)
}

// UnescapeStr unescapes a string literal body, calling cb for each char or
// error with its byte range in src.
func UnescapeStr(src string, cb func(start, end int, c rune, err EscapeError)) {
	unescapeDouble(unitChar, src, func(s, e int, u unitResult, err EscapeError) { cb(s, e, u.c, err) })
}

// UnescapeByteStr unescapes a byte string literal body.
func UnescapeByteStr(src string, cb func(start, end int, b byte, err EscapeError)) {
	unescapeDouble(unitByte, src, func(s, e int, u unitResult, err EscapeError) { cb(s, e, u.b, err) })
}

// UnescapeCStr unescapes a C string literal body.
func UnescapeCStr(src string, cb func(start, end int, u MixedUnit, err EscapeError)) {
	unescapeDouble(unitCStr, src, func(s, e int, u unitResult, err EscapeError) {
		cb(s, e, MixedUnit{Char: u.c, HighByte: u.b, IsHigh: u.high}, err)
	})
}

// checkRaw validates a raw literal body: only bare CRs (and, per mode,
// non-ASCII or NUL chars) are errors.
func checkRaw(k unitKind, src string, cb func(start, end int, err EscapeError)) {
	for i, c := range src {
		end := i + utf8.RuneLen(c)
		if c == '\r' {
			cb(i, end, EscBareCarriageReturnInRawString)
			continue
		}
		if _, err := char2unit(k, c); err != EscNone {
			cb(i, end, err)
		}
	}
}

// CheckForErrors validates a literal body of the given mode, reporting only
// errors and warnings (rustc-literal-escaper's `check_for_errors`).
func CheckForErrors(src string, mode Mode, cb func(start, end int, err EscapeError)) {
	switch mode {
	case ModeChar, ModeByte:
		k := unitChar
		if mode == ModeByte {
			k = unitByte
		}
		if _, n, err := unescapeSingle(k, src); err != EscNone {
			cb(0, n, err)
		}
	case ModeStr, ModeByteStr, ModeCStr:
		k := unitChar
		switch mode {
		case ModeByteStr:
			k = unitByte
		case ModeCStr:
			k = unitCStr
		}
		if !needsUnescapeCheck(src, k) {
			return
		}
		unescapeDouble(k, src, func(s, e int, _ unitResult, err EscapeError) {
			if err != EscNone {
				cb(s, e, err)
			}
		})
	case ModeRawStr:
		if hasByte(src, '\r') {
			checkRaw(unitChar, src, cb)
		}
	case ModeRawByteStr:
		checkRaw(unitByte, src, cb)
	case ModeRawCStr:
		checkRaw(unitCStr, src, cb)
	}
}

// needsUnescapeCheck reports whether a double-quoted body contains
// anything that could produce an error: escapes, quotes, CRs, and for byte
// and C strings non-ASCII bytes or NULs.
func needsUnescapeCheck(src string, k unitKind) bool {
	for i := range len(src) {
		switch b := src[i]; {
		case b == '\\' || b == '"' || b == '\r':
			return true
		case b >= utf8.RuneSelf && k == unitByte:
			return true
		case b == 0 && k == unitCStr:
			return true
		}
	}
	return false
}

func hasByte(s string, b byte) bool { return strings.IndexByte(s, b) >= 0 }
