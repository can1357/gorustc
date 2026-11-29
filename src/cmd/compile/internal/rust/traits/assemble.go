package traits

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_trait_selection/src/traits/select/candidate_assembly.rs.

func (s *SelectionContext) assembleCandidates(st *traitObligationStack) (candidateSet, *SelectionError) {
	o := *st.obligation
	o.Predicate = resolve(s.infcx, o.Predicate)
	tp := o.Predicate.Trait()
	if tp.SelfTy().IsTyVar() {
		return candidateSet{ambiguous: true}, nil
	}
	var cs candidateSet
	if tp.Polarity == ty.Negative {
		s.assembleCandidatesForTraitAlias(&o, &cs)
		s.assembleCandidatesFromImpls(&o, &cs)
		if err := s.assembleCandidatesFromCallerBounds(st, &cs); err != nil {
			return cs, err
		}
		return cs, nil
	}
	s.assembleCandidatesForTraitAlias(&o, &cs)
	tcx := s.tcx
	selfTy := tp.SelfTy()
	lang, isLang := tcx.AsLangItem(tp.Def())
	if !isLang {
		lang = middle.LangItem(^uint16(0))
	}
	switch lang {
	case middle.LangItemCopy, middle.LangItemClone, middle.LangItemTrivialClone:
		s.assembleCandidatesFromImpls(&o, &cs)
		s.assembleBuiltinCopyCloneCandidate(selfTy, &cs)
	case middle.LangItemDiscriminantKind, middle.LangItemPointeeTrait:
		cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
	case middle.LangItemSized:
		s.assembleBuiltinSizedCandidate(selfTy, &cs, middle.SizedTrait)
	case middle.LangItemMetaSized:
		s.assembleBuiltinSizedCandidate(selfTy, &cs, middle.MetaSizedTrait)
	case middle.LangItemPointeeSized:
		base.Bugf("traits: PointeeSized is removed during lowering")
	case middle.LangItemUnsize:
		s.assembleCandidatesForUnsizing(&o, &cs)
	case middle.LangItemDestruct:
		cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
	case middle.LangItemTransmuteTrait:
		s.assembleCandidatesFromImpls(&o, &cs)
		s.assembleCandidatesForTransmutability(&o, &cs)
	case middle.LangItemTuple:
		s.assembleCandidateForTuple(&o, &cs)
	case middle.LangItemFnPtrTrait:
		s.assembleCandidatesForFnPtrTrait(&o, &cs)
	case middle.LangItemBikeshedGuaranteedNoDrop:
		s.assembleCandidatesForBikeshedGuaranteedNoDrop(&o, &cs)
	case middle.LangItemTryAsDyn:
		s.assembleCandidatesForTryAsDyn(&o, &cs)
	case middle.LangItemField:
		s.assembleCandidatesForFieldTrait(&o, &cs)
	default:
		switch lang {
		case middle.LangItemCoroutine:
			s.assembleCoroutineCandidates(&o, &cs)
		case middle.LangItemFuture:
			if selfTy.Kind() == ty.Coroutine && tcx.CoroutineKind(selfTy.DefId()).IsAsyncDesugaring() &&
				tcx.CoroutineKind(selfTy.DefId()).Desugaring == ty.DesugarAsync {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candFuture})
			}
		case middle.LangItemIterator:
			if s.coroutineIsGen(selfTy) {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candIterator})
			}
		case middle.LangItemFusedIterator:
			if s.coroutineIsGen(selfTy) {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
			}
		case middle.LangItemAsyncIterator:
			s.assembleAsyncIteratorCandidates(&o, &cs)
		case middle.LangItemAsyncFnKindHelper:
			s.assembleAsyncFnKindHelperCandidates(&o, &cs)
		case middle.LangItemAsyncFn, middle.LangItemAsyncFnMut, middle.LangItemAsyncFnOnce:
			s.assembleAsyncClosureCandidates(&o, &cs)
		case middle.LangItemFn, middle.LangItemFnMut, middle.LangItemFnOnce:
			s.assembleClosureCandidates(&o, &cs)
			s.assembleFnPointerCandidates(&o, &cs)
		}
		s.assembleCandidatesFromImpls(&o, &cs)
		s.assembleCandidatesFromObjectTy(&o, &cs)
	}
	s.assembleCandidatesFromProjectedTys(&o, &cs)
	if err := s.assembleCandidatesFromCallerBounds(st, &cs); err != nil {
		return cs, err
	}
	s.assembleCandidatesFromAutoImpls(&o, &cs)
	return cs, nil
}

func (s *SelectionContext) assembleCandidatesFromProjectedTys(o *Obligation, cs *candidateSet) {
	tp := o.Predicate.Trait()
	selfTy := tp.SelfTy()
	switch {
	case selfTy.Kind() == ty.Alias && (selfTy.AliasKind() == ty.Projection || selfTy.AliasKind() == ty.Opaque):
	case selfTy.IsTyVar():
		base.Bugf("traits: Self=_ should have been handled by assemble_candidates")
	default:
		return
	}
	s.infcx.Probe(func(infer.Snapshot) {
		pred := resolve(s.infcx, o.Predicate).Trait()
		distinct := map[ty.TraitRef]bool{}
		s.forEachItemBound(pred.SelfTy(), func(clause *ty.Predicate, idx int, kind aliasBoundKind) bool {
			b, ok := clause.AsTrait()
			if !ok || b.Polarity != pred.Polarity {
				return false
			}
			s.infcx.Probe(func(infer.Snapshot) {
				b := lazilyElaborateSizednessCandidate(s.tcx, o, b)
				normalized, global, ok := s.matchNormalizeTraitRef(o, pred.TraitRef, b.TraitRef)
				if !ok {
					return
				}
				if !global {
					cs.vec = append(cs.vec, SelectionCandidate{kind: candProjection, idx: idx, aliasKind: kind})
				} else if !distinct[normalized] {
					distinct[normalized] = true
					cs.vec = append(cs.vec, SelectionCandidate{kind: candProjection, idx: idx, aliasKind: kind})
				}
			})
			return false
		}, func() { cs.ambiguous = true })
	})
}

func (s *SelectionContext) assembleCandidatesFromCallerBounds(st *traitObligationStack, cs *candidateSet) *SelectionError {
	op := st.obligation.Predicate.Trait()
	for _, c := range st.obligation.ParamEnv.CallerBounds.Slice() {
		b, ok := c.AsTrait()
		if !ok || b.Polarity != op.Polarity {
			continue
		}
		b = lazilyElaborateSizednessCandidate(s.tcx, st.obligation, b)
		if b.Def() != op.Def() {
			continue
		}
		if !ty.RelateRigidRigid.ArgsMayUnify(op.TraitRef.Args, b.TraitRef.Args) {
			continue
		}
		wc, overflow := s.whereClauseMayApply(st, b.TraitRef)
		if overflow {
			return errOverflowCanonical
		}
		if wc.MayApply() {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candParam, param: b})
		}
	}
	return nil
}

func (s *SelectionContext) assembleCoroutineCandidates(o *Obligation, cs *candidateSet) {
	selfTy := o.Predicate.Trait().SelfTy()
	switch {
	case selfTy.Kind() == ty.Coroutine && s.tcx.CoroutineKind(selfTy.DefId()).Tag == ty.PlainCoroutine:
		cs.vec = append(cs.vec, SelectionCandidate{kind: candCoroutine})
	case selfTy.IsTyVar():
		cs.ambiguous = true
	}
}

func (s *SelectionContext) assembleAsyncIteratorCandidates(o *Obligation, cs *candidateSet) {
	selfTy := o.Predicate.Trait().SelfTy()
	if selfTy.Kind() != ty.Coroutine {
		return
	}
	k := s.tcx.CoroutineKind(selfTy.DefId())
	if k.Tag != ty.DesugaredCoroutine || k.Desugaring != ty.DesugarAsyncGen {
		return
	}
	y := selfTy.CoroutineArgs().YieldTy()
	if y.Kind() != ty.Adt || y.Args().TypeAt(0).Kind() != ty.Adt {
		cs.ambiguous = true
		return
	}
	cs.vec = append(cs.vec, SelectionCandidate{kind: candAsyncIterator})
}

func (s *SelectionContext) assembleClosureCandidates(o *Obligation, cs *candidateSet) {
	tp := o.Predicate.Trait()
	kind, _ := s.tcx.FnTraitKind(tp.Def())
	selfTy := tp.SelfTy()
	switch selfTy.Kind() {
	case ty.Closure:
		isConst := s.tcx.IsConstFn(selfTy.DefId())
		if ck, ok := s.infcx.ClosureKind(selfTy); ok {
			if ck.Extends(kind) {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candClosure, isConst: isConst})
			}
		} else if kind == ty.ClosureFnOnce {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candClosure, isConst: isConst})
		} else {
			cs.ambiguous = true
		}
	case ty.CoroutineClosure:
		args := selfTy.CoroutineClosureArgs()
		isConst := s.tcx.IsConstFn(selfTy.DefId())
		if ck, ok := s.infcx.ClosureKind(selfTy); ok && !args.TupledUpvarsTy().IsTyVar() {
			if ck.Extends(kind) && !coroutineClosureHasSelfBorrows(s.infcx, args) {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candClosure, isConst: isConst})
			} else if kind == ty.ClosureFnOnce {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candClosure, isConst: isConst})
			}
		} else if kind == ty.ClosureFnOnce {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candClosure, isConst: isConst})
		} else {
			cs.ambiguous = true
		}
	case ty.Infer:
		if selfTy.IsTyVar() {
			cs.ambiguous = true
		}
	}
}

// coroutineClosureHasSelfBorrows is rustc CoroutineClosureArgs::
// has_self_borrows: whether the coroutine borrows from the closure's own
// captures (then the closure is not Fn/FnMut). rustc reads this from the
// closure-env region typeck puts into the by-ref captures type; regions are
// erased here, so the information is gone. Deliberate deviation: assuming
// valid input, a coroutine-closure whose closure kind permits Fn/FnMut
// implements them (a program that needs Fn/FnMut of a self-borrowing async
// closure is rejected by rustc), and only an erroneous by-ref captures type
// counts as self-borrowing.
func coroutineClosureHasSelfBorrows(infcx *infer.InferCtxt, args ty.CoroutineClosureArgs) bool {
	byRef := infcx.ShallowResolve(args.CoroutineCapturesByRefTy())
	switch byRef.Kind() {
	case ty.FnPtr:
		return false
	case ty.Error:
		return true
	}
	base.Bugf("traits: coroutine_captures_by_ref_ty is not a fn pointer: %v", byRef)
	return false
}

func (s *SelectionContext) assembleAsyncClosureCandidates(o *Obligation, cs *candidateSet) {
	tp := o.Predicate.Trait()
	goal, _ := s.tcx.AsyncFnTraitKind(tp.Def())
	selfTy := tp.SelfTy()
	switch selfTy.Kind() {
	case ty.CoroutineClosure:
		if ck, ok := selfTy.CoroutineClosureArgs().KindTy().ToOptClosureKind(); ok && !ck.Extends(goal) {
			return
		}
		k := s.tcx.CoroutineKind(s.tcx.CoroutineForClosure(selfTy.DefId()))
		if !k.IsCoroutine() {
			base.Bugf("traits: coroutine with no kind")
		}
		if k.Tag == ty.DesugaredCoroutine && k.Desugaring == ty.DesugarAsync {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candAsyncClosure})
		}
	case ty.Closure:
		if ck, ok := selfTy.ClosureArgs().KindTy().ToOptClosureKind(); ok && !ck.Extends(goal) {
			return
		}
		cs.vec = append(cs.vec, SelectionCandidate{kind: candAsyncClosure})
	case ty.FnPtr:
		if selfTy.FnSig().IsFnTraitCompatible() {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candAsyncClosure})
		}
	case ty.FnDef:
		if s.fnDefIsFnTraitCompatible(selfTy.DefId()) {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candAsyncClosure})
		}
	}
}

func (s *SelectionContext) fnDefIsFnTraitCompatible(def base.DefId) bool {
	return s.tcx.FnSig(def).IsFnTraitCompatible() && len(s.tcx.CodegenFnAttrs(def).TargetFeatures) == 0
}

func (s *SelectionContext) assembleAsyncFnKindHelperCandidates(o *Obligation, cs *candidateSet) {
	tp := o.Predicate.Trait()
	selfTy := tp.SelfTy()
	target := tp.TraitRef.Args.TypeAt(1)
	if !(selfTy.IsIntegral() || selfTy.IsTyVar()) {
		return
	}
	if !(target.IsIntegral() || selfTy.IsTyVar()) {
		return
	}
	if selfTy.Kind() == ty.Infer || target.Kind() == ty.Infer {
		return
	}
	ck, ok1 := selfTy.ToOptClosureKind()
	gk, ok2 := target.ToOptClosureKind()
	if ok1 && ok2 && ck.Extends(gk) {
		cs.vec = append(cs.vec, SelectionCandidate{kind: candAsyncFnKindHelper})
	}
}

func (s *SelectionContext) assembleFnPointerCandidates(o *Obligation, cs *candidateSet) {
	selfTy := o.Predicate.Trait().SelfTy()
	switch selfTy.Kind() {
	case ty.Infer:
		if selfTy.IsTyVar() {
			cs.ambiguous = true
		}
	case ty.FnPtr:
		if selfTy.FnSig().IsFnTraitCompatible() {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candFnPointer})
		}
	case ty.FnDef:
		if s.fnDefIsFnTraitCompatible(selfTy.DefId()) {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candFnPointer})
		}
	}
}

func (s *SelectionContext) assembleCandidatesFromImpls(o *Obligation, cs *candidateSet) {
	tp := o.Predicate.Trait()
	oargs := tp.TraitRef.Args
	s.tcx.ForEachRelevantImplIn(s.view(), tp.Def(), tp.SelfTy(), func(impl base.DefId) bool {
		h := s.tcx.ImplTraitHeader(impl)
		if !ty.RelateRigidInfer.ArgsMayUnify(oargs, h.TraitRef.Args) {
			return true
		}
		if s.tcx.Defaultness(impl).Default {
			return true
		}
		if s.rejectFnPtrImpls(impl, o, h.TraitRef.SelfTy()) {
			return true
		}
		s.infcx.Probe(func(infer.Snapshot) {
			if _, ok := s.matchImpl(impl, h, o); ok {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candImpl, impl: impl})
			}
		})
		return true
	})
}

// rejectFnPtrImpls rejects `impl<T: FnPtr> Trait for T` for self types
// that are definitely not fn pointers (rustc reject_fn_ptr_impls).
func (s *SelectionContext) rejectFnPtrImpls(impl base.DefId, o *Obligation, implSelf *ty.Ty) bool {
	if implSelf.Kind() != ty.Param {
		return false
	}
	fnPtrTrait, ok := s.tcx.LangItem(middle.LangItemFnPtrTrait)
	if !ok {
		return false
	}
	for _, sp := range s.tcx.PredicatesOf(impl).Predicates {
		pred, ok := sp.Pred.AsTrait()
		if !ok || pred.Def() != fnPtrTrait || pred.SelfTy() != implSelf {
			continue
		}
		selfTy := o.Predicate.Trait().SelfTy()
		switch selfTy.Kind() {
		case ty.FnPtr:
			return false
		case ty.Dynamic, ty.Alias, ty.Infer, ty.Param:
		default:
			return true
		}
		tp := o.Predicate.Trait()
		tp.TraitRef = ty.NewTraitRef(fnPtrTrait, ty.TypeArg(tp.SelfTy()))
		if r, overflow := s.EvaluateRootObligation(o.With(ty.NewTraitPredicate(tp))); !overflow && !r.MayApply() {
			return true
		}
	}
	return false
}

func (s *SelectionContext) assembleCandidatesFromAutoImpls(o *Obligation, cs *candidateSet) {
	tp := o.Predicate.Trait()
	selfTy := tp.SelfTy()
	def := tp.Def()
	if !s.tcx.TraitIsAuto(def) {
		return
	}
	checkImpls := func() {
		has := false
		s.tcx.ForEachRelevantImplIn(s.view(), def, selfTy, func(base.DefId) bool { has = true; return false })
		if !has {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candAutoImpl})
		}
	}
	switch selfTy.Kind() {
	case ty.Dynamic:
	case ty.Foreign:
		// is_implicit_trait without default traits: never.
	case ty.Param:
	case ty.Alias:
		switch selfTy.AliasKind() {
		case ty.Projection, ty.Inherent, ty.Free:
		case ty.Opaque:
			hasProj := false
			for _, c := range cs.vec {
				if c.kind == candProjection {
					hasProj = true
				}
			}
			if hasProj {
			} else if s.infcx.CanDefineOpaqueTy(selfTy.DefId()) {
				cs.ambiguous = true
			} else {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candAutoImpl})
			}
		}
	case ty.Infer:
		switch selfTy.InferTy().Kind {
		case ty.TyVar, ty.IntVar, ty.FloatVar:
			cs.ambiguous = true
		default:
			base.Bugf("traits: auto trait candidates of unexpected type %v", selfTy)
		}
	case ty.Coroutine:
		if s.tcx.IsLangItem(def, middle.LangItemUnpin) {
			if s.tcx.CoroutineKind(selfTy.DefId()).GetMovability() == ty.Movable {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
			}
		} else {
			// Deliberate deviation from rustc: auto traits other than
			// Unpin hold for coroutines without inspecting the interior
			// (rustc derives them from the witness types computed from
			// the coroutine's MIR). Inputs are valid programs, so such an
			// obligation never needs to fail, and type checking does not
			// depend on building other bodies' MIR.
			cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
		}
	case ty.CoroutineWitness:
		// Same deviation as for coroutines: auto traits hold for witnesses.
		cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
	case ty.Error:
		cs.vec = append(cs.vec, SelectionCandidate{kind: candAutoImpl})
	default:
		if s.tcx.TraitDef(def).Safety == ty.Unsafe && hasUnsafeFields(selfTy) {
			return
		}
		checkImpls()
	}
}

func hasUnsafeFields(t *ty.Ty) bool {
	if t.Kind() != ty.Adt {
		return false
	}
	for _, f := range t.AdtDef().AllFields() {
		if f.Safety == ty.Unsafe {
			return true
		}
	}
	return false
}

func (s *SelectionContext) assembleCandidatesFromObjectTy(o *Obligation, cs *candidateSet) {
	tp := o.Predicate.Trait()
	if s.isSizednessTrait(tp.Def()) {
		return
	}
	s.infcx.Probe(func(infer.Snapshot) {
		pred := resolve(s.infcx, o.Predicate).Trait()
		selfTy := pred.SelfTy()
		var principal ty.TraitRef
		switch {
		case selfTy.Kind() == ty.Dynamic:
			data := selfTy.Preds()
			for _, d := range data.AutoTraits() {
				if d == tp.Def() {
					cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltinObject})
					return
				}
			}
			p, ok := data.Principal()
			if !ok {
				return
			}
			principal = p.WithSelfTy(selfTy)
		case selfTy.IsTyVar():
			cs.ambiguous = true
			return
		default:
			return
		}
		for idx, up := range s.tcx.Supertraits(principal) {
			ok := infer.ProbeValue(s.infcx, func(infer.Snapshot) bool {
				_, _, ok := s.matchNormalizeTraitRef(o, pred.TraitRef, up)
				return ok
			})
			if ok {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candObject, idx: idx})
			}
		}
	})
}

func (s *SelectionContext) assembleCandidatesForUnsizing(o *Obligation, cs *candidateSet) {
	tp := o.Predicate.Trait()
	source := tp.SelfTy()
	target := tp.TraitRef.Args.TypeAt(1)
	switch {
	case source.Kind() == ty.Dynamic && target.Kind() == ty.Dynamic:
		aData, bData := source.Preds(), target.Preds()
		pa, aok := aData.PrincipalDefId()
		pb, bok := bData.PrincipalDefId()
		if (aok == bok && pa == pb) || !bok {
			aAuto := map[base.DefId]bool{}
			for _, d := range aData.AutoTraits() {
				aAuto[d] = true
			}
			if aok {
				for _, d := range s.tcx.SupertraitDefIds(pa) {
					if s.tcx.TraitIsAuto(d) {
						aAuto[d] = true
					}
				}
			}
			compatible := true
			for _, b := range bData.AutoTraits() {
				if !aAuto[b] {
					compatible = false
					break
				}
			}
			if compatible {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltinUnsize})
			}
		} else if aok && bok {
			principalA, _ := aData.Principal()
			srcTraitRef := principalA.WithSelfTy(source)
			for idx, up := range s.tcx.Supertraits(srcTraitRef) {
				s.infcx.Probe(func(infer.Snapshot) {
					if up.Def != pb {
						return
					}
					nested, ok, err := s.matchUpcastPrincipal(o, up, aData, bData)
					if err != nil {
						return
					}
					if !ok && nested == nil {
						cs.ambiguous = true
					}
					cs.vec = append(cs.vec, SelectionCandidate{kind: candTraitUpcastingUnsize, idx: idx})
				})
			}
		}
	case target.Kind() == ty.Dynamic:
		cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltinUnsize})
	case source.IsTyVar() || target.IsTyVar():
		cs.ambiguous = true
	case source.Kind() == ty.Array && target.Kind() == ty.Slice:
		cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltinUnsize})
	case source.Kind() == ty.Adt && target.Kind() == ty.Adt && source.AdtDef().IsStruct():
		if source.DefId() == target.DefId() {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltinUnsize})
		}
	}
}

func (s *SelectionContext) assembleCandidatesForTransmutability(o *Obligation, cs *candidateSet) {
	if o.Predicate.HasParam() {
		return
	}
	if o.Predicate.Flags()&ty.HasInfer != 0 || o.ParamEnv.Flags()&ty.HasInfer != 0 {
		cs.ambiguous = true
		return
	}
	cs.vec = append(cs.vec, SelectionCandidate{kind: candTransmutability})
}

func (s *SelectionContext) assembleCandidatesForTraitAlias(o *Obligation, cs *candidateSet) {
	if s.tcx.TraitIsAlias(o.Predicate.Trait().Def()) {
		cs.vec = append(cs.vec, SelectionCandidate{kind: candTraitAlias})
	}
}

func (s *SelectionContext) assembleBuiltinCopyCloneCandidate(selfTy *ty.Ty, cs *candidateSet) {
	switch selfTy.Kind() {
	case ty.FnDef, ty.FnPtr, ty.Error, ty.Tuple, ty.Pat:
		cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
	case ty.Coroutine:
		if s.shouldStallCoroutine(selfTy.DefId()) {
			cs.ambiguous = true
			return
		}
		if s.tcx.CoroutineKind(selfTy.DefId()).GetMovability() == ty.Movable && s.coroutineCloneEnabled(selfTy.DefId()) {
			if s.infcx.ShallowResolve(selfTy.CoroutineArgs().TupledUpvarsTy()).IsTyVar() {
				cs.ambiguous = true
			} else {
				cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
			}
		}
	case ty.Closure:
		if s.infcx.ShallowResolve(selfTy.ClosureArgs().TupledUpvarsTy()).IsTyVar() {
			cs.ambiguous = true
		} else {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
		}
	case ty.CoroutineClosure:
		if s.infcx.ShallowResolve(selfTy.CoroutineClosureArgs().TupledUpvarsTy()).IsTyVar() {
			cs.ambiguous = true
		} else {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
		}
	case ty.CoroutineWitness:
		cs.vec = append(cs.vec, SelectionCandidate{kind: candSized})
	case ty.Infer:
		switch selfTy.InferTy().Kind {
		case ty.TyVar:
			cs.ambiguous = true
		case ty.IntVar, ty.FloatVar:
		default:
			base.Bugf("traits: builtin bounds of unexpected type %v", selfTy)
		}
	}
}

func (s *SelectionContext) assembleBuiltinSizedCandidate(selfTy *ty.Ty, cs *candidateSet, kind middle.SizedTraitKind) {
	switch selfTy.Kind() {
	case ty.Uint, ty.Int, ty.Bool, ty.Float, ty.FnDef, ty.FnPtr, ty.RawPtr, ty.Char, ty.Ref, ty.Array,
		ty.Closure, ty.CoroutineClosure, ty.Never, ty.Error, ty.CoroutineWitness, ty.Tuple, ty.Pat, ty.Adt:
		cs.vec = append(cs.vec, SelectionCandidate{kind: candSized})
	case ty.Coroutine:
		if s.shouldStallCoroutine(selfTy.DefId()) {
			cs.ambiguous = true
		} else {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candSized})
		}
	case ty.Str, ty.Slice, ty.Dynamic:
		if kind == middle.MetaSizedTrait {
			cs.vec = append(cs.vec, SelectionCandidate{kind: candSized})
		}
	case ty.Infer:
		switch selfTy.InferTy().Kind {
		case ty.IntVar, ty.FloatVar:
			cs.vec = append(cs.vec, SelectionCandidate{kind: candSized})
		case ty.TyVar:
			cs.ambiguous = true
		default:
			base.Bugf("traits: builtin bounds of unexpected type %v", selfTy)
		}
	}
}

func (s *SelectionContext) assembleCandidateForTuple(o *Obligation, cs *candidateSet) {
	selfTy := s.infcx.ShallowResolve(o.Predicate.Trait().SelfTy())
	switch {
	case selfTy.Kind() == ty.Tuple:
		cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
	case selfTy.IsTyVar():
		cs.ambiguous = true
	}
}

func (s *SelectionContext) assembleCandidatesForFnPtrTrait(o *Obligation, cs *candidateSet) {
	selfTy := resolve(s.infcx, o.Predicate.Trait().SelfTy())
	switch selfTy.Kind() {
	case ty.FnPtr:
		cs.vec = append(cs.vec, SelectionCandidate{kind: candBuiltin})
	case ty.Infer:
		if k := selfTy.InferTy().Kind; k == ty.TyVar || k == ty.FreshTy {
			cs.ambiguous = true
		}
	}
}

func (s *SelectionContext) assembleCandidatesForBikeshedGuaranteedNoDrop(o *Obligation, cs *candidateSet) {
	selfTy := o.Predicate.Trait().SelfTy()
	if selfTy.Kind() == ty.Infer {
		if k := selfTy.InferTy().Kind; k != ty.IntVar && k != ty.FloatVar {
			cs.ambiguous = true
			return
		}
	}
	cs.vec = append(cs.vec, SelectionCandidate{kind: candBikeshedGuaranteedNoDrop})
}

func (s *SelectionContext) assembleCandidatesForTryAsDyn(o *Obligation, cs *candidateSet) {
	selfTy := o.Predicate.Trait().SelfTy()
	switch selfTy.Kind() {
	case ty.Dynamic:
		for _, b := range selfTy.Preds().Slice() {
			if b.Kind == ty.ExProjection {
				return
			}
		}
		cs.vec = append(cs.vec, SelectionCandidate{kind: candTryAsDyn})
	case ty.Infer:
		if k := selfTy.InferTy().Kind; k == ty.TyVar || isFreshKind(k) {
			cs.ambiguous = true
		}
	}
}

func (s *SelectionContext) assembleCandidatesForFieldTrait(o *Obligation, cs *candidateSet) {
	selfTy := o.Predicate.Trait().SelfTy()
	if selfTy.Kind() == ty.Adt && selfTy.AdtDef().Flags&ty.AdtIsFieldRepresentingType != 0 {
		base.Unsupportedf(o.Cause.Span, "builtin impls of the `Field` trait (field representing types)")
	}
}

// coroutineCloneEnabled reports `#![feature(coroutine_clone)]` in the
// crate defining the coroutine.
func (s *SelectionContext) coroutineCloneEnabled(def base.DefId) bool {
	return s.tcx.CrateFeatures(def.Krate).Enabled("coroutine_clone")
}
