package syntax

import (
	"cmd/compile/internal/rust/base"
)

// This file ports rustc_parse::parser::pat.

func (p *Parser) mkPat(sp base.Span, k PatKind) *Pat {
	x := p.arena().pats.new()
	x.Kind, x.Span = k, sp
	return x
}

// parsePatAllowTopGuard parses a pattern admitting or-patterns and a guard
// at the top level.
func (p *Parser) parsePatAllowTopGuard() *Pat {
	pat := p.parsePatNoTopGuard()
	if !p.eatKeyword(KwIf) {
		return pat
	}
	g := p.parseGuardAfterIf()
	return p.mkPat(pat.Span.To(g.SpanWithLeadingIf), &PatGuard{Pat: pat, Guard: g})
}

// parseGuardAfterIf parses the condition of a guard whose `if` was eaten.
func (p *Parser) parseGuardAfterIf() *Guard {
	if g := p.eatMetaVarGuard(); g != nil {
		return g
	}
	lead := p.prevToken.Span
	cond := p.parseExpr()
	return &Guard{Cond: cond, SpanWithLeadingIf: lead.To(cond.Span)}
}

// eatMetaVarGuard consumes a `$g:guard` expansion.
func (p *Parser) eatMetaVarGuard() *Guard {
	var g *Guard
	p.eatMV(MetaVarGuard, func() {
		p.expectKeyword(KwIf)
		g = p.parseGuardAfterIf()
	})
	return g
}

func (p *Parser) parsePatNoTopAlt() *Pat { return p.parsePatWithRangePat(true) }

func (p *Parser) parsePatNoTopGuard() *Pat {
	var leading base.Span
	hasLeading := false
	if p.eat(TokOr) {
		leading, hasLeading = p.prevToken.Span, true
	}
	first := p.parsePatNoTopAlt()
	if p.token.Kind != TokOr {
		if hasLeading {
			return p.mkPat(leading.To(p.prevToken.Span), &PatOr{Pats: []*Pat{first}})
		}
		return first
	}
	lo := first.Span
	if hasLeading {
		lo = leading
	}
	pats := []*Pat{first}
	for p.eat(TokOr) {
		pats = append(pats, p.parsePatNoTopAlt())
	}
	return p.mkPat(lo.To(p.prevToken.Span), &PatOr{Pats: pats})
}

// parseFnParamPatColon parses a parameter pattern and an optional `:`.
func (p *Parser) parseFnParamPatColon() (*Pat, bool) {
	return p.parsePatBeforeTy("function parameters")
}

// parsePatBeforeTy parses a pattern possibly followed by `:` (let, params).
func (p *Parser) parsePatBeforeTy(what string) (*Pat, bool) {
	pat := p.parsePatNoTopGuard()
	colon := p.eat(TokColon)
	if _, ok := pat.Kind.(*PatOr); ok {
		p.fail(pat.Span, "top-level or-patterns are not allowed in %s", what)
	}
	return pat, colon
}

func (p *Parser) eatMetaVarPat() *Pat {
	var pat *Pat
	if p.eatMetaVarSeq(func(m MetaVarKind) bool {
		return m.Tag == MetaVarPat && (m.Pat == NtPatParam || m.Pat == NtPatParamInferred)
	}, func() { pat = p.parsePatNoTopAlt() }) {
		return pat
	}
	if p.eatMetaVarSeq(func(m MetaVarKind) bool { return m.Tag == MetaVarPat && m.Pat == NtPatWithOr },
		func() { pat = p.parsePatNoTopGuard() }) {
		return pat
	}
	return nil
}

func (p *Parser) parsePatWithRangePat(allowRangePat bool) *Pat {
	if pat := p.eatMetaVarPat(); pat != nil {
		return pat
	}
	lo := p.token.Span
	var kind PatKind
	switch {
	case p.check(TokAnd) || p.check(TokAndAnd):
		p.expectAnd()
		if p.token.Kind == TokLifetime {
			p.fail(p.token.Span, "unexpected lifetime in pattern")
		}
		pin, m := p.parsePinAndMut()
		kind = &PatRef{Pat: p.parsePatWithRangePat(false), Pinned: pin, Mut: m}
	case p.check(TokOpenParen):
		kind = p.parsePatTupleOrParens()
	case p.check(TokOpenBracket):
		var pats []*Pat
		p.parseDelimCommaSeq(TokOpenBracket, TokCloseBracket, func() { pats = append(pats, p.parsePatAllowTopGuard()) })
		kind = &PatSlice{Pats: pats}
	case p.check(TokDotDot) && !p.isPatRangeEndStart(1):
		p.bump()
		kind = &PatRest{}
	case p.check(TokDotDotDot) && !p.isPatRangeEndStart(1):
		p.fail(lo, "unexpected `...`")
	case p.token.IsRangeSeparator():
		end, endSpan := p.parseRangeEnd()
		if end == RangeEndIncludedDotDotDot {
			p.fail(endSpan, "range-to patterns with `...` are not allowed")
		}
		kind = &PatRange{End: p.parsePatRangeEnd(), EndKind: end, EndSpan: endSpan}
	case p.eat(TokBang):
		kind = &PatNever{}
	case p.eatKeyword(KwUnderscore):
		kind = &PatWild{}
	case p.eatKeyword(KwMut):
		kind = p.parsePatIdentMut()
	case p.eatKeyword(KwRef):
		pin, m := p.parsePinAndMut()
		kind = p.parsePatIdent(BindingMode{ByRef: ByRef{Yes: true, Pinned: pin, Mut: m}})
	case p.token.IsKeyword(KwBox):
		p.fail(lo, "box patterns have been removed")
	case p.checkInlineConst(0):
		ce := p.parseConstBlock(lo.To(p.token.Span))
		if p.token.IsRangeSeparator() {
			end, sp := p.parseRangeEnd()
			kind = p.parsePatRangeBeginWith(ce, end, sp)
		} else {
			kind = &PatExpr{Expr: ce}
		}
	case p.eatForcedKeyword(KwDeref):
		p.expect(TokOpenParen)
		kind = &PatDeref{Pat: p.parsePatAllowTopGuard()}
		p.expect(TokCloseParen)
	case p.canBeIdentPat():
		kind = p.parsePatIdent(BindingMode{})
	case p.isStartOfPatWithPath():
		var q *QSelf
		var path Path
		if p.token.IsQPathStart() {
			q, path = p.parseQPath(PathStylePat)
		} else {
			path = p.parsePath(PathStylePat)
		}
		sp := lo.To(p.prevToken.Span)
		switch {
		case q == nil && p.check(TokBang):
			p.bump()
			kind = &MacCall{Path: path, Args: p.parseDelimArgs()}
		case p.token.IsRangeSeparator():
			end, esp := p.parseRangeEnd()
			kind = p.parsePatRangeBeginWith(p.mkExpr(sp, p.mkExprPath(q, path)), end, esp)
		case p.check(TokOpenBrace):
			p.bump()
			fields, rest := p.parsePatFields()
			p.bump()
			kind = &PatStruct{QSelf: q, Path: path, Fields: fields, Rest: rest}
		case p.check(TokOpenParen):
			var pats []*Pat
			p.parseParenCommaSeq(func() { pats = append(pats, p.parsePatAllowTopGuard()) })
			kind = &PatTupleStruct{QSelf: q, Path: path, Pats: pats}
		default:
			kind = &PatPath{QSelf: q, Path: path}
		}
	default:
		if !p.token.CanBeginLiteralMaybeMinus() {
			p.fail(p.token.Span, "expected pattern, found %s", p.tokenDescr())
		}
		begin := p.parseLiteralMaybeMinus()
		if p.token.IsRangeSeparator() {
			end, sp := p.parseRangeEnd()
			kind = p.parsePatRangeBeginWith(begin, end, sp)
		} else {
			kind = &PatExpr{Expr: begin}
		}
	}
	pat := p.mkPat(lo.To(p.prevToken.Span), kind)
	if p.token.Kind == TokAt {
		p.fail(p.token.Span, "left-hand side of `@` must be a binding")
	}
	if !allowRangePat {
		if r, ok := pat.Kind.(*PatRange); ok && r.EndKind != RangeEndIncludedDotDotDot {
			p.fail(pat.Span, "the range pattern here has ambiguous interpretation")
		}
	}
	return pat
}

func (p *Parser) parsePatTupleOrParens() PatKind {
	var fields []*Pat
	trailing := p.parseParenCommaSeq(func() { fields = append(fields, p.parsePatAllowTopGuard()) })
	if len(fields) == 1 && !trailing && !fields[0].IsRest() {
		return &PatParen{Pat: fields[0]}
	}
	return &PatTuple{Pats: fields}
}

func (p *Parser) parsePatIdentMut() PatKind {
	byRef := p.parseByRef()
	if m, ok := p.token.IsMetaVarSeq(); ok && m.Tag == MetaVarPat {
		p.fail(p.token.Span, "expected identifier, found metavariable")
	}
	pat := p.parsePatNoTopAlt()
	if k, ok := pat.Kind.(*PatIdent); ok && !k.Binding.ByRef.Yes && k.Binding.Mut == MutNot {
		k.Binding.ByRef = byRef
		k.Binding.Mut = MutMut
		return k
	}
	p.fail(pat.Span, "`mut` must be attached to each individual binding")
	return nil
}

func (p *Parser) parseByRef() ByRef {
	if p.eatKeyword(KwRef) {
		pin, m := p.parsePinAndMut()
		return ByRef{Yes: true, Pinned: pin, Mut: m}
	}
	return ByRef{}
}

func (p *Parser) parseRangeEnd() (RangeEnd, base.Span) {
	var re RangeEnd
	switch p.token.Kind {
	case TokDotDotDot:
		re = RangeEndIncludedDotDotDot
	case TokDotDotEq:
		re = RangeEndIncludedDotDotEq
	case TokDotDot:
		re = RangeEndExcluded
	default:
		base.Bugf("parseRangeEnd at %s", p.tokenDescr())
	}
	p.bump()
	return re, p.prevToken.Span
}

func (p *Parser) parsePatRangeBeginWith(begin *Expr, re RangeEnd, sp base.Span) PatKind {
	var end *Expr
	if p.isPatRangeEndStart(0) {
		end = p.parsePatRangeEnd()
	} else if re != RangeEndExcluded {
		p.fail(sp, "inclusive range with no end")
	}
	return &PatRange{Start: begin, End: end, EndKind: re, EndSpan: sp}
}

func (p *Parser) isPatRangeEndStart(dist int) bool {
	if p.checkInlineConst(dist) {
		return true
	}
	t := p.lookAhead(dist)
	return t.IsPathStart(p.tokEd(t)) || t.Kind == TokDot || t.Kind == TokLiteral || t.Kind == TokMinus ||
		t.IsBoolLit() || t.IsMetaVarExpr() || t.IsLifetime()
}

func (p *Parser) parsePatRangeEnd() *Expr {
	if p.checkInlineConst(0) {
		return p.parseConstBlock(p.token.Span)
	}
	if p.checkPath() {
		lo := p.token.Span
		var q *QSelf
		var path Path
		if p.token.IsQPathStart() {
			q, path = p.parseQPath(PathStylePat)
		} else {
			path = p.parsePath(PathStylePat)
		}
		return p.mkExpr(lo.To(p.prevToken.Span), p.mkExprPath(q, path))
	}
	return p.parseLiteralMaybeMinus()
}

func (p *Parser) isStartOfPatWithPath() bool {
	return p.checkPath() || p.token.IsIdent() && !p.token.IsBoolLit() && !p.token.IsKeyword(KwIn)
}

func (p *Parser) canBeIdentPat() bool {
	if !p.checkIdent() || p.token.IsBoolLit() || p.token.IsPathSegmentKeyword() || p.token.IsKeyword(KwIn) {
		return false
	}
	switch p.lookAhead(1).Kind {
	case TokOpenParen, TokOpenBrace, TokDotDotDot, TokDotDotEq, TokDotDot, TokPathSep, TokBang:
		return false
	}
	return true
}

func (p *Parser) parsePatIdent(bm BindingMode) PatKind {
	ident := p.parseIdent()
	var sub *Pat
	if p.eat(TokAt) {
		sub = p.parsePatNoTopAlt()
	}
	if p.token.Kind == TokOpenParen {
		p.fail(p.prevToken.Span, "expected identifier, found enum pattern")
	}
	return p.mkPatIdent(bm, ident, sub)
}

func (p *Parser) parsePatFields() ([]*PatField, PatFieldsRest) {
	var fields []*PatField
	var rest PatFieldsRest
	ateComma := true
	for p.token.Kind != TokCloseBrace {
		if !ateComma {
			p.fail(p.token.Span, "expected `,`")
		}
		ateComma = false
		if p.check(TokDotDot) {
			rest = PatFieldsRest{Rest: true, Span: p.token.Span}
			p.bump()
			if p.token.Kind != TokCloseBrace {
				p.fail(p.token.Span, "expected `}`, found %s", p.tokenDescr())
			}
			break
		}
		if p.check(TokDotDotDot) || p.checkKeyword(KwUnderscore) {
			p.fail(p.token.Span, "expected field pattern, found %s", p.tokenDescr())
		}
		start := p.startCollect()
		attrs := p.parseOuterAttributes()
		lo := p.token.Span
		f := p.parsePatField(lo, attrs)
		ateComma = p.eat(TokComma)
		f.Tokens = p.collectFrom(start, f.Span)
		fields = append(fields, f)
	}
	return fields, rest
}

func (p *Parser) parsePatField(lo base.Span, attrs []*Attribute) *PatField {
	if p.lookAhead(1).Kind == TokColon {
		name := p.parseFieldName()
		p.bump()
		pat := p.parsePatAllowTopGuard()
		return &PatField{Ident: name, Pat: pat, Attrs: attrs, Span: lo.To(pat.Span)}
	}
	if p.token.IsKeyword(KwBox) {
		p.fail(p.token.Span, "box patterns have been removed")
	}
	boxed := p.token.Span
	m := p.parseMutability()
	br := p.parseByRef()
	name := p.parseIdent()
	hi := p.prevToken.Span
	pat := p.mkPat(boxed.To(hi), p.mkPatIdent(BindingMode{ByRef: br, Mut: m}, name, nil))
	return &PatField{Ident: name, Pat: pat, IsShorthand: true, Attrs: attrs, Span: lo.To(hi)}
}
