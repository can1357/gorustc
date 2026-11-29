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

// Method confirmation: a port of rustc_hir_typeck/src/method/confirm.rs
// without lints and user type annotations (borrowck-only).

// confirmContext confirms one pick (rustc ConfirmContext).
type confirmContext struct {
	fcx      *FnCtxt
	span     base.Span
	selfExpr *hir.Expr
	callExpr *hir.Expr
	// callArgs are the call's arguments (nil outside method calls).
	callArgs []*hir.Expr
}

// confirmResult is the confirmed callee; illegalSizedBound is set when the
// method has a `Self: Sized` bound with `Self` a trait object (rustc
// ConfirmResult).
type confirmResult struct {
	callee            MethodCallee
	illegalSizedBound bool
}

// confirmMethod adjusts the receiver selfExpr for pick, records the
// adjustments and instantiates the method (rustc confirm_method).
func (fcx *FnCtxt) confirmMethod(span base.Span, selfExpr, callExpr *hir.Expr, unadjustedSelfTy *ty.Ty, p *pick, segment *hir.PathSegment, args []*hir.Expr) confirmResult {
	cx := &confirmContext{fcx: fcx, span: span, selfExpr: selfExpr, callExpr: callExpr, callArgs: args}
	return cx.confirm(unadjustedSelfTy, p, segment)
}

// createTyAdjustmentsFromPick returns the receiver type after the
// adjustments of pick and those adjustments, registering the obligations
// of the autoderef (rustc ConfirmContext::new(fcx, span, expr, expr)
// followed by create_ty_adjustments_from_pick; used for delegation).
func (fcx *FnCtxt) createTyAdjustmentsFromPick(span base.Span, expr *hir.Expr, unadjustedSelfTy *ty.Ty, p *pick) (*ty.Ty, []ty.Adjustment) {
	cx := &confirmContext{fcx: fcx, span: span, selfExpr: expr, callExpr: expr}
	return cx.createTyAdjustmentsFromPick(unadjustedSelfTy, p)
}

// confirm is rustc ConfirmContext::confirm.
func (cx *confirmContext) confirm(unadjustedSelfTy *ty.Ty, p *pick, segment *hir.PathSegment) confirmResult {
	fcx := cx.fcx
	tcx := fcx.tcx
	def := p.item.Def

	selfTy := cx.adjustSelfTy(unadjustedSelfTy, p)

	rcvrArgs := cx.freshReceiverArgs(selfTy, p)
	allArgs := cx.instantiateMethodArgs(p, segment, rcvrArgs)

	// The signature and clauses are unnormalized until the receivers are
	// unified (inference guessing).
	methodClauses := tcx.PredicatesOf(def).Instantiate(tcx, allArgs)
	methodSig := tcx.FnSigInstantiated(def, allArgs)

	fillerArgs := rcvrArgs.ExtendTo(tcx, def, func(param *ty.GenericParamDef, _ []ty.GenericArg) ty.GenericArg {
		return param.ToArg()
	})
	illegalSizedBound := cx.clausesRequireIllegalSizedBound(tcx.PredicatesOf(def).Instantiate(tcx, fillerArgs))

	methodSigRcvr := fcx.normalizeTy(cx.span, methodSig.Inputs()[0])
	cx.unifyReceivers(selfTy, methodSigRcvr)

	methodSig = fcx.normalizeSig(cx.span, methodSig)

	cx.checkForIllegalMethodCalls(p)

	if !illegalSizedBound {
		cx.addObligations(methodSig, allArgs, methodClauses, def)
	}
	return confirmResult{callee: MethodCallee{DefId: def, Args: allArgs, Sig: methodSig}, illegalSizedBound: illegalSizedBound}
}

// adjustSelfTy commits the receiver adjustments of the pick.
func (cx *confirmContext) adjustSelfTy(unadjustedSelfTy *ty.Ty, p *pick) *ty.Ty {
	target, adjustments := cx.createTyAdjustmentsFromPick(unadjustedSelfTy, p)
	cx.fcx.applyAdjustments(cx.selfExpr, adjustments)
	return target
}

// createTyAdjustmentsFromPick redoes the pick's autoderefs and appends its
// autoref (two-phase for `&mut`), array unsizing, `*mut`→`*const` or pin
// reborrow.
func (cx *confirmContext) createTyAdjustmentsFromPick(unadjustedSelfTy *ty.Ty, p *pick) (*ty.Ty, []ty.Adjustment) {
	fcx := cx.fcx
	a := fcx.autoderef(cx.callExpr.Span, unadjustedSelfTy)
	var target *ty.Ty
	for i := 0; i <= p.autoderefs; i++ {
		t, n, ok := a.Next()
		if !ok {
			base.Bugf("typeck: failed autoderef %d of %v at %v", p.autoderefs, unadjustedSelfTy, cx.span)
		}
		target = t
		if i == p.autoderefs && n != p.autoderefs {
			base.Bugf("typeck: autoderef step count %d != %d", n, p.autoderefs)
		}
	}

	adjustments := fcx.adjustSteps(a)
	switch adj := p.adjustment; adj.kind {
	case adjustAutoref:
		baseTy := target
		target = ty.NewRef(target, adj.mutbl)
		// Method call receivers are the primary use of two-phase borrows.
		mutbl := ty.NewAutoBorrowMutability(adj.mutbl, true)
		adjustments = append(adjustments, ty.Adjustment{Kind: ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRef, RefMutbl: mutbl}), Target: target})
		if adj.unsize {
			if baseTy.Kind() != ty.Array {
				base.Bugf("typeck: unsize autoref of non-array %v", baseTy)
			}
			target = ty.NewRef(ty.NewSlice(baseTy.Elem()), mutbl.Mutability())
			adjustments = append(adjustments, ty.Adjustment{Kind: ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.Unsize}), Target: target})
		}
	case adjustToConstPtr:
		if target.Kind() != ty.RawPtr || target.Mutbl() != ty.Mut {
			base.Bugf("typeck: cannot adjust receiver type %v to const ptr", target)
		}
		target = ty.NewImmPtr(target.Elem())
		adjustments = append(adjustments, ty.Adjustment{Kind: ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.MutToConstPointer}), Target: target})
	case adjustReborrowPin:
		if target.Kind() != ty.Adt || !fcx.tcx.IsLangItem(target.AdtDef().Did, middle.LangItemPin) {
			base.Bugf("typeck: cannot reborrow pin of %v", target)
		}
		ref := target.Args().TypeAt(0)
		if ref.Kind() != ty.Ref {
			base.Bugf("typeck: expected a reference type for argument to Pin, found %v", ref)
		}
		inner := ref.Elem()
		adjustments = append(adjustments, ty.Adjustment{Kind: ty.AdjustPinDeref, Target: inner})
		target = fcx.newPinnedRef(inner, adj.mutbl, cx.span)
		adjustments = append(adjustments, ty.Adjustment{
			Kind:   ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowPin, RefMutbl: ty.NewAutoBorrowMutability(adj.mutbl, false)}),
			Target: target,
		})
	}

	fcx.registerPredicates(a.Obligations())
	return target, adjustments
}

// freshReceiverArgs returns the args of the method's parent (impl or
// trait) with fresh variables, or taken from the object type or where
// clause; the method's own parameters are not included.
func (cx *confirmContext) freshReceiverArgs(selfTy *ty.Ty, p *pick) ty.GenericArgs {
	fcx := cx.fcx
	tcx := fcx.tcx
	container := tcx.Parent(p.item.Def)
	switch p.kind {
	case inherentImplPick:
		if p.item.Container != ty.ContainerInherentImpl {
			base.Bugf("typeck: impl %v is not an inherent impl", container)
		}
		return fcx.infcx.FreshArgsForItem(cx.span, container)
	case objectPick:
		if !tcx.IsDynCompatible(container) || selfTy.HasError() {
			return ty.ExtendWithError(tcx, container, nil)
		}
		return cx.extractExistentialTraitRefArgs(selfTy, container)
	case traitPick:
		return fcx.infcx.FreshArgsForItem(cx.span, container)
	}
	return p.whereClauseTraitRef.Args
}

// extractExistentialTraitRefArgs autoderefs selfTy to the object type and
// returns the args of its principal upcast to trait, with the object type
// as `Self` (rustc extract_existential_trait_ref + upcast).
func (cx *confirmContext) extractExistentialTraitRefArgs(selfTy *ty.Ty, trait base.DefId) ty.GenericArgs {
	fcx := cx.fcx
	a := fcx.autoderef(cx.span, selfTy)
	if fcx.featureEnabled("arbitrary_self_types") || fcx.featureEnabled("arbitrary_self_types_pointers") {
		a.UseReceiverTrait()
	}
	a.IncludeRawPointers()
	for {
		t, _, ok := a.Next()
		if !ok {
			break
		}
		if t.Kind() != ty.Dynamic {
			continue
		}
		principal, ok := t.Preds().Principal()
		if !ok {
			base.Bugf("typeck: calling trait method on empty object %v", t)
		}
		original := principal.WithSelfTy(t)
		choices := traits.UpcastChoices(fcx.tcx, original, trait)
		if len(choices) != 1 {
			base.Bugf("typeck: cannot uniquely upcast %v to %v: %v", original, trait, choices)
		}
		return choices[0].Args
	}
	base.Bugf("typeck: self type %v of an object pick never dereferences to an object", selfTy)
	return ty.GenericArgs{}
}

// methodArgsLowerer lowers the turbofish of a method call (rustc's
// GenericArgsCtxt in instantiate_method_args): written arguments for the
// method's own parameters, fresh variables for the rest (defaults are
// not used).
type methodArgsLowerer struct {
	cx  *confirmContext
	p   *pick
	seg *hir.PathSegment
}

var _ collect.GenericArgsLowerer = (*methodArgsLowerer)(nil)

// ArgsForDefId returns the turbofish for the method itself.
func (l *methodArgsLowerer) ArgsForDefId(def base.DefId) (*hir.GenericArgs, bool) {
	if def == l.p.item.Def && l.seg.Args != nil {
		return l.seg.Args, false
	}
	return nil, false
}

// ProvidedKind lowers a written turbofish argument.
func (l *methodArgsLowerer) ProvidedKind(preceding []ty.GenericArg, param *ty.GenericParamDef, arg hir.GenericArg) ty.GenericArg {
	fcx := l.cx.fcx
	switch a := arg.(type) {
	case *hir.Ty:
		if param.Kind == ty.TypeParamKind {
			return ty.TypeArg(fcx.lowerTy(a).Raw)
		}
	case *hir.InferArg:
		if param.Kind == ty.TypeParamKind {
			return ty.TypeArg(fcx.lowerTy(a.ToTy()).Raw)
		}
		return ty.ConstArg(fcx.CtInfer(param, a.Span))
	case *hir.ConstArg:
		if param.Kind == ty.ConstParamKind {
			t := ty.Instantiate(fcx.tcx.TypeOf(param.Def), ty.NewArgs(preceding...))
			return ty.ConstArg(fcx.lowerConstArg(a, t))
		}
	}
	base.Bugf("typeck: mismatched method arg kind for %s in turbofish: %T", param.Name, arg)
	return ty.GenericArg{}
}

// InferredKind returns a fresh variable for a parameter without a written
// argument.
func (l *methodArgsLowerer) InferredKind(_ []ty.GenericArg, param *ty.GenericParamDef, _ bool) ty.GenericArg {
	return l.cx.fcx.infcx.VarForDef(l.cx.span, param)
}

// instantiateMethodArgs combines the receiver args with the method's own
// args (turbofish or fresh variables) and normalizes them.
func (cx *confirmContext) instantiateMethodArgs(p *pick, seg *hir.PathSegment, parentArgs ty.GenericArgs) ty.GenericArgs {
	fcx := cx.fcx
	g := fcx.tcx.GenericsOf(p.item.Def)
	if g.ParentCount != parentArgs.Len() {
		base.Bugf("typeck: method %v has %d parent params, %d receiver args", p.item.Def, g.ParentCount, parentArgs.Len())
	}
	args := collect.LowerGenericArgs(fcx, p.item.Def, parentArgs.Slice(), false, nil, &methodArgsLowerer{cx: cx, p: p, seg: seg})
	return normalizeIn(fcx, cx.span, args)
}

// unifyReceivers requires the adjusted receiver type to be a subtype of
// the method's `self` type.
func (cx *confirmContext) unifyReceivers(selfTy, methodSelfTy *ty.Ty) {
	fcx := cx.fcx
	cause := fcx.misc(cx.selfExpr.Span)
	obls, err := fcx.infcx.SupRaw(cause, fcx.paramEnv, infer.DefineOpaqueTypes(true), methodSelfTy, selfTy)
	if err != nil {
		base.Bugf("typeck: receiver %v is not a subtype of %v at %v: %v", fcx.resolveVarsIfPossible(selfTy), fcx.resolveVarsIfPossible(methodSelfTy), cause.Span, err)
	}
	fcx.registerPredicates(obls)
}

// addObligations registers the method's where clauses (each normalized
// right before it is registered, as rustc's lazy iterator does) and the
// well-formedness of its args and signature.
func (cx *confirmContext) addObligations(sig *ty.FnSig, allArgs ty.GenericArgs, clauses []ty.SpannedPredicate, def base.DefId) {
	fcx := cx.fcx
	for i, sp := range clauses {
		code := &infer.ObligationCauseCode{Kind: infer.CauseWhereClauseInExpr, Def: def, Span: sp.Span, Index: i}
		cause := infer.NewCause(cx.span, fcx.bodyDefId, code)
		p := fcx.normalizePred(cx.callExpr.Span, sp.Pred)
		fcx.registerPredicate(infer.NewObligation(cause, fcx.paramEnv, p))
	}
	fcx.addWfBounds(allArgs, cx.callExpr.Span)
	for _, t := range sig.InputsAndOutput().Slice() {
		fcx.registerWfObligation(ty.TypeArg(t), cx.span)
	}
}

// clausesRequireIllegalSizedBound reports a `Self: Sized`-like bound on a
// trait object among the elaborated clauses.
func (cx *confirmContext) clausesRequireIllegalSizedBound(clauses []ty.SpannedPredicate) bool {
	tcx := cx.fcx.tcx
	sized, ok := tcx.LangItem(middle.LangItemSized)
	if !ok {
		return false
	}
	// Elaboration instantiates the traits' declared predicates with the
	// clauses' arguments: a `dyn _: Sized` can only come out of it when
	// some clause mentions a trait object (a literal one in a trait's
	// where clauses could never hold).
	var df dynFinder
	mentionsDyn := false
	for _, c := range clauses {
		if c.Pred.VisitWith(&df) {
			mentionsDyn = true
			break
		}
	}
	if !mentionsDyn {
		return false
	}
	preds := make([]*ty.Predicate, len(clauses))
	for i, c := range clauses {
		preds[i] = c.Pred
	}
	for _, p := range middle.Elaborate(tcx, preds) {
		if tp, ok := p.AsTrait(); ok && tp.Def() == sized && tp.SelfTy().Kind() == ty.Dynamic {
			return true
		}
	}
	return false
}

// dynFinder is a TypeVisitor stopping at the first trait object type.
type dynFinder struct{}

func (d *dynFinder) VisitTy(t *ty.Ty) bool {
	return t.Kind() == ty.Dynamic || ty.SuperVisitTy(d, t)
}

func (d *dynFinder) VisitConst(c *ty.Const) bool { return ty.SuperVisitConst(d, c) }

// checkForIllegalMethodCalls rejects explicit calls of `Drop` methods
// outside `Drop`'s own items (rustc check_legal_trait_for_method_call).
func (cx *confirmContext) checkForIllegalMethodCalls(p *pick) {
	tcx := cx.fcx.tcx
	trait, ok := traitContainer(tcx, p.item)
	if !ok {
		return
	}
	if tcx.IsLangItem(trait, middle.LangItemDrop) && !tcx.IsLangItem(tcx.Parent(cx.fcx.bodyDefId), middle.LangItemDrop) {
		base.Bugf("typeck: explicit destructor call at %v", cx.span)
	}
}
