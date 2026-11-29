package lower

import (
	"strconv"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_ast_lowering/src/contract.rs: function contracts
// (`#[core::contracts::requires]` / `ensures`).

// contractEnsures is the `__ensures_checker` local of a fn body with a
// postcondition.
type contractEnsures struct {
	span  base.Span
	ident base.Ident
	hirId hir.HirId
}

// contractChecks is rustc's Session::contract_checks.
func (lc *loweringContext) contractChecks() bool {
	return lc.tcx.Sess().Graph.Crate(lc.owner.Krate).ContractChecks
}

// lowerContract wraps a fn body with its contract:
//
//	{ let __ensures_checker = if checks { <decls>; <requires>; Some(<ensures>) } else { None };
//	  <body with every return value passed to the checker> }
func (lc *loweringContext) lowerContract(body func() *hir.Expr, c *syntax.FnContract) *hir.Expr {
	decls := lc.lowerContractDecls(c)
	switch {
	case c.Requires != nil && c.Ensures != nil:
		precond := lc.lowerPrecond(c.Requires)
		checker := lc.lowerPostcondChecker(c.Ensures)
		check := lc.lowerContractCheckWithPostcond(decls, precond, checker)
		return lc.exprBlock(lc.wrapBodyWithContractCheck(body, check, checker.Span))
	case c.Ensures != nil:
		checker := lc.lowerPostcondChecker(c.Ensures)
		check := lc.lowerContractCheckWithPostcond(decls, nil, checker)
		return lc.exprBlock(lc.wrapBodyWithContractCheck(body, check, checker.Span))
	case c.Requires != nil:
		precond := lc.lowerPrecond(c.Requires)
		check := lc.lowerContractCheckJustPrecond(decls, precond)
		b := body()
		return lc.exprBlock(lc.blockAll(b.Span, []*hir.Stmt{check}, b))
	}
	return body()
}

func (lc *loweringContext) lowerContractDecls(c *syntax.FnContract) []*hir.Stmt {
	decls, tail := lc.lowerStmts(c.Declarations)
	if tail != nil {
		decls = append(decls, lc.stmtExpr(tail.Span, tail))
	}
	return decls
}

func (lc *loweringContext) lowerPrecond(req *syntax.Expr) *hir.Stmt {
	lowered := lc.lowerExpr(req)
	sp := lc.markSpanWithReason(base.DesugaringContract, lowered.Span)
	precond := lc.exprCallLangItemFn(sp, middle.LangItemContractCheckRequires, []*hir.Expr{lowered})
	return lc.stmtExpr(req.Span, precond)
}

func (lc *loweringContext) lowerPostcondChecker(ens *syntax.Expr) *hir.Expr {
	sp := lc.markSpanWithReason(base.DesugaringContract, ens.Span)
	lowered := lc.lowerExpr(ens)
	return lc.exprCallLangItemFn(sp, middle.LangItemContractBuildCheckEnsures, []*hir.Expr{lowered})
}

func (lc *loweringContext) exprBool(sp base.Span, v bool) *hir.Expr {
	return lc.expr(sp, alloc(lc.a.NewExprLit(), hir.ExprLit{Lit: hir.Lit{Kind: hir.LitBool, Bool: v, Span: sp}}))
}

// exprEnumVariantLangItem builds `Variant { 0: f0, .. }` for a lang-item
// variant (rustc's expr_enum_variant_lang_item).
func (lc *loweringContext) exprEnumVariantLangItem(sp base.Span, item middle.LangItem, fields []*hir.Expr) *hir.Expr {
	qpath := lc.makeLangItemQPath(item, sp, nil)
	efs := lc.a.SlicePExprField(len(fields))
	for i, f := range fields {
		efs[i] = alloc(lc.a.NewExprField(), hir.ExprField{HirId: lc.nextId(), Ident: base.Ident{Name: strconv.Itoa(i)}, Expr: f, Span: f.Span})
	}
	return lc.expr(sp, alloc(lc.a.NewExprStruct(), hir.ExprStruct{QPath: qpath, Fields: efs}))
}

func (lc *loweringContext) lowerContractCheckJustPrecond(decls []*hir.Stmt, precond *hir.Stmt) *hir.Stmt {
	stmts := append(decls, precond)
	then := lc.exprBlock(lc.blockAll(precond.Span, stmts, nil))
	check := lc.expr(precond.Span, alloc(lc.a.NewExprIf(), hir.ExprIf{Cond: lc.exprBool(precond.Span, lc.contractChecks()), Then: then}))
	return lc.stmtExpr(precond.Span, check)
}

func (lc *loweringContext) lowerContractCheckWithPostcond(decls []*hir.Stmt, precond *hir.Stmt, checker *hir.Expr) *hir.Expr {
	stmts := decls
	sp := checker.Span
	if precond != nil {
		stmts = append(stmts, precond)
		sp = precond.Span
	}
	some := lc.exprEnumVariantLangItem(checker.Span, middle.LangItemOptionSome, []*hir.Expr{checker})
	then := lc.exprBlock(lc.blockAll(sp, stmts, some))
	none := lc.exprEnumVariantLangItem(checker.Span, middle.LangItemOptionNone, nil)
	els := lc.exprBlock(lc.blockExpr(none))
	return lc.expr(sp, alloc(lc.a.NewExprIf(), hir.ExprIf{Cond: lc.exprBool(sp, lc.contractChecks()), Then: then, Else: els}))
}

// wrapBodyWithContractCheck binds the postcondition checker and lowers the
// body with every `return` (and the tail value) passed through it.
func (lc *loweringContext) wrapBodyWithContractCheck(body func() *hir.Expr, check *hir.Expr, postcondSpan base.Span) *hir.Block {
	ident := base.Ident{Name: "__ensures_checker", Span: postcondSpan}
	pat, checkId := lc.patIdentBindingMode(postcondSpan, ident, hir.BindingNone)
	decl := lc.stmtLetPat(nil, postcondSpan, check, pat, hir.LocalContract)
	lc.contractEnsures = &contractEnsures{span: postcondSpan, ident: ident, hirId: checkId}
	b := body()
	b = lc.injectEnsuresCheck(b, postcondSpan, ident, checkId)
	return lc.blockAll(b.Span, []*hir.Stmt{decl}, b)
}

// checkedReturn builds `return e`, passing e through the postcondition
// checker inside a fn with an `ensures` contract.
func (lc *loweringContext) checkedReturn(e *hir.Expr) hir.ExprKind {
	if c := lc.contractEnsures; c != nil {
		if e == nil {
			e = lc.exprUnit(c.span)
		}
		e = lc.injectEnsuresCheck(e, c.span, c.ident, c.hirId)
	}
	return alloc(lc.a.NewExprRet(), hir.ExprRet{Value: e})
}

// injectEnsuresCheck builds
// `{ let __ret = e; if checks { contract_check_ensures(checker, __ret) } else { __ret } }`.
func (lc *loweringContext) injectEnsuresCheck(e *hir.Expr, sp base.Span, condIdent base.Ident, condHirId hir.HirId) *hir.Expr {
	retIdent := base.Ident{Name: "__ret", Span: sp}
	retPat, retHirId := lc.patIdentBindingMode(sp, retIdent, hir.BindingNone)
	retStmt := lc.stmtLetPat(nil, sp, e, retPat, hir.LocalContract)
	ret := lc.exprIdent(sp, retIdent, retHirId)
	condFn := lc.exprIdent(sp, condIdent, condHirId)
	call := lc.exprCallLangItemFn(sp, middle.LangItemContractCheckEnsures, []*hir.Expr{condFn, ret})
	callBlock := lc.exprBlock(lc.blockExpr(call))
	ret2 := lc.exprIdent(sp, retIdent, retHirId)
	retBlock := lc.exprBlock(lc.blockExpr(ret2))
	check := lc.expr(sp, alloc(lc.a.NewExprIf(), hir.ExprIf{Cond: lc.exprBool(sp, lc.contractChecks()), Then: callBlock, Else: retBlock}))
	return lc.exprBlock(lc.blockAll(sp, []*hir.Stmt{retStmt}, check))
}
