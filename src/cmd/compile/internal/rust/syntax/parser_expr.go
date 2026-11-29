package syntax

import (
	"strings"

	"cmd/compile/internal/rust/base"
)

// This file ports rustc_parse::parser::expr and the operator tables of
// rustc_ast::util::{parser, classify}.

type assocOpKind uint8

const (
	opBinary assocOpKind = iota
	opAssignOp
	opAssign
	opCast
	opRange
)

type assocOp struct {
	kind   assocOpKind
	bin    BinOpKind
	assign AssignOpKind
	limits RangeLimits
}

func assocOpFromToken(t Token) (assocOp, bool) {
	b := func(k BinOpKind) (assocOp, bool) { return assocOp{kind: opBinary, bin: k}, true }
	a := func(k AssignOpKind) (assocOp, bool) { return assocOp{kind: opAssignOp, assign: k}, true }
	switch t.Kind {
	case TokEq:
		return assocOp{kind: opAssign}, true
	case TokPlus:
		return b(BinAdd)
	case TokMinus:
		return b(BinSub)
	case TokStar:
		return b(BinMul)
	case TokSlash:
		return b(BinDiv)
	case TokPercent:
		return b(BinRem)
	case TokCaret:
		return b(BinBitXor)
	case TokAnd:
		return b(BinBitAnd)
	case TokOr:
		return b(BinBitOr)
	case TokShl:
		return b(BinShl)
	case TokShr:
		return b(BinShr)
	case TokPlusEq:
		return a(AddAssign)
	case TokMinusEq:
		return a(SubAssign)
	case TokStarEq:
		return a(MulAssign)
	case TokSlashEq:
		return a(DivAssign)
	case TokPercentEq:
		return a(RemAssign)
	case TokCaretEq:
		return a(BitXorAssign)
	case TokAndEq:
		return a(BitAndAssign)
	case TokOrEq:
		return a(BitOrAssign)
	case TokShlEq:
		return a(ShlAssign)
	case TokShrEq:
		return a(ShrAssign)
	case TokLt:
		return b(BinLt)
	case TokLe:
		return b(BinLe)
	case TokGe:
		return b(BinGe)
	case TokGt:
		return b(BinGt)
	case TokEqEq:
		return b(BinEq)
	case TokNe:
		return b(BinNe)
	case TokAndAnd:
		return b(BinAnd)
	case TokOrOr:
		return b(BinOr)
	case TokDotDot:
		return assocOp{kind: opRange, limits: RangeHalfOpen}, true
	case TokDotDotEq, TokDotDotDot:
		return assocOp{kind: opRange, limits: RangeClosed}, true
	case TokLArrow:
		return b(BinLt)
	}
	if t.IsKeyword(KwAs) {
		return assocOp{kind: opCast}, true
	}
	return assocOp{}, false
}

func (o assocOp) precedence() ExprPrecedence {
	switch o.kind {
	case opCast:
		return PrecCast
	case opBinary:
		return o.bin.Precedence()
	case opRange:
		return PrecRange
	}
	return PrecAssign
}

// fixity: 0 left, 1 right, 2 none.
func (o assocOp) fixity() int {
	switch o.kind {
	case opAssign, opAssignOp:
		return 1
	case opBinary:
		if o.bin.IsComparison() {
			return 2
		}
		return 0
	case opCast:
		return 0
	}
	return 2
}

// precBound is rustc's Bound<ExprPrecedence>.
type precBound struct {
	kind uint8 // 0 unbounded, 1 included, 2 excluded
	prec ExprPrecedence
}

var unbounded = precBound{}

func included(p ExprPrecedence) precBound { return precBound{1, p} }
func excluded(p ExprPrecedence) precBound { return precBound{2, p} }

// attrWrapper is outer attributes plus where they started (rustc's
// AttrWrapper).
type attrWrapper struct {
	attrs []*Attribute
	start collectPos
}

func (p *Parser) parseOuterAttrWrapper() attrWrapper {
	start := p.startCollect()
	return attrWrapper{attrs: p.parseOuterAttributes(), start: start}
}

func (p *Parser) mkExpr(sp base.Span, k ExprKind) *Expr {
	e := p.arena().exprs.new()
	e.Kind, e.Span = k, sp
	return e
}

func (p *Parser) mkExprWithAttrs(sp base.Span, k ExprKind, attrs []*Attribute) *Expr {
	e := p.mkExpr(sp, k)
	e.Attrs = attrs
	return e
}

// collectTokensForExpr fills e.Tokens when e has outer attributes; the
// trailing `,` (or `;` in statement position) is included as in rustc.
func (p *Parser) collectTokensForExpr(aw attrWrapper, e *Expr) *Expr {
	if len(e.Attrs) == 0 {
		return e
	}
	trailing := p.restrictions&resStmtExpr != 0 && p.token.Kind == TokSemi || p.token.Kind == TokComma
	e.Tokens = p.collectFromTrailing(aw.start, e.Span, trailing)
	return e
}

func (p *Parser) parseExpr() *Expr { return p.parseExprRes(0) }

func (p *Parser) parseExprForceCollect() *Expr {
	aw := p.parseOuterAttrWrapper()
	e, _ := p.parseExprResAfterAttrs(0, aw)
	if len(aw.attrs) > 0 && e.Tokens.IsEmpty() {
		e.Tokens = p.collectFrom(aw.start, e.Span)
	}
	return e
}

func (p *Parser) parseExprAnonConst() *AnonConst { return &AnonConst{Value: p.parseExpr()} }

func (p *Parser) parseExprParenSeq() []*Expr {
	a := p.arena()
	mark := len(a.exprScratch)
	defer func() { a.exprScratch = a.exprScratch[:mark] }()
	p.parseParenCommaSeq(func() {
		e := p.parseExpr()
		a.exprScratch = append(a.exprScratch, e)
	})
	return a.exprPtrs.copyOf(a.exprScratch[mark:])
}

func (p *Parser) parseExprRes(r restrictions) *Expr {
	aw := p.parseOuterAttrWrapper()
	e, _ := p.parseExprResAfterAttrs(r, aw)
	return e
}

func (p *Parser) parseExprResAfterAttrs(r restrictions, aw attrWrapper) (e *Expr, assoc bool) {
	p.withRes(r, func() { e, assoc = p.parseExprAssocAfterAttrs(unbounded, aw) })
	return
}

func (p *Parser) parseExprAssoc(min precBound) *Expr {
	aw := p.parseOuterAttrWrapper()
	e, _ := p.parseExprAssocAfterAttrs(min, aw)
	return e
}

func (p *Parser) parseExprAssocAfterAttrs(min precBound, aw attrWrapper) (*Expr, bool) {
	if p.token.IsRangeSeparator() {
		return p.parseExprPrefixRange(aw), false
	}
	lhs := p.parseExprPrefix(aw)
	return p.parseExprAssocRest(min, lhs)
}

func (p *Parser) exprIsComplete(e *Expr) bool {
	return p.restrictions&resStmtExpr != 0 && ExprIsComplete(e)
}

func (p *Parser) checkAssocOp() (assocOp, bool) {
	op, ok := assocOpFromToken(p.token)
	if !ok {
		return op, false
	}
	if p.restrictions&resConstExpr != 0 {
		if op.kind == opBinary && (op.bin == BinShr || op.bin == BinGt || op.bin == BinGe) ||
			op.kind == opAssignOp && op.assign == ShrAssign {
			return op, false
		}
	}
	if p.restrictions&resIsPat != 0 {
		if op.kind == opAssign || op.kind == opAssignOp || op.kind == opBinary && op.bin == BinBitOr || op.kind == opRange {
			return op, false
		}
	}
	return op, true
}

func (p *Parser) mkExprSp(lhs *Expr, lhsSpan, opSpan, rhsSpan base.Span) base.Span {
	sp := lhsSpan
	for _, a := range lhs.Attrs {
		if a.Style == AttrOuter {
			sp = a.Span
			break
		}
	}
	return sp.To(opSpan).To(rhsSpan)
}

func (p *Parser) interpolatedOrExprSpan(e *Expr) base.Span {
	if p.prevToken.Kind == TokCloseInvisible && p.prevToken.a != 0 {
		return p.prevToken.Span
	}
	return e.Span
}

func (p *Parser) parseExprAssocRest(min precBound, lhs *Expr) (*Expr, bool) {
	parsed := false
	if p.exprIsComplete(lhs) {
		return lhs, false
	}
	for {
		op, ok := p.checkAssocOp()
		if !ok {
			break
		}
		lhsSpan := p.interpolatedOrExprSpan(lhs)
		res := p.restrictions
		if op.kind == opAssign || op.kind == opAssignOp {
			res &= resNoStructLiteral
		}
		prec := op.precedence()
		if min.kind == 1 && prec < min.prec || min.kind == 2 && prec <= min.prec {
			break
		}
		if p.token.Kind == TokDotDotDot {
			p.fail(p.token.Span, "unexpected token: `...`")
		}
		if p.token.Kind == TokLArrow {
			p.fail(p.token.Span, "unexpected token: `<-`")
		}
		parsed = true
		opSpan := p.token.Span
		p.bump()
		if op.kind == opBinary && op.bin.IsComparison() {
			if b, ok := lhs.Kind.(*ExprBinary); ok && b.Op.Kind.IsComparison() {
				p.fail(opSpan, "comparison operators cannot be chained")
			}
		}
		next := included(prec)
		if op.fixity() != 1 {
			next = excluded(prec)
		}
		finish := func() (*Expr, base.Span) {
			var rhs *Expr
			p.withRes(res&^resStmtExpr, func() { rhs = p.parseExprAssoc(next) })
			return rhs, p.mkExprSp(lhs, lhsSpan, opSpan, rhs.Span)
		}
		switch op.kind {
		case opBinary:
			rhs, sp := finish()
			lhs = p.mkExpr(sp, &ExprBinary{Op: BinOp{Kind: op.bin, Span: opSpan}, Lhs: lhs, Rhs: rhs})
		case opAssignOp:
			rhs, sp := finish()
			lhs = p.mkExpr(sp, &ExprAssignOp{Op: AssignOp{Kind: op.assign, Span: opSpan}, Lhs: lhs, Rhs: rhs})
		case opAssign:
			rhs, sp := finish()
			lhs = p.mkExpr(sp, &ExprAssign{Lhs: lhs, Rhs: rhs, Span: opSpan})
		case opCast:
			rhs := p.parseTyCommon(false, false, rrsYes)
			lhs = p.mkExpr(p.mkExprSp(lhs, lhsSpan, opSpan, rhs.Span), &ExprCast{Expr: lhs, Ty: rhs})
			with := p.parseExprDotOrCallWith(nil, lhs, lhs.Span)
			if _, ok := with.Kind.(*ExprCast); !ok {
				p.fail(lhs.Span, "cast cannot be followed by a postfix operator")
			}
			lhs = with
		case opRange:
			return p.parseExprRange(next, lhs, op.limits, opSpan), true
		}
	}
	return lhs, parsed
}

func (p *Parser) parseExprRange(min precBound, lhs *Expr, limits RangeLimits, opSpan base.Span) *Expr {
	var rhs *Expr
	if p.isAtStartOfRangeNotationRhs() {
		rhs = p.parseExprAssoc(min)
	}
	rhsSpan := opSpan
	if rhs != nil {
		rhsSpan = rhs.Span
	}
	sp := p.mkExprSp(lhs, lhs.Span, opSpan, rhsSpan)
	return p.mkExpr(sp, p.mkRange(lhs, rhs, limits))
}

func (p *Parser) mkRange(start, end *Expr, limits RangeLimits) ExprKind {
	if end == nil && limits == RangeClosed {
		p.fail(p.prevToken.Span, "inclusive range with no end")
	}
	return &ExprRange{Start: start, End: end, Limits: limits}
}

func (p *Parser) isAtStartOfRangeNotationRhs() bool {
	if p.token.CanBeginExpr(p.ed()) {
		if p.token.Kind == TokOpenBrace {
			return p.restrictions&resNoStructLiteral == 0
		}
		return true
	}
	return false
}

func (p *Parser) parseExprPrefixRange(aw attrWrapper) *Expr {
	if len(aw.attrs) > 0 {
		p.fail(p.token.Span, "attributes are not allowed on range expressions starting with `..`")
	}
	if p.token.Kind == TokDotDotDot {
		p.fail(p.token.Span, "unexpected token: `...`")
	}
	limits := RangeHalfOpen
	if p.token.Kind != TokDotDot {
		limits = RangeClosed
	}
	lo := p.token.Span
	p.bump()
	sp := lo
	var end *Expr
	if p.isAtStartOfRangeNotationRhs() {
		end = p.parseExprAssoc(excluded(PrecRange))
		sp = lo.To(end.Span)
	}
	return p.mkExpr(sp, p.mkRange(nil, end, limits))
}

func (p *Parser) parseExprPrefix(aw attrWrapper) *Expr {
	lo := p.token.Span
	var sp base.Span
	var k ExprKind
	switch p.token.Kind {
	case TokBang:
		sp, k = p.parseExprUnary(lo, UnNot)
	case TokMinus:
		sp, k = p.parseExprUnary(lo, UnNeg)
	case TokStar:
		sp, k = p.parseExprUnary(lo, UnDeref)
	case TokAnd, TokAndAnd:
		sp, k = p.parseExprBorrow(lo)
	case TokTilde:
		p.fail(lo, "`~` cannot be used as a unary operator")
	default:
		return p.parseExprDotOrCall(aw)
	}
	return p.collectTokensForExpr(aw, p.mkExprWithAttrs(lo.To(sp), k, aw.attrs))
}

func (p *Parser) parseExprPrefixCommon(lo base.Span) (base.Span, *Expr) {
	aw := p.parseOuterAttrWrapper()
	var e *Expr
	if p.token.IsRangeSeparator() {
		e = p.parseExprPrefixRange(aw)
	} else {
		e = p.parseExprPrefix(aw)
	}
	return lo.To(p.interpolatedOrExprSpan(e)), e
}

func (p *Parser) parseExprUnary(lo base.Span, op UnOp) (base.Span, ExprKind) {
	p.bump()
	sp, e := p.parseExprPrefixCommon(lo)
	return sp, &ExprUnary{Op: op, Expr: e}
}

func (p *Parser) parseExprBorrow(lo base.Span) (base.Span, ExprKind) {
	p.expectAnd()
	if p.token.IsLifetime() && p.lookAhead(1).Kind != TokColon {
		p.fail(p.token.Span, "borrow expressions cannot be annotated with lifetimes")
	}
	kind, m := p.parseBorrowModifiers()
	sp, e := p.parseExprPrefixCommon(lo)
	return sp, &ExprAddrOf{Kind: kind, Mut: m, Expr: e}
}

func (p *Parser) parseBorrowModifiers() (BorrowKind, Mutability) {
	if p.checkKeyword(KwRaw) && p.lookAhead(1).IsMutability() {
		p.bump()
		if p.eatKeyword(KwMut) {
			return BorrowRaw, MutMut
		}
		p.expectKeyword(KwConst)
		return BorrowRaw, MutNot
	}
	pin, m := p.parsePinAndMut()
	if pin == Pinned {
		return BorrowPin, m
	}
	return BorrowRef, m
}

func (p *Parser) parseExprDotOrCall(aw attrWrapper) *Expr {
	b := p.parseExprBottom()
	sp := p.interpolatedOrExprSpan(b)
	e := p.parseExprDotOrCallWith(aw.attrs, b, sp)
	return p.collectTokensForExpr(aw, e)
}

func (p *Parser) parseExprDotOrCallWith(attrs []*Attribute, e *Expr, lo base.Span) *Expr {
	for {
		if p.eat(TokQuestion) {
			e = p.mkExpr(lo.To(p.prevToken.Span), &ExprTry{Expr: e})
			continue
		}
		if p.eat(TokDot) {
			e = p.parseDotSuffixExpr(lo, e)
			continue
		}
		if p.exprIsComplete(e) {
			break
		}
		if p.token.Kind == TokOpenParen {
			args := p.parseExprParenSeq()
			e = p.mkExpr(lo.To(p.prevToken.Span), p.mkExprCall(e, args))
		} else if p.token.Kind == TokOpenBracket {
			open := p.token.Span
			p.bump()
			idx := p.parseExpr()
			p.expect(TokCloseBracket)
			e = p.mkExpr(lo.To(p.prevToken.Span), &ExprIndex{Expr: e, Index: idx, Span: open.To(p.prevToken.Span)})
		} else {
			break
		}
	}
	if len(attrs) > 0 {
		e.Attrs = append(attrs, e.Attrs...)
	}
	return e
}

func (p *Parser) mkExprTupleFieldAccess(lo, identSpan base.Span, b *Expr, field, suffix string) *Expr {
	if suffix != "" {
		p.fail(identSpan, "suffixes on a tuple index are invalid")
	}
	return p.mkExpr(lo.To(identSpan), &ExprFieldAccess{Expr: b, Ident: base.Ident{Name: field, Span: identSpan}})
}

func (p *Parser) parseDotSuffixExpr(lo base.Span, b *Expr) *Expr {
	switch p.token.Kind {
	case TokIdent:
		return p.parseDotSuffix(b, lo)
	case TokLiteral:
		l := p.token.Lit()
		switch l.Kind {
		case LitInteger:
			sp := p.token.Span
			p.bump()
			return p.mkExprTupleFieldAccess(lo, sp, b, l.Symbol, l.Suffix)
		case LitFloat:
			parts, spans, ok := p.breakUpFloat(l.Symbol, p.token.Span)
			if !ok {
				p.fail(p.token.Span, "unexpected token: %s", p.tokenDescr())
			}
			switch len(parts) {
			case 1: // 1e2
				sp := p.token.Span
				p.bump()
				return p.mkExprTupleFieldAccess(lo, sp, b, parts[0], l.Suffix)
			case 2: // 1.
				p.token = NewIdentToken(parts[0], IdentNormal, spans[0])
				p.bumpWith(NewToken(TokDot, spans[1]), p.spacing)
				return p.mkExprTupleFieldAccess(lo, spans[0], b, parts[0], "")
			default: // 1.2
				p.bumpWith(NewIdentToken(parts[2], IdentNormal, spans[2]), p.spacing)
				p.bump()
				b1 := p.mkExprTupleFieldAccess(lo, spans[0], b, parts[0], "")
				return p.mkExprTupleFieldAccess(lo, spans[2], b1, parts[2], l.Suffix)
			}
		}
	}
	p.fail(p.token.Span, "unexpected token: %s", p.tokenDescr())
	return nil
}

// breakUpFloat splits a float literal symbol used as a tuple index:
// "1e2" -> [1e2]; "1." -> [1, .]; "1.2" -> [1, ., 2]. ok is false for
// exponents with signs.
func (p *Parser) breakUpFloat(sym string, sp base.Span) ([]string, []base.Span, bool) {
	if strings.ContainsAny(sym, "+-") {
		return nil, nil, false
	}
	takeApart := p.sess.SourceMap != nil && p.sess.SourceMap.Text(sp) == sym
	i := strings.IndexByte(sym, '.')
	if i < 0 {
		return []string{sym}, []base.Span{sp}, true
	}
	left, right := sym[:i], sym[i+1:]
	ls, ds, rs := sp, sp, sp
	if takeApart {
		ls.Hi = sp.Lo + base.Pos(len(left))
		ds.Lo = ls.Hi
		ds.Hi = ds.Lo + 1
		rs.Lo = ds.Hi
	}
	if right == "" {
		ds.Hi = sp.Hi
		return []string{left, "."}, []base.Span{ls, ds}, true
	}
	return []string{left, ".", right}, []base.Span{ls, ds, rs}, true
}

// parseFloatingFieldAccess parses `a.b.0` field paths for offset_of and
// field_of.
func (p *Parser) parseFloatingFieldAccess() []base.Ident {
	var fields []base.Ident
	for {
		e := p.parseExpr()
		start := len(fields)
		ins := func(id base.Ident) {
			fields = append(fields, base.Ident{})
			copy(fields[start+1:], fields[start:])
			fields[start] = id
		}
		trailingDot := false
		cur := e
	loop:
		for {
			switch k := cur.Kind.(type) {
			case *ExprFieldAccess:
				ins(k.Ident)
				trailingDot = false
				cur = k.Expr
			case *ExprIndex:
				p.fail(k.Span, "array indexing not supported in offset_of")
			case *ExprLit:
				if k.Lit.Kind != LitFloat && k.Lit.Kind != LitInteger {
					p.fail(cur.Span, "offset_of expects dot-separated field and variant names")
				}
				if k.Lit.Suffix != "" {
					p.fail(cur.Span, "suffixes on a tuple index are invalid")
				}
				parts, spans, ok := p.breakUpFloat(k.Lit.Symbol, cur.Span)
				if !ok {
					p.fail(cur.Span, "offset_of expects dot-separated field and variant names")
				}
				switch len(parts) {
				case 1:
					ins(base.Ident{Name: parts[0], Span: spans[0]})
				case 2:
					trailingDot = true
					ins(base.Ident{Name: parts[0], Span: spans[0]})
				default:
					ins(base.Ident{Name: parts[2], Span: spans[2]})
					ins(base.Ident{Name: parts[0], Span: spans[0]})
				}
				break loop
			case *ExprPath:
				if k.QSelf == nil && len(k.Path.Segments) == 1 && k.Path.Segments[0].Args == nil {
					ins(k.Path.Segments[0].Ident)
					break loop
				}
				p.fail(cur.Span, "offset_of expects dot-separated field and variant names")
			default:
				p.fail(cur.Span, "offset_of expects dot-separated field and variant names")
			}
		}
		if _, ok := p.token.CloseDelim(); ok || p.token.Kind == TokComma {
			if trailingDot {
				p.fail(p.token.Span, "offset_of expects dot-separated field and variant names")
			}
			return fields
		}
		if !trailingDot {
			p.fail(p.token.Span, "offset_of expects dot-separated field and variant names")
		}
	}
}

func (p *Parser) parseDotSuffix(self *Expr, lo base.Span) *Expr {
	if p.edition(p.tokenUninterpolatedSpan()) >= base.Edition2018 && p.eatKeyword(KwAwait) {
		return p.mkExpr(lo.To(p.prevToken.Span), &ExprAwait{Expr: self, Span: p.prevToken.Span})
	}
	if p.eatKeyword(KwUse) {
		return p.mkExpr(lo.To(p.prevToken.Span), &ExprUse{Expr: self, Span: p.prevToken.Span})
	}
	if p.eatKeyword(KwMatch) {
		ms := p.prevToken.Span
		return p.parseMatchBlock(lo, ms, self, MatchPostfix)
	}
	if p.eatKeyword(KwYield) {
		return p.mkExpr(lo.To(p.prevToken.Span), &ExprYield{Expr: self, Postfix: true})
	}
	fnLo := p.token.Span
	seg := p.parsePathSegment(PathStyleExpr)
	if p.check(TokOpenParen) {
		args := p.parseExprParenSeq()
		return p.mkExpr(lo.To(p.prevToken.Span), &MethodCall{Seg: seg, Receiver: self, Args: args,
			Span: fnLo.To(p.prevToken.Span)})
	}
	if seg.Args != nil {
		p.fail(seg.Args.ArgsSpan(), "field expressions cannot have generic arguments")
	}
	return p.mkExpr(lo.To(p.prevToken.Span), &ExprFieldAccess{Expr: self, Ident: seg.Ident})
}

func (p *Parser) parseExprBottom() *Expr {
	sp := p.token.Span
	var e *Expr
	if p.eatMV(MetaVarExpr, func() {
		e = p.parseExprForceCollect()
		p.eat(TokComma)
	}) {
		return e
	}
	if p.eatMV(MetaVarLiteral, func() { e = p.parseLiteralMaybeMinus() }) {
		return e
	}
	var blk *Block
	if p.eatMV(MetaVarBlock, func() { blk = p.parseBlock() }) {
		return p.mkExpr(sp, &ExprBlock{Block: blk})
	}
	var path Path
	if p.eatMV(MetaVarPath, func() { path = p.parsePath(PathStyleType) }) {
		return p.mkExpr(sp, p.mkExprPath(nil, path))
	}
	res := p.restrictions
	p.withRes(res&^resAllowLet, func() { e = p.parseExprBottomInner(res) })
	return e
}

func (p *Parser) parseExprBottomInner(res restrictions) *Expr {
	lo := p.token.Span
	switch {
	case p.token.Kind == TokLiteral:
		return p.parseExprLit()
	case p.check(TokOpenParen):
		return p.parseExprTupleParens(res)
	case p.check(TokOpenBrace):
		return p.parseExprBlock(nil, lo, BlockDefault)
	case p.check(TokOr) || p.check(TokOrOr):
		return p.parseExprClosure()
	case p.check(TokOpenBracket):
		return p.parseExprArrayOrRepeat()
	case p.checkPath():
		return p.parseExprPathStart()
	case p.token.IsKeyword(KwMove) && p.lookAhead(1).Kind == TokOpenParen:
		mv := p.token.Span
		p.bump()
		p.expect(TokOpenParen)
		e := p.parseExpr()
		p.expect(TokCloseParen)
		return p.mkExpr(mv.To(p.prevToken.Span), &ExprMove{Expr: e, Span: mv})
	case p.checkKeyword(KwMove) || p.checkKeyword(KwUse) || p.checkKeyword(KwStatic) || p.checkConstClosure():
		return p.parseExprClosure()
	case p.eatKeyword(KwIf):
		return p.parseExprIf()
	case p.checkKeyword(KwFor):
		if p.chooseGenericsOverQPath(1) {
			return p.parseExprClosure()
		}
		p.bump()
		return p.parseExprFor(nil, lo)
	case p.eatKeyword(KwWhile):
		return p.parseExprWhile(nil, lo)
	case p.token.Kind == TokLifetime:
		return p.parseExprLabeled(p.eatLabel())
	case p.eatKeyword(KwLoop):
		return p.parseExprLoop(nil, lo)
	case p.eatKeyword(KwMatch):
		ms := p.prevToken.Span
		scrut := p.parseExprRes(resNoStructLiteral)
		return p.parseMatchBlock(ms, ms, scrut, MatchPrefix)
	case p.eatKeyword(KwUnsafe):
		return p.parseExprBlock(nil, lo, BlockUnsafeUserProvided)
	case p.checkInlineConst(0):
		return p.parseConstBlock(lo)
	case p.isTryBlock():
		p.bump()
		return p.parseTryBlock(lo)
	case p.eatKeyword(KwReturn):
		return p.finishPrefixKw(lo, func(e *Expr) ExprKind { return &ExprRet{Expr: e} })
	case p.eatKeyword(KwContinue):
		lbl := p.eatLabel()
		return p.mkExpr(lo.To(p.prevToken.Span), &ExprContinue{Label: lbl})
	case p.eatKeyword(KwBreak):
		return p.parseExprBreak()
	case p.eatKeyword(KwYield):
		return p.finishPrefixKw(lo, func(e *Expr) ExprKind { return &ExprYield{Expr: e} })
	case p.token.IsKeyword(KwDo) && p.isKeywordAhead(1, KwYeet):
		p.bump()
		p.bump()
		return p.finishPrefixKw(lo, func(e *Expr) ExprKind { return &ExprYeet{Expr: e} })
	case p.eatKeyword(KwBecome):
		e := p.parseExpr()
		return p.mkExpr(lo.To(p.prevToken.Span), &ExprBecome{Expr: e})
	case p.checkKeyword(KwLet):
		return p.parseExprLet(res)
	case p.eatKeyword(KwUnderscore):
		return p.mkExpr(p.prevToken.Span, &ExprUnderscore{})
	case p.eatForcedKeyword(KwOffsetOf):
		p.expect(TokOpenParen)
		container := p.parseTy()
		p.expect(TokComma)
		fields := p.parseFloatingFieldAccess()
		p.eat(TokComma)
		sp := lo.To(p.token.Span)
		p.expect(TokCloseParen)
		return p.mkExpr(sp, &ExprOffsetOf{Container: container, Fields: fields})
	case p.eatForcedKeyword(KwTypeAscribe):
		p.expect(TokOpenParen)
		e := p.parseExpr()
		p.expect(TokComma)
		ty := p.parseTy()
		sp := lo.To(p.token.Span)
		p.expect(TokCloseParen)
		return p.mkExpr(sp, &ExprType{Expr: e, Ty: ty})
	case p.token.IsForcedKeyword(KwWrapBinder) || p.token.IsForcedKeyword(KwUnwrapBinder):
		kind := UnsafeBinderWrap
		if p.token.str() == KwUnwrapBinder {
			kind = UnsafeBinderUnwrap
		}
		p.bump()
		p.expect(TokOpenParen)
		e := p.parseExpr()
		var ty *Ty
		if p.eat(TokComma) {
			ty = p.parseTy()
		}
		sp := lo.To(p.token.Span)
		p.expect(TokCloseParen)
		return p.mkExpr(sp, &ExprUnsafeBinderCast{Kind: kind, Expr: e, Ty: ty})
	}
	ed := p.edition(p.tokenUninterpolatedSpan())
	if ed >= base.Edition2018 {
		atAsync := p.checkKeyword(KwAsync)
		n := 0
		if atAsync {
			n = 1
		}
		switch {
		case ed >= base.Edition2024 && p.isGenBlock(KwGen, n):
			return p.parseGenBlock()
		case p.isGenBlock(KwAsync, 0):
			return p.parseGenBlock()
		case atAsync:
			return p.parseExprClosure()
		}
	}
	return p.parseExprLit()
}

// finishPrefixKw parses the optional operand of return/yield/do yeet.
func (p *Parser) finishPrefixKw(lo base.Span, mk func(*Expr) ExprKind) *Expr {
	e := p.parseExprOpt()
	return p.mkExpr(lo.To(p.prevToken.Span), mk(e))
}

func (p *Parser) parseExprOpt() *Expr {
	if p.token.CanBeginExpr(p.ed()) {
		return p.parseExpr()
	}
	return nil
}

func (p *Parser) parseExprLit() *Expr {
	lo := p.token.Span
	l, ok := p.eatTokenLit()
	if !ok {
		p.fail(p.token.Span, "expected expression, found %s", p.tokenDescr())
	}
	if l.e != nil {
		return l.e
	}
	return p.mkExpr(lo.To(p.prevToken.Span), p.mkExprLit(l.lit))
}

// tokenLit is a literal from eatTokenLit: a token literal, or for a
// reparsed `-lit` metavariable, the whole expression.
type tokenLit struct {
	lit Lit
	e   *Expr
}

func (p *Parser) eatTokenLit() (tokenLit, bool) {
	t := p.token
	switch t.Kind {
	case TokIdent:
		if t.IdentKind() != IdentRaw && IsBoolLitName(t.str()) {
			p.bump()
			return tokenLit{lit: Lit{Kind: LitBool, Symbol: t.str()}}, true
		}
	case TokLiteral:
		p.bump()
		return tokenLit{lit: t.Lit()}, true
	case TokOpenInvisible:
		m, ok := t.IsMetaVarSeq()
		if !ok {
			break
		}
		var e *Expr
		switch {
		case m.Tag == MetaVarLiteral:
			p.eatMV(MetaVarLiteral, func() { e = p.parseLiteralMaybeMinus() })
		case m.Tag == MetaVarExpr && m.CanBeginLiteralMaybeMinus:
			p.eatMV(MetaVarExpr, func() { e = p.parseExpr() })
		default:
			return tokenLit{}, false
		}
		if l, ok := e.Kind.(*ExprLit); ok {
			return tokenLit{lit: l.Lit}, true
		}
		return tokenLit{e: e}, true
	}
	return tokenLit{}, false
}

func (p *Parser) parseLiteralMaybeMinus() *Expr {
	var e *Expr
	if p.eatMV(MetaVarExpr, func() { e = p.parseExpr() }) {
		return e
	}
	if p.eatMV(MetaVarLiteral, func() { e = p.parseLiteralMaybeMinus() }) {
		return e
	}
	lo := p.token.Span
	minus := p.eat(TokMinus)
	sp := p.token.Span
	l, ok := p.eatTokenLit()
	if !ok || l.e != nil {
		p.fail(p.token.Span, "unexpected token: %s", p.tokenDescr())
	}
	e = p.mkExpr(sp, p.mkExprLit(l.lit))
	if minus {
		return p.mkExpr(lo.To(p.prevToken.Span), &ExprUnary{Op: UnNeg, Expr: e})
	}
	return e
}

// parseStrLit parses a string literal (rustc's parse_str_lit); it consumes
// nothing when the current token is not a literal.
func (p *Parser) parseStrLit() (StrLit, bool) {
	t := p.token
	if !t.CanBeginStringLiteral() && !t.IsBoolLit() {
		return StrLit{}, false
	}
	sp := p.token.Span
	l, ok := p.eatTokenLit()
	if !ok {
		return StrLit{}, false
	}
	if l.e != nil || (l.lit.Kind != LitStr && l.lit.Kind != LitStrRaw) {
		p.fail(sp, "non-string ABI literal")
	}
	v, err := LitValueFromToken(l.lit)
	if err != nil {
		p.fail(sp, "%v", err)
	}
	s, _ := v.AsStr()
	return StrLit{Symbol: l.lit.Symbol, Suffix: l.lit.Suffix, SymbolUnescaped: s,
		Style: StrStyle{Raw: l.lit.Kind == LitStrRaw, N: l.lit.N}, Span: sp}, true
}

func (p *Parser) parseExprTupleParens(res restrictions) *Expr {
	lo := p.token.Span
	p.expect(TokOpenParen)
	var es []*Expr
	trailing := p.parseSeqToEnd(TokCloseParen, commaSep, func() {
		es = append(es, p.parseExprRes(res&resAllowLet))
	})
	var k ExprKind
	if len(es) == 1 && !trailing {
		k = &ExprParen{Expr: es[0]}
	} else {
		k = &ExprTup{Elems: es}
	}
	return p.mkExpr(lo.To(p.prevToken.Span), k)
}

func (p *Parser) parseExprArrayOrRepeat() *Expr {
	lo := p.token.Span
	p.bump()
	var k ExprKind
	if p.eat(TokCloseBracket) {
		k = &ExprArray{}
	} else {
		first := p.parseExpr()
		switch {
		case p.eat(TokSemi):
			cnt := p.parseExprAnonConst()
			p.expect(TokCloseBracket)
			k = &ExprRepeat{Elem: first, Count: cnt}
		case p.eat(TokComma):
			es := []*Expr{first}
			p.parseSeqToEnd(TokCloseBracket, commaSep, func() { es = append(es, p.parseExpr()) })
			k = &ExprArray{Elems: es}
		default:
			p.expect(TokCloseBracket)
			k = &ExprArray{Elems: []*Expr{first}}
		}
	}
	return p.mkExpr(lo.To(p.prevToken.Span), k)
}

func (p *Parser) parseExprPathStart() *Expr {
	var q *QSelf
	var path Path
	if p.token.IsQPathStart() {
		q, path = p.parseQPath(PathStyleExpr)
	} else {
		path = p.parsePath(PathStyleExpr)
	}
	if p.eat(TokBang) {
		if q != nil {
			p.fail(path.Span, "macros cannot use qualified paths")
		}
		lo := path.Span
		mac := &MacCall{Path: path, Args: p.parseDelimArgs()}
		return p.mkExpr(lo.To(p.prevToken.Span), mac)
	}
	if p.check(TokOpenBrace) {
		if e := p.maybeParseStructExpr(q, path); e != nil {
			return e
		}
	}
	return p.mkExpr(path.Span, p.mkExprPath(q, path))
}

func (p *Parser) isLikelyStructLit() bool {
	if !p.lookAhead(1).IsIdent() {
		return false
	}
	k := p.lookAhead(2).Kind
	return k == TokComma || k == TokColon
}

func (p *Parser) maybeParseStructExpr(q *QSelf, path Path) *Expr {
	if p.restrictions&resNoStructLiteral != 0 {
		if p.isLikelyStructLit() {
			c := p.Clone()
			c.bump()
			if c.try(func() { c.parseExprStruct(q, path) }) == nil {
				p.fail(path.Span, "struct literals are not allowed here")
			}
		}
		return nil
	}
	p.expect(TokOpenBrace)
	return p.parseExprStruct(q, path)
}

func (p *Parser) parseExprStruct(q *QSelf, path Path) *Expr {
	lo := path.Span
	var fields []*ExprField
	var rest StructRest
	for p.token.Kind != TokCloseBrace {
		if p.eat(TokDotDot) {
			if p.check(TokCloseBrace) {
				rest = StructRest{Kind: StructRestRest, Span: p.prevToken.Span}
				break
			}
			rest = StructRest{Kind: StructRestBase, Base: p.parseExpr()}
			break
		}
		f := p.parseExprField()
		if !p.eat(TokComma) && p.token.Kind != TokCloseBrace {
			p.fail(p.token.Span, "expected one of `,` or `}`, found %s", p.tokenDescr())
		}
		fields = append(fields, f)
	}
	sp := lo.To(p.token.Span)
	p.expect(TokCloseBrace)
	return p.mkExpr(sp, &StructExpr{QSelf: q, Path: path, Fields: fields, Rest: rest})
}

func (p *Parser) parseExprField() *ExprField {
	start := p.startCollect()
	attrs := p.parseOuterAttributes()
	t1 := p.lookAhead(1).Kind
	shorthand := t1 != TokColon && t1 != TokEq
	if p.token.IsNonReservedIdent(p.ed()) {
		switch t1 {
		case TokColon, TokEq, TokComma, TokCloseBrace, TokCloseParen:
		default:
			p.fail(p.lookAhead(1).Span, "expected one of `,`, `:`, or `}`")
		}
	}
	f := &ExprField{Attrs: attrs, IsShorthand: shorthand}
	if shorthand {
		f.Ident = p.parseIdent()
		f.Expr = p.mkExpr(f.Ident.Span, p.mkExprPath(nil, PathFromIdent(f.Ident)))
		f.Span = f.Ident.Span
	} else {
		f.Ident = p.parseFieldName()
		if p.token.Kind == TokEq {
			p.fail(p.token.Span, "expected `:`, found `=`")
		}
		sp := f.Ident.Span.To(p.token.Span)
		p.bump()
		f.Expr = p.parseExpr()
		f.Span = sp.To(f.Expr.Span)
	}
	f.Tokens = p.collectFromTrailing(start, f.Span, p.token.Kind == TokComma)
	return f
}

func (p *Parser) parseExprLabeled(label *Label) *Expr {
	lo := label.Ident.Span
	ateColon := p.eat(TokColon)
	var e *Expr
	switch {
	case p.eatKeyword(KwWhile):
		e = p.parseExprWhile(label, lo)
	case p.eatKeyword(KwFor):
		e = p.parseExprFor(label, lo)
	case p.eatKeyword(KwLoop):
		e = p.parseExprLoop(label, lo)
	case p.token.Kind == TokOpenBrace || p.token.IsMetaVarBlock():
		e = p.parseExprBlock(label, lo, BlockDefault)
	default:
		p.fail(p.token.Span, "expected `while`, `for`, `loop` or `{` after a label")
	}
	if !ateColon {
		p.fail(e.Span, "labeled expression must be followed by `:`")
	}
	return e
}

func (p *Parser) eatLabel() *Label {
	id, kind, ok := p.token.Lifetime()
	if !ok {
		return nil
	}
	if kind == IdentNormal && IsReservedName(id.Name[1:], p.ed()) {
		p.fail(id.Span, "labels cannot use keyword names")
	}
	p.bump()
	return &Label{Ident: id}
}

func (p *Parser) parseExprBreak() *Expr {
	lo := p.prevToken.Span
	label := p.eatLabel()
	var e *Expr
	if p.token.Kind == TokColon && label != nil {
		p.fail(p.token.Span, "parentheses are required around this expression to avoid confusion with a labeled break expression")
	} else if p.token.Kind != TokOpenBrace || p.restrictions&resNoStructLiteral == 0 {
		e = p.parseExprOpt()
	}
	return p.mkExpr(lo.To(p.prevToken.Span), &ExprBreak{Label: label, Expr: e})
}

func (p *Parser) parseExprBlock(label *Label, lo base.Span, mode BlockCheckMode) *Expr {
	if p.token.IsMetaVarBlock() {
		p.fail(p.token.Span, "cannot use a `block` macro fragment here")
	}
	attrs, blk := p.parseBlockCommon(lo, mode)
	return p.mkExprWithAttrs(blk.Span, &ExprBlock{Block: blk, Label: label}, attrs)
}

func (p *Parser) parseConstBlock(sp base.Span) *Expr {
	p.expectKeyword(KwConst)
	attrs, blk := p.parseInnerAttrsAndBlock()
	ac := &AnonConst{Value: p.mkExpr(blk.Span, &ExprBlock{Block: blk})}
	return p.mkExprWithAttrs(sp.To(blk.Span), &ExprConstBlock{AnonConst: ac}, attrs)
}

func (p *Parser) parseExprClosure() *Expr {
	lo := p.token.Span
	var binder ClosureBinder
	if p.checkKeyword(KwFor) {
		blo := p.token.Span
		params := p.parseHigherRankedBinder()
		binder = ClosureBinder{Present: true, Span: blo.To(p.prevToken.Span), GenericParams: params}
	}
	constness := p.parseConstnessInner(true)
	mov := Movable
	if p.eatKeyword(KwStatic) {
		mov = Static
	}
	var cm *CoroutineMarker
	if p.edition(p.tokenUninterpolatedSpan()) >= base.Edition2018 {
		cm = p.parseCoroutineMarker()
	}
	capture := p.parseCaptureClause()
	decl, argSpan := p.parseFnBlockDecl()
	declHi := p.prevToken.Span
	var body *Expr
	if decl.Output.Ty == nil {
		body = p.parseExprRes(p.restrictions &^ (resStmtExpr | resAllowLet))
	} else {
		body = p.parseExprBlock(nil, p.token.Span, BlockDefault)
	}
	return p.mkExpr(lo.To(body.Span), &Closure{Binder: binder, CaptureClause: capture, Constness: constness,
		CoroutineMarker: cm, Movability: mov, FnDecl: decl, Body: body, FnDeclSpan: lo.To(declHi), FnArgSpan: argSpan})
}

func (p *Parser) parseCaptureClause() CaptureBy {
	if p.eatKeyword(KwMove) {
		sp := p.prevToken.Span
		if p.checkKeyword(KwAsync) {
			p.fail(sp, "the order of `move` and `async` is incorrect")
		}
		return CaptureBy{Kind: CaptureByValue, Span: sp}
	}
	if p.eatKeyword(KwUse) {
		sp := p.prevToken.Span
		if p.checkKeyword(KwAsync) {
			p.fail(sp, "the order of `use` and `async` is incorrect")
		}
		return CaptureBy{Kind: CaptureByUse, Span: sp}
	}
	return CaptureBy{}
}

func (p *Parser) parseFnBlockDecl() (*FnDecl, base.Span) {
	argStart := p.token.Span
	var inputs []*Param
	if !p.eat(TokOrOr) {
		p.expect(TokOr)
		first := true
		for p.token.Kind != TokOr && p.token.Kind != TokOrOr && !p.token.IsCloseDelimOrEOF() {
			if !first {
				p.expect(TokComma)
				if p.token.Kind == TokOr || p.token.Kind == TokOrOr {
					break
				}
			}
			first = false
			inputs = append(inputs, p.parseFnBlockParam())
		}
		p.expectOr()
	}
	argSpan := argStart
	argSpan.Hi = p.prevToken.Span.Hi
	argSpan.Ctxt = p.prevToken.Span.Ctxt
	return &FnDecl{Inputs: inputs, Output: p.parseRetTy(true)}, argSpan
}

func (p *Parser) parseFnBlockParam() *Param {
	lo := p.token.Span
	start := p.startCollect()
	attrs := p.parseOuterAttributes()
	pat := p.parsePatNoTopAlt()
	var ty *Ty
	if p.eat(TokColon) {
		ty = p.parseTy()
	} else {
		ty = p.mkTy(pat.Span, &TyInfer{})
	}
	sp := lo.To(p.prevToken.Span)
	return &Param{Attrs: attrs, Ty: ty, Pat: pat, Span: sp,
		Tokens: p.collectFromTrailing(start, sp, p.token.Kind == TokComma)}
}

func (p *Parser) parseExprIf() *Expr {
	lo := p.prevToken.Span
	cond := p.parseExprCond()
	return p.parseIfAfterCond(lo, cond)
}

func (p *Parser) parseIfAfterCond(lo base.Span, cond *Expr) *Expr {
	if p.token.IsKeyword(KwElse) {
		p.fail(cond.Span, "this `if` expression is missing a block after the condition")
	}
	if p.token.Kind == TokPound || p.token.Kind == TokDocComment {
		p.fail(p.token.Span, "outer attributes are not allowed on `if` and `else` branches")
	}
	thn := p.parseBlock()
	var els *Expr
	if p.eatKeyword(KwElse) {
		els = p.parseExprElse()
	}
	return p.mkExpr(lo.To(p.prevToken.Span), &ExprIf{Cond: cond, Then: thn, Else: els})
}

func (p *Parser) parseExprCond() *Expr {
	return p.parseExprRes(resNoStructLiteral | resAllowLet)
}

func (p *Parser) parseExprLet(res restrictions) *Expr {
	if res&resAllowLet == 0 {
		p.fail(p.token.Span, "expected expression, found `let` statement")
	}
	p.bump()
	lo := p.prevToken.Span
	pat := p.parsePatNoTopGuard()
	p.expect(TokEq)
	e := p.parseExprAssoc(excluded(PrecLAnd))
	sp := lo.To(e.Span)
	return p.mkExpr(sp, &ExprLet{Pat: pat, Expr: e, Span: sp})
}

func (p *Parser) parseExprElse() *Expr {
	if p.token.Kind == TokPound || p.token.Kind == TokDocComment {
		p.fail(p.token.Span, "outer attributes are not allowed on `if` and `else` branches")
	}
	if p.eatKeyword(KwIf) {
		return p.parseExprIf()
	}
	blk := p.parseBlock()
	return p.mkExpr(blk.Span, &ExprBlock{Block: blk})
}

func (p *Parser) parseExprFor(label *Label, lo base.Span) *Expr {
	kind := ForLoopFor
	if p.edition(p.tokenUninterpolatedSpan()) >= base.Edition2018 && p.eatKeyword(KwAwait) {
		kind = ForLoopForAwait
	}
	pat := p.parsePatAllowTopGuard()
	if !p.eatKeyword(KwIn) {
		p.fail(p.token.Span, "missing `in` in `for` loop")
	}
	iter := p.parseExprRes(resNoStructLiteral)
	attrs, body := p.parseInnerAttrsAndBlock()
	return p.mkExprWithAttrs(lo.To(p.prevToken.Span),
		&ForLoop{Pat: pat, Iter: iter, Body: body, Label: label, Kind: kind}, attrs)
}

func (p *Parser) parseExprWhile(label *Label, lo base.Span) *Expr {
	cond := p.parseExprCond()
	attrs, body := p.parseInnerAttrsAndBlock()
	return p.mkExprWithAttrs(lo.To(p.prevToken.Span), &ExprWhile{Cond: cond, Body: body, Label: label}, attrs)
}

func (p *Parser) parseExprLoop(label *Label, lo base.Span) *Expr {
	loopSpan := p.prevToken.Span
	attrs, body := p.parseInnerAttrsAndBlock()
	return p.mkExprWithAttrs(lo.To(p.prevToken.Span), &ExprLoop{Body: body, Label: label, Span: loopSpan}, attrs)
}

func (p *Parser) parseMatchBlock(lo, matchSpan base.Span, scrut *Expr, kind MatchKind) *Expr {
	p.expect(TokOpenBrace)
	attrs := p.parseInnerAttributes()
	var arms []*Arm
	for p.token.Kind != TokCloseBrace {
		if p.token.Kind == TokEOF {
			p.unexpected()
		}
		arms = append(arms, p.parseArm())
	}
	hi := p.token.Span
	p.bump()
	return p.mkExprWithAttrs(lo.To(hi), &ExprMatch{Scrutinee: scrut, Arms: arms, Kind: kind}, attrs)
}

// couldBeNeverPattern reports whether pat may be a never pattern (rustc's
// Pat::could_be_never_pattern).
func couldBeNeverPattern(pat *Pat) bool {
	res := false
	pat.Walk(func(q *Pat) bool {
		switch k := q.Kind.(type) {
		case *PatNever, *MacCall:
			res = true
			return false
		case *PatOr:
			res = true
			for _, s := range k.Pats {
				if !couldBeNeverPattern(s) {
					res = false
				}
			}
			return false
		}
		return true
	})
	return res
}

func (p *Parser) parseArm() *Arm {
	start := p.startCollect()
	attrs := p.parseOuterAttributes()
	lo := p.token.Span
	pat, guard := p.parseMatchArmPatAndGuard()
	before := p.prevToken.Span
	arm := &Arm{Attrs: attrs, Pat: pat, Guard: guard}
	isFatArrow := p.check(TokFatArrow)
	armless := !isFatArrow && couldBeNeverPattern(pat) || p.token.Kind == TokComma || p.token.Kind == TokCloseBrace
	if armless {
		if !p.eat(TokComma) && p.token.Kind != TokCloseBrace {
			p.unexpected()
		}
		arm.Span = lo.To(before)
	} else {
		p.expect(TokFatArrow)
		e := p.parseExprRes(resStmtExpr)
		requireComma := !ExprIsComplete(e) && p.token.Kind != TokCloseBrace
		if !requireComma {
			p.eat(TokComma)
		} else if !p.eat(TokComma) && p.token.Kind != TokCloseBrace {
			p.fail(p.token.Span, "expected one of `,`, `.`, `?`, `}`, or an operator, found %s", p.tokenDescr())
		}
		arm.Body = e
		arm.Span = lo.To(e.Span)
	}
	arm.Tokens = p.collectFrom(start, arm.Span)
	return arm
}

func (p *Parser) parseMatchArmPatAndGuard() (*Pat, *Guard) {
	pat := p.parsePatNoTopGuard()
	if par, ok := pat.Kind.(*PatParen); ok {
		if _, ok := par.Pat.Kind.(*PatGuard); ok {
			p.fail(pat.Span, "unexpected parentheses surrounding `match` arm pattern")
		}
	}
	return pat, p.parseMatchArmGuard()
}

func (p *Parser) parseMatchArmGuard() *Guard {
	if g := p.eatMetaVarGuard(); g != nil {
		return g
	}
	if !p.eatKeyword(KwIf) {
		return nil
	}
	return p.expectMatchArmGuardCond()
}

// expectMatchArmGuard parses `if cond` (or a `$g:guard` expansion).
func (p *Parser) expectMatchArmGuard() *Guard {
	if g := p.eatMetaVarGuard(); g != nil {
		return g
	}
	p.expectKeyword(KwIf)
	return p.expectMatchArmGuardCond()
}

func (p *Parser) expectMatchArmGuardCond() *Guard {
	lead := p.prevToken.Span
	aw := p.parseOuterAttrWrapper()
	cond, _ := p.parseExprResAfterAttrs(resAllowLet|resInIfGuard, aw)
	return &Guard{Cond: cond, SpanWithLeadingIf: lead.To(cond.Span)}
}

func (p *Parser) parseTryBlock(lo base.Span) *Expr {
	var ty *Ty
	if p.token.IsIdentNamed("bikeshed") && p.token.IdentKind() != IdentRaw {
		p.bump()
		ty = p.parseTy()
	}
	attrs, body := p.parseInnerAttrsAndBlock()
	if p.token.IsKeyword(KwCatch) {
		p.fail(p.token.Span, "keyword `catch` cannot follow a `try` block")
	}
	return p.mkExprWithAttrs(lo.To(body.Span), &ExprTryBlock{Block: body, Ty: ty}, attrs)
}

func (p *Parser) isTryBlock() bool {
	if !p.token.IsKeyword(KwTry) {
		return false
	}
	t := p.lookAhead(1)
	if !(t.Kind == TokOpenBrace || t.IsMetaVarBlock() || t.IsIdentNamed("bikeshed") && t.IdentKind() != IdentRaw) {
		return false
	}
	return p.edition(p.tokenUninterpolatedSpan()) >= base.Edition2018
}

func (p *Parser) parseGenBlock() *Expr {
	lo := p.token.Span
	var kind CoroutineKind
	if p.eatKeyword(KwAsync) {
		kind = CoroutineAsync
		if p.eatKeyword(KwGen) {
			kind = CoroutineAsyncGen
		}
	} else {
		p.expectKeyword(KwGen)
		kind = CoroutineGen
	}
	capture := p.parseCaptureClause()
	decl := lo.To(p.prevToken.Span)
	attrs, body := p.parseInnerAttrsAndBlock()
	return p.mkExprWithAttrs(lo.To(p.prevToken.Span), &ExprGen{Capture: capture, Block: body, Kind: kind, DeclSpan: decl}, attrs)
}

func (p *Parser) isGenBlock(kw string, la int) bool {
	if !p.isKeywordAhead(la, kw) {
		return false
	}
	isOpen := func(t Token) bool { return t.Kind == TokOpenBrace || t.IsMetaVarBlock() }
	if p.isKeywordAhead(la+1, KwMove, KwUse) && isOpen(p.lookAhead(la+2)) {
		return true
	}
	return isOpen(p.lookAhead(la + 1))
}

func (p *Parser) isAsyncGenBlock() bool {
	return p.token.IsKeyword(KwAsync) && p.isGenBlock(KwGen, 1)
}
