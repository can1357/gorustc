package traits

import (
	"errors"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_trait_selection/src/traits/project.rs.

type projectionCandidateKind uint8

const (
	projCandParamEnv projectionCandidateKind = iota
	projCandTraitDef
	projCandObject
	projCandSelect
)

type projectionCandidate struct {
	kind projectionCandidateKind
	pred ty.ProjectionPredicate
	sel  *ImplSource
}

func (a projectionCandidate) equal(b projectionCandidate) bool {
	if a.kind != b.kind {
		return false
	}
	if a.kind == projCandSelect {
		return a.sel == b.sel
	}
	return a.pred == b.pred
}

type projCandSetKind uint8

const (
	projSetNone projCandSetKind = iota
	projSetSingle
	projSetAmbiguous
	projSetError
)

type projectionCandidateSet struct {
	kind projCandSetKind
	cand projectionCandidate
	err  *SelectionError
}

func (c *projectionCandidateSet) markAmbiguous()              { c.kind = projSetAmbiguous }
func (c *projectionCandidateSet) markError(e *SelectionError) { c.kind, c.err = projSetError, e }

// pushCandidate implements rustc's preference: where clauses beat other
// candidates; two different candidates are ambiguous. It reports whether
// the candidate was recorded.
func (c *projectionCandidateSet) pushCandidate(cand projectionCandidate) bool {
	switch c.kind {
	case projSetNone:
		c.kind, c.cand = projSetSingle, cand
		return true
	case projSetSingle:
		if c.cand.equal(cand) {
			return false
		}
		switch {
		case c.cand.kind == projCandParamEnv && cand.kind == projCandParamEnv:
		case c.cand.kind == projCandParamEnv:
			return false
		case cand.kind == projCandParamEnv:
			base.Bugf("traits: should never prefer non-param-env candidates over param-env candidates")
		}
		c.kind = projSetAmbiguous
		return false
	}
	return false
}

type projectResultKind uint8

const (
	projectHolds projectResultKind = iota
	projectFailedNormalization
	projectRecursive
	projectMismatched
)

type projectAndUnifyResult struct {
	kind        projectResultKind
	obligations PredicateObligations
}

var errMismatchedProjection = errors.New("mismatched projection types")

// polyProjectAndUnifyTerm processes a projection predicate obligation:
// normalizes its alias and unifies the result with the term (rustc
// poly_project_and_unify_term).
func polyProjectAndUnifyTerm(s *SelectionContext, o Obligation) projectAndUnifyResult {
	r, err := infer.CommitIfOkValue(s.infcx, func(infer.Snapshot) (projectAndUnifyResult, error) {
		r := projectAndUnifyTerm(s, o)
		if r.kind == projectMismatched {
			return r, errMismatchedProjection
		}
		return r, nil
	})
	if err != nil {
		return projectAndUnifyResult{kind: projectMismatched}
	}
	return r
}

func projectAndUnifyTerm(s *SelectionContext, o Obligation) projectAndUnifyResult {
	pp := o.Predicate.Projection()
	var obls PredicateObligations
	normalized, ok, inProgress := optNormalizeProjectionTerm(s, o.ParamEnv, pp.Alias, o.Cause, o.RecursionDepth, &obls)
	if inProgress {
		return projectAndUnifyResult{kind: projectRecursive}
	}
	if !ok {
		return projectAndUnifyResult{kind: projectFailedNormalization}
	}
	actual := infer.ReplaceOpaqueTypesWithInferenceVars(s.infcx, pp.Term, o.Cause.BodyID, o.Cause.Span, o.ParamEnv)
	obls = append(obls, actual.Obligations...)
	more, eqOk := eqTerms(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, normalized, actual.Value)
	if !eqOk {
		return projectAndUnifyResult{kind: projectMismatched}
	}
	return projectAndUnifyResult{kind: projectHolds, obligations: append(obls, more...)}
}

// normalizeProjectionTerm normalizes a projection, or replaces it by an
// inference variable with a projection obligation if it cannot be
// normalized yet (rustc normalize_projection_term).
func normalizeProjectionTerm(s *SelectionContext, env ty.ParamEnv, alias ty.AliasTerm, cause ObligationCause, depth int, obls *PredicateObligations) ty.Term {
	t, ok, inProgress := optNormalizeProjectionTerm(s, env, alias, cause, depth, obls)
	if ok && !inProgress {
		return t
	}
	return projectionTermToInfer(s.infcx, env, alias, cause, depth+1, obls)
}

// projectionTermToInfer returns a fresh variable constrained to be the
// alias (rustc projection_term_to_infer).
func projectionTermToInfer(infcx *infer.InferCtxt, env ty.ParamEnv, alias ty.AliasTerm, cause ObligationCause, depth int, obls *PredicateObligations) ty.Term {
	v := infcx.NextTermVarOfAliasKind(alias, cause.Span)
	*obls = append(*obls, infer.ObligationWithDepth(cause, depth, env, ty.NewProjectionPredicate(ty.ProjectionPredicate{Alias: alias, Term: v})))
	return v
}

// optNormalizeProjectionTerm normalizes a projection through the
// projection cache: ok=false means ambiguity; inProgress means the
// projection is being normalized further up the stack (rustc
// opt_normalize_projection_term).
func optNormalizeProjectionTerm(s *SelectionContext, env ty.ParamEnv, alias ty.AliasTerm, cause ObligationCause, depth int, obls *PredicateObligations) (term ty.Term, ok, inProgress bool) {
	infcx := s.infcx
	alias = resolve(infcx, alias)
	key := infer.ProjectionCacheKey{Term: alias, ParamEnv: env}
	pc := infcx.ProjectionCache()
	if e, started := pc.TryStart(key); !started {
		switch e.Kind {
		case infer.ProjectionAmbiguous:
			return ty.Term{}, false, false
		case infer.ProjectionInProgress:
			pc.Recur(key)
			return ty.Term{}, false, true
		case infer.ProjectionRecur:
			return ty.Term{}, false, true
		case infer.ProjectionNormalizedTerm:
			*obls = append(*obls, e.Term.Obligations...)
			return e.Term.Value, true, false
		case infer.ProjectionError:
			r := normalizeToError(s, env, alias, cause, depth)
			*obls = append(*obls, r.Obligations...)
			return r.Value, true, false
		}
	}
	o := infer.ObligationWithDepth(cause, depth, env, nil)
	res, err := project(s, &o, alias)
	switch {
	case err == nil && res.progress:
		projected := resolve(infcx, res.term)
		result := Normalized[ty.Term]{Value: projected, Obligations: res.obligations}
		if projected.Flags()&ty.HasAlias != 0 {
			result.Value = normalizeWithDepthTo(s, env, cause, depth+1, projected, &result.Obligations)
		}
		result.Obligations = dedupObligations(result.Obligations)
		pc.InsertTerm(key, result)
		*obls = append(*obls, result.Obligations...)
		return result.Value, true, false
	case err == nil:
		pc.InsertTerm(key, Normalized[ty.Term]{Value: res.term})
		return res.term, true, false
	case err.tooManyCandidates:
		pc.Ambiguous(key)
		return ty.Term{}, false, false
	}
	pc.Error(key)
	r := normalizeToError(s, env, alias, cause, depth)
	*obls = append(*obls, r.Obligations...)
	return r.Value, true, false
}

func dedupObligations(obls PredicateObligations) PredicateObligations {
	if len(obls) < 2 {
		return obls
	}
	seen := make(map[infer.ObligationKey]bool, len(obls))
	out := obls[:0]
	for _, o := range obls {
		k := o.Key()
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, o)
	}
	return out
}

// normalizeToError returns a fresh variable with an obligation that the
// trait holds, so that the error is reported there (rustc
// normalize_to_error).
func normalizeToError(s *SelectionContext, env ty.ParamEnv, alias ty.AliasTerm, cause ObligationCause, depth int) Normalized[ty.Term] {
	tr := alias.TraitRef(s.tcx)
	v := s.infcx.NextTermVarOfAliasKind(alias, cause.Span)
	return Normalized[ty.Term]{Value: v, Obligations: PredicateObligations{infer.ObligationWithDepth(cause, depth, env, tr.ToPredicate())}}
}

func pushConstArgHasTypeObligation(tcx *middle.Ctxt, obls *PredicateObligations, cause ObligationCause, depth int, env ty.ParamEnv, term ty.Term, def base.DefId, args ty.GenericArgs) {
	if c := term.Const(); c != nil {
		want := ty.Instantiate(tcx.TypeOf(def), args)
		*obls = append(*obls, infer.ObligationWithDepth(cause, depth, env, ty.NewConstArgHasType(c, want)))
	}
}

// NormalizeInherentProjection normalizes an inherent associated type
// (rustc normalize_inherent_projection).
func NormalizeInherentProjection(s *SelectionContext, env ty.ParamEnv, alias ty.AliasTerm, cause ObligationCause, depth int, obls *PredicateObligations) ty.Term {
	tcx := s.tcx
	if !withinRecursionLimit(depth) {
		base.Unsupportedf(cause.Span, "overflow normalizing inherent associated type %v", alias.ToTerm())
	}
	args := computeInherentAssocTermArgs(s, env, alias, cause, depth, obls)
	for _, sp := range tcx.PredicatesOf(alias.Def).Instantiate(tcx, args) {
		clause := normalizeWithDepthTo(s, env, cause, depth+1, sp.Pred, obls)
		nc := infer.NewCause(cause.Span, cause.BodyID, &infer.ObligationCauseCode{Kind: infer.CauseWhereClause, Def: alias.Def, Span: sp.Span})
		*obls = append(*obls, infer.ObligationWithDepth(nc, depth+1, env, clause))
	}
	if !alias.Kind.IsType() {
		base.Unsupportedf(cause.Span, "normalizing inherent associated consts in the type system (min_generic_const_args)")
	}
	term := ty.TypeTerm(ty.Instantiate(tcx.TypeOf(alias.Def), args))
	term = resolve(s.infcx, term)
	term = normalizeWithDepthTo(s, env, cause, depth+1, term, obls)
	pushConstArgHasTypeObligation(tcx, obls, cause, depth+1, env, term, alias.Def, args)
	return term
}

// computeInherentAssocTermArgs matches the inherent impl's self type with
// the alias's self type and returns the item's arguments in terms of the
// impl (rustc compute_inherent_assoc_term_args).
func computeInherentAssocTermArgs(s *SelectionContext, env ty.ParamEnv, alias ty.AliasTerm, cause ObligationCause, depth int, obls *PredicateObligations) ty.GenericArgs {
	tcx := s.tcx
	impl := tcx.Parent(alias.Def)
	implArgs := s.infcx.FreshArgsForItem(cause.Span, impl)
	implTy := normalizeWithDepthTo(s, env, cause, depth+1, ty.Instantiate(tcx.TypeOf(impl), implArgs), obls)
	selfTy := normalizeWithDepthTo(s, env, cause, depth+1, alias.SelfTy(), obls)
	more, ok := eqTys(s.infcx, cause, env, infer.DefineOpaqueTypesYes, implTy, selfTy)
	if !ok {
		base.Bugf("traits: %v was equal to %v during selection but now it is not", selfTy, implTy)
	}
	*obls = append(*obls, more...)
	// rebase_inherent_args_onto_impl: replace the self type by the impl's
	// arguments.
	return implArgs.Concat(alias.Args.Suffix(1))
}

type projected struct {
	progress    bool
	term        ty.Term
	obligations PredicateObligations
}

type projectionError struct {
	tooManyCandidates bool
	sel               *SelectionError
}

func errorTermFor(alias ty.AliasTerm) ty.Term {
	if alias.Kind.IsType() {
		return ty.TypeTerm(ty.Types.Error)
	}
	return ty.ConstTerm(ty.ErrorConst)
}

// project computes the candidates for projecting alias and confirms the
// single one (rustc project).
func project(s *SelectionContext, o *Obligation, alias ty.AliasTerm) (projected, *projectionError) {
	if !withinRecursionLimit(o.RecursionDepth) {
		return projected{}, &projectionError{sel: errOverflowCanonical}
	}
	if alias.Flags()&ty.HasError != 0 {
		return projected{progress: true, term: errorTermFor(alias)}, nil
	}
	selfTy := s.infcx.ShallowResolve(alias.SelfTy())
	if selfTy.Kind() == ty.Dynamic {
		if p, ok := selfTy.Preds().PrincipalDefId(); ok && !s.tcx.IsDynCompatible(p) {
			return projected{progress: true, term: errorTermFor(alias)}, nil
		}
	}
	var cs projectionCandidateSet
	s.assembleProjCandidatesFromParamEnv(o, alias, &cs)
	s.assembleProjCandidatesFromTraitDef(o, alias, &cs)
	s.assembleProjCandidatesFromObjectTy(o, alias, &cs)
	if !(cs.kind == projSetSingle && cs.cand.kind == projCandObject) {
		s.assembleProjCandidatesFromImpls(o, alias, &cs)
	}
	switch cs.kind {
	case projSetSingle:
		return s.confirmProjCandidate(o, alias, cs.cand)
	case projSetNone:
		return projected{term: alias.ToTerm()}, nil
	case projSetError:
		return projected{}, &projectionError{sel: cs.err}
	}
	return projected{}, &projectionError{tooManyCandidates: true}
}

func (s *SelectionContext) assembleProjCandidatesFromParamEnv(o *Obligation, alias ty.AliasTerm, cs *projectionCandidateSet) {
	s.assembleProjCandidatesFromClauses(o, alias, cs, projCandParamEnv, o.ParamEnv.CallerBounds.Slice(), false)
}

func (s *SelectionContext) assembleProjCandidatesFromTraitDef(o *Obligation, alias ty.AliasTerm, cs *projectionCandidateSet) {
	ambiguous := false
	s.forEachItemBound(alias.SelfTy(), func(clause *ty.Predicate, _ int, _ aliasBoundKind) bool {
		pp, ok := clause.AsProjection()
		if !ok || pp.Alias.Def != alias.Def {
			return false
		}
		m := infer.ProbeValue(s.infcx, func(infer.Snapshot) projectionMatch {
			return s.matchProjectionProjections(o, alias, pp, true)
		})
		switch m {
		case projMatchYes:
			cs.pushCandidate(projectionCandidate{kind: projCandTraitDef, pred: pp})
			if alias.Flags()&ty.HasInfer == 0 {
				return true
			}
		case projMatchAmbiguous:
			cs.markAmbiguous()
		}
		return false
	}, func() { ambiguous = true })
	if ambiguous {
		cs.markAmbiguous()
	}
}

func (s *SelectionContext) assembleProjCandidatesFromObjectTy(o *Obligation, alias ty.AliasTerm, cs *projectionCandidateSet) {
	objectTy := s.infcx.ShallowResolve(alias.SelfTy())
	switch {
	case objectTy.Kind() == ty.Dynamic:
	case objectTy.IsTyVar():
		cs.markAmbiguous()
		return
	default:
		return
	}
	data := objectTy.Preds()
	if p, ok := data.PrincipalDefId(); ok && !s.tcx.IsDynCompatible(p) {
		return
	}
	var preds []*ty.Predicate
	for _, b := range data.ProjectionBounds() {
		if b.Def == alias.Def {
			preds = append(preds, ty.NewProjectionPredicate(b.WithSelfTy(objectTy)))
		}
	}
	s.assembleProjCandidatesFromClauses(o, alias, cs, projCandObject, preds, false)
}

func (s *SelectionContext) assembleProjCandidatesFromClauses(o *Obligation, alias ty.AliasTerm, cs *projectionCandidateSet, kind projectionCandidateKind, clauses []*ty.Predicate, potentiallyUnnormalized bool) {
	for _, c := range clauses {
		pp, ok := c.AsProjection()
		if !ok || pp.Alias.Def != alias.Def {
			continue
		}
		if !ty.RelateRigidRigid.ArgsMayUnify(alias.Args, pp.Alias.Args) {
			continue
		}
		m := infer.ProbeValue(s.infcx, func(infer.Snapshot) projectionMatch {
			return s.matchProjectionProjections(o, alias, pp, potentiallyUnnormalized)
		})
		switch m {
		case projMatchYes:
			cs.pushCandidate(projectionCandidate{kind: kind, pred: pp})
			if potentiallyUnnormalized && alias.Flags()&ty.HasInfer == 0 {
				return
			}
		case projMatchAmbiguous:
			cs.markAmbiguous()
		}
	}
}

var errNotEligible = errors.New("not eligible")

func (s *SelectionContext) assembleProjCandidatesFromImpls(o *Obligation, alias ty.AliasTerm, cs *projectionCandidateSet) {
	tcx := s.tcx
	traitRef := alias.TraitRef(tcx)
	traitOb := o.With(traitRef.ToPredicate())
	_ = s.infcx.CommitIfOk(func(infer.Snapshot) error {
		src, err := s.Select(traitOb)
		if err != nil {
			cs.markError(err)
			return errNotEligible
		}
		if src == nil {
			cs.markAmbiguous()
			return errNotEligible
		}
		eligible := false
		switch src.Kind {
		case middle.ImplSourceUserDefined:
			ld := tcx.AssocDef(src.Impl, alias.Def)
			switch {
			case ld.Item == nil || ld.IsFinal():
				eligible = true
			default:
				switch s.typingMode().Kind {
				case ty.TypingPostAnalysis, ty.TypingCodegen:
					eligible = resolve(s.infcx, traitRef).Flags()&ty.StillFurtherSpecializable == 0
				}
			}
		case middle.ImplSourceBuiltin:
			switch src.Builtin.Kind {
			case middle.BuiltinMisc, middle.BuiltinTrivial:
				eligible = s.builtinProjectionEligible(o, alias, traitRef, cs)
			case middle.BuiltinTraitUpcasting:
				return errNotEligible
			}
		}
		if eligible && cs.pushCandidate(projectionCandidate{kind: projCandSelect, sel: src}) {
			return nil
		}
		return errNotEligible
	})
}

func (s *SelectionContext) builtinProjectionEligible(o *Obligation, alias ty.AliasTerm, traitRef ty.TraitRef, cs *projectionCandidateSet) bool {
	tcx := s.tcx
	selfTy := s.infcx.ShallowResolve(alias.SelfTy())
	l, _ := tcx.AsLangItem(traitRef.Def)
	switch l {
	case middle.LangItemCoroutine, middle.LangItemFuture, middle.LangItemIterator, middle.LangItemAsyncIterator,
		middle.LangItemField, middle.LangItemFn, middle.LangItemFnMut, middle.LangItemFnOnce,
		middle.LangItemAsyncFn, middle.LangItemAsyncFnMut, middle.LangItemAsyncFnOnce:
		return true
	case middle.LangItemAsyncFnKindHelper:
		a := alias.Args
		if a.TypeAt(0).IsTyVar() || a.TypeAt(3).IsTyVar() || a.TypeAt(4).IsTyVar() {
			cs.markAmbiguous()
			return true
		}
		_, ok0 := optClosureKind(a.TypeAt(0))
		_, ok1 := optClosureKind(a.TypeAt(1))
		return ok0 && ok1
	case middle.LangItemDiscriminantKind:
		switch selfTy.Kind() {
		case ty.Param, ty.Alias, ty.Error:
			return false
		case ty.Infer:
			k := selfTy.InferTy().Kind
			return k == ty.IntVar || k == ty.FloatVar
		}
		return true
	case middle.LangItemPointeeTrait:
		tail := structTailRaw(tcx, selfTy, func(t *ty.Ty) *ty.Ty {
			var ignored PredicateObligations
			return normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, t, &ignored)
		})
		switch tail.Kind() {
		case ty.Param, ty.Alias:
			if selfTy != tail {
				return true
			}
			sized := tcx.RequireLangItem(middle.LangItemSized, o.Cause.Span)
			if predicateMustHoldModuloRegions(s.infcx, o.With(ty.NewTraitRef(sized, ty.TypeArg(selfTy)).ToPredicate())) {
				return true
			}
			return false
		case ty.Infer:
			if k := tail.InferTy().Kind; k == ty.IntVar || k == ty.FloatVar {
				return true
			}
			if tail.HasInfer() {
				cs.markAmbiguous()
			}
			return false
		}
		return true
	}
	if tcx.TraitIsAuto(traitRef.Def) {
		return false
	}
	base.Bugf("traits: unexpected builtin trait with associated type: %v", traitRef)
	return false
}

// optClosureKind decodes a closure kind type, false for parameters and
// variables.
func optClosureKind(t *ty.Ty) (ty.ClosureKind, bool) {
	switch t.Kind() {
	case ty.Int, ty.Error:
		return t.ToOptClosureKind()
	}
	return 0, false
}

// structTailRaw returns the last field type of nested structs and tuples
// (rustc struct_tail_raw).
func structTailRaw(tcx *middle.Ctxt, t *ty.Ty, normalize func(*ty.Ty) *ty.Ty) *ty.Ty {
	for i := 0; ; i++ {
		if !withinRecursionLimit(i) {
			base.Unsupportedf(base.Span{}, "recursion limit reached computing the struct tail of %v", t)
		}
		switch t.Kind() {
		case ty.Adt:
			a := t.AdtDef()
			if !a.IsStruct() {
				return t
			}
			fs := a.NonEnumVariant().Fields
			if len(fs) == 0 {
				return t
			}
			t = normalize(ty.Instantiate(tcx.TypeOf(fs[len(fs)-1].Did), t.Args()))
		case ty.Tuple:
			f := t.TupleFields()
			if f.Len() == 0 {
				return t
			}
			t = f.At(f.Len() - 1)
		case ty.Pat:
			t = t.Elem()
		default:
			return t
		}
	}
}

func (s *SelectionContext) confirmProjCandidate(o *Obligation, alias ty.AliasTerm, c projectionCandidate) (projected, *projectionError) {
	switch c.kind {
	case projCandParamEnv, projCandObject:
		return s.confirmParamEnvCandidate(o, alias, c.pred, false), nil
	case projCandTraitDef:
		return s.confirmParamEnvCandidate(o, alias, c.pred, true), nil
	}
	return s.confirmSelectCandidate(o, alias, c.sel)
}

func (s *SelectionContext) confirmSelectCandidate(o *Obligation, alias ty.AliasTerm, src *ImplSource) (projected, *projectionError) {
	tcx := s.tcx
	switch {
	case src.Kind == middle.ImplSourceUserDefined:
		return s.confirmImplProjCandidate(o, alias, src), nil
	case src.Kind == middle.ImplSourceBuiltin && (src.Builtin.Kind == middle.BuiltinMisc || src.Builtin.Kind == middle.BuiltinTrivial):
		trait := alias.TraitDefId(tcx)
		var p projected
		l, _ := tcx.AsLangItem(trait)
		switch {
		case l == middle.LangItemCoroutine:
			p = s.confirmCoroutineProj(o, alias, src.Nested)
		case l == middle.LangItemFuture || l == middle.LangItemIterator || l == middle.LangItemAsyncIterator:
			p = s.confirmFutureOrIteratorProj(o, alias, l, src.Nested)
		case l == middle.LangItemFn || l == middle.LangItemFnMut || l == middle.LangItemFnOnce:
			st := alias.SelfTy()
			if st.Kind() == ty.Closure || st.Kind() == ty.CoroutineClosure {
				p = s.confirmClosureProj(o, alias, src.Nested)
			} else {
				p = s.confirmFnPointerProj(o, alias, src.Nested)
			}
		case l == middle.LangItemAsyncFn || l == middle.LangItemAsyncFnMut || l == middle.LangItemAsyncFnOnce:
			p = s.confirmAsyncClosureProj(o, alias, src.Nested)
		case l == middle.LangItemAsyncFnKindHelper:
			p = s.confirmAsyncFnKindHelperProj(o, alias, src.Nested)
		default:
			p = s.confirmBuiltinProj(o, alias, src.Nested)
		}
		return p, nil
	}
	base.Bugf("traits: cannot project an associated type from %v", src.Kind)
	return projected{}, nil
}

func (s *SelectionContext) confirmCoroutineProj(o *Obligation, alias ty.AliasTerm, nested PredicateObligations) projected {
	tcx := s.tcx
	selfTy := s.infcx.ShallowResolve(alias.SelfTy())
	var obls PredicateObligations
	sig := normalizeGenSig(s, o, selfTy.CoroutineArgs().Sig(), &obls)
	coroutine := tcx.RequireLangItem(middle.LangItemCoroutine, o.Cause.Span)
	tr, yieldTy, returnTy := coroutineTraitRefAndOutputs(coroutine, alias.SelfTy(), sig)
	var t *ty.Ty
	switch {
	case tcx.IsLangItem(alias.Def, middle.LangItemCoroutineReturn):
		t = returnTy
	case tcx.IsLangItem(alias.Def, middle.LangItemCoroutineYield):
		t = yieldTy
	default:
		base.Bugf("traits: unexpected associated type of Coroutine: %v", alias.Def)
	}
	pred := ty.ProjectionPredicate{Alias: ty.AliasTerm{Kind: alias.Kind, Def: alias.Def, Args: tr.Args}, Term: ty.TypeTerm(t)}
	p := s.confirmParamEnvCandidate(o, alias, pred, false)
	p.obligations = append(append(p.obligations, nested...), obls...)
	return p
}

func normalizeGenSig(s *SelectionContext, o *Obligation, sig ty.GenSig, obls *PredicateObligations) ty.GenSig {
	n := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, ty.NewTup(sig.ResumeTy, sig.YieldTy, sig.ReturnTy), obls)
	f := n.TupleFields()
	return ty.GenSig{ResumeTy: f.At(0), YieldTy: f.At(1), ReturnTy: f.At(2)}
}

func (s *SelectionContext) confirmFutureOrIteratorProj(o *Obligation, alias ty.AliasTerm, l middle.LangItem, nested PredicateObligations) projected {
	tcx := s.tcx
	selfTy := s.infcx.ShallowResolve(alias.SelfTy())
	var obls PredicateObligations
	sig := normalizeGenSig(s, o, selfTy.CoroutineArgs().Sig(), &obls)
	trait := tcx.RequireLangItem(l, o.Cause.Span)
	var tr ty.TraitRef
	var t *ty.Ty
	switch l {
	case middle.LangItemFuture:
		tr, t = FutureTraitRefAndOutputs(trait, alias.SelfTy(), sig)
	case middle.LangItemIterator:
		tr, t = IteratorTraitRefAndOutputs(trait, alias.SelfTy(), sig)
	default:
		var y *ty.Ty
		tr, y = IteratorTraitRefAndOutputs(trait, alias.SelfTy(), sig)
		if y.Kind() != ty.Adt || y.Args().TypeAt(0).Kind() != ty.Adt {
			base.Bugf("traits: async iterator yield type %v is not Poll<Option<T>>", y)
		}
		t = y.Args().TypeAt(0).Args().TypeAt(0)
	}
	pred := ty.ProjectionPredicate{Alias: ty.AliasTerm{Kind: alias.Kind, Def: alias.Def, Args: tr.Args}, Term: ty.TypeTerm(t)}
	p := s.confirmParamEnvCandidate(o, alias, pred, false)
	p.obligations = append(append(p.obligations, nested...), obls...)
	return p
}

func (s *SelectionContext) confirmBuiltinProj(o *Obligation, alias ty.AliasTerm, data PredicateObligations) projected {
	tcx := s.tcx
	selfTy := alias.SelfTy()
	trait := tcx.Parent(alias.Def)
	var term *ty.Ty
	var obls PredicateObligations
	switch {
	case tcx.IsLangItem(trait, middle.LangItemDiscriminantKind):
		term = discriminantTy(tcx, selfTy)
	case tcx.IsLangItem(trait, middle.LangItemPointeeTrait):
		normalize := func(t *ty.Ty) *ty.Ty {
			return normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, t, &obls)
		}
		md, tail, ok := ptrMetadataTyOrTail(tcx, selfTy, normalize)
		if ok {
			term = md
		} else if tail == selfTy {
			sized := tcx.RequireLangItem(middle.LangItemSized, o.Cause.Span)
			obls = append(obls, o.With(ty.NewTraitRef(sized, ty.TypeArg(selfTy)).ToPredicate()))
			term = ty.Types.Unit
		} else {
			term = ty.NewProjection(alias.Def, ty.NewArgs(ty.TypeArg(tail)))
		}
	case tcx.IsLangItem(trait, middle.LangItemField):
		base.Unsupportedf(o.Cause.Span, "projections of the `Field` trait (field representing types)")
	default:
		base.Bugf("traits: unexpected builtin trait with associated type: %v", alias.Def)
	}
	pred := ty.ProjectionPredicate{Alias: ty.AliasTerm{Kind: ty.ProjectionTy, Def: alias.Def, Args: ty.NewArgs(ty.TypeArg(selfTy))}, Term: ty.TypeTerm(term)}
	p := s.confirmParamEnvCandidate(o, alias, pred, false)
	p.obligations = append(append(p.obligations, obls...), data...)
	return p
}

// discriminantTy is rustc Ty::discriminant_ty.
func discriminantTy(tcx *middle.Ctxt, t *ty.Ty) *ty.Ty {
	switch t.Kind() {
	case ty.Pat:
		return discriminantTy(tcx, t.Elem())
	case ty.Param, ty.Alias:
		return discriminantProjection(tcx, t)
	case ty.Infer:
		if t.IsTyVar() {
			return discriminantProjection(tcx, t)
		}
		// Integer and float variables are never enums (rustc
		// discriminant_ty).
		return ty.Types.U8
	}
	d, _ := t.DiscriminantTyShallow()
	return d
}

func discriminantProjection(tcx *middle.Ctxt, t *ty.Ty) *ty.Ty {
	items := tcx.AssociatedItemDefIds(tcx.RequireLangItem(middle.LangItemDiscriminantKind, base.Span{}))
	return ty.NewProjection(items[0], ty.NewArgs(ty.TypeArg(t)))
}

// ptrMetadataTyOrTail is rustc Ty::ptr_metadata_ty_or_tail: the metadata
// type, or the tail whose metadata it equals.
func ptrMetadataTyOrTail(tcx *middle.Ctxt, t *ty.Ty, normalize func(*ty.Ty) *ty.Ty) (md, tail *ty.Ty, ok bool) {
	tail = structTailRaw(tcx, t, normalize)
	switch tail.Kind() {
	case ty.Uint, ty.Int, ty.Bool, ty.Float, ty.FnDef, ty.FnPtr, ty.RawPtr, ty.Char, ty.Ref, ty.Coroutine,
		ty.CoroutineWitness, ty.Array, ty.Closure, ty.CoroutineClosure, ty.Never, ty.Error, ty.Foreign, ty.Adt, ty.Tuple:
		return ty.Types.Unit, nil, true
	case ty.Str, ty.Slice:
		return ty.Types.Usize, nil, true
	case ty.Dynamic:
		dm := tcx.RequireLangItem(middle.LangItemDynMetadata, base.Span{})
		return ty.Instantiate(tcx.TypeOf(dm), ty.NewArgs(ty.TypeArg(tail))), nil, true
	case ty.Param, ty.Alias:
		return nil, tail, false
	case ty.Infer:
		if k := tail.InferTy().Kind; k == ty.IntVar || k == ty.FloatVar {
			return ty.Types.Unit, nil, true
		}
	}
	base.Bugf("traits: ptr_metadata_ty_or_tail applied to unexpected type %v (tail %v)", t, tail)
	return nil, nil, false
}

func (s *SelectionContext) confirmFnPointerProj(o *Obligation, alias ty.AliasTerm, nested PredicateObligations) projected {
	fnTy := s.infcx.ShallowResolve(alias.SelfTy())
	var obls PredicateObligations
	sig := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, fnSigOf(s.tcx, fnTy), &obls)
	p := s.confirmCallableCandidate(o, alias, sig, true)
	p.obligations = append(append(p.obligations, nested...), obls...)
	return p
}

func (s *SelectionContext) confirmClosureProj(o *Obligation, alias ty.AliasTerm, nested PredicateObligations) projected {
	selfTy := s.infcx.ShallowResolve(alias.SelfTy())
	var sig *ty.FnSig
	switch selfTy.Kind() {
	case ty.Closure:
		sig = selfTy.ClosureArgs().Sig()
	case ty.CoroutineClosure:
		args := selfTy.CoroutineClosureArgs()
		cs := args.CoroutineClosureSig()
		out := coroutineClosureOutputCoroutine(s, o, ty.ClosureFnOnce, selfTy.DefId(), args)
		sig = ty.NewFnSig([]*ty.Ty{cs.TupledInputsTy}, out, cs.Sig.CVariadic(), cs.Sig.Safety(), cs.Sig.Abi())
	default:
		base.Bugf("traits: expected closure self type for closure candidate, found %v", selfTy)
	}
	var obls PredicateObligations
	sig = normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, sig, &obls)
	p := s.confirmCallableCandidate(o, alias, sig, false)
	p.obligations = append(append(p.obligations, nested...), obls...)
	return p
}

func (s *SelectionContext) confirmCallableCandidate(o *Obligation, alias ty.AliasTerm, sig *ty.FnSig, tuple bool) projected {
	tcx := s.tcx
	fnOnce := tcx.RequireLangItem(middle.LangItemFnOnce, o.Cause.Span)
	output := tcx.RequireLangItem(middle.LangItemFnOnceOutput, o.Cause.Span)
	tr, ret := closureTraitRefAndReturnType(fnOnce, alias.SelfTy(), sig, tuple)
	pred := ty.ProjectionPredicate{Alias: ty.AliasTerm{Kind: ty.ProjectionTy, Def: output, Args: tr.Args}, Term: ty.TypeTerm(ret)}
	return s.confirmParamEnvCandidate(o, alias, pred, true)
}

func (s *SelectionContext) confirmAsyncClosureProj(o *Obligation, alias ty.AliasTerm, nested PredicateObligations) projected {
	tcx := s.tcx
	selfTy := s.infcx.ShallowResolve(alias.SelfTy())
	goal, _ := tcx.AsyncFnTraitKind(alias.TraitDefId(tcx))
	isOutput := tcx.IsLangItem(alias.Def, middle.LangItemAsyncFnOnceOutput)
	isOnceFut := tcx.IsLangItem(alias.Def, middle.LangItemCallOnceFuture)
	isRefFut := tcx.IsLangItem(alias.Def, middle.LangItemCallRefFuture)
	if !isOutput && !isOnceFut && !isRefFut {
		base.Bugf("traits: no such associated type of the AsyncFn traits: %v", alias.Def)
	}
	var term, inputs *ty.Ty
	switch selfTy.Kind() {
	case ty.CoroutineClosure:
		args := selfTy.CoroutineClosureArgs()
		sig := args.CoroutineClosureSig()
		if isOutput {
			term = sig.ReturnTy
		} else {
			term = coroutineClosureOutputCoroutine(s, o, goal, selfTy.DefId(), args)
		}
		inputs = sig.TupledInputsTy
	case ty.FnDef, ty.FnPtr, ty.Closure:
		var sig *ty.FnSig
		if selfTy.Kind() == ty.Closure {
			sig = selfTy.ClosureArgs().Sig()
			inputs = sig.Inputs()[0]
		} else {
			sig = fnSigOf(tcx, selfTy)
			inputs = ty.NewTup(sig.Inputs()...)
		}
		if isOutput {
			fo := tcx.RequireLangItem(middle.LangItemFutureOutput, o.Cause.Span)
			term = ty.NewProjection(fo, ty.NewArgs(ty.TypeArg(sig.Output())))
		} else {
			term = sig.Output()
		}
	default:
		base.Bugf("traits: expected callable type for AsyncFn candidate, found %v", selfTy)
	}
	pred := ty.ProjectionPredicate{Alias: ty.AliasTerm{Kind: alias.Kind, Def: alias.Def, Args: ty.NewArgs(ty.TypeArg(selfTy), ty.TypeArg(inputs))}, Term: ty.TypeTerm(term)}
	p := s.confirmParamEnvCandidate(o, alias, pred, true)
	p.obligations = append(p.obligations, nested...)
	return p
}

// coroutineClosureOutputCoroutine is the coroutine returned by calling a
// coroutine-closure with the goal kind (rustc
// coroutine_closure_output_coroutine).
func coroutineClosureOutputCoroutine(s *SelectionContext, o *Obligation, goal ty.ClosureKind, def base.DefId, args ty.CoroutineClosureArgs) *ty.Ty {
	tcx := s.tcx
	kindTy := args.KindTy()
	sig := args.CoroutineClosureSig()
	if ck, ok := kindTy.ToOptClosureKind(); ok && kindTy.Kind() == ty.Int && !args.TupledUpvarsTy().IsTyVar() {
		if !ck.Extends(goal) {
			base.Bugf("traits: confirming a coroutine-closure whose kind is not met")
		}
		return sig.ToCoroutineGivenKindAndUpvars(args.ParentArgs(), tcx.CoroutineForClosure(def), goal, args.TupledUpvarsTy(), args.CoroutineCapturesByRefTy())
	}
	upvarsDef := tcx.RequireLangItem(middle.LangItemAsyncFnKindUpvars, o.Cause.Span)
	tupled := ty.NewProjection(upvarsDef, ty.NewArgs(ty.TypeArg(kindTy), ty.TypeArg(ty.FromClosureKind(goal)),
		ty.TypeArg(sig.TupledInputsTy), ty.TypeArg(args.TupledUpvarsTy()), ty.TypeArg(args.CoroutineCapturesByRefTy())))
	return sig.ToCoroutine(args.ParentArgs(), ty.FromClosureKind(goal), tcx.CoroutineForClosure(def), tupled)
}

func (s *SelectionContext) confirmAsyncFnKindHelperProj(o *Obligation, alias ty.AliasTerm, nested PredicateObligations) projected {
	a := alias.Args.Slice()
	if len(a) != 5 {
		base.Bugf("traits: AsyncFnKindHelper::Upvars with %d arguments", len(a))
	}
	goal, _ := a[1].ExpectTy().ToOptClosureKind()
	term := ty.TupledUpvarsByClosureKind(goal, a[2].ExpectTy(), a[3].ExpectTy(), a[4].ExpectTy())
	pred := ty.ProjectionPredicate{Alias: alias, Term: ty.TypeTerm(term)}
	p := s.confirmParamEnvCandidate(o, alias, pred, false)
	p.obligations = append(p.obligations, nested...)
	return p
}

// confirmParamEnvCandidate unifies the obligation's projection with a
// projection clause and returns the clause's term (rustc
// confirm_param_env_candidate).
func (s *SelectionContext) confirmParamEnvCandidate(o *Obligation, alias ty.AliasTerm, entry ty.ProjectionPredicate, potentiallyUnnormalized bool) projected {
	var nested PredicateObligations
	cacheProj := entry.Alias
	oProj := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, alias, &nested)
	if potentiallyUnnormalized {
		cacheProj = normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, cacheProj, &nested)
	}
	obls, ok := eqAliasTerms(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, cacheProj, oProj)
	if !ok {
		return projected{progress: true, term: errorTermFor(alias)}
	}
	nested = append(nested, obls...)
	s.assocTermOwnObligations(o, alias, &nested)
	return projected{progress: true, term: entry.Term, obligations: nested}
}

func (s *SelectionContext) confirmImplProjCandidate(o *Obligation, alias ty.AliasTerm, src *ImplSource) projected {
	tcx := s.tcx
	nested := src.Nested
	trait := tcx.ImplTraitHeader(src.Impl).TraitRef.Def
	ld := tcx.AssocDef(src.Impl, alias.Def)
	if ld.Item == nil {
		return projected{progress: true, term: errorTermFor(alias)}
	}
	if d := tcx.Defaultness(ld.Item.Def); d.Default && !d.HasValue {
		if tcx.ImplSelfIsGuaranteedUnsized(src.Impl) {
			return projected{term: alias.ToTerm()}
		}
		return projected{progress: true, term: errorTermFor(alias), obligations: nested}
	}
	args := alias.Args.RebaseOnto(tcx, trait, src.Args)
	args = TranslateArgs(s.infcx, o.ParamEnv, src.Impl, args, ld.DefiningNode)
	if !alias.Kind.IsType() {
		base.Unsupportedf(o.Cause.Span, "normalizing associated consts in the type system (min_generic_const_args)")
	}
	if tcx.GenericsOf(ld.Item.Def).Count() != args.Len() {
		return projected{progress: true, term: errorTermFor(alias), obligations: nested}
	}
	s.assocTermOwnObligations(o, alias, &nested)
	term := ty.TypeTerm(ty.Instantiate(tcx.TypeOf(ld.Item.Def), args))
	pushConstArgHasTypeObligation(tcx, &nested, o.Cause, o.RecursionDepth+1, o.ParamEnv, term, ld.Item.Def, args)
	return projected{progress: true, term: term, obligations: nested}
}

func (s *SelectionContext) assocTermOwnObligations(o *Obligation, alias ty.AliasTerm, nested *PredicateObligations) {
	tcx := s.tcx
	for _, sp := range tcx.PredicatesOf(alias.Def).InstantiateOwn(alias.Args) {
		n := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, sp.Pred, nested)
		cause := o.Cause
		switch o.Cause.CodeKind() {
		case infer.CauseCompareImplItem, infer.CauseCheckAssociatedTypeBounds:
		default:
			cause = infer.NewCause(o.Cause.Span, o.Cause.BodyID, &infer.ObligationCauseCode{Kind: infer.CauseWhereClause, Def: alias.Def, Span: sp.Span})
		}
		*nested = append(*nested, infer.ObligationWithDepth(cause, o.RecursionDepth+1, o.ParamEnv, n))
	}
}
