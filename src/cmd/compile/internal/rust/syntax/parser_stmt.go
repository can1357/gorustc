package syntax

import (
	"cmd/compile/internal/rust/base"
)

// This file ports rustc_parse::parser::stmt.

func (p *Parser) mkStmt(sp base.Span, k StmtKind) *Stmt {
	s := p.arena().stmts.new()
	s.Kind, s.Span = k, sp
	return s
}

// parseStmtWithoutRecovery parses one statement (rustc's
// parse_stmt_without_recovery); nil when nothing statement-like starts here.
// captureSemi includes a following `;` in the tokens of `let` statements;
// forceFullExpr parses expressions without the statement restriction.
func (p *Parser) parseStmtWithoutRecovery(captureSemi, forceFullExpr bool) *Stmt {
	aw := p.parseOuterAttrWrapper()
	lo := p.token.Span
	var nt *Stmt
	if p.eatMV(MetaVarStmt, func() { nt = p.parseStmtWithoutRecovery(false, false) }) {
		if nt != nil && len(aw.attrs) > 0 {
			prependStmtAttrs(nt, aw.attrs)
		}
		return nt
	}
	if p.token.IsKeyword(KwMut) && p.isKeywordAhead(1, KwLet) {
		p.fail(lo, "invalid variable declaration")
	}
	switch {
	case p.token.IsKeyword(KwSuper) && p.isKeywordAhead(1, KwLet):
		sup := p.token.Span
		p.bump()
		p.bump()
		local := p.parseLocal(SomeSpan(sup), aw.attrs)
		st := p.mkStmt(lo.To(p.prevToken.Span), local)
		st.Tokens = p.collectFromTrailing(aw.start, st.Span, captureSemi && p.token.Kind == TokSemi)
		return st
	case p.token.IsKeyword(KwLet):
		p.bump()
		local := p.parseLocal(OptSpan{}, aw.attrs)
		st := p.mkStmt(lo.To(p.prevToken.Span), local)
		st.Tokens = p.collectFromTrailing(aw.start, st.Span, captureSemi && p.token.Kind == TokSemi)
		return st
	case p.checkPath() && !p.token.IsQPathStart() && !p.isPathStartItem():
		st := p.parseStmtPathStart(lo, aw)
		trailing := false
		if _, ok := st.Kind.(*MacCallStmt); ok {
			trailing = p.token.Kind == TokSemi
		}
		st.Tokens = p.collectFromTrailing(aw.start, st.Span, trailing)
		return st
	}
	if it := p.parseItemCommon(aw, false, fnParseMode{reqName: reqNameAlways, ctx: fnCtxFree, reqBody: true, allowConstParams: true}, false); it != nil {
		st := p.mkStmt(lo.To(it.Span), &StmtItem{Item: it})
		st.Tokens = it.Tokens
		return st
	}
	if p.eat(TokSemi) {
		if len(aw.attrs) > 0 {
			p.fail(aw.attrs[len(aw.attrs)-1].Span, "expected statement after outer attribute")
		}
		return p.mkStmt(lo, &StmtEmpty{})
	}
	if p.token.Kind == TokCloseBrace && len(aw.attrs) > 0 {
		p.fail(aw.attrs[len(aw.attrs)-1].Span, "expected statement after outer attribute")
	}
	if p.token.IsCloseDelimOrEOF() && len(aw.attrs) == 0 {
		return nil
	}
	var r restrictions = resStmtExpr
	if forceFullExpr {
		r = 0
	}
	e, _ := p.parseExprResAfterAttrs(r, aw)
	if _, ok := e.Kind.(*ExprAssign); ok && p.token.IsKeyword(KwElse) {
		p.fail(p.token.Span, "`<assignment> ... else { ... }` is not allowed")
	}
	st := p.mkStmt(lo.To(e.Span), &StmtExpr{Expr: e})
	st.Tokens = p.collectFrom(aw.start, st.Span)
	return st
}

// prependStmtAttrs prepends outer attributes to a reparsed `$s:stmt`.
func prependStmtAttrs(s *Stmt, attrs []*Attribute) {
	pre := func(a []*Attribute) []*Attribute {
		return append(append([]*Attribute(nil), attrs...), a...)
	}
	switch k := s.Kind.(type) {
	case *Local:
		k.Attrs = pre(k.Attrs)
	case *StmtItem:
		k.Item.Attrs = pre(k.Item.Attrs)
	case *StmtExpr:
		k.Expr.Attrs = pre(k.Expr.Attrs)
	case *StmtSemi:
		k.Expr.Attrs = pre(k.Expr.Attrs)
	case *MacCallStmt:
		k.Attrs = pre(k.Attrs)
	}
}

func (p *Parser) parseStmtPathStart(lo base.Span, aw attrWrapper) *Stmt {
	path := p.parsePath(PathStyleExpr)
	if p.eat(TokBang) {
		return p.parseStmtMac(lo, aw, path)
	}
	var e *Expr
	if p.eat(TokOpenBrace) {
		e = p.parseExprStruct(nil, path)
	} else {
		e = p.mkExpr(lo.To(p.prevToken.Span), p.mkExprPath(nil, path))
	}
	p.withRes(resStmtExpr, func() {
		e = p.parseExprDotOrCallWith(aw.attrs, e, lo)
		if len(aw.attrs) > 0 {
			e.Tokens = p.collectFromTrailing(aw.start, e.Span, p.token.Kind == TokSemi || p.token.Kind == TokComma)
		}
		e, _ = p.parseExprAssocRest(unbounded, e)
	})
	return p.mkStmt(lo.To(p.prevToken.Span), &StmtExpr{Expr: e})
}

func (p *Parser) parseStmtMac(lo base.Span, aw attrWrapper, path Path) *Stmt {
	args := p.parseDelimArgs()
	hi := p.prevToken.Span
	style := MacStmtNoBraces
	if args.Delim.Kind == DelimBrace {
		style = MacStmtBraces
	}
	mac := &MacCall{Path: path, Args: args}
	closesStmt := false
	if p.token.Kind == TokCloseInvisible {
		if m, ok := p.token.CloseDelim(); ok && !m.Origin.ProcMacro && m.Origin.MetaVar.Tag == MetaVarStmt {
			closesStmt = true
		}
	}
	if style == MacStmtBraces && p.token.Kind != TokDot && p.token.Kind != TokQuestion ||
		p.token.Kind == TokSemi || p.token.Kind == TokEOF || closesStmt {
		return p.mkStmt(lo.To(hi), &MacCallStmt{Mac: mac, Style: style, Attrs: aw.attrs})
	}
	e := p.mkExpr(lo.To(hi), mac)
	e = p.parseExprDotOrCallWith(aw.attrs, e, lo)
	if len(aw.attrs) > 0 {
		e.Tokens = p.collectFromTrailing(aw.start, e.Span, p.token.Kind == TokSemi || p.token.Kind == TokComma)
	}
	e, _ = p.parseExprAssocRest(unbounded, e)
	return p.mkStmt(lo.To(hi), &StmtExpr{Expr: e})
}

func (p *Parser) parseLocal(super OptSpan, attrs []*Attribute) *Local {
	lo := p.prevToken.Span
	if super.Ok {
		lo = super.Span
	}
	if p.token.IsKeyword(KwConst) && p.lookAhead(1).IsIdent() {
		p.fail(lo.To(p.token.Span), "`const` and `let` are mutually exclusive")
	}
	pat, colon := p.parsePatBeforeTy("`let` bindings")
	l := &Local{Super: super, Pat: pat, Attrs: attrs}
	if colon {
		l.ColonSpan = SomeSpan(p.prevToken.Span)
		l.Ty = p.parseTy()
	}
	if p.eat(TokEq) {
		l.Init = p.parseExprRes(resInLet)
		if p.eatKeyword(KwElse) {
			if p.token.IsKeyword(KwIf) {
				p.fail(p.token.Span, "conditional `else if` is not supported for `let...else`")
			}
			l.Else = p.parseBlock()
		}
	} else if p.token.Kind != TokSemi && p.token.Kind != TokEOF {
		switch p.token.Kind {
		case TokPlusEq, TokMinusEq, TokStarEq, TokSlashEq, TokPercentEq, TokCaretEq, TokAndEq, TokOrEq, TokShlEq, TokShrEq:
			p.fail(p.token.Span, "can't reassign to an uninitialized variable")
		}
	}
	hi := p.prevToken.Span
	if p.token.Kind == TokSemi {
		hi = p.token.Span
	}
	l.Span = lo.To(hi)
	return l
}

// parseBlock parses `{ ... }`; inner attributes are not allowed.
func (p *Parser) parseBlock() *Block {
	attrs, blk := p.parseInnerAttrsAndBlock()
	if len(attrs) > 0 {
		p.fail(attrs[len(attrs)-1].Span, "an inner attribute is not permitted in this context")
	}
	return blk
}

func (p *Parser) parseInnerAttrsAndBlock() ([]*Attribute, *Block) {
	return p.parseBlockCommon(p.token.Span, BlockDefault)
}

func (p *Parser) parseBlockCommon(lo base.Span, mode BlockCheckMode) ([]*Attribute, *Block) {
	var blk *Block
	if p.eatMV(MetaVarBlock, func() { blk = p.parseBlock() }) {
		return nil, blk
	}
	if !p.eat(TokOpenBrace) {
		p.fail(p.token.Span, "expected `{`, found %s", p.tokenDescr())
	}
	attrs := p.parseInnerAttributes()
	return attrs, p.parseBlockTail(lo, mode)
}

// parseBlockTail parses statements up to and including the closing `}`.
func (p *Parser) parseBlockTail(lo base.Span, mode BlockCheckMode) *Block {
	var stmts []*Stmt
	for !p.eat(TokCloseBrace) {
		if p.token.Kind == TokEOF {
			p.fail(p.token.Span, "expected `}`, found end of input")
		}
		s := p.parseFullStmt()
		if s == nil {
			p.fail(p.token.Span, "expected statement, found %s", p.tokenDescr())
		}
		stmts = append(stmts, s)
	}
	b := p.arena().blocks.new()
	*b = Block{Stmts: stmts, Rules: mode, Span: lo.To(p.prevToken.Span)}
	return b
}

// parseFullStmt parses a statement including its trailing semicolon
// (rustc's parse_full_stmt); nil at a closing delimiter or EOF.
func (p *Parser) parseFullStmt() *Stmt {
	var nt *Stmt
	if p.eatMV(MetaVarStmt, func() { nt = p.parseStmtWithoutRecovery(false, true) }) {
		return nt
	}
	st := p.parseStmtWithoutRecovery(true, false)
	if st == nil {
		return nil
	}
	eatSemi := true
	switch k := st.Kind.(type) {
	case *StmtExpr:
		if p.token.Kind != TokEOF && ExprRequiresSemiToBeStmt(k.Expr) {
			if len(k.Expr.Attrs) > 0 && p.token.Kind != TokSemi && p.token.Kind != TokCloseBrace {
				p.fail(k.Expr.Span, "expected `;`, found %s (attributes on expressions in this position)", p.tokenDescr())
			}
			if p.token.Kind != TokSemi && p.token.Kind != TokCloseBrace {
				p.fail(p.token.Span, "expected `;`, found %s", p.tokenDescr())
			}
		}
	case *Local:
		p.expectSemi()
		eatSemi = false
	case *StmtEmpty, *StmtItem, *StmtSemi:
		eatSemi = false
	}
	if eatSemi && p.eat(TokSemi) {
		switch k := st.Kind.(type) {
		case *StmtExpr:
			st.Kind = &StmtSemi{Expr: k.Expr}
		case *MacCallStmt:
			k.Style = MacStmtSemicolon
		}
	}
	st.Span = st.Span.To(p.prevToken.Span)
	return st
}

func (p *Parser) expectSemi() {
	if !p.eat(TokSemi) {
		p.fail(p.token.Span, "expected `;`, found %s", p.tokenDescr())
	}
}
