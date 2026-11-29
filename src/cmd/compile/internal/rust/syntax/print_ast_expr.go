package syntax

import (
	"strconv"
	"strings"
)

// This file ports rustc_ast_pretty::pprust::state::{expr, fixup} and the
// helpers they use from rustc_ast::util::{parser, classify}.

// ExprPrecedence is rustc's `ExprPrecedence`, lowest first.
type ExprPrecedence uint8

const (
	PrecJump ExprPrecedence = iota
	PrecAssign
	PrecRange
	PrecLOr
	PrecLAnd
	PrecCompare
	PrecBitOr
	PrecBitXor
	PrecBitAnd
	PrecShift
	PrecSum
	PrecProduct
	PrecCast
	PrecPrefix
	PrecUnambiguous
)

// Precedence returns the binary operator's precedence.
func (k BinOpKind) Precedence() ExprPrecedence {
	switch k {
	case BinMul, BinDiv, BinRem:
		return PrecProduct
	case BinAdd, BinSub:
		return PrecSum
	case BinShl, BinShr:
		return PrecShift
	case BinBitAnd:
		return PrecBitAnd
	case BinBitXor:
		return PrecBitXor
	case BinBitOr:
		return PrecBitOr
	case BinAnd:
		return PrecLAnd
	case BinOr:
		return PrecLOr
	}
	return PrecCompare
}

// NeedsParAsLetScrutinee reports whether an expression of precedence p
// needs parentheses as the scrutinee of `let`.
func NeedsParAsLetScrutinee(p ExprPrecedence) bool { return p <= PrecLAnd }

func prefixAttrsPrecedence(attrs []*Attribute) ExprPrecedence {
	for _, a := range attrs {
		if a.Style == AttrOuter {
			return PrecPrefix
		}
	}
	return PrecUnambiguous
}

// Precedence is rustc's `Expr::precedence`.
func (e *Expr) Precedence() ExprPrecedence {
	switch k := e.Kind.(type) {
	case *Closure:
		if k.FnDecl.Output.Ty == nil {
			return PrecJump
		}
	case *ExprBreak:
		if k.Expr != nil {
			return PrecJump
		}
	case *ExprRet:
		if k.Expr != nil {
			return PrecJump
		}
	case *ExprYield:
		if !k.Postfix && k.Expr != nil {
			return PrecJump
		}
	case *ExprYeet:
		if k.Expr != nil {
			return PrecJump
		}
	case *ExprBecome:
		return PrecJump
	case *ExprRange:
		return PrecRange
	case *ExprBinary:
		return k.Op.Kind.Precedence()
	case *ExprCast:
		return PrecCast
	case *ExprAssign, *ExprAssignOp:
		return PrecAssign
	case *ExprAddrOf, *ExprLet, *ExprMove, *ExprUnary:
		return PrecPrefix
	}
	return prefixAttrsPrecedence(e.Attrs)
}

// ContainsExteriorStructLit is rustc's `contains_exterior_struct_lit`.
func ContainsExteriorStructLit(e *Expr) bool {
	for {
		switch k := e.Kind.(type) {
		case *StructExpr:
			return true
		case *ExprAssign:
			if ContainsExteriorStructLit(k.Lhs) {
				return true
			}
			e = k.Rhs
		case *ExprAssignOp:
			if ContainsExteriorStructLit(k.Lhs) {
				return true
			}
			e = k.Rhs
		case *ExprBinary:
			if ContainsExteriorStructLit(k.Lhs) {
				return true
			}
			e = k.Rhs
		case *ExprAwait:
			e = k.Expr
		case *ExprUnary:
			e = k.Expr
		case *ExprCast:
			e = k.Expr
		case *ExprType:
			e = k.Expr
		case *ExprFieldAccess:
			e = k.Expr
		case *ExprIndex:
			e = k.Expr
		case *ExprMatch:
			if k.Kind != MatchPostfix {
				return false
			}
			e = k.Scrutinee
		case *MethodCall:
			e = k.Receiver
		default:
			return false
		}
	}
}

// ExprIsComplete is rustc's `classify::expr_is_complete`.
func ExprIsComplete(e *Expr) bool {
	switch e.Kind.(type) {
	case *ExprIf, *ExprMatch, *ExprBlock, *ExprWhile, *ExprLoop, *ForLoop, *ExprTryBlock, *ExprConstBlock:
		return true
	}
	return false
}

// ExprRequiresSemiToBeStmt is rustc's
// `classify::expr_requires_semi_to_be_stmt`.
func ExprRequiresSemiToBeStmt(e *Expr) bool {
	if m, ok := e.Kind.(*MacCall); ok {
		return m.Args.Delim.Kind != DelimBrace
	}
	return !ExprIsComplete(e)
}

func exprRequiresSemiToBeStmt(e *Expr) bool { return ExprRequiresSemiToBeStmt(e) }

// LeadingLabeledExpr is rustc's `classify::leading_labeled_expr`.
func LeadingLabeledExpr(e *Expr) bool {
	for {
		switch k := e.Kind.(type) {
		case *ExprBlock:
			return k.Label != nil
		case *ForLoop:
			return k.Label != nil
		case *ExprLoop:
			return k.Label != nil
		case *ExprWhile:
			return k.Label != nil
		case *ExprAssign:
			e = k.Lhs
		case *ExprAssignOp:
			e = k.Lhs
		case *ExprAwait:
			e = k.Expr
		case *ExprMove:
			e = k.Expr
		case *ExprUse:
			e = k.Expr
		case *ExprBinary:
			e = k.Lhs
		case *ExprCall:
			e = k.Func
		case *ExprCast:
			e = k.Expr
		case *ExprFieldAccess:
			e = k.Expr
		case *ExprIndex:
			e = k.Expr
		case *ExprMatch:
			if k.Kind != MatchPostfix {
				return false
			}
			e = k.Scrutinee
		case *ExprRange:
			if k.Start == nil {
				return false
			}
			e = k.Start
		case *ExprTry:
			e = k.Expr
		case *MethodCall:
			e = k.Receiver
		default:
			return false
		}
	}
}

// exprTrailingBrace reports whether rustc's `classify::expr_trailing_brace`
// returns Some.
func exprTrailingBrace(e *Expr) bool {
	for {
		switch k := e.Kind.(type) {
		case *ExprAddrOf:
			e = k.Expr
		case *ExprAssign:
			e = k.Rhs
		case *ExprAssignOp:
			e = k.Rhs
		case *ExprBinary:
			e = k.Rhs
		case *ExprBreak:
			if k.Expr == nil {
				return false
			}
			e = k.Expr
		case *ExprLet:
			e = k.Expr
		case *ExprRange:
			if k.End == nil {
				return false
			}
			e = k.End
		case *ExprRet:
			if k.Expr == nil {
				return false
			}
			e = k.Expr
		case *ExprUnary:
			e = k.Expr
		case *ExprYeet:
			if k.Expr == nil {
				return false
			}
			e = k.Expr
		case *ExprMove:
			e = k.Expr
		case *ExprBecome:
			e = k.Expr
		case *ExprYield:
			if k.Expr == nil {
				return false
			}
			e = k.Expr
		case *Closure:
			e = k.Body
		case *ExprGen, *ExprBlock, *ForLoop, *ExprIf, *ExprLoop, *ExprMatch, *StructExpr, *ExprTryBlock,
			*ExprWhile, *ExprConstBlock:
			return true
		case *ExprCast:
			return typeTrailingBracedMacCall(k.Ty)
		case *MacCall:
			return k.Args.Delim.Kind == DelimBrace
		default:
			return false
		}
	}
}

func typeTrailingBracedMacCall(ty *Ty) bool {
	for {
		switch k := ty.Kind.(type) {
		case *MacCall:
			return k.Args.Delim.Kind == DelimBrace
		case *TyPtr:
			ty = k.Elem
		case *TyRef:
			ty = k.Elem
		case *TyPinnedRef:
			ty = k.Elem
		case *UnsafeBinderTy:
			ty = k.InnerTy
		case *FnPtrTy:
			if k.Decl.Output.Ty == nil {
				return false
			}
			ty = k.Decl.Output.Ty
		case *TyPath:
			r := pathReturnType(&k.Path)
			if r == nil {
				return false
			}
			ty = r
		case *TyTraitObject, *TyImplTrait:
			var bounds []GenericBound
			if t, ok := k.(*TyTraitObject); ok {
				bounds = t.Bounds
			} else {
				bounds = k.(*TyImplTrait).Bounds
			}
			if len(bounds) == 0 {
				return false
			}
			b, ok := bounds[len(bounds)-1].(*PolyTraitRef)
			if !ok {
				return false
			}
			r := pathReturnType(&b.TraitRef.Path)
			if r == nil {
				return false
			}
			ty = r
		default:
			return false
		}
	}
}

func pathReturnType(p *Path) *Ty {
	if len(p.Segments) == 0 {
		return nil
	}
	if a, ok := p.Segments[len(p.Segments)-1].Args.(*ParenthesizedArgs); ok {
		return a.Output.Ty
	}
	return nil
}

// fixupContext is rustc's `FixupContext`.
type fixupContext struct {
	stmt                            bool
	leftmostSubexpressionInStmt     bool
	matchArm                        bool
	leftmostSubexpressionInMatchArm bool
	parenthesizeExteriorStructLit   bool
	nextOperatorCanBeginExpr        bool
	nextOperatorCanContinueExpr     bool
}

func newStmtFixup() fixupContext     { return fixupContext{stmt: true} }
func newMatchArmFixup() fixupContext { return fixupContext{matchArm: true} }
func newCondFixup() fixupContext     { return fixupContext{parenthesizeExteriorStructLit: true} }

func (f fixupContext) leftmostSubexpression() fixupContext {
	f.leftmostSubexpressionInStmt = f.stmt || f.leftmostSubexpressionInStmt
	f.stmt = false
	f.leftmostSubexpressionInMatchArm = f.matchArm || f.leftmostSubexpressionInMatchArm
	f.matchArm = false
	f.nextOperatorCanBeginExpr = false
	f.nextOperatorCanContinueExpr = true
	return f
}

func (f fixupContext) leftmostSubexpressionWithDot() fixupContext {
	f.stmt = f.stmt || f.leftmostSubexpressionInStmt
	f.leftmostSubexpressionInStmt = false
	f.matchArm = f.matchArm || f.leftmostSubexpressionInMatchArm
	f.leftmostSubexpressionInMatchArm = false
	f.nextOperatorCanBeginExpr = false
	f.nextOperatorCanContinueExpr = true
	return f
}

func (f fixupContext) leftmostSubexpressionWithOperator(canBegin bool) fixupContext {
	f = f.leftmostSubexpression()
	f.nextOperatorCanBeginExpr = canBegin
	return f
}

func (f fixupContext) rightmostSubexpression() fixupContext {
	f.stmt = false
	f.leftmostSubexpressionInStmt = false
	f.matchArm = false
	f.leftmostSubexpressionInMatchArm = false
	return f
}

func (f fixupContext) wouldCauseStatementBoundary(e *Expr) bool {
	return (f.leftmostSubexpressionInStmt && !ExprRequiresSemiToBeStmt(e)) ||
		(f.leftmostSubexpressionInMatchArm && ExprIsComplete(e))
}

func (f fixupContext) needsParAsLetScrutinee(e *Expr) bool {
	return f.parenthesizeExteriorStructLit && ContainsExteriorStructLit(e) ||
		NeedsParAsLetScrutinee(f.precedence(e))
}

func isPrefixJump(e *Expr) bool {
	switch k := e.Kind.(type) {
	case *ExprBreak, *ExprRet, *ExprYeet:
		return true
	case *ExprYield:
		return !k.Postfix
	}
	return false
}

func (f fixupContext) precedence(e *Expr) ExprPrecedence {
	if f.nextOperatorCanBeginExpr && isPrefixJump(e) {
		return PrecJump
	}
	if !f.nextOperatorCanContinueExpr {
		if isPrefixJump(e) {
			return PrecPrefix
		}
		switch k := e.Kind.(type) {
		case *Closure:
			return PrecPrefix
		case *ExprRange:
			if k.Start == nil {
				return PrecPrefix
			}
		}
	}
	return e.Precedence()
}

// ---- expression printing ----

func (s *state) printElse(els *Expr) {
	if els == nil {
		return
	}
	switch k := els.Kind.(type) {
	case *ExprIf:
		cb := s.p.cbox(0)
		ib := s.p.ibox(0)
		s.p.word(" else if ")
		s.printExprAsCond(k.Cond)
		s.p.spaceBreak()
		s.printBlock(k.Then, cb, ib)
		s.printElse(k.Else)
	case *ExprBlock:
		cb := s.p.cbox(0)
		ib := s.p.ibox(0)
		s.p.word(" else ")
		s.printBlock(k.Block, cb, ib)
	default:
		panic("print_if saw if with weird alternative")
	}
}

func (s *state) printIf(test *Expr, blk *Block, els *Expr) {
	cb := s.p.cbox(0)
	ib := s.p.ibox(0)
	s.p.wordNbsp("if")
	s.printExprAsCond(test)
	s.p.spaceBreak()
	s.printBlock(blk, cb, ib)
	s.printElse(els)
}

func (s *state) printCallPost(args []*Expr) {
	s.p.popen()
	s.commasepExprs(ppInconsistent, args)
	s.p.pclose()
}

func (s *state) printExprAsCond(e *Expr) {
	s.printExprCondParen(e, condNeedsPar(e), newCondFixup())
}

func condNeedsPar(e *Expr) bool {
	switch e.Kind.(type) {
	case *ExprBreak, *Closure, *ExprRet, *ExprYeet:
		return true
	}
	return ContainsExteriorStructLit(e)
}

func (s *state) printExprCondParen(e *Expr, needsPar bool, fixup fixupContext) {
	if needsPar {
		s.p.popen()
		fixup = fixupContext{}
	}
	s.printExpr(e, fixup)
	if needsPar {
		s.p.pclose()
	}
}

func (s *state) printExprAnonConst(c *AnonConst, attrs []*Attribute) {
	ib := s.p.ibox(ppIndentUnit)
	s.p.word("const")
	s.p.nbsp()
	if b, ok := c.Value.Kind.(*ExprBlock); ok && b.Label == nil {
		cb := s.p.cbox(0)
		ib := s.p.ibox(0)
		s.printBlockWithAttrs(b.Block, attrs, cb, ib)
	} else {
		s.printExpr(c.Value, fixupContext{})
	}
	s.p.end(ib)
}

func (s *state) printExprStruct(se *StructExpr) {
	if se.QSelf != nil {
		s.printQPath(&se.Path, se.QSelf, true)
	} else {
		s.printPath(&se.Path, true, 0)
	}
	s.p.nbsp()
	s.p.word("{")
	hasRest := se.Rest.Kind != StructRestNone
	if len(se.Fields) == 0 && !hasRest {
		s.p.word("}")
		return
	}
	cb := s.p.cbox(0)
	for idx, f := range se.Fields {
		isLast := idx == len(se.Fields)-1
		s.maybePrintComment(f.Span.Hi)
		s.printOuterAttributes(f.Attrs)
		if idx == 0 {
			s.p.spaceIfNotBOL()
		}
		if !f.IsShorthand {
			s.printIdent(f.Ident)
			s.p.wordNbsp(":")
		}
		s.printExpr(f.Expr, fixupContext{})
		if !isLast || hasRest {
			s.p.wordSpace(",")
		} else {
			s.p.trailingCommaOrSpace()
		}
	}
	if hasRest {
		if len(se.Fields) == 0 {
			s.p.spaceBreak()
		}
		s.p.word("..")
		if se.Rest.Kind == StructRestBase {
			s.printExpr(se.Rest.Base, fixupContext{})
		}
		s.p.spaceBreak()
	}
	s.p.offset(-ppIndentUnit)
	s.p.end(cb)
	s.p.word("}")
}

func isNumericName(name string) bool {
	for i := 0; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

func exprEndsWithDot(e *Expr) bool {
	l, ok := e.Kind.(*ExprLit)
	return ok && l.Lit.Kind == LitFloat && l.Lit.Suffix == "" && strings.HasSuffix(l.Lit.Symbol, ".")
}

func (s *state) printExprCall(fn *Expr, args []*Expr, fixup fixupContext) {
	fnFixup := fixup.leftmostSubexpressionWithOperator(true)
	var needsParen bool
	if f, ok := fn.Kind.(*ExprFieldAccess); ok {
		needsParen = !isNumericName(f.Ident.Name)
	} else {
		needsParen = fnFixup.precedence(fn) < PrecUnambiguous || ExprIsComplete(fn)
	}
	s.printExprCondParen(fn, needsParen, fnFixup)
	s.printCallPost(args)
}

func (s *state) printExprMethodCall(m *MethodCall, fixup fixupContext) {
	needsParen := m.Receiver.Precedence() < PrecUnambiguous
	s.printExprCondParen(m.Receiver, needsParen, fixup.leftmostSubexpressionWithDot())
	if !needsParen && exprEndsWithDot(m.Receiver) {
		s.p.word(" ")
	}
	s.p.word(".")
	s.printIdent(m.Seg.Ident)
	if m.Seg.Args != nil {
		s.printGenericArgs(m.Seg.Args, true)
	}
	s.printCallPost(m.Args)
}

func (s *state) printExprBinary(op BinOpKind, lhs, rhs *Expr, fixup fixupContext) {
	canBegin := false
	switch op {
	case BinSub, BinMul, BinAnd, BinOr, BinBitAnd, BinBitOr, BinShl, BinLt:
		canBegin = true
	}
	leftFixup := fixup.leftmostSubexpressionWithOperator(canBegin)
	binopPrec := op.Precedence()
	leftPrec := leftFixup.precedence(lhs)
	rightPrec := fixup.precedence(rhs)
	var leftNeeds, rightNeeds bool
	if op.IsComparison() {
		leftNeeds, rightNeeds = leftPrec <= binopPrec, rightPrec <= binopPrec
	} else {
		leftNeeds, rightNeeds = leftPrec < binopPrec, rightPrec <= binopPrec
	}
	switch lhs.Kind.(type) {
	case *ExprCast:
		if op == BinLt || op == BinShl {
			leftNeeds = true
		}
	case *ExprLet:
		if !NeedsParAsLetScrutinee(binopPrec) {
			leftNeeds = true
		}
	}
	s.printExprCondParen(lhs, leftNeeds, leftFixup)
	s.p.spaceBreak()
	s.p.wordSpace(op.AsStr())
	s.printExprCondParen(rhs, rightNeeds, fixup.rightmostSubexpression())
}

func (s *state) printExpr(e *Expr, fixup fixupContext) { s.printExprOuterAttrStyle(e, true, fixup) }

func (s *state) postfixOperand(e *Expr, fixup fixupContext) {
	s.printExprCondParen(e, e.Precedence() < PrecUnambiguous, fixup.leftmostSubexpressionWithDot())
}

func (s *state) printExprOuterAttrStyle(expr *Expr, inline bool, fixup fixupContext) {
	s.maybePrintComment(expr.Span.Lo)
	attrs := expr.Attrs
	if inline {
		s.printOuterAttributesInline(attrs)
	} else {
		s.printOuterAttributes(attrs)
	}
	ib := s.p.ibox(ppIndentUnit)
	needsPar := fixup.wouldCauseStatementBoundary(expr)
	if !needsPar && len(attrs) > 0 {
		switch expr.Kind.(type) {
		case *ExprBinary, *ExprCast, *ExprAssign, *ExprAssignOp, *ExprRange:
			needsPar = true
		}
	}
	if needsPar {
		s.p.popen()
		fixup = fixupContext{}
	}
	p := &s.p
	switch k := expr.Kind.(type) {
	case *ExprArray:
		ib := p.ibox(ppIndentUnit)
		p.word("[")
		s.commasepExprs(ppInconsistent, k.Elems)
		p.word("]")
		p.end(ib)
	case *ExprConstBlock:
		s.printExprAnonConst(k.AnonConst, attrs)
	case *ExprRepeat:
		ib := p.ibox(ppIndentUnit)
		p.word("[")
		s.printExpr(k.Elem, fixupContext{})
		p.wordSpace(";")
		s.printExpr(k.Count.Value, fixupContext{})
		p.word("]")
		p.end(ib)
	case *StructExpr:
		s.printExprStruct(k)
	case *ExprTup:
		p.popen()
		s.commasepExprs(ppInconsistent, k.Elems)
		if len(k.Elems) == 1 {
			p.word(",")
		}
		p.pclose()
	case *ExprCall:
		s.printExprCall(k.Func, k.Args, fixup)
	case *MethodCall:
		s.printExprMethodCall(k, fixup)
	case *ExprBinary:
		s.printExprBinary(k.Op.Kind, k.Lhs, k.Rhs, fixup)
	case *ExprUnary:
		p.word(k.Op.AsStr())
		s.printExprCondParen(k.Expr, fixup.precedence(k.Expr) < PrecPrefix, fixup.rightmostSubexpression())
	case *ExprAddrOf:
		p.word("&")
		switch k.Kind {
		case BorrowRef:
			s.printMutability(k.Mut, false)
		case BorrowRaw:
			p.wordNbsp("raw")
			s.printMutability(k.Mut, true)
		case BorrowPin:
			p.wordNbsp("pin")
			s.printMutability(k.Mut, true)
		}
		s.printExprCondParen(k.Expr, fixup.precedence(k.Expr) < PrecPrefix, fixup.rightmostSubexpression())
	case *ExprLit:
		s.printTokenLiteral(k.Lit, expr.Span)
	case *ExprIncludedBytes:
		s.printTokenLiteral(Lit{Kind: LitByteStr, Symbol: EscapeByteStrSymbol(k.Bytes)}, expr.Span)
	case *ExprCast:
		s.printExprCondParen(k.Expr, k.Expr.Precedence() < PrecCast, fixup.leftmostSubexpression())
		p.spaceBreak()
		p.wordSpace("as")
		s.printType(k.Ty)
	case *ExprType:
		p.word("k#type_ascribe")
		p.popen()
		ib := p.ibox(0)
		s.printExpr(k.Expr, fixupContext{})
		p.word(",")
		p.spaceIfNotBOL()
		s.printType(k.Ty)
		p.end(ib)
		p.pclose()
	case *ExprLet:
		s.printLet(k.Pat, k.Expr, fixup)
	case *ExprIf:
		s.printIf(k.Cond, k.Then, k.Else)
	case *ExprWhile:
		if k.Label != nil {
			s.printIdent(k.Label.Ident)
			p.wordSpace(":")
		}
		cb := p.cbox(0)
		ib := p.ibox(0)
		p.wordNbsp("while")
		s.printExprAsCond(k.Cond)
		p.spaceBreak()
		s.printBlockWithAttrs(k.Body, attrs, cb, ib)
	case *ForLoop:
		if k.Label != nil {
			s.printIdent(k.Label.Ident)
			p.wordSpace(":")
		}
		cb := p.cbox(0)
		ib := p.ibox(0)
		p.wordNbsp("for")
		if k.Kind == ForLoopForAwait {
			p.wordNbsp("await")
		}
		s.printPat(k.Pat)
		p.spaceBreak()
		p.wordSpace("in")
		s.printExprAsCond(k.Iter)
		p.spaceBreak()
		s.printBlockWithAttrs(k.Body, attrs, cb, ib)
	case *ExprLoop:
		cb := p.cbox(0)
		ib := p.ibox(0)
		if k.Label != nil {
			s.printIdent(k.Label.Ident)
			p.wordSpace(":")
		}
		p.wordNbsp("loop")
		s.printBlockWithAttrs(k.Body, attrs, cb, ib)
	case *ExprMatch:
		cb := p.cbox(0)
		ib := p.ibox(0)
		if k.Kind == MatchPrefix {
			p.wordNbsp("match")
			s.printExprAsCond(k.Scrutinee)
			p.spaceBreak()
		} else {
			s.postfixOperand(k.Scrutinee, fixup)
			p.wordNbsp(".match")
		}
		s.bopen(ib)
		s.printInnerAttributesNoTrailingHardbreak(attrs)
		for _, arm := range k.Arms {
			s.printArm(arm)
		}
		s.bclose(k.Scrutinee.Span, len(attrs) == 0 && len(k.Arms) == 0, cb)
	case *Closure:
		if k.Binder.Present {
			s.printFormalGenericParams(k.Binder.GenericParams)
		}
		s.printConstness(k.Constness)
		if k.Movability == Static {
			p.wordSpace("static")
		}
		if k.CoroutineMarker != nil {
			s.printCoroutineMarker(k.CoroutineMarker.Kind)
		}
		s.printCaptureClause(k.CaptureClause)
		s.printFnParamsAndRet(k.FnDecl, true)
		p.spaceBreak()
		s.printExpr(k.Body, fixupContext{})
	case *ExprBlock:
		if k.Label != nil {
			s.printIdent(k.Label.Ident)
			p.wordSpace(":")
		}
		cb := p.cbox(0)
		ib := p.ibox(0)
		s.printBlockWithAttrs(k.Block, attrs, cb, ib)
	case *ExprGen:
		p.wordNbsp(k.Kind.String())
		s.printCaptureClause(k.Capture)
		cb := p.cbox(0)
		ib := p.ibox(0)
		s.printBlockWithAttrs(k.Block, attrs, cb, ib)
	case *ExprAwait:
		s.postfixOperand(k.Expr, fixup)
		p.word(".await")
	case *ExprMove:
		p.word("move(")
		s.printExpr(k.Expr, fixupContext{})
		p.word(")")
	case *ExprUse:
		s.printExprCondParen(k.Expr, k.Expr.Precedence() < PrecUnambiguous, fixup)
		p.word(".use")
	case *ExprAssign:
		s.printExprCondParen(k.Lhs, k.Lhs.Precedence() <= PrecRange, fixup.leftmostSubexpression())
		p.spaceBreak()
		p.wordSpace("=")
		s.printExprCondParen(k.Rhs, fixup.precedence(k.Rhs) < PrecAssign, fixup.rightmostSubexpression())
	case *ExprAssignOp:
		s.printExprCondParen(k.Lhs, k.Lhs.Precedence() <= PrecRange, fixup.leftmostSubexpression())
		p.spaceBreak()
		p.wordSpace(k.Op.Kind.AsStr())
		s.printExprCondParen(k.Rhs, fixup.precedence(k.Rhs) < PrecAssign, fixup.rightmostSubexpression())
	case *ExprFieldAccess:
		needsParen := k.Expr.Precedence() < PrecUnambiguous
		s.printExprCondParen(k.Expr, needsParen, fixup.leftmostSubexpressionWithDot())
		if !needsParen && exprEndsWithDot(k.Expr) {
			p.word(" ")
		}
		p.word(".")
		s.printIdent(k.Ident)
	case *ExprIndex:
		ef := fixup.leftmostSubexpressionWithOperator(true)
		s.printExprCondParen(k.Expr, ef.precedence(k.Expr) < PrecUnambiguous || ExprIsComplete(k.Expr), ef)
		p.word("[")
		s.printExpr(k.Index, fixupContext{})
		p.word("]")
	case *ExprRange:
		const fake = PrecLOr
		if k.Start != nil {
			sf := fixup.leftmostSubexpressionWithOperator(true)
			needsParen := sf.precedence(k.Start) < fake
			s.printExprCondParen(k.Start, needsParen, sf)
			if !needsParen && exprEndsWithDot(k.Start) {
				p.word(" ")
			}
		}
		if k.Limits == RangeHalfOpen {
			p.word("..")
		} else {
			p.word("..=")
		}
		if k.End != nil {
			s.printExprCondParen(k.End, fixup.precedence(k.End) < fake, fixup.rightmostSubexpression())
		}
	case *ExprUnderscore:
		p.word("_")
	case *ExprPath:
		if k.QSelf == nil {
			s.printPath(&k.Path, true, 0)
		} else {
			s.printQPath(&k.Path, k.QSelf, true)
		}
	case *ExprBreak:
		p.word("break")
		if k.Label != nil {
			p.spaceBreak()
			s.printIdent(k.Label.Ident)
		}
		if k.Expr != nil {
			p.spaceBreak()
			s.printExprCondParen(k.Expr, k.Label == nil && LeadingLabeledExpr(k.Expr), fixup.rightmostSubexpression())
		}
	case *ExprContinue:
		p.word("continue")
		if k.Label != nil {
			p.spaceBreak()
			s.printIdent(k.Label.Ident)
		}
	case *ExprRet:
		p.word("return")
		if k.Expr != nil {
			p.word(" ")
			s.printExpr(k.Expr, fixup.rightmostSubexpression())
		}
	case *ExprYeet:
		p.word("do")
		p.word(" ")
		p.word("yeet")
		if k.Expr != nil {
			p.word(" ")
			s.printExpr(k.Expr, fixup.rightmostSubexpression())
		}
	case *ExprBecome:
		p.word("become")
		p.word(" ")
		s.printExpr(k.Expr, fixup.rightmostSubexpression())
	case *InlineAsm:
		p.word(k.AsmMacro.MacroName() + "!")
		s.printInlineAsm(k)
	case *FormatArgs:
		p.word("format_args!")
		p.popen()
		ib := p.ibox(0)
		p.word(reconstructFormatArgsTemplateString(k.Template))
		for _, arg := range k.Arguments.AllArgs() {
			p.wordSpace(",")
			s.printExpr(arg.Expr, fixupContext{})
		}
		p.end(ib)
		p.pclose()
	case *ExprOffsetOf:
		p.word("k#offset_of")
		p.popen()
		ib := p.ibox(0)
		s.printType(k.Container)
		p.word(",")
		p.spaceBreak()
		for i, f := range k.Fields {
			if i > 0 {
				p.word(".")
			}
			s.printIdent(f)
		}
		p.end(ib)
		p.pclose()
	case *MacCall:
		s.printMac(k)
	case *ExprParen:
		p.popen()
		s.printExpr(k.Expr, fixupContext{})
		p.pclose()
	case *ExprYield:
		if k.Postfix {
			s.postfixOperand(k.Expr, fixup)
			p.word(".yield")
		} else {
			p.word("yield")
			if k.Expr != nil {
				p.spaceBreak()
				s.printExpr(k.Expr, fixup.rightmostSubexpression())
			}
		}
	case *ExprTry:
		s.postfixOperand(k.Expr, fixup)
		p.word("?")
	case *ExprTryBlock:
		cb := p.cbox(0)
		ib := p.ibox(0)
		p.wordNbsp("try")
		if k.Ty != nil {
			p.wordNbsp("bikeshed")
			s.printType(k.Ty)
			p.spaceBreak()
		}
		s.printBlockWithAttrs(k.Block, attrs, cb, ib)
	case *ExprUnsafeBinderCast:
		if k.Kind == UnsafeBinderWrap {
			p.word("k#wrap_binder")
		} else {
			p.word("k#unwrap_binder")
		}
		p.popen()
		ib := p.ibox(0)
		s.printExpr(k.Expr, fixupContext{})
		if k.Ty != nil {
			p.word(",")
			p.spaceBreak()
			s.printType(k.Ty)
		}
		p.end(ib)
		p.pclose()
	case *ExprGcaMacro:
		p.wordNbsp("core::gca!")
		p.popen()
		s.printExpr(k.Expr, fixupContext{})
		p.pclose()
	default:
		panic("printExpr: unexpected expression kind")
	}
	if needsPar {
		p.pclose()
	}
	p.end(ib)
}

func (s *state) printArm(arm *Arm) {
	p := &s.p
	if len(arm.Attrs) == 0 {
		p.spaceBreak()
	}
	cb := p.cbox(ppIndentUnit)
	ib := p.ibox(0)
	s.maybePrintComment(arm.Pat.Span.Lo)
	s.printOuterAttributes(arm.Attrs)
	s.printPat(arm.Pat)
	p.spaceBreak()
	if arm.Guard != nil {
		p.wordSpace("if")
		s.printExpr(arm.Guard.Cond, fixupContext{})
		p.spaceBreak()
	}
	if arm.Body != nil {
		p.wordSpace("=>")
		if b, ok := arm.Body.Kind.(*ExprBlock); ok {
			if b.Label != nil {
				s.printIdent(b.Label.Ident)
				p.wordSpace(":")
			}
			s.printBlockUnclosedIndent(b.Block, ib)
			if b.Block.Rules == BlockUnsafeUserProvided {
				p.word(",")
			}
		} else {
			p.end(ib)
			s.printExpr(arm.Body, newMatchArmFixup())
			p.word(",")
		}
	} else {
		p.end(ib)
		p.word(",")
	}
	p.end(cb)
}

func (s *state) printCaptureClause(c CaptureBy) {
	switch c.Kind {
	case CaptureByValue:
		s.p.wordSpace("move")
	case CaptureByUse:
		s.p.wordSpace("use")
	}
}

func reconstructFormatArgsTemplateString(pieces []FormatArgsPiece) string {
	var t strings.Builder
	t.WriteByte('"')
	count := func(c *FormatCount) {
		if c.IsArg {
			t.WriteString(strconv.Itoa(c.Arg.Index))
			t.WriteByte('$')
		} else {
			t.WriteString(strconv.Itoa(int(c.Literal)))
		}
	}
	for _, piece := range pieces {
		if piece.Placeholder == nil {
			for _, c := range piece.Literal {
				writeCharEscapeDebug(&t, c, true)
				if c == '{' || c == '}' {
					t.WriteRune(c)
				}
			}
			continue
		}
		ph := piece.Placeholder
		o := &ph.FormatOptions
		t.WriteByte('{')
		t.WriteString(strconv.Itoa(ph.Argument.Index))
		if *o != (FormatOptions{}) || ph.FormatTrait != FormatDisplay {
			t.WriteByte(':')
		}
		if o.HasFill {
			t.WriteRune(o.Fill)
		}
		switch o.Alignment {
		case FormatAlignLeft:
			t.WriteByte('<')
		case FormatAlignRight:
			t.WriteByte('>')
		case FormatAlignCenter:
			t.WriteByte('^')
		}
		switch o.Sign {
		case FormatSignPlus:
			t.WriteByte('+')
		case FormatSignMinus:
			t.WriteByte('-')
		}
		if o.Alternate {
			t.WriteByte('#')
		}
		if o.ZeroPad {
			t.WriteByte('0')
		}
		if o.Width != nil {
			count(o.Width)
		}
		if o.Precision != nil {
			t.WriteByte('.')
			count(o.Precision)
		}
		switch o.DebugHex {
		case FormatDebugHexLower:
			t.WriteByte('x')
		case FormatDebugHexUpper:
			t.WriteByte('X')
		}
		t.WriteString([...]string{"", "?", "e", "E", "o", "p", "b", "x", "X"}[ph.FormatTrait])
		t.WriteByte('}')
	}
	t.WriteByte('"')
	return t.String()
}
