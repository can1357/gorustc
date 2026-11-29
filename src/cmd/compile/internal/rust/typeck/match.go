package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/ty"
)

// Match expressions: a port of rustc_hir_typeck/src/_match.rs (without
// diagnostics and unreachability warnings).

// checkExprMatch type-checks a match expression (rustc check_expr_match):
// the scrutinee, then every arm's pattern (so all bindings have types),
// then guards and bodies, coercing the bodies to a common type. The match
// diverges if the scrutinee or every arm does.
func (fcx *FnCtxt) checkExprMatch(expr, scrut *hir.Expr, arms []*hir.Arm, orig Expectation, src hir.MatchSource) *ty.Ty {
	acrb, hasAcrb := armsContainRefBindings(arms)
	scrutTy := fcx.demandScrutineeType(scrut, acrb, hasAcrb, len(arms) == 0)

	// A match without arms diverges.
	if len(arms) == 0 {
		fcx.diverges = fcx.diverges.or(divergesAlways(expr.Span))
		return ty.Types.Never
	}

	scrutDiverges := fcx.diverges
	fcx.diverges = Diverges{}

	// Check the patterns first so all bindings have types (#55810).
	for _, arm := range arms {
		fcx.gatherFromArm(arm)
		fcx.checkPatTop(arm.Pat, scrutTy, scrut.Span, scrut, nil)
	}

	// The result is the common supertype of the arms, starting from
	// bottom.
	allArmsDiverge := Diverges{Kind: DivergesWarnedAlways}
	expected := orig.tryStructurallyResolveAndAdjustForBranches(fcx)

	// Arms are not coerced to `()` so that a match statement's arms may
	// have any consistent type.
	var coerceFirst *ty.Ty
	if expected.Kind == ExpectHasType && expected.Ty != ty.Types.Unit {
		coerceFirst = expected.Ty
	} else {
		coerceFirst = fcx.infcx.NextTyVar(expr.Span)
	}
	coercion := newCoerceManyWithCapacity(coerceFirst, len(arms))
	if expected.Kind == ExpectHasType && expected.Ty != ty.Types.Unit {
		coercion.withRC(expected.coercionRegionClass())
	}

	priorArm := false
	for _, arm := range arms {
		fcx.diverges = Diverges{}
		if arm.Guard != nil {
			fcx.checkExprHasType(arm.Guard, ty.Types.Bool)
		}
		// diverges is not reset after the guard: a diverging guard makes
		// the arm diverge.
		armTy := fcx.checkExprWithExpectation(arm.Body, expected)
		allArmsDiverge = allArmsDiverge.and(fcx.diverges)

		armSpan := arm.Body.Span
		code := infer.CauseBlockTailExpression
		if priorArm {
			code = infer.CauseMatchExpressionArm
		}
		coercion.coerce(fcx, fcx.cause(armSpan, code), arm.Body, armTy)
		if !armTy.IsNever() {
			priorArm = true
		}
	}

	// Point at the whole match when every arm of a source-level match
	// diverges.
	if allArmsDiverge.Kind == DivergesAlways && src.Kind == hir.MatchNormal {
		allArmsDiverge = divergesAlways(expr.Span)
	}
	// The match diverges only if the scrutinee or all arms diverge.
	fcx.diverges = scrutDiverges.or(allArmsDiverge)
	return coercion.complete(fcx)
}

// demandScrutineeType checks the scrutinee of a match (rustc
// demand_scrutinee_type): with explicit `ref`/`ref mut` bindings its
// precise type (as a mutable place for `ref mut`) is used, without arms
// its own type, otherwise any supertype of it.
func (fcx *FnCtxt) demandScrutineeType(scrut *hir.Expr, refMutbl hir.Mutability, hasRefBindings, noArms bool) *ty.Ty {
	if hasRefBindings {
		return fcx.checkExprWithNeeds(scrut, needsMaybeMutPlace(refMutbl))
	}
	if noArms {
		return fcx.checkExpr(scrut)
	}
	scrutTy := fcx.infcx.NextTyVar(scrut.Span)
	fcx.checkExprHasType(scrut, scrutTy)
	return scrutTy
}

// armsContainRefBindings returns the strongest mutability of the explicit
// `ref`/`ref mut` bindings in the arms' patterns, if any (rustc
// arms_contain_ref_bindings).
func armsContainRefBindings(arms []*hir.Arm) (hir.Mutability, bool) {
	result, found := hir.Not, false
	for _, a := range arms {
		if m, ok := a.Pat.ContainsExplicitRefBinding(); ok {
			if !found || m > result {
				result = m
			}
			found = true
		}
	}
	return result, found
}

// ifFallbackCoercion coerces the missing else of an if (or the fallback
// arm of a desugared if) to `()` (rustc if_fallback_coercion).
func (fcx *FnCtxt) ifFallbackCoercion(ifSpan base.Span, cond, then *hir.Expr, coercion *CoerceMany) {
	coercion.coerceForcedUnit(fcx, fcx.misc(ifSpan))
}
