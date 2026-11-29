package infer

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// CauseCodeKind is the reason an obligation exists (rustc
// ObligationCauseCode), reduced to the variants that trait solving, type
// checking or coherence inspect or construct. Diagnostics-only payloads are
// dropped.
type CauseCodeKind uint8

const (
	// CauseMisc: no particular reason (also the meaning of a nil code).
	CauseMisc CauseCodeKind = iota
	// CauseWhereClause: a where clause of item Def written at Span.
	CauseWhereClause
	// CauseWhereClauseInExpr: a where clause of item Def at Span used by
	// the expression with HIR id Index (owner-local id).
	CauseWhereClauseInExpr
	// CauseImplDerived: a nested obligation of impl Def (where-clause
	// Index, -1 if none) for ParentTraitPred.
	CauseImplDerived
	// CauseBuiltinDerived: a nested obligation of a builtin impl for
	// ParentTraitPred.
	CauseBuiltinDerived
	// CauseWellFormed: well-formedness of a type or item Def.
	CauseWellFormed
	// CauseWellFormedDerived: a nested well-formedness obligation.
	CauseWellFormedDerived
	// CauseOpaqueTypeBound: an item bound of opaque Def.
	CauseOpaqueTypeBound
	// CauseOpaqueReturnType: the hidden type of an RPIT.
	CauseOpaqueReturnType
	// CauseCompareImplItem: comparing impl item Def with its trait item.
	CauseCompareImplItem
	// CauseCheckAssociatedTypeBounds: the bounds of impl associated type Def.
	CauseCheckAssociatedTypeBounds
	// CauseSizedArgumentType: `Sized` of a fn argument.
	CauseSizedArgumentType
	// CauseSizedReturnType: `Sized` of a return type.
	CauseSizedReturnType
	// CauseSizedYieldType: `Sized` of a yield type.
	CauseSizedYieldType
	// CauseVariableType: `Sized` of a local.
	CauseVariableType
	// CauseFieldSized: `Sized` of a field.
	CauseFieldSized
	// CauseRepeatElementCopy: `Copy` of an array repeat element.
	CauseRepeatElementCopy
	// CauseBinOp: an operator trait obligation.
	CauseBinOp
	// CauseExprAssignable: an assignment.
	CauseExprAssignable
	// CauseMatchExpressionArm: a match arm coercion.
	CauseMatchExpressionArm
	// CauseIfExpression: an if/else coercion.
	CauseIfExpression
	// CauseBlockTailExpression: a block tail coercion.
	CauseBlockTailExpression
	// CauseReturnValue: a return value coercion.
	CauseReturnValue
	// CauseFunctionArg: a call argument coercion.
	CauseFunctionArg
	// CauseCoercion: a coercion.
	CauseCoercion
	// CauseObjectCastObligation: an unsizing to a trait object.
	CauseObjectCastObligation
	// CauseConstItemTy: the type of a const item or const parameter.
	CauseConstItemTy
	// CauseArrayLen: the type of an array length.
	CauseArrayLen
	// CauseMatchImpl: matching an impl header during selection.
	CauseMatchImpl
)

// ObligationCauseCode is the payload of a non-Misc cause. Fields are
// meaningful per [CauseCodeKind].
type ObligationCauseCode struct {
	Kind  CauseCodeKind
	Def   base.DefId
	Span  base.Span
	Index int
	// ParentTraitPred and Parent describe derived causes (rustc
	// DerivedCause): the trait predicate whose impl produced this
	// obligation and that predicate's own cause code.
	ParentTraitPred *ty.Predicate
	Parent          *ObligationCauseCode
}

// ObligationCause records where and why an obligation arose (rustc
// ObligationCause): a span, the body it belongs to, and an optional code.
type ObligationCause struct {
	Span   base.Span
	BodyID base.DefId
	// Code is nil for a Misc cause.
	Code *ObligationCauseCode
}

// MiscCause returns a Misc cause (rustc ObligationCause::misc).
func MiscCause(span base.Span, body base.DefId) ObligationCause {
	return ObligationCause{Span: span, BodyID: body}
}

// DummyCause returns the cause without span or body (rustc
// ObligationCause::dummy).
func DummyCause() ObligationCause { return ObligationCause{BodyID: base.NoDef} }

// DummyCauseWithSpan returns a Misc cause with only a span (rustc
// ObligationCause::dummy_with_span).
func DummyCauseWithSpan(span base.Span) ObligationCause {
	return ObligationCause{Span: span, BodyID: base.NoDef}
}

// NewCause returns a cause with a code (rustc ObligationCause::new).
func NewCause(span base.Span, body base.DefId, code *ObligationCauseCode) ObligationCause {
	return ObligationCause{Span: span, BodyID: body, Code: code}
}

// CodeKind returns the kind of the cause's code.
func (c ObligationCause) CodeKind() CauseCodeKind {
	if c.Code == nil {
		return CauseMisc
	}
	return c.Code.Kind
}

// DerivedCause returns c with a derived code of kind (ImplDerived,
// BuiltinDerived or WellFormedDerived) whose parent is c's code (rustc
// ObligationCause::derived_cause).
func (c ObligationCause) DerivedCause(parentTraitPred *ty.Predicate, kind CauseCodeKind, impl base.DefId, index int, span base.Span) ObligationCause {
	c.Code = &ObligationCauseCode{Kind: kind, Def: impl, Span: span, Index: index, ParentTraitPred: parentTraitPred, Parent: c.Code}
	return c
}

// Obligation is a predicate to prove in a param env (rustc
// PredicateObligation).
type Obligation struct {
	Cause    ObligationCause
	ParamEnv ty.ParamEnv
	// Predicate is the thing to prove.
	Predicate *ty.Predicate
	// RecursionDepth is the nesting depth of obligations derived from
	// other obligations, bounded by the recursion limit.
	RecursionDepth int
}

// PredicateObligations is a list of obligations (rustc
// PredicateObligations).
type PredicateObligations []Obligation

// NewObligation returns an obligation at depth 0 (rustc Obligation::new).
func NewObligation(cause ObligationCause, env ty.ParamEnv, pred *ty.Predicate) Obligation {
	return Obligation{Cause: cause, ParamEnv: env, Predicate: pred}
}

// ObligationWithDepth returns an obligation at depth (rustc
// Obligation::with_depth).
func ObligationWithDepth(cause ObligationCause, depth int, env ty.ParamEnv, pred *ty.Predicate) Obligation {
	return Obligation{Cause: cause, ParamEnv: env, Predicate: pred, RecursionDepth: depth}
}

// With returns an obligation for pred with o's cause, depth and param env
// (rustc Obligation::with).
func (o Obligation) With(pred *ty.Predicate) Obligation {
	o.Predicate = pred
	return o
}

// SetDepthFromParent raises the depth to at least parent+1 (rustc
// set_depth_from_parent).
func (o *Obligation) SetDepthFromParent(parent int) {
	o.RecursionDepth = max(parent+1, o.RecursionDepth)
}

// Key returns the identity of o used for deduplication: rustc compares
// obligations by param env and predicate only.
func (o Obligation) Key() ObligationKey { return ObligationKey{o.ParamEnv, o.Predicate} }

// FlipPolarity returns o with a trait predicate's polarity flipped; false
// for other predicates (rustc flip_polarity).
func (o Obligation) FlipPolarity() (Obligation, bool) {
	tp, ok := o.Predicate.AsTrait()
	if !ok {
		return Obligation{}, false
	}
	tp.Polarity = tp.Polarity.Flip()
	o.Predicate = ty.NewTraitPredicate(tp)
	return o, true
}

// ObligationKey is the comparable identity of an obligation (param env and
// predicate; rustc's Eq/Hash of Obligation).
type ObligationKey struct {
	ParamEnv  ty.ParamEnv
	Predicate *ty.Predicate
}

// InferOk is a successful result together with the obligations that must
// hold for it (rustc InferOk).
type InferOk[T any] struct {
	Value       T
	Obligations PredicateObligations
}

// Normalized is a normalized value with the obligations normalization
// produced (rustc Normalized).
type Normalized[T any] struct {
	Value       T
	Obligations PredicateObligations
}

// NormalizedTerm is a normalized term (rustc NormalizedTerm).
type NormalizedTerm = Normalized[ty.Term]

// MismatchedProjectionTypes is the error of projecting a type that does
// not match (rustc MismatchedProjectionTypes).
type MismatchedProjectionTypes struct {
	Err *TypeError
}

func (e *MismatchedProjectionTypes) Error() string {
	return "mismatched projection types: " + e.Err.Error()
}
