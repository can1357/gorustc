package syntax

import (
	"strings"
	"unicode/utf8"
)

// This file ports rustc_lexer: the low-level lexer that splits source text
// into raw tokens (kind + length) without interning, spans or errors.

// IsWhitespace reports whether c is Rust whitespace (Pattern_White_Space).
func IsWhitespace(c rune) bool {
	switch c {
	case '\n', '\v', '\f', '\r', '\u0085', '\u2028', '\u2029', '\u200E', '\u200F', '\t', ' ':
		return true
	}
	return false
}

func isHorizontalWhitespace(c rune) bool { return c == '\t' || c == ' ' }

// IsIDStart reports whether c can start an identifier (XID_Start or `_`).
func IsIDStart(c rune) bool {
	if c < utf8.RuneSelf {
		return c == '_' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
	}
	return xidLookup(xidTrieStart[:], c)
}

// IsIDContinue reports whether c can continue an identifier (XID_Continue).
func IsIDContinue(c rune) bool {
	if c < utf8.RuneSelf {
		return c == '_' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9')
	}
	return xidLookup(xidTrieContinue[:], c)
}

func xidLookup(t []uint8, c rune) bool {
	const chunk = 64
	i := int(c) / 8 / chunk
	var ch uint8
	if i < len(t) {
		ch = t[i]
	}
	offset := int(ch)*chunk/2 + int(c)/8%chunk
	return xidLeaf[offset]>>(uint(c)%8)&1 != 0
}

// IsIdent reports whether s is lexically an identifier.
func IsIdent(s string) bool {
	for i, c := range s {
		if i == 0 {
			if !IsIDStart(c) {
				return false
			}
		} else if !IsIDContinue(c) {
			return false
		}
	}
	return s != ""
}

type rawKind uint8

const (
	rawLineComment rawKind = iota
	rawBlockComment
	rawWhitespace
	rawFrontmatter
	rawIdent
	rawRawIdent
	rawForcedKeywordIdent
	rawUnknownPrefix
	rawUnknownPrefixLifetime
	rawRawLifetime
	rawGuardedStrPrefix
	rawLiteral
	rawLifetime
	rawPunct // single-character punctuation or delimiter, see rawToken.punct
	rawUnknown
	rawEOF
)

type rawLitKind uint8

const (
	rlInt rawLitKind = iota
	rlFloat
	rlChar
	rlByte
	rlStr
	rlByteStr
	rlCStr
	rlRawStr
	rlRawByteStr
	rlRawCStr
)

type rawStrErr uint8

const (
	rawStrOK rawStrErr = iota
	rawStrInvalidStarter
	rawStrNoTerminator
	rawStrTooManyDelimiters
)

// docStyle of a comment: none, outer, inner.
const (
	docNone int8 = iota
	docOuter
	docInner
)

type rawToken struct {
	kind  rawKind
	punct TokenKind // for rawPunct

	docStyle   int8 // comments
	terminated bool // block comments, quoted literals

	// literals
	lit           rawLitKind
	base          int
	emptyInt      bool
	emptyExponent bool
	nHashes       int // raw strings; valid when strErr == rawStrOK
	strErr        rawStrErr
	badChar       rune
	suffixStart   int

	// lifetimes: name starts with a digit
	startsWithNumber bool

	// frontmatter
	invalidPrecedingWhitespace bool
	invalidInfostring          bool

	start, end int
}

// cursor is rustc_lexer's Cursor over src; pos is a byte offset.
type cursor struct {
	src                string
	pos                int
	frontmatterAllowed bool
}

func (c *cursor) runeAt(i int) (rune, int) {
	if i >= len(c.src) {
		return 0, 0
	}
	if b := c.src[i]; b < utf8.RuneSelf {
		return rune(b), 1
	}
	return utf8.DecodeRuneInString(c.src[i:])
}

func (c *cursor) first() rune {
	r, _ := c.runeAt(c.pos)
	return r
}

func (c *cursor) second() rune {
	_, n := c.runeAt(c.pos)
	if n == 0 {
		return 0
	}
	r, _ := c.runeAt(c.pos + n)
	return r
}

func (c *cursor) third() rune {
	_, n := c.runeAt(c.pos)
	if n == 0 {
		return 0
	}
	_, m := c.runeAt(c.pos + n)
	if m == 0 {
		return 0
	}
	r, _ := c.runeAt(c.pos + n + m)
	return r
}

func (c *cursor) isEOF() bool { return c.pos >= len(c.src) }

func (c *cursor) bump() (rune, bool) {
	r, n := c.runeAt(c.pos)
	if n == 0 {
		return 0, false
	}
	c.pos += n
	return r, true
}

func (c *cursor) eatWhile(pred func(rune) bool) {
	for c.pos < len(c.src) {
		r, n := c.runeAt(c.pos)
		if !pred(r) {
			return
		}
		c.pos += n
	}
}

func (c *cursor) eatUntil(b byte) {
	if i := strings.IndexByte(c.src[c.pos:], b); i >= 0 {
		c.pos += i
	} else {
		c.pos = len(c.src)
	}
}

// advanceToken lexes the next raw token.
func (c *cursor) advanceToken() rawToken {
	var t rawToken
	c.advanceTokenInto(&t)
	return t
}

// advanceTokenInto lexes the next raw token into *t.
func (c *cursor) advanceTokenInto(t *rawToken) {
	*t = rawToken{start: c.pos}
	first, ok := c.bump()
	if !ok {
		t.kind = rawEOF
		t.end = c.pos
		return
	}
	switch {
	case c.frontmatterAllowed && IsWhitespace(first):
		last := first
		for IsWhitespace(c.first()) && !c.isEOF() {
			last, _ = c.bump()
		}
		if last != '\n' && strings.HasPrefix(c.src[c.pos:], "---") {
			c.bump()
			c.frontmatter(t, true)
		} else {
			t.kind = rawWhitespace
		}
	case first == '-' && c.frontmatterAllowed && strings.HasPrefix(c.src[c.pos:], "--"):
		c.frontmatter(t, false)
	case first == '/':
		switch c.first() {
		case '/':
			c.lineComment(t)
		case '*':
			c.blockComment(t)
		default:
			t.kind, t.punct = rawPunct, TokSlash
		}
	case IsWhitespace(first):
		c.eatWhitespace()
		t.kind = rawWhitespace
	case first == 'r':
		f, s := c.first(), c.second()
		switch {
		case f == '#' && IsIDStart(s):
			c.bump()
			c.eatIdentifier()
			t.kind = rawRawIdent
		case f == '#' || f == '"':
			c.rawDoubleQuotedString(t)
			t.suffixStart = c.pos
			if t.strErr == rawStrOK {
				c.eatIdentifier()
			}
			t.kind, t.lit = rawLiteral, rlRawStr
		default:
			c.identOrUnknownPrefix(t)
		}
	case first == 'k':
		if c.first() == '#' && IsIDStart(c.second()) {
			c.bump()
			c.eatIdentifier()
			t.kind = rawForcedKeywordIdent
		} else {
			c.identOrUnknownPrefix(t)
		}
	case first == 'b':
		c.cOrByteString(t, rlByteStr, rlRawByteStr, true)
	case first == 'c':
		c.cOrByteString(t, rlCStr, rlRawCStr, false)
	case IsIDStart(first):
		c.identOrUnknownPrefix(t)
	case '0' <= first && first <= '9':
		c.number(t, first)
		t.suffixStart = c.pos
		c.eatIdentifier()
		t.kind = rawLiteral
	case first == '#' && (c.first() == '"' || c.first() == '#'):
		c.bump()
		t.kind = rawGuardedStrPrefix
	case first == '\'':
		c.lifetimeOrChar(t)
	case first == '"':
		t.terminated = c.doubleQuotedString()
		t.suffixStart = c.pos
		if t.terminated {
			c.eatIdentifier()
		}
		t.kind, t.lit = rawLiteral, rlStr
	default:
		if k, ok := singleCharToken(first); ok {
			t.kind, t.punct = rawPunct, k
		} else {
			t.kind = rawUnknown
		}
	}
	if c.frontmatterAllowed && t.kind != rawWhitespace {
		c.frontmatterAllowed = false
	}
	t.end = c.pos
}

func singleCharToken(c rune) (TokenKind, bool) {
	switch c {
	case ';':
		return TokSemi, true
	case ',':
		return TokComma, true
	case '.':
		return TokDot, true
	case '(':
		return TokOpenParen, true
	case ')':
		return TokCloseParen, true
	case '{':
		return TokOpenBrace, true
	case '}':
		return TokCloseBrace, true
	case '[':
		return TokOpenBracket, true
	case ']':
		return TokCloseBracket, true
	case '@':
		return TokAt, true
	case '#':
		return TokPound, true
	case '~':
		return TokTilde, true
	case '?':
		return TokQuestion, true
	case ':':
		return TokColon, true
	case '$':
		return TokDollar, true
	case '=':
		return TokEq, true
	case '!':
		return TokBang, true
	case '<':
		return TokLt, true
	case '>':
		return TokGt, true
	case '-':
		return TokMinus, true
	case '&':
		return TokAnd, true
	case '|':
		return TokOr, true
	case '+':
		return TokPlus, true
	case '*':
		return TokStar, true
	case '^':
		return TokCaret, true
	case '%':
		return TokPercent, true
	}
	return 0, false
}

// frontmatter eats the rest of a frontmatter block after its first `-`.
// An unclosed block is consumed to the end of input.
func (c *cursor) frontmatter(t *rawToken, invalidWS bool) {
	t.kind = rawFrontmatter
	t.invalidPrecedingWhitespace = invalidWS
	pos := c.pos
	c.eatWhile(func(r rune) bool { return r == '-' })
	lengthOpening := c.pos - pos + 1
	c.eatWhile(func(r rune) bool { return r != '\n' && isHorizontalWhitespace(r) })
	if IsIDStart(c.first()) {
		c.bump()
		c.eatWhile(func(r rune) bool { return IsIDContinue(r) || r == '-' || r == '.' })
	}
	c.eatWhile(func(r rune) bool { return r != '\n' && isHorizontalWhitespace(r) })
	t.invalidInfostring = c.first() != '\n'
	pattern := "\n" + strings.Repeat("-", lengthOpening)
	if i := strings.Index(c.src[c.pos:], pattern); i >= 0 {
		c.pos += i + len(pattern)
		c.eatUntil('\n')
		t.terminated = true
		return
	}
	c.pos = len(c.src)
}

func (c *cursor) lineComment(t *rawToken) {
	c.bump()
	t.kind = rawLineComment
	switch c.first() {
	case '!':
		t.docStyle = docInner
	case '/':
		if c.second() != '/' {
			t.docStyle = docOuter
		}
	}
	c.eatUntil('\n')
}

func (c *cursor) blockComment(t *rawToken) {
	c.bump()
	t.kind = rawBlockComment
	switch c.first() {
	case '!':
		t.docStyle = docInner
	case '*':
		if s := c.second(); s != '*' && s != '/' {
			t.docStyle = docOuter
		}
	}
	depth := 1
	src := c.src
	for c.pos < len(src) {
		b := src[c.pos]
		c.pos++
		switch {
		case b == '/' && c.pos < len(src) && src[c.pos] == '*':
			c.pos++
			depth++
		case b == '*' && c.pos < len(src) && src[c.pos] == '/':
			c.pos++
			depth--
			if depth == 0 {
				t.terminated = true
				return
			}
		}
	}
}

func (c *cursor) identOrUnknownPrefix(t *rawToken) {
	c.eatIDContinue()
	switch c.first() {
	case '#', '"', '\'':
		t.kind = rawUnknownPrefix
	default:
		t.kind = rawIdent
	}
}

func (c *cursor) cOrByteString(t *rawToken, kind, rawKind rawLitKind, singleQuoted bool) {
	f, s := c.first(), c.second()
	switch {
	case f == '\'' && singleQuoted:
		c.bump()
		t.terminated = c.singleQuotedString()
		t.suffixStart = c.pos
		if t.terminated {
			c.eatIdentifier()
		}
		t.kind, t.lit = rawLiteral, rlByte
	case f == '"':
		c.bump()
		t.terminated = c.doubleQuotedString()
		t.suffixStart = c.pos
		if t.terminated {
			c.eatIdentifier()
		}
		t.kind, t.lit = rawLiteral, kind
	case f == 'r' && (s == '"' || s == '#'):
		c.bump()
		c.rawDoubleQuotedString(t)
		t.suffixStart = c.pos
		if t.strErr == rawStrOK {
			c.eatIdentifier()
		}
		t.kind, t.lit = rawLiteral, rawKind
	default:
		c.identOrUnknownPrefix(t)
	}
}

func (c *cursor) number(t *rawToken, firstDigit rune) {
	t.lit = rlInt
	t.base = 10
	if firstDigit == '0' {
		switch c.first() {
		case 'b':
			t.base = 2
			c.bump()
			if !c.eatDecimalDigits() {
				t.emptyInt = true
				return
			}
		case 'o':
			t.base = 8
			c.bump()
			if !c.eatDecimalDigits() {
				t.emptyInt = true
				return
			}
		case 'x':
			t.base = 16
			c.bump()
			if !c.eatHexadecimalDigits() {
				t.emptyInt = true
				return
			}
		case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9', '_':
			c.eatDecimalDigits()
		case '.', 'e', 'E':
		default:
			return
		}
	} else {
		c.eatDecimalDigits()
	}
	switch f := c.first(); {
	case f == '.' && c.second() != '.' && !IsIDStart(c.second()):
		c.bump()
		t.lit = rlFloat
		if f := c.first(); '0' <= f && f <= '9' {
			c.eatDecimalDigits()
			if f := c.first(); f == 'e' || f == 'E' {
				c.bump()
				t.emptyExponent = !c.eatFloatExponent()
			}
		}
	case f == 'e' || f == 'E':
		c.bump()
		t.lit = rlFloat
		t.emptyExponent = !c.eatFloatExponent()
	}
}

func (c *cursor) lifetimeOrChar(t *rawToken) {
	invalid := false
	canBeLifetime := false
	if c.second() != '\'' {
		f := c.first()
		invalid = '0' <= f && f <= '9'
		canBeLifetime = IsIDStart(f) || invalid
	}
	if !canBeLifetime {
		t.terminated = c.singleQuotedString()
		t.suffixStart = c.pos
		if t.terminated {
			c.eatIdentifier()
		}
		t.kind, t.lit = rawLiteral, rlChar
		return
	}
	if c.first() == 'r' && c.second() == '#' && IsIDStart(c.third()) {
		c.bump()
		c.bump()
		c.bump()
		c.eatWhile(IsIDContinue)
		t.kind = rawRawLifetime
		return
	}
	startsWithNumber := '0' <= c.first() && c.first() <= '9'
	c.bump()
	c.eatWhile(IsIDContinue)
	switch c.first() {
	case '\'':
		c.bump()
		t.kind, t.lit, t.terminated = rawLiteral, rlChar, true
		t.suffixStart = c.pos
	case '#':
		if !startsWithNumber {
			t.kind = rawUnknownPrefixLifetime
			return
		}
		fallthrough
	default:
		t.kind = rawLifetime
		t.startsWithNumber = invalid
	}
}

func (c *cursor) singleQuotedString() bool {
	if c.second() == '\'' && c.first() != '\\' {
		c.bump()
		c.bump()
		return true
	}
	for {
		switch f := c.first(); {
		case f == '\'':
			c.bump()
			return true
		case f == '/':
			return false
		case f == '\n' && c.second() != '\'':
			return false
		case f == 0 && c.isEOF():
			return false
		case f == '\\':
			c.bump()
			c.bump()
		default:
			c.bump()
		}
	}
}

func (c *cursor) doubleQuotedString() bool {
	src := c.src
	for c.pos < len(src) {
		b := src[c.pos]
		c.pos++
		switch b {
		case '"':
			return true
		case '\\':
			if c.pos < len(src) && (src[c.pos] == '\\' || src[c.pos] == '"') {
				c.pos++
			}
		}
	}
	return false
}

// guardedDoubleQuotedString lexes `#"..."#`-style reserved syntax after
// the cursor was positioned at the first `#`. It returns false if no `"`
// follows the `#`s.
func (c *cursor) guardedDoubleQuotedString() (nHashes int, terminated, ok bool) {
	for c.first() == '#' {
		nHashes++
		c.bump()
	}
	if c.first() != '"' {
		return 0, false, false
	}
	c.bump()
	if !c.doubleQuotedString() {
		return nHashes, false, true
	}
	for n := 0; c.first() == '#' && n < nHashes; n++ {
		c.bump()
	}
	c.eatIdentifier()
	return nHashes, true, true
}

func (c *cursor) rawDoubleQuotedString(t *rawToken) {
	n, err := c.rawStringUnvalidated()
	if err == rawStrOK && n > 255 {
		err = rawStrTooManyDelimiters
	}
	t.nHashes, t.strErr = n, err
}

func (c *cursor) rawStringUnvalidated() (int, rawStrErr) {
	nStart := 0
	for c.first() == '#' {
		nStart++
		c.bump()
	}
	if r, ok := c.bump(); !ok || r != '"' {
		return nStart, rawStrInvalidStarter
	}
	for {
		c.eatUntil('"')
		if c.isEOF() {
			return nStart, rawStrNoTerminator
		}
		c.bump()
		nEnd := 0
		for c.first() == '#' && nEnd < nStart {
			nEnd++
			c.bump()
		}
		if nEnd == nStart {
			return nStart, rawStrOK
		}
	}
}

func (c *cursor) eatDecimalDigits() bool {
	has := false
	for c.pos < len(c.src) {
		b := c.src[c.pos]
		if b == '_' {
			c.pos++
		} else if '0' <= b && b <= '9' {
			has = true
			c.pos++
		} else {
			break
		}
	}
	return has
}

func (c *cursor) eatHexadecimalDigits() bool {
	has := false
	for c.pos < len(c.src) {
		b := c.src[c.pos]
		switch {
		case b == '_':
			c.pos++
		case '0' <= b && b <= '9', 'a' <= b && b <= 'f', 'A' <= b && b <= 'F':
			has = true
			c.pos++
		default:
			return has
		}
	}
	return has
}

func (c *cursor) eatFloatExponent() bool {
	if f := c.first(); f == '-' || f == '+' {
		c.bump()
	}
	return c.eatDecimalDigits()
}

// eatIdentifier eats an identifier (or literal suffix); succeeds on `_`.
func (c *cursor) eatIdentifier() {
	if !IsIDStart(c.first()) {
		return
	}
	c.bump()
	c.eatIDContinue()
}

// asciiIDContinue marks the ASCII bytes that continue an identifier.
var asciiIDContinue = func() (t [256]bool) {
	for b := range 128 {
		t[b] = b == '_' || 'a' <= b && b <= 'z' || 'A' <= b && b <= 'Z' || '0' <= b && b <= '9'
	}
	return
}()

// eatIDContinue eats XID_Continue characters, with an ASCII fast path.
func (c *cursor) eatIDContinue() {
	src, i := c.src, c.pos
	for i < len(src) && asciiIDContinue[src[i]] {
		i++
	}
	c.pos = i
	if i < len(src) && src[i] >= utf8.RuneSelf {
		c.eatWhile(IsIDContinue)
	}
}

// eatWhitespace eats Rust whitespace, with an ASCII fast path.
func (c *cursor) eatWhitespace() {
	src, i := c.src, c.pos
	for i < len(src) {
		switch src[i] {
		case ' ', '\t', '\n', '\r', '\v', '\f':
			i++
			continue
		}
		break
	}
	c.pos = i
	if i < len(src) && src[i] >= utf8.RuneSelf {
		c.eatWhile(IsWhitespace)
	}
}

// stripShebang returns the length of a leading shebang line (rustc_lexer's
// `strip_shebang`): `#!` not followed (after whitespace and non-doc
// comments) by `[`.
func stripShebang(input string) (int, bool) {
	if !strings.HasPrefix(input, "#!") {
		return 0, false
	}
	tail := input[2:]
	c := cursor{src: tail}
	for {
		t := c.advanceToken()
		switch {
		case t.kind == rawWhitespace,
			t.kind == rawLineComment && t.docStyle == docNone,
			t.kind == rawBlockComment && t.docStyle == docNone:
			continue
		case t.kind == rawPunct && t.punct == TokOpenBracket:
			return 0, false
		}
		break
	}
	line := tail
	if i := strings.IndexByte(tail, '\n'); i >= 0 {
		line = tail[:i]
	}
	return 2 + len(line), true
}
