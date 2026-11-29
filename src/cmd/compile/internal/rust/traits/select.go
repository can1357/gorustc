package traits

import (
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_trait_selection/src/traits/select/mod.rs.

// SelectionContext selects impl sources for trait obligations and
// evaluates obligations (rustc SelectionContext).
type SelectionContext struct {
	infcx     *infer.InferCtxt
	tcx       *middle.Ctxt
	freshener *infer.TypeFreshener
	queryMode TraitQueryMode
}

// NewSelectionContext returns a selection context in Standard query mode.
func NewSelectionContext(infcx *infer.InferCtxt) *SelectionContext {
	return &SelectionContext{infcx: infcx, tcx: infcx.Tcx()}
}

// fresh returns the selection context's freshener, created on first use:
// most goals have no inference variables and are never freshened. The
// freshener comes from the inference context's slab and is recycled when
// that context is released, so a selection context must not keep it past
// the call that obtained it if it may outlive the inference context
// (see dropFreshener).
// dropFreshener forgets the freshener (it belongs to the inference
// context's slab); the next freshening takes a new one.
func (s *SelectionContext) dropFreshener() { s.freshener = nil }

func (s *SelectionContext) fresh() *infer.TypeFreshener {
	if s.freshener == nil {
		s.freshener = infer.NewTypeFreshener(s.infcx)
	}
	return s.freshener
}

// NewSelectionContextWithQueryMode returns a selection context with the
// given overflow handling (rustc with_query_mode).
func NewSelectionContextWithQueryMode(infcx *infer.InferCtxt, mode TraitQueryMode) *SelectionContext {
	s := NewSelectionContext(infcx)
	s.queryMode = mode
	return s
}

// Infcx returns the inference context.
func (s *SelectionContext) Infcx() *infer.InferCtxt { return s.infcx }

func (s *SelectionContext) typingMode() ty.TypingMode { return s.infcx.TypingMode() }

// traitObligationStack is one frame of the evaluation stack (rustc
// TraitObligationStack).
type traitObligationStack struct {
	obligation     *Obligation
	freshTraitPred *ty.Predicate
	reachedDepth   int
	previous       stackList
	depth          int
	dfn            int
}

// stackList is a possibly empty stack with its provisional cache (rustc
// TraitObligationStackList).
type stackList struct {
	cache *provisionalEvaluationCache
	head  *traitObligationStack
}

func emptyStack(c *provisionalEvaluationCache) stackList { return stackList{cache: c} }

func (l stackList) depth() int {
	if l.head == nil {
		return 0
	}
	return l.head.depth
}

func (st *traitObligationStack) list() stackList {
	return stackList{cache: st.previous.cache, head: st}
}

func (st *traitObligationStack) cache() *provisionalEvaluationCache { return st.previous.cache }

func (st *traitObligationStack) updateReachedDepth(reached int) {
	if st.depth < reached {
		base.Bugf("traits: update_reached_depth below the stack")
	}
	p := st
	for reached < p.depth {
		p.reachedDepth = min(p.reachedDepth, reached)
		p = p.previous.head
	}
}

type provisionalEvaluation struct {
	fromDfn      int
	reachedDepth int
	result       EvaluationResult
}

type wfArg struct {
	term  ty.Term
	depth int
}

// provisionalEvaluationCache caches results of cycle participants until
// the cycle head completes (rustc ProvisionalEvaluationCache).
type provisionalEvaluationCache struct {
	dfn    int
	m      map[*ty.Predicate]provisionalEvaluation
	wfArgs []wfArg
}

func (c *provisionalEvaluationCache) nextDfn() int {
	r := c.dfn
	c.dfn++
	return r
}

func (c *provisionalEvaluationCache) getProvisional(p *ty.Predicate) (provisionalEvaluation, bool) {
	v, ok := c.m[p]
	return v, ok
}

func (c *provisionalEvaluationCache) insertProvisional(fromDfn, reachedDepth int, p *ty.Predicate, r EvaluationResult) {
	for k, v := range c.m {
		if v.fromDfn >= fromDfn {
			v.reachedDepth = min(reachedDepth, v.reachedDepth)
			c.m[k] = v
		}
	}
	if c.m == nil {
		c.m = make(map[*ty.Predicate]provisionalEvaluation)
	}
	c.m[p] = provisionalEvaluation{fromDfn: fromDfn, reachedDepth: reachedDepth, result: r}
}

func (c *provisionalEvaluationCache) onFailure(dfn int) {
	for k, v := range c.m {
		if v.fromDfn < dfn {
			delete(c.m, k)
		}
	}
}

func (c *provisionalEvaluationCache) onCompletion(dfn int) {
	for k, v := range c.m {
		if v.fromDfn >= dfn {
			delete(c.m, k)
		}
	}
}

// Select selects an impl source for a trait obligation: the impl source
// (with nested obligations), nil for ambiguity, or an error (rustc
// select / poly_select).
func (s *SelectionContext) Select(o Obligation) (*ImplSource, *SelectionError) {
	if statsEnabled {
		tstats.selects.Add(1)
	}
	r := s.selectFromObligation(&o)
	if r.err != nil {
		return nil, r.err
	}
	if !r.ok {
		return nil, nil
	}
	return s.confirmCandidate(&o, r.cand)
}

func (s *SelectionContext) selectFromObligation(o *Obligation) selectionResult {
	// A goal without inference variables already selected: the stack and
	// provisional cache below would only lead to the same cache entry.
	if withinRecursionLimit(o.RecursionDepth) && s.canUseGlobalCaches(o.ParamEnv, o.Predicate) {
		if r, ok := lookupSelection(s.infcx, o.ParamEnv, o.Predicate); ok {
			return r
		}
	}
	pec := &provisionalEvaluationCache{}
	st := s.pushStack(emptyStack(pec), o)
	return s.candidateFromObligation(st)
}

func (s *SelectionContext) candidateFromObligation(st *traitObligationStack) selectionResult {
	if err := s.checkRecursionLimit(st.obligation, st.obligation); err != nil {
		return selectionResult{err: err}
	}
	cacheFresh := infer.FreshenNew(s.infcx, st.obligation.Predicate)
	goal := s.traceGoal(st.obligation)
	if c, ok := s.checkCandidateCache(st.obligation.ParamEnv, cacheFresh); ok {
		if goal != "" {
			tracef(goal, st.obligation.RecursionDepth, "cache hit: %s", s.describeResult(c))
		}
		return c
	}
	c := s.candidateFromObligationNoCache(st, goal)
	if goal != "" {
		tracef(goal, st.obligation.RecursionDepth, "%s", s.describeResult(c))
	}
	s.insertCandidateCache(st.obligation.ParamEnv, cacheFresh, c)
	return c
}

func (s *SelectionContext) candidateFromObligationNoCache(st *traitObligationStack, goal string) selectionResult {
	if !s.isKnowable(st) {
		if goal != "" {
			tracef(goal, st.obligation.RecursionDepth, "not knowable in coherence")
		}
		return selectionResult{}
	}
	set, err := s.assembleCandidates(st)
	if err != nil {
		return selectionResult{err: err}
	}
	if goal != "" {
		var names []string
		for _, c := range set.vec {
			names = append(names, s.describeCandidate(c))
		}
		tracef(goal, st.obligation.RecursionDepth, "assembled ambiguous=%v [%s]", set.ambiguous, strings.Join(names, ", "))
	}
	if set.ambiguous {
		return selectionResult{}
	}
	cands := s.filterImpls(set.vec, st.obligation)
	if len(cands) == 1 {
		return selectionResult{cand: cands[0], ok: true}
	}
	var evaluated []evaluatedCandidate
	for _, c := range cands {
		eval, overflow := s.evaluateCandidate(st, c)
		if goal != "" {
			tracef(goal, st.obligation.RecursionDepth, "candidate %s evaluated to %s (overflow=%v)", s.describeCandidate(c), evalResultName(eval), overflow)
		}
		if overflow {
			return selectionResult{err: errOverflowCanonical}
		}
		if eval.MayApply() {
			evaluated = append(evaluated, evaluatedCandidate{candidate: c, evaluation: eval})
		}
	}
	if len(evaluated) == 0 {
		if st.obligation.Predicate.Flags()&ty.HasError != 0 {
			return selectionResult{}
		}
		return selectionResult{err: errUnimplemented}
	}
	hasInfer := st.obligation.Predicate.Flags()&ty.HasInfer != 0
	marker := s.candidatePreferenceIsMarker(st.obligation.Predicate.Trait().Def())
	c, ok := s.winnowCandidates(hasInfer, marker, evaluated)
	return selectionResult{cand: c, ok: ok}
}

// candidatePreferenceIsMarker is rustc CandidatePreferenceMode::compute:
// auto traits and sizedness traits prefer alias bounds over where bounds.
func (s *SelectionContext) candidatePreferenceIsMarker(trait base.DefId) bool {
	return s.tcx.TraitIsAuto(trait) || s.isSizednessTrait(trait)
}

func (s *SelectionContext) isSizednessTrait(def base.DefId) bool {
	l, ok := s.tcx.AsLangItem(def)
	return ok && (l == middle.LangItemSized || l == middle.LangItemMetaSized)
}

// EvaluateRootObligation evaluates an obligation in a probe (rustc
// evaluate_root_obligation). overflow is only returned in Canonical query
// mode.
func (s *SelectionContext) EvaluateRootObligation(o Obligation) (r EvaluationResult, overflow bool) {
	if statsEnabled {
		tstats.evaluations.Add(1)
	}
	return s.evaluationProbe(func() (EvaluationResult, bool) {
		goalPred := resolve(s.infcx, o.Predicate)
		goalEnv := resolve(s.infcx, o.ParamEnv)
		r, overflow := s.evaluatePredicateRecursively(emptyStack(&provisionalEvaluationCache{}), o)
		if overflow {
			return r, true
		}
		if resolve(s.infcx, goalPred) != goalPred || resolve(s.infcx, goalEnv) != goalEnv {
			r = max(r, middle.EvaluatedToAmbig)
		}
		return r, false
	})
}

func (s *SelectionContext) evaluationProbe(op func() (EvaluationResult, bool)) (EvaluationResult, bool) {
	snap := s.infcx.StartSnapshot()
	r, overflow := op()
	if !overflow && s.infcx.OpaqueTypesAddedInSnapshot(snap) {
		r = max(r, middle.EvaluatedToOkModuloOpaqueTypes)
	}
	s.infcx.RollbackTo(snap)
	return r, overflow
}

func (s *SelectionContext) evaluatePredicatesRecursively(st stackList, obls PredicateObligations) (EvaluationResult, bool) {
	result := middle.EvaluatedToOk
	for _, o := range obls {
		o.SetDepthFromParent(st.depth())
		eval, overflow := s.evaluatePredicateRecursively(st, o)
		if overflow {
			return eval, true
		}
		if eval == middle.EvaluatedToErr {
			return middle.EvaluatedToErr, false
		}
		result = max(result, eval)
	}
	return result, false
}

func (s *SelectionContext) evaluatePredicateRecursively(prev stackList, o Obligation) (EvaluationResult, bool) {
	errOb := &o
	if prev.head != nil {
		errOb = prev.head.obligation
	}
	if err := s.checkRecursionDepth(o.RecursionDepth, errOb); err != nil {
		return middle.EvaluatedToErr, true
	}
	if implicitFastPath(s.tcx, o.Predicate, o.ParamEnv) {
		return middle.EvaluatedToOk, false
	}
	p := o.Predicate
	switch p.Kind() {
	case ty.PredTrait:
		return s.evaluateTraitPredicateRecursively(prev, o)
	case ty.PredSubtype:
		obls, err, stalled := s.infcx.SubtypePredicate(o.Cause, o.ParamEnv, p)
		if stalled {
			return middle.EvaluatedToAmbig, false
		}
		if err != nil {
			return middle.EvaluatedToErr, false
		}
		return s.evaluatePredicatesRecursively(prev, obls)
	case ty.PredCoerce:
		obls, err, stalled := s.infcx.CoercePredicate(o.Cause, o.ParamEnv, p)
		if stalled {
			return middle.EvaluatedToAmbig, false
		}
		if err != nil {
			return middle.EvaluatedToErr, false
		}
		return s.evaluatePredicatesRecursively(prev, obls)
	case ty.PredWellFormed:
		return s.evaluateWellFormed(prev, o)
	case ty.PredDynCompatible:
		if s.tcx.IsDynCompatible(p.DynCompatible()) {
			return middle.EvaluatedToOk, false
		}
		return middle.EvaluatedToErr, false
	case ty.PredProjection:
		return s.evaluateProjection(prev, o)
	case ty.PredConstEvaluatable:
		switch isConstEvaluatable(s.infcx, p.ConstEvaluatable(), o.ParamEnv) {
		case constEvaluatableOk:
			return middle.EvaluatedToOk, false
		case constEvaluatableMentionsInfer:
			return middle.EvaluatedToAmbig, false
		}
		return middle.EvaluatedToErr, false
	case ty.PredConstEquate:
		return s.evaluateConstEquate(prev, o)
	case ty.PredAmbiguous:
		return middle.EvaluatedToAmbig, false
	case ty.PredConstArgHasType:
		ct, want := p.ConstArgHasType()
		ctTy, kind := constArgType(s.infcx, ct, o.ParamEnv)
		switch kind {
		case constTyInfer:
			return middle.EvaluatedToAmbig, false
		case constTyIgnore:
			return middle.EvaluatedToOk, false
		}
		obls, ok := eqTys(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, ctTy, want)
		if !ok {
			return middle.EvaluatedToErr, false
		}
		return s.evaluatePredicatesRecursively(prev, obls)
	}
	base.Bugf("traits: evaluating unexpected predicate %v", p)
	return 0, false
}

// evaluateWellFormed handles a WellFormed predicate. Well-formedness is not
// checked by this compiler: a WF obligation holds unless its term is still
// an unresolved inference variable.
func (s *SelectionContext) evaluateWellFormed(prev stackList, o Obligation) (EvaluationResult, bool) {
	term := o.Predicate.WellFormed()
	if t := term.Ty(); t != nil && isTriviallyWf(s.tcx, t) {
		return middle.EvaluatedToOk, false
	}
	obls, ok := wfObligations(s.infcx, o.ParamEnv, o.Cause, o.RecursionDepth+1, term)
	if !ok {
		return middle.EvaluatedToAmbig, false
	}
	return s.evaluatePredicatesRecursively(prev, obls)
}

func isInferTerm(t ty.Term) bool {
	if c := t.Const(); c != nil {
		return c.Kind() == ty.ConstInfer
	}
	return t.Ty().IsTyOrNumericInfer()
}

func (s *SelectionContext) evaluateProjection(prev stackList, o Obligation) (EvaluationResult, bool) {
	r := polyProjectAndUnifyTerm(s, o)
	switch r.kind {
	case projectHolds:
		pp := o.Predicate.Projection()
		key := s.projectionCacheKey(pp.Alias, o.ParamEnv)
		if res, ok := s.infcx.ProjectionCache().IsComplete(key); ok {
			return res, false
		}
		sub := r.obligations
		for i := range sub {
			sub[i].SetDepthFromParent(o.RecursionDepth)
		}
		res, overflow := s.evaluatePredicatesRecursively(prev, sub)
		if !overflow && (res == middle.EvaluatedToOk || res == middle.EvaluatedToOkModuloRegions) {
			s.infcx.ProjectionCache().Complete(s.projectionCacheKey(pp.Alias, o.ParamEnv), res)
		}
		return res, overflow
	case projectFailedNormalization:
		return middle.EvaluatedToAmbig, false
	case projectRecursive:
		return middle.EvaluatedToAmbigStackDependent, false
	}
	return middle.EvaluatedToErr, false
}

func (s *SelectionContext) projectionCacheKey(alias ty.AliasTerm, env ty.ParamEnv) infer.ProjectionCacheKey {
	return infer.ProjectionCacheKey{Term: resolve(s.infcx, alias), ParamEnv: env}
}

func (s *SelectionContext) evaluateConstEquate(prev stackList, o Obligation) (EvaluationResult, bool) {
	c1, c2 := o.Predicate.ConstEquate()
	c1u, c2u := c1.Kind() == ty.ConstUnevaluated, c2.Kind() == ty.ConstUnevaluated
	if !c1u && !c2u {
		if obls, ok := eqConsts(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, c1, c2); ok {
			return s.evaluatePredicatesRecursively(prev, obls)
		}
	}
	e1, k1 := s.evaluateIfUnevaluated(c1, o.ParamEnv)
	e2, k2 := s.evaluateIfUnevaluated(c2, o.ParamEnv)
	switch {
	case k1 == evalConstOk && k2 == evalConstOk:
		obls, ok := eqConsts(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, e1, e2)
		if !ok {
			return middle.EvaluatedToErr, false
		}
		return s.evaluatePredicatesRecursively(prev, obls)
	case k1 == evalConstFailure || k2 == evalConstFailure:
		return middle.EvaluatedToErr, false
	}
	if c1.Flags()&ty.HasInfer != 0 || c2.Flags()&ty.HasInfer != 0 {
		return middle.EvaluatedToAmbig, false
	}
	return middle.EvaluatedToErr, false
}

func (s *SelectionContext) evaluateIfUnevaluated(c *ty.Const, env ty.ParamEnv) (*ty.Const, evalConstKind) {
	if c.Kind() != ty.ConstUnevaluated {
		return c, evalConstOk
	}
	return tryEvaluateConst(s.infcx, c, env)
}

func (s *SelectionContext) evaluateTraitPredicateRecursively(prev stackList, o Obligation) (EvaluationResult, bool) {
	if o.Predicate.Flags()&ty.HasFreeLocalNames == 0 {
		allParam := true
		for _, b := range o.ParamEnv.CallerBounds.Slice() {
			if !b.HasParam() {
				allParam = false
				break
			}
		}
		if allParam {
			o.ParamEnv = ty.EmptyParamEnv
		}
	}
	st := s.pushStack(prev, &o)
	fresh := st.freshTraitPred
	env := o.ParamEnv
	if r, ok := s.checkEvaluationCache(env, fresh); ok {
		return r, false
	}
	if pe, ok := st.cache().getProvisional(fresh); ok {
		st.updateReachedDepth(pe.reachedDepth)
		return pe.result, false
	}
	if r, ok := s.checkEvaluationCycle(st); ok {
		return r, false
	}
	result, overflow := s.evaluateStack(st)
	if overflow {
		return result, true
	}
	if result == middle.EvaluatedToErr && fresh.Flags()&ty.HasAlias != 0 && fresh.Flags()&ty.HasFreeLocalNames == 0 {
		var nested PredicateObligations
		pred := normalizeWithDepthTo(s, env, o.Cause, o.RecursionDepth+1, o.Predicate, &nested)
		if pred != o.Predicate {
			nestedResult := middle.EvaluatedToOk
			for _, n := range nested {
				r, of := s.evaluatePredicateRecursively(prev, n)
				if of {
					return r, true
				}
				nestedResult = max(r, nestedResult)
			}
			if nestedResult.MustApplyModuloRegions() {
				r, of := s.evaluateTraitPredicateRecursively(prev, o.With(pred))
				if of {
					return r, true
				}
				result = max(nestedResult, r)
			}
		}
	}
	if !result.MustApplyModuloRegions() {
		st.cache().onFailure(st.dfn)
	}
	if st.reachedDepth >= st.depth {
		s.insertEvaluationCache(env, fresh, result)
		st.cache().onCompletion(st.dfn)
	} else {
		st.cache().insertProvisional(st.dfn, st.reachedDepth, fresh, result)
	}
	return result, false
}

func (s *SelectionContext) checkEvaluationCycle(st *traitObligationStack) (EvaluationResult, bool) {
	cycleDepth := -1
	for p := st.previous.head; p != nil; p = p.previous.head {
		if st.obligation.ParamEnv == p.obligation.ParamEnv && st.freshTraitPred == p.freshTraitPred {
			cycleDepth = p.depth
			break
		}
	}
	if cycleDepth < 0 {
		return 0, false
	}
	st.updateReachedDepth(cycleDepth)
	coinductive := true
	for p := st.previous.head; p != nil && p.depth >= cycleDepth; p = p.previous.head {
		if !s.coinductivePredicate(p.obligation.Predicate) {
			coinductive = false
			break
		}
	}
	if coinductive {
		return middle.EvaluatedToOk, true
	}
	return middle.EvaluatedToAmbigStackDependent, true
}

func (s *SelectionContext) evaluateStack(st *traitObligationStack) (EvaluationResult, bool) {
	unbound := false
	for _, t := range st.freshTraitPred.Trait().TraitRef.Args.Types() {
		if t.Kind() == ty.Infer && isFreshKind(t.InferTy().Kind) {
			unbound = true
			break
		}
	}
	if unbound {
		for p := st.previous.head; p != nil; p = p.previous.head {
			if st.obligation.ParamEnv == p.obligation.ParamEnv && matchFreshTraitPreds(p.freshTraitPred, st.freshTraitPred) {
				return middle.EvaluatedToAmbigStackDependent, false
			}
		}
	}
	r := s.candidateFromObligation(st)
	switch {
	case r.ok:
		return s.evaluateCandidate(st, r.cand)
	case r.err == nil:
		return middle.EvaluatedToAmbig, false
	case r.err.Kind == SelOverflow:
		return middle.EvaluatedToErr, true
	}
	return middle.EvaluatedToErr, false
}

func isFreshKind(k ty.InferKind) bool {
	return k == ty.FreshTy || k == ty.FreshIntTy || k == ty.FreshFloatTy
}

// coinductivePredicate is rustc's coinductive_match for one predicate:
// trait predicates of coinductive traits (auto traits, Sized,
// `#[rustc_coinductive]`).
func (s *SelectionContext) coinductivePredicate(p *ty.Predicate) bool {
	if p.Kind() == ty.PredTrait {
		return s.tcx.TraitIsCoinductive(p.Trait().Def())
	}
	return false
}

func (s *SelectionContext) coinductiveMatch(ps []*ty.Predicate) bool {
	for _, p := range ps {
		if !s.coinductivePredicate(p) {
			return false
		}
	}
	return true
}

func (s *SelectionContext) evaluateCandidate(st *traitObligationStack, c SelectionCandidate) (EvaluationResult, bool) {
	return s.evaluationProbe(func() (EvaluationResult, bool) {
		src, err := s.confirmCandidate(st.obligation, c)
		if err != nil {
			return middle.EvaluatedToErr, false
		}
		return s.evaluatePredicatesRecursively(st.list(), src.Nested)
	})
}

func (s *SelectionContext) canUseGlobalCaches(env ty.ParamEnv, pred *ty.Predicate) bool {
	return globalCachesUsable(s.infcx, env, pred)
}

// view returns the crate view selection runs in (design §5.1.2): impls of
// crates outside it are invisible.
func (s *SelectionContext) view() ty.CrateView { return s.infcx.TypingMode().View }

// globalKey is the global cache key of a predicate: the typing env of the
// inference context (which erases the typeck anchor, so bodies of one
// crate view share entries; a goal may use the global caches only when its
// answer does not depend on the opaque types the body defines, see
// canUseGlobalCaches) and the predicate.
func (s *SelectionContext) globalKey(env ty.ParamEnv, pred *ty.Predicate) globalCacheKey {
	return globalCacheKey{s.infcx.TypingEnv(env), pred}
}

func (s *SelectionContext) checkEvaluationCache(env ty.ParamEnv, pred *ty.Predicate) (EvaluationResult, bool) {
	if s.canUseGlobalCaches(env, pred) {
		return lookupEvaluation(s.infcx, env, pred)
	}
	return s.infcx.EvaluationCache.Get(infer.SelectionCacheKey{ParamEnv: env, Predicate: pred})
}

func (s *SelectionContext) insertEvaluationCache(env ty.ParamEnv, pred *ty.Predicate, r EvaluationResult) {
	if r.IsStackDependent() {
		return
	}
	if s.canUseGlobalCaches(env, pred) {
		insertEvaluationGlobal(s.infcx, env, pred, r)
		return
	}
	s.infcx.EvaluationCache.Insert(infer.SelectionCacheKey{ParamEnv: env, Predicate: pred}, r)
}

func (s *SelectionContext) checkRecursionDepth(depth int, errOb *Obligation) *SelectionError {
	if !withinRecursionLimit(depth) {
		if s.queryMode == QueryModeCanonical {
			return errOverflowCanonical
		}
		reportOverflow(*errOb)
	}
	return nil
}

func (s *SelectionContext) checkRecursionLimit(o, errOb *Obligation) *SelectionError {
	return s.checkRecursionDepth(o.RecursionDepth, errOb)
}

func (s *SelectionContext) filterImpls(cands []SelectionCandidate, o *Obligation) []SelectionCandidate {
	pol := o.Predicate.Trait().Polarity
	out := cands[:0]
	for _, c := range cands {
		if c.kind == candImpl {
			ip := s.tcx.ImplPolarity(c.impl)
			if !((ip == ty.ImplPositive && pol == ty.Positive) || (ip == ty.ImplNegative && pol == ty.Negative)) {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

func (s *SelectionContext) checkCandidateCache(env ty.ParamEnv, pred *ty.Predicate) (selectionResult, bool) {
	if s.canUseGlobalCaches(env, pred) {
		if r, ok := lookupSelection(s.infcx, env, pred); ok {
			return r, true
		}
	}
	v, ok := s.infcx.SelectionCache.Get(infer.SelectionCacheKey{ParamEnv: env, Predicate: pred})
	if !ok {
		return selectionResult{}, false
	}
	return v.(selectionResult), true
}

func (s *SelectionContext) insertCandidateCache(env ty.ParamEnv, pred *ty.Predicate, c selectionResult) {
	if c.hasInfer() {
		return
	}
	if s.canUseGlobalCaches(env, pred) && !(c.err != nil && c.err.Kind == SelOverflow) {
		k := s.globalKey(env, pred)
		caches := cachesOf(s.tcx)
		caches.selection.insert(k, c)
		if statsEnabled {
			caches.noteInsert(k)
		}
		if c.ok && !k.env.Mode.View.IsWholeProgram() {
			// A selected candidate stays the unique applicable one in
			// every wider view (see the package doc).
			k.env.Mode.View = ty.WholeProgram
			caches.selection.insert(k, c)
		}
		return
	}
	s.infcx.SelectionCache.Insert(infer.SelectionCacheKey{ParamEnv: env, Predicate: pred}, c)
}

// forEachItemBound calls f for every item bound of an alias self type and,
// for projections, of the projection's self type (rustc
// for_each_item_bound). f returns true to stop. onAmbiguity is called if
// the self type is a type variable.
func (s *SelectionContext) forEachItemBound(selfTy *ty.Ty, f func(clause *ty.Predicate, idx int, kind aliasBoundKind) bool, onAmbiguity func()) bool {
	idx := 0
	kind := aliasSelfBounds
	for {
		var alias ty.AliasTy
		switch {
		case selfTy.Kind() == ty.Alias && (selfTy.AliasKind() == ty.Projection || selfTy.AliasKind() == ty.Opaque):
			alias = selfTy.Alias()
		case selfTy.IsTyVar():
			onAmbiguity()
			return false
		default:
			return false
		}
		var bounds ty.Clauses
		if kind == aliasNonSelfBounds {
			bounds = s.tcx.ItemNonSelfBounds(alias.Def)
		} else {
			bounds = s.tcx.ItemSelfBounds(alias.Def)
		}
		for _, b := range bounds.Slice() {
			if f(ty.Instantiate(b, alias.Args), idx, kind) {
				return true
			}
			idx++
		}
		if alias.Kind != ty.Projection {
			return false
		}
		selfTy = alias.SelfTy()
		kind = aliasNonSelfBounds
	}
}

// matchNormalizeTraitRef matches the obligation's trait ref against a
// bound after normalizing the bound; it returns the bound if it has no
// inference variables (rustc match_normalize_trait_ref).
func (s *SelectionContext) matchNormalizeTraitRef(o *Obligation, obligationTraitRef ty.TraitRef, bound ty.TraitRef) (ty.TraitRef, bool, bool) {
	if obligationTraitRef.Def != bound.Def {
		return ty.TraitRef{}, false, false
	}
	if !ty.RelateRigidRigid.ArgsMayUnify(o.Predicate.Trait().TraitRef.Args, bound.Args) {
		return ty.TraitRef{}, false, false
	}
	var ignored PredicateObligations
	bound = normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, bound, &ignored)
	if _, ok := eqTraitRefs(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesNo, obligationTraitRef, bound); !ok {
		return ty.TraitRef{}, false, false
	}
	if bound.Flags()&ty.HasInfer == 0 {
		return bound, true, true
	}
	return ty.TraitRef{}, false, true
}

func (s *SelectionContext) whereClauseMayApply(st *traitObligationStack, wc ty.TraitRef) (EvaluationResult, bool) {
	return s.evaluationProbe(func() (EvaluationResult, bool) {
		obls, ok := s.matchPolyTraitRef(st.obligation, wc)
		if !ok {
			return middle.EvaluatedToErr, false
		}
		return s.evaluatePredicatesRecursively(st.list(), obls)
	})
}

type projectionMatch uint8

const (
	projMatchYes projectionMatch = iota
	projMatchAmbiguous
	projMatchNo
)

// matchProjectionProjections matches a projection obligation against a
// projection clause (rustc match_projection_projections).
func (s *SelectionContext) matchProjectionProjections(o *Obligation, alias ty.AliasTerm, env ty.ProjectionPredicate, potentiallyUnnormalized bool) projectionMatch {
	var nested PredicateObligations
	inferProjection := env.Alias
	if potentiallyUnnormalized {
		inferProjection = normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, inferProjection, &nested)
	}
	obls, ok := eqAliasTerms(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesNo, alias, inferProjection)
	isMatch := false
	if ok {
		r, overflow := s.evaluatePredicatesRecursively(emptyStack(&provisionalEvaluationCache{}), append(nested, obls...))
		isMatch = !overflow && r.MayApply()
	}
	if !isMatch {
		return projMatchNo
	}
	g := s.tcx.GenericsOf(alias.Def)
	if !g.IsOwnEmpty() {
		for _, a := range alias.Args.Slice()[g.ParentCount:] {
			if a.Flags()&ty.HasInfer != 0 && s.infcx.ShallowResolveArg(a) != a {
				return projMatchAmbiguous
			}
		}
	}
	return projMatchYes
}

// winnowCandidates picks the candidate to use among the ones that may
// apply, or none for ambiguity (rustc winnow_candidates).
func (s *SelectionContext) winnowCandidates(hasInfer bool, marker bool, cands []evaluatedCandidate) (SelectionCandidate, bool) {
	if len(cands) == 1 {
		return cands[0].candidate, true
	}
	for _, c := range cands {
		if c.candidate.kind == candSized {
			if c.evaluation.MustApplyModuloRegions() {
				return c.candidate, true
			}
			return SelectionCandidate{}, false
		}
	}
	// Remove duplicate where-clause candidates.
search:
	for {
		for i := range cands {
			if cands[i].candidate.kind != candParam {
				continue
			}
			for j := range cands {
				if i == j || cands[j].candidate.kind != candParam {
					continue
				}
				if cands[i].candidate.param == cands[j].candidate.param {
					cands = append(cands[:j], cands[j+1:]...)
					continue search
				}
			}
		}
		break
	}
	// reduce applies rustc's try_reduce: no elements -> none; with
	// inference variables and more than one element -> ambiguous;
	// otherwise the minimal index.
	type reduced struct {
		some, ambiguous bool
		idx             int
		kind            aliasBoundKind
	}
	reduceIdx := func(pred func(SelectionCandidate) bool) reduced {
		var r reduced
		for _, c := range cands {
			if !pred(c.candidate) {
				continue
			}
			if !r.some {
				r = reduced{some: true, idx: c.candidate.idx, kind: c.candidate.aliasKind}
				continue
			}
			if r.ambiguous {
				continue
			}
			if hasInfer {
				r.ambiguous = true
			} else if c.candidate.idx < r.idx {
				r.idx, r.kind = c.candidate.idx, c.candidate.aliasKind
			}
		}
		return r
	}
	if marker {
		r := reduceIdx(func(c SelectionCandidate) bool { return c.kind == candProjection && c.aliasKind == aliasSelfBounds })
		if r.some {
			if r.ambiguous {
				return SelectionCandidate{}, false
			}
			return SelectionCandidate{kind: candProjection, idx: r.idx, aliasKind: aliasSelfBounds}, true
		}
	}
	isGlobal := func(p ty.TraitPredicate) bool { return p.Flags()&ty.HasFreeLocalNames == 0 }
	hasGlobalBounds := false
	var paramCand *ty.TraitPredicate
	for i := range cands {
		c := &cands[i].candidate
		if c.kind != candParam {
			continue
		}
		if isGlobal(c.param) {
			hasGlobalBounds = true
		} else {
			if paramCand != nil {
				return SelectionCandidate{}, false
			}
			paramCand = &c.param
		}
	}
	if paramCand != nil {
		if hasGlobalBounds {
			return SelectionCandidate{}, false
		}
		return SelectionCandidate{kind: candParam, param: *paramCand}, true
	}
	if r := reduceIdx(func(c SelectionCandidate) bool { return c.kind == candProjection }); r.some {
		if r.ambiguous {
			return SelectionCandidate{}, false
		}
		return SelectionCandidate{kind: candProjection, idx: r.idx, aliasKind: r.kind}, true
	}
	if r := reduceIdx(func(c SelectionCandidate) bool { return c.kind == candObject }); r.some {
		if r.ambiguous {
			return SelectionCandidate{}, false
		}
		if hasInfer {
			for _, c := range cands {
				if c.candidate.kind == candImpl {
					return SelectionCandidate{}, false
				}
			}
		}
		return SelectionCandidate{kind: candObject, idx: r.idx}, true
	}
	if r := reduceIdx(func(c SelectionCandidate) bool { return c.kind == candTraitUpcastingUnsize }); r.some {
		if r.ambiguous {
			return SelectionCandidate{}, false
		}
		return SelectionCandidate{kind: candTraitUpcastingUnsize, idx: r.idx}, true
	}
	var implCand *evaluatedCandidate
	for i := range cands {
		c := &cands[i]
		if c.candidate.kind != candImpl {
			continue
		}
		if implCand == nil {
			implCand = c
			continue
		}
		prev := implCand
		implCand = c
		if s.preferLHSOverVictim(hasInfer, *c, prev.candidate.impl) {
		} else if s.preferLHSOverVictim(hasInfer, *prev, c.candidate.impl) {
			implCand = prev
		} else {
			return SelectionCandidate{}, false
		}
	}
	if implCand != nil {
		for _, c := range cands {
			switch c.candidate.kind {
			case candParam, candImpl:
			default:
				return SelectionCandidate{}, false
			}
		}
		return implCand.candidate, true
	}
	if len(cands) == 1 {
		return cands[0].candidate, true
	}
	var found *SelectionCandidate
	for i := range cands {
		c := &cands[i].candidate
		if c.kind == candParam && isGlobal(c.param) {
			continue
		}
		if found != nil {
			return SelectionCandidate{}, false
		}
		found = c
	}
	if found == nil {
		return SelectionCandidate{}, false
	}
	return *found, true
}

func (s *SelectionContext) preferLHSOverVictim(hasInfer bool, lhs evaluatedCandidate, victim base.DefId) bool {
	if lhs.evaluation.MustApplyModuloRegions() && s.tcx.Specializes(lhs.candidate.impl, victim) {
		return true
	}
	permitted, marker := implsAreAllowedToOverlap(s.tcx, lhs.candidate.impl, victim)
	if !permitted {
		return false
	}
	if marker {
		return !hasInfer && lhs.evaluation.MustApply()
	}
	return lhs.evaluation.MustApply()
}

// implsAreAllowedToOverlap is rustc impls_are_allowed_to_overlap:
// permitted reports Some, marker the `#[marker]` flavor.
func implsAreAllowedToOverlap(tcx *middle.Ctxt, a, b base.DefId) (permitted, marker bool) {
	h1, h2 := tcx.ImplTraitHeader(a), tcx.ImplTraitHeader(b)
	if h1.TraitRef.Flags()&ty.HasError != 0 || h2.TraitRef.Flags()&ty.HasError != 0 {
		return true, false
	}
	if h1.Polarity != h2.Polarity {
		return false, false
	}
	if tcx.TraitDef(h1.TraitRef.Def).IsMarker && tcx.TraitDef(h2.TraitRef.Def).IsMarker {
		return true, true
	}
	return false, false
}

// sizednessConditions returns the types that must be (Meta)Sized for selfTy
// to be (rustc sizedness_conditions).
func (s *SelectionContext) sizednessConditions(selfTy *ty.Ty, kind middle.SizedTraitKind) []*ty.Ty {
	switch selfTy.Kind() {
	case ty.Uint, ty.Int, ty.Bool, ty.Float, ty.FnDef, ty.FnPtr, ty.RawPtr, ty.Char, ty.Ref,
		ty.Coroutine, ty.CoroutineWitness, ty.Array, ty.Closure, ty.CoroutineClosure, ty.Never, ty.Error:
		return nil
	case ty.Infer:
		if k := selfTy.InferTy().Kind; k == ty.IntVar || k == ty.FloatVar {
			return nil
		}
	case ty.Str, ty.Slice, ty.Dynamic:
		if kind == middle.MetaSizedTrait {
			return nil
		}
		base.Bugf("traits: assembling Sized for unsized type %v", selfTy)
	case ty.Tuple:
		f := selfTy.TupleFields()
		if f.Len() == 0 {
			return nil
		}
		return []*ty.Ty{f.At(f.Len() - 1)}
	case ty.Pat:
		return []*ty.Ty{selfTy.Elem()}
	case ty.Adt:
		if c := s.tcx.AdtSizednessConstraint(selfTy.DefId(), kind); c != nil {
			return []*ty.Ty{ty.Instantiate(c, selfTy.Args())}
		}
		return nil
	}
	base.Bugf("traits: asked to assemble Sized of unexpected type %v", selfTy)
	return nil
}

// copyCloneConditions returns the types that must be Copy/Clone for the
// builtin impl of selfTy (rustc copy_clone_conditions).
func (s *SelectionContext) copyCloneConditions(selfTy *ty.Ty) []*ty.Ty {
	switch selfTy.Kind() {
	case ty.FnDef, ty.FnPtr, ty.Error:
		return nil
	case ty.Tuple:
		return selfTy.TupleFields().Slice()
	case ty.Pat:
		return []*ty.Ty{selfTy.Elem()}
	case ty.Closure:
		return selfTy.ClosureArgs().UpvarTys()
	case ty.CoroutineClosure:
		return selfTy.CoroutineClosureArgs().UpvarTys()
	case ty.Coroutine:
		if s.tcx.CoroutineKind(selfTy.DefId()).GetMovability() != ty.Movable || !s.coroutineCloneEnabled(selfTy.DefId()) {
			base.Bugf("traits: builtin Copy/Clone assembled for coroutine %v", selfTy)
		}
		return []*ty.Ty{selfTy.CoroutineArgs().TupledUpvarsTy(), coroutineWitnessFor(s.tcx, selfTy)}
	case ty.CoroutineWitness:
		return coroutineHiddenTypes(s.tcx, selfTy)
	}
	base.Bugf("traits: asked to assemble builtin Copy/Clone of unexpected type %v", selfTy)
	return nil
}

func (s *SelectionContext) coroutineIsGen(t *ty.Ty) bool {
	if t.Kind() != ty.Coroutine {
		return false
	}
	k := s.tcx.CoroutineKind(t.DefId())
	return k.Tag == ty.DesugaredCoroutine && k.Desugaring == ty.DesugarGen
}

// constituentTypesForAutoTrait returns the types an auto trait must hold
// for, structurally (rustc constituent_types_for_auto_trait).
func (s *SelectionContext) constituentTypesForAutoTrait(t *ty.Ty) []*ty.Ty {
	switch t.Kind() {
	case ty.Uint, ty.Int, ty.Bool, ty.Float, ty.FnDef, ty.FnPtr, ty.Error, ty.Never, ty.Char, ty.Foreign:
		return nil
	case ty.Infer:
		if k := t.InferTy().Kind; k == ty.IntVar || k == ty.FloatVar {
			return nil
		}
	case ty.Str:
		return []*ty.Ty{ty.Types.U8Slice}
	case ty.RawPtr, ty.Ref, ty.Pat, ty.Array, ty.Slice:
		return []*ty.Ty{t.Elem()}
	case ty.Tuple:
		return t.TupleFields().Slice()
	case ty.Closure:
		return []*ty.Ty{s.infcx.ShallowResolve(t.ClosureArgs().TupledUpvarsTy())}
	case ty.CoroutineClosure:
		return []*ty.Ty{s.infcx.ShallowResolve(t.CoroutineClosureArgs().TupledUpvarsTy())}
	case ty.Adt:
		if t.AdtDef().IsPhantomData() {
			return t.Args().Types()
		}
		var out []*ty.Ty
		for _, f := range t.AdtDef().AllFields() {
			out = append(out, ty.Instantiate(s.tcx.TypeOf(f.Did), t.Args()))
		}
		return out
	case ty.Alias:
		if t.AliasKind() == ty.Opaque {
			if s.infcx.CanDefineOpaqueTy(t.DefId()) {
				base.Bugf("traits: auto trait constituents of a definable opaque type")
			}
			return []*ty.Ty{ty.Instantiate(s.tcx.TypeOf(t.DefId()), t.Args())}
		}
	}
	base.Bugf("traits: asked to assemble constituent types of unexpected type %v", t)
	return nil
}

// coroutineWitnessFor returns the witness type of a coroutine (rustc
// Ty::new_coroutine_witness_for_coroutine): the witness takes the
// coroutine's parent (typeck root) arguments.
func coroutineWitnessFor(tcx *middle.Ctxt, coroutine *ty.Ty) *ty.Ty {
	return ty.NewCoroutineWitness(coroutine.DefId(), coroutine.CoroutineArgs().ParentArgs())
}

// coroutineHiddenTypes returns the types saved across suspension points
// of a coroutine witness (rustc coroutine_hidden_types).
// The saved locals come from mir_coroutine_witnesses and are expressed in
// the typeck root's generics, which the witness arguments instantiate.
func coroutineHiddenTypes(tcx *middle.Ctxt, witness *ty.Ty) []*ty.Ty {
	layout := tcx.MirCoroutineWitnesses(witness.DefId())
	if layout == nil {
		return nil
	}
	var out []*ty.Ty
	for _, f := range layout.FieldTys {
		if !f.IgnoreForTraits {
			out = append(out, ty.Instantiate(f.Ty, witness.Args()))
		}
	}
	return out
}

// collectPredicatesForTypes builds `T: trait` for each type, normalized
// (rustc collect_predicates_for_types).
func (s *SelectionContext) collectPredicatesForTypes(env ty.ParamEnv, cause ObligationCause, depth int, trait base.DefId, tys []*ty.Ty) PredicateObligations {
	var out PredicateObligations
	single := len(s.tcx.GenericsOf(trait).OwnParams) == 1
	for _, t := range tys {
		var obls PredicateObligations
		nt := normalizeWithDepthTo(s, env, cause, depth, t, &obls)
		var tr ty.TraitRef
		if single {
			tr = ty.NewTraitRef(trait, ty.TypeArg(nt))
		} else {
			tr = ty.TraitRef{Def: trait, Args: ty.ExtendWithError(s.tcx, trait, []ty.GenericArg{ty.TypeArg(nt)})}
		}
		out = append(out, obls...)
		out = append(out, infer.ObligationWithDepth(cause, depth, env, tr.ToPredicate()))
	}
	return out
}

func (s *SelectionContext) rematchImpl(impl base.DefId, o *Obligation) Normalized[ty.GenericArgs] {
	n, ok := s.matchImpl(impl, s.tcx.ImplTraitHeader(impl), o)
	if !ok {
		base.Bugf("traits: impl %v was matchable against %v but now is not", impl, resolve(s.infcx, o.Predicate))
	}
	return n
}

// matchImpl unifies the obligation's trait ref with the impl's trait ref
// instantiated with fresh variables (rustc match_impl).
func (s *SelectionContext) matchImpl(impl base.DefId, header *ty.ImplTraitHeader, o *Obligation) (Normalized[ty.GenericArgs], bool) {
	oTraitRef := o.Predicate.Trait().TraitRef
	implArgs := s.infcx.FreshArgsForItem(o.Cause.Span, impl)
	traitRef := ty.Instantiate(header.TraitRef, implArgs)
	var nested PredicateObligations
	implTraitRef := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, traitRef, &nested)
	obls, ok := eqTraitRefs(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesNo, oTraitRef, implTraitRef)
	if !ok {
		return Normalized[ty.GenericArgs]{}, false
	}
	if len(obls) > 0 {
		// The cause code is only built when unification produced
		// obligations (most matches produce none).
		code := &infer.ObligationCauseCode{Kind: infer.CauseMatchImpl, Def: impl, Parent: o.Cause.Code}
		for i := range obls {
			obls[i].Cause.Code = code
		}
	}
	nested = append(nested, obls...)
	return Normalized[ty.GenericArgs]{Value: implArgs, Obligations: nested}, true
}

// matchUpcastPrincipal matches the target trait object's bounds against
// the source object for trait upcasting (rustc match_upcast_principal).
// It returns nil, nil for ambiguity.
func (s *SelectionContext) matchUpcastPrincipal(o *Obligation, upcastPrincipal ty.TraitRef, aData, bData ty.ExistentialPredicates) (PredicateObligations, bool, *SelectionError) {
	tcx := s.tcx
	aAuto := map[base.DefId]bool{}
	for _, d := range aData.AutoTraits() {
		aAuto[d] = true
	}
	if p, ok := aData.PrincipalDefId(); ok {
		for _, d := range tcx.SupertraitDefIds(p) {
			if tcx.TraitIsAuto(d) {
				aAuto[d] = true
			}
		}
	}
	var nested PredicateObligations
	upcast := normalizeWithDepthTo(s, o.ParamEnv, o.Cause, o.RecursionDepth+1, upcastPrincipal, &nested)
	for _, bound := range bData.Slice() {
		switch bound.Kind {
		case ty.ExTrait:
			obls, ok := eqExTraitRefs(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, bound.TraitRef(), ty.ErasingSelf(upcast))
			if !ok {
				return nil, false, errUnimplemented
			}
			nested = append(nested, obls...)
		case ty.ExProjection:
			target := bound.Projection()
			var match *ty.ExistentialProjection
			count := 0
			for _, src := range aData.ProjectionBounds() {
				if src.Def != target.Def {
					continue
				}
				ok := infer.ProbeValue(s.infcx, func(infer.Snapshot) bool {
					_, ok := eqExProjections(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, target, src)
					return ok
				})
				if ok {
					count++
					if match == nil {
						src := src
						match = &src
					}
				}
			}
			if match == nil {
				return nil, false, errUnimplemented
			}
			if count > 1 {
				return nil, false, nil
			}
			obls, ok := eqExProjections(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, target, *match)
			if !ok {
				return nil, false, errUnimplemented
			}
			nested = append(nested, obls...)
		case ty.ExAutoTrait:
			if !aAuto[bound.Def] {
				return nil, false, errUnimplemented
			}
		}
	}
	return nested, true, nil
}

func (s *SelectionContext) matchWhereClauseTraitRef(o *Obligation, wc ty.TraitRef) (PredicateObligations, bool) {
	return s.matchPolyTraitRef(o, wc)
}

func (s *SelectionContext) matchPolyTraitRef(o *Obligation, tr ty.TraitRef) (PredicateObligations, bool) {
	return eqTraitRefs(s.infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesNo, o.Predicate.Trait().TraitRef, tr)
}

func (s *SelectionContext) pushStack(prev stackList, o *Obligation) *traitObligationStack {
	fresh := o.Predicate
	if fresh.Flags()&ty.HasInfer != 0 {
		fresh = infer.Freshen(s.fresh(), fresh)
	}
	dfn := prev.cache.nextDfn()
	depth := prev.depth() + 1
	return &traitObligationStack{obligation: o, freshTraitPred: fresh, reachedDepth: depth, previous: prev, dfn: dfn, depth: depth}
}

func (s *SelectionContext) closureTraitRefUnnormalized(selfTy *ty.Ty, fnTrait base.DefId) ty.TraitRef {
	tr, _ := closureTraitRefAndReturnType(fnTrait, selfTy, selfTy.ClosureArgs().Sig(), false)
	return tr
}

// implOrTraitObligations returns the where clauses of an impl or trait
// alias instantiated and normalized (rustc impl_or_trait_obligations).
func (s *SelectionContext) implOrTraitObligations(cause ObligationCause, depth int, env ty.ParamEnv, def base.DefId, args ty.GenericArgs, parent *ty.Predicate) PredicateObligations {
	tcx := s.tcx
	preds := tcx.PredicatesOf(def)
	if preds.Parent.IsValid() {
		base.Bugf("traits: impl_or_trait_obligations of %v with a parent", def)
	}
	clauses := preds.InstantiateOwn(args)
	obls := make(PredicateObligations, 0, len(clauses))
	isCoerceUnsized := tcx.IsLangItem(parent.Trait().Def(), middle.LangItemCoerceUnsized)
	for i, sp := range clauses {
		c := cause
		if !isCoerceUnsized {
			c = cause.DerivedCause(parent, infer.CauseImplDerived, def, i, sp.Span)
		}
		clause := normalizeWithDepthTo(s, env, c, depth, sp.Pred, &obls)
		obls = append(obls, infer.ObligationWithDepth(c, depth, env, clause))
	}
	return obls
}

// shouldStallCoroutine reports whether obligations about coroutine def
// must stay ambiguous because the body defining it is being checked
// (rustc should_stall_coroutine).
func (s *SelectionContext) shouldStallCoroutine(def base.DefId) bool {
	if s.typingMode().Kind != ty.TypingTypeck {
		return false
	}
	for _, d := range s.infcx.DefiningOpaqueTypes() {
		if d == def {
			return true
		}
	}
	return false
}

// matchFreshTraitPreds reports whether current matches previous treating
// fresh variables in previous as wildcards (rustc MatchAgainstFreshVars).
func matchFreshTraitPreds(previous, current *ty.Predicate) bool {
	a, b := previous.Trait(), current.Trait()
	if a.Polarity != b.Polarity || a.Def() != b.Def() {
		return false
	}
	return matchFreshArgs(a.TraitRef.Args, b.TraitRef.Args)
}

func matchFreshArgs(a, b ty.GenericArgs) bool {
	as, bs := a.Slice(), b.Slice()
	if len(as) != len(bs) {
		return false
	}
	for i := range as {
		if as[i].Ty() != nil && bs[i].Ty() != nil {
			if !matchFreshTys(as[i].Ty(), bs[i].Ty()) {
				return false
			}
		} else if as[i].Const() != nil && bs[i].Const() != nil {
			if !matchFreshConsts(as[i].Const(), bs[i].Const()) {
				return false
			}
		} else {
			return false
		}
	}
	return true
}

func matchFreshConsts(a, b *ty.Const) bool {
	if a == b {
		return true
	}
	if a.Kind() == ty.ConstInfer && a.InferConst().Kind == ty.FreshConst {
		return true
	}
	if b.Kind() == ty.ConstInfer && b.InferConst().Kind == ty.FreshConst {
		return false
	}
	if a.Kind() == ty.ConstError || b.Kind() == ty.ConstError {
		return true
	}
	if a.Kind() == ty.ConstUnevaluated && b.Kind() == ty.ConstUnevaluated && a.Unevaluated().Def == b.Unevaluated().Def {
		return matchFreshArgs(a.Unevaluated().Args, b.Unevaluated().Args)
	}
	return false
}

// matchFreshTys is MatchAgainstFreshVars::tys: a fresh variable on the
// left matches anything; otherwise the types must have the same structure.
func matchFreshTys(a, b *ty.Ty) bool {
	if a == b {
		return true
	}
	if a.Kind() == ty.Infer && isFreshKind(a.InferTy().Kind) {
		return true
	}
	if a.Kind() == ty.Error || b.Kind() == ty.Error {
		return true
	}
	if b.Kind() == ty.Infer {
		return false
	}
	if a.Kind() != b.Kind() {
		return false
	}
	switch a.Kind() {
	case ty.Adt, ty.FnDef, ty.Closure, ty.CoroutineClosure, ty.Coroutine, ty.CoroutineWitness, ty.Alias:
		if a.DefId() != b.DefId() || (a.Kind() == ty.Alias && a.AliasKind() != b.AliasKind()) {
			return false
		}
		return matchFreshArgs(a.Args(), b.Args())
	case ty.Array:
		return matchFreshTys(a.Elem(), b.Elem()) && matchFreshConsts(a.ArrayLen(), b.ArrayLen())
	case ty.Slice, ty.Pat:
		return matchFreshTys(a.Elem(), b.Elem()) && (a.Kind() != ty.Pat || a.Pattern() == b.Pattern())
	case ty.RawPtr, ty.Ref:
		return a.Mutbl() == b.Mutbl() && matchFreshTys(a.Elem(), b.Elem())
	case ty.Tuple:
		af, bf := a.TupleFields().Slice(), b.TupleFields().Slice()
		if len(af) != len(bf) {
			return false
		}
		for i := range af {
			if !matchFreshTys(af[i], bf[i]) {
				return false
			}
		}
		return true
	case ty.FnPtr:
		as, bs := a.FnSig(), b.FnSig()
		if as.Abi() != bs.Abi() || as.Safety() != bs.Safety() || as.CVariadic() != bs.CVariadic() {
			return false
		}
		ai, bi := as.InputsAndOutput().Slice(), bs.InputsAndOutput().Slice()
		if len(ai) != len(bi) {
			return false
		}
		for i := range ai {
			if !matchFreshTys(ai[i], bi[i]) {
				return false
			}
		}
		return true
	case ty.Dynamic:
		ap, bp := a.Preds().Slice(), b.Preds().Slice()
		if len(ap) != len(bp) {
			return false
		}
		for i := range ap {
			if ap[i].Kind != bp[i].Kind || ap[i].Def != bp[i].Def || !matchFreshArgs(ap[i].Args, bp[i].Args) {
				return false
			}
			if !ap[i].Term.IsZero() {
				at, bt := ap[i].Term, bp[i].Term
				if at.Ty() != nil && bt.Ty() != nil {
					if !matchFreshTys(at.Ty(), bt.Ty()) {
						return false
					}
				} else if at.Const() != nil && bt.Const() != nil {
					if !matchFreshConsts(at.Const(), bt.Const()) {
						return false
					}
				} else {
					return false
				}
			}
		}
		return true
	}
	return false
}
