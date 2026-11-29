package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Argument, statement and block checking: a port of
// rustc_hir_typeck/src/fn_ctxt/checks.rs (minus argument error reporting,
// arg_matrix.rs and suggestions).

// checkCasts checks the deferred casts.
func (fcx *FnCtxt) checkCasts() {
	casts := fcx.deferredCastChecks
	fcx.deferredCastChecks = nil
	for _, c := range casts {
		c.check(fcx)
	}
}

// checkAsms is rustc's operand-type validation of inline asm (InlineAsmCtxt);
// it only reports errors and has nothing to compute.
func (fcx *FnCtxt) checkAsms() { fcx.deferredAsmChecks = nil }

// checkRepeatExprs requires `Copy` of repeat elements whose count may be
// greater than one.
func (fcx *FnCtxt) checkRepeatExprs() {
	checks := fcx.deferredRepeatExprChecks
	fcx.deferredRepeatExprChecks = nil
	type pending struct {
		elem   *hir.Expr
		elemTy *ty.Ty
		count  *ty.Const
	}
	// Resolve every count first, so that proving `Copy` does not affect
	// which counts are known.
	var todo []pending
	for _, c := range checks {
		// Constants as repeat elements are inserted repeatedly instead of
		// copied.
		switch k := c.elem.Kind.(type) {
		case *hir.ConstBlock:
			continue
		case *hir.ExprPath:
			r := fcx.results.QPathRes(k.QPath, c.elem.HirId)
			if r.IsDef(base.DefConst) || r.IsDef(base.DefAssocConst) {
				continue
			}
		}
		count := fcx.structurallyResolveConst(c.elem.Span, normalizeIn(fcx, c.elem.Span, c.count))
		if count.Kind() == ty.ConstError {
			continue
		}
		todo = append(todo, pending{c.elem, c.elemTy, count})
	}
	for _, p := range todo {
		switch p.count.Kind() {
		case ty.ConstValue:
			if n, ok := p.count.TryToTargetUsize(); ok && n <= 1 {
				// 0 or 1 elements are never copied.
				continue
			}
		case ty.ConstParam, ty.ConstUnevaluated:
		default:
			base.Bugf("typeck: unexpected repeat count %v", p.count)
		}
		fcx.requireTypeMeets(p.elemTy, p.elem.Span, infer.CauseRepeatElementCopy, fcx.tcx.RequireLangItem(middle.LangItemCopy, p.elem.Span))
	}
}

// splatLoweringInfo identifies the callee of a call for splatted
// arguments (rustc SplatLoweringInfo).
type splatLoweringInfo struct {
	isFnPtr bool
	def     base.DefId
	fnTy    *ty.Ty
}

func splatFnDef(def base.DefId) splatLoweringInfo { return splatLoweringInfo{def: def} }

func splatFnPtr(t *ty.Ty) splatLoweringInfo { return splatLoweringInfo{isFnPtr: true, fnTy: t} }

// checkArgumentTypes checks the arguments of a call, method call or
// overloaded call against the formal input types (rustc
// check_argument_types): expected inputs are derived from the expected
// output first, then non-closure arguments are checked, obligations are
// selected, and closure arguments are checked last.
func (fcx *FnCtxt) checkArgumentTypes(callSpan base.Span, callExpr *hir.Expr, formalInputTys []*ty.Ty, formalOutput *ty.Ty,
	expectation Expectation, args []*hir.Expr, cVariadic bool, tupleArgs TupleArgumentsFlag, fnId splatLoweringInfo,
	calleeArgs ty.GenericArgs, hasCalleeArgs bool) {
	tcx := fcx.tcx
	unsizedFnParams := tcx.FeatureEnabled(fcx.bodyDefId.Krate, "unsized_fn_params")
	for i := 0; i < len(formalInputTys) && i < len(args); i++ {
		fcx.registerWfObligation(ty.TypeArg(formalInputTys[i]), args[i].Span)
		if unsizedFnParams && !args[i].IsSyntacticPlaceExpr() {
			fcx.requireTypeIsSized(formalInputTys[i], args[i].Span, infer.CauseMisc)
		}
	}

	// Unify the formal output with the expectation, speculatively, to
	// guide the coercions of the arguments.
	var expectedInputTys []*ty.Ty
	// Expected inputs can only differ from the formal ones in the
	// inference variables of the formal inputs: without any, the fudge
	// below would return the formal inputs (or fail and fall back to them).
	if expectedOutput := expectation.onlyHasType(fcx); expectedOutput != nil {
		fo := fcx.deeplyResolveIgnoringRegionsWithObligations(formalOutput)
		expectedInputTys = fcx.expectedInputsForExpectedOutput(callSpan, formalInputTys, fo, expectedOutput)
	}

	formal := append([]*ty.Ty(nil), formalInputTys...)
	if tupleArgs.isTupled() {
		formal, expectedInputTys = fcx.checkTupledArguments(callSpan, callExpr, formal, args, expectedInputTys, tupleArgs, fnId, calleeArgs, hasCalleeArgs)
	}
	expected := expectedInputTys
	if expected == nil {
		expected = formal
	}
	minimumInputCount := len(expected)
	if cVariadic {
		if len(args) < minimumInputCount {
			base.Bugf("typeck: too few arguments to variadic call at %v", callSpan)
		}
	} else if len(args) != minimumInputCount {
		base.Bugf("typeck: wrong number of arguments at %v: expected %d, found %d", callSpan, minimumInputCount, len(args))
	}

	// `'static` parameters of the callee keep the region of a `'static`
	// argument (see regionClass).
	var argRCs []regionClass
	if !fnId.isFnPtr && !tupleArgs.isTupled() && fnId.def.IsValid() {
		if rcs := fcx.calleeParamRegionClasses(fnId.def); rcs != nil {
			if off := len(rcs) - len(formal); off == 0 || off == 1 {
				argRCs = rcs[off:]
			}
		}
	}
	demandCompatible := func(idx int) {
		formalTy := formal[idx]
		expectedTy := expected[idx]
		arg := args[idx]
		// 1. Check the argument with the expected type as a hint.
		exp := rvalueHint(fcx, expectedTy)
		// The expected input is also the coercion target: one region.
		var argRC regionClass
		if idx < len(argRCs) {
			argRC = argRCs[idx]
		}
		argRC = fcx.regionVarClass(argRC)
		exp.rc = argRC
		checkedTy := fcx.checkExprWithExpectation(arg, exp)
		// 2. Coerce to the most detailed type available.
		coercedTy := exp.onlyHasType(fcx)
		if coercedTy == nil {
			coercedTy = formalTy
		}
		coercedTy = fcx.deeplyResolveIgnoringRegionsWithObligations(coercedTy)
		prevRC := fcx.coerceTargetRC
		fcx.coerceTargetRC = argRC
		_, err := fcx.coerce(arg, checkedTy, coercedTy, true, fcx.cause(arg.Span, infer.CauseExprAssignable))
		fcx.coerceTargetRC = prevRC
		if err != nil {
			base.Bugf("typeck: mismatched argument type at %v: expected %v, found %v: %v", arg.Span,
				fcx.resolveVarsIfPossible(coercedTy), fcx.resolveVarsIfPossible(checkedTy), err)
		}
		// 3. The formal type must equal the coerced one.
		obls, err := fcx.at(fcx.misc(arg.Span)).Eq(infer.DefineOpaqueTypes(true), formalTy, coercedTy)
		if err != nil {
			base.Bugf("typeck: mismatched argument type at %v: %v", arg.Span, err)
		}
		fcx.registerPredicates(obls)
	}

	// Check non-closure arguments first, then closures, so that closures
	// see as much type information as possible.
	for _, checkClosures := range [2]bool{false, true} {
		if checkClosures {
			fcx.selectObligationsWherePossible()
		}
		for idx, arg := range args {
			if idx >= minimumInputCount {
				continue
			}
			isClosure := false
			if c, ok := arg.Kind.(*hir.Closure); ok {
				// Async blocks are not treated as closures here.
				ck := tcx.CoroutineKind(c.DefId)
				isClosure = !(ck.Tag == ty.DesugaredCoroutine && ck.Desugaring == ty.DesugarAsync)
			}
			if isClosure != checkClosures {
				continue
			}
			demandCompatible(idx)
		}
	}

	for _, arg := range args[min(minimumInputCount, len(args)):] {
		argTy := fcx.checkExpr(arg)
		if cVariadic {
			// Promotion-requiring types are errors in rustc; only valid
			// types reach here.
			fcx.structurallyResolveType(arg.Span, argTy)
		}
	}
}

// expectedInputsForExpectedOutput derives the expected input types of a
// call from the expected output: the formal output is unified with it
// speculatively and only the structural changes of the formal inputs are
// kept (rustc expected_inputs_for_expected_output). nil if that fails. The
// expected inputs can only differ from the formal ones in the formal
// inputs' inference variables: without any, the formal inputs are the
// result either way and the fudge is skipped.
func (fcx *FnCtxt) expectedInputsForExpectedOutput(callSpan base.Span, formalInputTys []*ty.Ty, formalOutput, expectedOutput *ty.Ty) []*ty.Ty {
	if !anyHasInfer(fcx, formalInputTys) {
		return nil
	}
	tys, err := fudgeTys(fcx.infcx, func() ([]*ty.Ty, error) {
		ocx := traits.NewObligationCtxt(fcx.infcx)
		origin := fcx.misc(callSpan)
		if err := ocx.Sup(origin, fcx.paramEnv, expectedOutput, formalOutput); err != nil {
			return nil, err
		}
		for _, t := range formalInputTys {
			ocx.RegisterObligation(infer.NewObligation(fcx.misc(callSpan), fcx.paramEnv, ty.NewWellFormed(ty.TypeTerm(t))))
		}
		if errs := ocx.TryEvaluateObligations(); len(errs) > 0 {
			return nil, errs[0]
		}
		out := make([]*ty.Ty, len(formalInputTys))
		for i, t := range formalInputTys {
			out[i] = fcx.deeplyResolveIgnoringRegions(t)
		}
		return out, nil
	})
	if err != nil {
		return nil
	}
	// tys aliases an interned list: build a new slice.
	out := make([]*ty.Ty, len(tys))
	for i, t := range tys {
		out[i] = onlyKeepStructuralChanges(formalInputTys[i], t)
	}
	return out
}

// anyHasInfer reports whether one of tys still contains inference
// variables after resolving the known ones.
func anyHasInfer(fcx *FnCtxt, tys []*ty.Ty) bool {
	for _, t := range tys {
		if t.HasInfer() && fcx.deeplyResolveIgnoringRegions(t).HasInfer() {
			return true
		}
	}
	return false
}

// fudgeTys runs f in a snapshot and replaces the inference variables it
// created by fresh ones (rustc fudge_inference_if_ok for a Vec<Ty>). The
// result is the storage of an interned list: callers must not modify it.
func fudgeTys(infcx *infer.InferCtxt, f func() ([]*ty.Ty, error)) ([]*ty.Ty, error) {
	tup, err := infer.FudgeInferenceIfOk(infcx, func() (*ty.Ty, error) {
		tys, err := f()
		if err != nil {
			return nil, err
		}
		return ty.NewTup(tys...), nil
	})
	if err != nil {
		return nil, err
	}
	return tup.TupleFields().Slice(), nil
}

// checkTupledArguments untuples the formal (and expected) input at the
// tupled argument index for "rust-call" calls and `#[rustc_splat]`
// (rustc check_tupled_arguments).
func (fcx *FnCtxt) checkTupledArguments(callSpan base.Span, callExpr *hir.Expr, formal []*ty.Ty, args []*hir.Expr, expected []*ty.Ty,
	tupleArgs TupleArgumentsFlag, fnId splatLoweringInfo, calleeArgs ty.GenericArgs, hasCalleeArgs bool) ([]*ty.Ty, []*ty.Ty) {
	var first int
	switch tupleArgs.Kind {
	case TupleAllCallArgs:
		first = 0
	case TupleSplattedArg:
		first = tupleArgs.Index
	default:
		// A splatted self argument is not tupled here.
		return formal, expected
	}
	tupledCount := 1 + len(args) - len(formal)
	if first >= len(formal) || tupledCount < 0 {
		base.Bugf("typeck: splatted argument index out of bounds at %v", callSpan)
	}
	formalTupled := formal[first]
	var tupleType *ty.Ty
	if tupleArgs.isSplatted() {
		callee := fcx.deeplyResolveIgnoringRegionsWithObligations(formalTupled)
		if callee.IsTyVar() {
			vars := make([]*ty.Ty, tupledCount)
			for i := range vars {
				vars[i] = fcx.infcx.NextTyVar(callSpan)
			}
			newTup := ty.NewTup(vars...)
			ocx := traits.NewObligationCtxt(fcx.infcx)
			if err := ocx.Eq(fcx.misc(callSpan), fcx.paramEnv, callee, newTup); err != nil {
				base.Bugf("typeck: splatted argument type is not a tuple at %v", callSpan)
			}
			if errs := ocx.TryEvaluateObligations(); len(errs) > 0 {
				base.Bugf("typeck: cannot resolve splatted arguments at %v", callSpan)
			}
			tupleType = newTup
		} else {
			tupleType = callee
		}
	} else {
		tupleType = fcx.structurallyResolveType(callSpan, formalTupled)
	}
	if tupleType.Kind() != ty.Tuple {
		base.Bugf("typeck: tupled arguments of non-tuple type %v at %v", tupleType, callSpan)
	}
	detup := tupleType.TupleFields().Slice()
	if expected != nil && first < len(expected) && expected[first].Kind() == ty.Tuple {
		sub := expected[first].TupleFields().Slice()
		if len(sub) != tupledCount {
			sub = detup
		}
		expected = splice(expected, first, sub)
	} else {
		expected = nil
	}
	formal = splice(formal, first, detup)
	if tupleArgs.isSplatted() {
		if len(formal) != len(args) {
			base.Bugf("typeck: splatted call argument count mismatch at %v", callSpan)
		}
		fcx.writeSplattedCall(callExpr.HirId, fnId, calleeArgs, hasCalleeArgs, first, tupledCount)
	}
	return formal, expected
}

func splice(s []*ty.Ty, at int, repl []*ty.Ty) []*ty.Ty {
	out := make([]*ty.Ty, 0, len(s)-1+len(repl))
	out = append(out, s[:at]...)
	out = append(out, repl...)
	return append(out, s[at+1:]...)
}

// writeSplattedCall records a splatted call for MIR building.
func (fcx *FnCtxt) writeSplattedCall(id hir.HirId, fnId splatLoweringInfo, calleeArgs ty.GenericArgs, hasCalleeArgs bool, first, count int) {
	d := ty.SplattedDef{ArgIndex: uint16(first), ArgCount: uint16(count)}
	if fnId.isFnPtr {
		d.Kind, d.FnPtrType = ty.SplattedFnPtr, fnId.fnTy
	} else {
		d.Kind, d.DefId = ty.SplattedFnDef, fnId.def
	}
	fcx.writeSplattedResolution(id, d, calleeArgs, hasCalleeArgs)
}

// onlyKeepStructuralChanges keeps a fudged expected input type only where
// it changed the formal type structurally: a variable replaced by another
// (fresh) variable keeps the formal one (rustc
// only_keep_structural_changes).
func onlyKeepStructuralChanges(formal, expected *ty.Ty) *ty.Ty {
	r := &structuralChangesRelation{}
	t, err := r.Tys(formal, expected)
	if err != nil {
		return expected
	}
	return t
}

type structuralChangesRelation struct{}

func (r *structuralChangesRelation) Tys(formal, expected *ty.Ty) (*ty.Ty, error) {
	if formal == expected {
		return formal, nil
	}
	if formal.Kind() == ty.Infer && expected.Kind() == ty.Infer {
		fk, ek := formal.InferTy().Kind, expected.InferTy().Kind
		if fk == ek && (fk == ty.TyVar || fk == ty.IntVar || fk == ty.FloatVar) {
			return formal, nil
		}
	}
	if formal.Kind() == ty.Infer || expected.Kind() == ty.Infer {
		return expected, nil
	}
	if formal.Kind() == ty.Error || expected.Kind() == ty.Error {
		return ty.Types.Error, nil
	}
	return infer.StructurallyRelateTys(r, formal, expected)
}

func (r *structuralChangesRelation) Consts(formal, expected *ty.Const) (*ty.Const, error) {
	if formal == expected {
		return formal, nil
	}
	if formal.Kind() == ty.ConstInfer || expected.Kind() == ty.ConstInfer {
		return formal, nil
	}
	return infer.StructurallyRelateConsts(r, formal, expected)
}

func (r *structuralChangesRelation) RelateWithVariance(_ infer.Variance, a, b ty.GenericArg) (ty.GenericArg, error) {
	return infer.RelateArg(r, a, b)
}

func (r *structuralChangesRelation) RelateTyArgs(aTy, _ *ty.Ty, _ base.DefId, aArgs, bArgs ty.GenericArgs) (*ty.Ty, error) {
	args, err := infer.RelateArgs(r, aArgs, bArgs)
	if err != nil {
		return nil, err
	}
	if args == aArgs {
		return aTy, nil
	}
	return infer.RebuildWithArgs(aTy, args), nil
}

// checkExprLit type-checks a literal (rustc check_expr_lit).
func (fcx *FnCtxt) checkExprLit(lit *hir.Lit, expected Expectation) *ty.Ty {
	tcx := fcx.tcx
	switch lit.Kind {
	case hir.LitStr:
		return ty.NewImmRef(ty.Types.Str)
	case hir.LitByteStr:
		return ty.NewImmRef(ty.NewArrayUsize(ty.Types.U8, uint64(len(lit.Str))))
	case hir.LitByte:
		return ty.Types.U8
	case hir.LitChar:
		return ty.Types.Char
	case hir.LitInt:
		switch lit.IntType.Kind {
		case hir.LitIntSigned:
			return ty.NewInt(ty.IntTy(lit.IntType.Int))
		case hir.LitIntUnsigned:
			return ty.NewUint(ty.UintTy(lit.IntType.Uint))
		}
		if t := expected.toOption(fcx); t != nil {
			switch t.Kind() {
			case ty.Int, ty.Uint:
				return t
			case ty.Infer:
				// Reuse an expected IntVar (not for casts).
				if t.InferTy().Kind == ty.IntVar && expected.Kind == ExpectHasType {
					return t
				}
			case ty.Char:
				// Direct casts like `0x61 as char` to use u8.
				return ty.Types.U8
			case ty.RawPtr, ty.FnDef, ty.FnPtr:
				return ty.Types.Usize
			case ty.Pat:
				if t.Elem().IsIntegral() && fcx.patTyContainsLit(t, lit.Int) {
					return t
				}
			}
		}
		return fcx.infcx.NextIntVar()
	case hir.LitFloat:
		if lit.FloatType.Suffixed {
			return ty.NewFloat(ty.FloatTy(lit.FloatType.Ty))
		}
		if t := expected.toOption(fcx); t != nil {
			switch t.Kind() {
			case ty.Float:
				return t
			case ty.Infer:
				if t.InferTy().Kind == ty.FloatVar && expected.Kind == ExpectHasType {
					return t
				}
			}
		}
		return fcx.infcx.NextFloatVar(lit.Span)
	case hir.LitBool:
		return ty.Types.Bool
	case hir.LitCStr:
		return ty.NewImmRef(tcx.TypeOf(tcx.RequireLangItem(middle.LangItemCStr, lit.Span)))
	}
	base.Bugf("typeck: erroneous literal at %v", lit.Span)
	return nil
}

// patTyContainsLit reports whether the integer pattern type t's valid
// range (from its layout) contains v.
func (fcx *FnCtxt) patTyContainsLit(t *ty.Ty, v base.Uint128) bool {
	l, err := fcx.tcx.LayoutOf(fcx.infcx.TypingEnv(fcx.paramEnv), t)
	if err != nil {
		return false
	}
	if l.BackendRepr.Kind != layout.ReprScalar {
		base.Bugf("typeck: integer pattern type %v without scalar layout", t)
	}
	return l.BackendRepr.A.ValidRange.Contains(v)
}

// checkStructPath resolves the path of a struct expression or pattern to
// its variant and type (rustc check_struct_path).
func (fcx *FnCtxt) checkStructPath(qpath hir.QPath, id hir.HirId) (*ty.VariantDef, *ty.Ty) {
	pathSpan := qpath.Span()
	res, lt := fcx.finishResolvingStructPath(qpath, pathSpan, id)
	var variant *ty.VariantDef
	var did base.DefId
	var args ty.GenericArgs
	adtOf := func() *ty.AdtDef {
		if lt.Normalized.Kind() != ty.Adt {
			return nil
		}
		return lt.Normalized.AdtDef()
	}
	switch {
	case res.IsDef(base.DefVariant):
		adt := adtOf()
		if adt == nil {
			base.Bugf("typeck: unexpected type %v for variant path", lt.Normalized)
		}
		variant, did = adt.VariantWithId(res.DefId), adt.Did
	case res.IsDef(base.DefStruct), res.IsDef(base.DefUnion), res.IsDef(base.DefTyAlias), res.IsDef(base.DefAssocTy),
		res.Kind == hir.ResSelfTyParam, res.Kind == hir.ResSelfTyAlias:
		adt := adtOf()
		if adt == nil || adt.IsEnum() {
			base.Bugf("typeck: expected struct, variant or union type, found %v at %v", lt.Normalized, pathSpan)
		}
		variant, did = adt.NonEnumVariant(), adt.Did
	default:
		base.Bugf("typeck: unexpected definition %v in struct path at %v", res, pathSpan)
	}
	// user_args_for_adt
	if lt.Raw.Kind() == ty.Adt {
		args = lt.Raw.Args()
	} else {
		args = lt.Normalized.Args()
	}
	fcx.addRequiredObligationsForHir(pathSpan, did, args, id)
	return variant, lt.Normalized
}

// finishResolvingStructPath lowers the path of a struct expression or
// pattern; type-relative paths are recorded as type-dependent defs.
func (fcx *FnCtxt) finishResolvingStructPath(qpath hir.QPath, pathSpan base.Span, id hir.HirId) (hir.Res, LoweredTy) {
	switch q := qpath.(type) {
	case *hir.QPathResolved:
		var selfTy *ty.Ty
		if q.QSelf != nil {
			selfTy = collect.LowerTy(fcx, q.QSelf)
		}
		t := collect.LowerResolvedTyPath(fcx, selfTy, q.Path, id, true)
		return q.Path.Res, fcx.loweredTyFromRaw(pathSpan, t)
	case *hir.QPathTypeRelative:
		selfTy := collect.LowerTy(fcx, q.QSelf)
		t, _, def := collect.LowerTypeRelativeTyPath(fcx, selfTy, q.QSelf, q.Segment, id, pathSpan, true)
		kind := hirDefKind(fcx.tcx, def)
		fcx.writeResolution(id, kind, def)
		return hir.DefRes(kind, def), fcx.loweredTyFromRaw(pathSpan, t)
	}
	base.Bugf("typeck: unexpected QPath %T", qpath)
	return hir.Res{}, LoweredTy{}
}

func (fcx *FnCtxt) checkDeclInitializer(id hir.HirId, pat *hir.Pat, init *hir.Expr, annot *hir.Ty) *ty.Ty {
	localTy := fcx.localTy(init.Span, id)
	if m, ok := pat.ContainsExplicitRefBinding(); ok {
		// With a `ref` binding the RHS is not coerced: the referent's type
		// must equal the place's type.
		initTy := fcx.checkExprWithNeeds(init, needsMaybeMutPlace(m))
		fcx.demandEqtype(init.Span, localTy, initTy)
		return initTy
	}
	return fcx.checkExprCoercibleToTypeRC(init, localTy, annotationRegionClass(annot, true))
}

// checkDecl checks a `let` statement or expression (rustc check_decl).
func (fcx *FnCtxt) checkDecl(d declaration) *ty.Ty {
	declTy := fcx.localTy(d.span, d.hirId)
	if d.init != nil {
		fcx.checkDeclInitializer(d.hirId, d.pat, d.init, d.ty)
	}
	var originExpr *hir.Expr
	var tySpan base.Span
	switch {
	case d.ty != nil:
		tySpan = d.ty.Span
	case d.init != nil:
		originExpr, tySpan = d.init, d.init.Span
	}
	origin := d.origin
	fcx.checkPatTop(d.pat, declTy, tySpan, originExpr, &origin)
	if d.ty == nil && d.init == nil {
		simple := false
		switch k := d.pat.Kind.(type) {
		case *hir.PatBinding:
			simple = k.Sub == nil
		case *hir.PatWild:
			simple = true
		}
		if !simple {
			fcx.registerWfObligation(ty.TypeArg(declTy), d.pat.Span)
		}
	}
	if blk := d.origin.els; blk != nil {
		prev := fcx.diverges
		elseTy := fcx.checkExprBlock(blk, noExpectation)
		fcx.demandEqtype(blk.Span, ty.Types.Never, elseTy)
		fcx.diverges = prev
	}
	return declTy
}

func (fcx *FnCtxt) checkDeclLocal(l *hir.LetStmt) {
	fcx.gatherFromLocal(l)
	t := fcx.checkDecl(declFromLocal(l))
	fcx.writeTy(l.HirId, t)
	if l.Pat.IsNeverPattern() {
		fcx.diverges = divergesAlways(l.Pat.Span)
	}
}

func (fcx *FnCtxt) checkStmt(s *hir.Stmt) {
	if _, ok := s.Kind.(*hir.StmtItem); ok {
		return
	}
	// Hide the outer diverging flags.
	old := fcx.diverges
	fcx.diverges = Diverges{}
	switch k := s.Kind.(type) {
	case *hir.LetStmt:
		fcx.checkDeclLocal(k)
	case *hir.StmtExpr:
		fcx.checkExprHasType(k.Expr, ty.Types.Unit)
	case *hir.StmtSemi:
		t := fcx.checkExpr(k.Expr)
		if fcx.tcx.FeatureEnabled(fcx.bodyDefId.Krate, "unsized_fn_params") && !k.Expr.IsSyntacticPlaceExpr() {
			fcx.requireTypeIsSized(t, k.Expr.Span, infer.CauseMisc)
		}
	}
	fcx.diverges = fcx.diverges.or(old)
}

// checkBlockNoValue checks a block whose value must be `()` (or `!`).
func (fcx *FnCtxt) checkBlockNoValue(blk *hir.Block) {
	t := fcx.checkExprBlock(blk, expectHasType(ty.Types.Unit))
	if !t.IsNever() {
		fcx.demandSuptype(blk.Span, ty.Types.Unit, t)
	}
}

// checkExprBlock type-checks a block expression; a block may be the target
// of `break` (labeled blocks, try blocks), so its type is a CoerceMany of
// the breaks and the tail (rustc check_expr_block).
func (fcx *FnCtxt) checkExprBlock(blk *hir.Block, expected Expectation) *ty.Ty {
	coerceToTy := expected.coercionTargetType(fcx, blk.Span)
	prevDiverges := fcx.diverges
	ctxt, _ := fcx.withBreakableCtxt(blk.HirId, &breakableCtxt{coerce: newCoerceMany(coerceToTy).withRC(expected.coercionRegionClass())}, func() *ty.Ty {
		for _, s := range blk.Stmts {
			fcx.checkStmt(s)
		}
		var tailTy *ty.Ty
		if blk.Expr != nil {
			tailTy = fcx.checkExprWithExpectation(blk.Expr, expected)
		}
		ctxt := fcx.enclosingBreakables.findBreakable(blk.HirId)
		if blk.Expr != nil {
			ctxt.coerce.coerce(fcx, fcx.cause(blk.Expr.Span, infer.CauseBlockTailExpression), blk.Expr, tailTy)
		} else if !fcx.diverges.isAlways() {
			// No tail is a `()` tail unless the block diverges.
			ctxt.coerce.coerceForcedUnit(fcx, fcx.misc(blk.Span))
		}
		return nil
	})
	if ctxt.mayBreak {
		// The block's exit is reachable if it can be broken out of.
		fcx.diverges = prevDiverges
	}
	t := ctxt.coerce.complete(fcx)
	fcx.writeTy(blk.HirId, t)
	return t
}
