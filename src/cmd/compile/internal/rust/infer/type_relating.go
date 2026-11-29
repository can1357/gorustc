package infer

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// DefineOpaqueTypes says whether relating may register hidden types of
// definable opaque types (rustc DefineOpaqueTypes).
type DefineOpaqueTypes bool

const (
	DefineOpaqueTypesNo  DefineOpaqueTypes = false
	DefineOpaqueTypesYes DefineOpaqueTypes = true
)

// relCacheKey is an entry of TypeRelating's cache.
type relCacheKey struct {
	v    Variance
	a, b *ty.Ty
}

// relCacheCutoff is the number of insertions before the cache starts
// storing anything (rustc DelayedSet's CACHE_CUTOFF), so that small
// relations never allocate.
const relCacheCutoff = 32

// TypeRelating enforces that a is equal to, a subtype of, or a supertype
// of b, depending on the ambient variance (rustc TypeRelating).
type TypeRelating struct {
	infcx    *InferCtxt
	cause    ObligationCause
	paramEnv ty.ParamEnv
	define   DefineOpaqueTypes

	ambient     Variance
	obligations PredicateObligations

	cacheCount int
	cache      map[relCacheKey]struct{}
}

// NewTypeRelating returns a relation of the given ambient variance.
func NewTypeRelating(infcx *InferCtxt, cause ObligationCause, env ty.ParamEnv, define DefineOpaqueTypes, ambient Variance) *TypeRelating {
	return &TypeRelating{infcx: infcx, cause: cause, paramEnv: env, define: define, ambient: ambient}
}

// Obligations returns the obligations registered so far.
func (r *TypeRelating) Obligations() PredicateObligations { return r.obligations }

// Span implements [PredicateEmittingRelation].
func (r *TypeRelating) Span() base.Span { return r.cause.Span }

// ParamEnv implements [PredicateEmittingRelation].
func (r *TypeRelating) ParamEnv() ty.ParamEnv { return r.paramEnv }

// RegisterPredicates implements [PredicateEmittingRelation].
func (r *TypeRelating) RegisterPredicates(preds ...*ty.Predicate) {
	for _, p := range preds {
		r.obligations = append(r.obligations, NewObligation(r.cause, r.paramEnv, p))
	}
}

// RegisterGoals implements [PredicateEmittingRelation].
func (r *TypeRelating) RegisterGoals(goals []Goal) {
	for _, g := range goals {
		r.obligations = append(r.obligations, NewObligation(r.cause, g.ParamEnv, g.Predicate))
	}
}

// RelateTyArgs implements [TypeRelation].
func (r *TypeRelating) RelateTyArgs(aTy, bTy *ty.Ty, def base.DefId, aArgs, bArgs ty.GenericArgs) (*ty.Ty, error) {
	if r.ambient == Invariant {
		if _, err := RelateArgs(r, aArgs, bArgs); err != nil {
			return nil, err
		}
		return aTy, nil
	}
	if _, err := combineTyArgs(r, aTy, aArgs, bArgs); err != nil {
		return nil, err
	}
	return aTy, nil
}

// RelateWithVariance implements [TypeRelation].
func (r *TypeRelating) RelateWithVariance(v Variance, a, b ty.GenericArg) (ty.GenericArg, error) {
	old := r.ambient
	r.ambient = r.ambient.Xform(v)
	var res ty.GenericArg
	var err error
	if r.ambient == Bivariant {
		res = a
	} else {
		res, err = RelateArg(r, a, b)
	}
	r.ambient = old
	return res, err
}

func (r *TypeRelating) cacheContains(k relCacheKey) bool {
	if len(r.cache) == 0 {
		return false
	}
	_, ok := r.cache[k]
	return ok
}

func (r *TypeRelating) cacheInsert(k relCacheKey) {
	if r.cacheCount < relCacheCutoff {
		r.cacheCount++
		return
	}
	if r.cache == nil {
		r.cache = make(map[relCacheKey]struct{})
	}
	r.cache[k] = struct{}{}
}

// Tys implements [TypeRelation] (rustc TypeRelating::tys).
func (r *TypeRelating) Tys(a, b *ty.Ty) (*ty.Ty, error) {
	if a == b {
		return a, nil
	}
	infcx := r.infcx
	a = infcx.ShallowResolve(a)
	b = infcx.ShallowResolve(b)
	key := relCacheKey{r.ambient, a, b}
	if r.cacheContains(key) {
		return a, nil
	}
	aVar := a.Kind() == ty.Infer && a.InferTy().Kind == ty.TyVar
	bVar := b.Kind() == ty.Infer && b.InferTy().Kind == ty.TyVar
	switch {
	case aVar && bVar:
		av, bv := TyVid(a.InferTy().Index), TyVid(b.InferTy().Index)
		switch r.ambient {
		case Covariant:
			r.obligations = append(r.obligations, NewObligation(r.cause, r.paramEnv, ty.NewSubtype(a, b, true)))
		case Contravariant:
			r.obligations = append(r.obligations, NewObligation(r.cause, r.paramEnv, ty.NewSubtype(b, a, false)))
		case Invariant:
			infcx.EquateTyVidsRaw(av, bv)
		default:
			base.Bugf("infer: bivariance should have been handled in RelateWithVariance")
		}
	case aVar:
		if err := infcx.InstantiateTyVar(r, true, TyVid(a.InferTy().Index), r.ambient, b); err != nil {
			return nil, err
		}
	case bVar:
		if err := infcx.InstantiateTyVar(r, false, TyVid(b.InferTy().Index), r.ambient.Xform(Contravariant), a); err != nil {
			return nil, err
		}
	case isOpaque(a) && isOpaque(b) && a.DefId() == b.DefId():
		if _, err := SuperCombineTys(infcx, r, a, b); err != nil {
			return nil, err
		}
	case (isOpaque(a) || isOpaque(b)) && r.define == DefineOpaqueTypesYes:
		// rustc additionally requires the opaque to be from the local crate;
		// gorustc compiles the whole program as one, and HandleOpaqueType
		// decides by typing mode and defining scope.
		goals, err := infcx.HandleOpaqueType(a, b, r.cause.Span, r.paramEnv)
		if err != nil {
			return nil, err
		}
		r.RegisterGoals(goals)
	default:
		if _, err := SuperCombineTys(infcx, r, a, b); err != nil {
			return nil, err
		}
	}
	r.cacheInsert(key)
	return a, nil
}

func isOpaque(t *ty.Ty) bool { return t.Kind() == ty.Alias && t.AliasKind() == ty.Opaque }

// Consts implements [TypeRelation].
func (r *TypeRelating) Consts(a, b *ty.Const) (*ty.Const, error) {
	return SuperCombineConsts(r.infcx, r, a, b)
}
