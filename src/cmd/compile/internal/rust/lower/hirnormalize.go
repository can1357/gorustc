package lower

import (
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"
)

// This file holds the normalization the differential tests of `-Zunpretty=hir`
// output use (here and in package resolve): it is not used by the compiler.

// lifetimeMark replaces lifetime tokens during normalization.
//
// NormalizeHir, isIdentByte, isCharLiteralAt, charLiteralEnd, lifetimeMark
// and lifetimeCleanups are copied verbatim into tests/runner/normalize.go
// (opHirEraseLifetimes): keep them in sync.
const lifetimeMark = "\x00"

var lifetimeCleanups = sync.OnceValue(func() []lifetimeCleanup {
	return []lifetimeCleanup{
		{regexp.MustCompile(`&\x00 `), "&"},
		{regexp.MustCompile(`:\s*\x00\s*\+\s*`), ": "},
		{regexp.MustCompile(`\s*\+\s*\x00`), ""},
		{regexp.MustCompile(`\x00(:\x00)+`), ""},            // 'b:'a predicates
		{regexp.MustCompile(`:\s*\x00(\s*\+\s*\x00)*`), ""}, // T: 'a predicates keep `T`
		{regexp.MustCompile(`\x00,\s*`), ""},
		{regexp.MustCompile(`,\s*\x00`), ""},
		{regexp.MustCompile(`\x00`), ""},
		{regexp.MustCompile(`<\s*,\s*`), "<"}, // rustc prints elided lifetime args as nothing: `Cow<, [i32]>`
		{regexp.MustCompile(`\bfor<> ?`), ""},
		{regexp.MustCompile(`<>`), ""},
		{regexp.MustCompile(`(:|\+|\bdyn)\s*for\s+([\w:])`), "$1 $2"}, // `for` of elided-only binders
		{regexp.MustCompile(`\bfor fn\(`), "fn("},
		{regexp.MustCompile(`,(\s*,)+`), ","},
		{regexp.MustCompile(`where\s*,`), "where"},
		{regexp.MustCompile(`,\s*([{;])`), " $1"},
		{regexp.MustCompile(`\s*where\s*([{;=])`), " $1"},
	}
})

type lifetimeCleanup struct {
	re   *regexp.Regexp
	with string
}

// NormalizeHir erases what this HIR cannot reproduce: lifetimes (HIR
// lifetimes are erased by design) and all whitespace (removing lifetimes
// changes line breaking), keeping labels, char literals and strings.
func NormalizeHir(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			// A string; raw strings (`r#"..."#`) end at `"` plus their hashes.
			hashes := 0
			for k := i - 1; k >= 0 && s[k] == '#'; k-- {
				hashes++
			}
			raw := i-hashes-1 >= 0 && s[i-hashes-1] == 'r'
			j := i + 1
			for j < len(s) {
				if raw {
					if s[j] == '"' && strings.HasPrefix(s[j+1:], strings.Repeat("#", hashes)) {
						j += hashes
						break
					}
				} else if s[j] == '\\' {
					j++
				} else if s[j] == '"' {
					break
				}
				j++
			}
			sb.WriteString(s[i:min(j+1, len(s))])
			i = j
		case c == '\'' && isCharLiteralAt(s, i):
			j := charLiteralEnd(s, i)
			sb.WriteString(s[i : j+1])
			i = j
		case c == '\'' && i+1 < len(s) && isIdentByte(s[i+1]):
			j := i + 1
			for j < len(s) && isIdentByte(s[j]) {
				j++
			}
			before := strings.TrimRight(s[:i], " ")
			after := s[j:]
			isLabel := strings.HasSuffix(before, "break") || strings.HasSuffix(before, "continue") ||
				strings.HasPrefix(after, ": loop") || strings.HasPrefix(after, ": {") ||
				strings.HasPrefix(after, ": unsafe {")
			if isLabel {
				sb.WriteString(s[i:j])
			} else {
				sb.WriteString(lifetimeMark)
			}
			i = j - 1
		default:
			sb.WriteByte(c)
		}
	}
	out := sb.String()
	for _, c := range lifetimeCleanups() {
		out = c.re.ReplaceAllString(out, c.with)
	}
	return strings.Join(strings.Fields(out), "")
}

// isCharLiteralAt reports whether the quote at s[i] starts a char literal:
// an escape sequence (backslash first) or a single character followed by a
// closing quote.
func isCharLiteralAt(s string, i int) bool {
	if i+1 >= len(s) {
		return false
	}
	if s[i+1] == '\\' {
		return true
	}
	_, size := utf8.DecodeRuneInString(s[i+1:])
	return i+1+size < len(s) && s[i+1+size] == '\''
}

// charLiteralEnd returns the index of the closing `'` of the char literal
// starting at s[i].
func charLiteralEnd(s string, i int) int {
	if s[i+1] != '\\' {
		_, size := utf8.DecodeRuneInString(s[i+1:])
		return i + 1 + size
	}
	j := i + 3 // skip the escaped character (it may be `'`)
	for j < len(s) && s[j] != '\'' {
		j++
	}
	return min(j, len(s)-1)
}

func isIdentByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}
