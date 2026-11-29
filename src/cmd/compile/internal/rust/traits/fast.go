package traits

import (
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Fast paths: obligations that are decided without a SelectionContext,
// an evaluation stack or a forest node. Every path only answers "holds"
// where selection would succeed with no nested obligations (or with
// nested obligations that hold by the same argument), so it never changes
// inference or errors.

// fastHolds reports whether o (whose predicate is resolved) trivially
// holds, and by which path.
func fastHolds(infcx *infer.InferCtxt, o *Obligation) (fastPathKind, bool) {
	p := o.Predicate
	switch p.Kind() {
	case ty.PredTrait:
		tp := p.Trait()
		if tp.Polarity != ty.Positive {
			return 0, false
		}
		tcx := infcx.Tcx()
		if implicitFastPath(tcx, p, o.ParamEnv) {
			return fastSized, true
		}
		// A where clause of the param env: the param candidate applies
		// with no nested obligations, and any other candidate also
		// succeeds (the goal holds).
		for _, c := range o.ParamEnv.CallerBounds.Slice() {
			if c == p {
				return fastParamEnv, true
			}
		}
		if p.Flags()&(ty.HasInfer|ty.HasFresh) == 0 && evalCacheDefinitelyHolds(infcx, o.ParamEnv, p) {
			return fastEvalCache, true
		}
	case ty.PredWellFormed:
		if t := p.WellFormed().Ty(); t != nil && isTriviallyWf(infcx.Tcx(), t) {
			return fastTriviallyWf, true
		}
		if p.Flags()&(ty.HasInfer|ty.HasFresh) == 0 && evalCacheDefinitelyHolds(infcx, o.ParamEnv, p) {
			return fastEvalCache, true
		}
	}
	return 0, false
}

// wfHoldsGlobally evaluates a well-formedness obligation without
// inference variables and records a definite success in the global
// evaluation cache (which fastHolds consults), so that each type is
// checked once per view and param env instead of once per obligation.
func wfHoldsGlobally(infcx *infer.InferCtxt, o *Obligation) bool {
	if o.Predicate.Flags()&(ty.HasInfer|ty.HasFresh) != 0 || !globalCachesUsable(infcx, o.ParamEnv, o.Predicate) {
		return false
	}
	r, overflow := evaluateObligation(infcx, *o)
	if overflow || !r.MustApplyModuloRegions() {
		return false
	}
	insertEvaluationGlobal(infcx, o.ParamEnv, o.Predicate, r)
	return true
}

// insertEvaluationGlobal records r for pred in the global evaluation cache
// of the inference context's view, and a definite success also for the
// whole program (see the package doc).
func insertEvaluationGlobal(infcx *infer.InferCtxt, env ty.ParamEnv, pred *ty.Predicate, r EvaluationResult) {
	caches := cachesOf(infcx.Tcx())
	k := globalCacheKey{infcx.TypingEnv(env), pred}
	caches.evaluation.insert(k, r)
	if statsEnabled {
		caches.noteInsert(k)
	}
	if r.MustApplyModuloRegions() && !k.env.Mode.View.IsWholeProgram() {
		k.env.Mode.View = ty.WholeProgram
		caches.evaluation.insert(k, r)
	}
}

// evalCacheDefinitelyHolds probes the global evaluation cache for a
// definite success of pred (no inference variables) in env, without
// building a selection context.
func evalCacheDefinitelyHolds(infcx *infer.InferCtxt, env ty.ParamEnv, pred *ty.Predicate) bool {
	if !globalCachesUsable(infcx, env, pred) {
		return false
	}
	r, ok := lookupEvaluation(infcx, env, pred)
	return ok && r.MustApplyModuloRegions()
}

// globalCachesUsable is [SelectionContext.canUseGlobalCaches] without a
// selection context.
func globalCachesUsable(infcx *infer.InferCtxt, env ty.ParamEnv, pred *ty.Predicate) bool {
	if (env.Flags()|pred.Flags())&(ty.HasInfer|ty.HasFresh) != 0 {
		return false
	}
	switch infcx.TypingMode().Kind {
	case ty.TypingTypeck, ty.TypingPostTypeck:
		return len(infcx.DefiningOpaqueTypes()) == 0 || pred.Flags()&(ty.HasTyOpaque|ty.HasTyCoroutine) == 0
	case ty.TypingCoherence:
		return false
	}
	return true
}

// lookupEvaluation reads the global evaluation cache: the entry of the
// inference context's view, else a definite success recorded for the
// whole program when every definition pred names is visible in the view
// (see viewCanName).
func lookupEvaluation(infcx *infer.InferCtxt, env ty.ParamEnv, pred *ty.Predicate) (EvaluationResult, bool) {
	caches := cachesOf(infcx.Tcx())
	k := globalCacheKey{infcx.TypingEnv(env), pred}
	r, ok := caches.evaluation.get(k)
	if !ok && !k.env.Mode.View.IsWholeProgram() {
		view := k.env.Mode.View
		k.env.Mode.View = ty.WholeProgram
		if wr, wok := caches.evaluation.get(k); wok && wr.MustApplyModuloRegions() && viewCanName(infcx.Tcx(), view, pred) {
			r, ok = wr, true
			if statsEnabled {
				caches.evalStats.crossView.Add(1)
			}
		}
		k.env.Mode.View = view
	}
	if statsEnabled {
		caches.noteLookup(&caches.evalStats, k, ok)
	}
	return r, ok
}

// lookupSelection is [lookupEvaluation] for the global selection cache;
// only selected candidates (definite successes) cross views.
func lookupSelection(infcx *infer.InferCtxt, env ty.ParamEnv, pred *ty.Predicate) (selectionResult, bool) {
	caches := cachesOf(infcx.Tcx())
	k := globalCacheKey{infcx.TypingEnv(env), pred}
	r, ok := caches.selection.get(k)
	if !ok && !k.env.Mode.View.IsWholeProgram() {
		view := k.env.Mode.View
		k.env.Mode.View = ty.WholeProgram
		if wr, wok := caches.selection.get(k); wok && wr.ok && viewCanName(infcx.Tcx(), view, pred) {
			r, ok = wr, true
			if statsEnabled {
				caches.selStats.crossView.Add(1)
			}
		}
		k.env.Mode.View = view
	}
	if statsEnabled {
		caches.noteLookup(&caches.selStats, k, ok)
	}
	return r, ok
}

// viewCanName reports whether every definition pred mentions belongs to a
// crate view sees. For such a goal without inference variables, the
// orphan rules confine the impls that can apply to crates owning one of
// those definitions, so a definite success in a wider view (the whole
// program) is also the answer in view.
func viewCanName(tcx *middle.Ctxt, view ty.CrateView, pred *ty.Predicate) bool {
	v := &nameableVisitor{tcx: tcx, view: view}
	if tp, ok := pred.AsTrait(); ok && !tcx.CrateSees(view, tp.Def().Krate) {
		return false
	}
	if pp, ok := pred.AsProjection(); ok && !tcx.CrateSees(view, pp.Alias.Def.Krate) {
		return false
	}
	return !pred.VisitWith(v)
}

type nameableVisitor struct {
	tcx  *middle.Ctxt
	view ty.CrateView
}

// VisitTy stops (returns true) at the first definition outside the view.
func (v *nameableVisitor) VisitTy(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Adt, ty.FnDef, ty.Closure, ty.CoroutineClosure, ty.Coroutine, ty.CoroutineWitness, ty.Alias, ty.Foreign:
		if !v.tcx.CrateSees(v.view, t.DefId().Krate) {
			return true
		}
	case ty.Dynamic:
		for _, e := range t.Preds().Slice() {
			if !v.tcx.CrateSees(v.view, e.Def.Krate) {
				return true
			}
		}
	}
	return ty.SuperVisitTy(v, t)
}

// VisitConst checks unevaluated constants' definitions.
func (v *nameableVisitor) VisitConst(c *ty.Const) bool {
	if c.Kind() == ty.ConstUnevaluated && !v.tcx.CrateSees(v.view, c.Unevaluated().Def.Krate) {
		return true
	}
	return ty.SuperVisitConst(v, c)
}
