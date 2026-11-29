package syntax

import (
	"fmt"

	"cmd/compile/internal/rust/base"
)

// This file ports the core of rustc_parse::parser (mod.rs): the parser
// state, token consumption, lookahead, metavariable sequences, token tree
// parsing and the token collection used to fill AST `Tokens` fields.

// restrictions are rustc's parser Restrictions bitflags.
type restrictions uint8

const (
	resStmtExpr restrictions = 1 << iota
	resNoStructLiteral
	resConstExpr
	resAllowLet
	resInIfGuard
	resIsPat
	resInLet
)

// Parser is a recursive-descent parser over a token stream. It is not safe
// for concurrent use; [Parser.Clone] makes an independent copy.
type Parser struct {
	sess      *ParseSess
	token     Token
	spacing   Spacing
	prevToken Token
	cursor    *TokenCursor
	// breakLastToken counts the leading parts of a glued token that
	// break_and_eat split off and consumed (0, 1 or 2); brokenParts holds
	// them so token collection ending here can append them.
	breakLastToken uint8
	brokenParts    [2]TokenTree
	restrictions   restrictions
	// metaExprMV lets meta items come from `$e:expr` expansions, as in
	// cfg predicates (rustc's AllowExprMetavar::Yes).
	metaExprMV bool
	// skeleton keeps fn bodies and const/static initializers unparsed
	// (see ParseFileSkeleton).
	skeleton bool
	// ar allocates this parser's AST nodes (parser_arena.go).
	ar *parseArena
	// edition cache for root-context positions: [edLo, edHi] maps to edVal.
	edLo, edHi base.Pos
	edVal      base.Edition
}

// parseFailure is the panic value carrying a syntax error to the nearest
// entry point.
type parseFailure struct{ err *ParseError }

// fail aborts parsing with an error at sp.
func (p *Parser) fail(sp base.Span, format string, args ...any) {
	panic(parseFailure{&ParseError{Span: sp, Msg: fmt.Sprintf(format, args...)}})
}

// catch converts a parse failure panic into *err; other panics propagate.
func (p *Parser) catch(err *error) {
	if r := recover(); r != nil {
		if f, ok := r.(parseFailure); ok {
			*err = f.err
			return
		}
		panic(r)
	}
}

// try runs f and reports whether it completed without a parse failure.
func (p *Parser) try(f func()) (err error) {
	defer p.catch(&err)
	f()
	return nil
}

func (p *Parser) tokenDescr() string { return tokenDescr(p.token) }

func tokenDescr(t Token) string {
	switch t.Kind {
	case TokEOF:
		return "end of input"
	case TokOpenInvisible, TokCloseInvisible:
		if m, ok := t.IsMetaVarSeq(); ok {
			return fmt.Sprintf("`%s` metavariable", m)
		}
		if t.Kind == TokCloseInvisible && t.a != 0 {
			return fmt.Sprintf("end of `%s` metavariable", t.Origin().MetaVar)
		}
		return "invisible delimiter"
	}
	return "`" + TokenKindString(t) + "`"
}

func (p *Parser) unexpectedErr() error {
	return &ParseError{Span: p.token.Span, Msg: "unexpected token: " + p.tokenDescr()}
}

func (p *Parser) unexpected() {
	panic(parseFailure{p.unexpectedErr().(*ParseError)})
}

func (p *Parser) ensureEOF() {
	if p.token.Kind != TokEOF {
		p.fail(p.token.Span, "macro expansion ignores %s and any tokens following", p.tokenDescr())
	}
}

// edition returns the edition of tokens with span sp.
func (p *Parser) edition(sp base.Span) base.Edition {
	if sp.Ctxt != base.RootCtxt {
		return sp.Ctxt.OuterExpnData().Edition
	}
	if sp.Lo >= p.edLo && sp.Lo <= p.edHi && p.edHi != 0 {
		return p.edVal
	}
	if sp.IsDummy() || p.sess.SourceMap == nil {
		return p.sess.DefaultEdition
	}
	f := p.sess.SourceMap.File(sp.Lo)
	if f == nil {
		return p.sess.DefaultEdition
	}
	p.edLo, p.edHi, p.edVal = f.Start, f.End(), f.Edition
	return f.Edition
}

// ed returns the edition of the current token.
func (p *Parser) ed() base.Edition { return p.edition(p.token.UninterpolatedSpan()) }

// tokEd returns the edition of t.
func (p *Parser) tokEd(t Token) base.Edition { return p.edition(t.UninterpolatedSpan()) }

func (p *Parser) bump() {
	next, sp := p.cursor.NextAndBump()
	p.breakLastToken = 0
	if next.Span.IsDummy() {
		next.Span = p.token.Span.WithCtxt(next.Span.Ctxt)
	}
	p.prevToken = p.token
	p.token = next
	p.spacing = sp
}

func (p *Parser) bumpWith(t Token, sp Spacing) {
	p.prevToken = p.token
	p.token = t
	p.spacing = sp
}

// lookAhead returns the token dist positions ahead.
func (p *Parser) lookAhead(dist int) Token {
	if dist == 0 {
		return p.token
	}
	if dist == 1 {
		if tt := p.cursor.LookAhead(1); tt != nil {
			if tt.Group == nil {
				return tt.Token
			}
			if !tt.Group.Delim.Skip() {
				return tt.Group.Delim.OpenToken(tt.Group.DSpan.Open)
			}
		} else if d, ds, ok := p.cursor.ParentDelim(); ok && !d.Skip() {
			return d.CloseToken(ds.Close)
		} else if !ok {
			return Token{Kind: TokEOF}
		}
	}
	c := p.cursor.Clone()
	var t Token
	for i := 0; i < dist; {
		t, _ = c.NextAndBump()
		i++
		if t.Kind == TokEOF {
			break
		}
	}
	return t
}

func (p *Parser) isKeywordAhead(dist int, kws ...string) bool {
	t := p.lookAhead(dist)
	for _, kw := range kws {
		if t.IsKeyword(kw) {
			return true
		}
	}
	return false
}

func (p *Parser) check(k TokenKind) bool { return p.token.Kind == k }

func (p *Parser) eat(k TokenKind) bool {
	if p.token.Kind == k {
		p.bump()
		return true
	}
	return false
}

func (p *Parser) expect(k TokenKind) {
	if !p.eat(k) {
		p.fail(p.token.Span, "expected `%s`, found %s", TokenKindString(Token{Kind: k}), p.tokenDescr())
	}
}

func (p *Parser) checkKeyword(kw string) bool { return p.token.IsKeyword(kw) }

func (p *Parser) eatKeyword(kw string) bool {
	if p.token.IsKeyword(kw) {
		p.bump()
		return true
	}
	return false
}

func (p *Parser) expectKeyword(kw string) {
	if !p.eatKeyword(kw) {
		p.fail(p.token.Span, "expected `%s`, found %s", kw, p.tokenDescr())
	}
}

func (p *Parser) eatForcedKeyword(kw string) bool {
	if p.token.IsForcedKeyword(kw) {
		p.bump()
		return true
	}
	return false
}

// isKwFollowedByIdent reports whether the current token is kw followed by
// a non-reserved identifier.
func (p *Parser) isKwFollowedByIdent(kw string) bool {
	if !p.token.IsKeyword(kw) {
		return false
	}
	t := p.lookAhead(1)
	return t.IsNonReservedIdent(p.tokEd(t))
}

func (p *Parser) checkIdent() bool { return p.token.Kind == TokIdent }

func (p *Parser) checkPath() bool { return p.token.IsPathStart(p.ed()) }

func (p *Parser) checkType() bool { return p.token.CanBeginType(p.ed()) }

func (p *Parser) checkPlus() bool { return p.token.IsLikePlus() }

func (p *Parser) checkConstArg() bool {
	return p.token.CanBeginConstArg() || (p.token.IsKeyword(KwConst) && p.lookAhead(1).Kind == TokOpenBrace)
}

func (p *Parser) checkConstClosure() bool {
	if !p.token.IsKeyword(KwConst) {
		return false
	}
	t := p.lookAhead(1)
	switch t.Kind {
	case TokOrOr, TokOr:
		return true
	case TokIdent:
		return t.IdentKind() != IdentRaw && (t.str() == KwMove || t.str() == KwUse || t.str() == KwStatic)
	}
	return false
}

func (p *Parser) checkInlineConst(dist int) bool {
	if !p.isKeywordAhead(dist, KwConst) {
		return false
	}
	t := p.lookAhead(dist + 1)
	return t.Kind == TokOpenBrace || t.IsMetaVarBlock()
}

// breakAndEat consumes a token of kind k, splitting a glued token whose
// first part is k (rustc's break_and_eat).
func (p *Parser) breakAndEat(k TokenKind) bool {
	if p.token.Kind == k {
		p.bump()
		return true
	}
	first, second, ok := p.token.BreakTwo(1)
	if !ok || first.Kind != k {
		return false
	}
	if p.breakLastToken < 2 {
		p.brokenParts[p.breakLastToken] = TokenTree{Token: first, Spacing: SpacingJoint}
	}
	p.breakLastToken++
	n := p.breakLastToken
	p.token = first
	p.bumpWith(second, p.spacing)
	p.breakLastToken = n
	return true
}

func (p *Parser) eatPlus() bool { return p.breakAndEat(TokPlus) }

func (p *Parser) expectAnd() {
	if !p.breakAndEat(TokAnd) {
		p.unexpected()
	}
}

func (p *Parser) expectOr() {
	if !p.breakAndEat(TokOr) {
		p.unexpected()
	}
}

func (p *Parser) eatLt() bool { return p.breakAndEat(TokLt) }

func (p *Parser) expectLt() {
	if !p.eatLt() {
		p.unexpected()
	}
}

func (p *Parser) expectGt() {
	if !p.breakAndEat(TokGt) {
		p.fail(p.token.Span, "expected `>`, found %s", p.tokenDescr())
	}
}

// metaVarOpen returns the metavariable kind of the current token if it
// opens a metavariable expansion matching match.
func (p *Parser) metaVarOpen(match func(MetaVarKind) bool) bool {
	m, ok := p.token.IsMetaVarSeq()
	return ok && match(m)
}

// eatMetaVarSeq consumes a metavariable expansion group whose kind
// satisfies match, parsing its content with f (rustc's
// eat_metavar_seq_with_matcher). It reports whether the group was present.
func (p *Parser) eatMetaVarSeq(match func(MetaVarKind) bool, f func()) bool {
	if p.token.Kind != TokOpenInvisible || !p.metaVarOpen(match) {
		return false
	}
	p.bump()
	f()
	if p.token.Kind == TokCloseInvisible && p.token.a != 0 {
		p.bump()
		return true
	}
	p.fail(p.token.Span, "expected end of metavariable expansion, found %s", p.tokenDescr())
	return false
}

// eatMV is eatMetaVarSeq for a metavariable tag.
func (p *Parser) eatMV(tag MetaVarTag, f func()) bool {
	if p.token.Kind != TokOpenInvisible || p.token.a != 1+uint8(tag) {
		return false
	}
	return p.eatMetaVarSeq(func(m MetaVarKind) bool { return m.Tag == tag }, f)
}

// checkNoexpectPastCloseDelim checks the first token after the group the
// cursor is in.
func (p *Parser) checkNoexpectPastCloseDelim(k TokenKind) bool {
	tt := p.cursor.LookAheadPastCloseDelim()
	return tt != nil && tt.Group == nil && tt.Token.Kind == k
}

// parseTokenTree consumes one token tree.
func (p *Parser) parseTokenTree() TokenTree {
	if _, ok := p.token.OpenDelim(); ok {
		tree := *p.cursor.EnclosingDelim()
		p.cursor.BumpToEnd()
		p.bump() // close delimiter
		p.bump()
		return tree
	}
	if p.token.IsCloseDelimOrEOF() {
		base.Bugf("parseTokenTree at %s", p.tokenDescr())
	}
	sp := p.spacing
	p.bump()
	return TokenTree{Token: p.prevToken, Spacing: sp}
}

func (p *Parser) parseTokens() TokenStream {
	var b TokenStreamBuilder
	for !p.token.IsCloseDelimOrEOF() {
		b.Push(p.parseTokenTree())
	}
	return b.Build()
}

func (p *Parser) withRes(r restrictions, f func()) {
	old := p.restrictions
	p.restrictions = r
	defer func() { p.restrictions = old }()
	f()
}

// tokenUninterpolatedSpan is the span of the current token: the
// identifier's own span for an interpolated identifier, the first inner
// token's span for a metavariable group.
func (p *Parser) tokenUninterpolatedSpan() base.Span {
	if p.token.Kind == TokOpenInvisible && p.token.a != 0 {
		return p.lookAhead(1).Span
	}
	return p.token.UninterpolatedSpan()
}

func (p *Parser) prevTokenUninterpolatedSpan() base.Span {
	if p.prevToken.Kind == TokOpenInvisible && p.prevToken.a != 0 {
		return p.token.Span
	}
	return p.prevToken.UninterpolatedSpan()
}

// collectPos marks where the current token's tree starts, for token
// collection.
type collectPos struct {
	pos     CursorPos
	hoisted CursorPos // pos moved out of skipped groups it starts
	ok      bool
}

// startCollect returns the position of the current token.
func (p *Parser) startCollect() collectPos {
	pos := p.cursor.TokenStart()
	return collectPos{pos: pos, hoisted: p.cursor.HoistStart(pos), ok: p.breakLastToken == 0}
}

// collectFrom returns the token trees consumed since start (rustc's
// collect_tokens): the slice of the token stream from the start token to
// the previous token, plus the split-off parts of a broken last token.
func (p *Parser) collectFrom(start collectPos, sp base.Span) TokenStream {
	end := p.cursor.TokenStart()
	ts := p.cursor.Slice(p.collectStart(start, end, sp), end)
	if p.breakLastToken > 0 {
		trees := make([]TokenTree, 0, ts.Len()+int(p.breakLastToken))
		trees = append(trees, ts.Trees()...)
		trees = append(trees, p.brokenParts[:p.breakLastToken]...)
		trees[len(trees)-1].Spacing = SpacingAlone
		return NewTokenStream(trees)
	}
	return ts
}

// collectFromTrailing is collectFrom that, when trailing is set, also
// includes the current (not yet consumed) token, as rustc's
// `Trailing::Yes`.
func (p *Parser) collectFromTrailing(start collectPos, sp base.Span, trailing bool) TokenStream {
	if !trailing || p.breakLastToken > 0 {
		return p.collectFrom(start, sp)
	}
	end := p.cursor.LastTreeStart()
	end.Index++
	return p.cursor.Slice(p.collectStart(start, end, sp), end)
}

// collectStart picks the start position matching end's stream level.
func (p *Parser) collectStart(start collectPos, end CursorPos, sp base.Span) CursorPos {
	switch {
	case !start.ok:
		base.Unsupportedf(sp, "token collection starting inside a split token")
	case start.pos.Depth == end.Depth:
		return start.pos
	case start.hoisted.Depth == end.Depth:
		return start.hoisted
	}
	base.Unsupportedf(sp, "token collection across proc-macro invisible delimiters")
	return CursorPos{}
}

// seqSep describes a separated sequence.
type seqSep struct {
	sep           TokenKind
	hasSep        bool
	trailingAllow bool
}

var commaSep = seqSep{sep: TokComma, hasSep: true, trailingAllow: true}

// parseSeqToBeforeEnd parses elements with f separated by sep until a
// token of kind close (or any closing delimiter / EOF). It reports whether
// a trailing separator was present.
func (p *Parser) parseSeqToBeforeEnd(close TokenKind, sep seqSep, f func()) bool {
	first := true
	trailing := false
	for p.token.Kind != close && !p.token.IsCloseDelimOrEOF() {
		if sep.hasSep {
			if first {
				first = false
			} else {
				p.expect(sep.sep)
			}
		}
		if sep.trailingAllow && p.token.Kind == close {
			trailing = true
			break
		}
		f()
	}
	return trailing
}

func (p *Parser) parseSeqToEnd(close TokenKind, sep seqSep, f func()) bool {
	t := p.parseSeqToBeforeEnd(close, sep, f)
	p.expect(close)
	return t
}

func (p *Parser) parseDelimCommaSeq(open, close TokenKind, f func()) bool {
	p.expect(open)
	return p.parseSeqToEnd(close, commaSep, f)
}

func (p *Parser) parseParenCommaSeq(f func()) bool {
	return p.parseDelimCommaSeq(TokOpenParen, TokCloseParen, f)
}
