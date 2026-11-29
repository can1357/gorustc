package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/ty"
)

// Type inference fallback: a port of rustc_hir_typeck/src/fallback.rs (old
// solver) and the old-solver part of from_float_for_f32_root_vids
// (fn_ctxt/inspect_obligations.rs).
//
// At this rustc commit diverging fallback no longer depends on the edition
// or on crate attributes: every unresolved type variable whose root is
// diverging falls back to `!`. The coercion graph rustc still builds is
// only used by the NEVER_TYPE_FALLBACK_FLOWING_INTO_UNSAFE lint and is not
// ported; diverging_fallback_has_occurred only feeds diagnostics and is
// dropped.

// typeInferenceFallback applies integer/float defaulting and diverging
// (never type) fallback (rustc type_inference_fallback).
func (fcx *FnCtxt) typeInferenceFallback() {
	// All type checking constraints were added, try to fallback unsolved
	// variables.
	fcx.selectObligationsWherePossible()
	if fcx.fallbackTypes() {
		// Previously stalled goals may make progress again.
		fcx.selectObligationsWherePossible()
	}
}

// fallbackTypes applies fallback to every unresolved root variable: ints
// become i32, floats f64 (or f32 under an `f32: From<{float}>` obligation),
// diverging type variables `!`. It reports whether any fallback happened
// (rustc fallback_types; programs reaching here are error-free, so the
// tainted-by-errors path is dropped).
func (fcx *FnCtxt) fallbackTypes() bool {
	unresolvedTy, unresolvedInt, unresolvedFloat := fcx.infcx.UnresolvedRootVariables()
	if len(unresolvedTy) == 0 && len(unresolvedInt) == 0 && len(unresolvedFloat) == 0 {
		return false
	}

	diverging := fcx.calculateDivergingFallback()
	fallbackToF32 := fcx.calculateFallbackToF32(unresolvedFloat)

	fallbackOccurred := len(unresolvedInt) != 0 || len(unresolvedFloat) != 0

	for _, vid := range unresolvedTy {
		if !diverging[vid] {
			continue
		}
		span := fcx.infcx.TypeVarOrigin(vid).Span
		fcx.demandEqtype(span, ty.NewTyVar(uint32(vid)), ty.Types.Never)
		fallbackOccurred = true
	}

	for _, vid := range unresolvedInt {
		fcx.demandEqtype(base.Span{}, ty.NewIntVar(uint32(vid)), ty.Types.I32)
	}

	for _, vid := range unresolvedFloat {
		fallback := ty.Types.F64
		if fallbackToF32[vid] {
			fallback = ty.Types.F32
		}
		fcx.demandEqtype(fcx.infcx.FloatVarSpan(vid), ty.NewFloatVar(uint32(vid)), fallback)
	}

	return fallbackOccurred
}

// calculateFallbackToF32 returns the unresolved float variables that fall
// back to f32 because of a pending `f32: From<{float}>` obligation (rustc
// calculate_fallback_to_f32, minus the FCW lint).
func (fcx *FnCtxt) calculateFallbackToF32(unresolved []infer.FloatVid) map[infer.FloatVid]bool {
	if len(unresolved) == 0 {
		return nil
	}
	roots := fcx.fromFloatForF32RootVids()
	if len(roots) == 0 {
		return nil
	}
	out := make(map[infer.FloatVid]bool)
	for _, vid := range unresolved {
		if roots[vid] {
			out[vid] = true
		}
	}
	return out
}

// calculateDivergingFallback returns the root vids of the diverging type
// variables that are still unresolved: the targets of `!` fallback (rustc
// calculate_diverging_fallback).
func (fcx *FnCtxt) calculateDivergingFallback() map[infer.TyVid]bool {
	var out map[infer.TyVid]bool
	for _, vid := range fcx.divergingTypeVars {
		if _, root, known := fcx.infcx.ShallowResolveTyVarOrGetRoot(vid); !known {
			if out == nil {
				out = make(map[infer.TyVid]bool)
			}
			out[root] = true
		}
	}
	return out
}

// rootFloatVid returns the root of t if it is an unresolved float variable
// (rustc root_float_vid).
func (fcx *FnCtxt) rootFloatVid(t *ty.Ty) (infer.FloatVid, bool) {
	t = fcx.infcx.ShallowResolve(t)
	if t.Kind() != ty.Infer || t.InferTy().Kind != ty.FloatVar {
		return 0, false
	}
	return fcx.infcx.RootFloatVar(infer.FloatVid(t.InferTy().Index)), true
}

// fromFloatForF32RootVids returns the root float variables `{float}` of
// pending obligations `f32: From<{float}>` (rustc
// from_float_for_f32_root_vids, old solver).
func (fcx *FnCtxt) fromFloatForF32RootVids() map[infer.FloatVid]bool {
	fromTrait, ok := fcx.tcx.LangItems().FromTrait()
	if !ok {
		return nil
	}
	var out map[infer.FloatVid]bool
	for _, o := range fcx.fulfill.PendingObligations() {
		tp, ok := o.Predicate.AsTrait()
		if !ok || tp.Polarity != ty.Positive || tp.Def() != fromTrait {
			continue
		}
		self := fcx.infcx.ShallowResolve(tp.SelfTy())
		if self.Kind() != ty.Float || self.FloatTy() != ty.F32 {
			continue
		}
		if vid, ok := fcx.rootFloatVid(tp.TraitRef.Args.TypeAt(1)); ok {
			if out == nil {
				out = make(map[infer.FloatVid]bool)
			}
			out[vid] = true
		}
	}
	return out
}
