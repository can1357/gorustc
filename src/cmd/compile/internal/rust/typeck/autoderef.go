package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Autoderef: a port of rustc_hir_analysis/src/autoderef.rs and
// rustc_hir_typeck/src/autoderef.rs (old trait solver).

// autoderefRecursionLimit is rustc's default recursion_limit.
const autoderefRecursionLimit = 128

// AutoderefKind says how one autoderef step dereferences.
type AutoderefKind uint8

const (
	// AutoderefBuiltin: a true pointer type (`&T`, `*mut T`, `Box<T>`).
	AutoderefBuiltin AutoderefKind = iota
	// AutoderefOverloaded: dispatches to a `Deref` (or `Receiver`) impl.
	AutoderefOverloaded
)

// AutoderefStep is a type that was dereferenced and how.
type AutoderefStep struct {
	Ty   *ty.Ty
	Kind AutoderefKind
}

// Autoderef iterates the types reached by repeatedly dereferencing a type,
// with builtin derefs and the Deref (or Receiver) trait (rustc Autoderef).
type Autoderef struct {
	infcx    *infer.InferCtxt
	span     base.Span
	bodyDef  base.DefId
	paramEnv ty.ParamEnv

	atStart               bool
	reachedRecursionLimit bool
	steps                 []AutoderefStep
	curTy                 *ty.Ty
	obligations           infer.PredicateObligations

	includeRawPointers bool
	useReceiverTrait   bool
}

// newAutoderef starts autoderef of baseTy (rustc Autoderef::new).
func newAutoderef(infcx *infer.InferCtxt, env ty.ParamEnv, body base.DefId, span base.Span, baseTy *ty.Ty) *Autoderef {
	return &Autoderef{
		infcx: infcx, span: span, bodyDef: body, paramEnv: env,
		atStart: true,
		curTy:   infer.ResolveVarsIfPossible(infcx, baseTy),
	}
}

// autoderef starts autoderef of baseTy in this body.
func (fcx *FnCtxt) autoderef(span base.Span, baseTy *ty.Ty) *Autoderef {
	return newAutoderef(fcx.infcx, fcx.paramEnv, fcx.bodyDefId, span, baseTy)
}

// Next returns the next type and the number of steps taken to reach it;
// the first call returns the base type with 0 steps.
func (a *Autoderef) Next() (*ty.Ty, int, bool) {
	if a.atStart {
		a.atStart = false
		return a.curTy, 0, true
	}
	if len(a.steps) > autoderefRecursionLimit {
		a.reachedRecursionLimit = true
		return nil, 0, false
	}
	// Under the old solver a type variable never derefs (rustc's
	// has_opaques_with_sub_unified_hidden_type is new-solver only).
	if a.curTy.IsTyVar() {
		return nil, 0, false
	}
	var kind AutoderefKind
	var newTy *ty.Ty
	if t, ok := a.curTy.BuiltinDeref(a.includeRawPointers); ok {
		kind, newTy = AutoderefBuiltin, t
	} else if t := a.overloadedDerefTy(a.curTy); t != nil {
		kind, newTy = AutoderefOverloaded, t
	} else {
		return nil, 0, false
	}
	a.steps = append(a.steps, AutoderefStep{a.curTy, kind})
	a.curTy = newTy
	return a.curTy, len(a.steps), true
}

func (a *Autoderef) overloadedDerefTy(t *ty.Ty) *ty.Ty {
	tcx := a.infcx.Tcx()
	if t.HasError() {
		return nil
	}
	var trait, target base.DefId
	var ok1, ok2 bool
	if a.useReceiverTrait {
		trait, ok1 = tcx.LangItem(middle.LangItemReceiver)
		target, ok2 = tcx.LangItem(middle.LangItemReceiverTarget)
	} else {
		trait, ok1 = tcx.LangItem(middle.LangItemDeref)
		target, ok2 = tcx.LangItem(middle.LangItemDerefTarget)
	}
	if !ok1 || !ok2 {
		return nil
	}
	cause := infer.MiscCause(a.span, a.bodyDef)
	o := infer.NewObligation(cause, a.paramEnv, ty.NewTraitRef(trait, ty.TypeArg(t)).ToPredicate())
	if !traits.PredicateMayHold(a.infcx, o) {
		return nil
	}
	n, obls, ok := a.normalizeTy(ty.NewProjection(target, ty.NewArgsFromTys(t)))
	if !ok {
		return nil
	}
	a.obligations = append(a.obligations, obls...)
	return infer.ResolveVarsIfPossible(a.infcx, n)
}

// normalizeTy normalizes t in a fresh obligation context and returns the
// still pending obligations; false if normalization produced errors.
func (a *Autoderef) normalizeTy(t *ty.Ty) (*ty.Ty, infer.PredicateObligations, bool) {
	ocx := traits.NewObligationCtxt(a.infcx)
	cause := infer.MiscCause(a.span, a.bodyDef)
	n := traits.OcxNormalize(ocx, cause, a.paramEnv, t)
	if errs := ocx.TryEvaluateObligations(); len(errs) > 0 {
		return nil, nil, false
	}
	return n, ocx.PendingObligations(), true
}

// FinalTy returns the type reached last (possibly a type variable).
func (a *Autoderef) FinalTy() *ty.Ty { return a.curTy }

// StepCount returns the number of derefs taken.
func (a *Autoderef) StepCount() int { return len(a.steps) }

// Obligations returns the obligations collected by overloaded steps.
func (a *Autoderef) Obligations() infer.PredicateObligations { return a.obligations }

// Steps returns the dereferenced types and step kinds.
func (a *Autoderef) Steps() []AutoderefStep { return a.steps }

// Span returns the span autoderef was started at.
func (a *Autoderef) Span() base.Span { return a.span }

// ReachedRecursionLimit reports whether iteration stopped at the limit.
func (a *Autoderef) ReachedRecursionLimit() bool { return a.reachedRecursionLimit }

// IncludeRawPointers makes autoderef also dereference raw pointers.
func (a *Autoderef) IncludeRawPointers() *Autoderef { a.includeRawPointers = true; return a }

// UseReceiverTrait makes autoderef use Receiver/Receiver::Target instead
// of Deref/Deref::Target.
func (a *Autoderef) UseReceiverTrait() *Autoderef { a.useReceiverTrait = true; return a }

// tryOverloadedDeref looks up `Deref::deref` for baseTy.
func (fcx *FnCtxt) tryOverloadedDeref(span base.Span, baseTy *ty.Ty) (infer.InferOk[MethodCallee], bool) {
	return fcx.tryOverloadedPlaceOp(span, baseTy, nil, PlaceOpDeref)
}

// adjustSteps returns the adjustments of the autoderef steps taken,
// registering their obligations.
func (fcx *FnCtxt) adjustSteps(a *Autoderef) []ty.Adjustment {
	return registerInferOk(fcx.rootCtxt, fcx.adjustStepsAsInferOk(a))
}

// adjustStepsAsInferOk returns the adjustments of the autoderef steps
// taken and the obligations of the overloaded derefs.
func (fcx *FnCtxt) adjustStepsAsInferOk(a *Autoderef) infer.InferOk[[]ty.Adjustment] {
	steps := a.Steps()
	if len(steps) == 0 {
		return infer.InferOk[[]ty.Adjustment]{}
	}
	var obls infer.PredicateObligations
	out := make([]ty.Adjustment, len(steps))
	for i, s := range steps {
		target := a.FinalTy()
		if i+1 < len(steps) {
			target = steps[i+1].Ty
		}
		kind := ty.AdjustBuiltinDeref
		if s.Kind == AutoderefOverloaded {
			if ok, found := fcx.tryOverloadedDeref(a.Span(), s.Ty); found {
				obls = append(obls, ok.Obligations...)
				if out := ok.Value.Sig.Output(); out.Kind() == ty.Ref {
					kind = ty.AdjustOverloadedDeref(out.Mutbl(), a.Span())
				}
			}
		}
		out[i] = ty.Adjustment{Kind: kind, Target: target}
	}
	return infer.InferOk[[]ty.Adjustment]{Value: out, Obligations: obls}
}
