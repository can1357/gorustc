package traits

import (
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/ty"
)

// Thin wrappers over the relating and resolution API of package infer, in
// the shapes the solver uses.

func eqTys(infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, define infer.DefineOpaqueTypes, a, b *ty.Ty) (PredicateObligations, bool) {
	obls, err := infcx.At(cause, env).Eq(define, a, b)
	return obls, err == nil
}

func eqConsts(infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, define infer.DefineOpaqueTypes, a, b *ty.Const) (PredicateObligations, bool) {
	obls, err := infcx.At(cause, env).EqConst(define, a, b)
	return obls, err == nil
}

func eqTerms(infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, define infer.DefineOpaqueTypes, a, b ty.Term) (PredicateObligations, bool) {
	obls, err := infcx.At(cause, env).EqTerm(define, a, b)
	return obls, err == nil
}

func eqTraitRefs(infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, define infer.DefineOpaqueTypes, a, b ty.TraitRef) (PredicateObligations, bool) {
	obls, err := infcx.At(cause, env).EqTraitRefs(define, a, b)
	return obls, err == nil
}

func eqAliasTerms(infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, define infer.DefineOpaqueTypes, a, b ty.AliasTerm) (PredicateObligations, bool) {
	obls, err := infcx.At(cause, env).EqAliasTerms(define, a, b)
	return obls, err == nil
}

func eqExTraitRefs(infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, define infer.DefineOpaqueTypes, a, b ty.ExistentialTraitRef) (PredicateObligations, bool) {
	obls, err := infcx.At(cause, env).EqExistentialTraitRefs(define, a, b)
	return obls, err == nil
}

func eqExProjections(infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, define infer.DefineOpaqueTypes, a, b ty.ExistentialProjection) (PredicateObligations, bool) {
	obls, err := infcx.At(cause, env).EqExistentialProjections(define, a, b)
	return obls, err == nil
}

// supTys relates expected :> actual (rustc sup_raw).
func supTys(infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, define infer.DefineOpaqueTypes, expected, actual *ty.Ty) (PredicateObligations, bool) {
	obls, err := infcx.SupRaw(cause, env, define, expected, actual)
	return obls, err == nil
}

// resolve replaces resolved inference variables in v by their values
// (rustc deeply_resolve_ignoring_regions / resolve_vars_if_possible).
func resolve[T ty.Foldable[T]](infcx *infer.InferCtxt, v T) T {
	return infer.ResolveVarsIfPossible(infcx, v)
}
