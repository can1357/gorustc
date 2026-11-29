package syntax

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
	"unsafe"

	"cmd/compile/internal/rust/base"

	"golang.org/x/text/unicode/norm"
)

// This file ports rustc_parse::lexer: cooking raw tokens into tokens
// (interning, validation, edition-dependent splitting), gluing adjacent
// punctuation and building token trees.

// LexError is a lexing error with its location. Lexing stops at the first
// error (no recovery).
type LexError struct {
	Span base.Span
	Msg  string
}

func (e *LexError) Error() string { return e.Msg }

// StripTokens says what is stripped before lexing.
type StripTokens uint8

const (
	// StripShebangAndFrontmatter strips a shebang line and a frontmatter
	// block, as for source files.
	StripShebangAndFrontmatter StripTokens = iota
	// StripShebang strips a shebang line only.
	StripShebang
	// StripNothing lexes the text as is.
	StripNothing
)

// LexOptions configure [Lex].
type LexOptions struct {
	// Edition decides edition-dependent lexing (reserved prefixes, `k#`,
	// C strings, raw lifetimes, guarded strings).
	Edition base.Edition
	Strip   StripTokens
	// OverrideSpan, when HasOverride is set, is given to every token
	// instead of its source position (as rustc does for proc-macro
	// `TokenStream::from_str`).
	OverrideSpan base.Span
	HasOverride  bool
}

// LexFile lexes a whole source file into token trees, with spans as global
// positions of f.
func LexFile(f *base.SourceFile) (TokenStream, error) {
	src := ""
	if len(f.Src) > 0 {
		src = unsafe.String(unsafe.SliceData(f.Src), len(f.Src))
	}
	return lex(src, f.Start, LexOptions{Edition: f.Edition, Strip: StripShebangAndFrontmatter}, true)
}

// Lex lexes src, whose first byte is at global position start, into token
// trees. As rustc's source map does, a leading byte order mark is skipped
// and CRLF line endings are treated as LF (spans still refer to the
// original bytes).
func Lex(src string, start base.Pos, opts LexOptions) (ts TokenStream, err error) {
	return lex(src, start, opts, false)
}

// lex is Lex; retained tells whether src lives as long as the process.
func lex(src string, start base.Pos, opts LexOptions, retained bool) (ts TokenStream, err error) {
	l := &lexer{ed: opts.Edition, override: opts.OverrideSpan, hasOverride: opts.HasOverride, retained: retained}
	defer func() {
		if r := recover(); r != nil {
			le, ok := r.(*LexError)
			if !ok {
				panic(r)
			}
			ts, err = TokenStream{}, le
		}
	}()
	if !utf8.ValidString(src) {
		i := 0
		for i < len(src) {
			r, n := utf8.DecodeRuneInString(src[i:])
			if r == utf8.RuneError && n == 1 {
				break
			}
			i += n
		}
		sp := base.Span{Lo: start + base.Pos(i), Hi: start + base.Pos(i+1)}
		return TokenStream{}, &LexError{Span: sp, Msg: "stream did not contain valid UTF-8"}
	}
	if strings.HasPrefix(src, "\uFEFF") {
		src = src[3:]
		start += 3
	}
	l.start = start
	if strings.Contains(src, "\r\n") {
		src = l.normalizeNewlines(src)
		l.retained = false
	}
	l.src = src
	l.c.src = src
	l.syms = make(symCache, min(len(src)/64, 4096))
	l.arenaChunk = min(max(len(src)/16, 64), 1<<20)
	if opts.Strip != StripNothing {
		if n, ok := stripShebang(src); ok {
			l.c.pos = n
		}
	}
	l.c.frontmatterAllowed = opts.Strip == StripShebangAndFrontmatter
	_, trees := l.lexTokenTrees(false)
	return NewTokenStream(trees), nil
}

// normalizeNewlines removes the CR of every CRLF and records where.
func (l *lexer) normalizeNewlines(src string) string {
	var sb strings.Builder
	sb.Grow(len(src))
	for {
		i := strings.Index(src, "\r\n")
		if i < 0 {
			sb.WriteString(src)
			break
		}
		sb.WriteString(src[:i])
		l.crs = append(l.crs, sb.Len())
		src = src[i+1:]
	}
	return sb.String()
}

type lexer struct {
	c           cursor
	src         string
	start       base.Pos
	ed          base.Edition
	override    base.Span
	hasOverride bool
	// crs holds, for each removed CR, the normalized offset of the LF that
	// followed it.
	crs []int

	token Token    // current token of the tree builder
	raw   rawToken // scratch raw token

	scratch []TokenTree // pending token trees of open groups
	arena   []TokenTree // storage for finished groups
	// arenaChunk is the size of arena allocations: an estimate of the
	// file's token count for the first, then a fixed size.
	arenaChunk int
	// arenaTrees counts the trees stored in the arena so far.
	arenaTrees int
	groups     []Delimited

	// syms caches the symbols of this lexer's identifiers and literals.
	syms symCache
	// retained is set when src lives as long as the process (a source
	// file in the source map), so symbols may point into it.
	retained bool
}

// sym interns s.
func (l *lexer) sym(s string) Symbol { return l.syms.intern(s, !l.retained) }

func (l *lexer) mapPos(p int, end bool) base.Pos {
	n := p
	if l.crs != nil {
		k := sort.SearchInts(l.crs, p)
		if !end && k < len(l.crs) && l.crs[k] == p {
			k++
		}
		n += k
	}
	return l.start + base.Pos(n)
}

func (l *lexer) mkSp(lo, hi int) base.Span {
	if l.hasOverride {
		return l.override
	}
	return base.Span{Lo: l.mapPos(lo, false), Hi: l.mapPos(hi, true)}
}

func (l *lexer) errorf(lo, hi int, format string, args ...any) {
	panic(&LexError{Span: l.mkSp(lo, hi), Msg: fmt.Sprintf(format, args...)})
}

// nfcNormalize returns s in Unicode NFC.
func nfcNormalize(s string) string {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			if norm.NFC.IsNormalString(s) {
				return s
			}
			return norm.NFC.String(s)
		}
	}
	return s
}

func (l *lexer) ident(start int) Token {
	return Token{Kind: TokIdent, a: uint8(IdentNormal), sym: l.sym(nfcNormalize(l.src[start:l.c.pos])), Span: l.mkSp(start, l.c.pos)}
}

// nextTokenFromCursor returns the next cooked token and whether it was
// preceded by whitespace or a non-doc comment.
func (l *lexer) nextTokenFromCursor() (Token, bool) {
	ws := false
	t := &l.raw
	for {
		l.c.advanceTokenInto(t)
		start := t.start
		switch t.kind {
		case rawLineComment:
			if t.docStyle == docNone {
				ws = true
				continue
			}
			return l.cookDocComment(start, start+3, l.c.pos, CommentLine, t.docStyle), ws
		case rawBlockComment:
			if !t.terminated {
				if t.docStyle != docNone {
					l.errorf(start, l.c.pos, "unterminated block doc-comment")
				}
				l.errorf(start, l.c.pos, "unterminated block comment")
			}
			if t.docStyle == docNone {
				ws = true
				continue
			}
			return l.cookDocComment(start, start+3, l.c.pos-2, CommentBlock, t.docStyle), ws
		case rawFrontmatter:
			l.validateFrontmatter(t)
			ws = true
			continue
		case rawWhitespace:
			ws = true
			continue
		case rawIdent:
			return l.ident(start), ws
		case rawRawIdent:
			sym := nfcNormalize(l.src[start+2 : l.c.pos])
			if !CanBeRaw(sym) {
				l.errorf(start, l.c.pos, "`%s` cannot be a raw identifier", sym)
			}
			return Token{Kind: TokIdent, a: uint8(IdentRaw), sym: l.sym(sym), Span: l.mkSp(start, l.c.pos)}, ws
		case rawForcedKeywordIdent:
			if l.ed >= base.Edition2021 {
				sym := nfcNormalize(l.src[start+2 : l.c.pos])
				return Token{Kind: TokIdent, a: uint8(IdentForcedKeyword), sym: l.sym(sym), Span: l.mkSp(start, l.c.pos)}, ws
			}
			l.resetTo(start + 1)
			return l.ident(start), ws
		case rawUnknownPrefix:
			l.reportUnknownPrefix(start)
			return l.ident(start), ws
		case rawUnknownPrefixLifetime:
			l.reportUnknownPrefix(start)
			return Token{Kind: TokLifetime, a: uint8(IdentNormal), sym: l.sym(l.src[start:l.c.pos]), Span: l.mkSp(start, l.c.pos)}, ws
		case rawGuardedStrPrefix:
			return l.guardedStr(start), ws
		case rawLiteral:
			if (t.lit == rlCStr || t.lit == rlRawCStr) && l.ed < base.Edition2021 {
				n := 1
				if t.lit == rlRawCStr {
					n = 2
				}
				l.resetTo(start + n)
				return l.ident(start), ws
			}
			return l.cookLiteral(t), ws
		case rawLifetime:
			name := nfcNormalize(l.src[start:l.c.pos])
			if t.startsWithNumber && len(name) > 1 && '0' <= name[1] && name[1] <= '9' {
				l.errorf(start, l.c.pos, "lifetimes cannot start with a number: `%s`", name)
			}
			return Token{Kind: TokLifetime, a: uint8(IdentNormal), sym: l.sym(name), Span: l.mkSp(start, l.c.pos)}, ws
		case rawRawLifetime:
			identStart := start + 3
			if l.ed >= base.Edition2021 {
				if strings.HasPrefix(l.src[l.c.pos:], "'") {
					l.errorf(start, l.c.pos+1, "character literal may only contain one codepoint")
				}
				name := l.src[identStart:l.c.pos]
				if !CanBeRaw(name) {
					l.errorf(start, l.c.pos, "`%s` cannot be a raw lifetime", name)
				}
				return Token{Kind: TokLifetime, a: uint8(IdentRaw), sym: l.sym(nfcNormalize("'" + name)), Span: l.mkSp(start, l.c.pos)}, ws
			}
			l.resetTo(start + 2)
			return Token{Kind: TokLifetime, a: uint8(IdentNormal), sym: l.sym(nfcNormalize(l.src[start:l.c.pos])), Span: l.mkSp(start, l.c.pos)}, ws
		case rawPunct:
			return Token{Kind: t.punct, Span: l.mkSp(start, l.c.pos)}, ws
		case rawUnknown:
			r, _ := utf8.DecodeRuneInString(l.src[start:])
			l.errorf(start, l.c.pos, "unknown start of token: %s", escapedChar(r))
		case rawEOF:
			return Token{Kind: TokEOF, Span: l.mkSp(start, start)}, ws
		}
		base.Bugf("lexer: raw token kind %d", t.kind)
	}
}

// resetTo restarts raw lexing at pos (after an edition-dependent split).
func (l *lexer) resetTo(pos int) {
	l.c.pos = pos
	l.c.frontmatterAllowed = false
}

func escapedChar(r rune) string {
	if r >= 0x20 && r < 0x7f {
		return string(r)
	}
	return EscapeCharSymbol(r)
}

func (l *lexer) cookDocComment(start, contentStart, contentEnd int, kind CommentKind, style int8) Token {
	content := l.src[contentStart:contentEnd]
	if i := strings.IndexByte(content, '\r'); i >= 0 {
		if kind == CommentBlock {
			l.errorf(contentStart+i, contentStart+i+1, "bare CR not allowed in block doc-comment")
		}
		l.errorf(contentStart+i, contentStart+i+1, "bare CR not allowed in doc-comment")
	}
	as := AttrOuter
	if style == docInner {
		as = AttrInner
	}
	return Token{Kind: TokDocComment, a: uint8(kind), b: uint8(as), sym: l.sym(content), Span: l.mkSp(start, l.c.pos)}
}

// reportUnknownPrefix rejects `foo#`, `foo"`, `foo'` prefixes in edition
// 2021 and later; earlier editions lex them as separate tokens.
func (l *lexer) reportUnknownPrefix(start int) {
	if l.ed >= base.Edition2021 {
		l.errorf(start, l.c.pos, "prefix `%s` is unknown", l.src[start:l.c.pos])
	}
}

// guardedStr handles `#"` and `##`: reserved (an error) in edition 2024,
// a `#` token before.
func (l *lexer) guardedStr(start int) Token {
	if l.ed >= base.Edition2024 {
		c := cursor{src: l.src, pos: start}
		_, terminated, ok := c.guardedDoubleQuotedString()
		switch {
		case ok && !terminated:
			l.errorf(start, c.pos, "unterminated double quote string")
		case ok:
			l.errorf(start, c.pos, "invalid string literal")
		}
		l.errorf(start, start+2, "reserved multi-hash token is forbidden")
	}
	l.resetTo(start + 1)
	return Token{Kind: TokPound, Span: l.mkSp(start, start+1)}
}

func (l *lexer) validateFrontmatter(t *rawToken) {
	start := t.start
	s := l.src[start:l.c.pos]
	realStart := strings.Index(s, "---")
	if t.invalidPrecedingWhitespace {
		l.errorf(start, start+realStart+3, "invalid preceding whitespace for frontmatter opening")
	}
	if !t.terminated {
		l.errorf(start+realStart, l.c.pos, "unclosed frontmatter")
	}
	realS := s[realStart:]
	within := strings.TrimLeft(realS, "-")
	lenOpening := len(realS) - len(within)
	lineEnd := strings.IndexByte(realS, '\n')
	if lineEnd < 0 {
		lineEnd = len(realS)
	}
	if t.invalidInfostring {
		l.errorf(start+realStart+lenOpening, start+realStart+lineEnd, "invalid infostring for frontmatter")
	}
	lastLineStart := lineEnd
	if i := strings.LastIndexByte(realS, '\n'); i >= 0 {
		lastLineStart = i + 1
	}
	content := realS[lineEnd:lastLineStart]
	if i := strings.IndexByte(content, '\r'); i >= 0 {
		p := start + realStart + lineEnd + i
		l.errorf(p, p+1, "bare CR not allowed in frontmatter")
	}
	lastLine := realS[lastLineStart:]
	trimmed := strings.TrimLeft(lastLine, " \t")
	if !strings.HasPrefix(trimmed, "---") {
		l.errorf(start+realStart, l.c.pos, "unclosed frontmatter")
	}
	if len(trimmed) != len(lastLine) {
		l.errorf(start+realStart+lastLineStart, l.c.pos, "invalid preceding whitespace for frontmatter close")
	}
	rest := strings.TrimLeft(trimmed, "-")
	lenClose := len(trimmed) - len(rest)
	if lenClose != lenOpening {
		l.errorf(start+realStart, l.c.pos, "frontmatter close does not match the opening")
	}
	if lenOpening > 255 {
		l.errorf(start+realStart, l.c.pos, "too many `-` symbols: frontmatter openings may be delimited by up to 255 `-` symbols, but found %d", lenOpening)
	}
	if strings.Trim(rest, " \t") != "" {
		l.errorf(start+realStart+lastLineStart, l.c.pos, "extra characters after frontmatter close are not allowed")
	}
}

func (l *lexer) cookLiteral(t *rawToken) Token {
	start, end := t.start, t.suffixStart
	var kind LitKind
	var n uint8
	var symLo, symHi int // symbol bounds in src
	switch t.lit {
	case rlChar:
		if !t.terminated {
			l.errorf(start, end, "unterminated character literal")
		}
		kind = LitChar
		symLo, symHi = l.cookQuoted(ModeChar, start, end, 1, 1)
	case rlByte:
		if !t.terminated {
			l.errorf(start+1, end, "unterminated byte constant")
		}
		kind = LitByte
		symLo, symHi = l.cookQuoted(ModeByte, start, end, 2, 1)
	case rlStr:
		if !t.terminated {
			l.errorf(start, end, "unterminated double quote string")
		}
		kind = LitStr
		symLo, symHi = l.cookQuoted(ModeStr, start, end, 1, 1)
	case rlByteStr:
		if !t.terminated {
			l.errorf(start+1, end, "unterminated double quote byte string")
		}
		kind = LitByteStr
		symLo, symHi = l.cookQuoted(ModeByteStr, start, end, 2, 1)
	case rlCStr:
		if !t.terminated {
			l.errorf(start+1, end, "unterminated C string")
		}
		kind = LitCStr
		symLo, symHi = l.cookQuoted(ModeCStr, start, end, 2, 1)
	case rlRawStr, rlRawByteStr, rlRawCStr:
		prefix := 1
		mode, k := ModeRawStr, LitStrRaw
		switch t.lit {
		case rlRawByteStr:
			prefix, mode, k = 2, ModeRawByteStr, LitByteStrRaw
		case rlRawCStr:
			prefix, mode, k = 2, ModeRawCStr, LitCStrRaw
		}
		switch t.strErr {
		case rawStrInvalidStarter:
			l.errorf(start, l.c.pos, "found invalid character; only `#` is allowed in raw string delimitation")
		case rawStrNoTerminator:
			l.errorf(start, start, "unterminated raw string")
		case rawStrTooManyDelimiters:
			l.errorf(start, l.c.pos, "too many `#` symbols: raw strings may be delimited by up to 255 `#` symbols, but found %d", t.nHashes)
		}
		kind, n = k, uint8(t.nHashes)
		symLo, symHi = l.cookQuoted(mode, start, end, prefix+1+t.nHashes, 1+t.nHashes)
	case rlInt:
		kind = LitInteger
		if t.emptyInt {
			l.errorf(start, end, "no valid digits found for number")
		}
		if t.base == 2 || t.base == 8 {
			for i, c := range l.src[start+2 : end] {
				if c != '_' && !(c >= '0' && c < '0'+rune(t.base)) {
					p := start + 2 + i
					l.errorf(p, p+utf8.RuneLen(c), "invalid digit for a base %d literal", t.base)
				}
			}
		}
		symLo, symHi = start, end
	case rlFloat:
		kind = LitFloat
		if t.emptyExponent {
			l.errorf(start, l.c.pos, "expected at least one digit in exponent")
		}
		if t.base != 10 {
			l.errorf(start, end, "%s float literal is not supported", baseName(t.base))
		}
		symLo, symHi = start, end
	}
	suffixLen := l.c.pos - end
	if suffixLen > 0 {
		if l.src[end:l.c.pos] == "_" {
			l.errorf(end, l.c.pos, "underscore literal suffix is not allowed")
		}
		if suffixLen > 255 {
			l.errorf(end, l.c.pos, "literal suffix longer than 255 bytes is not supported")
		}
	}
	sp := l.mkSp(start, l.c.pos)
	if suffixLen == 0 {
		return newLitTokenPacked(kind, n, l.sym(l.src[symLo:symHi]), 0, sp)
	}
	if symHi == end {
		return newLitTokenPacked(kind, n, l.sym(l.src[symLo:l.c.pos]), suffixLen, sp)
	}
	return newLitTokenPacked(kind, n, l.sym(l.src[symLo:symHi]+l.src[end:l.c.pos]), suffixLen, sp)
}

// cookQuoted validates the body of a quoted literal and returns its bounds.
func (l *lexer) cookQuoted(mode Mode, start, end, prefixLen, postfixLen int) (int, int) {
	lo, hi := start+prefixLen, end-postfixLen
	CheckForErrors(l.src[lo:hi], mode, func(s, e int, err EscapeError) {
		if err.IsFatal() {
			l.errorf(lo+s, lo+e, "%s", err)
		}
	})
	return lo, hi
}

// lexTokenTrees lexes token trees until the closing delimiter of the
// current group (isDelimited) or EOF. It returns the spacing of the
// opening delimiter and the trees.
func (l *lexer) lexTokenTrees(isDelimited bool) (Spacing, []TokenTree) {
	openSpacing := l.bumpMinimal()
	mark := len(l.scratch)
	for {
		switch k := l.token.Kind; {
		case k == TokOpenParen || k == TokOpenBrace || k == TokOpenBracket:
			tt := l.lexTokenTreeOpenDelim()
			l.scratch = append(l.scratch, tt)
		case k == TokCloseParen || k == TokCloseBrace || k == TokCloseBracket:
			if !isDelimited {
				sp := l.token.Span
				panic(&LexError{Span: sp, Msg: fmt.Sprintf("unexpected closing delimiter: `%s`", TokenKindString(l.token))})
			}
			return openSpacing, l.finishGroup(mark)
		case k == TokEOF:
			if isDelimited {
				panic(&LexError{Span: l.token.Span, Msg: "this file contains an unclosed delimiter"})
			}
			return openSpacing, l.finishGroup(mark)
		default:
			l.pushBump()
		}
	}
}

func (l *lexer) lexTokenTreeOpenDelim() TokenTree {
	open, _ := l.token.OpenDelim()
	preSpan := l.token.Span
	openSpacing, tts := l.lexTokenTrees(true)
	closeDelim, _ := l.token.CloseDelim()
	if closeDelim != open {
		panic(&LexError{Span: l.token.Span, Msg: fmt.Sprintf("mismatched closing delimiter: `%s`", TokenKindString(l.token))})
	}
	dspan := DelimSpan{Open: preSpan, Close: l.token.Span}
	closeSpacing := l.bumpMinimal()
	if len(l.groups) == cap(l.groups) {
		l.groups = make([]Delimited, 0, 256)
	}
	l.groups = append(l.groups, Delimited{DSpan: dspan, Spacing: DelimSpacing{openSpacing, closeSpacing},
		Delim: open, Stream: TokenStream{trees: tts}})
	return TokenTree{Group: &l.groups[len(l.groups)-1]}
}

// finishGroup moves the trees pushed since mark into permanent storage.
func (l *lexer) finishGroup(mark int) []TokenTree {
	n := len(l.scratch) - mark
	var out []TokenTree
	switch {
	case n == 0:
		out = nil
	case n > 1024:
		out = make([]TokenTree, n)
	default:
		if cap(l.arena)-len(l.arena) < n {
			// Size the chunk for the rest of the file at the tree density
			// seen so far, so the arena ends up close to the tree count.
			if pos := l.c.pos; l.arenaTrees > 0 && pos > 0 {
				est := (len(l.src) - pos) * l.arenaTrees / pos
				l.arenaChunk = min(max(est+est/8, 256), 1<<20)
			}
			l.arena = make([]TokenTree, 0, max(l.arenaChunk, n))
		}
		l.arenaTrees += n
		k := len(l.arena)
		l.arena = l.arena[:k+n]
		out = l.arena[k : k+n : k+n]
	}
	copy(out, l.scratch[mark:])
	l.scratch = l.scratch[:mark]
	return out
}

// pushBump appends the current token with its spacing to the pending
// trees and moves to the next token, gluing adjacent punctuation.
func (l *lexer) pushBump() {
	for {
		nt, ws := l.nextTokenFromCursor()
		if ws {
			l.scratch = append(l.scratch, TokenTree{Token: l.token, Spacing: SpacingAlone})
			l.token = nt
			return
		}
		if l.token.Kind.IsPunct() {
			if g, ok := l.token.Glue(nt); ok {
				l.token = g
				continue
			}
		}
		l.scratch = append(l.scratch, TokenTree{Token: l.token, Spacing: calculateSpacing(nt)})
		l.token = nt
		return
	}
}

// bumpMinimal moves past a token known not to glue (a delimiter).
func (l *lexer) bumpMinimal() Spacing {
	next, ws := l.nextTokenFromCursor()
	sp := SpacingAlone
	if !ws {
		sp = calculateSpacing(next)
	}
	l.token = next
	return sp
}

func calculateSpacing(next Token) Spacing {
	switch {
	case next.IsPunct():
		return SpacingJoint
	case next.Kind == TokEOF:
		return SpacingAlone
	}
	return SpacingJointHidden
}
