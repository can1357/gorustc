package procmacro

import (
	"strconv"
	"unicode"
	"unicode/utf8"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_expand::proc_macro_server's token conversions:
//
//   - FromInternal<TokenStream> (compiler tokens -> proc_macro token trees),
//     which is what a proc macro observes when it iterates its input, and
//   - ToInternal (proc_macro token trees -> compiler tokens) plus the gluing
//     `ts_concat_trees`/`ts_concat_streams` perform, which is how rustc turns
//     the macro's output back into a token stream.
//
// The proc_macro side is the model of the server's flat encoding: Punct (one
// ASCII char + jointness), Ident (symbol + rawness), Literal (kind, symbol,
// suffix) and Group (delimiter + stream). The intermediate pmLeaf is that
// model, one element per flat token tree entry.

type leafKind uint8

// The order matches the tag bits of the flat encoding's token_tree entries.
const (
	leafGroup leafKind = iota
	leafLiteral
	leafPunct
	leafIdent
)

// Flat encoding delimiter kinds (tt::DelimiterKind as numbered by the
// protocol).
const (
	delimNone uint32 = iota
	delimParen
	delimBrace
	delimBracket
)

// Flat encoding literal kinds (low byte; the high byte carries the `#`
// count of raw literals).
const (
	flatLitErr uint32 = iota
	flatLitByte
	flatLitChar
	flatLitInteger
	flatLitFloat
	flatLitStr
	flatLitStrRaw
	flatLitByteStr
	flatLitByteStrRaw
	flatLitCStr
	flatLitCStrRaw
)

// pmLeaf is one proc_macro token tree.
type pmLeaf struct {
	kind leafKind
	span base.Span // Punct/Ident/Literal

	ch    byte // Punct
	joint bool // Punct
	raw   bool // Ident

	text    string // Ident symbol, Literal symbol
	suffix  string // Literal suffix ("" if none)
	litKind uint32 // Literal: flat kind | hashes<<8

	delim       uint32 // Group
	open, close base.Span
	stream      syntax.TokenStream
	doc         bool // Group: `[doc = "<text>"]` of a doc comment
}

// appendLeaves converts the token trees of s as rustc's
// `FromInternal<TokenStream>` does and appends them to dst.
func appendLeaves(dst []pmLeaf, s syntax.TokenStream) ([]pmLeaf, error) {
	trees := s.Trees()
	for i := range trees {
		tt := &trees[i]
		if g := tt.Group; g != nil {
			delim, stream := g.Delim, g.Stream
			// rustc avoids nesting invisible metavariable groups: a group
			// whose only content is another such group is collapsed.
			for isMetaVarDelim(delim) && stream.Len() == 1 {
				inner := stream.Get(0).Group
				if inner == nil || !isMetaVarDelim(inner.Delim) {
					break
				}
				delim, stream = inner.Delim, inner.Stream
			}
			dst = append(dst, pmLeaf{
				kind:   leafGroup,
				delim:  delimToFlat(delim),
				open:   g.DSpan.Open,
				close:  g.DSpan.Close,
				stream: stream,
			})
			continue
		}
		t := tt.Token
		joint := tt.Spacing == syntax.SpacingJoint
		span := t.Span
		switch {
		case t.Kind.IsPunct():
			op := syntax.TokenKindString(t)
			// One Punct per character; all but the last are joint. The
			// span is split per character unless its length does not
			// match the operator (a synthesized span).
			split := int(span.Hi)-int(span.Lo) == len(op)
			for j := range len(op) {
				sp := span
				if split {
					sp.Lo = span.Lo + base.Pos(j)
					sp.Hi = sp.Lo + 1
				}
				dst = append(dst, pmLeaf{kind: leafPunct, ch: op[j], joint: j < len(op)-1 || joint, span: sp})
			}
		case t.Kind == syntax.TokIdent:
			raw, err := identRawness(t)
			if err != nil {
				return dst, err
			}
			// An interpolated identifier gets its own span, not the
			// metavariable's (rustc's NtIdent conversion).
			dst = append(dst, pmLeaf{kind: leafIdent, text: t.Name(), raw: raw, span: t.UninterpolatedSpan()})
		case t.Kind == syntax.TokLifetime && t.IsInterpolated():
			// rustc's NtLifetime: an undelimited group spanning the
			// metavariable, holding the lifetime with its own span.
			dst = append(dst, pmLeaf{
				kind:   leafGroup,
				delim:  delimNone,
				open:   span,
				close:  span,
				stream: syntax.TokenStreamAlone(t.Uninterpolate()),
			})
		case t.Kind == syntax.TokLifetime:
			raw, err := identRawness(t)
			if err != nil {
				return dst, err
			}
			name := t.Name()
			if len(name) < 2 || name[0] != '\'' {
				base.Bugf("lifetime token %q without leading quote", name)
			}
			dst = append(dst,
				pmLeaf{kind: leafPunct, ch: '\'', joint: true, span: span},
				pmLeaf{kind: leafIdent, text: name[1:], raw: raw, span: span})
		case t.Kind == syntax.TokLiteral:
			lit := t.Lit()
			k, err := litKindToFlat(lit, span)
			if err != nil {
				return dst, err
			}
			dst = append(dst, pmLeaf{kind: leafLiteral, litKind: k, text: lit.Symbol, suffix: lit.Suffix, span: span})
		case t.Kind == syntax.TokDocComment:
			_, style, data := t.DocComment()
			dst = append(dst, pmLeaf{kind: leafPunct, ch: '#', span: span})
			if style == syntax.AttrInner {
				dst = append(dst, pmLeaf{kind: leafPunct, ch: '!', span: span})
			}
			dst = append(dst, pmLeaf{kind: leafGroup, delim: delimBracket, open: span, close: span, doc: true, text: data})
		default:
			base.Bugf("token kind %d inside a token tree", t.Kind)
		}
	}
	return dst, nil
}

func isMetaVarDelim(d syntax.Delimiter) bool {
	return d.Kind == syntax.DelimInvisible && !d.Origin.ProcMacro
}

func delimToFlat(d syntax.Delimiter) uint32 {
	switch d.Kind {
	case syntax.DelimParen:
		return delimParen
	case syntax.DelimBrace:
		return delimBrace
	case syntax.DelimBracket:
		return delimBracket
	}
	return delimNone
}

func identRawness(t syntax.Token) (bool, error) {
	switch t.IdentKind() {
	case syntax.IdentNormal:
		return false, nil
	case syntax.IdentRaw:
		return true, nil
	}
	return false, unsupportedf(t.Span, "forced keyword `k#%s` cannot be passed to the proc-macro server", t.Name())
}

func litKindToFlat(l syntax.Lit, span base.Span) (uint32, error) {
	n := uint32(l.N) << 8
	switch l.Kind {
	case syntax.LitByte:
		return flatLitByte, nil
	case syntax.LitChar:
		return flatLitChar, nil
	case syntax.LitInteger:
		return flatLitInteger, nil
	case syntax.LitFloat:
		return flatLitFloat, nil
	case syntax.LitStr:
		return flatLitStr, nil
	case syntax.LitStrRaw:
		return flatLitStrRaw | n, nil
	case syntax.LitByteStr:
		return flatLitByteStr, nil
	case syntax.LitByteStrRaw:
		return flatLitByteStrRaw | n, nil
	case syntax.LitCStr:
		return flatLitCStr, nil
	case syntax.LitCStrRaw:
		return flatLitCStrRaw | n, nil
	}
	base.Bugf("literal kind %d inside a token", l.Kind)
	return 0, nil
}

func flatToLitKind(k uint32) (syntax.LitKind, uint8, bool) {
	n := uint8(k >> 8)
	switch k & 0xff {
	case flatLitByte:
		return syntax.LitByte, 0, true
	case flatLitChar:
		return syntax.LitChar, 0, true
	case flatLitInteger:
		return syntax.LitInteger, 0, true
	case flatLitFloat:
		return syntax.LitFloat, 0, true
	case flatLitStr:
		return syntax.LitStr, 0, true
	case flatLitStrRaw:
		return syntax.LitStrRaw, n, true
	case flatLitByteStr:
		return syntax.LitByteStr, 0, true
	case flatLitByteStrRaw:
		return syntax.LitByteStrRaw, n, true
	case flatLitCStr:
		return syntax.LitCStr, 0, true
	case flatLitCStrRaw:
		return syntax.LitCStrRaw, n, true
	}
	return 0, 0, false
}

// punctKinds maps the characters proc_macro::Punct accepts to token kinds
// (ToInternal for Punct).
var punctKinds = [128]syntax.TokenKind{
	'=': syntax.TokEq, '<': syntax.TokLt, '>': syntax.TokGt, '!': syntax.TokBang,
	'~': syntax.TokTilde, '+': syntax.TokPlus, '-': syntax.TokMinus, '*': syntax.TokStar,
	'/': syntax.TokSlash, '%': syntax.TokPercent, '^': syntax.TokCaret, '&': syntax.TokAnd,
	'|': syntax.TokOr, '@': syntax.TokAt, '.': syntax.TokDot, ',': syntax.TokComma,
	';': syntax.TokSemi, ':': syntax.TokColon, '#': syntax.TokPound, '$': syntax.TokDollar,
	'?': syntax.TokQuestion, '\'': syntax.TokSingleQuote,
}

// isPunctChar reports whether c is a character proc_macro::Punct accepts.
func isPunctChar(c uint32) bool { return c < 128 && (punctKinds[c] != 0 || c == '=') }

// escapeDebug escapes s as Rust's `char::escape_debug` applied to each
// character, which is how rustc spells the string literal of a doc comment
// it hands to a proc macro (`#[doc = "..."]`).
//
// The Unicode predicates use Go's tables, whose Unicode version may lag the
// toolchain's; only the escaped spelling (not the literal's value) can
// differ for characters assigned in between.
func escapeDebug(s string) string {
	clean := true
	for i := range len(s) {
		c := s[i]
		if c < 0x20 || c >= 0x7f || c == '"' || c == '\'' || c == '\\' {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	out := make([]byte, 0, len(s)+8)
	for _, r := range s {
		switch r {
		case '"':
			out = append(out, '\\', '"')
		case '\'':
			out = append(out, '\\', '\'')
		case '\\':
			out = append(out, '\\', '\\')
		case '\n':
			out = append(out, '\\', 'n')
		case '\t':
			out = append(out, '\\', 't')
		case '\r':
			out = append(out, '\\', 'r')
		case 0:
			out = append(out, '\\', '0')
		default:
			if (r >= 0x20 && r <= 0x7e) || r == 0xff9e || r == 0xff9f || !needsUnicodeEscape(r) {
				out = utf8.AppendRune(out, r)
			} else {
				out = append(out, '\\', 'u', '{')
				out = strconv.AppendUint(out, uint64(r), 16)
				out = append(out, '}')
			}
		}
	}
	return string(out)
}

// needsUnicodeEscape mirrors the non-ASCII arm of
// `char::escape_debug_ext`: control, private use, whitespace, grapheme
// extenders, default ignorables, format controls and unassigned code
// points are escaped as `\u{..}`.
func needsUnicodeEscape(r rune) bool {
	if r < 0x80 {
		return true // only ASCII control characters reach here
	}
	return unicode.IsControl(r) ||
		unicode.Is(unicode.Co, r) ||
		unicode.Is(unicode.White_Space, r) ||
		unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Other_Grapheme_Extend, r) ||
		unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || unicode.Is(unicode.Variation_Selector, r) ||
		unicode.Is(unicode.Cf, r) ||
		!isAssigned(r)
}

func isAssigned(r rune) bool {
	return unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S, unicode.Z, unicode.C)
}

// RoundTrip returns what s becomes when a proc macro returns it unchanged
// (rustc's FromInternal, then ToInternal with re-gluing): spacing other
// than Joint between punctuation becomes Alone, doc comments become
// `#[doc = "..."]`, nested metavariable groups collapse into proc-macro
// invisible groups, interpolated identifiers take their own spans, and
// lifetimes and multi-character operators are split and re-glued. Spans
// are kept. A caller comparing a macro's output with its input (e.g. to
// splice a body into a cached output) must compare against RoundTrip of
// the input.
//
// See [MatchBody] for groups the macro re-creates.
func RoundTrip(s syntax.TokenStream) (syntax.TokenStream, error) {
	callSite := s.Span()
	c := newSpanCodec(callSite, nil)
	w := flatWriter{codec: c}
	if err := w.encode(s); err != nil {
		return syntax.TokenStream{}, err
	}
	spans, err := c.decodeTable(c.table)
	if err != nil {
		return syntax.TokenStream{}, err
	}
	var sc decodeScratch
	return sc.decodeStream(&w.ft, spans, func(id uint32) bool { return c.isCallSiteEntry(c.table, id) })
}
