// Package traits is the old trait solver of the Rust frontend: trait
// selection with candidate assembly, winnowing, confirmation and the
// evaluation algorithm (cycles, coinduction, caches), projection and
// normalization of associated types and consts, fulfillment over an
// obligation forest, the ObligationCtxt convenience API, specialization
// helpers that need an inference context, impl overlap, and the providers
// of the trait-system queries declared in middle/q_traits.go. It is a port
// of rustc_trait_selection::traits (old solver), rustc_traits, the
// obligation forest of rustc_data_structures, and parts of rustc_ty_utils
// (param_env, common_traits).
//
// Regions, binders, placeholders, universes and leak checks do not exist
// in this compiler, so rustc's binder plumbing (enter_forall,
// instantiate_binder_with_fresh_vars, BoundVarReplacer) is the identity
// here and outlives obligations are never produced. `[const] Trait`
// bounds are plain trait bounds.
//
// # Crate views
//
// Selection runs in the crate view of its inference context's typing mode
// (design §5.1.2): impl candidates (incl. negative impls and the impls
// that disable an auto trait's structural impl) come only from crates the
// view sees, so analysis of a crate infers what rustc infers knowing only
// its dependency closure. Param envs are normalized in the view of their
// item, specialization checks in the view of the specializing impl.
// Coherence, post-analysis and codegen run on the whole program.
//
// The global selection and evaluation caches key on the typing env, view
// included, and hold only goals without inference variables (fresh ones
// included). For such a goal, whose types and trait the narrow view V can
// name, an impl of a crate outside V cannot apply under a wider view W:
// the orphan rules make it mention a type or trait local to its crate,
// which the goal does not contain. So a definite success in V (a selected
// candidate, an Ok evaluation) is also the answer in W, and is shared
// upward to the whole-program entry. The same argument would carry
// failures, but they are never shared across views: they depend on the
// absence of impls, which is exactly what views change, and the argument
// rests on coherence checks this compiler does not run. Goals with
// inference variables are view-dependent (a downstream impl makes
// `[?T]: Borrow<?U>` ambiguous) and stay in the per-inference-context
// caches, whose context has a single view.
package traits

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Obligation is a predicate to prove (rustc PredicateObligation).
type Obligation = infer.Obligation

// PredicateObligations is a list of obligations.
type PredicateObligations = infer.PredicateObligations

// ObligationCause is the cause of an obligation.
type ObligationCause = infer.ObligationCause

// Normalized is a normalized value with its obligations.
type Normalized[T any] = infer.Normalized[T]

// EvaluationResult is the result of evaluating an obligation.
type EvaluationResult = middle.EvaluationResult

// TraitQueryMode says how overflow is handled (rustc TraitQueryMode):
// in Standard mode overflow is a fatal error, in Canonical mode it is
// returned to the caller, who retries in Standard mode.
type TraitQueryMode uint8

const (
	// QueryModeStandard reports overflow as an error.
	QueryModeStandard TraitQueryMode = iota
	// QueryModeCanonical returns overflow to the caller.
	QueryModeCanonical
)

// SelectionErrorKind is the variant of a [SelectionError].
type SelectionErrorKind uint8

const (
	// SelUnimplemented: the trait is not implemented.
	SelUnimplemented SelectionErrorKind = iota
	// SelSignatureMismatch: a closure or fn-like signature does not match
	// the Fn-family trait ref.
	SelSignatureMismatch
	// SelTraitDynIncompatible: unsizing to a trait object whose trait
	// (Def) is not dyn-compatible.
	SelTraitDynIncompatible
	// SelNotConstEvaluatable: a const could not be evaluated.
	SelNotConstEvaluatable
	// SelOverflow: the recursion limit was reached in Canonical query
	// mode.
	SelOverflow
	// SelConstArgHasWrongType: a const argument has the wrong type.
	SelConstArgHasWrongType
)

// SelectionError is a failed selection (rustc SelectionError).
type SelectionError struct {
	Kind SelectionErrorKind
	// Def is the dyn-incompatible trait of SelTraitDynIncompatible.
	Def base.DefId
}

func (e *SelectionError) Error() string {
	switch e.Kind {
	case SelUnimplemented:
		return "unimplemented"
	case SelSignatureMismatch:
		return "signature mismatch"
	case SelTraitDynIncompatible:
		return fmt.Sprintf("trait %v is not dyn-compatible", e.Def)
	case SelNotConstEvaluatable:
		return "constant not evaluatable"
	case SelOverflow:
		return "overflow"
	}
	return "const argument has the wrong type"
}

var (
	errUnimplemented     = &SelectionError{Kind: SelUnimplemented}
	errOverflowCanonical = &SelectionError{Kind: SelOverflow}
	errSignatureMismatch = &SelectionError{Kind: SelSignatureMismatch}
)

// ImplSource is the result of selecting a trait obligation, with the
// nested obligations that must hold for it (rustc ImplSource<'tcx,
// PredicateObligation>).
type ImplSource struct {
	Kind middle.ImplSourceKind
	// Impl and Args: the impl and its arguments (UserDefined).
	Impl base.DefId
	Args ty.GenericArgs
	// Builtin identifies the builtin impl (Builtin).
	Builtin middle.BuiltinImplSource
	Nested  PredicateObligations
}

// Erase returns the codegen form without nested obligations.
func (s *ImplSource) Erase() *middle.ImplSource {
	return &middle.ImplSource{Kind: s.Kind, Impl: s.Impl, Args: s.Args, Builtin: s.Builtin}
}

func builtinSource(kind middle.BuiltinImplSourceKind, idx int, nested PredicateObligations) *ImplSource {
	return &ImplSource{Kind: middle.ImplSourceBuiltin, Builtin: middle.BuiltinImplSource{Kind: kind, Index: idx}, Nested: nested}
}

func miscSource(nested PredicateObligations) *ImplSource {
	return builtinSource(middle.BuiltinMisc, 0, nested)
}

// candidateKind is the variant of a [SelectionCandidate].
type candidateKind uint8

const (
	candSized candidateKind = iota
	candBuiltin
	candTransmutability
	candParam
	candImpl
	candAutoImpl
	candProjection
	candObject
	candClosure
	candAsyncClosure
	candAsyncFnKindHelper
	candCoroutine
	candFuture
	candIterator
	candAsyncIterator
	candFnPointer
	candTraitAlias
	candBuiltinObject
	candBuiltinUnsize
	candTraitUpcastingUnsize
	candBikeshedGuaranteedNoDrop
	candTryAsDyn
)

// aliasBoundKind distinguishes bounds on the alias itself from bounds of
// the alias's self projection (rustc AliasBoundKind).
type aliasBoundKind uint8

const (
	aliasSelfBounds aliasBoundKind = iota
	aliasNonSelfBounds
)

// SelectionCandidate is one way to prove a trait obligation (rustc
// SelectionCandidate). It is comparable.
type SelectionCandidate struct {
	kind candidateKind
	// param: the where clause (candParam).
	param ty.TraitPredicate
	// impl: the impl (candImpl).
	impl base.DefId
	// idx: the bound index (candProjection), supertrait index
	// (candObject, candTraitUpcastingUnsize).
	idx       int
	aliasKind aliasBoundKind
	isConst   bool
}

type candidateSet struct {
	vec       []SelectionCandidate
	ambiguous bool
}

type evaluatedCandidate struct {
	candidate  SelectionCandidate
	evaluation EvaluationResult
}

// selectionResult is rustc's SelectionResult<SelectionCandidate>: a
// candidate (ok), ambiguity (!ok, err == nil), or an error.
type selectionResult struct {
	cand SelectionCandidate
	ok   bool
	err  *SelectionError
}

func (r selectionResult) hasInfer() bool {
	return r.ok && r.cand.kind == candParam && r.cand.param.Flags()&ty.HasInfer != 0
}

// FulfillmentErrorCode is the kind of a fulfillment error (rustc
// FulfillmentErrorCode, payloads dropped except the selection error).
type FulfillmentErrorCode uint8

const (
	// CodeCycle: a non-coinductive cycle.
	CodeCycle FulfillmentErrorCode = iota
	// CodeSelect: selection failed (FulfillmentError.Select).
	CodeSelect
	// CodeProject: projection types mismatched.
	CodeProject
	// CodeSubtype: a subtype or coerce predicate failed.
	CodeSubtype
	// CodeConstEquate: a const equality failed.
	CodeConstEquate
	// CodeAmbiguity: the obligation is ambiguous.
	CodeAmbiguity
)

// FulfillmentError is an obligation that failed (rustc FulfillmentError).
type FulfillmentError struct {
	Obligation     Obligation
	RootObligation Obligation
	Code           FulfillmentErrorCode
	// Select is the selection error of CodeSelect.
	Select *SelectionError
	// Overflow: CodeAmbiguity caused by overflow.
	Overflow bool
}

// IsTrueError reports whether the error is not just ambiguity or a cycle
// (rustc is_true_error).
func (e *FulfillmentError) IsTrueError() bool {
	return e.Code != CodeCycle && e.Code != CodeAmbiguity
}

func (e *FulfillmentError) Error() string {
	return fmt.Sprintf("fulfillment error %d for %v", e.Code, e.Obligation.Predicate)
}

// fulfillErr is the error value of the obligation forest.
type fulfillErr struct {
	code     FulfillmentErrorCode
	sel      *SelectionError
	overflow bool
}

// recursionLimit is the recursion limit of trait solving (rustc
// tcx.recursion_limit(), the default of `#![recursion_limit]`).
const recursionLimit = 128

func withinRecursionLimit(depth int) bool { return depth <= recursionLimit }

// reportOverflow reports reaching the recursion limit in Standard query
// mode (rustc report_overflow_obligation, which aborts compilation).
func reportOverflow(o Obligation) {
	base.Unsupportedf(o.Cause.Span, "overflow evaluating the requirement `%v` (recursion limit %d)", o.Predicate, recursionLimit)
}
