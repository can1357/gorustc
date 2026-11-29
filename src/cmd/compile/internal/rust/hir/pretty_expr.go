package hir

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// exprPrecedence is rustc_ast::util::parser::ExprPrecedence.
type exprPrecedence uint8

const (
	precJump exprPrecedence = iota
	precAssign
	precRange
	precLOr
	precLAnd
	precCompare
	precBitOr
	precBitXor
	precBitAnd
	precShift
	precSum
	precProduct
	precCast
	precPrefix
	precUnambiguous
)

// needsParAsLetScrutinee is rustc's parser::needs_par_as_let_scrutinee.
func needsParAsLetScrutinee(p exprPrecedence) bool { return p <= precLAnd }

func binOpPrecedence(k BinOpKind) exprPrecedence {
	switch k {
	case BinMul, BinDiv, BinRem:
		return precProduct
	case BinAdd, BinSub:
		return precSum
	case BinShl, BinShr:
		return precShift
	case BinBitAnd:
		return precBitAnd
	case BinBitXor:
		return precBitXor
	case BinBitOr:
		return precBitOr
	case BinLt, BinGt, BinLe, BinGe, BinEq, BinNe:
		return precCompare
	case BinAnd:
		return precLAnd
	default:
		return precLOr
	}
}

// precedence is rustc's hir::Expr::precedence with the printer's attribute
// test.
func (s *prettyState) precedence(e *Expr) exprPrecedence {
	prefixAttrs := func() exprPrecedence {
		if len(s.attrs(e.HirId)) != 0 {
			return precPrefix
		}
		return precUnambiguous
	}
	switch k := e.Kind.(type) {
	case *Closure:
		if k.FnDecl.Output.Ty == nil {
			return precJump
		}
		return prefixAttrs()
	case *ExprBreak, *ExprRet, *ExprYield, *ExprBecome:
		return precJump
	case *ExprBinary:
		return binOpPrecedence(k.Op.Node)
	case *ExprCast:
		return precCast
	case *ExprAssign, *ExprAssignOp:
		return precAssign
	case *ExprAddrOf, *LetExpr, *ExprUnary:
		return precPrefix
	case *ExprDropTemps:
		return s.precedence(k.Expr)
	default:
		return prefixAttrs()
	}
}

// exprRequiresSemiToBeStmt is rustc_hir_pretty::expr_requires_semi_to_be_stmt.
func exprRequiresSemiToBeStmt(e *Expr) bool {
	switch e.Kind.(type) {
	case *ExprIf, *ExprMatch, *ExprBlock, *ExprLoop:
		return false
	}
	return true
}

func stmtEndsWithSemi(k StmtKind) bool {
	switch k := k.(type) {
	case *LetStmt:
		return true
	case *StmtExpr:
		return exprRequiresSemiToBeStmt(k.Expr)
	}
	return false
}

// containsExteriorStructLit is rustc_hir_pretty::contains_exterior_struct_lit.
func containsExteriorStructLit(e *Expr) bool {
	switch k := e.Kind.(type) {
	case *ExprStruct:
		return true
	case *ExprAssign:
		return containsExteriorStructLit(k.Lhs) || containsExteriorStructLit(k.Rhs)
	case *ExprAssignOp:
		return containsExteriorStructLit(k.Lhs) || containsExteriorStructLit(k.Rhs)
	case *ExprBinary:
		return containsExteriorStructLit(k.Lhs) || containsExteriorStructLit(k.Rhs)
	case *ExprUnary:
		return containsExteriorStructLit(k.Expr)
	case *ExprCast:
		return containsExteriorStructLit(k.Expr)
	case *ExprType:
		return containsExteriorStructLit(k.Expr)
	case *ExprFieldAccess:
		return containsExteriorStructLit(k.Expr)
	case *ExprIndex:
		return containsExteriorStructLit(k.Base)
	case *ExprMethodCall:
		return containsExteriorStructLit(k.Receiver)
	}
	return false
}

func condNeedsPar(e *Expr) bool {
	switch e.Kind.(type) {
	case *ExprBreak, *Closure, *ExprRet:
		return true
	}
	return containsExteriorStructLit(e)
}

// ---- statements and blocks ----

func (s *prettyState) printLocal(super bool, init *Expr, els *Block, decl func()) {
	s.p.SpaceIfNotBOL()
	ib1 := s.p.Ibox(prettyIndentUnit)
	if super {
		s.p.WordNbsp("super")
	}
	s.p.WordNbsp("let")
	ib2 := s.p.Ibox(prettyIndentUnit)
	decl()
	s.p.End(ib2)
	if init != nil {
		s.p.Nbsp()
		s.p.WordSpace("=")
		s.printExpr(init)
	}
	if els != nil {
		s.p.Nbsp()
		s.p.WordSpace("else")
		cb := s.p.Cbox(0)
		ib := s.p.Ibox(0)
		s.printBlock(els, cb, ib)
	}
	s.p.End(ib1)
}

func (s *prettyState) printLocalDecl(l *LetStmt) {
	s.printPat(l.Pat)
	if l.Ty != nil {
		s.p.WordSpace(":")
		s.printType(l.Ty)
	}
}

func (s *prettyState) printStmt(st *Stmt) {
	s.p.MaybePrintComment(st.Span.Lo)
	switch k := st.Kind.(type) {
	case *LetStmt:
		s.printLocal(k.Super, k.Init, k.Els, func() { s.printLocalDecl(k) })
	case *StmtItem:
		s.nestedItem(k.Item)
	case *StmtExpr:
		s.p.SpaceIfNotBOL()
		s.printExpr(k.Expr)
	case *StmtSemi:
		s.p.SpaceIfNotBOL()
		s.printExpr(k.Expr)
		s.p.Word(";")
	}
	if stmtEndsWithSemi(st.Kind) {
		s.p.Word(";")
	}
	s.p.MaybePrintTrailingComment(st.Span, 0, false)
}

func (s *prettyState) printBlock(b *Block, cb, ib syntax.PPBox) {
	s.printBlockMaybeUnclosed(b, &cb, ib)
}

func (s *prettyState) printBlockUnclosed(b *Block, ib syntax.PPBox) {
	s.printBlockMaybeUnclosed(b, nil, ib)
}

func (s *prettyState) printBlockMaybeUnclosed(b *Block, cb *syntax.PPBox, ib syntax.PPBox) {
	if b.Rules.Unsafe {
		s.p.WordSpace("unsafe")
	}
	s.p.MaybePrintComment(b.Span.Lo)
	s.bopen(ib)
	for _, st := range b.Stmts {
		s.printStmt(st)
	}
	if b.Expr != nil {
		s.p.SpaceIfNotBOL()
		s.printExpr(b.Expr)
		s.p.MaybePrintTrailingComment(b.Expr.Span, b.Span.Hi, true)
	}
	s.bcloseMaybeOpen(b.Span, cb)
}

func (s *prettyState) printElse(els *Expr) {
	if els == nil {
		return
	}
	switch k := els.Kind.(type) {
	case *ExprIf:
		if tb, ok := k.Then.Kind.(*ExprBlock); ok && tb.Label == nil {
			cb := s.p.Cbox(0)
			ib := s.p.Ibox(0)
			s.p.Word(" else if ")
			s.printExprAsCond(k.Cond)
			s.p.Space()
			s.printBlock(tb.Block, cb, ib)
			s.printElse(k.Else)
			return
		}
	case *ExprBlock:
		if k.Label == nil {
			cb := s.p.Cbox(0)
			ib := s.p.Ibox(0)
			s.p.Word(" else ")
			s.printBlock(k.Block, cb, ib)
			return
		}
	}
	base.Bugf("print_if saw if with weird alternative")
}

func (s *prettyState) printIf(test, blk, els *Expr) {
	b, ok := blk.Kind.(*ExprBlock)
	if !ok || b.Label != nil {
		base.Bugf("non-block then expr")
	}
	cb := s.p.Cbox(0)
	ib := s.p.Ibox(0)
	s.p.WordNbsp("if")
	s.printExprAsCond(test)
	s.p.Space()
	s.printBlock(b.Block, cb, ib)
	s.printElse(els)
}

// ---- expressions ----

func (s *prettyState) printCallPost(args []*Expr) {
	s.p.Popen()
	s.commasepExprs(false, args)
	s.p.Pclose()
}

func (s *prettyState) printExprAsCond(e *Expr) { s.printExprCondParen(e, condNeedsPar(e)) }

func (s *prettyState) printExprCondParen(e *Expr, needsPar bool) {
	if needsPar {
		s.p.Popen()
	}
	if dt, ok := e.Kind.(*ExprDropTemps); ok {
		s.printExpr(dt.Expr)
	} else {
		s.printExpr(e)
	}
	if needsPar {
		s.p.Pclose()
	}
}

func (s *prettyState) printLet(pat *Pat, ty *Ty, init *Expr) {
	s.p.WordSpace("let")
	s.printPat(pat)
	if ty != nil {
		s.p.WordSpace(":")
		s.printType(ty)
	}
	s.p.Space()
	s.p.WordSpace("=")
	s.printExprCondParen(init, condNeedsPar(init) || needsParAsLetScrutinee(s.precedence(init)))
}

func (s *prettyState) printExprField(f *ExprField) {
	cb := s.p.Cbox(prettyIndentUnit)
	s.printAttrs(s.attrs(f.HirId))
	if !f.IsShorthand {
		s.printIdent(f.Ident)
		s.p.WordSpace(":")
	}
	s.printExpr(f.Expr)
	s.p.End(cb)
}

func (s *prettyState) printExprBinary(op BinOpKind, lhs, rhs *Expr) {
	binopPrec := binOpPrecedence(op)
	leftPrec := s.precedence(lhs)
	rightPrec := s.precedence(rhs)
	var leftParen, rightParen bool
	switch op {
	case BinEq, BinNe, BinLt, BinLe, BinGt, BinGe: // Fixity::None
		leftParen, rightParen = leftPrec <= binopPrec, rightPrec <= binopPrec
	default: // Fixity::Left
		leftParen, rightParen = leftPrec < binopPrec, rightPrec <= binopPrec
	}
	switch lhs.Kind.(type) {
	case *ExprCast:
		if op == BinLt || op == BinShl {
			leftParen = true
		}
	case *LetExpr:
		if !needsParAsLetScrutinee(binopPrec) {
			leftParen = true
		}
	}
	s.printExprCondParen(lhs, leftParen)
	s.p.Space()
	s.p.WordSpace(op.String())
	s.printExprCondParen(rhs, rightParen)
}

func (s *prettyState) printInlineAsm(asm *InlineAsm) {
	n := 1 + len(asm.Operands)
	if asm.Options != 0 {
		n++
	}
	reg := func(r InlineAsmRegOrRegClass) string {
		if r.IsClass {
			return r.Name
		}
		return `"` + r.Name + `"`
	}
	s.p.Popen()
	s.commasep(true, n, func(i int) {
		if i == 0 {
			s.p.PrintString(asmTemplateString(asm.Template), syntax.StrStyle{})
			return
		}
		if i-1 == len(asm.Operands) {
			s.p.Word("options")
			s.p.Popen()
			var names []string
			for j, name := range []string{"pure", "nomem", "readonly", "preserves_flags", "noreturn",
				"nostack", "att_syntax", "raw", "may_unwind"} {
				if asm.Options&(1<<j) != 0 {
					names = append(names, name)
				}
			}
			s.commasep(false, len(names), func(j int) { s.p.Word(names[j]) })
			s.p.Pclose()
			return
		}
		switch op := asm.Operands[i-1].Op.(type) {
		case *AsmIn:
			s.p.Word("in")
			s.p.Popen()
			s.p.Word(reg(op.Reg))
			s.p.Pclose()
			s.p.Space()
			s.printExpr(op.Expr)
		case *AsmOut:
			if op.Late {
				s.p.Word("lateout")
			} else {
				s.p.Word("out")
			}
			s.p.Popen()
			s.p.Word(reg(op.Reg))
			s.p.Pclose()
			s.p.Space()
			if op.Expr != nil {
				s.printExpr(op.Expr)
			} else {
				s.p.Word("_")
			}
		case *AsmInOut:
			if op.Late {
				s.p.Word("inlateout")
			} else {
				s.p.Word("inout")
			}
			s.p.Popen()
			s.p.Word(reg(op.Reg))
			s.p.Pclose()
			s.p.Space()
			s.printExpr(op.Expr)
		case *AsmSplitInOut:
			if op.Late {
				s.p.Word("inlateout")
			} else {
				s.p.Word("inout")
			}
			s.p.Popen()
			s.p.Word(reg(op.Reg))
			s.p.Pclose()
			s.p.Space()
			s.printExpr(op.InExpr)
			s.p.Space()
			s.p.WordSpace("=>")
			if op.OutExpr != nil {
				s.printExpr(op.OutExpr)
			} else {
				s.p.Word("_")
			}
		case *AsmConst:
			s.p.Word("const")
			s.p.Space()
			s.nestedBody(op.AnonConst.Body)
		case *AsmSymFn:
			s.p.Word("sym_fn")
			s.p.Space()
			s.printExpr(op.Expr)
		case *AsmSymStatic:
			s.p.Word("sym_static")
			s.p.Space()
			s.printQPath(op.QPath, true)
		case *AsmLabel:
			cb, ib := s.head("label")
			s.printBlock(op.Block, cb, ib)
		}
	})
	s.p.Pclose()
}

func asmMacroName(m AsmMacro) string {
	switch m {
	case AsmMacroGlobalAsm:
		return "global_asm"
	case AsmMacroNakedAsm:
		return "naked_asm"
	}
	return "asm"
}

func (s *prettyState) printExpr(e *Expr) {
	s.p.MaybePrintComment(e.Span.Lo)
	s.printAttrs(s.attrs(e.HirId))
	ib := s.p.Ibox(prettyIndentUnit)
	if s.opts.ExprAnn != nil {
		s.opts.ExprAnn(s.p, s.body, e, false)
	}
	switch k := e.Kind.(type) {
	case *ExprArray:
		vib := s.p.Ibox(prettyIndentUnit)
		s.p.Word("[")
		s.commasepExprs(false, k.Elems)
		s.p.Word("]")
		s.p.End(vib)
	case *ConstBlock:
		cib := s.p.Ibox(prettyIndentUnit)
		s.p.WordSpace("const")
		s.nestedBody(k.Body)
		s.p.End(cib)
	case *ExprRepeat:
		rib := s.p.Ibox(prettyIndentUnit)
		s.p.Word("[")
		s.printExpr(k.Elem)
		s.p.WordSpace(";")
		s.printConstArg(k.Count)
		s.p.Word("]")
		s.p.End(rib)
	case *ExprStruct:
		s.printQPath(k.QPath, true)
		s.p.Nbsp()
		s.p.WordSpace("{")
		s.commasepCmnt(true, len(k.Fields), func(i int) { s.printExprField(k.Fields[i]) },
			func(i int) base.Span { return k.Fields[i].Span })
		switch k.Tail.Kind {
		case StructTailBase:
			tib := s.p.Ibox(prettyIndentUnit)
			if len(k.Fields) != 0 {
				s.p.Word(",")
				s.p.Space()
			}
			s.p.Word("..")
			s.printExpr(k.Tail.Base)
			s.p.End(tib)
		case StructTailDefaultFields:
			tib := s.p.Ibox(prettyIndentUnit)
			if len(k.Fields) != 0 {
				s.p.Word(",")
				s.p.Space()
			}
			s.p.Word("..")
			s.p.End(tib)
		}
		s.p.Space()
		s.p.Word("}")
	case *ExprTup:
		s.p.Popen()
		s.commasepExprs(false, k.Elems)
		if len(k.Elems) == 1 {
			s.p.Word(",")
		}
		s.p.Pclose()
	case *ExprCall:
		needsParen := false
		if _, ok := k.Fn.Kind.(*ExprFieldAccess); ok {
			needsParen = true
		} else {
			needsParen = s.precedence(k.Fn) < precUnambiguous
		}
		s.printExprCondParen(k.Fn, needsParen)
		s.printCallPost(k.Args)
	case *ExprMethodCall:
		s.printExprCondParen(k.Receiver, s.precedence(k.Receiver) < precUnambiguous)
		s.p.Word(".")
		s.printIdent(k.Segment.Ident)
		ga := k.Segment.GenericArgsOf()
		if len(ga.Args) != 0 || len(ga.Constraints) != 0 {
			s.printGenericArgs(ga, true)
		}
		s.printCallPost(k.Args)
	case *ExprUse:
		s.printExpr(k.Expr)
		s.p.Word(".use")
	case *ExprBinary:
		s.printExprBinary(k.Op.Node, k.Lhs, k.Rhs)
	case *ExprUnary:
		s.p.Word(k.Op.AsStr())
		s.printExprCondParen(k.Expr, s.precedence(k.Expr) < precPrefix)
	case *ExprAddrOf:
		s.p.Word("&")
		switch k.Kind {
		case BorrowRef:
			s.printMutability(k.Mutbl, false)
		case BorrowRaw:
			s.p.WordNbsp("raw")
			s.printMutability(k.Mutbl, true)
		case BorrowPin:
			s.p.WordNbsp("pin")
			s.printMutability(k.Mutbl, true)
		}
		s.printExprCondParen(k.Expr, s.precedence(k.Expr) < precPrefix)
	case *ExprLit:
		l := k.Lit
		s.printLiteral(&l)
	case *ExprCast:
		s.printExprCondParen(k.Expr, s.precedence(k.Expr) < precCast)
		s.p.Space()
		s.p.WordSpace("as")
		s.printType(k.Ty)
	case *ExprType:
		s.p.Word("type_ascribe!(")
		tib := s.p.Ibox(0)
		s.printExpr(k.Expr)
		s.p.Word(",")
		s.p.SpaceIfNotBOL()
		s.printType(k.Ty)
		s.p.End(tib)
		s.p.Word(")")
	case *ExprDropTemps:
		cb := s.p.Cbox(0)
		dib := s.p.Ibox(0)
		s.bopen(dib)
		temp := base.Ident{Name: "_t"}
		s.printLocal(false, k.Expr, nil, func() { s.printIdent(temp) })
		s.p.Word(";")
		s.p.SpaceIfNotBOL()
		s.printIdent(temp)
		s.bcloseMaybeOpen(e.Span, &cb)
	case *LetExpr:
		s.printLet(k.Pat, k.Ty, k.Init)
	case *ExprIf:
		s.printIf(k.Cond, k.Then, k.Else)
	case *ExprLoop:
		cb := s.p.Cbox(0)
		lib := s.p.Ibox(0)
		if k.Label != nil {
			s.printIdent(k.Label.Ident)
			s.p.WordSpace(":")
		}
		s.p.WordNbsp("loop")
		s.printBlock(k.Body, cb, lib)
	case *ExprMatch:
		cb := s.p.Cbox(0)
		mib := s.p.Ibox(0)
		s.p.WordNbsp("match")
		s.printExprAsCond(k.Scrutinee)
		s.p.Space()
		s.bopen(mib)
		for _, a := range k.Arms {
			s.printArm(a)
		}
		s.bclose(e.Span, cb)
	case *Closure:
		s.printConstness(k.Constness)
		switch k.CaptureClause {
		case CaptureByValue:
			s.p.WordSpace("move")
		case CaptureByUse:
			s.p.WordSpace("use")
		}
		s.printClosureParams(k.FnDecl, k.Body)
		s.p.Space()
		s.nestedBody(k.Body)
	case *ExprBlock:
		if k.Label != nil {
			s.printIdent(k.Label.Ident)
			s.p.WordSpace(":")
		}
		cb := s.p.Cbox(0)
		bib := s.p.Ibox(0)
		s.printBlock(k.Block, cb, bib)
	case *ExprAssign:
		s.printExprCondParen(k.Lhs, s.precedence(k.Lhs) <= precAssign)
		s.p.Space()
		s.p.WordSpace("=")
		s.printExprCondParen(k.Rhs, s.precedence(k.Rhs) < precAssign)
	case *ExprAssignOp:
		s.printExprCondParen(k.Lhs, s.precedence(k.Lhs) <= precAssign)
		s.p.Space()
		s.p.WordSpace(k.Op.Node.AsStr())
		s.printExprCondParen(k.Rhs, s.precedence(k.Rhs) < precAssign)
	case *ExprFieldAccess:
		s.printExprCondParen(k.Expr, s.precedence(k.Expr) < precUnambiguous)
		s.p.Word(".")
		s.printIdent(k.Field)
	case *ExprIndex:
		s.printExprCondParen(k.Base, s.precedence(k.Base) < precUnambiguous)
		s.p.Word("[")
		s.printExpr(k.Index)
		s.p.Word("]")
	case *ExprPath:
		s.printQPath(k.QPath, true)
	case *ExprBreak:
		s.p.Word("break")
		if k.Dest.Label != nil {
			s.p.Space()
			s.printIdent(k.Dest.Label.Ident)
		}
		if k.Value != nil {
			s.p.Space()
			s.printExprCondParen(k.Value, s.precedence(k.Value) < precJump)
		}
	case *ExprContinue:
		s.p.Word("continue")
		if k.Dest.Label != nil {
			s.p.Space()
			s.printIdent(k.Dest.Label.Ident)
		}
	case *ExprRet:
		s.p.Word("return")
		if k.Value != nil {
			s.p.Word(" ")
			s.printExprCondParen(k.Value, s.precedence(k.Value) < precJump)
		}
	case *ExprBecome:
		s.p.Word("become")
		s.p.Word(" ")
		s.printExprCondParen(k.Expr, s.precedence(k.Expr) < precJump)
	case *InlineAsm:
		s.p.Word(asmMacroName(k.AsmMacro) + "!")
		s.printInlineAsm(k)
	case *ExprOffsetOf:
		s.p.Word("offset_of!(")
		s.printType(k.Container)
		s.p.Word(",")
		s.p.Space()
		for i, f := range k.Fields {
			if i > 0 {
				s.p.Word(".")
			}
			s.printIdent(f)
		}
		s.p.Word(")")
	case *ExprUnsafeBinderCast:
		if k.Kind == UnsafeBinderWrap {
			s.p.Word("wrap_binder!(")
		} else {
			s.p.Word("unwrap_binder!(")
		}
		s.printExpr(k.Expr)
		if k.Ty != nil {
			s.p.Word(",")
			s.p.Space()
			s.printType(k.Ty)
		}
		s.p.Word(")")
	case *ExprYield:
		s.p.WordSpace("yield")
		s.printExprCondParen(k.Value, s.precedence(k.Value) < precJump)
	case *ExprErr:
		s.p.Popen()
		s.p.Word("/*ERROR*/")
		s.p.Pclose()
	default:
		base.Bugf("hir pretty: unknown expression kind %T", e.Kind)
	}
	if s.opts.ExprAnn != nil {
		s.opts.ExprAnn(s.p, s.body, e, true)
	}
	s.p.End(ib)
}

func (s *prettyState) printArm(a *Arm) {
	if len(s.attrs(a.HirId)) == 0 {
		s.p.Space()
	}
	cb := s.p.Cbox(prettyIndentUnit)
	ib := s.p.Ibox(0)
	s.printAttrs(s.attrs(a.HirId))
	s.printPat(a.Pat)
	s.p.Space()
	if a.Guard != nil {
		s.p.WordSpace("if")
		s.printExpr(a.Guard)
		s.p.Space()
	}
	s.p.WordSpace("=>")
	if b, ok := a.Body.Kind.(*ExprBlock); ok {
		if b.Label != nil {
			s.printIdent(b.Label.Ident)
			s.p.WordSpace(":")
		}
		s.printBlockUnclosed(b.Block, ib)
		if b.Block.Rules.Unsafe && b.Block.Rules.Source == UserProvided {
			s.p.Word(",")
		}
	} else {
		s.p.End(ib)
		s.printExpr(a.Body)
		s.p.Word(",")
	}
	s.p.End(cb)
}

func (s *prettyState) printClosureParams(decl *FnDecl, body BodyId) {
	s.p.Word("|")
	s.commasep(false, len(decl.Inputs), func(i int) {
		ib := s.p.Ibox(prettyIndentUnit)
		s.nestedBodyParamPat(body, i)
		if _, ok := decl.Inputs[i].Kind.(*TyInfer); !ok {
			s.p.Word(":")
			s.p.Space()
			s.printType(decl.Inputs[i])
		}
		s.p.End(ib)
	})
	s.p.Word("|")
	if t := decl.Output.Ty; t != nil {
		s.p.SpaceIfNotBOL()
		s.p.WordSpace("->")
		s.printType(t)
		s.p.MaybePrintComment(t.Span.Lo)
	}
}

// ---- patterns ----

func (s *prettyState) printPatExpr(e *PatExpr) {
	switch k := e.Kind.(type) {
	case *PatExprLit:
		if k.Negated {
			s.p.Word("-")
		}
		l := k.Lit
		s.printLiteral(&l)
	case *PatExprPath:
		s.printQPath(k.QPath, true)
	}
}

func (s *prettyState) printDotDotPats(elts []*Pat, ddpos DotDotPos, tuple bool) {
	if dd, ok := ddpos.Pos(); ok {
		s.commasep(false, dd, func(i int) { s.printPat(elts[i]) })
		if dd != 0 {
			s.p.WordSpace(",")
		}
		s.p.Word("..")
		if dd != len(elts) {
			s.p.Word(",")
			rest := elts[dd:]
			s.commasep(false, len(rest), func(i int) { s.printPat(rest[i]) })
		}
		return
	}
	s.commasep(false, len(elts), func(i int) { s.printPat(elts[i]) })
	if tuple && len(elts) == 1 {
		s.p.Word(",")
	}
}

func (s *prettyState) printPat(p *Pat) {
	s.p.MaybePrintComment(p.Span.Lo)
	switch k := p.Kind.(type) {
	case *PatMissing, *PatWild:
		s.p.Word("_")
	case *PatNever:
		s.p.Word("!")
	case *PatBinding:
		if k.Mode.Mut == Mut {
			s.p.WordNbsp("mut")
		}
		if br := k.Mode.ByRef; br.Yes {
			s.p.WordNbsp("ref")
			if br.Pinned == Pinned {
				s.p.WordNbsp("pin")
			}
			if br.Mutability == Mut {
				s.p.WordNbsp("mut")
			} else if br.Pinned == Pinned {
				s.p.WordNbsp("const")
			}
		}
		s.printIdent(k.Ident)
		if k.Sub != nil {
			s.p.Word("@")
			s.printPat(k.Sub)
		}
	case *PatTupleStruct:
		s.printQPath(k.QPath, true)
		s.p.Popen()
		s.printDotDotPats(k.Pats, k.DotDot, false)
		s.p.Pclose()
	case *PatStruct:
		s.printQPath(k.QPath, true)
		s.p.Nbsp()
		s.p.Word("{")
		empty := len(k.Fields) == 0 && !k.HasRest
		if !empty {
			s.p.Space()
		}
		s.commasepCmnt(true, len(k.Fields), func(i int) { s.printPatField(k.Fields[i]) },
			func(i int) base.Span { return k.Fields[i].Pat.Span })
		if k.HasRest {
			if len(k.Fields) != 0 {
				s.p.WordSpace(",")
			}
			s.p.Word("..")
		}
		if !empty {
			s.p.Space()
		}
		s.p.Word("}")
	case *PatOr:
		s.strsep("|", true, false, len(k.Pats), func(i int) { s.printPat(k.Pats[i]) })
	case *PatTuple:
		s.p.Popen()
		s.printDotDotPats(k.Pats, k.DotDot, true)
		s.p.Pclose()
	case *PatDeref:
		s.p.Word("deref!")
		s.p.Popen()
		s.printPat(k.Sub)
		s.p.Pclose()
	case *PatRef:
		_, isRange := k.Sub.Kind.(*PatRange)
		s.p.Word("&")
		if k.Pinned == Pinned {
			s.p.Word("pin ")
			if k.Mutbl == Not {
				s.p.Word("const ")
			}
		}
		if k.Mutbl == Mut {
			s.p.Word("mut ")
		}
		if isRange {
			s.p.Popen()
		}
		s.printPat(k.Sub)
		if isRange {
			s.p.Pclose()
		}
	case *PatExpr:
		s.printPatExpr(k)
	case *PatRange:
		if k.Lo != nil {
			s.printPatExpr(k.Lo)
		}
		if k.End == RangeIncluded {
			s.p.Word("...")
		} else {
			s.p.Word("..")
		}
		if k.Hi != nil {
			s.printPatExpr(k.Hi)
		}
	case *PatSlice:
		s.p.Word("[")
		s.commasep(false, len(k.Before), func(i int) { s.printPat(k.Before[i]) })
		if k.Slice != nil {
			if len(k.Before) != 0 {
				s.p.WordSpace(",")
			}
			if _, ok := k.Slice.Kind.(*PatWild); !ok {
				s.printPat(k.Slice)
			}
			s.p.Word("..")
			if len(k.After) != 0 {
				s.p.WordSpace(",")
			}
		}
		s.commasep(false, len(k.After), func(i int) { s.printPat(k.After[i]) })
		s.p.Word("]")
	case *PatGuard:
		s.printPat(k.Sub)
		s.p.Space()
		s.p.WordSpace("if")
		s.printExpr(k.Cond)
	case *PatErr:
		s.p.Popen()
		s.p.Word("/*ERROR*/")
		s.p.Pclose()
	default:
		base.Bugf("hir pretty: unknown pattern kind %T", p.Kind)
	}
}

func (s *prettyState) printPatField(f *PatField) {
	if len(s.attrs(f.HirId)) == 0 {
		s.p.Space()
	}
	cb := s.p.Cbox(prettyIndentUnit)
	s.printAttrs(s.attrs(f.HirId))
	if !f.IsShorthand {
		s.printIdent(f.Ident)
		s.p.WordNbsp(":")
	}
	s.printPat(f.Pat)
	s.p.End(cb)
}
