package traits

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_trait_selection/src/traits/util.rs.

// UpcastChoices returns the supertrait refs of source whose trait is
// target (rustc upcast_choices).
func UpcastChoices(tcx *middle.Ctxt, source ty.TraitRef, target base.DefId) []ty.TraitRef {
	if source.Def == target {
		return []ty.TraitRef{source}
	}
	var out []ty.TraitRef
	for _, r := range tcx.Supertraits(source) {
		if r.Def == target {
			out = append(out, r)
		}
	}
	return out
}

// ClosureTraitRefAndReturnType builds `selfTy: fnTrait<Args>` and the
// return type for a closure-like signature; tupleArguments tuples the
// inputs (fn pointers and fn items) instead of taking the closure's single
// tupled input (rustc closure_trait_ref_and_return_type).
func ClosureTraitRefAndReturnType(fnTrait base.DefId, selfTy *ty.Ty, sig *ty.FnSig, tupleArguments bool) (ty.TraitRef, *ty.Ty) {
	return closureTraitRefAndReturnType(fnTrait, selfTy, sig, tupleArguments)
}

func closureTraitRefAndReturnType(fnTrait base.DefId, selfTy *ty.Ty, sig *ty.FnSig, tupleArguments bool) (ty.TraitRef, *ty.Ty) {
	var argsTuple *ty.Ty
	if tupleArguments {
		argsTuple = ty.NewTup(sig.Inputs()...)
	} else {
		argsTuple = sig.Inputs()[0]
	}
	return ty.NewTraitRef(fnTrait, ty.TypeArg(selfTy), ty.TypeArg(argsTuple)), sig.Output()
}

// CoroutineTraitRefAndOutputs builds `selfTy: Coroutine<Resume>` with the
// yield and return types (rustc coroutine_trait_ref_and_outputs).
func CoroutineTraitRefAndOutputs(trait base.DefId, selfTy *ty.Ty, sig ty.GenSig) (ty.TraitRef, *ty.Ty, *ty.Ty) {
	return coroutineTraitRefAndOutputs(trait, selfTy, sig)
}

func coroutineTraitRefAndOutputs(trait base.DefId, selfTy *ty.Ty, sig ty.GenSig) (ty.TraitRef, *ty.Ty, *ty.Ty) {
	return ty.NewTraitRef(trait, ty.TypeArg(selfTy), ty.TypeArg(sig.ResumeTy)), sig.YieldTy, sig.ReturnTy
}

// FutureTraitRefAndOutputs builds `selfTy: Future` with the output type
// (rustc future_trait_ref_and_outputs).
func FutureTraitRefAndOutputs(trait base.DefId, selfTy *ty.Ty, sig ty.GenSig) (ty.TraitRef, *ty.Ty) {
	return ty.NewTraitRef(trait, ty.TypeArg(selfTy)), sig.ReturnTy
}

// IteratorTraitRefAndOutputs builds `selfTy: Iterator` with the item type
// (rustc iterator_trait_ref_and_outputs; also async_iterator's).
func IteratorTraitRefAndOutputs(trait base.DefId, selfTy *ty.Ty, sig ty.GenSig) (ty.TraitRef, *ty.Ty) {
	return ty.NewTraitRef(trait, ty.TypeArg(selfTy)), sig.YieldTy
}

// implicitFastPath proves `T: Sized`/`T: MetaSized` without selection for
// trivially sized types and parameters with the bound in the param env
// (rustc implicit_fast_path).
func implicitFastPath(tcx *middle.Ctxt, p *ty.Predicate, env ty.ParamEnv) bool {
	tp, ok := p.AsTrait()
	if !ok || tp.Polarity != ty.Positive {
		return false
	}
	l, ok := tcx.AsLangItem(tp.Def())
	if !ok {
		return false
	}
	var kind middle.SizedTraitKind
	switch l {
	case middle.LangItemSized:
		kind = middle.SizedTrait
	case middle.LangItemMetaSized:
		kind = middle.MetaSizedTrait
	default:
		return false
	}
	selfTy := tp.SelfTy()
	if selfTy.Kind() == ty.Infer && isFreshKind(selfTy.InferTy().Kind) {
		return false
	}
	if tcx.HasTrivialSizedness(selfTy, kind) {
		return true
	}
	if selfTy.Kind() == ty.Param {
		for _, c := range env.CallerBounds.Slice() {
			cp, ok := c.AsTrait()
			if !ok || cp.Polarity != ty.Positive || cp.SelfTy() != selfTy {
				continue
			}
			if cp.Def() == tp.Def() || (kind == middle.MetaSizedTrait && tcx.IsLangItem(cp.Def(), middle.LangItemSized)) {
				return true
			}
		}
	}
	return false
}

// lazilyElaborateSizednessCandidate turns a `T: Sized` candidate into
// `T: MetaSized` for a MetaSized obligation (rustc
// lazily_elaborate_sizedness_candidate).
func lazilyElaborateSizednessCandidate(tcx *middle.Ctxt, o *Obligation, cand ty.TraitPredicate) ty.TraitPredicate {
	op := o.Predicate.Trait()
	if !tcx.IsLangItem(op.Def(), middle.LangItemMetaSized) || !tcx.IsLangItem(cand.Def(), middle.LangItemSized) {
		return cand
	}
	if op.Polarity != ty.Positive || cand.Polarity != ty.Positive {
		return cand
	}
	if !ty.RelateRigidRigid.ArgsMayUnify(op.TraitRef.Args, cand.TraitRef.Args) {
		return cand
	}
	return ty.TraitPredicate{TraitRef: ty.TraitRef{Def: op.Def(), Args: cand.TraitRef.Args}, Polarity: cand.Polarity}
}

// PredicatesForGenerics turns instantiated where clauses into obligations
// (rustc predicates_for_generics).
func PredicatesForGenerics(cause func(i int, sp base.Span) ObligationCause, normalize func(*ty.Predicate) *ty.Predicate, env ty.ParamEnv, clauses []ty.SpannedPredicate) PredicateObligations {
	out := make(PredicateObligations, len(clauses))
	for i, sp := range clauses {
		out[i] = Obligation{Cause: cause(i, sp.Span), ParamEnv: env, Predicate: normalize(sp.Pred)}
	}
	return out
}
