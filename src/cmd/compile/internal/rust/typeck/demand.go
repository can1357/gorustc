package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/ty"
)

// Type demands: the non-diagnostic part of rustc_hir_typeck/src/demand.rs.
// A failed demand means the program is invalid.

// demandSuptype requires actual to be a subtype of expected (equality, as
// regions are erased).
func (fcx *FnCtxt) demandSuptype(sp base.Span, expected, actual *ty.Ty) {
	obls, err := fcx.at(fcx.misc(sp)).Sup(infer.DefineOpaqueTypes(true), expected, actual)
	if err != nil {
		base.Bugf("typeck: mismatched types at %v: expected %v, found %v: %v", sp, fcx.resolveVarsIfPossible(expected), fcx.resolveVarsIfPossible(actual), err)
	}
	fcx.registerPredicates(obls)
}

// demandEqtype requires actual to equal expected.
func (fcx *FnCtxt) demandEqtype(sp base.Span, expected, actual *ty.Ty) {
	obls, err := fcx.at(fcx.misc(sp)).Eq(infer.DefineOpaqueTypes(true), expected, actual)
	if err != nil {
		base.Bugf("typeck: mismatched types at %v: expected %v, found %v: %v", sp, fcx.resolveVarsIfPossible(expected), fcx.resolveVarsIfPossible(actual), err)
	}
	fcx.registerPredicates(obls)
}

// demandCoerce coerces expr of type checkedTy to expected and returns the
// coerced type (rustc demand_coerce).
func (fcx *FnCtxt) demandCoerce(expr *hir.Expr, checkedTy, expected *ty.Ty, expectedTyExpr *hir.Expr, allowTwoPhase bool) *ty.Ty {
	// Selecting pending obligations first can structure the target
	// (`m[id]`: `HashMap<K, V>: Index<?I>` makes ?I `&K`).
	expected = fcx.deeplyResolveIgnoringRegionsWithObligations(expected)
	t, err := fcx.coerce(expr, checkedTy, expected, allowTwoPhase, fcx.cause(expr.Span, infer.CauseExprAssignable))
	if err != nil {
		base.Bugf("typeck: mismatched types at %v: expected %v, found %v: %v", expr.Span, fcx.resolveVarsIfPossible(expected), fcx.resolveVarsIfPossible(checkedTy), err)
	}
	return t
}
