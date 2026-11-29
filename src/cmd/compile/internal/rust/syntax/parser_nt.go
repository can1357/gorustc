package syntax

// This file ports rustc_parse::parser::nonterminal and the MetaVarKind
// computation of rustc_expand's transcribe_pnr.

func ntMayBeIdent(m MetaVarKind) bool {
	switch m.Tag {
	case MetaVarStmt, MetaVarPat, MetaVarExpr, MetaVarTy, MetaVarMeta, MetaVarPath, MetaVarLiteral:
		return true
	}
	return false
}

func (p *Parser) nonterminalMayBeginWith(kind NonterminalKind) bool {
	t := p.token
	ed := p.ed()
	switch kind.Tag {
	case MetaVarExpr:
		if kind.Expr == NtExpr {
			return (t.CanBeginExpr(ed) || t.IsKeyword(KwUnderscore)) && !t.IsKeyword(KwLet)
		}
		return t.CanBeginExpr(ed) && !t.IsKeyword(KwLet) && !t.IsKeyword(KwConst)
	case MetaVarTy:
		return t.CanBeginType(ed)
	case MetaVarIdent:
		return t.Kind == TokIdent && t.str() != KwUnderscore
	case MetaVarLiteral:
		return t.CanBeginLiteralMaybeMinus()
	case MetaVarVis:
		switch t.Kind {
		case TokComma, TokIdent:
			return true
		case TokOpenInvisible:
			if _, ok := t.IsMetaVarSeq(); ok {
				return true
			}
		}
		return t.CanBeginType(ed)
	case MetaVarBlock:
		switch t.Kind {
		case TokOpenBrace:
			return true
		case TokOpenInvisible:
			if m, ok := t.IsMetaVarSeq(); ok {
				switch m.Tag {
				case MetaVarBlock, MetaVarStmt, MetaVarExpr, MetaVarLiteral:
					return true
				}
			}
		}
		return false
	case MetaVarPath, MetaVarMeta:
		switch t.Kind {
		case TokPathSep, TokIdent:
			return true
		case TokOpenInvisible:
			if m, ok := t.IsMetaVarSeq(); ok {
				return ntMayBeIdent(m)
			}
		}
		return false
	case MetaVarPat:
		return t.CanBeginPattern(kind.Pat)
	case MetaVarLifetime:
		return t.Kind == TokLifetime
	case MetaVarGuard:
		if m, ok := t.IsMetaVarSeq(); ok && m.Tag == MetaVarGuard {
			return true
		}
		return t.IsKeyword(KwIf)
	}
	// tt, item, stmt
	if t.Kind == TokEOF {
		return false
	}
	_, isClose := t.CloseDelim()
	return !isClose
}

func (p *Parser) parseNonterminal(kind NonterminalKind) NtResult {
	r := NtResult{Kind: kind}
	if kind.Tag == MetaVarTT {
		r.TT = p.parseTokenTree()
		return r
	}
	if kind.Tag == MetaVarIdent {
		id, ik, ok := p.token.Ident()
		if !ok || id.Name == KwUnderscore {
			p.fail(p.token.Span, "expected ident, found %s", p.tokenDescr())
		}
		p.bump()
		r.Ident, r.IdentKind = id, ik
		return r
	}
	if kind.Tag == MetaVarLifetime {
		id, ik, ok := p.token.Lifetime()
		if !ok {
			p.fail(p.token.Span, "expected a lifetime, found %s", p.tokenDescr())
		}
		p.bump()
		r.Ident, r.IdentKind = id, ik
		return r
	}
	start := p.startCollect()
	m := MetaVarKind{Tag: kind.Tag}
	switch kind.Tag {
	case MetaVarItem:
		it := p.parseItem()
		if it == nil {
			p.fail(p.token.Span, "expected an item keyword")
		}
		r.Node = it
	case MetaVarBlock:
		r.Node = p.parseBlock()
	case MetaVarStmt:
		s := p.parseStmtWithoutRecovery(false, false)
		if s == nil {
			p.fail(p.token.Span, "expected a statement")
		}
		r.Node = s
	case MetaVarPat:
		if kind.Pat == NtPatWithOr {
			r.Node = p.parsePatNoTopGuard()
		} else {
			r.Node = p.parsePatNoTopAlt()
		}
		m.Pat = kind.Pat
	case MetaVarExpr:
		e := p.parseExprForceCollect()
		r.Node = e
		m.Expr = kind.Expr
		switch k := e.Kind.(type) {
		case *ExprLit:
			m.CanBeginLiteralMaybeMinus, m.CanBeginStringLiteral = true, true
		case *ExprUnary:
			if _, ok := k.Expr.Kind.(*ExprLit); ok && k.Op == UnNeg {
				m.CanBeginLiteralMaybeMinus = true
			}
		}
	case MetaVarLiteral:
		r.Node = p.parseLiteralMaybeMinus()
	case MetaVarTy:
		t := p.parseTy()
		r.Node = t
		if tp, ok := t.Kind.(*TyPath); ok && tp.QSelf == nil {
			m.IsPath = true
		}
	case MetaVarPath:
		path := p.parsePath(PathStyleType)
		r.Node = &path
	case MetaVarMeta:
		ai := p.parseAttrItem()
		r.Node = &ai
		_, m.HasMetaForm = ai.MetaKind()
	case MetaVarVis:
		v := p.parseVisibility()
		r.Node = &v
	case MetaVarGuard:
		r.Node = p.expectMatchArmGuard()
	}
	r.MetaVar = m
	r.Tokens = p.collectFrom(start, p.prevToken.Span)
	return r
}
