package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Function bodies: a port of rustc_hir_typeck/src/check.rs and
// gather_locals.rs.

// checkFn checks the body of a fn or closure with signature fnSig
// (already liberated and normalized) and returns the coroutine types
// (rustc check_fn). The panic_handler/start signature checks of rustc
// only report errors and are not ported.
func checkFn(fcx *FnCtxt, fnSig *ty.FnSig, ct *coroutineTypes, decl *hir.FnDecl, fnDef base.DefId, body *hir.Body, paramsCanBeUnsized bool) *coroutineTypes {
	tcx := fcx.tcx
	fnId := tcx.LocalDefIdToHirId(fnDef)
	declaredRetTy := fnSig.Output()
	retTy := registerInferOk(fcx.rootCtxt, infer.ReplaceOpaqueTypesWithInferenceVars(fcx.infcx, declaredRetTy, fnDef, decl.Output.Span(), fcx.paramEnv))

	fcx.coroutineTypes = ct
	fcx.retCoercion = newCoerceMany(retTy)
	// The return type is one region (variable) for the whole body.
	retRC := regionFresh
	if !tcx.IsClosureLike(fnDef) {
		retRC = fcx.initSigRegionClasses(decl, body)
	} else if tcx.CoroutineKind(fnDef).IsFnLike() {
		// The body of an `async fn` returns the fn's declared output.
		retRC = asyncFnReturnRegionClass(tcx, fnDef)
	}
	fcx.retCoercion.withRC(fcx.regionVarClass(retRC))

	span := body.Value.Span
	for _, p := range body.Params {
		fcx.gatherFromParam(p)
	}

	inputs := fnSig.Inputs()
	if fnSig.CVariadic() {
		// C-variadic fns also have a `VaList` input that is not listed in
		// the signature (it is created inside the body).
		va := tcx.RequireLangItem(middle.LangItemVaList, body.Params[len(body.Params)-1].Span)
		inputs = append(append([]*ty.Ty(nil), inputs...), tcx.TypeOf(va))
	}
	isChild := tcx.TypeckRoot(fnDef) != fnDef
	for idx, p := range body.Params {
		if idx >= len(inputs) {
			break
		}
		paramTy := inputs[idx]
		if isChild {
			fcx.registerWfObligation(ty.TypeArg(paramTy), p.Span)
		}
		var tySpan base.Span
		if idx < len(decl.Inputs) {
			tySpan = decl.Inputs[idx].Span
		}
		fcx.checkPatTop(p.Pat, paramTy, tySpan, nil, nil)
		if p.Pat.IsNeverPattern() {
			fcx.functionDivergesBecauseOfEmptyArguments = divergesAlways(p.Pat.Span)
		}
		if !paramsCanBeUnsized || fnSig.Abi() == ty.AbiRustTail {
			fcx.requireTypeIsSized(paramTy, p.TySpan, infer.CauseSizedArgumentType)
		}
		fcx.writeTy(p.HirId, paramTy)
	}

	fcx.results.LiberatedFnSigs().Insert(fnId, fnSig)

	if isChild {
		sp := body.Value.Span
		if decl.Output.Ty != nil {
			sp = decl.Output.Ty.Span
		}
		fcx.requireTypeIsSized(declaredRetTy, sp, infer.CauseSizedReturnType)
	}

	fcx.isWholeBody = true
	fcx.checkReturnOrBodyTail(body.Value, false)

	// Finalize the return check by taking the LUB of the returned types.
	coercion := fcx.retCoercion
	fcx.retCoercion = nil
	actualReturnTy := coercion.complete(fcx)
	if declaredRetTy.Kind() == ty.Dynamic {
		// `-> dyn Foo` is not related to the return coercion.
		actualReturnTy = fcx.infcx.NextTyVar(span)
	}
	// rustc compares against retTy (with opaques replaced by variables),
	// not declaredRetTy.
	fcx.demandSuptype(span, retTy, actualReturnTy)
	return fcx.coroutineTypes
}

// ---- gather_locals.rs ----

// declaration abstracts a `let` statement and a `let` expression (rustc
// Declaration).
type declaration struct {
	hirId  hir.HirId
	pat    *hir.Pat
	ty     *hir.Ty
	span   base.Span
	init   *hir.Expr
	origin declOrigin
}

func declFromLocal(l *hir.LetStmt) declaration {
	return declaration{hirId: l.HirId, pat: l.Pat, ty: l.Ty, span: l.Span, init: l.Init, origin: declOrigin{els: l.Els}}
}

func declFromLetExpr(l *hir.LetExpr, id hir.HirId) declaration {
	return declaration{hirId: id, pat: l.Pat, ty: l.Ty, span: l.Span, init: l.Init, origin: declOrigin{letExpr: true}}
}

// gatherLocals assigns types to the locals of a statement, parameter or
// arm (rustc GatherLocalsVisitor). It walks only patterns: nested
// expressions are gathered when they are checked.
type gatherLocals struct {
	fcx *FnCtxt
	// paramTySpan/paramId are set while inside an fn parameter's pattern.
	inParam     bool
	paramTySpan base.Span
}

func (fcx *FnCtxt) gatherFromLocal(l *hir.LetStmt) {
	g := gatherLocals{fcx: fcx}
	g.declare(declFromLocal(l))
	g.visitPat(l.Pat)
}

func (fcx *FnCtxt) gatherFromLetExpr(l *hir.LetExpr, id hir.HirId) {
	g := gatherLocals{fcx: fcx}
	g.declare(declFromLetExpr(l, id))
	g.visitPat(l.Pat)
}

func (fcx *FnCtxt) gatherFromParam(p *hir.Param) {
	g := gatherLocals{fcx: fcx, inParam: true, paramTySpan: p.TySpan}
	g.visitPat(p.Pat)
}

// gatherFromArm declares the bindings of a match arm's pattern.
func (fcx *FnCtxt) gatherFromArm(arm *hir.Arm) {
	g := gatherLocals{fcx: fcx}
	g.visitPat(arm.Pat)
}

func (g *gatherLocals) assign(span base.Span, id hir.HirId, t *ty.Ty) *ty.Ty {
	if prev := g.fcx.optLocalTy(id); prev != nil {
		base.Bugf("typeck: local %v declared twice", id)
	}
	if t == nil {
		t = g.fcx.infcx.NextTyVar(span)
	}
	g.fcx.setLocalTy(id, t)
	return t
}

func (g *gatherLocals) declare(d declaration) {
	var t *ty.Ty
	if d.ty != nil {
		t = g.fcx.lowerTy(d.ty).Normalized
	}
	g.assign(d.span, d.hirId, t)
}

func (g *gatherLocals) visitPat(p *hir.Pat) {
	if b, ok := p.Kind.(*hir.PatBinding); ok {
		varTy := g.assign(p.Span, p.HirId, nil)
		if g.inParam {
			if !g.fcx.tcx.FeatureEnabled(g.fcx.bodyDefId.Krate, "unsized_fn_params") {
				g.fcx.requireTypeIsSized(varTy, g.paramTySpan, infer.CauseSizedArgumentType)
			}
		} else {
			g.fcx.requireTypeIsSized(varTy, p.Span, infer.CauseVariableType)
		}
		_ = b
	}
	wasInParam := g.inParam
	g.inParam = false
	if gp, ok := p.Kind.(*hir.PatGuard); ok {
		// The guard is visited when it is checked.
		g.visitPat(gp.Sub)
	} else {
		walkSubpats(p, g.visitPat)
	}
	g.inParam = wasInParam
}

// walkSubpats calls f on each direct subpattern of p in order.
func walkSubpats(p *hir.Pat, f func(*hir.Pat)) {
	first := true
	p.Walk(func(q *hir.Pat) bool {
		if first {
			first = false
			return true
		}
		f(q)
		return false
	})
}
