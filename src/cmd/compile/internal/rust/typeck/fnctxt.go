package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// FnCtxt is the type-checking context of one body (a fn, closure or
// const): rustc's FnCtxt. Nested bodies (closures, inline consts) get their
// own FnCtxt sharing the rootCtxt of their typeck root.
type FnCtxt struct {
	*rootCtxt

	bodyDefId base.DefId
	// paramEnv is used for proving obligations in this body.
	paramEnv ty.ParamEnv

	// retCoercion collects the returned expressions; nil where `return`
	// is not allowed (consts).
	retCoercion *CoerceMany
	// retCoercionSpan is the first return site found (hasRetCoercionSpan).
	retCoercionSpan    base.Span
	hasRetCoercionSpan bool

	// coroutineTypes are the resume and yield types of a coroutine body.
	coroutineTypes *coroutineTypes

	// diverges says whether the last checked node diverges (see
	// rustc's long comment on FnCtxt::diverges).
	diverges Diverges
	// functionDivergesBecauseOfEmptyArguments is Always when a parameter
	// is a never pattern.
	functionDivergesBecauseOfEmptyArguments Diverges
	// isWholeBody is set while checking the whole body of the function.
	isWholeBody bool
	// sigParams are the by-value bindings of the reference parameters of
	// a fn item (not closures) with their region classes, coerceTargetRC the region class of
	// the current coercion target; exprRegionClasses holds the classes
	// of blocks/ifs/matches/loops checked with classed expectations (see
	// regionClass).
	sigParams         []sigParam
	coerceTargetRC    regionClass
	exprRegionClasses []regionClass
	// exprRegionClassIdx maps an ItemLocalId to 1+its index in
	// exprRegionClasses (0: none); allocated on the first record.
	exprRegionClassIdx []int32
	// regionVars numbers the region variable classes; completedRC is the
	// merged region class of the CoerceMany completed last (the class of
	// the block/if/match/loop being checked).
	regionVars     int32
	completedRC    regionClass
	hasCompletedRC bool

	enclosingBreakables enclosingBreakables
}

func newFnCtxt(root *rootCtxt, env ty.ParamEnv, body base.DefId) *FnCtxt {
	fcx := &FnCtxt{rootCtxt: root, bodyDefId: body, paramEnv: env}
	eb := &fcx.enclosingBreakables
	eb.stack, eb.ids = eb.stackBuf[:0], eb.idsBuf[:0]
	return fcx
}

// coroutineTypes are the resume and yield types of a coroutine (rustc
// CoroutineTypes).
type coroutineTypes struct {
	resumeTy *ty.Ty
	yieldTy  *ty.Ty
}

// Needs says whether an expression is used as a mutable place.
type Needs uint8

const (
	NeedsNone Needs = iota
	NeedsMutPlace
)

func needsMaybeMutPlace(m hir.Mutability) Needs {
	if m == hir.Mut {
		return NeedsMutPlace
	}
	return NeedsNone
}

// PlaceOp is an overloaded place operation.
type PlaceOp uint8

const (
	PlaceOpDeref PlaceOp = iota
	PlaceOpIndex
)

// breakableCtxt is one enclosing loop or labeled block (rustc
// BreakableCtxt); coerce is nil where `break` with a value is illegal.
type breakableCtxt struct {
	mayBreak bool
	coerce   *CoerceMany
}

// enclosingBreakables is the stack of enclosing breakables with the
// HirId of the expression each one belongs to (searched from the top: the
// stack is as deep as the nesting of blocks and loops).
type enclosingBreakables struct {
	stack []*breakableCtxt
	ids   []hir.HirId
	// Initial storage of stack and ids (FnCtxt is never copied).
	stackBuf [8]*breakableCtxt
	idsBuf   [8]hir.HirId
}

func (e *enclosingBreakables) findBreakable(target hir.HirId) *breakableCtxt {
	b := e.optFindBreakable(target)
	if b == nil {
		base.Bugf("typeck: could not find enclosing breakable with id %v", target)
	}
	return b
}

func (e *enclosingBreakables) optFindBreakable(target hir.HirId) *breakableCtxt {
	for i := len(e.ids) - 1; i >= 0; i-- {
		if e.ids[i] == target {
			return e.stack[i]
		}
	}
	return nil
}

// TupleArgumentsFlag controls whether call arguments are tupled (rustc
// TupleArgumentsFlag).
type TupleArgumentsFlag struct {
	Kind tupleArgsKind
	// Index is the splatted argument of TupleSplattedArg.
	Index int
}

type tupleArgsKind uint8

const (
	// DontTupleArguments: arguments are checked unchanged.
	DontTupleArguments tupleArgsKind = iota
	// TupleAllCallArgs: call operator; all arguments are tupled.
	TupleAllCallArgs
	// TupleSplattedSelfArg: the `self` argument is splatted.
	TupleSplattedSelfArg
	// TupleSplattedArg: a non-self argument (Index) is splatted.
	TupleSplattedArg
)

func tupleArgsWithFnSig(sig *ty.FnSig, isMethod bool) TupleArgumentsFlag {
	if idx, ok := sig.Splatted(); ok {
		if isMethod {
			if idx == 0 {
				return TupleArgumentsFlag{Kind: TupleSplattedSelfArg}
			}
			return TupleArgumentsFlag{Kind: TupleSplattedArg, Index: idx - 1}
		}
		return TupleArgumentsFlag{Kind: TupleSplattedArg, Index: idx}
	}
	return TupleArgumentsFlag{}
}

func (f TupleArgumentsFlag) isTupled() bool { return f.Kind != DontTupleArguments }

func (f TupleArgumentsFlag) isSplatted() bool {
	return f.Kind == TupleSplattedSelfArg || f.Kind == TupleSplattedArg
}

// LoweredTy is a user-written type, raw and normalized (rustc LoweredTy).
type LoweredTy struct {
	Raw        *ty.Ty
	Normalized *ty.Ty
}

func (fcx *FnCtxt) loweredTyFromRaw(span base.Span, raw *ty.Ty) LoweredTy {
	return LoweredTy{Raw: raw, Normalized: fcx.normalizeTy(span, raw)}
}

// cause returns an obligation cause with code kind in this body.
func (fcx *FnCtxt) cause(span base.Span, kind infer.CauseCodeKind) infer.ObligationCause {
	if kind == infer.CauseMisc {
		return infer.MiscCause(span, fcx.bodyDefId)
	}
	return infer.NewCause(span, fcx.bodyDefId, plainCauseCode(kind))
}

// plainCauseCodes are the shared, never mutated cause codes without
// payload, one per kind (causes are built per obligation; the codes only
// feed diagnostics).
var plainCauseCodes = func() (t [infer.CauseMatchImpl + 1]infer.ObligationCauseCode) {
	for i := range t {
		t[i].Kind = infer.CauseCodeKind(i)
	}
	return t
}()

// plainCauseCode returns the shared code of kind.
func plainCauseCode(kind infer.CauseCodeKind) *infer.ObligationCauseCode {
	if int(kind) < len(plainCauseCodes) {
		return &plainCauseCodes[kind]
	}
	return &infer.ObligationCauseCode{Kind: kind}
}

// misc returns a Misc cause in this body.
func (fcx *FnCtxt) misc(span base.Span) infer.ObligationCause {
	return infer.MiscCause(span, fcx.bodyDefId)
}

// at returns the relating entry point for cause in this body's env.
func (fcx *FnCtxt) at(cause infer.ObligationCause) infer.At {
	return fcx.infcx.At(cause, fcx.paramEnv)
}

// ---- HirTyLowerer (rustc's impl for FnCtxt) ----

var _ collect.HirTyLowerer = (*FnCtxt)(nil)

// Tcx returns the query context.
func (fcx *FnCtxt) Tcx() *middle.Ctxt { return fcx.tcx }

// ItemDefId returns the body being checked.
func (fcx *FnCtxt) ItemDefId() base.DefId { return fcx.bodyDefId }

// TyInfer returns a fresh type variable for an omitted type.
func (fcx *FnCtxt) TyInfer(param *ty.GenericParamDef, span base.Span) *ty.Ty {
	if param != nil {
		return fcx.infcx.VarForDef(span, param).ExpectTy()
	}
	return fcx.infcx.NextTyVar(span)
}

// CtInfer returns a fresh const variable for an omitted const.
func (fcx *FnCtxt) CtInfer(param *ty.GenericParamDef, span base.Span) *ty.Const {
	if param != nil {
		return fcx.infcx.VarForDef(span, param).ExpectConst()
	}
	return fcx.infcx.NextConstVar(span)
}

// RegisterTraitAscriptionBounds registers the bounds of an `impl Trait`
// in a binding (impl_trait_in_bindings).
func (fcx *FnCtxt) RegisterTraitAscriptionBounds(bounds []ty.SpannedPredicate, _ hir.HirId, _ base.Span) {
	for _, b := range bounds {
		p := fcx.normalizePred(b.Span, b.Pred)
		fcx.registerPredicate(infer.NewObligation(fcx.misc(b.Span), fcx.paramEnv, p))
	}
}

// ProbeTyParamBounds returns the trait clauses of the param env whose self
// type is the type parameter param.
func (fcx *FnCtxt) ProbeTyParamBounds(_ base.Span, param base.DefId, _ string) []ty.SpannedPredicate {
	tcx := fcx.tcx
	owner := tcx.HirTyParamOwner(param)
	index, ok := tcx.GenericsOf(owner).ParamDefIdToIndex[param]
	if !ok {
		base.Bugf("typeck: no index for type parameter %v", param)
	}
	span := tcx.DefSpan(param)
	var out []ty.SpannedPredicate
	for _, c := range fcx.paramEnv.CallerBounds.Slice() {
		tp, ok := c.AsTrait()
		if !ok {
			continue
		}
		if st := tp.SelfTy(); st.Kind() == ty.Param && st.ParamTy().Index == index {
			out = append(out, ty.SpannedPredicate{Pred: c, Span: span})
		}
	}
	return out
}

// SelectInherentAssocCandidates keeps the inherent associated item
// candidates whose impl applies to selfTy.
func (fcx *FnCtxt) SelectInherentAssocCandidates(span base.Span, selfTy *ty.Ty, cands []collect.InherentAssocCandidate) []collect.InherentAssocCandidate {
	tcx := fcx.tcx
	infcx := fcx.infcx
	var out []collect.InherentAssocCandidate
	for _, c := range cands {
		keep := infer.ProbeValue(infcx, func(infer.Snapshot) bool {
			ocx := traits.NewObligationCtxt(infcx)
			dummy := infer.DummyCause()
			st := traits.OcxNormalize(ocx, dummy, fcx.paramEnv, selfTy)
			implArgs := infcx.FreshArgsForItem(span, c.Impl)
			implTy := traits.OcxNormalize(ocx, dummy, fcx.paramEnv, tcx.TypeOfInstantiated(c.Impl, implArgs))
			if ocx.Eq(dummy, fcx.paramEnv, implTy, st) != nil {
				return false
			}
			for _, sp := range tcx.PredicatesOf(c.Impl).Instantiate(tcx, implArgs) {
				p := traits.OcxNormalize(ocx, dummy, fcx.paramEnv, sp.Pred)
				ocx.RegisterObligation(infer.NewObligation(dummy, fcx.paramEnv, p))
			}
			for _, e := range ocx.TryEvaluateObligations() {
				if e.IsTrueError() {
					return false
				}
			}
			return true
		})
		if keep {
			out = append(out, c)
		}
	}
	return out
}

// LowerAssocItemPath lowers the arguments of a path to an associated item
// of traitRef.
func (fcx *FnCtxt) LowerAssocItemPath(span base.Span, item base.DefId, seg *hir.PathSegment, traitRef ty.TraitRef) (base.DefId, ty.GenericArgs) {
	return item, collect.LowerGenericArgsOfAssocItem(fcx, span, item, seg, traitRef.Args)
}

// LowerFnSig lowers the inputs and output of a closure's fn decl.
func (fcx *FnCtxt) LowerFnSig(decl *hir.FnDecl, _ *hir.Generics, _ hir.HirId, _ *hir.Ty) ([]*ty.Ty, *ty.Ty) {
	ins := make([]*ty.Ty, len(decl.Inputs))
	for i, t := range decl.Inputs {
		ins[i] = collect.LowerTy(fcx, t)
	}
	out := ty.Types.Unit
	if decl.Output.Ty != nil {
		out = collect.LowerTy(fcx, decl.Output.Ty)
	}
	return ins, out
}

// ProbeAdt returns the ADT of t, normalizing aliases.
func (fcx *FnCtxt) ProbeAdt(span base.Span, t *ty.Ty) *ty.AdtDef {
	switch t.Kind() {
	case ty.Adt:
		return t.AdtDef()
	case ty.Alias:
		if t.AliasKind() != ty.Opaque {
			if n := fcx.normalizeTy(span, t); n.Kind() == ty.Adt {
				return n.AdtDef()
			}
		}
	}
	return nil
}

// RecordTy records the normalized type of a lowered HIR type node.
func (fcx *FnCtxt) RecordTy(id hir.HirId, t *ty.Ty, span base.Span) {
	if t.Kind() == ty.Alias && (t.AliasKind() == ty.Projection || t.AliasKind() == ty.Free) {
		fcx.addRequiredObligationsForHir(span, t.DefId(), t.Args(), id)
	}
	fcx.writeTy(id, fcx.normalizeTy(span, t))
}
