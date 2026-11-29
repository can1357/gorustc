package traits

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_trait_selection/src/traits/select/confirmation.rs.

func (s *SelectionContext) confirmCandidate(o *Obligation, c SelectionCandidate) (*ImplSource, *SelectionError) {
	switch c.kind {
	case candSized, candBuiltin:
		return miscSource(s.confirmBuiltinCandidate(o)), nil
	case candTransmutability:
		base.Unsupportedf(o.Cause.Span, "TransmuteFrom (transmutability) obligations: %v", o.Predicate)
	case candParam:
		return &ImplSource{Kind: middle.ImplSourceParam, Nested: s.confirmParamCandidate(o, c.param)}, nil
	case candImpl:
		return s.confirmImplCandidate(o, c.impl), nil
	case candAutoImpl:
		return miscSource(s.confirmAutoImplCandidate(o)), nil
	case candProjection:
		obls, err := s.confirmProjectionCandidate(o, c.idx)
		if err != nil {
			return nil, err
		}
		return &ImplSource{Kind: middle.ImplSourceParam, Nested: obls}, nil
	case candObject:
		return s.confirmObjectCandidate(o, c.idx)
	case candClosure:
		obls, err := s.confirmClosureCandidate(o)
		if err != nil {
			return nil, err
		}
		return miscSource(obls), nil
	case candAsyncClosure:
		obls, err := s.confirmAsyncClosureCandidate(o)
		if err != nil {
			return nil, err
		}
		return miscSource(obls), nil
	case candAsyncFnKindHelper, candBuiltinObject:
		return miscSource(nil), nil
	case candCoroutine, candFuture, candIterator, candAsyncIterator:
		obls, err := s.confirmCoroutineLikeCandidate(o, c.kind)
		if err != nil {
			return nil, err
		}
		return miscSource(obls), nil
	case candFnPointer:
		obls, err := s.confirmFnPointerCandidate(o)
		if err != nil {
			return nil, err
		}
		return miscSource(obls), nil
	case candTraitAlias:
		tp := o.Predicate.Trait()
		return miscSource(s.implOrTraitObligations(o.Cause, o.RecursionDepth, o.ParamEnv, tp.Def(), tp.TraitRef.Args, o.Predicate)), nil
	case candBuiltinUnsize:
		return s.confirmBuiltinUnsizeCandidate(o)
	case candTraitUpcastingUnsize:
		return s.confirmTraitUpcastingUnsizeCandidate(o, c.idx)
	case candBikeshedGuaranteedNoDrop:
		return s.confirmBikeshedGuaranteedNoDropCandidate(o), nil
	case candTryAsDyn:
		return miscSource(nil), nil
	}
	base.Bugf("traits: unknown candidate kind %d", c.kind)
	return nil, nil
}

func (s *SelectionContext) confirmProjectionCandidate(o *Obligation, idx int) (PredicateObligations, *SelectionError) {
	tr := o.Predicate.Trait().TraitRef
	selfTy := s.infcx.ShallowResolve(tr.SelfTy())
	var found *ty.Predicate
	s.forEachItemBound(selfTy, func(clause *ty.Predicate, i int, _ aliasBoundKind) bool {
		if i == idx {
			found = clause
			return true
		}
		return false
	}, func() { base.Bugf("traits: ambiguity confirming projection candidate") })
	if found == nil {
		base.Bugf("traits: expected to index into clause that exists")
	}
	cand, ok := found.AsTrait()
	if !ok {
		base.Bugf("traits: projection candidate is not a trait predicate")
	}
	cand = lazilyElaborateSizednessCandidate(s.tcx, o, cand)
	var obls PredicateObligations
	candTR := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, cand.TraitRef, &obls)
	more, ok := eqTraitRefs(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesNo, tr, candTR)
	if !ok {
		return nil, errUnimplemented
	}
	return append(obls, more...), nil
}

func (s *SelectionContext) confirmParamCandidate(o *Obligation, param ty.TraitPredicate) PredicateObligations {
	param = lazilyElaborateSizednessCandidate(s.tcx, o, param)
	obls, ok := s.matchWhereClauseTraitRef(o, param.TraitRef)
	if !ok {
		base.Bugf("traits: where clause %v was applicable to %v but now is not", param.TraitRef, o.Predicate)
	}
	return obls
}

func (s *SelectionContext) confirmBuiltinCandidate(o *Obligation) PredicateObligations {
	tp := o.Predicate.Trait()
	selfTy := s.infcx.ShallowResolve(tp.SelfTy())
	var tys []*ty.Ty
	l, _ := s.tcx.AsLangItem(tp.Def())
	if l != middle.LangItemUnpin && s.tcx.TraitIsAuto(tp.Def()) {
		if k := selfTy.Kind(); k != ty.Coroutine && k != ty.CoroutineWitness {
			base.Bugf("traits: builtin auto trait candidate for %v", selfTy)
		}
		// Auto traits hold for coroutines and witnesses by fiat (see
		// assembleCandidatesFromAutoImpls).
		return nil
	}
	switch l {
	case middle.LangItemSized:
		tys = s.sizednessConditions(selfTy, middle.SizedTrait)
	case middle.LangItemMetaSized:
		tys = s.sizednessConditions(selfTy, middle.MetaSizedTrait)
	case middle.LangItemCopy, middle.LangItemClone, middle.LangItemTrivialClone:
		tys = s.copyCloneConditions(selfTy)
	case middle.LangItemFusedIterator:
		if !s.coroutineIsGen(selfTy) {
			base.Bugf("traits: FusedIterator for non-gen coroutine")
		}
	case middle.LangItemDestruct, middle.LangItemDiscriminantKind, middle.LangItemField, middle.LangItemFnPtrTrait,
		middle.LangItemPointeeTrait, middle.LangItemTuple, middle.LangItemUnpin:
	default:
		base.Bugf("traits: unexpected builtin trait %v", tp.Def())
	}
	cause := o.Cause.DerivedCause(o.Predicate, infer.CauseBuiltinDerived, base.NoDef, -1, base.Span{})
	return s.collectPredicatesForTypes(o.ParamEnv, cause, o.RecursionDepth+1, tp.Def(), tys)
}

func (s *SelectionContext) confirmAutoImplCandidate(o *Obligation) PredicateObligations {
	tp := o.Predicate.Trait()
	if tp.Polarity != ty.Positive {
		base.Bugf("traits: negative auto impl candidate")
	}
	selfTy := s.infcx.ShallowResolve(tp.SelfTy())
	tys := s.constituentTypesForAutoTrait(selfTy)
	cause := o.Cause.DerivedCause(o.Predicate, infer.CauseBuiltinDerived, base.NoDef, -1, base.Span{})
	return s.collectPredicatesForTypes(o.ParamEnv, cause, o.RecursionDepth+1, tp.Def(), tys)
}

func (s *SelectionContext) confirmImplCandidate(o *Obligation, impl base.DefId) *ImplSource {
	args := s.rematchImpl(impl, o)
	return s.vtableImpl(impl, args, o.Cause, o.RecursionDepth+1, o.ParamEnv, o.Predicate)
}

func (s *SelectionContext) vtableImpl(impl base.DefId, args Normalized[ty.GenericArgs], cause ObligationCause, depth int, env ty.ParamEnv, parent *ty.Predicate) *ImplSource {
	obls := s.implOrTraitObligations(cause, depth, env, impl, args.Value, parent)
	obls = append(obls, args.Obligations...)
	return &ImplSource{Kind: middle.ImplSourceUserDefined, Impl: impl, Args: args.Value, Nested: obls}
}

func (s *SelectionContext) confirmObjectCandidate(o *Obligation, index int) (*ImplSource, *SelectionError) {
	tcx := s.tcx
	tp := o.Predicate.Trait()
	selfTy := s.infcx.ShallowResolve(tp.SelfTy())
	if selfTy.Kind() != ty.Dynamic {
		base.Bugf("traits: object candidate with non-object %v", selfTy)
	}
	principal, ok := selfTy.Preds().Principal()
	if !ok {
		base.Bugf("traits: object candidate with no principal")
	}
	objectTraitRef := principal.WithSelfTy(selfTy)
	supers := tcx.Supertraits(objectTraitRef)
	if index >= len(supers) {
		base.Bugf("traits: supertraits no longer has as many elements")
	}
	var nested PredicateObligations
	upcast := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, supers[index], &nested)
	obls, ok := eqTraitRefs(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesNo, tp.TraitRef, upcast)
	if !ok {
		return nil, errUnimplemented
	}
	nested = append(nested, obls...)
	for _, sp := range tcx.ExplicitSuperPredicatesOf(tp.Def()) {
		sup := ty.Instantiate(sp.Pred, tp.TraitRef.Args)
		ns := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, sup, &nested)
		nested = append(nested, o.With(ns))
	}
	for _, item := range tcx.AssociatedItems(tp.Def()).InDefinitionOrder() {
		if !item.IsType() || tcx.GenericsRequireSizedSelf(item.Def) {
			continue
		}
		if !tcx.GenericsOf(item.Def).IsOwnEmpty() {
			return nil, &SelectionError{Kind: SelTraitDynIncompatible, Def: tp.Def()}
		}
		for _, b := range tcx.ItemBounds(item.Def).Slice() {
			nb := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, ty.Instantiate(b, tp.TraitRef.Args), &nested)
			nested = append(nested, o.With(nb))
		}
	}
	return builtinSource(middle.BuiltinObject, index, nested), nil
}

func (s *SelectionContext) confirmFnPointerCandidate(o *Obligation) (PredicateObligations, *SelectionError) {
	tp := o.Predicate.Trait()
	selfTy := s.infcx.ShallowResolve(tp.SelfTy())
	sig := fnSigOf(s.tcx, selfTy)
	tr, _ := closureTraitRefAndReturnType(tp.Def(), selfTy, sig, true)
	nested, err := s.equateTraitRefs(*o, tr)
	if err != nil {
		return nil, err
	}
	cause := o.Cause.DerivedCause(o.Predicate, infer.CauseBuiltinDerived, base.NoDef, -1, base.Span{})
	out := normalizeWithDepthTo(s, o.ParamEnv, cause, o.RecursionDepth, sig.Output(), &nested)
	sized := s.tcx.RequireLangItem(middle.LangItemSized, cause.Span)
	nested = append(nested, infer.NewObligation(cause, o.ParamEnv, ty.NewTraitRef(sized, ty.TypeArg(out)).ToPredicate()))
	return nested, nil
}

// fnSigOf returns the signature of a fn item or fn pointer type (rustc
// Ty::fn_sig).
func fnSigOf(tcx *middle.Ctxt, t *ty.Ty) *ty.FnSig {
	switch t.Kind() {
	case ty.FnDef:
		return tcx.FnSigInstantiated(t.DefId(), t.Args())
	case ty.FnPtr:
		return t.FnSig()
	}
	base.Bugf("traits: fn_sig of non-fn type %v", t)
	return nil
}

func (s *SelectionContext) confirmCoroutineLikeCandidate(o *Obligation, kind candidateKind) (PredicateObligations, *SelectionError) {
	tp := o.Predicate.Trait()
	selfTy := s.infcx.ShallowResolve(tp.SelfTy())
	if selfTy.Kind() != ty.Coroutine {
		base.Bugf("traits: coroutine candidate for non-coroutine %v", selfTy)
	}
	sig := selfTy.CoroutineArgs().Sig()
	var tr ty.TraitRef
	if kind == candCoroutine {
		tr, _, _ = coroutineTraitRefAndOutputs(tp.Def(), selfTy, sig)
	} else {
		tr = ty.NewTraitRef(tp.Def(), ty.TypeArg(selfTy))
	}
	return s.equateTraitRefs(*o, tr)
}

func (s *SelectionContext) confirmClosureCandidate(o *Obligation) (PredicateObligations, *SelectionError) {
	tp := o.Predicate.Trait()
	selfTy := s.infcx.ShallowResolve(tp.SelfTy())
	var tr ty.TraitRef
	switch selfTy.Kind() {
	case ty.Closure:
		tr = s.closureTraitRefUnnormalized(selfTy, tp.Def())
	case ty.CoroutineClosure:
		sig := selfTy.CoroutineClosureArgs().CoroutineClosureSig()
		tr = ty.NewTraitRef(tp.Def(), ty.TypeArg(selfTy), ty.TypeArg(sig.TupledInputsTy))
	default:
		base.Bugf("traits: closure candidate for non-closure %v", selfTy)
	}
	return s.equateTraitRefs(*o, tr)
}

func (s *SelectionContext) confirmAsyncClosureCandidate(o *Obligation) (PredicateObligations, *SelectionError) {
	tcx := s.tcx
	tp := o.Predicate.Trait()
	selfTy := s.infcx.ShallowResolve(tp.SelfTy())
	var nested PredicateObligations
	var tr ty.TraitRef
	var kindTy *ty.Ty
	future := func() base.DefId { return tcx.RequireLangItem(middle.LangItemFuture, o.Cause.Span) }
	sized := func() base.DefId { return tcx.RequireLangItem(middle.LangItemSized, o.Cause.Span) }
	switch selfTy.Kind() {
	case ty.CoroutineClosure:
		args := selfTy.CoroutineClosureArgs()
		tr = ty.NewTraitRef(tp.Def(), ty.TypeArg(selfTy), ty.TypeArg(args.CoroutineClosureSig().TupledInputsTy))
		kindTy = args.KindTy()
	case ty.FnDef, ty.FnPtr:
		sig := fnSigOf(tcx, selfTy)
		tr = ty.NewTraitRef(tp.Def(), ty.TypeArg(selfTy), ty.TypeArg(ty.NewTup(sig.Inputs()...)))
		nested = append(nested, o.With(ty.NewTraitRef(future(), ty.TypeArg(sig.Output())).ToPredicate()))
		nested = append(nested, o.With(ty.NewTraitRef(sized(), ty.TypeArg(sig.Output())).ToPredicate()))
		kindTy = ty.FromClosureKind(ty.ClosureFn)
	case ty.Closure:
		args := selfTy.ClosureArgs()
		sig := args.Sig()
		tr = ty.NewTraitRef(tp.Def(), ty.TypeArg(selfTy), ty.TypeArg(sig.Inputs()[0]))
		nested = append(nested, o.With(ty.NewTraitRef(future(), ty.TypeArg(sig.Output())).ToPredicate()))
		nested = append(nested, o.With(ty.NewTraitRef(sized(), ty.TypeArg(sig.Output())).ToPredicate()))
		kindTy = args.KindTy()
	default:
		base.Bugf("traits: expected callable type for AsyncFn candidate, found %v", selfTy)
	}
	more, err := s.equateTraitRefs(*o, tr)
	if err != nil {
		return nil, err
	}
	nested = append(nested, more...)
	goal, _ := tcx.AsyncFnTraitKind(tp.Def())
	if ck, ok := s.infcx.ShallowResolve(kindTy).ToOptClosureKind(); ok {
		if !ck.Extends(goal) {
			return nil, errUnimplemented
		}
	} else {
		helper := tcx.RequireLangItem(middle.LangItemAsyncFnKindHelper, o.Cause.Span)
		cause := o.Cause.DerivedCause(o.Predicate, infer.CauseBuiltinDerived, base.NoDef, -1, base.Span{})
		nested = append(nested, infer.NewObligation(cause, o.ParamEnv,
			ty.NewTraitRef(helper, ty.TypeArg(kindTy), ty.TypeArg(ty.FromClosureKind(goal))).ToPredicate()))
	}
	return nested, nil
}

// equateTraitRefs equates the obligation's trait ref with a builtin one
// after normalizing both (rustc equate_trait_refs).
func (s *SelectionContext) equateTraitRefs(o Obligation, found ty.TraitRef) (PredicateObligations, *SelectionError) {
	var nested PredicateObligations
	otr := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, o.Predicate.Trait().TraitRef, &nested)
	ftr := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, found, &nested)
	obls, ok := eqTraitRefs(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, otr, ftr)
	if !ok {
		return nil, errSignatureMismatch
	}
	return append(obls, nested...), nil
}

func (s *SelectionContext) confirmTraitUpcastingUnsizeCandidate(o *Obligation, idx int) (*ImplSource, *SelectionError) {
	tp := o.Predicate.Trait()
	a := s.infcx.ShallowResolve(tp.SelfTy())
	b := s.infcx.ShallowResolve(tp.TraitRef.Args.TypeAt(1))
	if a.Kind() != ty.Dynamic || b.Kind() != ty.Dynamic {
		base.Bugf("traits: expected dyn types in trait upcasting")
	}
	principal, _ := a.Preds().Principal()
	up := s.tcx.Supertraits(principal.WithSelfTy(a))[idx]
	nested, ok, err := s.matchUpcastPrincipal(o, up, a.Preds(), b.Preds())
	if err != nil {
		return nil, err
	}
	if !ok {
		base.Bugf("traits: did not expect ambiguity during confirmation")
	}
	return builtinSource(middle.BuiltinTraitUpcasting, idx, nested), nil
}

func (s *SelectionContext) confirmBuiltinUnsizeCandidate(o *Obligation) (*ImplSource, *SelectionError) {
	tcx := s.tcx
	tp := o.Predicate.Trait()
	source := s.infcx.ShallowResolve(tp.SelfTy())
	target := s.infcx.ShallowResolve(tp.TraitRef.Args.TypeAt(1))
	switch {
	case source.Kind() == ty.Dynamic && target.Kind() == ty.Dynamic:
		dataA, dataB := source.Preds(), target.Preds()
		var eps []ty.ExistentialPredicate
		if _, ok := dataB.Principal(); ok {
			if p, ok := dataA.Principal(); ok {
				eps = append(eps, ty.ExTraitPred(p))
			}
			for _, pb := range dataA.ProjectionBounds() {
				eps = append(eps, ty.ExProjectionPred(pb))
			}
		}
		for _, d := range dataB.AutoTraits() {
			eps = append(eps, ty.ExAutoTraitPred(d))
		}
		sourceTrait := ty.NewDynamic(ty.NewExistentialPredicates(eps...))
		obls, ok := supTys(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, target, sourceTrait)
		if !ok {
			return nil, errUnimplemented
		}
		return miscSource(obls), nil
	case target.Kind() == ty.Dynamic:
		data := target.Preds()
		dids := data.AutoTraits()
		if p, ok := data.PrincipalDefId(); ok {
			dids = append(dids, p)
		}
		for _, d := range dids {
			if !tcx.IsDynCompatible(d) {
				return nil, &SelectionError{Kind: SelTraitDynIncompatible, Def: d}
			}
		}
		var nested PredicateObligations
		for _, p := range data.Slice() {
			nested = append(nested, infer.ObligationWithDepth(o.Cause, o.RecursionDepth+1, o.ParamEnv, p.WithSelfTy(tcx, source)))
		}
		sized := tcx.RequireLangItem(middle.LangItemSized, o.Cause.Span)
		nested = append(nested, infer.ObligationWithDepth(o.Cause, o.RecursionDepth+1, o.ParamEnv, ty.NewTraitRef(sized, ty.TypeArg(source)).ToPredicate()))
		return miscSource(nested), nil
	case source.Kind() == ty.Array && target.Kind() == ty.Slice:
		obls, ok := eqTys(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, target.Elem(), source.Elem())
		if !ok {
			return nil, errUnimplemented
		}
		return miscSource(obls), nil
	case source.Kind() == ty.Adt && target.Kind() == ty.Adt:
		def := source.AdtDef()
		unsizing := tcx.UnsizingParamsForAdt(def.Did)
		anyUnsizing := false
		for _, u := range unsizing {
			if u {
				anyUnsizing = true
				break
			}
		}
		if !anyUnsizing {
			return nil, errUnimplemented
		}
		fields := def.NonEnumVariant().Fields
		tail := fields[len(fields)-1]
		tailTy := tcx.TypeOf(tail.Did)
		argsA, argsB := source.Args(), target.Args()
		var nested PredicateObligations
		srcTail := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, ty.Instantiate(tailTy, argsA), &nested)
		tgtTail := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, ty.Instantiate(tailTy, argsB), &nested)
		newArgs := make([]ty.GenericArg, argsA.Len())
		for i, a := range argsA.Slice() {
			if i < len(unsizing) && unsizing[i] {
				newArgs[i] = argsB.At(i)
			} else {
				newArgs[i] = a
			}
		}
		newStruct := ty.NewAdt(def, ty.NewArgs(newArgs...))
		obls, ok := eqTys(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, target, newStruct)
		if !ok {
			return nil, errUnimplemented
		}
		nested = append(nested, obls...)
		nested = append(nested, o.With(ty.NewTraitRef(tp.Def(), ty.TypeArg(srcTail), ty.TypeArg(tgtTail)).ToPredicate()))
		return miscSource(nested), nil
	}
	base.Bugf("traits: builtin unsize source %v target %v", source, target)
	return nil, nil
}

func (s *SelectionContext) confirmBikeshedGuaranteedNoDropCandidate(o *Obligation) *ImplSource {
	tp := o.Predicate.Trait()
	selfTy := tp.SelfTy()
	var obls PredicateObligations
	switch {
	case selfTy.Kind() == ty.Ref:
	case selfTy.Kind() == ty.Adt && selfTy.AdtDef().IsManuallyDrop():
	case selfTy.Kind() == ty.Tuple:
		for _, e := range selfTy.TupleFields().Slice() {
			obls = append(obls, o.With(ty.NewTraitRef(tp.Def(), ty.TypeArg(e)).ToPredicate()))
		}
	case selfTy.Kind() == ty.Array:
		obls = append(obls, o.With(ty.NewTraitRef(tp.Def(), ty.TypeArg(selfTy.Elem())).ToPredicate()))
	default:
		cp := s.tcx.RequireLangItem(middle.LangItemCopy, o.Cause.Span)
		obls = append(obls, o.With(ty.NewTraitRef(cp, ty.TypeArg(selfTy)).ToPredicate()))
	}
	return miscSource(obls)
}
