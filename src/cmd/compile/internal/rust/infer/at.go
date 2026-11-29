package infer

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// At bundles an inference context with the cause and param env of the
// relations made through it (rustc At). The first argument of each
// relation is the "expected" value.
type At struct {
	Infcx    *InferCtxt
	Cause    ObligationCause
	ParamEnv ty.ParamEnv
}

// At returns an [At] for cause and env (rustc infcx.at).
func (infcx *InferCtxt) At(cause ObligationCause, env ty.ParamEnv) At {
	if infcx.dead != nil {
		infcx.dead.check()
	}
	return At{Infcx: infcx, Cause: cause, ParamEnv: env}
}

func (at At) relating(define DefineOpaqueTypes, v Variance) *TypeRelating {
	return at.Infcx.getRelating(at.Cause, at.ParamEnv, define, v)
}

// getRelating returns a TypeRelating from the context's free list (or a new
// one); putRelating returns it after the caller took its obligations.
func (infcx *InferCtxt) getRelating(cause ObligationCause, env ty.ParamEnv, define DefineOpaqueTypes, v Variance) *TypeRelating {
	if infcx.dead != nil {
		infcx.dead.check()
	}
	n := len(infcx.relFree)
	if n == 0 {
		return NewTypeRelating(infcx, cause, env, define, v)
	}
	r := infcx.relFree[n-1]
	infcx.relFree = infcx.relFree[:n-1]
	cache := r.cache
	if len(cache) > maxPooledMap {
		cache = nil
	} else {
		clear(cache)
	}
	*r = TypeRelating{infcx: infcx, cause: cause, paramEnv: env, define: define, ambient: v, cache: cache}
	return r
}

func (infcx *InferCtxt) putRelating(r *TypeRelating) PredicateObligations {
	obls := r.obligations
	r.obligations = nil
	r.cause = ObligationCause{}
	infcx.relFree = append(infcx.relFree, r)
	return obls
}

// Eq makes expected == actual (rustc At::eq).
func (at At) Eq(define DefineOpaqueTypes, expected, actual *ty.Ty) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	r := at.relating(define, Invariant)
	_, err := r.Tys(expected, actual)
	obls := at.Infcx.putRelating(r)
	if err != nil {
		return nil, err
	}
	return obls, nil
}

// Sub makes expected <: actual (rustc sub_raw).
func (at At) Sub(define DefineOpaqueTypes, expected, actual *ty.Ty) (PredicateObligations, error) {
	return at.Infcx.SubRaw(at.Cause, at.ParamEnv, define, expected, actual)
}

// Sup makes actual <: expected (rustc sup_raw).
func (at At) Sup(define DefineOpaqueTypes, expected, actual *ty.Ty) (PredicateObligations, error) {
	return at.Infcx.SupRaw(at.Cause, at.ParamEnv, define, expected, actual)
}

// Relate relates expected and actual with variance (rustc At::relate).
func (at At) Relate(define DefineOpaqueTypes, expected *ty.Ty, v Variance, actual *ty.Ty) (PredicateObligations, error) {
	switch v {
	case Covariant:
		return at.Sub(define, expected, actual)
	case Invariant:
		return at.Eq(define, expected, actual)
	case Contravariant:
		return at.Sup(define, expected, actual)
	}
	base.Bugf("infer: Bivariant given to Relate")
	return nil, nil
}

// Lub computes the least upper bound of two types (rustc At::lub). Without
// regions this equates them unless type variables are involved.
func (at At) Lub(expected, actual *ty.Ty) (InferOk[*ty.Ty], error) {
	op := NewLatticeOp(at.Infcx, at.Cause, at.ParamEnv, Lub)
	t, err := op.Tys(expected, actual)
	if err != nil {
		return InferOk[*ty.Ty]{}, err
	}
	return InferOk[*ty.Ty]{Value: t, Obligations: op.obligations}, nil
}

// LubFnSigs computes the least upper bound of two signatures (used by
// coercion of fn items and closures to a common fn pointer).
func (at At) LubFnSigs(expected, actual *ty.FnSig) (InferOk[*ty.FnSig], error) {
	op := NewLatticeOp(at.Infcx, at.Cause, at.ParamEnv, Lub)
	s, err := RelateFnSig(op, expected, actual)
	if err != nil {
		return InferOk[*ty.FnSig]{}, err
	}
	return InferOk[*ty.FnSig]{Value: s, Obligations: op.obligations}, nil
}

// eqWith runs an invariant relation over arbitrary values.
func (at At) eqWith(define DefineOpaqueTypes, f func(r *TypeRelating) error) (PredicateObligations, error) {
	r := at.relating(define, Invariant)
	err := f(r)
	obls := at.Infcx.putRelating(r)
	if err != nil {
		return nil, err
	}
	return obls, nil
}

// EqConst makes two consts equal.
func (at At) EqConst(define DefineOpaqueTypes, expected, actual *ty.Const) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	return at.eqWith(define, func(r *TypeRelating) error { _, err := r.Consts(expected, actual); return err })
}

// EqTerm makes two terms equal.
func (at At) EqTerm(define DefineOpaqueTypes, expected, actual ty.Term) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	return at.eqWith(define, func(r *TypeRelating) error { _, err := RelateTerm(r, expected, actual); return err })
}

// EqArg makes two generic arguments of the same kind equal.
func (at At) EqArg(define DefineOpaqueTypes, expected, actual ty.GenericArg) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	return at.eqWith(define, func(r *TypeRelating) error { _, err := RelateArg(r, expected, actual); return err })
}

// EqArgs makes two argument lists equal.
func (at At) EqArgs(define DefineOpaqueTypes, expected, actual ty.GenericArgs) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	return at.eqWith(define, func(r *TypeRelating) error { _, err := RelateArgs(r, expected, actual); return err })
}

// EqTraitRefs makes two trait refs equal.
func (at At) EqTraitRefs(define DefineOpaqueTypes, expected, actual ty.TraitRef) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	return at.eqWith(define, func(r *TypeRelating) error { _, err := RelateTraitRef(r, expected, actual); return err })
}

// EqAliasTerms makes two alias terms equal.
func (at At) EqAliasTerms(define DefineOpaqueTypes, expected, actual ty.AliasTerm) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	return at.eqWith(define, func(r *TypeRelating) error { _, err := RelateAliasTerm(r, expected, actual); return err })
}

// EqAliasTys makes two alias types equal.
func (at At) EqAliasTys(define DefineOpaqueTypes, expected, actual ty.AliasTy) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	return at.eqWith(define, func(r *TypeRelating) error { _, err := RelateAliasTy(r, expected, actual); return err })
}

// EqFnSigs makes two signatures equal.
func (at At) EqFnSigs(define DefineOpaqueTypes, expected, actual *ty.FnSig) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	return at.eqWith(define, func(r *TypeRelating) error { _, err := RelateFnSig(r, expected, actual); return err })
}

// EqExistentialTraitRefs makes two existential trait refs equal.
func (at At) EqExistentialTraitRefs(define DefineOpaqueTypes, expected, actual ty.ExistentialTraitRef) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	return at.eqWith(define, func(r *TypeRelating) error {
		_, err := RelateExistentialTraitRef(r, expected, actual)
		return err
	})
}

// EqExistentialProjections makes two existential projections equal.
func (at At) EqExistentialProjections(define DefineOpaqueTypes, expected, actual ty.ExistentialProjection) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	return at.eqWith(define, func(r *TypeRelating) error {
		_, err := RelateExistentialProjection(r, expected, actual)
		return err
	})
}

// SubTraitRefs makes expected <: actual for trait refs (equality: trait
// ref arguments are invariant).
func (at At) SubTraitRefs(define DefineOpaqueTypes, expected, actual ty.TraitRef) (PredicateObligations, error) {
	r := at.relating(define, Covariant)
	if _, err := RelateTraitRef(r, expected, actual); err != nil {
		return nil, err
	}
	return r.obligations, nil
}

// SupTraitRefs makes actual <: expected for trait refs.
func (at At) SupTraitRefs(define DefineOpaqueTypes, expected, actual ty.TraitRef) (PredicateObligations, error) {
	r := at.relating(define, Contravariant)
	if _, err := RelateTraitRef(r, expected, actual); err != nil {
		return nil, err
	}
	return r.obligations, nil
}

// SupFnSigs makes actual <: expected for signatures.
func (at At) SupFnSigs(define DefineOpaqueTypes, expected, actual *ty.FnSig) (PredicateObligations, error) {
	r := at.relating(define, Contravariant)
	if _, err := RelateFnSig(r, expected, actual); err != nil {
		return nil, err
	}
	return r.obligations, nil
}

// SubRaw makes expected <: actual (rustc sub_raw).
func (infcx *InferCtxt) SubRaw(cause ObligationCause, env ty.ParamEnv, define DefineOpaqueTypes, expected, actual *ty.Ty) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	r := infcx.getRelating(cause, env, define, Covariant)
	_, err := r.Tys(expected, actual)
	obls := infcx.putRelating(r)
	if err != nil {
		return nil, err
	}
	return obls, nil
}

// SupRaw makes actual <: expected (rustc sup_raw).
func (infcx *InferCtxt) SupRaw(cause ObligationCause, env ty.ParamEnv, define DefineOpaqueTypes, expected, actual *ty.Ty) (PredicateObligations, error) {
	if expected == actual {
		return nil, nil
	}
	r := infcx.getRelating(cause, env, define, Contravariant)
	_, err := r.Tys(expected, actual)
	obls := infcx.putRelating(r)
	if err != nil {
		return nil, err
	}
	return obls, nil
}

// EqRaw makes expected == actual (rustc eq_raw).
func (infcx *InferCtxt) EqRaw(cause ObligationCause, env ty.ParamEnv, define DefineOpaqueTypes, expected, actual *ty.Ty) (PredicateObligations, error) {
	return infcx.At(cause, env).Eq(define, expected, actual)
}
