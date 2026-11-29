package syntax

import (
	"strings"

	"cmd/compile/internal/rust/base"
)

// This file ports the token-printing part of rustc_ast_pretty: the Oppen
// pretty-printer (pp.rs) and `PrintState::{print_tt, print_tts,
// print_mac_common, token_kind_to_string}`. Its output is what `stringify!`
// and proc_macro's `TokenStream::to_string` observe, so it must match rustc
// byte for byte, including line breaks for long streams.

// TokenKindString renders a token as source text (rustc's
// `token_to_string` without `$crate` conversion).
func TokenKindString(t Token) string {
	switch t.Kind {
	case TokLiteral:
		return literalToString(t.Lit())
	case TokIdent:
		switch IdentKind(t.a) {
		case IdentRaw:
			return "r#" + t.str()
		case IdentForcedKeyword:
			return "k#" + t.str()
		}
		return t.str()
	case TokLifetime:
		if IdentKind(t.a) == IdentRaw {
			return "'r#" + strings.TrimPrefix(t.str(), "'")
		}
		return t.str()
	case TokDocComment:
		ck, style, data := t.DocComment()
		return DocCommentToString(ck, style, data)
	case TokOpenInvisible, TokCloseInvisible:
		return ""
	case TokEOF:
		return "<eof>"
	}
	return punctStrings[t.Kind]
}

var punctStrings = [...]string{
	TokEq: "=", TokLt: "<", TokLe: "<=", TokEqEq: "==", TokNe: "!=", TokGe: ">=", TokGt: ">",
	TokAndAnd: "&&", TokOrOr: "||", TokBang: "!", TokTilde: "~", TokPlus: "+", TokMinus: "-",
	TokStar: "*", TokSlash: "/", TokPercent: "%", TokCaret: "^", TokAnd: "&", TokOr: "|",
	TokShl: "<<", TokShr: ">>", TokPlusEq: "+=", TokMinusEq: "-=", TokStarEq: "*=",
	TokSlashEq: "/=", TokPercentEq: "%=", TokCaretEq: "^=", TokAndEq: "&=", TokOrEq: "|=",
	TokShlEq: "<<=", TokShrEq: ">>=", TokAt: "@", TokDot: ".", TokDotDot: "..",
	TokDotDotDot: "...", TokDotDotEq: "..=", TokComma: ",", TokSemi: ";", TokColon: ":",
	TokPathSep: "::", TokRArrow: "->", TokLArrow: "<-", TokFatArrow: "=>", TokPound: "#",
	TokDollar: "$", TokQuestion: "?", TokSingleQuote: "'", TokOpenParen: "(",
	TokCloseParen: ")", TokOpenBrace: "{", TokCloseBrace: "}", TokOpenBracket: "[",
	TokCloseBracket: "]",
}

// DocCommentToString renders a sugared doc comment.
func DocCommentToString(ck CommentKind, style AttrStyle, data string) string {
	switch {
	case ck == CommentLine && style == AttrOuter:
		return "///" + data
	case ck == CommentLine:
		return "//!" + data
	case style == AttrOuter:
		return "/**" + data + "*/"
	}
	return "/*!" + data + "*/"
}

func literalToString(l Lit) string {
	var s string
	switch l.Kind {
	case LitByte:
		s = "b'" + l.Symbol + "'"
	case LitChar:
		s = "'" + l.Symbol + "'"
	case LitStr:
		s = `"` + l.Symbol + `"`
	case LitStrRaw:
		d := strings.Repeat("#", int(l.N))
		s = "r" + d + `"` + l.Symbol + `"` + d
	case LitByteStr:
		s = `b"` + l.Symbol + `"`
	case LitByteStrRaw:
		d := strings.Repeat("#", int(l.N))
		s = "br" + d + `"` + l.Symbol + `"` + d
	case LitCStr:
		s = `c"` + l.Symbol + `"`
	case LitCStrRaw:
		d := strings.Repeat("#", int(l.N))
		s = "cr" + d + `"` + l.Symbol + `"` + d
	default:
		s = l.Symbol
	}
	return s + l.Suffix
}

// TTsToString renders a token stream exactly as rustc's `tts_to_string`.
// editionOf returns the edition of a token's span; it decides whether an
// identifier is reserved (e.g. `try!(x)` prints as `try !(x)` in edition
// 2018+).
func TTsToString(ts TokenStream, editionOf func(base.Span) base.Edition) string {
	st := tokenPrinter{editionOf: editionOf}
	st.p.init()
	st.printTTs(ts)
	return st.p.eof()
}

// TTToString renders one token tree as rustc's `tt_to_string`.
func TTToString(tt TokenTree, editionOf func(base.Span) base.Edition) string {
	st := tokenPrinter{editionOf: editionOf}
	st.p.init()
	st.printTT(&tt)
	return st.p.eof()
}

// tokenPrinter is the token-level part of rustc's `PrintState`; the AST
// printer embeds it. comments is nil except when printing a whole crate
// with its source comments; dollarCrateName (optional) converts `$crate`
// identifiers in macro calls as rustc's `IdentPrinter` does.
type tokenPrinter struct {
	p               ppPrinter
	editionOf       func(base.Span) base.Edition
	comments        *Comments
	dollarCrateName func(base.Span) string
}

const ppIndentUnit = 4

// tokenString is `token_to_string_ext`.
func (st *tokenPrinter) tokenString(t Token, convertDollarCrate bool) string {
	if convertDollarCrate && t.Kind == TokIdent && IdentKind(t.a) == IdentNormal && t.str() == KwDollarCrate {
		return st.dollarCrateString(t.Span)
	}
	return TokenKindString(t)
}

func (st *tokenPrinter) dollarCrateString(sp base.Span) string {
	if st.dollarCrateName == nil {
		return KwDollarCrate
	}
	name := st.dollarCrateName(sp)
	if !IsPathSegmentKeyword(name) {
		return "::" + name
	}
	return name
}

func (st *tokenPrinter) printTT(tt *TokenTree) Spacing { return st.printTTExt(tt, false) }

func (st *tokenPrinter) printTTExt(tt *TokenTree, convertDollarCrate bool) Spacing {
	if tt.Group == nil {
		st.p.word(st.tokenString(tt.Token, convertDollarCrate))
		if tt.Token.Kind == TokDocComment {
			st.p.hardbreak()
		}
		return tt.Spacing
	}
	g := tt.Group
	open := g.Spacing.Open
	st.printMacCommon(nil, false, nil, g.Delim, &open, g.Stream, convertDollarCrate, g.DSpan.Entire())
	return g.Spacing.Close
}

func (st *tokenPrinter) printTTs(ts TokenStream) { st.printTTsExt(ts, false) }

func (st *tokenPrinter) printTTsExt(ts TokenStream, convertDollarCrate bool) {
	trees := ts.trees
	for i := range trees {
		tt := &trees[i]
		spacing := st.printTTExt(tt, convertDollarCrate)
		if i+1 < len(trees) {
			next := &trees[i+1]
			if spacing == SpacingAlone && st.spaceBetween(tt, next) {
				st.p.spaceBreak()
			} else if spacing != SpacingAlone && identsWouldMerge(tt, next) {
				st.p.spaceBreak()
			}
		}
	}
}

// printMacCommon is `print_mac_common`. header (optional) prints the
// macro path or keyword; ident (optional) is a macro definition's name;
// openSpacing nil means "not provided".
func (st *tokenPrinter) printMacCommon(header func(), hasBang bool, ident *base.Ident, delim Delimiter,
	openSpacing *Spacing, tts TokenStream, convertDollarCrate bool, span base.Span) {
	var cb ppBox
	if delim.Kind == DelimBrace {
		cb = st.p.cbox(ppIndentUnit)
	}
	if header != nil {
		header()
	}
	if hasBang {
		st.p.word("!")
	}
	if ident != nil {
		st.p.nbsp()
		st.printIdent(*ident)
	}
	if delim.Kind == DelimBrace {
		if header != nil || hasBang || ident != nil {
			st.p.nbsp()
		}
		st.p.word("{")
		openSpace := (openSpacing == nil || *openSpacing == SpacingAlone) && !tts.IsEmpty()
		if openSpace {
			st.p.spaceBreak()
		}
		ib := st.p.ibox(0)
		st.printTTsExt(tts, convertDollarCrate)
		st.p.end(ib)
		st.bclose(span, !openSpace, cb)
		return
	}
	st.p.word(TokenKindString(delim.OpenToken(base.Span{})))
	ib := st.p.ibox(0)
	st.printTTsExt(tts, convertDollarCrate)
	st.p.end(ib)
	st.p.word(TokenKindString(delim.CloseToken(base.Span{})))
}

// printIdent is `print_ident`: it guesses whether the identifier was
// written raw from its name and edition.
func (st *tokenPrinter) printIdent(id base.Ident) {
	st.p.word(st.identString(id))
}

func (st *tokenPrinter) identString(id base.Ident) string {
	name := id.Name
	if name == KwDollarCrate {
		return st.dollarCrateString(id.Span)
	}
	if len(name) > 1 && name[0] == '\'' && name[1:] != name {
		// is_raw_lifetime_guess
		bare := name[1:]
		if CanBeRaw(bare) && IsReservedLifetimeName(bare, st.editionOf(id.Span)) {
			return "'r#" + bare
		}
	}
	if CanBeRaw(name) && IsReservedName(name, st.editionOf(id.Span)) {
		return "r#" + name
	}
	return name
}

// bclose is `bclose_maybe_open`: it prints the comments before the end of
// span and the closing brace, then ends cb (if it is a real box).
func (st *tokenPrinter) bclose(span base.Span, noSpace bool, cb ppBox) {
	st.bcloseMaybeOpen(span, noSpace)
	st.p.end(cb)
}

func (st *tokenPrinter) bcloseMaybeOpen(span base.Span, noSpace bool) {
	hasComment := st.maybePrintComment(span.Hi)
	if !noSpace || hasComment {
		st.p.breakOffsetIfNotBOL(1, -ppIndentUnit)
	}
	st.p.word("}")
}

func identsWouldMerge(tt1, tt2 *TokenTree) bool {
	return tt1.Group == nil && tt1.Token.Kind == TokIdent && tt2.Group == nil && tt2.Token.Kind == TokIdent
}

func (st *tokenPrinter) spaceBetween(tt1, tt2 *TokenTree) bool {
	isPunct := func(tt *TokenTree) bool { return tt.Group == nil && tt.Token.IsPunct() }
	isTok := func(tt *TokenTree, k TokenKind) bool { return tt.Group == nil && tt.Token.Kind == k }
	isGroup := func(tt *TokenTree, k DelimKind) bool { return tt.Group != nil && tt.Group.Delim.Kind == k }

	if tt1.Group == nil && tt1.Token.Kind == TokDocComment && CommentKind(tt1.Token.a) == CommentLine {
		return false
	}
	if isTok(tt1, TokDot) && !isPunct(tt2) {
		return false
	}
	// The identifier rules match plain identifiers only, not ones
	// substituted for a metavariable (rustc's NtIdent).
	isPlainIdent := func(tt *TokenTree) bool { return isTok(tt, TokIdent) && !tt.Token.IsInterpolated() }
	if isTok(tt1, TokDollar) && isPlainIdent(tt2) {
		return false
	}
	if tt2.Group == nil && (tt2.Token.Kind == TokComma || tt2.Token.Kind == TokSemi || tt2.Token.Kind == TokDot) && !isPunct(tt1) {
		return false
	}
	if isPlainIdent(tt1) {
		sym, kind := tt1.Token.str(), IdentKind(tt1.Token.a)
		if isTok(tt2, TokBang) && (kind == IdentRaw || !IsReservedName(sym, st.editionOf(tt1.Token.Span))) {
			return false
		}
		if isGroup(tt2, DelimParen) && (kind == IdentRaw || sym == KwFn || sym == KwSelfUpper || sym == KwPub ||
			!IsReservedName(sym, st.editionOf(tt1.Token.Span))) {
			return false
		}
	}
	if isTok(tt1, TokPound) && isGroup(tt2, DelimBracket) {
		return false
	}
	return true
}

// ppPrinter is a port of rustc_ast_pretty::pp::Printer (Oppen's algorithm).
type ppPrinter struct {
	out            strings.Builder
	space          int
	buf            ppRing
	leftTotal      int
	rightTotal     int
	scanStack      intDeque
	printStack     []ppPrintFrame
	indent         int
	pending        int // pending indentation
	lastPrinted    ppToken
	hasLastPrinted bool
}

type ppBreaks uint8

const (
	ppConsistent ppBreaks = iota
	ppInconsistent
)

type ppTokKind uint8

const (
	ppString ppTokKind = iota
	ppBreak
	ppBegin
	ppEnd
)

type ppToken struct {
	kind ppTokKind
	str  string
	// break
	offset     int
	blankSpace int
	preBreak   byte // 0 for none
	// begin
	visual      bool
	beginOffset int
	breaks      ppBreaks
}

type ppPrintFrame struct {
	fits   bool
	indent int
	breaks ppBreaks
}

type ppEntry struct {
	tok  ppToken
	size int
}

// ppRing is a view onto a window of an infinite sequence (pp/ring.rs).
type ppRing struct {
	data   []ppEntry
	head   int // index in data of the first element
	offset int // abstract index of data[head]
}

func (r *ppRing) isEmpty() bool { return r.head == len(r.data) }
func (r *ppRing) push(e ppEntry) int {
	// Reclaim the popped prefix before append would grow the backing
	// array, so the buffer stays bounded by the live window (rustc's
	// VecDeque) instead of every token ever pushed.
	if r.head > 0 && len(r.data) == cap(r.data) && r.head >= len(r.data)/2 {
		n := copy(r.data, r.data[r.head:])
		clear(r.data[n:])
		r.data = r.data[:n]
		r.head = 0
	}
	idx := r.offset + len(r.data) - r.head
	r.data = append(r.data, e)
	return idx
}
func (r *ppRing) clear() {
	r.data = r.data[:0]
	r.head = 0
}
func (r *ppRing) indexOfFirst() int { return r.offset }
func (r *ppRing) first() *ppEntry   { return &r.data[r.head] }
func (r *ppRing) last() *ppEntry    { return &r.data[len(r.data)-1] }
func (r *ppRing) at(i int) *ppEntry { return &r.data[r.head+i-r.offset] }
func (r *ppRing) popFirst() ppEntry {
	e := r.data[r.head]
	r.head++
	r.offset++
	if r.head == len(r.data) {
		r.data = r.data[:0]
		r.head = 0
	}
	return e
}

type intDeque struct {
	data []int
	head int
}

func (d *intDeque) isEmpty() bool { return d.head == len(d.data) }
func (d *intDeque) pushBack(x int) {
	if d.head > 0 && len(d.data) == cap(d.data) && d.head >= len(d.data)/2 {
		n := copy(d.data, d.data[d.head:])
		d.data = d.data[:n]
		d.head = 0
	}
	d.data = append(d.data, x)
}
func (d *intDeque) back() int  { return d.data[len(d.data)-1] }
func (d *intDeque) popBack()   { d.data = d.data[:len(d.data)-1]; d.reset() }
func (d *intDeque) front() int { return d.data[d.head] }
func (d *intDeque) popFront()  { d.head++; d.reset() }
func (d *intDeque) reset() {
	if d.head == len(d.data) {
		d.data = d.data[:0]
		d.head = 0
	}
}

const (
	ppSizeInfinity = 0xffff
	ppMargin       = 78
	ppMinSpace     = 60
)

func (p *ppPrinter) init() { p.space = ppMargin }

type ppBox struct{}

func (p *ppPrinter) lastToken() (*ppToken, bool) {
	if !p.buf.isEmpty() {
		return &p.buf.last().tok, true
	}
	if p.hasLastPrinted {
		return &p.lastPrinted, true
	}
	return nil, false
}

func isHardbreakTok(t *ppToken) bool {
	return t.kind == ppBreak && t.offset == 0 && t.blankSpace == ppSizeInfinity && t.preBreak == 0
}

func (p *ppPrinter) scanEOF() {
	if !p.scanStack.isEmpty() {
		p.checkStack(0)
		p.advanceLeft()
	}
}

func (p *ppPrinter) scanBegin(t ppToken) ppBox {
	if p.scanStack.isEmpty() {
		p.leftTotal = 1
		p.rightTotal = 1
		p.buf.clear()
	}
	right := p.buf.push(ppEntry{tok: t, size: -p.rightTotal})
	p.scanStack.pushBack(right)
	return ppBox{}
}

func (p *ppPrinter) scanEnd() {
	if p.scanStack.isEmpty() {
		p.printEnd()
		return
	}
	right := p.buf.push(ppEntry{tok: ppToken{kind: ppEnd}, size: -1})
	p.scanStack.pushBack(right)
}

func (p *ppPrinter) scanBreak(t ppToken) {
	if p.scanStack.isEmpty() {
		p.leftTotal = 1
		p.rightTotal = 1
		p.buf.clear()
	} else {
		p.checkStack(0)
	}
	right := p.buf.push(ppEntry{tok: t, size: -p.rightTotal})
	p.scanStack.pushBack(right)
	p.rightTotal += t.blankSpace
}

func (p *ppPrinter) scanString(s string) {
	if p.scanStack.isEmpty() {
		p.printString(s)
		return
	}
	p.buf.push(ppEntry{tok: ppToken{kind: ppString, str: s}, size: len(s)})
	p.rightTotal += len(s)
	p.checkStream()
}

func (p *ppPrinter) checkStream() {
	for p.rightTotal-p.leftTotal > p.space {
		if p.scanStack.front() == p.buf.indexOfFirst() {
			p.scanStack.popFront()
			p.buf.first().size = ppSizeInfinity
		}
		p.advanceLeft()
		if p.buf.isEmpty() {
			break
		}
	}
}

func (p *ppPrinter) advanceLeft() {
	for p.buf.first().size >= 0 {
		left := p.buf.popFirst()
		switch left.tok.kind {
		case ppString:
			p.leftTotal += len(left.tok.str)
			p.printString(left.tok.str)
		case ppBreak:
			p.leftTotal += left.tok.blankSpace
			p.printBreak(left.tok, left.size)
		case ppBegin:
			p.printBegin(left.tok, left.size)
		case ppEnd:
			p.printEnd()
		}
		p.lastPrinted = left.tok
		p.hasLastPrinted = true
		if p.buf.isEmpty() {
			break
		}
	}
}

func (p *ppPrinter) checkStack(depth int) {
	for !p.scanStack.isEmpty() {
		index := p.scanStack.back()
		e := p.buf.at(index)
		switch e.tok.kind {
		case ppBegin:
			if depth == 0 {
				return
			}
			p.scanStack.popBack()
			e.size += p.rightTotal
			depth--
		case ppEnd:
			p.scanStack.popBack()
			e.size = 1
			depth++
		default:
			p.scanStack.popBack()
			e.size += p.rightTotal
			if depth == 0 {
				return
			}
		}
	}
}

func (p *ppPrinter) getTop() ppPrintFrame {
	if n := len(p.printStack); n > 0 {
		return p.printStack[n-1]
	}
	return ppPrintFrame{indent: 0, breaks: ppInconsistent}
}

func (p *ppPrinter) printBegin(t ppToken, size int) {
	if size > p.space {
		p.printStack = append(p.printStack, ppPrintFrame{indent: p.indent, breaks: t.breaks})
		if t.visual {
			p.indent = ppMargin - p.space
		} else {
			p.indent += t.beginOffset
			if p.indent < 0 {
				base.Bugf("pretty printer: negative indentation")
			}
		}
	} else {
		p.printStack = append(p.printStack, ppPrintFrame{fits: true})
	}
}

func (p *ppPrinter) printEnd() {
	n := len(p.printStack)
	f := p.printStack[n-1]
	p.printStack = p.printStack[:n-1]
	if !f.fits {
		p.indent = f.indent
	}
}

func (p *ppPrinter) printBreak(t ppToken, size int) {
	top := p.getTop()
	var fits bool
	switch {
	case top.fits:
		fits = true
	case top.breaks == ppConsistent:
		fits = false
	default:
		fits = size <= p.space
	}
	if fits {
		p.pending += t.blankSpace
		p.space -= t.blankSpace
		return
	}
	if t.preBreak != 0 {
		p.out.WriteByte(t.preBreak)
	}
	p.out.WriteByte('\n')
	indent := p.indent + t.offset
	p.pending = indent
	p.space = max(ppMargin-indent, ppMinSpace)
}

func (p *ppPrinter) printString(s string) {
	for ; p.pending > 0; p.pending-- {
		p.out.WriteByte(' ')
	}
	p.pending = 0
	p.out.WriteString(s)
	p.space -= len(s)
}

func (p *ppPrinter) ibox(indent int) ppBox {
	return p.scanBegin(ppToken{kind: ppBegin, beginOffset: indent, breaks: ppInconsistent})
}

func (p *ppPrinter) cbox(indent int) ppBox {
	return p.scanBegin(ppToken{kind: ppBegin, beginOffset: indent, breaks: ppConsistent})
}

func (p *ppPrinter) breakOffset(n, off int) {
	p.scanBreak(ppToken{kind: ppBreak, offset: off, blankSpace: n})
}

func (p *ppPrinter) end(ppBox) { p.scanEnd() }

func (p *ppPrinter) eof() string {
	p.scanEOF()
	return p.out.String()
}

func (p *ppPrinter) word(s string) { p.scanString(s) }

func (p *ppPrinter) spaceBreak() { p.breakOffset(1, 0) }

func (p *ppPrinter) hardbreak() { p.breakOffset(ppSizeInfinity, 0) }

func (p *ppPrinter) isBeginningOfLine() bool {
	t, ok := p.lastToken()
	return !ok || isHardbreakTok(t)
}

func (p *ppPrinter) breakOffsetIfNotBOL(n, off int) {
	if !p.isBeginningOfLine() {
		p.breakOffset(n, off)
		return
	}
	if off != 0 && !p.buf.isEmpty() {
		if last := &p.buf.last().tok; isHardbreakTok(last) {
			*last = ppToken{kind: ppBreak, offset: off, blankSpace: ppSizeInfinity}
		}
	}
}
