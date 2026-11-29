package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Calls: a port of rustc_hir_typeck/src/callee.rs (minus diagnostics; the
// call-ABI check, constness enforcement and fn delegation adjustments are
// error-only or unused).

// callStepKind is the variant of a callStep (rustc CallStep).
type callStepKind uint8

const (
	callBuiltin callStepKind = iota
	callDeferredClosure
	callOverloaded
)

type callStep struct {
	kind     callStepKind
	calleeTy *ty.Ty       // callBuiltin
	closure  base.DefId   // callDeferredClosure
	sig      *ty.FnSig    // callDeferredClosure
	method   MethodCallee // callOverloaded
}

// checkExprCall type-checks `callee(args)`.
func (fcx *FnCtxt) checkExprCall(call, callee *hir.Expr, args []*hir.Expr, expected Expectation) *ty.Ty {
	var origCalleeTy *ty.Ty
	if _, ok := callee.Kind.(*hir.ExprPath); ok {
		origCalleeTy = fcx.checkExprWithExpectationAndArgs(callee, noExpectation, call)
	} else {
		origCalleeTy = fcx.checkExpr(callee)
	}
	exprTy := fcx.deeplyResolveIgnoringRegionsWithObligations(origCalleeTy)

	ad := fcx.autoderef(callee.Span, exprTy)
	var result *callStep
	for result == nil {
		if _, _, ok := ad.Next(); !ok {
			break
		}
		result = fcx.tryOverloadedCallStep(call, callee, args, ad)
	}
	fcx.registerPredicates(ad.Obligations())

	if result == nil {
		base.Bugf("typeck: expected function, found %v at %v", exprTy, callee.Span)
	}
	var output *ty.Ty
	switch result.kind {
	case callBuiltin:
		output = fcx.confirmBuiltinCall(call, callee, result.calleeTy, args, expected)
	case callDeferredClosure:
		output = fcx.confirmDeferredClosureCall(call, args, expected, result.closure, result.sig)
	case callOverloaded:
		output = fcx.confirmOverloadedCall(call, args, expected, result.method)
	}
	// The return type of called functions must be well-formed.
	fcx.registerWfObligation(ty.TypeArg(output), call.Span)
	return output
}

func (fcx *FnCtxt) tryOverloadedCallStep(call, callee *hir.Expr, args []*hir.Expr, ad *Autoderef) *callStep {
	tcx := fcx.tcx
	adjustedTy := fcx.deeplyResolveIgnoringRegionsWithObligations(ad.FinalTy())

	switch adjustedTy.Kind() {
	case ty.FnDef, ty.FnPtr:
		fcx.applyAdjustments(callee, fcx.adjustSteps(ad))
		return &callStep{kind: callBuiltin, calleeTy: adjustedTy}
	case ty.Closure:
		if _, known := fcx.infcx.ClosureKind(adjustedTy); !known {
			// The closure kind is decided by upvar analysis; defer.
			def := adjustedTy.DefId()
			sig := adjustedTy.ClosureArgs().Sig()
			adjustments := fcx.adjustSteps(ad)
			fcx.recordDeferredCallResolution(def, &deferredCallResolution{
				callExpr: call, calleeExpr: callee, closureTy: adjustedTy, adjustments: adjustments, fnSig: sig,
			})
			return &callStep{kind: callDeferredClosure, closure: def, sig: sig}
		}
	case ty.CoroutineClosure:
		if _, known := fcx.infcx.ClosureKind(adjustedTy); !known {
			def := adjustedTy.DefId()
			cargs := adjustedTy.CoroutineClosureArgs()
			ccs := cargs.CoroutineClosureSig()
			tupledUpvarsTy := fcx.infcx.NextTyVar(callee.Span)
			// The coroutine may have a different kind than the closure
			// (no captures implement FnOnce): use a variable.
			kindTy := fcx.infcx.NextTyVar(callee.Span)
			out := ccs.ToCoroutine(cargs.ParentArgs(), kindTy, tcx.CoroutineForClosure(def), tupledUpvarsTy)
			sig := ty.NewFnSig([]*ty.Ty{ccs.TupledInputsTy}, out, ccs.Sig.CVariadic(), ccs.Sig.Safety(), ccs.Sig.Abi())
			adjustments := fcx.adjustSteps(ad)
			fcx.recordDeferredCallResolution(def, &deferredCallResolution{
				callExpr: call, calleeExpr: callee, closureTy: adjustedTy, adjustments: adjustments, fnSig: sig,
			})
			return &callStep{kind: callDeferredClosure, closure: def, sig: sig}
		}
	case ty.Ref:
		// `f: &mut impl FnMut()` is called as `FnMut::call_mut(&mut *f, ())`:
		// deref once more instead of autoref'ing the reference.
		if ad.StepCount() == 0 {
			return nil
		}
	case ty.Infer:
		if adjustedTy.IsTyVar() {
			base.Bugf("typeck: type annotations needed for callee at %v", ad.Span())
		}
	case ty.Error:
		return nil
	}

	autoref, method, ok := fcx.tryOverloadedCallTraits(call, adjustedTy, args, true)
	if !ok {
		autoref, method, ok = fcx.tryOverloadedCallTraits(call, adjustedTy, nil, false)
	}
	if !ok {
		return nil
	}
	adjustments := fcx.adjustSteps(ad)
	if autoref != nil {
		adjustments = append(adjustments, *autoref)
	}
	fcx.applyAdjustments(callee, adjustments)
	return &callStep{kind: callOverloaded, method: method}
}

// tryOverloadedCallTraits looks for a Fn*/AsyncFn* impl of adjustedTy;
// with withArgs, the argument tuple has one fresh variable per argument.
func (fcx *FnCtxt) tryOverloadedCallTraits(call *hir.Expr, adjustedTy *ty.Ty, args []*hir.Expr, withArgs bool) (*ty.Adjustment, MethodCallee, bool) {
	tcx := fcx.tcx
	type choice struct {
		item   middle.LangItem
		method string
		borrow bool
	}
	fnTraits := []choice{
		{middle.LangItemFn, "call", true},
		{middle.LangItemFnMut, "call_mut", true},
		{middle.LangItemFnOnce, "call_once", false},
	}
	asyncTraits := []choice{
		{middle.LangItemAsyncFn, "async_call", true},
		{middle.LangItemAsyncFnMut, "async_call_mut", true},
		{middle.LangItemAsyncFnOnce, "async_call_once", false},
	}
	// Async closures prefer AsyncFn* (they all implement FnOnce).
	var choices []choice
	if fcx.shallowResolve(adjustedTy).Kind() == ty.CoroutineClosure {
		choices = append(append(choices, asyncTraits...), fnTraits...)
	} else {
		choices = append(append(choices, fnTraits...), asyncTraits...)
	}
	for _, c := range choices {
		trait, ok := tcx.LangItem(c.item)
		if !ok {
			continue
		}
		var inputTy *ty.Ty
		if withArgs {
			vars := make([]*ty.Ty, len(args))
			for i, e := range args {
				vars[i] = fcx.infcx.NextTyVar(e.Span)
			}
			inputTy = ty.NewTup(vars...)
		}
		// Opaques are treated as rigid so that `Box<impl FnOnce()>`
		// picks FnOnce rather than an ambiguous Fn.
		ok2, found := fcx.lookupMethodForOperator(fcx.misc(call.Span), c.method, trait, adjustedTy, inputTy, TreatOpaquesAsRigid)
		if !found {
			continue
		}
		method := registerInferOk(fcx.rootCtxt, ok2)
		var autoref *ty.Adjustment
		if c.borrow {
			recv := method.Sig.Inputs()[0]
			if recv.Kind() != ty.Ref {
				base.Bugf("typeck: expected `Fn`/`FnMut` to take its receiver by reference, found %v", recv)
			}
			// No two-phase borrows for overloaded calls.
			autoref = &ty.Adjustment{
				Kind:   ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRef, RefMutbl: ty.NewAutoBorrowMutability(recv.Mutbl(), false)}),
				Target: recv,
			}
		}
		return autoref, method, true
	}
	return nil, MethodCallee{}, false
}

func (fcx *FnCtxt) confirmBuiltinCall(call, callee *hir.Expr, calleeTy *ty.Ty, args []*hir.Expr, expected Expectation) *ty.Ty {
	tcx := fcx.tcx
	var sig *ty.FnSig
	var fnId splatLoweringInfo
	var calleeArgs ty.GenericArgs
	hasArgs := false
	switch calleeTy.Kind() {
	case ty.FnDef:
		sig = tcx.FnSigInstantiated(calleeTy.DefId(), calleeTy.Args())
		fnId = splatFnDef(calleeTy.DefId())
		calleeArgs, hasArgs = calleeTy.Args(), true
	case ty.FnPtr:
		sig = calleeTy.FnSig()
		fnId = splatFnPtr(calleeTy)
	default:
		base.Bugf("typeck: builtin call of %v", calleeTy)
	}
	// Late-bound regions are erased; renormalize the signature (it was
	// under a binder before).
	sig = fcx.normalizeSig(call.Span, sig)

	fcx.checkArgumentTypes(call.Span, call, sig.Inputs(), sig.Output(), expected, args, sig.CVariadic(),
		tupleArgsWithFnSig(sig, false), fnId, calleeArgs, hasArgs)

	if sig.Abi() == ty.AbiRustCall {
		sp := call.Span
		if len(args) > 0 {
			sp = args[len(args)-1].Span
		}
		ins := sig.Inputs()
		if _, splatted := sig.Splatted(); len(ins) == 0 || splatted {
			base.Bugf("typeck: functions with the \"rust-call\" ABI must take a single non-self tuple argument at %v", sp)
		}
		last := ins[len(ins)-1]
		fcx.registerBound(last, tcx.RequireLangItem(middle.LangItemTuple, sp), fcx.misc(sp))
		fcx.requireTypeIsSized(last, sp, infer.CauseMisc)
	}
	return sig.Output()
}

func (fcx *FnCtxt) confirmDeferredClosureCall(call *hir.Expr, args []*hir.Expr, expected Expectation, closure base.DefId, sig *ty.FnSig) *ty.Ty {
	// The kind (Fn/FnMut/FnOnce) is not known yet, but the argument and
	// return types are.
	fcx.checkArgumentTypes(call.Span, call, sig.Inputs(), sig.Output(), expected, args, sig.CVariadic(),
		TupleArgumentsFlag{Kind: TupleAllCallArgs}, splatFnDef(closure), ty.GenericArgs{}, false)
	return sig.Output()
}

func (fcx *FnCtxt) confirmOverloadedCall(call *hir.Expr, args []*hir.Expr, expected Expectation, method MethodCallee) *ty.Ty {
	if _, splatted := method.Sig.Splatted(); splatted {
		base.Bugf("typeck: splatting is not supported on rust-call tuples")
	}
	fcx.checkArgumentTypes(call.Span, call, method.Sig.Inputs()[1:], method.Sig.Output(), expected, args, method.Sig.CVariadic(),
		TupleArgumentsFlag{Kind: TupleAllCallArgs}, splatFnDef(method.DefId), ty.GenericArgs{}, false)
	fcx.writeMethodCallAndEnforceEffects(call.HirId, call.Span, method)
	return method.Sig.Output()
}

// deferredCallResolution is a call of a closure whose kind was not known
// when the call was checked (rustc DeferredCallResolution).
type deferredCallResolution struct {
	callExpr    *hir.Expr
	calleeExpr  *hir.Expr
	closureTy   *ty.Ty
	adjustments []ty.Adjustment
	fnSig       *ty.FnSig
}

// resolve resolves the call now that the closure kind is known (rustc
// DeferredCallResolution::resolve).
func (d *deferredCallResolution) resolve(fcx *FnCtxt) {
	if _, known := fcx.infcx.ClosureKind(d.closureTy); !known {
		base.Bugf("typeck: deferred closure call resolved before the closure kind is known")
	}
	autoref, method, ok := fcx.tryOverloadedCallTraits(d.callExpr, d.closureTy, nil, false)
	if !ok {
		base.Bugf("typeck: expected to find a suitable Fn/FnMut/FnOnce implementation for %v", d.closureTy)
	}
	// Reconcile the newly instantiated signature with the old one.
	ms := method.Sig
	ins := ms.Inputs()[1:]
	for i, selfArg := range d.fnSig.Inputs() {
		if i < len(ins) {
			fcx.demandEqtype(d.callExpr.Span, selfArg, ins[i])
		}
	}
	fcx.demandEqtype(d.callExpr.Span, ms.Output(), d.fnSig.Output())
	adjustments := d.adjustments
	if autoref != nil {
		adjustments = append(adjustments, *autoref)
	}
	fcx.applyAdjustments(d.calleeExpr, adjustments)
	fcx.writeMethodCallAndEnforceEffects(d.callExpr.HirId, d.callExpr.Span, method)
}
