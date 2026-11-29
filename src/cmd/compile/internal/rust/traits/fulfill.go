package traits

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_trait_selection/src/traits/fulfill.rs.

// pendingObligation is an obligation with the inference variables its
// processing is stalled on (rustc PendingPredicateObligation).
type pendingObligation struct {
	obligation Obligation
	stalledOn  []infer.TyOrConstInferVar
}

func (p pendingObligation) CacheKey() infer.ObligationKey { return p.obligation.Key() }

// FulfillmentContext tracks obligations to prove and processes them to a
// fixpoint (rustc FulfillmentContext). It is used by one goroutine.
type FulfillmentContext struct {
	predicates       *ObligationForest[pendingObligation, infer.ObligationKey]
	usableInSnapshot int
	// proc is the processor of the last TryEvaluateObligations, reused
	// while the inference context is the same.
	proc fulfillProcessor
}

// NewFulfillmentContext returns an empty fulfillment context for infcx.
func NewFulfillmentContext(infcx *infer.InferCtxt) *FulfillmentContext {
	if statsEnabled {
		tstats.fulfillmentContexts.Add(1)
	}
	return &FulfillmentContext{
		predicates:       NewObligationForest[pendingObligation, infer.ObligationKey](),
		usableInSnapshot: infcx.NumOpenSnapshots(),
	}
}

// reset empties the context for reuse (see ObligationCtxt.Reset).
func (f *FulfillmentContext) reset(infcx *infer.InferCtxt) {
	f.predicates.reset()
	f.usableInSnapshot = infcx.NumOpenSnapshots()
}

// RegisterPredicateObligation registers an obligation to prove.
func (f *FulfillmentContext) RegisterPredicateObligation(infcx *infer.InferCtxt, o Obligation) {
	if f.usableInSnapshot != infcx.NumOpenSnapshots() {
		base.Bugf("traits: fulfillment context used in a different snapshot")
	}
	o.Predicate = resolve(infcx, o.Predicate)
	if statsEnabled {
		tstats.registered.Add(1)
	}
	if k, ok := fastHolds(infcx, &o); ok {
		if statsEnabled {
			tstats.fast[k].Add(1)
		}
		return
	}
	f.predicates.RegisterObligation(pendingObligation{obligation: o})
}

// RegisterPredicateObligations registers several obligations.
func (f *FulfillmentContext) RegisterPredicateObligations(infcx *infer.InferCtxt, os PredicateObligations) {
	for _, o := range os {
		f.RegisterPredicateObligation(infcx, o)
	}
}

// RegisterBound registers `t: def`.
func (f *FulfillmentContext) RegisterBound(infcx *infer.InferCtxt, env ty.ParamEnv, t *ty.Ty, def base.DefId, cause ObligationCause) {
	f.RegisterPredicateObligation(infcx, infer.NewObligation(cause, env, ty.NewTraitRef(def, ty.TypeArg(t)).ToPredicate()))
}

// TryEvaluateObligations processes obligations until no progress is made
// and returns the errors found (rustc try_evaluate_obligations /
// select_where_possible).
func (f *FulfillmentContext) TryEvaluateObligations(infcx *infer.InferCtxt) []*FulfillmentError {
	if !f.predicates.HasPendingObligations() {
		return nil
	}
	p := &f.proc
	if p.selcx == nil || p.selcx.infcx != infcx {
		p.selcx = NewSelectionContext(infcx)
	}
	out := ProcessObligations(f.predicates, p)
	// The fulfillment context may outlive its inference context (which
	// may be released and its slab fresheners reissued): keep no
	// freshener between calls.
	p.selcx.dropFreshener()
	return toFulfillmentErrors(out.Errors)
}

// CollectRemainingErrors turns every pending obligation into an
// ambiguity error and removes it (rustc collect_remaining_errors).
func (f *FulfillmentContext) CollectRemainingErrors(infcx *infer.InferCtxt) []*FulfillmentError {
	return toFulfillmentErrors(ToErrors(f.predicates, fulfillErr{code: CodeAmbiguity}))
}

// EvaluateObligationsErrorOnAmbiguity processes all obligations; any that
// remain ambiguous are errors (rustc evaluate_obligations_error_on_ambiguity
// / select_all_or_error).
func (f *FulfillmentContext) EvaluateObligationsErrorOnAmbiguity(infcx *infer.InferCtxt) []*FulfillmentError {
	if errs := f.TryEvaluateObligations(infcx); len(errs) > 0 {
		return errs
	}
	return f.CollectRemainingErrors(infcx)
}

// HasPendingObligations reports whether obligations remain.
func (f *FulfillmentContext) HasPendingObligations() bool {
	return f.predicates.HasPendingObligations()
}

// PendingObligations returns the pending obligations.
func (f *FulfillmentContext) PendingObligations() PredicateObligations {
	ps := f.predicates.PendingObligations()
	out := make(PredicateObligations, len(ps))
	for i, p := range ps {
		out[i] = p.obligation
	}
	return out
}

// DrainStalledObligationsForCoroutines removes and returns the pending
// obligations mentioning coroutines defined by the body being type
// checked (rustc drain_stalled_obligations_for_coroutines).
func (f *FulfillmentContext) DrainStalledObligationsForCoroutines(infcx *infer.InferCtxt) PredicateObligations {
	if infcx.TypingMode().Kind != ty.TypingTypeck {
		return nil
	}
	stalled := infcx.DefiningOpaqueTypes()
	if len(stalled) == 0 {
		return nil
	}
	p := &drainProcessor{infcx: infcx, stalled: stalled}
	out := ProcessObligations(f.predicates, p)
	if len(out.Errors) > 0 {
		base.Bugf("traits: errors draining stalled coroutine obligations")
	}
	return p.removed
}

type drainProcessor struct {
	infcx   *infer.InferCtxt
	stalled []base.DefId
	removed PredicateObligations
}

func (*drainProcessor) SkippableObligations(int, func(int) *pendingObligation) int { return 0 }

func (d *drainProcessor) NeedsProcessObligation(p *pendingObligation) bool {
	pred := resolve(d.infcx, p.obligation.Predicate)
	if pred.Flags()&ty.HasTyCoroutine == 0 {
		return false
	}
	v := &stalledOnCoroutines{stalled: d.stalled, seen: map[*ty.Ty]bool{}}
	return pred.VisitWith(v)
}

func (d *drainProcessor) ProcessObligation(p *pendingObligation) ProcessResult[pendingObligation, fulfillErr] {
	d.removed = append(d.removed, p.obligation)
	return ProcessResult[pendingObligation, fulfillErr]{Kind: ProcessChanged}
}

func (d *drainProcessor) ProcessBackedge(cycle []*pendingObligation) (fulfillErr, bool) {
	for _, c := range cycle {
		d.removed = append(d.removed, c.obligation)
	}
	return fulfillErr{}, false
}

type stalledOnCoroutines struct {
	stalled []base.DefId
	seen    map[*ty.Ty]bool
}

func (v *stalledOnCoroutines) VisitTy(t *ty.Ty) bool {
	if v.seen[t] {
		return false
	}
	v.seen[t] = true
	if t.Kind() == ty.Coroutine {
		for _, d := range v.stalled {
			if d == t.DefId() {
				return true
			}
		}
	}
	if t.Flags()&ty.HasTyCoroutine != 0 {
		return ty.SuperVisitTy(v, t)
	}
	return false
}

func (v *stalledOnCoroutines) VisitConst(c *ty.Const) bool { return ty.SuperVisitConst(v, c) }

func toFulfillmentErrors(errs []ForestError[pendingObligation, fulfillErr]) []*FulfillmentError {
	if len(errs) == 0 {
		return nil
	}
	out := make([]*FulfillmentError, len(errs))
	for i, e := range errs {
		bt := e.Backtrace
		o := bt[0].obligation
		root := o
		if len(bt) > 1 {
			root = bt[len(bt)-1].obligation
		}
		out[i] = &FulfillmentError{Obligation: o, RootObligation: root, Code: e.Err.code, Select: e.Err.sel, Overflow: e.Err.overflow}
	}
	return out
}

type fulfillProcessor struct {
	selcx *SelectionContext
	// children is the reused buffer of changedWith.
	children []pendingObligation
	// vars is the reused visitor of argsInferVars.
	vars inferVarCollector
}

type fulfillResult = ProcessResult[pendingObligation, fulfillErr]

func (p *fulfillProcessor) SkippableObligations(n int, at func(int) *pendingObligation) int {
	infcx := p.selcx.infcx
	i := 0
	for i < n {
		o := at(i)
		if len(o.stalledOn) != 1 || !infcx.IsTyInferVarDefinitelyUnchanged(o.stalledOn[0]) {
			break
		}
		i++
	}
	return i
}

func (p *fulfillProcessor) NeedsProcessObligation(o *pendingObligation) bool {
	switch len(o.stalledOn) {
	case 0:
		return true
	case 1:
		if p.selcx.infcx.TyOrConstInferVarChanged(o.stalledOn[0]) {
			return true
		}
	default:
		for _, v := range o.stalledOn {
			if p.selcx.infcx.TyOrConstInferVarChanged(v) {
				return true
			}
		}
	}
	if statsEnabled {
		tstats.stalledSkips.Add(1)
	}
	return false
}

// changedWith is the result for a processed obligation with nested
// obligations os: those decided by a fast path are dropped, the rest
// become children in the processor's scratch buffer (the forest registers
// them before processing the next obligation).
func (p *fulfillProcessor) changedWith(parent *Obligation, os PredicateObligations) fulfillResult {
	if statsEnabled {
		tstats.children.Add(int64(len(os)))
	}
	out := p.children[:0]
	infcx := p.selcx.infcx
	for _, o := range os {
		o.SetDepthFromParent(parent.RecursionDepth)
		if o.Predicate.Flags()&ty.HasInfer != 0 {
			o.Predicate = resolve(infcx, o.Predicate)
		}
		if k, ok := fastHolds(infcx, &o); ok {
			if statsEnabled {
				tstats.fast[k].Add(1)
			}
			continue
		}
		out = append(out, pendingObligation{obligation: o})
	}
	p.children = out[:0]
	return fulfillResult{Kind: ProcessChanged, Children: out}
}

func changed(c []pendingObligation) fulfillResult {
	return fulfillResult{Kind: ProcessChanged, Children: c}
}

var unchangedResult = fulfillResult{Kind: ProcessUnchanged}

func errorResult(code FulfillmentErrorCode, sel *SelectionError) fulfillResult {
	return fulfillResult{Kind: ProcessError, Err: fulfillErr{code: code, sel: sel}}
}

func (p *fulfillProcessor) ProcessObligation(po *pendingObligation) fulfillResult {
	if statsEnabled {
		tstats.processed.Add(1)
	}
	po.stalledOn = po.stalledOn[:0]
	infcx := p.selcx.infcx
	tcx := p.selcx.tcx
	o := &po.obligation
	if o.Predicate.Flags()&ty.HasInfer != 0 {
		o.Predicate = resolve(infcx, o.Predicate)
	}
	if k, ok := fastHolds(infcx, o); ok {
		if statsEnabled {
			tstats.fast[k].Add(1)
		}
		return changed(nil)
	}
	if o.Predicate.Flags()&ty.HasAlias != 0 {
		var obls PredicateObligations
		pred := normalizeWithDepthTo(p.selcx, o.ParamEnv, o.Cause, o.RecursionDepth+1, o.Predicate, &obls)
		if pred != o.Predicate {
			obls = append(obls, o.With(pred))
			return p.changedWith(o, obls)
		}
	}
	pred := o.Predicate
	switch pred.Kind() {
	case ty.PredTrait:
		return p.processTraitObligation(o, &po.stalledOn)
	case ty.PredProjection:
		return p.processProjectionObligation(o, &po.stalledOn)
	case ty.PredDynCompatible:
		if !tcx.IsDynCompatible(pred.DynCompatible()) {
			return errorResult(CodeSelect, errUnimplemented)
		}
		return changed(nil)
	case ty.PredAmbiguous:
		return unchangedResult
	case ty.PredConstArgHasType:
		ct, want := pred.ConstArgHasType()
		ct = infcx.ShallowResolveConst(ct)
		ctTy, kind := constArgType(infcx, ct, o.ParamEnv)
		switch kind {
		case constTyInfer:
			v, _ := infer.TyOrConstInferVarFromConst(ct)
			po.stalledOn = append(po.stalledOn[:0], v)
			return unchangedResult
		case constTyIgnore:
			return changed(nil)
		}
		obls, ok := eqTys(infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, ctTy, want)
		if !ok {
			return errorResult(CodeSelect, &SelectionError{Kind: SelConstArgHasWrongType})
		}
		return p.changedWith(o, obls)
	}
	if !withinRecursionLimit(o.RecursionDepth) {
		reportOverflow(*o)
	}
	switch pred.Kind() {
	case ty.PredWellFormed:
		if wfHoldsGlobally(infcx, o) {
			if statsEnabled {
				tstats.wfEvaluated.Add(1)
			}
			return changed(nil)
		}
		obls, ok := wfObligations(infcx, o.ParamEnv, o.Cause, o.RecursionDepth+1, pred.WellFormed())
		if !ok {
			v, _ := infer.TyOrConstInferVarFromArg(pred.WellFormed().Arg())
			po.stalledOn = append(po.stalledOn[:0], v)
			return unchangedResult
		}
		return p.changedWith(o, obls)
	case ty.PredSubtype, ty.PredCoerce:
		var obls PredicateObligations
		var err error
		var stalled bool
		if pred.Kind() == ty.PredSubtype {
			obls, err, stalled = infcx.SubtypePredicate(o.Cause, o.ParamEnv, pred)
		} else {
			obls, err, stalled = infcx.CoercePredicate(o.Cause, o.ParamEnv, pred)
		}
		if stalled {
			var a, b *ty.Ty
			if pred.Kind() == ty.PredSubtype {
				a, b, _ = pred.Subtype()
			} else {
				a, b = pred.Coerce()
			}
			va, _ := infer.TyOrConstInferVarFromTy(infcx.ShallowResolve(a))
			vb, _ := infer.TyOrConstInferVarFromTy(infcx.ShallowResolve(b))
			po.stalledOn = append(po.stalledOn[:0], va, vb)
			return unchangedResult
		}
		if err != nil {
			return errorResult(CodeSubtype, nil)
		}
		return p.changedWith(o, obls)
	case ty.PredConstEvaluatable:
		c := pred.ConstEvaluatable()
		switch isConstEvaluatable(infcx, c, o.ParamEnv) {
		case constEvaluatableOk:
			return changed(nil)
		case constEvaluatableMentionsInfer:
			po.stalledOn = po.stalledOn[:0]
			for a := range ty.Walk(ty.ConstArg(c)) {
				if v, ok := infer.TyOrConstInferVarFromArg(a); ok {
					po.stalledOn = append(po.stalledOn, v)
				}
			}
			return unchangedResult
		}
		return errorResult(CodeSelect, &SelectionError{Kind: SelNotConstEvaluatable})
	case ty.PredConstEquate:
		return p.processConstEquate(o, &po.stalledOn)
	}
	base.Bugf("traits: fulfilling unexpected predicate %v", pred)
	return unchangedResult
}

func (p *fulfillProcessor) processConstEquate(o *Obligation, stalledOn *[]infer.TyOrConstInferVar) fulfillResult {
	infcx := p.selcx.infcx
	c1, c2 := o.Predicate.ConstEquate()
	if c1.Kind() != ty.ConstUnevaluated && c2.Kind() != ty.ConstUnevaluated {
		if obls, ok := eqConsts(infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, c1, c2); ok {
			return p.changedWith(o, obls)
		}
	}
	eval := func(c *ty.Const) (*ty.Const, evalConstKind) {
		if c.Kind() != ty.ConstUnevaluated {
			return c, evalConstOk
		}
		r, k := tryEvaluateConst(infcx, c, o.ParamEnv)
		if k == evalConstHasGenericsOrInfers {
			for _, a := range c.Unevaluated().Args.Slice() {
				if v, ok := infer.TyOrConstInferVarFromArg(a); ok {
					*stalledOn = append(*stalledOn, v)
				}
			}
		}
		return r, k
	}
	e1, k1 := eval(c1)
	e2, k2 := eval(c2)
	switch {
	case k1 == evalConstOk && k2 == evalConstOk:
		obls, ok := eqConsts(infcx, o.Cause, o.ParamEnv, infer.DefineOpaqueTypesYes, e1, e2)
		if !ok {
			return errorResult(CodeConstEquate, nil)
		}
		return p.changedWith(o, obls)
	case k1 == evalConstFailure || k2 == evalConstFailure:
		return errorResult(CodeSelect, &SelectionError{Kind: SelNotConstEvaluatable})
	}
	if c1.Flags()&ty.HasInfer != 0 || c2.Flags()&ty.HasInfer != 0 {
		return unchangedResult
	}
	return errorResult(CodeConstEquate, nil)
}

func (p *fulfillProcessor) ProcessBackedge(cycle []*pendingObligation) (fulfillErr, bool) {
	for _, c := range cycle {
		if !p.selcx.coinductivePredicate(c.obligation.Predicate) {
			return fulfillErr{code: CodeCycle}, true
		}
	}
	return fulfillErr{}, false
}

func (p *fulfillProcessor) processTraitObligation(o *Obligation, stalledOn *[]infer.TyOrConstInferVar) fulfillResult {
	infcx := p.selcx.infcx
	if o.Predicate.Flags()&ty.HasFreeLocalNames == 0 {
		if predicateMustHoldConsideringRegions(infcx, *o) {
			return changed(nil)
		}
	}
	if tp := o.Predicate.Trait(); tp.SelfTy().IsTyVar() {
		// Selection is ambiguous for an unresolved self type before any
		// candidate is assembled (rustc assemble_candidates); stall on the
		// arguments' variables directly. The predicate was resolved by
		// ProcessObligation.
		if statsEnabled {
			tstats.tyVarStalls.Add(1)
		}
		*stalledOn = p.argsInferVars(tp.TraitRef.Args, (*stalledOn)[:0])
		return unchangedResult
	}
	if statsEnabled {
		noteSlowTrait(o.Predicate.Trait())
	}
	src, err := p.selcx.Select(*o)
	switch {
	case err != nil:
		return errorResult(CodeSelect, err)
	case src == nil:
		*stalledOn = p.argsInferVars(o.Predicate.Trait().TraitRef.Args, (*stalledOn)[:0])
		return unchangedResult
	}
	return p.changedWith(o, src.Nested)
}

func (p *fulfillProcessor) processProjectionObligation(o *Obligation, stalledOn *[]infer.TyOrConstInferVar) fulfillResult {
	infcx := p.selcx.infcx
	if o.Predicate.Flags()&ty.HasFreeLocalNames == 0 {
		if predicateMustHoldConsideringRegions(infcx, *o) {
			pp := o.Predicate.Projection()
			infcx.ProjectionCache().Complete(p.selcx.projectionCacheKey(pp.Alias, o.ParamEnv), middle.EvaluatedToOk)
			return changed(nil)
		}
	}
	r := polyProjectAndUnifyTerm(p.selcx, *o)
	switch r.kind {
	case projectHolds:
		if len(r.obligations) == 0 {
			return changed(nil)
		}
		input := resolve(infcx, o.Predicate).Projection().Alias
		allSame := true
		for _, sub := range r.obligations {
			pp, ok := sub.Predicate.AsProjection()
			if !ok || resolve(infcx, pp.Alias) != input {
				allSame = false
				break
			}
		}
		if allSame {
			return errorResult(CodeAmbiguity, nil)
		}
		return p.changedWith(o, r.obligations)
	case projectFailedNormalization:
		*stalledOn = p.argsInferVars(o.Predicate.Projection().Alias.Args, (*stalledOn)[:0])
		return unchangedResult
	case projectRecursive:
		return p.changedWith(o, PredicateObligations{*o})
	}
	return errorResult(CodeProject, nil)
}

// argsInferVars collects the inference variables of args (rustc
// args_infer_vars) into out, using the processor's reusable visitor.
func (p *fulfillProcessor) argsInferVars(args ty.GenericArgs, out []infer.TyOrConstInferVar) []infer.TyOrConstInferVar {
	if args.Flags()&ty.HasInfer == 0 {
		return out
	}
	args = resolve(p.selcx.infcx, args)
	c := &p.vars
	c.out, c.start = out, len(out)
	args.VisitWith(c)
	out, c.out = c.out, nil
	return out
}

// inferVarCollector gathers the distinct inference variables of the
// values it visits, skipping subtrees without inference variables.
type inferVarCollector struct {
	out   []infer.TyOrConstInferVar
	start int
}

func (c *inferVarCollector) add(v infer.TyOrConstInferVar) {
	if !slices.Contains(c.out[c.start:], v) {
		c.out = append(c.out, v)
	}
}

func (c *inferVarCollector) VisitTy(t *ty.Ty) bool {
	if t.Flags()&ty.HasInfer == 0 {
		return false
	}
	if v, ok := infer.TyOrConstInferVarFromTy(t); ok {
		c.add(v)
		return false
	}
	return ty.SuperVisitTy(c, t)
}

func (c *inferVarCollector) VisitConst(k *ty.Const) bool {
	if k.Flags()&ty.HasInfer == 0 {
		return false
	}
	if v, ok := infer.TyOrConstInferVarFromConst(k); ok {
		c.add(v)
		return false
	}
	return ty.SuperVisitConst(c, k)
}
