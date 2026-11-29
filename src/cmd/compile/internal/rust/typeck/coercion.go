package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Coercions: a port of rustc_hir_typeck/src/coercion.rs (old trait
// solver). Leak checks are dropped: without regions and higher-ranked
// binders they never fail.

// coerceCtxt is rustc's Coerce: the state of one coercion attempt.
type coerceCtxt struct {
	fcx   *FnCtxt
	cause infer.ObligationCause
	// useLub computes a LUB instead of a subtyping coercion.
	useLub bool
	// allowTwoPhase sets two-phase borrows on the autorefs created.
	allowTwoPhase bool
	// coerceNever allows NeverToAny (false for place expressions that
	// are not reads).
	coerceNever bool
	// srcRC and targetRC are the region classes of the source
	// expression's and the target's references, which decide whether a
	// reborrow `&*x` is a no-op (see regionClass).
	srcRC, targetRC regionClass
}

// coerceValue is the value of a successful coercion: the adjustments and
// the resulting type.
type coerceValue struct {
	adj    []ty.Adjustment
	target *ty.Ty
}

// coerceResult is rustc's CoerceResult.
type coerceResult = infer.InferOk[coerceValue]

var errMismatch = &infer.TypeError{Kind: infer.ErrMismatch}

func newCoerce(fcx *FnCtxt, cause infer.ObligationCause, allowTwoPhase, coerceNever bool) *coerceCtxt {
	return &coerceCtxt{fcx: fcx, cause: cause, allowTwoPhase: allowTwoPhase, coerceNever: coerceNever}
}

// coerceMutbls allows `&mut T` to `&T` but not `&T` to `&mut T`.
func coerceMutbls(from, to ty.Mutability) error {
	if from >= to {
		return nil
	}
	return &infer.TypeError{Kind: infer.ErrMutability}
}

func success(adj []ty.Adjustment, target *ty.Ty, obls infer.PredicateObligations) (coerceResult, error) {
	return coerceResult{Value: coerceValue{adj, target}, Obligations: obls}, nil
}

// unifyRaw relates a to b by subtyping (b :> a) or LUB (rustc unify_raw).
func (c *coerceCtxt) unifyRaw(a, b *ty.Ty) (infer.InferOk[*ty.Ty], error) {
	fcx := c.fcx
	return infer.CommitIfOkValue(fcx.infcx, func(infer.Snapshot) (infer.InferOk[*ty.Ty], error) {
		if c.useLub {
			return fcx.at(c.cause).Lub(b, a)
		}
		obls, err := fcx.infcx.SupRaw(c.cause, fcx.paramEnv, infer.DefineOpaqueTypes(true), b, a)
		if err != nil {
			return infer.InferOk[*ty.Ty]{}, err
		}
		return infer.InferOk[*ty.Ty]{Value: b, Obligations: obls}, nil
	})
}

// unify relates a and b without adjustments.
func (c *coerceCtxt) unify(a, b *ty.Ty) (coerceResult, error) {
	ok, err := c.unifyRaw(a, b)
	if err != nil {
		return coerceResult{}, err
	}
	return success(nil, ok.Value, ok.Obligations)
}

// unifyAnd relates a and b and produces adjustments followed by final.
func (c *coerceCtxt) unifyAnd(a, b *ty.Ty, adjustments []ty.Adjustment, final ty.Adjust) (coerceResult, error) {
	ok, err := c.unifyRaw(a, b)
	if err != nil {
		return coerceResult{}, err
	}
	adj := make([]ty.Adjustment, 0, len(adjustments)+1)
	adj = append(adj, adjustments...)
	adj = append(adj, ty.Adjustment{Kind: final, Target: ok.Value})
	return success(adj, ok.Value, ok.Obligations)
}

func (c *coerceCtxt) featureEnabled(name string) bool {
	return c.fcx.tcx.FeatureEnabled(c.fcx.bodyDefId.Krate, name)
}

// coerce is rustc Coerce::coerce: the dispatch over the source and target
// types in rustc order.
func (c *coerceCtxt) coerce(a, b *ty.Ty) (coerceResult, error) {
	fcx := c.fcx
	a = fcx.shallowResolve(a)
	b = fcx.shallowResolve(b)

	if a.IsNever() {
		if c.coerceNever {
			return success([]ty.Adjustment{{Kind: ty.AdjustNeverToAnyKind, Target: b}}, b, nil)
		}
		return c.unify(a, b)
	}

	if a.IsTyVar() {
		return c.coerceFromInferenceVariable(a, b)
	}

	if r, err := c.coerceUnsized(a, b); err == nil {
		return r, nil
	}

	switch b.Kind() {
	case ty.RawPtr:
		return c.coerceToRawPtr(a, b, b.Mutbl())
	case ty.Ref:
		if p, ok := c.maybePinRefToRef(a, b); ok {
			return c.coercePinRefToRef(p)
		}
		return c.coerceToRef(a, b, b.Mutbl())
	}
	if p, ok := c.maybeToPinRef(a, b); ok {
		return c.coerceToPinRef(p)
	}
	if b.Kind() == ty.Adt && c.featureEnabled("reborrow") {
		reborrow, ok := fcx.tcx.LangItem(middle.LangItemReborrow)
		if !ok {
			base.Bugf("typeck: unexpectedly using core/std without reborrow")
		}
		if traits.TypeImplementsTrait(fcx.infcx, reborrow, ty.NewArgsFromTys(b), fcx.paramEnv).MustApplyModuloRegions() {
			r, err := infer.CommitIfOkValue(fcx.infcx, func(infer.Snapshot) (coerceResult, error) { return c.coerceReborrow(a, b) })
			if err == nil {
				return r, nil
			}
		}
	}

	switch a.Kind() {
	case ty.FnDef:
		return c.coerceFromFnItem(a, b)
	case ty.FnPtr:
		return c.coerceFromFnPointer(a, a.FnSig(), b)
	case ty.Closure:
		return c.coerceClosureToFn(a, b)
	case ty.Adt:
		if c.featureEnabled("reborrow") {
			r, err := infer.CommitIfOkValue(fcx.infcx, func(infer.Snapshot) (coerceResult, error) { return c.coerceSharedReborrow(a, b) })
			if err == nil {
				return r, nil
			}
		}
	}
	return c.unify(a, b)
}

// coerceFromInferenceVariable coerces from an unresolved type variable:
// with a variable target a Coerce predicate is registered, otherwise the
// types are unified (rustc coerce_from_inference_variable).
func (c *coerceCtxt) coerceFromInferenceVariable(a, b *ty.Ty) (coerceResult, error) {
	fcx := c.fcx
	if b.IsTyVar() {
		obls := make(infer.PredicateObligations, 0, 2)
		push := func(a, b *ty.Ty) {
			obls = append(obls, infer.NewObligation(c.cause, fcx.paramEnv, ty.NewCoerce(a, b)))
		}
		target := b
		if c.useLub {
			target = fcx.infcx.NextTyVar(c.cause.Span)
			push(a, target)
			push(b, target)
		} else {
			push(a, b)
		}
		return success(nil, target, obls)
	}
	return c.unify(a, b)
}

// coerceToRef coerces a to the reference type b: reborrows, deref
// coercions and `&mut` to `&` (rustc coerce_to_ref).
func (c *coerceCtxt) coerceToRef(a, b *ty.Ty, mutblB ty.Mutability) (coerceResult, error) {
	fcx := c.fcx
	if a.Kind() != ty.Ref {
		return c.unify(a, b)
	}
	mutblA := a.Mutbl()
	if err := coerceMutbls(mutblA, mutblB); err != nil {
		return coerceResult{}, err
	}

	var firstError error
	var found infer.InferOk[*ty.Ty]
	ok := false
	ad := fcx.autoderef(c.cause.Span, a)
	for {
		derefTy, autoderefs, more := ad.Next()
		if !more {
			break
		}
		if autoderefs == 0 {
			// Don't autoref the first step: that would allow `&T` to `&&T`.
			continue
		}
		r, err := c.unifyRaw(ty.NewRef(derefTy, mutblB), b)
		if err == nil {
			found, ok = r, true
			break
		}
		if firstError == nil {
			firstError = err
		}
	}
	if !ok {
		if firstError != nil {
			return coerceResult{}, firstError
		}
		return coerceResult{}, errMismatch
	}
	coercedA, obls := found.Value, found.Obligations

	// rustc compares coerced_a, which carries the target's region, or for
	// a LUB the greatest lower bound of the target's and the source's
	// regions (the source's if the target is `'static`).
	noop := sameRegion(c.srcRC, c.targetRC) || (c.useLub && c.targetRC == regionStatic)
	if coercedA == a && mutblA == ty.Immut && ad.StepCount() == 1 && noop {
		// `&*x` of a `&T` is a no-op when the borrow would have the same
		// region as x (rustc compares the types including regions);
		// skip the reborrow.
		return success(nil, coercedA, obls)
	}

	steps := fcx.adjustStepsAsInferOk(ad)
	obls = append(obls, steps.Obligations...)
	obls = append(obls, ad.Obligations()...)
	if coercedA.Kind() != ty.Ref {
		base.Bugf("typeck: expected a ref type, got %v", coercedA)
	}
	adj := append(steps.Value, ty.Adjustment{
		Kind:   ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRef, RefMutbl: ty.NewAutoBorrowMutability(mutblB, c.allowTwoPhase)}),
		Target: coercedA,
	})
	return success(adj, coercedA, obls)
}

// coerceUnsized performs an unsizing coercion by running a custom
// fulfillment loop over CoerceUnsized and Unsize obligations (rustc
// coerce_unsized with coerce_unsized_old_solver).
func (c *coerceCtxt) coerceUnsized(source, target *ty.Ty) (coerceResult, error) {
	fcx := c.fcx
	tcx := fcx.tcx
	if source.IsTyVar() || target.IsTyVar() {
		return coerceResult{}, errMismatch
	}
	// Targets that are never the right-hand side of CoerceUnsized.
	switch target.Kind() {
	case ty.Bool, ty.Char, ty.Int, ty.Uint, ty.Float, ty.Str, ty.Array, ty.Slice, ty.FnDef, ty.FnPtr,
		ty.Dynamic, ty.Closure, ty.CoroutineClosure, ty.Coroutine, ty.CoroutineWitness, ty.Never, ty.Tuple:
		return coerceResult{}, errMismatch
	case ty.Infer:
		if k := target.InferTy().Kind; k == ty.IntVar || k == ty.FloatVar {
			return coerceResult{}, errMismatch
		}
	case ty.Adt:
		adt := target.AdtDef()
		if adt.IsEnum() || adt.IsUnion() || target.Args().IsEmpty() {
			return coerceResult{}, errMismatch
		}
	}
	// A known type never unsizes to itself without a trait object in it
	// (`T: Unsize<T>` only holds through dyn upcasting), so the
	// CoerceUnsized selection below would fail: skip it.
	if source == target && !source.HasInfer() && !source.VisitWith(&dynFinder{}) {
		return coerceResult{}, errMismatch
	}
	if source.Kind() == ty.Ref && source.Mutbl() == ty.Immut && source.Elem().IsStr() &&
		target.Kind() == ty.Ref && target.Mutbl() == ty.Immut && target.Elem().IsStr() {
		return coerceResult{}, errMismatch
	}

	unsizeDid, ok1 := tcx.LangItem(middle.LangItemUnsize)
	coerceUnsizedDid, ok2 := tcx.LangItem(middle.LangItemCoerceUnsized)
	if !ok1 || !ok2 {
		return coerceResult{}, errMismatch
	}

	return infer.CommitIfOkValue(fcx.infcx, func(infer.Snapshot) (coerceResult, error) {
		var reborrow []ty.Adjustment
		switch {
		case source.Kind() == ty.Ref && target.Kind() == ty.Ref:
			tyA, mutblB := source.Elem(), target.Mutbl()
			if err := coerceMutbls(source.Mutbl(), mutblB); err != nil {
				return coerceResult{}, err
			}
			// No two-phase borrows here; coerce_to_ref of a function
			// argument picks the reborrow up.
			reborrow = []ty.Adjustment{
				{Kind: ty.AdjustBuiltinDeref, Target: tyA},
				{Kind: ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRef, RefMutbl: ty.NewAutoBorrowMutability(mutblB, false)}), Target: ty.NewRef(tyA, mutblB)},
			}
		case source.Kind() == ty.Ref && target.Kind() == ty.RawPtr:
			tyA, mtB := source.Elem(), target.Mutbl()
			if err := coerceMutbls(source.Mutbl(), mtB); err != nil {
				return coerceResult{}, err
			}
			reborrow = []ty.Adjustment{
				{Kind: ty.AdjustBuiltinDeref, Target: tyA},
				{Kind: ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRawPtr, RefMutbl: ty.NewAutoBorrowMutability(mtB, false)}), Target: ty.NewPtr(tyA, mtB)},
			}
		}
		coerceSource := source
		if reborrow != nil {
			coerceSource = reborrow[1].Target
		}

		coerceTarget := fcx.infcx.NextTyVar(c.cause.Span)
		coercion, err := c.unifyAnd(coerceTarget, target, reborrow, ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.Unsize}))
		if err != nil {
			return coerceResult{}, err
		}

		cause := fcx.cause(c.cause.Span, infer.CauseCoercion)
		pred := ty.NewTraitRef(coerceUnsizedDid, ty.TypeArg(coerceSource), ty.TypeArg(coerceTarget)).ToPredicate()
		obligation := infer.NewObligation(cause, fcx.paramEnv, pred)
		if err := c.coerceUnsizedOldSolver(obligation, &coercion, coerceUnsizedDid, unsizeDid); err != nil {
			return coerceResult{}, err
		}
		return coercion, nil
	})
}

// coerceUnsizedOldSolver selects the CoerceUnsized/Unsize obligations
// reachable from obligation in FIFO order, failing on ambiguity (except
// `$0: Unsize<dyn Trait>` with `$0: Sized`) and moving every other
// obligation into coercion (rustc coerce_unsized_old_solver).
func (c *coerceCtxt) coerceUnsizedOldSolver(obligation infer.Obligation, coercion *coerceResult, coerceUnsizedDid, unsizeDid base.DefId) error {
	fcx := c.fcx
	selcx := traits.NewSelectionContext(fcx.infcx)
	queue := []infer.Obligation{obligation}
	for len(queue) > 0 {
		o := queue[0]
		queue = queue[1:]
		tp, ok := o.Predicate.AsTrait()
		if !ok || (tp.Def() != coerceUnsizedDid && tp.Def() != unsizeDid) {
			coercion.Obligations = append(coercion.Obligations, o)
			continue
		}
		tp = infer.ResolveVarsIfPossible(fcx.infcx, tp)
		src, err := selcx.Select(o.With(ty.NewTraitPredicate(tp)))
		switch {
		case err == nil && src == nil:
			// Ambiguous.
			if tp.Def() != unsizeDid {
				return errMismatch
			}
			selfTy := tp.SelfTy()
			unsizeTy := tp.TraitRef.Args.TypeAt(1)
			if selfTy.IsTyVar() && unsizeTy.Kind() == ty.Dynamic && fcx.typeVarIsSized(infer.TyVid(selfTy.InferTy().Index)) {
				// `$0: Unsize<dyn Trait>` with `$0: Sized`: go for unsizing.
				coercion.Obligations = append(coercion.Obligations, o)
				continue
			}
			return errMismatch
		case err != nil && err.Kind == traits.SelUnimplemented:
			return errMismatch
		case err != nil:
			// rustc reports the selection error (dyn-incompatible target
			// or other); only invalid programs get here.
			base.Bugf("typeck: selection error during unsizing coercion at %v: %v", c.cause.Span, err)
		default:
			queue = append(queue, src.Nested...)
		}
	}
	return nil
}

// splitMaybePinnedRef splits `Pin<&T>`/`Pin<&mut T>` (pinned) or `&T`/`&mut
// T` (not pinned) into referent and mutability (rustc maybe_pinned_ref).
func splitMaybePinnedRef(t *ty.Ty) (referent *ty.Ty, pinned bool, m ty.Mutability, ok bool) {
	switch t.Kind() {
	case ty.Adt:
		if t.AdtDef().IsPin() {
			if inner := t.Args().TypeAt(0); inner.Kind() == ty.Ref {
				return inner.Elem(), true, inner.Mutbl(), true
			}
		}
	case ty.Ref:
		return t.Elem(), false, t.Mutbl(), true
	}
	return nil, false, 0, false
}

// maybePinnedRefParts is rustc CoerceMaybePinnedRef: a (pinned) reference
// source and target.
type maybePinnedRefParts struct {
	a, b *ty.Ty
	aTy  *ty.Ty
	aPin bool
	aMut ty.Mutability
	bPin bool
	bMut ty.Mutability
}

// unpinObligation is `t: Unpin` for a pin coercion.
func (c *coerceCtxt) unpinObligation(t *ty.Ty) infer.Obligation {
	fcx := c.fcx
	pred := ty.NewTraitRef(fcx.tcx.RequireLangItem(middle.LangItemUnpin, c.cause.Span), ty.TypeArg(t)).ToPredicate()
	return infer.NewObligation(fcx.cause(c.cause.Span, infer.CauseCoercion), fcx.paramEnv, pred)
}

// maybePinRefToRef matches `Pin<&T>` to `&U` (pin_ergonomics).
func (c *coerceCtxt) maybePinRefToRef(a, b *ty.Ty) (maybePinnedRefParts, bool) {
	if !c.featureEnabled("pin_ergonomics") {
		return maybePinnedRefParts{}, false
	}
	aTy, aPin, aMut, ok1 := splitMaybePinnedRef(a)
	_, bPin, bMut, ok2 := splitMaybePinnedRef(b)
	if ok1 && aPin && ok2 && !bPin {
		return maybePinnedRefParts{a, b, aTy, aPin, aMut, bPin, bMut}, true
	}
	return maybePinnedRefParts{}, false
}

// coercePinRefToRef coerces `Pin<&T>` to `&T` given `T: Unpin`.
func (c *coerceCtxt) coercePinRefToRef(p maybePinnedRefParts) (coerceResult, error) {
	if err := coerceMutbls(p.aMut, p.bMut); err != nil {
		return coerceResult{}, err
	}
	unpin := c.unpinObligation(p.aTy)
	a := ty.NewRef(p.aTy, p.bMut)
	r, err := c.unifyAnd(a, p.b, []ty.Adjustment{{Kind: ty.AdjustPinDeref, Target: p.aTy}},
		ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRef, RefMutbl: ty.NewAutoBorrowMutability(p.bMut, c.allowTwoPhase)}))
	if err != nil {
		return coerceResult{}, err
	}
	r.Obligations = append(r.Obligations, unpin)
	return r, nil
}

// maybeToPinRef matches a (pinned) reference to `Pin<&U>`.
func (c *coerceCtxt) maybeToPinRef(a, b *ty.Ty) (maybePinnedRefParts, bool) {
	if !c.featureEnabled("pin_ergonomics") {
		return maybePinnedRefParts{}, false
	}
	aTy, aPin, aMut, ok1 := splitMaybePinnedRef(a)
	_, bPin, bMut, ok2 := splitMaybePinnedRef(b)
	if ok1 && ok2 && bPin {
		return maybePinnedRefParts{a, b, aTy, aPin, aMut, bPin, bMut}, true
	}
	return maybePinnedRefParts{}, false
}

// coerceToPinRef reborrows a pinned reference or auto-borrows `&T` /
// `&mut T` (with `T: Unpin`) to `Pin<&T>` / `Pin<&mut T>`.
func (c *coerceCtxt) coerceToPinRef(p maybePinnedRefParts) (coerceResult, error) {
	deref := ty.AdjustPinDeref
	var unpin []infer.Obligation
	if !p.aPin {
		deref = ty.AdjustBuiltinDeref
		unpin = append(unpin, c.unpinObligation(p.aTy))
	}
	if err := coerceMutbls(p.aMut, p.bMut); err != nil {
		return coerceResult{}, err
	}
	a := c.fcx.tcx.NewGenericAdt(middle.LangItemPin, ty.NewRef(p.aTy, p.bMut))
	r, err := c.unifyAnd(a, p.b, []ty.Adjustment{{Kind: deref, Target: p.aTy}},
		ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowPin, RefMutbl: ty.NewAutoBorrowMutability(p.bMut, false)}))
	if err != nil {
		return coerceResult{}, err
	}
	r.Obligations = append(r.Obligations, unpin...)
	return r, nil
}

// coerceReborrow is the exclusive generic reborrow of a type
// implementing Reborrow (rustc coerce_reborrow).
func (c *coerceCtxt) coerceReborrow(a, b *ty.Ty) (coerceResult, error) {
	if a.Kind() != ty.Adt || b.Kind() != ty.Adt || a.AdtDef().Did != b.AdtDef().Did {
		return coerceResult{}, errMismatch
	}
	return c.unifyAnd(a, b, nil, ty.AdjustGenericReborrowOf(ty.Mut))
}

// coerceSharedReborrow is the shared generic reborrow `A: CoerceShared<B>`
// (rustc coerce_shared_reborrow).
func (c *coerceCtxt) coerceSharedReborrow(a, b *ty.Ty) (coerceResult, error) {
	fcx := c.fcx
	if a.Kind() != ty.Adt || b.Kind() != ty.Adt || a.AdtDef().Did == b.AdtDef().Did {
		return coerceResult{}, errMismatch
	}
	did, ok := fcx.tcx.LangItem(middle.LangItemCoerceShared)
	if !ok {
		return coerceResult{}, errMismatch
	}
	pred := ty.NewTraitRef(did, ty.TypeArg(a), ty.TypeArg(b)).ToPredicate()
	ocx := traits.NewObligationCtxt(fcx.infcx)
	ocx.RegisterObligation(infer.NewObligation(infer.DummyCause(), fcx.paramEnv, pred))
	if len(ocx.EvaluateObligationsErrorOnAmbiguity()) != 0 {
		return coerceResult{}, errMismatch
	}
	return success([]ty.Adjustment{{Kind: ty.AdjustGenericReborrowOf(ty.Immut), Target: b}}, b, ocx.PendingObligations())
}

// coerceFromFnPointer allows a safe fn pointer to become unsafe.
func (c *coerceCtxt) coerceFromFnPointer(a *ty.Ty, aSig *ty.FnSig, b *ty.Ty) (coerceResult, error) {
	if b.Kind() == ty.FnPtr && aSig.Safety() == ty.Safe && b.FnSig().Safety() == ty.Unsafe {
		a = ty.NewFnPtr(aSig.WithSafety(ty.Unsafe))
		return c.unifyAnd(a, b, nil, ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.UnsafeFnPointer}))
	}
	return c.unify(a, b)
}

// coerceFromFnItem reifies a fn item to a fn pointer.
func (c *coerceCtxt) coerceFromFnItem(a, b *ty.Ty) (coerceResult, error) {
	fcx := c.fcx
	if b.Kind() != ty.FnPtr {
		return c.unify(a, b)
	}
	safety := b.FnSig().Safety()
	aSig, err := fcx.sigForFnDefCoercion(a, safety, true)
	if err != nil {
		return coerceResult{}, err
	}
	n := traits.Normalize(fcx.infcx, c.cause, fcx.paramEnv, aSig)
	r, err := c.unifyAnd(ty.NewFnPtr(n.Value), b, nil, ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.ReifyFnPointer, Safety: safety}))
	if err != nil {
		return coerceResult{}, err
	}
	r.Obligations = append(n.Obligations, r.Obligations...)
	return r, nil
}

// coerceClosureToFn coerces a non-capturing closure to a fn pointer.
func (c *coerceCtxt) coerceClosureToFn(a, b *ty.Ty) (coerceResult, error) {
	fcx := c.fcx
	if b.Kind() != ty.FnPtr {
		return c.unify(a, b)
	}
	safety := b.FnSig().Safety()
	terr := &infer.TypeError{Kind: infer.ErrSorts, Expected: ty.TypeArg(a), Found: ty.TypeArg(b)}
	sig, err := fcx.sigForClosureCoercion(a, safety, terr)
	if err != nil {
		return coerceResult{}, err
	}
	return c.unifyAnd(ty.NewFnPtr(sig), b, nil, ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.ClosureFnPointer, Safety: safety}))
}

// coerceToRawPtr coerces a reference or raw pointer to the raw pointer
// type b.
func (c *coerceCtxt) coerceToRawPtr(a, b *ty.Ty, mutblB ty.Mutability) (coerceResult, error) {
	var isRef bool
	switch a.Kind() {
	case ty.Ref:
		isRef = true
	case ty.RawPtr:
	default:
		return c.unify(a, b)
	}
	tyA, mutblA := a.Elem(), a.Mutbl()
	if err := coerceMutbls(mutblA, mutblB); err != nil {
		return coerceResult{}, err
	}
	aRaw := ty.NewPtr(tyA, mutblB)
	switch {
	case isRef:
		return c.unifyAnd(aRaw, b, []ty.Adjustment{{Kind: ty.AdjustBuiltinDeref, Target: tyA}},
			ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRawPtr, RefMutbl: ty.NewAutoBorrowMutability(mutblB, false)}))
	case mutblA != mutblB:
		return c.unifyAnd(aRaw, b, nil, ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.MutToConstPointer}))
	}
	return c.unify(aRaw, b)
}

// coerce attempts to coerce expr, whose type is exprTy, to target,
// recording the adjustments on success and returning the type the
// expression has afterwards (rustc FnCtxt::coerce). It has no effect on
// failure.
func (fcx *FnCtxt) coerce(expr *hir.Expr, exprTy, target *ty.Ty, allowTwoPhase bool, cause infer.ObligationCause) (*ty.Ty, error) {
	source := fcx.deeplyResolveIgnoringRegionsWithObligations(exprTy)
	c := newCoerce(fcx, cause, allowTwoPhase, exprGuaranteedToConstituteReadForNever(fcx.tcx, expr))
	c.srcRC, c.targetRC = fcx.exprRegionClass(expr), fcx.coerceTargetRC
	ok, err := infer.CommitIfOkValue(fcx.infcx, func(infer.Snapshot) (coerceResult, error) { return c.coerce(source, target) })
	if err != nil {
		return nil, err
	}
	v := registerInferOk(fcx.rootCtxt, ok)
	fcx.applyAdjustments(expr, v.adj)
	return target, nil
}

// mayCoerce reports whether exprTy may be coerced to target, without
// side effects (rustc may_coerce).
func (fcx *FnCtxt) mayCoerce(exprTy, target *ty.Ty) bool {
	c := newCoerce(fcx, fcx.cause(base.Span{}, infer.CauseExprAssignable), false, true)
	return infer.ProbeValue(fcx.infcx, func(infer.Snapshot) bool {
		ocx := traits.NewObligationCtxt(fcx.infcx)
		ok, err := c.coerce(exprTy, target)
		if err != nil {
			return false
		}
		ocx.RegisterObligations(ok.Obligations)
		return len(ocx.TryEvaluateObligations()) == 0
	})
}

// sigForCoerceLub returns the fn pointer signature of a fn item or
// closure for a LUB coercion.
func (fcx *FnCtxt) sigForCoerceLub(t *ty.Ty, closureUpvarsTerr error) (*ty.FnSig, error) {
	switch t.Kind() {
	case ty.FnDef:
		return fcx.sigForFnDefCoercion(t, 0, false)
	case ty.Closure:
		return fcx.sigForClosureCoercion(t, ty.Safe, closureUpvarsTerr)
	}
	base.Bugf("typeck: sigForCoerceLub called with %v", t)
	return nil, nil
}

// sigForFnDefCoercion returns the signature a fn item reifies to:
// intrinsics and `#[rustc_force_inline]` fns are not coercible; safe
// target-feature fns become safe if the caller has the features
// (rustc sig_for_fn_def_coercion). expected is meaningful if hasExpected.
func (fcx *FnCtxt) sigForFnDefCoercion(fndef *ty.Ty, expected ty.Safety, hasExpected bool) (*ty.FnSig, error) {
	tcx := fcx.tcx
	def := fndef.DefId()
	if tcx.Intrinsic(def) != nil {
		return nil, &infer.TypeError{Kind: infer.ErrIntrinsicCast}
	}
	attrs := tcx.CodegenFnAttrs(def)
	if attrs.Inline == middle.InlineForce {
		return nil, &infer.TypeError{Kind: infer.ErrForceInlineCast}
	}
	sig := tcx.FnSigInstantiated(def, fndef.Args())
	if attrs.SafeTargetFeatures {
		if isTargetFeatureCallSafe(attrs.TargetFeatures, tcx.BodyCodegenAttrs(fcx.bodyDefId).TargetFeatures) {
			sig = sig.WithSafety(ty.Safe)
		} else if hasExpected && expected == ty.Safe {
			return nil, &infer.TypeError{Kind: infer.ErrTargetFeatureCast, ExpectedDef: def}
		}
	}
	if sig.Safety() == ty.Safe && hasExpected && expected == ty.Unsafe {
		return sig.WithSafety(ty.Unsafe), nil
	}
	return sig, nil
}

// isTargetFeatureCallSafe reports whether every feature of the callee is
// enabled in the caller (rustc is_target_feature_call_safe).
func isTargetFeatureCallSafe(callee, caller []middle.TargetFeature) bool {
	for _, f := range callee {
		found := false
		for _, g := range caller {
			if g.Name == f.Name {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// sigForClosureCoercion returns the fn pointer signature of a closure,
// failing with closureUpvarsTerr if the closure mentions upvars (rustc
// sig_for_closure_coercion).
func (fcx *FnCtxt) sigForClosureCoercion(closure *ty.Ty, safety ty.Safety, closureUpvarsTerr error) (*ty.FnSig, error) {
	if u := fcx.tcx.UpvarsMentioned(closure.DefId()); u != nil && u.Len() != 0 {
		return nil, closureUpvarsTerr
	}
	return signatureUnclosure(closure.ClosureArgs().Sig(), safety), nil
}

// signatureUnclosure turns a closure signature `extern "rust-call"
// fn((A, B)) -> R` into `fn(A, B) -> R` with the given safety (rustc
// TyCtxt::signature_unclosure).
func signatureUnclosure(sig *ty.FnSig, safety ty.Safety) *ty.FnSig {
	in := sig.Inputs()
	if len(in) == 0 || in[0].Kind() != ty.Tuple {
		base.Bugf("typeck: signature_unclosure of %v", sig)
	}
	if _, ok := sig.Splatted(); ok {
		base.Bugf("typeck: splatted closure signature %v", sig)
	}
	return ty.NewFnSig(in[0].TupleFields().Slice(), sig.Output(), sig.CVariadic(), safety, ty.AbiRust)
}

// tryFindCoercionLub coerces new and the previous expressions exprs (of
// type prevTy) to a common type and returns it (rustc
// try_find_coercion_lub).
func (fcx *FnCtxt) tryFindCoercionLub(cause infer.ObligationCause, exprs []*hir.Expr, prevTy *ty.Ty, newExpr *hir.Expr, newTy *ty.Ty) (*ty.Ty, error) {
	prevTy = fcx.deeplyResolveIgnoringRegionsWithObligations(prevTy)
	newTy = fcx.deeplyResolveIgnoringRegionsWithObligations(newTy)
	// rustc compares with regions: equal reference types still get a
	// reborrow unless the new expression has the merged type's region.
	if prevTy == newTy && (prevTy.Kind() != ty.Ref || sameRegion(fcx.exprRegionClass(newExpr), fcx.coerceTargetRC)) {
		return prevTy, nil
	}

	terr := &infer.TypeError{Kind: infer.ErrSorts, Expected: ty.TypeArg(prevTy), Found: ty.TypeArg(newTy)}
	var aSig, bSig *ty.FnSig
	haveSigs := false
	pk, nk := prevTy.Kind(), newTy.Kind()
	switch {
	case (pk == ty.FnDef && nk == ty.FnDef) || (pk == ty.Closure && nk == ty.Closure):
		lubbed, err := infer.CommitIfOkValue(fcx.infcx, func(infer.Snapshot) (infer.InferOk[*ty.Ty], error) {
			return fcx.at(cause).Lub(prevTy, newTy)
		})
		if err == nil {
			return registerInferOk(fcx.rootCtxt, lubbed), nil
		}
		fallthrough
	case (pk == ty.Closure && nk == ty.FnDef) || (pk == ty.FnDef && nk == ty.Closure):
		var err error
		if aSig, err = fcx.sigForCoerceLub(prevTy, terr); err != nil {
			return nil, err
		}
		if bSig, err = fcx.sigForCoerceLub(newTy, terr); err != nil {
			return nil, err
		}
		haveSigs = true
	}

	if haveSigs {
		if aSig.Safety() == ty.Safe && bSig.Safety() == ty.Unsafe {
			aSig = aSig.WithSafety(ty.Unsafe)
		} else if bSig.Safety() == ty.Safe && aSig.Safety() == ty.Unsafe {
			bSig = bSig.WithSafety(ty.Unsafe)
		}
		aSig = fcx.normalizeSig(newExpr.Span, aSig)
		bSig = fcx.normalizeSig(newExpr.Span, bSig)
		ok, err := fcx.at(cause).LubFnSigs(aSig, bSig)
		if err != nil {
			return nil, err
		}
		sig := registerInferOk(fcx.rootCtxt, ok)
		fnPtr := ty.NewFnPtr(sig)
		reify := func(t *ty.Ty) ty.Adjust {
			if t.Kind() == ty.Closure {
				return ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.ClosureFnPointer, Safety: sig.Safety()})
			}
			return ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.ReifyFnPointer, Safety: sig.Safety()})
		}
		prevAdj, nextAdj := reify(prevTy), reify(newTy)
		for _, e := range exprs {
			fcx.applyAdjustments(e, []ty.Adjustment{{Kind: prevAdj, Target: fnPtr}})
		}
		fcx.applyAdjustments(newExpr, []ty.Adjustment{{Kind: nextAdj, Target: fnPtr}})
		return fnPtr, nil
	}

	// LUB coercions operate on values, so NeverToAny is always valid.
	c := newCoerce(fcx, cause, false, true)
	c.useLub = true
	c.srcRC, c.targetRC = fcx.exprRegionClass(newExpr), fcx.coerceTargetRC

	var firstError error
	if !fcx.results.Adjustments().ContainsKey(newExpr.HirId) {
		ok, err := infer.CommitIfOkValue(fcx.infcx, func(infer.Snapshot) (coerceResult, error) { return c.coerce(newTy, prevTy) })
		if err == nil {
			v := registerInferOk(fcx.rootCtxt, ok)
			fcx.applyAdjustments(newExpr, v.adj)
			return v.target, nil
		}
		firstError = err
	}

	ok, err := infer.CommitIfOkValue(fcx.infcx, func(infer.Snapshot) (coerceResult, error) { return c.coerce(prevTy, newTy) })
	if err != nil {
		if firstError != nil {
			return nil, firstError
		}
		return nil, err
	}
	v := registerInferOk(fcx.rootCtxt, ok)
	for _, e := range exprs {
		fcx.applyAdjustments(e, v.adj)
	}
	return v.target, nil
}

// exprGuaranteedToConstituteReadForNever reports whether evaluating expr
// reads its value, so that a `!`-typed place expression diverges (rustc
// TyCtxt::expr_guaranteed_to_constitute_read_for_never).
func exprGuaranteedToConstituteReadForNever(tcx *middle.Ctxt, expr *hir.Expr) bool {
	if !expr.IsSyntacticPlaceExpr() {
		return true
	}
	switch p := tcx.ParentHirNode(expr.HirId).(type) {
	case *hir.Expr:
		switch k := p.Kind.(type) {
		case *hir.ExprAddrOf, *hir.ExprFieldAccess:
			return false
		case *hir.ExprType, *hir.ExprUnsafeBinderCast:
			return exprGuaranteedToConstituteReadForNever(tcx, p)
		case *hir.ExprAssign:
			return expr.HirId != k.Lhs.HirId
		case *hir.ExprMatch:
			for _, arm := range k.Arms {
				if !arm.Pat.IsGuaranteedToConstituteReadForNever() {
					return false
				}
			}
			return true
		case *hir.LetExpr:
			return k.Pat.IsGuaranteedToConstituteReadForNever()
		case *hir.ConstBlock, *hir.ExprLoop, *hir.ExprLit, *hir.ExprPath, *hir.ExprContinue, *hir.ExprOffsetOf, *hir.ExprErr:
			base.Bugf("typeck: no sub-expression expected in %T", k)
		}
		return true
	case *hir.LetStmt:
		if p.Init != nil && p.Init.HirId == expr.HirId {
			return p.Pat.IsGuaranteedToConstituteReadForNever()
		}
		return false
	case *hir.Block, *hir.Arm, *hir.ExprField, *hir.AnonConst, *hir.ConstBlock, *hir.ConstArg, *hir.Stmt,
		*hir.TyPat, *hir.Pat:
		return true
	case *hir.Item:
		switch p.Kind.(type) {
		case *hir.ItemConst, *hir.ItemStatic:
			return true
		}
	case *hir.TraitItem:
		_, ok := p.Kind.(*hir.TraitItemConst)
		return ok
	case *hir.ImplItem:
		_, ok := p.Kind.(*hir.ImplItemConst)
		return ok
	}
	return false
}

// CoerceMany coerces a set of expressions (match arms, if branches, break
// values, returns) to a common type, computing the LUB as needed (rustc
// CoerceMany).
type CoerceMany struct {
	expectedTy *ty.Ty
	finalTy    *ty.Ty
	pushed     []*hir.Expr
	// rc is the region class of expectedTy's references, mergedRC that
	// of the merged type (see regionClass).
	rc, mergedRC regionClass
}

// withRC sets the region class of the expected type and returns c.
func (c *CoerceMany) withRC(rc regionClass) *CoerceMany {
	c.rc, c.mergedRC = rc, rc
	return c
}

// newCoerceMany returns a CoerceMany for expected type expectedTy.
func newCoerceMany(expectedTy *ty.Ty) *CoerceMany {
	return &CoerceMany{expectedTy: expectedTy}
}

// newCoerceManyWithCapacity returns a CoerceMany expecting n expressions.
func newCoerceManyWithCapacity(expectedTy *ty.Ty, n int) *CoerceMany {
	return &CoerceMany{expectedTy: expectedTy, pushed: make([]*hir.Expr, 0, n)}
}

// expectedTyOf returns the expected type the expressions are coerced to.
func (c *CoerceMany) expectedTyOf() *ty.Ty { return c.expectedTy }

// mergedTy returns the LUB of the types seen so far, or the expected
// type if none.
func (c *CoerceMany) mergedTy() *ty.Ty {
	if c.finalTy != nil {
		return c.finalTy
	}
	return c.expectedTy
}

// coerce adds expr of type exprTy to the set (rustc CoerceMany::coerce).
func (c *CoerceMany) coerce(fcx *FnCtxt, cause infer.ObligationCause, expr *hir.Expr, exprTy *ty.Ty) {
	c.coerceInner(fcx, cause, expr, exprTy, false)
}

// coerceForcedUnit adds an implicit `()` (a missing else, `break;`) to
// the set, with the unit as the "found" type.
func (c *CoerceMany) coerceForcedUnit(fcx *FnCtxt, cause infer.ObligationCause) {
	c.coerceInner(fcx, cause, nil, ty.Types.Unit, false)
}

// coerceForcedUnitLabeled is coerceForcedUnit with rustc's
// label_unit_as_expected flag: when set (`return;`), the unit is the
// "expected" side of the equation.
func (c *CoerceMany) coerceForcedUnitLabeled(fcx *FnCtxt, cause infer.ObligationCause, labelUnitAsExpected bool) {
	c.coerceInner(fcx, cause, nil, ty.Types.Unit, labelUnitAsExpected)
}

// coerceInner is the coercion engine; a nil expr is a forced unit (rustc
// coerce_inner).
func (c *CoerceMany) coerceInner(fcx *FnCtxt, cause infer.ObligationCause, expr *hir.Expr, exprTy *ty.Ty, labelExpressionAsExpected bool) {
	if exprTy.IsTyVar() {
		exprTy = fcx.infcx.ShallowResolve(exprTy)
	}
	expected, found := c.mergedTy(), exprTy
	if labelExpressionAsExpected {
		expected, found = exprTy, c.mergedTy()
	}

	prevRC := fcx.coerceTargetRC
	fcx.coerceTargetRC = c.mergedRC
	defer func() { fcx.coerceTargetRC = prevRC }()

	var result *ty.Ty
	var err error
	switch {
	case expr != nil && len(c.pushed) == 0:
		result, err = fcx.coerce(expr, exprTy, c.expectedTy, false, cause)
	case expr != nil:
		result, err = fcx.tryFindCoercionLub(cause, c.pushed, c.mergedTy(), expr, exprTy)
		if err == nil && fcx.shallowResolve(exprTy).Kind() == ty.Ref {
			// The LUB of two references has the greatest lower bound of
			// their regions (rustc lattice: GLB of regions for LUB of types).
			c.mergedRC = fcx.glbRegionClass(c.mergedRC, fcx.exprRegionClass(expr))
		}
	default:
		if !exprTy.IsUnit() {
			base.Bugf("typeck: if let hack without unit type")
		}
		var obls infer.PredicateObligations
		obls, err = fcx.at(cause).Eq(infer.DefineOpaqueTypes(true), expected, found)
		if err == nil {
			fcx.registerPredicates(obls)
			result = exprTy
		}
	}
	if err != nil {
		base.Bugf("typeck: mismatched types at %v: expected %v, found %v: %v", cause.Span,
			fcx.resolveVarsIfPossible(expected), fcx.resolveVarsIfPossible(found), err)
	}
	c.finalTy = result
	if expr != nil {
		c.pushed = append(c.pushed, expr)
	}
}

// complete returns the final type: the LUB, or `!` if no expression was
// added.
func (c *CoerceMany) complete(fcx *FnCtxt) *ty.Ty {
	fcx.completedRC, fcx.hasCompletedRC = c.mergedRC, true
	if c.finalTy != nil {
		return c.finalTy
	}
	if len(c.pushed) != 0 {
		base.Bugf("typeck: CoerceMany without final type has expressions")
	}
	return ty.Types.Never
}
