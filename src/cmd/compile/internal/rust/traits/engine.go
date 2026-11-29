package traits

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_trait_selection/src/traits/engine.rs (ObligationCtxt) and
// query/evaluate_obligation.rs (InferCtxtExt).

// ObligationCtxt bundles an inference context and a fulfillment context
// (rustc ObligationCtxt).
type ObligationCtxt struct {
	Infcx  *infer.InferCtxt
	engine *FulfillmentContext
}

// NewObligationCtxt returns an obligation context over infcx.
func NewObligationCtxt(infcx *infer.InferCtxt) *ObligationCtxt {
	return &ObligationCtxt{Infcx: infcx, engine: NewFulfillmentContext(infcx)}
}

// Reset drops every pending obligation and makes the context usable at
// the current snapshot depth of its inference context, keeping the
// fulfillment context's storage: one ObligationCtxt can serve a sequence
// of probes (each probe must call Reset first or evaluate to completion).
func (o *ObligationCtxt) Reset() { o.engine.reset(o.Infcx) }

// Engine returns the underlying fulfillment context.
func (o *ObligationCtxt) Engine() *FulfillmentContext { return o.engine }

// RegisterObligation registers an obligation.
func (o *ObligationCtxt) RegisterObligation(ob Obligation) {
	o.engine.RegisterPredicateObligation(o.Infcx, ob)
}

// RegisterObligations registers obligations.
func (o *ObligationCtxt) RegisterObligations(obs PredicateObligations) {
	o.engine.RegisterPredicateObligations(o.Infcx, obs)
}

// RegisterBound registers `t: def`.
func (o *ObligationCtxt) RegisterBound(cause ObligationCause, env ty.ParamEnv, t *ty.Ty, def base.DefId) {
	o.engine.RegisterBound(o.Infcx, env, t, def, cause)
}

// RegisterInferOkObligations registers the obligations of ok and returns
// its value.
func RegisterInferOkObligations[T any](o *ObligationCtxt, ok infer.InferOk[T]) T {
	o.RegisterObligations(ok.Obligations)
	return ok.Value
}

// OcxNormalize normalizes v registering the obligations (rustc
// ObligationCtxt::normalize).
func OcxNormalize[T ty.Foldable[T]](o *ObligationCtxt, cause ObligationCause, env ty.ParamEnv, v T) T {
	n := Normalize(o.Infcx, cause, env, v)
	o.RegisterObligations(n.Obligations)
	return n.Value
}

// DeeplyNormalize normalizes v and proves the resulting obligations
// (rustc ObligationCtxt::deeply_normalize).
func OcxDeeplyNormalize[T ty.Foldable[T]](o *ObligationCtxt, cause ObligationCause, env ty.ParamEnv, v T) (T, []*FulfillmentError) {
	return DeeplyNormalize(o.Infcx, cause, env, v, o.engine)
}

// StructurallyNormalizeTy normalizes the outermost alias of t (rustc
// ObligationCtxt::structurally_normalize_ty).
func (o *ObligationCtxt) StructurallyNormalizeTy(cause ObligationCause, env ty.ParamEnv, t *ty.Ty) (*ty.Ty, []*FulfillmentError) {
	return StructurallyNormalizeTy(o.Infcx, cause, env, t, o.engine)
}

// StructurallyNormalizeConst normalizes the outermost alias of c.
func (o *ObligationCtxt) StructurallyNormalizeConst(cause ObligationCause, env ty.ParamEnv, c *ty.Const) (*ty.Const, []*FulfillmentError) {
	return StructurallyNormalizeConst(o.Infcx, cause, env, c, o.engine)
}

// StructurallyNormalizeTerm normalizes the outermost alias of t.
func (o *ObligationCtxt) StructurallyNormalizeTerm(cause ObligationCause, env ty.ParamEnv, t ty.Term) (ty.Term, []*FulfillmentError) {
	return StructurallyNormalizeTerm(o.Infcx, cause, env, t, o.engine)
}

// Eq equates two types, registering the resulting obligations.
func (o *ObligationCtxt) Eq(cause ObligationCause, env ty.ParamEnv, expected, actual *ty.Ty) error {
	obls, err := o.Infcx.At(cause, env).Eq(infer.DefineOpaqueTypesYes, expected, actual)
	if err != nil {
		return err
	}
	o.RegisterObligations(obls)
	return nil
}

// EqTraitRefs equates two trait refs.
func (o *ObligationCtxt) EqTraitRefs(cause ObligationCause, env ty.ParamEnv, expected, actual ty.TraitRef) error {
	obls, err := o.Infcx.At(cause, env).EqTraitRefs(infer.DefineOpaqueTypesYes, expected, actual)
	if err != nil {
		return err
	}
	o.RegisterObligations(obls)
	return nil
}

// EqArgs equates two argument lists.
func (o *ObligationCtxt) EqArgs(cause ObligationCause, env ty.ParamEnv, expected, actual ty.GenericArgs) error {
	obls, err := o.Infcx.At(cause, env).EqArgs(infer.DefineOpaqueTypesYes, expected, actual)
	if err != nil {
		return err
	}
	o.RegisterObligations(obls)
	return nil
}

// EqTerms equates two terms.
func (o *ObligationCtxt) EqTerms(cause ObligationCause, env ty.ParamEnv, expected, actual ty.Term) error {
	obls, err := o.Infcx.At(cause, env).EqTerm(infer.DefineOpaqueTypesYes, expected, actual)
	if err != nil {
		return err
	}
	o.RegisterObligations(obls)
	return nil
}

// Sub relates expected <: actual.
func (o *ObligationCtxt) Sub(cause ObligationCause, env ty.ParamEnv, expected, actual *ty.Ty) error {
	obls, err := o.Infcx.SubRaw(cause, env, infer.DefineOpaqueTypesYes, expected, actual)
	if err != nil {
		return err
	}
	o.RegisterObligations(obls)
	return nil
}

// Sup relates expected :> actual.
func (o *ObligationCtxt) Sup(cause ObligationCause, env ty.ParamEnv, expected, actual *ty.Ty) error {
	obls, err := o.Infcx.SupRaw(cause, env, infer.DefineOpaqueTypesYes, expected, actual)
	if err != nil {
		return err
	}
	o.RegisterObligations(obls)
	return nil
}

// Lub computes the least upper bound of two types.
func (o *ObligationCtxt) Lub(cause ObligationCause, env ty.ParamEnv, expected, actual *ty.Ty) (*ty.Ty, error) {
	ok, err := o.Infcx.At(cause, env).Lub(expected, actual)
	if err != nil {
		return nil, err
	}
	return RegisterInferOkObligations(o, ok), nil
}

// TryEvaluateObligations makes as much progress as possible and returns
// the errors found (rustc try_evaluate_obligations).
func (o *ObligationCtxt) TryEvaluateObligations() []*FulfillmentError {
	return o.engine.TryEvaluateObligations(o.Infcx)
}

// EvaluateObligationsErrorOnAmbiguity proves all obligations, treating
// remaining ambiguity as errors (rustc
// evaluate_obligations_error_on_ambiguity).
func (o *ObligationCtxt) EvaluateObligationsErrorOnAmbiguity() []*FulfillmentError {
	return o.engine.EvaluateObligationsErrorOnAmbiguity(o.Infcx)
}

// PendingObligations returns the obligations not yet proven (rustc
// into_pending_obligations).
func (o *ObligationCtxt) PendingObligations() PredicateObligations {
	return o.engine.PendingObligations()
}

// evaluateObligation evaluates an obligation in place: rustc canonicalizes
// it and runs the evaluate_obligation query in a fresh context in
// Canonical mode; here the evaluation runs in a probe of the same context,
// which has the same result.
func evaluateObligation(infcx *infer.InferCtxt, o Obligation) (EvaluationResult, bool) {
	// A goal without inference variables whose answer is in the global
	// evaluation cache: what the evaluation below would find first.
	if o.Predicate.Kind() == ty.PredTrait && globalCachesUsable(infcx, o.ParamEnv, o.Predicate) {
		if r, ok := lookupEvaluation(infcx, o.ParamEnv, o.Predicate); ok {
			if statsEnabled {
				tstats.evalCacheShortcuts.Add(1)
			}
			return r, false
		}
	}
	s := NewSelectionContextWithQueryMode(infcx, QueryModeCanonical)
	return s.EvaluateRootObligation(o)
}

// EvaluateObligation evaluates an obligation without registering it
// (rustc InferCtxt::evaluate_obligation). overflow reports reaching the
// recursion limit.
func EvaluateObligation(infcx *infer.InferCtxt, o Obligation) (EvaluationResult, bool) {
	return evaluateObligation(infcx, o)
}

// EvaluateObligationNoOverflow evaluates an obligation, reporting overflow
// as an error (rustc evaluate_obligation_no_overflow).
func EvaluateObligationNoOverflow(infcx *infer.InferCtxt, o Obligation) EvaluationResult {
	r, overflow := evaluateObligation(infcx, o)
	if !overflow {
		return r
	}
	s := NewSelectionContext(infcx)
	r, overflow = s.EvaluateRootObligation(o)
	if overflow {
		base.Bugf("traits: overflow should be caught earlier in standard query mode: %v", o.Predicate)
	}
	return r
}

// PredicateMayHold reports whether o may hold (rustc predicate_may_hold).
func PredicateMayHold(infcx *infer.InferCtxt, o Obligation) bool {
	return EvaluateObligationNoOverflow(infcx, o).MayApply()
}

// PredicateMustHoldModuloRegions reports whether o is known to hold (rustc
// predicate_must_hold_modulo_regions).
func PredicateMustHoldModuloRegions(infcx *infer.InferCtxt, o Obligation) bool {
	return predicateMustHoldModuloRegions(infcx, o)
}

func predicateMustHoldModuloRegions(infcx *infer.InferCtxt, o Obligation) bool {
	return EvaluateObligationNoOverflow(infcx, o).MustApplyModuloRegions()
}

// PredicateMustHoldConsideringRegions reports whether o is known to hold
// (rustc predicate_must_hold_considering_regions).
func PredicateMustHoldConsideringRegions(infcx *infer.InferCtxt, o Obligation) bool {
	return predicateMustHoldConsideringRegions(infcx, o)
}

func predicateMustHoldConsideringRegions(infcx *infer.InferCtxt, o Obligation) bool {
	return EvaluateObligationNoOverflow(infcx, o).MustApply()
}

// TypeImplementsTrait evaluates `args[0]: trait<args[1..]>` (rustc
// InferCtxt::type_implements_trait).
func TypeImplementsTrait(infcx *infer.InferCtxt, trait base.DefId, args ty.GenericArgs, env ty.ParamEnv) EvaluationResult {
	tr := ty.TraitRef{Def: trait, Args: args}
	return EvaluateObligationNoOverflow(infcx, infer.NewObligation(infer.DummyCause(), env, tr.ToPredicate()))
}

// TypeKnownToMeetBoundModuloRegions reports whether `t: def` is known to
// hold, trying fulfillment when evaluation is ambiguous (rustc
// type_known_to_meet_bound_modulo_regions).
func TypeKnownToMeetBoundModuloRegions(infcx *infer.InferCtxt, env ty.ParamEnv, t *ty.Ty, def base.DefId) bool {
	o := infer.NewObligation(infer.DummyCause(), env, ty.NewTraitRef(def, ty.TypeArg(t)).ToPredicate())
	r := EvaluateObligationNoOverflow(infcx, o)
	if r.MustApplyModuloRegions() {
		return true
	}
	if !r.MayApply() {
		return false
	}
	goalPred, goalEnv := resolve(infcx, o.Predicate), resolve(infcx, o.ParamEnv)
	return infer.ProbeValue(infcx, func(infer.Snapshot) bool {
		ocx := NewObligationCtxt(infcx)
		ocx.RegisterObligation(o)
		if len(ocx.EvaluateObligationsErrorOnAmbiguity()) > 0 {
			return false
		}
		return resolve(infcx, goalPred) == goalPred && resolve(infcx, goalEnv) == goalEnv
	})
}
