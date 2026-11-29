package infer

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// LatticeOpKind selects least upper bound or greatest lower bound.
type LatticeOpKind uint8

const (
	Lub LatticeOpKind = iota
	Glb
)

func (k LatticeOpKind) invert() LatticeOpKind { return 1 - k }

// LatticeOp computes the LUB or GLB of two types (rustc LatticeOp). Without
// regions and with invariant ADT arguments, a lattice operation equates the
// two sides except where a type variable is involved: there a fresh
// variable bounded by both sides is returned, producing subtype
// obligations.
type LatticeOp struct {
	infcx       *InferCtxt
	cause       ObligationCause
	paramEnv    ty.ParamEnv
	kind        LatticeOpKind
	obligations PredicateObligations
}

// NewLatticeOp returns a lattice operation.
func NewLatticeOp(infcx *InferCtxt, cause ObligationCause, env ty.ParamEnv, kind LatticeOpKind) *LatticeOp {
	return &LatticeOp{infcx: infcx, cause: cause, paramEnv: env, kind: kind}
}

// Obligations returns the obligations registered so far.
func (r *LatticeOp) Obligations() PredicateObligations { return r.obligations }

// Span implements [PredicateEmittingRelation].
func (r *LatticeOp) Span() base.Span { return r.cause.Span }

// ParamEnv implements [PredicateEmittingRelation].
func (r *LatticeOp) ParamEnv() ty.ParamEnv { return r.paramEnv }

// RegisterPredicates implements [PredicateEmittingRelation].
func (r *LatticeOp) RegisterPredicates(preds ...*ty.Predicate) {
	for _, p := range preds {
		r.obligations = append(r.obligations, NewObligation(r.cause, r.paramEnv, p))
	}
}

// RegisterGoals implements [PredicateEmittingRelation].
func (r *LatticeOp) RegisterGoals(goals []Goal) {
	for _, g := range goals {
		r.obligations = append(r.obligations, NewObligation(r.cause, g.ParamEnv, g.Predicate))
	}
}

// RelateTyArgs implements [TypeRelation].
func (r *LatticeOp) RelateTyArgs(aTy, _ *ty.Ty, _ base.DefId, aArgs, bArgs ty.GenericArgs) (*ty.Ty, error) {
	return combineTyArgs(r, aTy, aArgs, bArgs)
}

// RelateWithVariance implements [TypeRelation].
func (r *LatticeOp) RelateWithVariance(v Variance, a, b ty.GenericArg) (ty.GenericArg, error) {
	switch v {
	case Invariant:
		rel := r.infcx.getRelating(r.cause, r.paramEnv, DefineOpaqueTypesYes, Invariant)
		_, err := RelateArg(rel, a, b)
		obls := r.infcx.putRelating(rel)
		if err != nil {
			return ty.GenericArg{}, err
		}
		r.obligations = append(r.obligations, obls...)
		return a, nil
	case Covariant:
		return RelateArg(r, a, b)
	case Bivariant:
		return a, nil
	}
	r.kind = r.kind.invert()
	res, err := RelateArg(r, a, b)
	r.kind = r.kind.invert()
	return res, err
}

// Tys implements [TypeRelation] (rustc LatticeOp::tys).
func (r *LatticeOp) Tys(a, b *ty.Ty) (*ty.Ty, error) {
	if a == b {
		return a, nil
	}
	infcx := r.infcx
	a = infcx.ShallowResolve(a)
	b = infcx.ShallowResolve(b)
	switch {
	case a.Kind() == ty.Infer && a.InferTy().Kind == ty.TyVar:
		v := infcx.NextTyVar(r.cause.Span)
		if err := r.relateBound(v, b, a); err != nil {
			return nil, err
		}
		return v, nil
	case b.Kind() == ty.Infer && b.InferTy().Kind == ty.TyVar:
		v := infcx.NextTyVar(r.cause.Span)
		if err := r.relateBound(v, a, b); err != nil {
			return nil, err
		}
		return v, nil
	case isOpaque(a) && isOpaque(b) && a.DefId() == b.DefId():
		return SuperCombineTys(infcx, r, a, b)
	case isOpaque(a) || isOpaque(b):
		goals, err := infcx.HandleOpaqueType(a, b, r.cause.Span, r.paramEnv)
		if err != nil {
			return nil, err
		}
		r.RegisterGoals(goals)
		return a, nil
	}
	return SuperCombineTys(infcx, r, a, b)
}

// Consts implements [TypeRelation].
func (r *LatticeOp) Consts(a, b *ty.Const) (*ty.Const, error) {
	return SuperCombineConsts(r.infcx, r, a, b)
}

// relateBound makes v the LUB (a <: v, b <: v) or GLB (v <: a, v <: b).
func (r *LatticeOp) relateBound(v, a, b *ty.Ty) error {
	sub := func(x, y *ty.Ty) error {
		obls, err := r.infcx.SubRaw(r.cause, r.paramEnv, DefineOpaqueTypesYes, x, y)
		r.obligations = append(r.obligations, obls...)
		return err
	}
	if r.kind == Glb {
		if err := sub(v, a); err != nil {
			return err
		}
		return sub(v, b)
	}
	if err := sub(a, v); err != nil {
		return err
	}
	return sub(b, v)
}
