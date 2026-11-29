package procmacro

import (
	"fmt"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// testLex is a small lexer for building test inputs with realistic spans
// and spacing (rustc's rules: Alone before whitespace/comments/EOF, Joint
// before punctuation, JointHidden otherwise; joint punctuation glued). It
// covers the token shapes the tests use, not all of Rust.
func testLex(f *base.SourceFile) syntax.TokenStream {
	l := &testLexer{src: string(f.Src), base: f.Start}
	toks := l.all()
	pos := 0
	s, _ := buildTrees(toks, &pos, syntax.TokEOF)
	return s
}

type lexTok struct {
	tok        syntax.Token
	precededWS bool // whitespace or comment right before
}

type testLexer struct {
	src  string
	i    int
	base base.Pos
}

func (l *testLexer) sp(lo, hi int) base.Span {
	return base.Span{Lo: l.base + base.Pos(lo), Hi: l.base + base.Pos(hi)}
}

func isIdentStart(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isIdentCont(c byte) bool  { return isIdentStart(c) || c >= '0' && c <= '9' }

func (l *testLexer) peek(k int) byte {
	if l.i+k < len(l.src) {
		return l.src[l.i+k]
	}
	return 0
}

func (l *testLexer) all() []lexTok {
	var out []lexTok
	ws := true
	for {
		// Whitespace and non-doc comments.
		for l.i < len(l.src) {
			c := l.src[l.i]
			if c == ' ' || c == '\n' || c == '\t' || c == '\r' {
				l.i++
				ws = true
				continue
			}
			if strings.HasPrefix(l.src[l.i:], "//") && !strings.HasPrefix(l.src[l.i:], "///") && !strings.HasPrefix(l.src[l.i:], "//!") ||
				strings.HasPrefix(l.src[l.i:], "////") {
				for l.i < len(l.src) && l.src[l.i] != '\n' {
					l.i++
				}
				ws = true
				continue
			}
			break
		}
		if l.i >= len(l.src) {
			return out
		}
		t := l.next()
		out = append(out, lexTok{tok: t, precededWS: ws})
		ws = t.Kind == syntax.TokDocComment
	}
}

func (l *testLexer) next() syntax.Token {
	start := l.i
	rest := l.src[l.i:]
	switch {
	case strings.HasPrefix(rest, "///"), strings.HasPrefix(rest, "//!"):
		style := syntax.AttrOuter
		if rest[2] == '!' {
			style = syntax.AttrInner
		}
		end := strings.IndexByte(rest, '\n')
		if end < 0 {
			end = len(rest)
		}
		l.i += end
		return syntax.NewDocCommentToken(syntax.CommentLine, style, rest[3:end], l.sp(start, l.i))
	case strings.HasPrefix(rest, "/**"), strings.HasPrefix(rest, "/*!"):
		style := syntax.AttrOuter
		if rest[2] == '!' {
			style = syntax.AttrInner
		}
		end := strings.Index(rest, "*/")
		l.i += end + 2
		return syntax.NewDocCommentToken(syntax.CommentBlock, style, rest[3:end], l.sp(start, l.i))
	}
	c := rest[0]
	// Prefixed literals and raw identifiers.
	if lit, n, ok := lexPrefixedLit(rest); ok {
		l.i += n
		return syntax.NewLitToken(lit, l.sp(start, l.i))
	}
	if strings.HasPrefix(rest, "r#") && len(rest) > 2 && isIdentStart(rest[2]) {
		j := 2
		for j < len(rest) && isIdentCont(rest[j]) {
			j++
		}
		l.i += j
		return syntax.NewIdentToken(rest[2:j], syntax.IdentRaw, l.sp(start, l.i))
	}
	if isIdentStart(c) {
		j := 0
		for j < len(rest) && isIdentCont(rest[j]) {
			j++
		}
		l.i += j
		return syntax.NewIdentToken(rest[:j], syntax.IdentNormal, l.sp(start, l.i))
	}
	if c == '\'' {
		// Lifetime or char literal.
		if strings.HasPrefix(rest, "'r#") {
			j := 3
			for j < len(rest) && isIdentCont(rest[j]) {
				j++
			}
			l.i += j
			return syntax.NewLifetimeToken("'"+rest[3:j], syntax.IdentRaw, l.sp(start, l.i))
		}
		if len(rest) > 2 && isIdentStart(rest[1]) && rest[2] != '\'' {
			j := 1
			for j < len(rest) && isIdentCont(rest[j]) {
				j++
			}
			l.i += j
			return syntax.NewLifetimeToken(rest[:j], syntax.IdentNormal, l.sp(start, l.i))
		}
		body, n := quoted(rest, '\'')
		suffix, m := identAt(rest[n:])
		l.i += n + m
		return syntax.NewLitToken(syntax.Lit{Kind: syntax.LitChar, Symbol: body, Suffix: suffix}, l.sp(start, l.i))
	}
	if c == '"' {
		body, n := quoted(rest, '"')
		suffix, m := identAt(rest[n:])
		l.i += n + m
		return syntax.NewLitToken(syntax.Lit{Kind: syntax.LitStr, Symbol: body, Suffix: suffix}, l.sp(start, l.i))
	}
	if c >= '0' && c <= '9' {
		lit, n := lexNumber(rest)
		l.i += n
		return syntax.NewLitToken(lit, l.sp(start, l.i))
	}
	l.i++
	k, ok := singlePunct[c]
	if !ok {
		panic(fmt.Sprintf("testLex: unexpected %q", c))
	}
	return syntax.NewToken(k, l.sp(start, l.i))
}

var singlePunct = map[byte]syntax.TokenKind{
	'=': syntax.TokEq, '<': syntax.TokLt, '>': syntax.TokGt, '!': syntax.TokBang, '~': syntax.TokTilde,
	'+': syntax.TokPlus, '-': syntax.TokMinus, '*': syntax.TokStar, '/': syntax.TokSlash,
	'%': syntax.TokPercent, '^': syntax.TokCaret, '&': syntax.TokAnd, '|': syntax.TokOr,
	'@': syntax.TokAt, '.': syntax.TokDot, ',': syntax.TokComma, ';': syntax.TokSemi,
	':': syntax.TokColon, '#': syntax.TokPound, '$': syntax.TokDollar, '?': syntax.TokQuestion,
	'(': syntax.TokOpenParen, ')': syntax.TokCloseParen, '{': syntax.TokOpenBrace,
	'}': syntax.TokCloseBrace, '[': syntax.TokOpenBracket, ']': syntax.TokCloseBracket,
}

// quoted returns the body of a quoted literal starting at s[0] and the
// length including both quotes.
func quoted(s string, q byte) (string, int) {
	j := 1
	for s[j] != q {
		if s[j] == '\\' {
			j++
		}
		j++
	}
	return s[1:j], j + 1
}

func identAt(s string) (string, int) {
	if len(s) == 0 || !isIdentStart(s[0]) {
		return "", 0
	}
	j := 0
	for j < len(s) && isIdentCont(s[j]) {
		j++
	}
	return s[:j], j
}

func lexPrefixedLit(s string) (syntax.Lit, int, bool) {
	type pfx struct {
		p        string
		kind     syntax.LitKind
		rawKind  syntax.LitKind
		hasRaw   bool
		quoteOne bool
	}
	for _, p := range []pfx{
		{"br", syntax.LitByteStrRaw, syntax.LitByteStrRaw, true, false},
		{"cr", syntax.LitCStrRaw, syntax.LitCStrRaw, true, false},
		{"r", syntax.LitStrRaw, syntax.LitStrRaw, true, false},
		{"b'", syntax.LitByte, 0, false, true},
		{"b\"", syntax.LitByteStr, 0, false, false},
		{"c\"", syntax.LitCStr, 0, false, false},
	} {
		if !strings.HasPrefix(s, p.p) {
			continue
		}
		if p.hasRaw {
			j := len(p.p)
			for j < len(s) && s[j] == '#' {
				j++
			}
			if j >= len(s) || s[j] != '"' {
				continue
			}
			n := j - len(p.p)
			closing := "\"" + strings.Repeat("#", n)
			end := strings.Index(s[j+1:], closing)
			body := s[j+1 : j+1+end]
			total := j + 1 + end + len(closing)
			suffix, m := identAt(s[total:])
			return syntax.Lit{Kind: p.rawKind, N: uint8(n), Symbol: body, Suffix: suffix}, total + m, true
		}
		q := byte('"')
		if p.quoteOne {
			q = '\''
		}
		body, n := quoted(s[len(p.p)-1:], q)
		total := len(p.p) - 1 + n
		suffix, m := identAt(s[total:])
		return syntax.Lit{Kind: p.kind, Symbol: body, Suffix: suffix}, total + m, true
	}
	return syntax.Lit{}, 0, false
}

func lexNumber(s string) (syntax.Lit, int) {
	j := 0
	kind := syntax.LitInteger
	if strings.HasPrefix(s, "0x") {
		j = 2
		for j < len(s) && (isHex(s[j]) || s[j] == '_') {
			j++
		}
	} else {
		for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == '_') {
			j++
		}
		if j+1 < len(s) && s[j] == '.' && s[j+1] >= '0' && s[j+1] <= '9' {
			kind = syntax.LitFloat
			j++
			for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == '_') {
				j++
			}
		}
		if j < len(s) && (s[j] == 'e' || s[j] == 'E') {
			kind = syntax.LitFloat
			j++
			if s[j] == '+' || s[j] == '-' {
				j++
			}
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
		}
	}
	suffix, m := identAt(s[j:])
	return syntax.Lit{Kind: kind, Symbol: s[:j], Suffix: suffix}, j + m
}

func isHex(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

// spacingAfter computes the spacing of toks[i] from the next token.
func spacingAfter(toks []lexTok, i int) syntax.Spacing {
	if i+1 >= len(toks) || toks[i+1].precededWS || toks[i].tok.Kind == syntax.TokDocComment {
		return syntax.SpacingAlone
	}
	if toks[i+1].tok.Kind.IsPunct() {
		return syntax.SpacingJoint
	}
	return syntax.SpacingJointHidden
}

// buildTrees groups toks[*pos:] into trees until the closing delimiter of
// kind closeKind (or the end), gluing joint punctuation.
func buildTrees(toks []lexTok, pos *int, closeKind syntax.TokenKind) (syntax.TokenStream, int) {
	var b syntax.TokenStreamBuilder
	for *pos < len(toks) {
		i := *pos
		t := toks[i].tok
		if t.Kind == closeKind {
			return b.Build(), i
		}
		*pos++
		if d, ok := t.OpenDelim(); ok {
			var closeK syntax.TokenKind
			switch d.Kind {
			case syntax.DelimParen:
				closeK = syntax.TokCloseParen
			case syntax.DelimBrace:
				closeK = syntax.TokCloseBrace
			default:
				closeK = syntax.TokCloseBracket
			}
			inner, ci := buildTrees(toks, pos, closeK)
			*pos++
			b.Push(syntax.NewDelimitedTree(syntax.DelimSpan{Open: t.Span, Close: toks[ci].tok.Span},
				syntax.DelimSpacing{Open: spacingAfter(toks, i), Close: spacingAfter(toks, ci)}, d, inner))
			continue
		}
		b.PushWithGluing(syntax.TokenTree{Token: t, Spacing: spacingAfter(toks, i)})
	}
	return b.Build(), len(toks)
}
