package typeck

import (
	"strconv"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Expressions: a port of rustc_hir_typeck/src/expr.rs.

// checkExpr type-checks expr without expectation.
func (fcx *FnCtxt) checkExpr(expr *hir.Expr) *ty.Ty {
	return fcx.checkExprWithExpectation(expr, noExpectation)
}

// checkExprWithHint type-checks expr expecting (not requiring) expected.
func (fcx *FnCtxt) checkExprWithHint(expr *hir.Expr, expected *ty.Ty) *ty.Ty {
	return fcx.checkExprWithExpectation(expr, expectHasType(expected))
}

// checkExprHasType type-checks expr and requires its type to be a subtype
// of expected, allowing only the never-to-any coercion (rustc
// check_expr_has_type_or_error).
func (fcx *FnCtxt) checkExprHasType(expr *hir.Expr, expected *ty.Ty) *ty.Ty {
	t := fcx.checkExprWithExpectation(expr, expectHasType(expected))
	if fcx.deeplyResolveIgnoringRegionsWithObligations(t).IsNever() && exprGuaranteedToConstituteReadForNever(fcx.tcx, expr) {
		if adj, ok := fcx.results.Adjustments().Get(expr.HirId); ok {
			if len(adj) == 1 && adj[0].Kind.Kind == ty.AdjustNeverToAny {
				return adj[0].Target
			}
			base.Bugf("typeck: expression with never type wound up being adjusted at %v", expr.Span)
		}
		adjTy := fcx.infcx.NextTyVar(expr.Span)
		fcx.applyAdjustments(expr, []ty.Adjustment{{Kind: ty.AdjustNeverToAnyKind, Target: adjTy}})
		t = adjTy
	}
	fcx.demandSuptype(expr.Span, expected, t)
	return t
}

// checkExprCoercibleToType type-checks expr and coerces it to expected
// (rustc check_expr_coercible_to_type); expectedTyExpr is the expression
// expected comes from, if any.
func (fcx *FnCtxt) checkExprCoercibleToType(expr *hir.Expr, expected *ty.Ty, expectedTyExpr *hir.Expr) *ty.Ty {
	rc := fcx.regionVarClass(regionFresh)
	t := fcx.checkExprWithExpectation(expr, expectHasTypeRC(expected, rc))
	prev := fcx.coerceTargetRC
	fcx.coerceTargetRC = rc
	t = fcx.demandCoerce(expr, t, expected, expectedTyExpr, false)
	fcx.coerceTargetRC = prev
	return t
}

// checkExprWithExpectationAndNeeds type-checks expr and converts its
// implicit derefs to mutable ones if it is used as a mutable place.
func (fcx *FnCtxt) checkExprWithExpectationAndNeeds(expr *hir.Expr, expected Expectation, needs Needs) *ty.Ty {
	t := fcx.checkExprWithExpectation(expr, expected)
	if needs == NeedsMutPlace {
		fcx.convertPlaceDerefsToMutable(expr)
	}
	return t
}

// checkExprWithNeeds type-checks expr, which is used as a mutable place
// if needs is NeedsMutPlace.
func (fcx *FnCtxt) checkExprWithNeeds(expr *hir.Expr, needs Needs) *ty.Ty {
	return fcx.checkExprWithExpectationAndNeeds(expr, noExpectation, needs)
}

// checkExprWithExpectation type-checks expr with an expectation.
func (fcx *FnCtxt) checkExprWithExpectation(expr *hir.Expr, expected Expectation) *ty.Ty {
	return fcx.checkExprWithExpectationAndArgs(expr, expected, nil)
}

// checkExprWithExpectationAndArgs type-checks expr; call is the call
// expression when expr is its callee path.
func (fcx *FnCtxt) checkExprWithExpectationAndArgs(expr *hir.Expr, expected Expectation, call *hir.Expr) *ty.Ty {
	// Whether a past expression diverges doesn't affect type checking of
	// this one.
	oldDiverges := fcx.diverges
	fcx.diverges = Diverges{}
	if fcx.isWholeBody {
		fcx.isWholeBody = false
		fcx.diverges = fcx.functionDivergesBecauseOfEmptyArguments
	}

	var t *ty.Ty
	if p, ok := expr.Kind.(*hir.ExprPath); ok {
		t = fcx.checkExprPath(p.QPath, expr, call)
	} else {
		t = fcx.checkExprKind(expr, expected)
	}
	t = fcx.deeplyResolveIgnoringRegions(t)

	// An expression of type `!` diverges, unless it is a place that is
	// not read.
	if fcx.deeplyResolveIgnoringRegionsWithObligations(t).IsNever() && exprGuaranteedToConstituteReadForNever(fcx.tcx, expr) {
		fcx.diverges = fcx.diverges.or(divergesAlways(expr.Span))
	}
	fcx.recordExprRegionClass(expr, expected)
	fcx.writeTy(expr.HirId, t)
	fcx.diverges = fcx.diverges.or(oldDiverges)
	return t
}

func (fcx *FnCtxt) checkExprKind(expr *hir.Expr, expected Expectation) *ty.Ty {
	tcx := fcx.tcx
	switch k := expr.Kind.(type) {
	case *hir.ExprLit:
		return fcx.checkExprLit(&k.Lit, expected)
	case *hir.ExprBinary:
		return fcx.checkExprBinop(expr, k.Op, k.Lhs, k.Rhs, expected)
	case *hir.ExprAssign:
		return fcx.checkExprAssign(expr, expected, k.Lhs, k.Rhs, k.Span)
	case *hir.ExprAssignOp:
		return fcx.checkExprAssignOp(expr, k.Op, k.Lhs, k.Rhs, expected)
	case *hir.ExprUnary:
		return fcx.checkExprUnop(k.Op, k.Expr, expected, expr)
	case *hir.ExprAddrOf:
		return fcx.checkExprAddrOf(k.Kind, k.Mutbl, k.Expr, expected, expr)
	case *hir.ExprPath:
		return fcx.checkExprPath(k.QPath, expr, nil)
	case *hir.InlineAsm:
		fcx.deferredAsmChecks = append(fcx.deferredAsmChecks, deferredAsm{k, expr.HirId})
		return fcx.checkExprAsm(k, expr.Span)
	case *hir.ExprOffsetOf:
		return fcx.checkExprOffsetOf(k.Container, k.Fields, expr)
	case *hir.ExprBreak:
		return fcx.checkExprBreak(k.Dest, k.Value, expr)
	case *hir.ExprContinue:
		return ty.Types.Never
	case *hir.ExprRet:
		return fcx.checkExprReturn(k.Value, expr)
	case *hir.ExprBecome:
		return fcx.checkExprBecome(k.Expr, expr)
	case *hir.LetExpr:
		return fcx.checkExprLet(k, expr.HirId)
	case *hir.ExprLoop:
		return fcx.checkExprLoop(k.Body, k.Source, expected, expr)
	case *hir.ExprMatch:
		return fcx.checkExprMatch(expr, k.Scrutinee, k.Arms, expected, k.Source)
	case *hir.Closure:
		return fcx.checkExprClosure(k, expr.Span, expected)
	case *hir.ExprBlock:
		return fcx.checkExprBlock(k.Block, expected)
	case *hir.ExprCall:
		return fcx.checkExprCall(expr, k.Fn, k.Args, expected)
	case *hir.ExprUse:
		return fcx.checkExprWithExpectation(k.Expr, expected)
	case *hir.ExprMethodCall:
		return fcx.checkExprMethodCall(expr, k.Segment, k.Receiver, k.Args, expected)
	case *hir.ExprCast:
		return fcx.checkExprCast(k.Expr, k.Ty, expr)
	case *hir.ExprType:
		ascribed := fcx.lowerTySavingUserProvidedTy(k.Ty)
		t := fcx.checkExprWithHint(k.Expr, ascribed)
		fcx.demandEqtype(k.Expr.Span, ascribed, t)
		return ascribed
	case *hir.ExprIf:
		return fcx.checkExprIf(expr.HirId, k.Cond, k.Then, k.Else, expr.Span, expected)
	case *hir.ExprDropTemps:
		return fcx.checkExprWithExpectation(k.Expr, expected)
	case *hir.ExprArray:
		return fcx.checkExprArray(k.Elems, expected, expr)
	case *hir.ConstBlock:
		return fcx.checkExprConstBlock(k, expected)
	case *hir.ExprRepeat:
		return fcx.checkExprRepeat(k.Elem, k.Count, expected, expr)
	case *hir.ExprTup:
		return fcx.checkExprTuple(k.Elems, expected, expr)
	case *hir.ExprStruct:
		return fcx.checkExprStruct(expr, expected, k.QPath, k.Fields, k.Tail)
	case *hir.ExprFieldAccess:
		return fcx.checkExprField(expr, k.Expr, k.Field, expected)
	case *hir.ExprIndex:
		return fcx.checkExprIndex(k.Base, k.Index, expr)
	case *hir.ExprYield:
		return fcx.checkExprYield(k.Value, expr)
	case *hir.ExprUnsafeBinderCast:
		base.Unsupportedf(expr.Span, "unsafe binder casts (`wrap_binder!`/`unwrap_binder!`)")
	case *hir.ExprErr:
		base.Bugf("typeck: erroneous expression at %v", expr.Span)
	default:
		base.Bugf("typeck: unknown expression kind %T", expr.Kind)
	}
	_ = tcx
	return nil
}

func (fcx *FnCtxt) checkExprUnop(op hir.UnOp, oprnd *hir.Expr, expected Expectation, expr *hir.Expr) *ty.Ty {
	expectedInner := expected
	if op == hir.UnDeref {
		expectedInner = noExpectation
	}
	oprndT := fcx.checkExprWithExpectation(oprnd, expectedInner)
	switch op {
	case hir.UnDeref:
		// Builtin pointers vs overloaded Deref needs a resolved type.
		oprndT = fcx.structurallyResolveType(expr.Span, oprndT)
		t, ok := fcx.lookupDerefing(expr, oprnd, oprndT)
		if !ok {
			base.Bugf("typeck: type %v cannot be dereferenced at %v", oprndT, expr.Span)
		}
		return t
	case hir.UnNot:
		oprndT = fcx.deeplyResolveIgnoringRegionsWithObligations(oprndT)
		result := fcx.checkUserUnop(expr, oprnd, oprndT, op, expectedInner)
		if oprndT.IsIntegral() || oprndT.IsBool() {
			return oprndT
		}
		return result
	default: // UnNeg
		oprndT = fcx.deeplyResolveIgnoringRegionsWithObligations(oprndT)
		result := fcx.checkUserUnop(expr, oprnd, oprndT, op, expectedInner)
		if oprndT.IsNumeric() {
			return oprndT
		}
		return result
	}
}

func (fcx *FnCtxt) checkExprAddrOf(kind hir.BorrowKind, mutbl hir.Mutability, oprnd *hir.Expr, expected Expectation, expr *hir.Expr) *ty.Ty {
	hint := noExpectation
	if et := expected.onlyHasType(fcx); et != nil {
		switch t := fcx.deeplyResolveIgnoringRegionsWithObligations(et); t.Kind() {
		case ty.Ref, ty.RawPtr:
			if oprnd.IsSyntacticPlaceExpr() {
				// Places may legitimately have unsized types.
				hint = expectHasType(t.Elem())
			} else {
				hint = rvalueHint(fcx, t.Elem())
			}
		}
	}
	t := fcx.checkExprWithExpectationAndNeeds(oprnd, hint, needsMaybeMutPlace(mutbl))
	m := ty.Mutability(mutbl)
	switch kind {
	case hir.BorrowRaw:
		return ty.NewPtr(t, m)
	case hir.BorrowRef:
		return ty.NewRef(t, m)
	}
	// `&pin` borrows produce Pin<&T>.
	return fcx.tcx.NewGenericAdt(middle.LangItemPin, ty.NewRef(t, m))
}

// checkExprPath type-checks a path expression; call is the enclosing call
// when the path is its callee.
func (fcx *FnCtxt) checkExprPath(qpath hir.QPath, expr *hir.Expr, call *hir.Expr) *ty.Ty {
	tcx := fcx.tcx
	var callArgs []*hir.Expr
	if call != nil {
		callArgs = call.Kind.(*hir.ExprCall).Args
	}
	// Lang-item calls from desugarings get their obligations with a
	// special cause code in rustc; only the instantiation matters here.
	if len(callArgs) == 1 {
		if q, ok := qpath.(*hir.QPathResolved); ok && q.Path.Res.Kind == hir.ResDef {
			def := q.Path.Res.DefId
			if li, ok := tcx.AsLangItem(def); ok {
				special := false
				switch li {
				case middle.LangItemIntoFutureIntoFuture:
					special = expr.Span.IsDesugaring(base.DesugaringAwait)
				case middle.LangItemIntoIterIntoIter, middle.LangItemIteratorNext:
					special = expr.Span.IsDesugaring(base.DesugaringForLoop)
				case middle.LangItemTryTraitFromOutput:
					special = expr.Span.IsDesugaring(base.DesugaringTryBlock)
				case middle.LangItemTryTraitBranch, middle.LangItemTryTraitFromResidual:
					special = expr.Span.IsDesugaring(base.DesugaringQuestionMark)
				}
				if special {
					args := fcx.infcx.FreshArgsForItem(expr.Span, def)
					fcx.addRequiredObligationsWithCode(expr.Span, def, args, func(int, base.Span) infer.ObligationCause {
						return fcx.misc(expr.Span)
					})
					return tcx.TypeOfInstantiated(def, args)
				}
			}
		}
	}

	res, optTy, segs := fcx.resolveTyAndResFullyQualifiedCall(qpath, expr.HirId, expr.Span)
	if res.Kind == hir.ResErr || res.IsDef(base.DefVariant) {
		base.Bugf("typeck: unexpected resolution %v of value path at %v", res, expr.Span)
	}
	span := expr.Span
	if call != nil {
		span = call.Span
	}
	t, _ := fcx.instantiateValuePath(segs, optTy, res, span, expr.Span, expr.HirId)

	if t.Kind() == ty.FnDef {
		sig := fnSigOfFnDef(tcx, t)
		if !tcx.FeatureEnabled(fcx.bodyDefId.Krate, "unsized_fn_params") {
			for i, in := range sig.Inputs() {
				sp := expr.Span
				if i < len(callArgs) {
					sp = callArgs[i].Span
				}
				fcx.requireTypeIsSizedDeferred(in, sp, infer.CauseSizedArgumentType)
			}
		}
		// Struct constructors must not return unsized types.
		fcx.requireTypeIsSizedDeferred(sig.Output(), span, infer.CauseSizedReturnType)
	}

	// Type arguments must be well-formed at the instantiation.
	fcx.addWfBounds(fcx.results.NodeArgs(expr.HirId), expr.Span)
	return t
}

// fnSigOfFnDef returns the instantiated signature of a FnDef type.
func fnSigOfFnDef(tcx *middle.Ctxt, t *ty.Ty) *ty.FnSig {
	return tcx.FnSigInstantiated(t.DefId(), t.Args())
}

func (fcx *FnCtxt) checkExprBreak(dest hir.Destination, value *hir.Expr, expr *hir.Expr) *ty.Ty {
	target := dest.TargetId
	var eTy *ty.Ty
	var cause infer.ObligationCause
	if value != nil {
		ctxt := fcx.enclosingBreakables.optFindBreakable(target)
		if ctxt == nil || ctxt.coerce == nil {
			base.Bugf("typeck: break with value outside `loop` at %v", expr.Span)
		}
		eTy = fcx.checkExprWithHint(value, ctxt.coerce.expectedTyOf())
		cause = fcx.misc(value.Span)
	} else {
		eTy = ty.Types.Unit
		cause = fcx.misc(expr.Span)
	}
	ctxt := fcx.enclosingBreakables.optFindBreakable(target)
	if ctxt == nil {
		base.Bugf("typeck: break outside loop at %v", expr.Span)
	}
	if ctxt.coerce != nil {
		if value != nil {
			ctxt.coerce.coerce(fcx, cause, value, eTy)
		} else {
			ctxt.coerce.coerceForcedUnit(fcx, cause)
		}
	} else if value != nil {
		base.Bugf("typeck: break with value from a non-`loop` at %v", expr.Span)
	}
	// A break may exit the loop unless its value diverges.
	ctxt.mayBreak = ctxt.mayBreak || !fcx.diverges.isAlways()
	return ty.Types.Never
}

func (fcx *FnCtxt) checkExprReturn(value *hir.Expr, expr *hir.Expr) *ty.Ty {
	switch {
	case fcx.retCoercion == nil:
		base.Bugf("typeck: return outside of a fn body at %v", expr.Span)
	case value != nil:
		if !fcx.hasRetCoercionSpan {
			fcx.retCoercionSpan, fcx.hasRetCoercionSpan = value.Span, true
		}
		fcx.checkReturnOrBodyTail(value, true)
	default:
		if !fcx.hasRetCoercionSpan {
			fcx.retCoercionSpan, fcx.hasRetCoercionSpan = expr.Span, true
		}
		fcx.retCoercion.coerceForcedUnitLabeled(fcx, fcx.misc(expr.Span), true)
	}
	return ty.Types.Never
}

func (fcx *FnCtxt) checkExprBecome(call, expr *hir.Expr) *ty.Ty {
	if fcx.retCoercion == nil {
		base.Bugf("typeck: become outside of a fn body at %v", expr.Span)
	}
	retTy := fcx.retCoercion.expectedTyOf()
	callTy := fcx.checkExprWithHint(call, retTy)
	// Tail calls don't coerce.
	fcx.demandSuptype(expr.Span, retTy, callTy)
	return ty.Types.Never
}

// checkReturnOrBodyTail checks a `return` value or the body's tail
// against the return coercion (rustc check_return_or_body_tail).
func (fcx *FnCtxt) checkReturnOrBodyTail(retExpr *hir.Expr, explicitReturn bool) {
	if fcx.retCoercion == nil {
		base.Bugf("typeck: check_return_expr called outside fn body at %v", retExpr.Span)
	}
	retTy := fcx.retCoercion.expectedTyOf()
	retExprTy := fcx.checkExprWithExpectation(retExpr, expectHasTypeRC(retTy, fcx.retCoercion.rc))
	span := retExpr.Span
	if !explicitReturn {
		if b, ok := retExpr.Kind.(*hir.ExprBlock); ok && b.Block.Expr != nil {
			span = b.Block.Expr.Span
		}
	}
	fcx.retCoercion.coerce(fcx, fcx.cause(span, infer.CauseReturnValue), retExpr, retExprTy)
	if sig, ok := fcx.results.LiberatedFnSigs().Get(fcx.tcx.LocalDefIdToHirId(fcx.bodyDefId)); ok && sig.Output().HasOpaque() {
		// rustc selects here to point errors at the return expression;
		// the selection itself is observable through inference order.
		fcx.selectObligationsWherePossible()
	}
}

func (fcx *FnCtxt) checkExprIf(exprId hir.HirId, cond, then, els *hir.Expr, sp base.Span, origExpected Expectation) *ty.Ty {
	fcx.checkExprHasType(cond, ty.Types.Bool)
	condDiverges := fcx.diverges
	fcx.diverges = Diverges{}

	expected := origExpected.tryStructurallyResolveAndAdjustForBranches(fcx)
	thenTy := fcx.checkExprWithExpectation(then, expected)
	thenDiverges := fcx.diverges
	fcx.diverges = Diverges{}

	// Only a hard expectation is used as the initial LUB target.
	coerceToTy := expected.coercionTargetType(fcx, sp)
	coerce := newCoerceManyWithCapacity(coerceToTy, 2).withRC(expected.coercionRegionClass())
	coerce.coerce(fcx, fcx.misc(sp), then, thenTy)

	if els != nil {
		elseTy := fcx.checkExprWithExpectation(els, expected)
		elseDiverges := fcx.diverges
		coerce.coerce(fcx, fcx.cause(els.Span, infer.CauseIfExpression), els, elseTy)
		// We diverge only if both branches do (or the condition does).
		fcx.diverges = condDiverges.or(thenDiverges.and(elseDiverges))
	} else {
		fcx.ifFallbackCoercion(sp, cond, then, coerce)
		// If the condition is false we can't diverge.
		fcx.diverges = condDiverges
	}
	return coerce.complete(fcx)
}

func (fcx *FnCtxt) checkExprAssign(expr *hir.Expr, expected Expectation, lhs, rhs *hir.Expr, span base.Span) *ty.Ty {
	if et := expected.onlyHasType(fcx); et == ty.Types.Bool {
		base.Bugf("typeck: assignment used as a condition at %v", expr.Span)
	}
	lhsTy := fcx.checkExprWithNeeds(lhs, NeedsMutPlace)
	rhsTy := fcx.checkExprWithHint(rhs, lhsTy)
	fcx.demandCoerce(rhs, rhsTy, lhsTy, lhs, false)
	fcx.checkLhsAssignable(lhs, span)
	fcx.requireTypeIsSized(lhsTy, lhs.Span, infer.CauseMisc)
	return ty.Types.Unit
}

// checkLhsAssignable checks that lhs is a place expression; only invalid
// programs fail it.
func (fcx *FnCtxt) checkLhsAssignable(lhs *hir.Expr, span base.Span) {
	if !lhs.IsSyntacticPlaceExpr() {
		base.Bugf("typeck: invalid left-hand side of assignment at %v", span)
	}
}

// checkExprLet type-checks a `let` expression (in `if let`/let chains).
func (fcx *FnCtxt) checkExprLet(l *hir.LetExpr, id hir.HirId) *ty.Ty {
	fcx.gatherFromLetExpr(l, id)
	fcx.checkDecl(declFromLetExpr(l, id))
	return ty.Types.Bool
}

func (fcx *FnCtxt) checkExprLoop(body *hir.Block, source hir.LoopSource, expected Expectation, expr *hir.Expr) *ty.Ty {
	var coerce *CoerceMany
	if source == hir.LoopLoop {
		// Only `loop {}` can break with a value.
		coerce = newCoerceMany(expected.coercionTargetType(fcx, body.Span)).withRC(expected.coercionRegionClass())
	}
	ctxt, _ := fcx.withBreakableCtxt(expr.HirId, &breakableCtxt{coerce: coerce}, func() *ty.Ty {
		fcx.checkBlockNoValue(body)
		return nil
	})
	if ctxt.mayBreak {
		fcx.diverges = Diverges{}
	} else {
		fcx.diverges = fcx.diverges.or(divergesAlways(expr.Span))
	}
	if ctxt.coerce == nil {
		if !ctxt.mayBreak {
			base.Bugf("typeck: no coercion, but loop may not break at %v", body.Span)
		}
		return ty.Types.Unit
	}
	return ctxt.coerce.complete(fcx)
}

func (fcx *FnCtxt) checkExprMethodCall(expr *hir.Expr, segment *hir.PathSegment, rcvr *hir.Expr, args []*hir.Expr, expected Expectation) *ty.Ty {
	rcvrT := fcx.checkExpr(rcvr)
	rcvrT = fcx.deeplyResolveIgnoringRegionsWithObligations(rcvrT)
	method := fcx.lookupMethod(rcvrT, segment, segment.Ident.Span, expr, rcvr, args)
	fcx.writeMethodCallAndEnforceEffects(expr.HirId, expr.Span, method)
	// self is already handled as the receiver; it is never splatted here.
	inputs := method.Sig.Inputs()[1:]
	fcx.checkArgumentTypes(segment.Ident.Span, expr, inputs, method.Sig.Output(), expected, args,
		method.Sig.CVariadic(), tupleArgsWithFnSig(method.Sig, true), splatFnDef(method.DefId), method.Args, true)
	return method.Sig.Output()
}

func (fcx *FnCtxt) checkExprCast(e *hir.Expr, t *hir.Ty, expr *hir.Expr) *ty.Ty {
	tCast := fcx.lowerTySavingUserProvidedTy(t)
	tCast = fcx.deeplyResolveIgnoringRegions(tCast)
	tExpr := fcx.checkExprWithExpectation(e, expectCastableToType(tCast))
	tExpr = fcx.deeplyResolveIgnoringRegions(tExpr)
	// Defer the check until type checking is done.
	fcx.deferredCastChecks = append(fcx.deferredCastChecks, fcx.newCastCheck(e, tExpr, tCast, t.Span, expr.Span))
	return tCast
}

func (fcx *FnCtxt) checkExprArray(args []*hir.Expr, expected Expectation, expr *hir.Expr) *ty.Ty {
	var elemTy *ty.Ty
	if len(args) > 0 {
		var coerceTo *ty.Ty
		if uty := expected.toOption(fcx); uty != nil {
			if t, ok := fcx.deeplyResolveIgnoringRegionsWithObligations(uty).BuiltinIndex(); ok {
				// Don't use the original type variable as the target: it
				// may resolve during the first coercion.
				if !fcx.deeplyResolveIgnoringRegionsWithObligations(t).IsTyVar() {
					coerceTo = t
				}
			}
		}
		if coerceTo == nil {
			coerceTo = fcx.infcx.NextTyVar(expr.Span)
		}
		rc := fcx.regionVarClass(expected.coercionRegionClass())
		coerce := newCoerceManyWithCapacity(coerceTo, len(args)).withRC(rc)
		for _, e := range args {
			eTy := fcx.checkExprWithExpectation(e, expectHasTypeRC(coerceTo, rc))
			coerce.coerce(fcx, fcx.misc(e.Span), e, eTy)
		}
		elemTy = coerce.complete(fcx)
	} else {
		elemTy = fcx.infcx.NextTyVar(expr.Span)
	}
	return ty.NewArrayUsize(elemTy, uint64(len(args)))
}

// checkExprConstBlock type-checks an inline const in a new FnCtxt.
func (fcx *FnCtxt) checkExprConstBlock(block *hir.ConstBlock, expected Expectation) *ty.Ty {
	body := fcx.tcx.HirBody(block.Body)
	inner := newFnCtxt(fcx.rootCtxt, fcx.paramEnv, block.DefId)
	t := inner.checkExprWithExpectation(body.Value, expected)
	inner.requireTypeIsSized(t, body.Value.Span, infer.CauseMisc)
	inner.writeTy(block.HirId, t)
	return t
}

func (fcx *FnCtxt) checkExprRepeat(elem *hir.Expr, count *hir.ConstArg, expected Expectation, expr *hir.Expr) *ty.Ty {
	cnt := fcx.tryStructurallyResolveConst(count.Span, normalizeIn(fcx, count.Span, fcx.lowerConstArg(count, ty.Types.Usize)))

	var uty *ty.Ty
	if expected.Kind == ExpectHasType {
		if t, ok := expected.Ty.BuiltinIndex(); ok {
			uty = t
		}
	}
	oldDiverges := fcx.diverges
	var elemTy, t *ty.Ty
	if uty != nil {
		fcx.checkExprCoercibleToType(elem, uty, nil)
		elemTy, t = uty, uty
	} else {
		t = fcx.infcx.NextTyVar(elem.Span)
		elemTy = fcx.checkExprHasType(elem, t)
	}

	// MIR building lowers `[CONST; 0]` to `[]`, so divergence of the
	// element must be ignored then.
	countIsZero := false
	switch cnt.Kind() {
	case ty.ConstValue:
		n, ok := cnt.TryToTargetUsize()
		countIsZero = ok && n == 0
	case ty.ConstInfer:
		countIsZero = true
	}
	if countIsZero && elem.IsConstantForZeroRepeat() {
		fcx.diverges = oldDiverges
	}

	// `Copy` of the element is checked after inference.
	fcx.deferredRepeatExprChecks = append(fcx.deferredRepeatExprChecks, deferredRepeat{elem: elem, elemTy: elemTy, count: cnt, repeat: expr})
	arr := ty.NewArray(t, cnt)
	fcx.registerWfObligation(ty.TypeArg(arr), expr.Span)
	return arr
}

func (fcx *FnCtxt) checkExprTuple(elems []*hir.Expr, expected Expectation, expr *hir.Expr) *ty.Ty {
	var expectations []*ty.Ty
	if et := expected.onlyHasType(fcx); et != nil {
		if t := fcx.deeplyResolveIgnoringRegionsWithObligations(et); t.Kind() == ty.Tuple {
			expectations = t.TupleFields().Slice()
		}
	}
	tys := make([]*ty.Ty, len(elems))
	for i, e := range elems {
		var t *ty.Ty
		if i < len(expectations) {
			t = expectations[i]
		} else {
			t = fcx.infcx.NextTyVar(e.Span)
		}
		rc := regionFresh
		if i < len(expectations) {
			rc = expected.coercionRegionClass()
		}
		fcx.checkExprCoercibleToTypeRC(e, t, rc)
		tys[i] = t
	}
	tup := ty.NewTup(tys...)
	fcx.requireTypeIsSized(tup, expr.Span, infer.CauseMisc)
	return tup
}

func (fcx *FnCtxt) checkExprStruct(expr *hir.Expr, expected Expectation, qpath hir.QPath, fields []*hir.ExprField, tail hir.StructTailExpr) *ty.Ty {
	variant, adtTy := fcx.checkStructPath(qpath, expr.HirId)
	fcx.checkExprStructFields(adtTy, expected, expr, qpath.Span(), variant, fields, tail)
	fcx.requireTypeIsSized(adtTy, expr.Span, infer.CauseMisc)
	return adtTy
}

func (fcx *FnCtxt) checkExprStructFields(adtTy *ty.Ty, expected Expectation, expr *hir.Expr, pathSpan base.Span, variant *ty.VariantDef, hirFields []*hir.ExprField, tail hir.StructTailExpr) {
	selfPath := fcx.structPathIsSelf(expr)
	adtTy = fcx.deeplyResolveIgnoringRegionsWithObligations(adtTy)
	if et := expected.onlyHasType(fcx); et != nil {
		hint, err := infer.FudgeInferenceIfOk(fcx.infcx, func() (*ty.Ty, error) {
			ocx := traits.NewObligationCtxt(fcx.infcx)
			if err := ocx.Sup(fcx.misc(pathSpan), fcx.paramEnv, et, adtTy); err != nil {
				return nil, err
			}
			if errs := ocx.TryEvaluateObligations(); len(errs) > 0 {
				return nil, errs[0]
			}
			return fcx.deeplyResolveIgnoringRegions(adtTy), nil
		})
		if err == nil {
			// Re-link the variables the fudging created.
			fcx.demandEqtype(pathSpan, hint, adtTy)
		}
	}
	if adtTy.Kind() != ty.Adt {
		base.Bugf("typeck: non-ADT passed to check_expr_struct_fields at %v", pathSpan)
	}
	adt, args := adtTy.AdtDef(), adtTy.Args()

	remaining := make([]bool, len(variant.Fields))
	for i := range remaining {
		remaining[i] = true
	}
	for _, field := range hirFields {
		name := field.Ident.Name
		idx := -1
		if name == "_" && len(variant.Fields) == 1 {
			idx = 0
		} else if i, ok := fcx.findFieldIndex(variant, variant.Def, field.Ident); ok {
			idx = i
		}
		if idx < 0 || !remaining[idx] {
			base.Bugf("typeck: no field or duplicate field `%s` in struct expression at %v", name, field.Span)
		}
		remaining[idx] = false
		fcx.writeFieldIndex(field.HirId, idx)
		fieldTy := fcx.fieldTy(field.Span, &variant.Fields[idx], args)
		fcx.registerWfObligation(ty.TypeArg(fieldTy), field.Expr.Span)
		fcx.checkExprCoercibleToTypeRC(field.Expr, fieldTy, fcx.fieldRegionClass(variant.Fields[idx].Did, selfPath))
	}

	switch tail.Kind {
	case hir.StructTailDefaultFields:
		for i, f := range variant.Fields {
			if remaining[i] && !f.Value.IsValid() {
				base.Bugf("typeck: missing field `%s` without default at %v", f.Name, tail.Span)
			}
		}
		fru := make([]*ty.Ty, len(variant.Fields))
		for i := range variant.Fields {
			fru[i] = fcx.normalizeTy(tail.Span, fcx.tcx.TypeOfInstantiated(variant.Fields[i].Did, args))
		}
		fcx.results.FruFieldTypes().Insert(expr.HirId, fru)
	case hir.StructTailBase:
		baseExpr := tail.Base
		var fru []*ty.Ty
		if fcx.tcx.FeatureEnabled(fcx.bodyDefId.Krate, "type_changing_struct_update") {
			if !adt.IsStruct() {
				base.Bugf("typeck: functional record update on non-struct at %v", baseExpr.Span)
			}
			freshArgs := fcx.infcx.FreshArgsForItem(baseExpr.Span, adt.Did)
			fru = make([]*ty.Ty, len(variant.Fields))
			for i := range variant.Fields {
				f := &variant.Fields[i]
				fruTy := fcx.normalizeTy(expr.Span, fcx.fieldTy(baseExpr.Span, f, freshArgs))
				if remaining[i] {
					target := fcx.fieldTy(baseExpr.Span, f, args)
					fcx.demandSuptype(baseExpr.Span, target, fruTy)
				}
				fru[i] = fcx.deeplyResolveIgnoringRegions(fruTy)
			}
			freshBase := ty.NewAdt(adt, freshArgs)
			fcx.checkExprHasType(baseExpr, fcx.deeplyResolveIgnoringRegions(freshBase))
		} else {
			fcx.checkExprHasType(baseExpr, adtTy)
			if !adt.IsStruct() {
				base.Bugf("typeck: functional record update on non-struct at %v", baseExpr.Span)
			}
			fru = make([]*ty.Ty, len(variant.Fields))
			for i := range variant.Fields {
				fru[i] = fcx.normalizeTy(expr.Span, fcx.tcx.TypeOfInstantiated(variant.Fields[i].Did, args))
			}
		}
		fcx.results.FruFieldTypes().Insert(expr.HirId, fru)
	case hir.StructTailNone:
		if !adt.IsUnion() && !variant.IsFieldListNonExhaustive() {
			for i, r := range remaining {
				if r {
					base.Bugf("typeck: missing field `%s` in initializer at %v", variant.Fields[i].Name, expr.Span)
				}
			}
		}
	}
}

func (fcx *FnCtxt) checkExprField(expr, baseExpr *hir.Expr, field base.Ident, expected Expectation) *ty.Ty {
	tcx := fcx.tcx
	baseTy := fcx.checkExpr(baseExpr)
	baseTy = fcx.structurallyResolveType(baseExpr.Span, baseTy)

	// Field expressions automatically deref.
	ad := fcx.autoderef(expr.Span, baseTy)
	for {
		derefTy, _, ok := ad.Next()
		if !ok {
			break
		}
		switch derefTy.Kind() {
		case ty.Adt:
			adt := derefTy.AdtDef()
			if adt.IsEnum() {
				continue
			}
			v := adt.NonEnumVariant()
			ident, defScope := fcx.adjustIdentAndGetScope(field, adt.Did)
			idx := -1
			for i := range v.Fields {
				if fcx.defIdentMatches(v.Fields[i].Did, v.Fields[i].Name, ident) {
					idx = i
					break
				}
			}
			if idx < 0 {
				continue
			}
			f := &v.Fields[idx]
			fcx.writeFieldIndex(expr.HirId, idx)
			adjustments := fcx.adjustSteps(ad)
			if f.Vis.IsAccessibleFrom(tcx, defScope) {
				fcx.applyAdjustments(baseExpr, adjustments)
				fcx.registerPredicates(ad.Obligations())
				return fcx.fieldTy(expr.Span, f, derefTy.Args())
			}
			// The field is private: keep dereferencing.
		case ty.Tuple:
			if index, err := strconv.Atoi(field.Name); err == nil && strconv.Itoa(index) == field.Name {
				if fs := derefTy.TupleFields(); index < fs.Len() {
					fcx.applyAdjustments(baseExpr, fcx.adjustSteps(ad))
					fcx.registerPredicates(ad.Obligations())
					fcx.writeFieldIndex(expr.HirId, index)
					return fs.At(index)
				}
			}
		}
	}
	base.Bugf("typeck: no field `%s` on type %v at %v", field.Name, baseTy, expr.Span)
	return nil
}

func (fcx *FnCtxt) checkExprIndex(baseExpr, idx, expr *hir.Expr) *ty.Ty {
	baseT := fcx.checkExpr(baseExpr)
	idxT := fcx.checkExpr(idx)
	baseT = fcx.structurallyResolveType(baseExpr.Span, baseT)
	indexTy, elemTy, ok := fcx.lookupIndexing(expr, baseExpr, baseT, idx, idxT)
	if !ok {
		base.Bugf("typeck: cannot index into a value of type %v at %v", baseT, expr.Span)
	}
	// Two-phase borrows are not needed: indexTy is never mutable.
	fcx.demandCoerce(idx, idxT, indexTy, nil, false)
	fcx.selectObligationsWherePossible()
	return elemTy
}

func (fcx *FnCtxt) checkExprYield(value, expr *hir.Expr) *ty.Ty {
	if fcx.coroutineTypes == nil {
		base.Bugf("typeck: yield outside of a coroutine at %v", expr.Span)
	}
	fcx.checkExprCoercibleToType(value, fcx.coroutineTypes.yieldTy, nil)
	return fcx.coroutineTypes.resumeTy
}

func (fcx *FnCtxt) checkExprAsmOperand(expr *hir.Expr, isInput bool) {
	needs := NeedsNone
	if !isInput {
		needs = NeedsMutPlace
	}
	t := fcx.checkExprWithNeeds(expr, needs)
	fcx.requireTypeIsSized(t, expr.Span, infer.CauseMisc)
	if isInput {
		// Inputs must be resolved now: fn items and references coerce to
		// pointers.
		t = fcx.structurallyResolveType(expr.Span, t)
		switch t.Kind() {
		case ty.FnDef:
			fcx.demandCoerce(expr, t, ty.NewFnPtr(fnSigOfFnDef(fcx.tcx, t)), nil, false)
		case ty.Ref:
			fcx.demandCoerce(expr, t, ty.NewPtr(t.Elem(), t.Mutbl()), nil, false)
		}
	}
}

func (fcx *FnCtxt) checkExprAsm(asm *hir.InlineAsm, span base.Span) *ty.Ty {
	diverge := false
	switch asm.AsmMacro {
	case hir.AsmMacroNakedAsm:
		diverge = true
	case hir.AsmMacroAsm:
		diverge = asm.Options&hir.AsmNoreturn != 0
	}
	for _, op := range asm.Operands {
		switch o := op.Op.(type) {
		case *hir.AsmIn:
			fcx.checkExprAsmOperand(o.Expr, true)
		case *hir.AsmOut:
			if o.Expr != nil {
				fcx.checkExprAsmOperand(o.Expr, false)
			}
		case *hir.AsmInOut:
			fcx.checkExprAsmOperand(o.Expr, false)
		case *hir.AsmSplitInOut:
			fcx.checkExprAsmOperand(o.InExpr, true)
			if o.OutExpr != nil {
				fcx.checkExprAsmOperand(o.OutExpr, false)
			}
		case *hir.AsmConst:
			// asm const operands coerce fn items and closures to fn
			// pointers (RFC 3848).
			body := fcx.tcx.HirBody(o.AnonConst.Body)
			inner := newFnCtxt(fcx.rootCtxt, fcx.paramEnv, o.AnonConst.DefId)
			t := inner.checkExpr(body.Value)
			target := t
			switch rt := fcx.structurallyResolveType(body.Value.Span, t); rt.Kind() {
			case ty.FnDef:
				target = ty.NewFnPtr(fnSigOfFnDef(fcx.tcx, rt))
			case ty.Closure:
				target = ty.NewFnPtr(signatureUnclosure(rt.ClosureArgs().Sig(), ty.Safe))
			}
			fcx.demandCoerce(body.Value, t, target, nil, false)
			inner.requireTypeIsSized(target, body.Value.Span, infer.CauseMisc)
			inner.writeTy(o.AnonConst.HirId, target)
		case *hir.AsmSymFn:
			fcx.checkExpr(o.Expr)
		case *hir.AsmSymStatic:
		case *hir.AsmLabel:
			prev := fcx.diverges
			t := fcx.checkExprBlock(o.Block, expectHasType(ty.Types.Unit))
			if !t.IsNever() {
				fcx.demandSuptype(o.Block.Span, ty.Types.Unit, t)
				diverge = false
			}
			fcx.diverges = prev
		}
	}
	if diverge {
		return ty.Types.Never
	}
	return ty.Types.Unit
}

func (fcx *FnCtxt) checkExprOffsetOf(container *hir.Ty, fields []base.Ident, expr *hir.Expr) *ty.Ty {
	tcx := fcx.tcx
	cur := fcx.lowerTy(container).Normalized
	var out []ty.OffsetOfField
	offsetOfSlice := tcx.FeatureEnabled(fcx.bodyDefId.Krate, "offset_of_slice")
	requireSized := func(t *ty.Ty) {
		if offsetOfSlice {
			fcx.requireTypeHasStaticAlignment(t, expr.Span)
		} else {
			fcx.requireTypeIsSized(t, expr.Span, infer.CauseWellFormed)
		}
	}
	for i := 0; i < len(fields); i++ {
		field := fields[i]
		c := fcx.structurallyResolveType(expr.Span, cur)
		switch c.Kind() {
		case ty.Adt:
			adt := c.AdtDef()
			if adt.IsEnum() {
				vi := -1
				vident := fcx.adjustIdent(field, adt.Did)
				for j := range adt.Variants {
					if fcx.defIdentMatches(adt.Variants[j].Def, adt.Variants[j].Name, vident) {
						vi = j
						break
					}
				}
				if vi < 0 || i+1 >= len(fields) {
					base.Bugf("typeck: bad enum variant in offset_of at %v", expr.Span)
				}
				i++
				sub := fields[i]
				v := &adt.Variants[vi]
				fi, ok := fcx.findFieldIndex(v, v.Def, sub)
				if !ok {
					base.Bugf("typeck: no field `%s` on variant in offset_of at %v", sub.Name, expr.Span)
				}
				fieldTy := fcx.fieldTy(expr.Span, &v.Fields[fi], c.Args())
				fcx.requireTypeIsSized(fieldTy, expr.Span, infer.CauseFieldSized)
				out = append(out, ty.OffsetOfField{Container: cur, Variant: vi, Field: fi})
				cur = fieldTy
				continue
			}
			v := adt.NonEnumVariant()
			if fi, ok := fcx.findFieldIndex(v, adt.Did, field); ok {
				fieldTy := fcx.fieldTy(expr.Span, &v.Fields[fi], c.Args())
				requireSized(fieldTy)
				out = append(out, ty.OffsetOfField{Container: cur, Variant: 0, Field: fi})
				cur = fieldTy
				continue
			}
		case ty.Tuple:
			if index, err := strconv.Atoi(field.Name); err == nil && strconv.Itoa(index) == field.Name {
				if fs := c.TupleFields(); index < fs.Len() {
					fieldTy := fs.At(index)
					requireSized(fieldTy)
					out = append(out, ty.OffsetOfField{Container: cur, Variant: 0, Field: index})
					cur = fieldTy
					continue
				}
			}
		}
		base.Bugf("typeck: no field `%s` on type %v in offset_of at %v", field.Name, c, expr.Span)
	}
	fcx.results.OffsetOfData().Insert(expr.HirId, out)
	return ty.Types.Usize
}
