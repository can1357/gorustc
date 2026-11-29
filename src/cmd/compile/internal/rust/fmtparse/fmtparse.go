// Package fmtparse parses Rust format strings (format_args!, asm! templates,
// diagnostic attributes). It is a port of rustc_parse_format.
//
// Spans: when the parser is given the original source snippet of the string
// literal (and that snippet really is the escaped form of the input), every
// span is a byte range into that snippet (quotes and raw-string prefix
// included), so the caller can add the literal's start offset to get a source
// span. Otherwise spans are byte offsets into the unescaped input shifted by
// the quote offset (1, or nr_hashes+2 for raw strings), exactly like rustc.
package fmtparse

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ParseMode selects the dialect being parsed.
type ParseMode int

const (
	Format     ParseMode = iota // format_args!
	InlineAsm                   // asm! template
	Diagnostic                  // diagnostic attribute
)

// Range is a half-open byte range.
type Range struct{ Start, End int }

func (r Range) String() string { return fmt.Sprintf("%d..%d", r.Start, r.End) }

// Piece is a literal (Arg == nil) or an argument.
type Piece struct {
	Lit string
	Arg *Argument
}

type Argument struct {
	Position     Position
	PositionSpan Range
	Format       FormatSpec
}

// IsIdentifier reports `{ident}` with no format spec.
func (a *Argument) IsIdentifier() bool {
	return a.Position.Kind == ArgumentNamed && a.Format == FormatSpec{}
}

type PositionKind int

const (
	ArgumentImplicitlyIs PositionKind = iota
	ArgumentIs
	ArgumentNamed
)

type Position struct {
	Kind  PositionKind
	Index int    // ArgumentImplicitlyIs, ArgumentIs
	Name  string // ArgumentNamed
}

type Alignment int

const (
	AlignUnknown Alignment = iota
	AlignLeft
	AlignRight
	AlignCenter
)

type Sign int

const (
	SignNone Sign = iota
	SignPlus
	SignMinus
)

type DebugHex int

const (
	DebugHexNone DebugHex = iota
	DebugHexLower
	DebugHexUpper
)

type CountKind int

const (
	CountImplied CountKind = iota
	CountIs                // N
	CountIsName            // Name, NameSpan
	CountIsParam           // N
	CountIsStar            // N
)

type Count struct {
	Kind     CountKind
	N        int
	Name     string
	NameSpan Range
}

// FormatSpec mirrors rustc's FormatSpec. Optional spans are nil when absent;
// HasFill tells whether Fill is set.
type FormatSpec struct {
	HasFill       bool
	Fill          rune
	FillSpan      *Range
	Align         Alignment
	Sign          Sign
	Alternate     bool
	ZeroPad       bool
	DebugHex      DebugHex
	Precision     Count
	PrecisionSpan *Range
	Width         Count
	WidthSpan     *Range
	Ty            string
	TySpan        *Range
}

// ParseError is a format-string error (no suggestion machinery).
type ParseError struct {
	Description string
	Note        string
	Label       string
	Span        Range
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("invalid format string: %s at %v", e.Description, e.Span)
}

type inputChar struct {
	r   Range // span in snippet
	pos int   // byte offset in input
	c   rune
}

// Parser is an iterator over pieces; call Next until it returns false.
type Parser struct {
	mode          ParseMode
	input         string
	inputVec      []inputChar
	idx           int
	Errors        []ParseError
	Curarg        int
	ArgPlaces     []Range
	lastOpenBrace *Range
	// IsSourceLiteral reports whether the snippet was verified to be the
	// literal that produced input, i.e. spans point into real source.
	IsSourceLiteral bool
	endOfSnippet    int
	curLineStart    int
	LineSpans       []Range
}

// New creates a parser. style is -1 for a normal string or the number of
// hashes for a raw string. snippet is the literal as written (with quotes),
// or "" with hasSnippet=false when unavailable. appendedNewline is set when
// input had "\n" appended (println!).
func New(input string, style int, snippet string, hasSnippet bool, appendedNewline bool, mode ParseMode) *Parser {
	quoteOffset := 1
	if style >= 0 {
		quoteOffset = style + 2
	}
	isSrc := false
	end := 0
	var pre []Range
	if hasSnippet {
		end = len(snippet)
		if style >= 0 {
			nh := style
			prefix, suffix := nh+2, nh+1
			if len(snippet) >= prefix+suffix && snippet[0] == 'r' &&
				strings.Count(snippet[1:1+nh], "#") == nh && snippet[1+nh] == '"' {
				ce := len(snippet) - suffix
				if snippet[ce] == '"' && strings.Count(snippet[ce+1:], "#") == len(snippet)-ce-1 {
					in := input
					if appendedNewline {
						in = input[:len(input)-1]
					}
					if snippet[prefix:ce] == in {
						isSrc, end = true, ce
					}
				}
			}
		} else if len(snippet) >= 2 && snippet[0] == '"' {
			body := snippet[1 : len(snippet)-1]
			ok := true
			rest := input
			unescapeStr(body, func(r Range, ch rune, good bool) {
				if good && ok && rest != "" {
					c, n := utf8.DecodeRuneInString(rest)
					rest = rest[n:]
					if c == ch {
						pre = append(pre, r)
						return
					}
				}
				ok = false
				pre = nil
			})
			e := 0
			if len(pre) > 0 {
				e = pre[len(pre)-1].End
			}
			switch {
			case ok && appendedNewline && rest == "\n":
				pre = append(pre, Range{e, e + 1})
				isSrc, end = true, 1+e
			case ok && !appendedNewline && rest == "":
				isSrc, end = true, 1+e
			default:
				pre = nil
			}
		}
	} else {
		end = len(input)
		if appendedNewline {
			end--
		}
	}

	var vec []inputChar
	k := 0
	for i, c := range input {
		if len(pre) == 0 {
			s := i + quoteOffset
			vec = append(vec, inputChar{Range{s, s + utf8.RuneLen(c)}, i, c})
		} else {
			if k >= len(pre) {
				break // zip semantics
			}
			r := pre[k]
			vec = append(vec, inputChar{Range{r.Start + quoteOffset, r.End + quoteOffset}, i, c})
			k++
		}
	}
	return &Parser{
		mode: mode, input: input, inputVec: vec,
		IsSourceLiteral: isSrc, endOfSnippet: end, curLineStart: quoteOffset,
	}
}

// Parse is a convenience wrapper collecting all pieces of a format string
// with no snippet. It returns the first error, if any.
func Parse(input string, mode ParseMode) ([]Piece, *ParseError) {
	p := New(input, -1, "", false, false, mode)
	pieces := p.All()
	return pieces, p.Err()
}

// All drains the parser.
func (p *Parser) All() []Piece {
	var out []Piece
	for {
		pc, ok := p.Next()
		if !ok {
			return out
		}
		out = append(out, pc)
	}
}

// Err returns the first error, or nil.
func (p *Parser) Err() *ParseError {
	if len(p.Errors) == 0 {
		return nil
	}
	return &p.Errors[0]
}

func (p *Parser) peek() (inputChar, bool) {
	if p.idx < len(p.inputVec) {
		return p.inputVec[p.idx], true
	}
	return inputChar{}, false
}

func (p *Parser) peekAhead() (inputChar, bool) {
	if p.idx+1 < len(p.inputVec) {
		return p.inputVec[p.idx+1], true
	}
	return inputChar{}, false
}

func (p *Parser) consumePos(ch rune) (inputChar, bool) {
	if c, ok := p.peek(); ok && c.c == ch {
		p.idx++
		return c, true
	}
	return inputChar{}, false
}

func (p *Parser) consume(ch rune) bool { _, ok := p.consumePos(ch); return ok }

func (p *Parser) pushErr(e ParseError)   { p.Errors = append(p.Errors, e) }
func (p *Parser) insertErr(e ParseError) { p.Errors = append([]ParseError{e}, p.Errors...) }

// Next returns the next piece.
func (p *Parser) Next() (Piece, bool) {
	cur, ok := p.peek()
	if !ok {
		if p.IsSourceLiteral {
			sp := Range{p.curLineStart, p.endOfSnippet}
			if n := len(p.LineSpans); n == 0 || p.LineSpans[n-1] != sp {
				p.LineSpans = append(p.LineSpans, sp)
			}
		}
		return Piece{}, false
	}
	switch cur.c {
	case '{':
		p.idx++
		if c, ok := p.peek(); ok && c.c == '{' {
			p.idx++
			return Piece{Lit: p.str(c.pos)}, true
		}
		p.lastOpenBrace = new(cur.r)
		arg := p.argument()
		p.ws()
		if cb, ok := p.consumePos('}'); ok {
			if p.IsSourceLiteral {
				p.ArgPlaces = append(p.ArgPlaces, Range{cur.r.Start, cb.r.End})
			}
		} else {
			p.missingClosingBrace(arg)
		}
		return Piece{Arg: arg}, true
	case '}':
		p.idx++
		if c, ok := p.peek(); ok && c.c == '}' {
			p.idx++
			return Piece{Lit: p.str(c.pos)}, true
		}
		p.pushErr(ParseError{
			Description: "unmatched `}` found",
			Note:        "if you intended to print `}`, you can escape it using `}}`",
			Label:       "unmatched `}`",
			Span:        cur.r,
		})
		return Piece{}, false
	}
	return Piece{Lit: p.str(cur.pos)}, true
}

func escapeDebug(c rune) string {
	q := strconv.QuoteRune(c)
	return q[1 : len(q)-1]
}

func (p *Parser) missingClosingBrace(arg *Argument) {
	var rng Range
	var desc string
	if c, ok := p.peek(); ok {
		rng = Range{c.r.Start, c.r.Start}
		desc = fmt.Sprintf("expected `}`, found `%s`", escapeDebug(c.c))
	} else {
		rng = Range{p.endOfSnippet, p.endOfSnippet}
		desc = "expected `}` but string was terminated"
	}
	note := "if you intended to print `{`, you can escape it using `{{`"
	if arg.Format.HasFill && arg.Format.Fill == '}' {
		note = "the character `}` is interpreted as a fill character because of the `:` that precedes it"
	}
	p.pushErr(ParseError{Description: desc, Note: note, Label: "expected `}`", Span: rng})

	c, ok1 := p.peek()
	nc, ok2 := p.peekAhead()
	if !ok1 || !ok2 {
		return
	}
	switch {
	case c.c == '?' && nc.c == '}':
		if r, ok := p.consumePos('?'); ok {
			p.insertErr(ParseError{Description: "expected `}`, found `?`",
				Note: "to print `{`, you can escape it using `{{`", Label: "expected `:` before `?` to format with `Debug`", Span: r.r})
		}
	case c.c == '?':
		if r, ok := p.consumePos('?'); ok && p.consume(':') {
			w := p.word()
			p.insertErr(ParseError{Description: "expected format parameter to occur after `:`",
				Note: fmt.Sprintf("`?` comes after `:`, try `%s:?` instead", w), Label: "expected `?` to occur after `:`", Span: r.r})
		}
	case c.c == '<' || c.c == '^' || c.c == '>':
		if r, ok := p.consumePos(c.c); ok {
			p.insertErr(ParseError{Description: "expected alignment specifier after `:` in format string; example: `{:>?}`",
				Label: fmt.Sprintf("expected `%c` to occur after `:`", c.c), Span: r.r})
		}
	case c.c == ',':
		if r, ok := p.consumePos(','); ok {
			p.insertErr(ParseError{Description: "python's numeric grouping `,` is not supported in rust format strings",
				Note: "to print `{`, you can escape it using `{{`", Label: "expected `}`", Span: r.r})
		}
	case c.c == '=' && nc.c == '}':
		if r, ok := p.consumePos('='); ok {
			p.insertErr(ParseError{Description: "python's f-string debug `=` is not supported in rust, use `dbg(x)` instead",
				Note: "to print `{`, you can escape it using `{{`", Label: "expected `}`", Span: r.r})
		}
	case c.c == '+':
		if r, ok := p.consumePos('+'); ok {
			p.insertErr(ParseError{Description: "the `+` sign flag must appear after `:` in a format string",
				Note: "`+` comes after `:`, try `{:+}` instead of `{+}`", Label: "expected `:` before `+` sign flag", Span: r.r})
		}
	default:
		p.suggestPositional(arg)
	}
}

func (p *Parser) suggestPositional(arg *Argument) {
	if !arg.IsIdentifier() || !p.consume('.') {
		return
	}
	field := p.argument()
	if !p.consume('}') {
		return
	}
	var desc string
	switch field.Position.Kind {
	case ArgumentNamed:
		desc = "field access isn't supported"
	case ArgumentIs:
		desc = "tuple index access isn't supported"
	default:
		return
	}
	p.insertErr(ParseError{Description: desc,
		Note:  "consider moving this expression to a local variable and then using the local here instead",
		Label: "not supported", Span: Range{arg.PositionSpan.Start, field.PositionSpan.End}})
}

func isWhitespace(c rune) bool { return unicode.Is(unicode.White_Space, c) }

func (p *Parser) ws() {
	for p.idx < len(p.inputVec) && isWhitespace(p.inputVec[p.idx].c) {
		p.idx++
	}
}

func (p *Parser) str(start int) string {
	for {
		c, ok := p.peek()
		if !ok {
			return p.input[start:]
		}
		switch {
		case c.c == '{' || c.c == '}':
			return p.input[start:c.pos]
		case c.c == '\n' && p.IsSourceLiteral:
			p.idx++
			p.LineSpans = append(p.LineSpans, Range{p.curLineStart, c.r.Start})
			p.curLineStart = c.r.End
		default:
			p.idx++
			if p.IsSourceLiteral && c.r.Start == p.curLineStart && isWhitespace(c.c) {
				p.curLineStart = c.r.End
			}
		}
	}
}

func (p *Parser) argument() *Argument {
	startIdx := p.idx
	pos, explicit := p.position()
	p.ws()
	endIdx := p.idx
	var spec FormatSpec
	switch p.mode {
	case Format:
		spec = p.format()
	case InlineAsm:
		spec = p.inlineAsm()
	default:
		spec = p.diagnostic()
	}
	if !explicit {
		pos = Position{Kind: ArgumentImplicitlyIs, Index: p.Curarg}
		p.Curarg++
	}
	return &Argument{
		Position:     pos,
		PositionSpan: Range{p.idx2range(startIdx).Start, p.idx2range(endIdx).Start},
		Format:       spec,
	}
}

func (p *Parser) position() (Position, bool) {
	if i, ok := p.integer(); ok {
		return Position{Kind: ArgumentIs, Index: i}, true
	}
	c, ok := p.peek()
	if !ok || !IsIDStart(c.c) {
		return Position{}, false
	}
	start := c.r.Start
	word := p.word()
	if word == "r" {
		if h, ok := p.peek(); ok && h.c == '#' {
			if n, ok := p.peekAhead(); ok && IsIDStart(n.c) {
				p.idx++
				word = p.word()
				p.insertErr(ParseError{
					Description: "raw identifiers are not supported",
					Note:        "identifiers in format strings can be keywords and don't need to be prefixed with `r#`",
					Label:       "raw identifier used here",
					Span:        Range{start, p.idx2range(p.idx).Start},
				})
			}
		}
	}
	return Position{Kind: ArgumentNamed, Name: word}, true
}

func (p *Parser) idx2pos(i int) int {
	if i < len(p.inputVec) {
		return p.inputVec[i].pos
	}
	return len(p.input)
}

func (p *Parser) idx2range(i int) Range {
	if i < len(p.inputVec) {
		return p.inputVec[i].r
	}
	return Range{p.endOfSnippet, p.endOfSnippet}
}

func (p *Parser) format() FormatSpec {
	var spec FormatSpec
	if !p.consume(':') {
		return spec
	}
	if c, ok := p.peek(); ok {
		if n, ok := p.peekAhead(); ok && (n.c == '>' || n.c == '<' || n.c == '^') {
			p.idx++
			spec.HasFill, spec.Fill, spec.FillSpan = true, c.c, new(c.r)
		}
	}
	switch {
	case p.consume('<'):
		spec.Align = AlignLeft
	case p.consume('>'):
		spec.Align = AlignRight
	case p.consume('^'):
		spec.Align = AlignCenter
	}
	switch {
	case p.consume('+'):
		spec.Sign = SignPlus
	case p.consume('-'):
		spec.Sign = SignMinus
	}
	if p.consume('#') {
		spec.Alternate = true
	}
	haveWidth := false
	if z, ok := p.consumePos('0'); ok {
		if d, ok := p.consumePos('$'); ok {
			spec.Width = Count{Kind: CountIsParam, N: 0}
			spec.WidthSpan = &Range{z.r.Start, d.r.End}
			haveWidth = true
		} else {
			spec.ZeroPad = true
		}
	}
	if !haveWidth {
		s := p.idx
		spec.Width = p.count()
		if spec.Width.Kind != CountImplied {
			spec.WidthSpan = &Range{p.idx2range(s).Start, p.idx2range(p.idx).Start}
		}
	}
	if dot, ok := p.consumePos('.'); ok {
		if p.consume('*') {
			spec.Precision = Count{Kind: CountIsStar, N: p.Curarg}
			p.Curarg++
		} else {
			spec.Precision = p.count()
		}
		spec.PrecisionSpan = &Range{dot.r.Start, p.idx2range(p.idx).Start}
	}
	s := p.idx
	if p.consume('x') {
		if p.consume('?') {
			spec.DebugHex, spec.Ty = DebugHexLower, "?"
		} else {
			spec.Ty = "x"
		}
	} else if p.consume('X') {
		if p.consume('?') {
			spec.DebugHex, spec.Ty = DebugHexUpper, "?"
		} else {
			spec.Ty = "X"
		}
	} else if p.consume('?') {
		spec.Ty = "?"
		if c, ok := p.peek(); ok && (c.c == '#' || c.c == 'x' || c.c == 'X') {
			p.insertErr(ParseError{
				Description: fmt.Sprintf("expected `}`, found `%c`", c.c),
				Label:       "expected `'}'`",
				Span:        c.r,
			})
		}
	} else {
		spec.Ty = p.word()
		if spec.Ty != "" {
			spec.TySpan = &Range{p.idx2range(s).Start, p.idx2range(p.idx).Start}
		}
	}
	return spec
}

func (p *Parser) inlineAsm() FormatSpec {
	var spec FormatSpec
	if !p.consume(':') {
		return spec
	}
	s := p.idx
	spec.Ty = p.word()
	if spec.Ty != "" {
		spec.TySpan = &Range{p.idx2range(s).Start, p.idx2range(p.idx).Start}
	}
	return spec
}

func (p *Parser) diagnostic() FormatSpec {
	var spec FormatSpec
	c, ok := p.consumePos(':')
	if !ok {
		return spec
	}
	spec.Ty = p.str(p.idx2pos(p.idx))
	spec.TySpan = &Range{c.r.Start, p.idx2range(p.idx).Start}
	return spec
}

func (p *Parser) count() Count {
	if i, ok := p.integer(); ok {
		if p.consume('$') {
			return Count{Kind: CountIsParam, N: i}
		}
		return Count{Kind: CountIs, N: i}
	}
	s := p.idx
	w := p.word()
	if w == "" {
		return Count{}
	}
	if d, ok := p.consumePos('$'); ok {
		return Count{Kind: CountIsName, Name: w, NameSpan: Range{p.idx2range(s).Start, d.r.Start}}
	}
	p.idx = s
	return Count{}
}

func (p *Parser) word() string {
	index := p.idx
	c, ok := p.peek()
	if !ok || !IsIDStart(c.c) {
		return ""
	}
	p.idx++
	var errEnd, end int
	for {
		c, ok := p.peek()
		if !ok {
			errEnd, end = p.endOfSnippet, len(p.input)
			break
		}
		if !IsIDContinue(c.c) {
			errEnd, end = c.r.Start, c.pos
			break
		}
		p.idx++
	}
	w := p.input[p.idx2pos(index):end]
	if w == "_" {
		p.pushErr(ParseError{
			Description: "invalid argument name `_`",
			Note:        "argument name cannot be a single underscore",
			Label:       "invalid argument name",
			Span:        Range{p.idx2range(index).Start, errEnd},
		})
	}
	return w
}

func (p *Parser) integer() (int, bool) {
	cur := 0
	found, overflow := false, false
	s := p.idx
	for {
		c, ok := p.peek()
		if !ok || c.c < '0' || c.c > '9' {
			break
		}
		p.idx++
		cur = cur*10 + int(c.c-'0')
		if cur > 0xFFFF {
			overflow = true
			cur &= 0xFFFF
		}
		found = true
	}
	if overflow {
		p.pushErr(ParseError{
			Description: fmt.Sprintf("integer `%s` does not fit into the type `u16` whose range is `0..=65535`",
				p.input[p.idx2pos(s):p.idx2pos(p.idx)]),
			Label: "integer out of range for `u16`",
			Span:  Range{p.idx2range(s).Start, p.idx2range(p.idx).End},
		})
	}
	return cur, found
}

// IsIDStart approximates rustc_lexer::is_id_start ('_' or XID_Start).
func IsIDStart(c rune) bool {
	if c < 0x80 {
		return c == '_' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
	}
	return (unicode.IsLetter(c) || unicode.Is(unicode.Nl, c) || unicode.Is(unicode.Other_ID_Start, c)) &&
		!unicode.Is(unicode.Pattern_Syntax, c) && !unicode.Is(unicode.Pattern_White_Space, c)
}

// IsIDContinue approximates rustc_lexer::is_id_continue (XID_Continue).
func IsIDContinue(c rune) bool {
	if c < 0x80 {
		return c == '_' || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9')
	}
	return IsIDStart(c) || unicode.In(c, unicode.Mn, unicode.Mc, unicode.Nd, unicode.Pc, unicode.Other_ID_Continue)
}

// unescapeStr mirrors rustc_literal_escaper::unescape_str: cb is called for
// every produced char (good=true) or error (good=false) with its byte range
// in s. Line continuations produce no callback.
func unescapeStr(s string, cb func(r Range, ch rune, good bool)) {
	i := 0
	for i < len(s) {
		start := i
		c, n := utf8.DecodeRuneInString(s[i:])
		i += n
		switch c {
		case '\\':
			if i >= len(s) {
				cb(Range{start, i}, 0, false)
				return
			}
			e := s[i]
			i++
			switch e {
			case 'n':
				cb(Range{start, i}, '\n', true)
			case 'r':
				cb(Range{start, i}, '\r', true)
			case 't':
				cb(Range{start, i}, '\t', true)
			case '\\':
				cb(Range{start, i}, '\\', true)
			case '0':
				cb(Range{start, i}, 0, true)
			case '\'':
				cb(Range{start, i}, '\'', true)
			case '"':
				cb(Range{start, i}, '"', true)
			case '\n':
				// line continuation: skip ASCII whitespace
				for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
					i++
				}
			case 'x':
				if i+2 > len(s) {
					i = len(s)
					cb(Range{start, i}, 0, false)
					continue
				}
				v, err := strconv.ParseUint(s[i:i+2], 16, 8)
				i += 2
				if err != nil || v > 0x7f {
					cb(Range{start, i}, 0, false)
				} else {
					cb(Range{start, i}, rune(v), true)
				}
			case 'u':
				if i >= len(s) || s[i] != '{' {
					cb(Range{start, i}, 0, false)
					continue
				}
				i++
				v, digits, bad := 0, 0, false
				closed := false
				for i < len(s) {
					d := s[i]
					i++
					if d == '}' {
						closed = true
						break
					}
					if d == '_' {
						if digits == 0 {
							bad = true
						}
						continue
					}
					h, err := strconv.ParseUint(string(d), 16, 8)
					if err != nil {
						bad = true
						break
					}
					digits++
					if digits > 6 {
						bad = true
					} else {
						v = v*16 + int(h)
					}
				}
				if !closed || bad || digits == 0 || v > 0x10FFFF || (v >= 0xD800 && v <= 0xDFFF) {
					cb(Range{start, i}, 0, false)
				} else {
					cb(Range{start, i}, rune(v), true)
				}
			default:
				cb(Range{start, i}, 0, false)
			}
		case '\r':
			cb(Range{start, i}, 0, false) // bare CR
		default:
			cb(Range{start, i}, c, true)
		}
	}
}
