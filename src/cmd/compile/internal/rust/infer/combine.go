package infer

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// PredicateEmittingRelation is a relation that can register obligations
// that must hold for the relation to hold (rustc
// PredicateEmittingRelation).
type PredicateEmittingRelation interface {
	TypeRelation
	// Span is the span obligations are attributed to.
	Span() base.Span
	// ParamEnv is the param env of registered predicates.
	ParamEnv() ty.ParamEnv
	// RegisterPredicates registers predicates in the relation's param env.
	RegisterPredicates(preds ...*ty.Predicate)
	// RegisterGoals registers goals with their own param envs.
	RegisterGoals(goals []Goal)
}

// SuperCombineTys relates two types after the caller handled general type
// variables: integer and float variables are unified with each other and
// with numeric types, opaques in coherence are ambiguous, everything else
// is related structurally (rustc super_combine_tys).
func SuperCombineTys(infcx *InferCtxt, r PredicateEmittingRelation, a, b *ty.Ty) (*ty.Ty, error) {
	ak, bk := a.Kind(), b.Kind()
	if ak == ty.Error || bk == ty.Error {
		return ty.Types.Error, nil
	}
	if ak == ty.Infer || bk == ty.Infer {
		switch {
		case ak == ty.Infer && bk == ty.Infer:
			ai, bi := a.InferTy(), b.InferTy()
			switch {
			case ai.Kind == ty.IntVar && bi.Kind == ty.IntVar:
				infcx.EquateIntVidsRaw(IntVid(ai.Index), IntVid(bi.Index))
				return a, nil
			case ai.Kind == ty.FloatVar && bi.Kind == ty.FloatVar:
				infcx.EquateFloatVidsRaw(FloatVid(ai.Index), FloatVid(bi.Index))
				return a, nil
			}
		case ak == ty.Infer:
			if ok := combineNumericVar(infcx, a, b); ok {
				return b, nil
			}
		default:
			if ok := combineNumericVar(infcx, b, a); ok {
				return a, nil
			}
		}
		return nil, errSorts(a, b)
	}
	if (ak == ty.Alias && a.AliasKind() == ty.Opaque) || (bk == ty.Alias && b.AliasKind() == ty.Opaque) {
		if infcx.typingMode.Kind == ty.TypingCoherence {
			r.RegisterPredicates(ty.AmbiguousPredicate)
			return a, nil
		}
	}
	return StructurallyRelateTys(r, a, b)
}

// combineNumericVar instantiates the int/float variable v with the
// concrete numeric type t if they are compatible.
func combineNumericVar(infcx *InferCtxt, v, t *ty.Ty) bool {
	iv := v.InferTy()
	switch iv.Kind {
	case ty.IntVar:
		switch t.Kind() {
		case ty.Int:
			infcx.InstantiateIntVarRaw(IntVid(iv.Index), IntVarValue{Kind: IntSigned, Int: t.IntTy()})
			return true
		case ty.Uint:
			infcx.InstantiateIntVarRaw(IntVid(iv.Index), IntVarValue{Kind: IntUnsigned, Uint: t.UintTy()})
			return true
		}
	case ty.FloatVar:
		if t.Kind() == ty.Float {
			infcx.InstantiateFloatVarRaw(FloatVid(iv.Index), t.FloatTy())
			return true
		}
	}
	return false
}

// SuperCombineConsts relates two consts, unifying const variables and
// instantiating them with the occurs check (rustc super_combine_consts).
func SuperCombineConsts(infcx *InferCtxt, r PredicateEmittingRelation, a, b *ty.Const) (*ty.Const, error) {
	if a == b {
		return a, nil
	}
	a = infcx.ShallowResolveConst(a)
	b = infcx.ShallowResolveConst(b)
	aVar := a.Kind() == ty.ConstInfer && a.InferConst().Kind == ty.ConstVar
	bVar := b.Kind() == ty.ConstInfer && b.InferConst().Kind == ty.ConstVar
	switch {
	case aVar && bVar:
		infcx.EquateConstVidsRaw(ConstVid(a.InferConst().Index), ConstVid(b.InferConst().Index))
		return a, nil
	case (aVar && b.Kind() == ty.ConstInfer) || (bVar && a.Kind() == ty.ConstInfer):
		base.Bugf("infer: tried to combine const variable with fresh const: %v and %v", a, b)
	case aVar:
		if err := infcx.instantiateConstVar(r, true, ConstVid(a.InferConst().Index), b); err != nil {
			return nil, err
		}
		return b, nil
	case bVar:
		if err := infcx.instantiateConstVar(r, false, ConstVid(b.InferConst().Index), a); err != nil {
			return nil, err
		}
		return a, nil
	}
	return StructurallyRelateConsts(r, a, b)
}

// combineTyArgs relates the arguments of two types with per-argument
// variances (rustc combine_ty_args). Without computed variances every
// argument is invariant, so the bivariant well-formedness rule never
// applies.
func combineTyArgs(r TypeRelation, aTy *ty.Ty, aArgs, bArgs ty.GenericArgs) (*ty.Ty, error) {
	args, err := RelateArgs(r, aArgs, bArgs)
	if err != nil {
		return nil, err
	}
	return RebuildWithArgs(aTy, args), nil
}
