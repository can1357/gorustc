package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Closures: a port of rustc_hir_typeck/src/closure.rs. Binders vanish
// (no lifetimes), so liberating, anonymizing and instantiating bound
// variables are identities and has_non_region_bound_vars is always false.

// expectedSig is the signature the closure is expected to have from
// context (rustc ExpectedSig); hasCauseSpan says whether causeSpan is set.
type expectedSig struct {
	causeSpan    base.Span
	hasCauseSpan bool
	sig          *ty.FnSig
}

// closureSignatures are the signature users of the closure see and the
// one used inside the body (rustc ClosureSignatures).
type closureSignatures struct {
	boundSig     *ty.FnSig
	liberatedSig *ty.FnSig
}

// checkExprClosure type-checks a closure, coroutine or coroutine-closure
// expression (rustc check_expr_closure).
func (fcx *FnCtxt) checkExprClosure(closure *hir.Closure, exprSpan base.Span, expected Expectation) *ty.Ty {
	tcx := fcx.tcx
	body := tcx.HirBody(closure.Body)
	exprDef := closure.DefId

	var esig *expectedSig
	var expectedKind ty.ClosureKind
	hasKind := false
	if t := expected.toOption(fcx); t != nil {
		esig, expectedKind, hasKind = fcx.deduceClosureSignature(fcx.deeplyResolveIgnoringRegionsWithObligations(t), closure.Kind)
	}

	sigs := fcx.sigOfClosure(exprDef, closure.FnDecl, closure.Kind, esig)
	boundSig, liberatedSig := sigs.boundSig, sigs.liberatedSig

	parentArgs := tcx.IdentityArgs(tcx.TypeckRoot(exprDef))
	tupledUpvarsTy := fcx.infcx.NextTyVar(exprSpan)

	var closureTy *ty.Ty
	var ct *coroutineTypes
	switch closure.Kind.Tag {
	case hir.ClosurePlain:
		sig := ty.NewFnSig([]*ty.Ty{ty.NewTup(boundSig.Inputs()...)}, boundSig.Output(), boundSig.CVariadic(), boundSig.Safety(), boundSig.Abi())
		var kindTy *ty.Ty
		if hasKind {
			kindTy = ty.FromClosureKind(expectedKind)
		} else {
			kindTy = fcx.infcx.NextTyVar(exprSpan)
		}
		args := ty.NewClosureArgs(parentArgs, kindTy, ty.NewFnPtr(sig), tupledUpvarsTy)
		closureTy = ty.NewClosure(exprDef, args.Args)

	case hir.ClosureCoroutine:
		kind := closure.Kind.Coroutine
		var yieldTy *ty.Ty
		switch {
		case !kind.Desugared || kind.Desugaring == hir.DesugaringGen:
			yieldTy = fcx.infcx.NextTyVar(exprSpan)
			fcx.requireTypeIsSized(yieldTy, exprSpan, infer.CauseSizedYieldType)
		case kind.Desugaring == hir.DesugaringAsyncGen:
			// The old solver needs the yield type guided eagerly for
			// AsyncIterator projection.
			y := fcx.infcx.NextTyVar(exprSpan)
			fcx.requireTypeIsSized(y, exprSpan, infer.CauseSizedYieldType)
			option := ty.NewAdt(tcx.AdtDef(tcx.RequireLangItem(middle.LangItemOption, exprSpan)), ty.NewArgsFromTys(y))
			yieldTy = ty.NewAdt(tcx.AdtDef(tcx.RequireLangItem(middle.LangItemPoll, exprSpan)), ty.NewArgsFromTys(option))
		default:
			yieldTy = ty.Types.Unit
		}
		resumeTy := ty.Types.Unit
		if in := liberatedSig.Inputs(); len(in) > 0 {
			resumeTy = in[0]
		}
		kindTy := ty.Types.Unit
		if kind.Desugared && kind.Source == hir.CoroutineSourceClosure {
			kindTy = fcx.infcx.NextTyVar(exprSpan)
		}
		args := ty.NewCoroutineArgs(parentArgs, kindTy, resumeTy, yieldTy, liberatedSig.Output(), tupledUpvarsTy)
		closureTy = ty.NewCoroutine(exprDef, args.Args)
		ct = &coroutineTypes{resumeTy: resumeTy, yieldTy: yieldTy}

	case hir.ClosureCoroutineClosure:
		var boundReturnTy, boundYieldTy *ty.Ty
		switch closure.Kind.Desugaring {
		case hir.DesugaringGen:
			boundReturnTy, boundYieldTy = ty.Types.Unit, fcx.infcx.NextTyVar(exprSpan)
		case hir.DesugaringAsync:
			boundReturnTy, boundYieldTy = boundSig.Output(), ty.Types.Unit
		default:
			base.Bugf("typeck: `async gen` closures are not supported by rustc at %v", exprSpan)
		}
		resumeTy := fcx.infcx.NextTyVar(exprSpan)
		var closureKindTy, coroutineKindTy *ty.Ty
		if hasKind {
			closureKindTy = ty.FromClosureKind(expectedKind)
		} else {
			closureKindTy = fcx.infcx.NextTyVar(exprSpan)
		}
		capturesByRefTy := fcx.infcx.NextTyVar(exprSpan)
		partsSig := ty.NewFnSig(
			[]*ty.Ty{resumeTy, ty.NewTup(boundSig.Inputs()...)},
			ty.NewTup(boundYieldTy, boundReturnTy),
			boundSig.CVariadic(), boundSig.Safety(), boundSig.Abi())
		args := ty.NewCoroutineClosureArgs(parentArgs, closureKindTy, ty.NewFnPtr(partsSig), tupledUpvarsTy, capturesByRefTy)
		if hasKind {
			coroutineKindTy = ty.FromCoroutineClosureKind(expectedKind)
		} else {
			coroutineKindTy = fcx.infcx.NextTyVar(exprSpan)
		}
		coroutineUpvarsTy := fcx.infcx.NextTyVar(exprSpan)
		// The body of the coroutine-closure returns the coroutine; its
		// kind and upvars are constrained by upvar analysis.
		coroutineOutputTy := args.CoroutineClosureSig().ToCoroutine(parentArgs, coroutineKindTy, tcx.CoroutineForClosure(exprDef), coroutineUpvarsTy)
		liberatedSig = ty.NewFnSig(liberatedSig.Inputs(), coroutineOutputTy, liberatedSig.CVariadic(), liberatedSig.Safety(), liberatedSig.Abi())
		closureTy = ty.NewCoroutineClosure(exprDef, args.Args)
	}

	// The "rust-call" ABI of closures doesn't support unsized params.
	checkFn(newFnCtxt(fcx.rootCtxt, fcx.paramEnv, closure.DefId), liberatedSig, ct, closure.FnDecl, exprDef, body, false)
	return closureTy
}

// deduceClosureSignature extracts what the expected type says about the
// closure's signature and kind (rustc deduce_closure_signature).
func (fcx *FnCtxt) deduceClosureSignature(expectedTy *ty.Ty, kind hir.ClosureKind) (*expectedSig, ty.ClosureKind, bool) {
	tcx := fcx.tcx
	switch expectedTy.Kind() {
	case ty.Alias:
		if expectedTy.AliasKind() == ty.Opaque {
			bounds := tcx.ExplicitItemSelfBounds(expectedTy.DefId())
			clauses := make([]spannedClause, len(bounds))
			for i, b := range bounds {
				clauses[i] = spannedClause{ty.Instantiate(b.Pred, expectedTy.Args()), b.Span}
			}
			return fcx.deduceClosureSignatureFromPredicates(expectedTy, kind, clauses)
		}
	case ty.Dynamic:
		preds := expectedTy.Preds()
		var sig *expectedSig
		for _, pb := range preds.ProjectionBounds() {
			if s := fcx.deduceSigFromProjection(base.Span{}, false, kind, pb.WithSelfTy(ty.Types.TraitObjectDummySelf)); s != nil {
				sig = s
				break
			}
		}
		var k ty.ClosureKind
		hasKind := false
		if did, ok := preds.PrincipalDefId(); ok {
			k, hasKind = tcx.FnTraitKind(did)
		}
		return sig, k, hasKind
	case ty.Infer:
		if expectedTy.IsTyVar() {
			vid := infer.TyVid(expectedTy.InferTy().Index)
			var clauses []spannedClause
			for _, o := range fcx.obligationsForSelfTy(vid, false) {
				if o.Predicate.IsClause() {
					clauses = append(clauses, spannedClause{o.Predicate, o.Cause.Span})
				}
			}
			return fcx.deduceClosureSignatureFromPredicates(ty.NewTyVar(uint32(fcx.infcx.RootVar(vid))), kind, clauses)
		}
	case ty.FnPtr:
		if kind.Tag == hir.ClosurePlain {
			return &expectedSig{sig: expectedTy.FnSig()}, ty.ClosureFn, true
		}
	}
	return nil, 0, false
}

// spannedClause is a clause with the span it came from (rustc's
// `(Clause, Span)` elaboratable).
type spannedClause struct {
	pred *ty.Predicate
	span base.Span
}

// deduceClosureSignatureFromPredicates looks through the elaborated self
// bounds of expectedTy for an Fn-family projection (the signature) and
// Fn-family traits (the most permissive kind) (rustc
// deduce_closure_signature_from_predicates).
func (fcx *FnCtxt) deduceClosureSignatureFromPredicates(expectedTy *ty.Ty, kind hir.ClosureKind, clauses []spannedClause) (*expectedSig, ty.ClosureKind, bool) {
	tcx := fcx.tcx
	var esig *expectedSig
	var expectedKind ty.ClosureKind
	hasKind := false

	// Reverse the clauses: the elaborator is a stack, and inference should
	// follow the order in which the obligations were registered.
	rev := make([]spannedClause, len(clauses))
	for i, c := range clauses {
		rev[len(clauses)-1-i] = c
	}
	el := middle.NewElaborator(tcx, rev,
		func(c spannedClause) *ty.Predicate { return c.pred },
		func(parent spannedClause, clause *ty.Predicate, _ base.Span, _ ty.TraitPredicate, _ int) spannedClause {
			return spannedClause{clause, parent.span}
		}).FilterOnlySelf()
	for {
		c, ok := el.Next()
		if !ok {
			break
		}
		var traitDef base.DefId
		hasTrait := false
		switch c.pred.Kind() {
		case ty.PredProjection:
			proj := c.pred.Projection()
			if esig == nil {
				if s := fcx.deduceSigFromProjection(c.span, true, kind, proj); s != nil {
					s.sig = fcx.normalizeSig(c.span, s.sig)
					// A signature mentioning the expected type itself comes
					// from an elaborated supertrait projection (#105401).
					if !sigMentionsTy(s.sig, expectedTy) {
						esig = s
					}
				}
			}
			traitDef, hasTrait = proj.Alias.TraitDefId(tcx), true
		case ty.PredTrait:
			traitDef, hasTrait = c.pred.Trait().Def(), true
		}
		if !hasTrait {
			continue
		}
		var found ty.ClosureKind
		foundOk := false
		switch {
		case kind.Tag == hir.ClosurePlain || (kind.Tag == hir.ClosureCoroutineClosure && kind.Desugaring == hir.DesugaringGen):
			found, foundOk = tcx.FnTraitKind(traitDef)
		case kind.Tag == hir.ClosureCoroutineClosure && kind.Desugaring == hir.DesugaringAsync:
			found, foundOk = tcx.AsyncFnTraitKind(traitDef)
			if !foundOk {
				found, foundOk = tcx.FnTraitKind(traitDef)
			}
		}
		if !foundOk {
			continue
		}
		switch {
		case !hasKind:
			expectedKind, hasKind = found, true
		case expectedKind == ty.ClosureFnMut && found == ty.ClosureFn:
			expectedKind = ty.ClosureFn
		case expectedKind == ty.ClosureFnOnce && (found == ty.ClosureFn || found == ty.ClosureFnMut):
			expectedKind = found
		}
	}
	return esig, expectedKind, hasKind
}

// sigMentionsTy reports whether t occurs in sig.
func sigMentionsTy(sig *ty.FnSig, t *ty.Ty) bool {
	for _, io := range sig.InputsAndOutput().Slice() {
		for a := range io.Walk() {
			if a.Ty() == t {
				return true
			}
		}
	}
	return false
}

// deduceSigFromProjection deduces a signature from an `FnOnce::Output` or
// `AsyncFnOnce::Output` projection (rustc deduce_sig_from_projection).
func (fcx *FnCtxt) deduceSigFromProjection(causeSpan base.Span, hasCauseSpan bool, kind hir.ClosureKind, proj ty.ProjectionPredicate) *expectedSig {
	tcx := fcx.tcx
	def := proj.Alias.Def
	switch {
	case kind.Tag == hir.ClosurePlain && tcx.IsLangItem(def, middle.LangItemFnOnceOutput):
		return fcx.extractSigFromProjection(causeSpan, hasCauseSpan, proj)
	case kind.Tag == hir.ClosureCoroutineClosure && kind.Desugaring == hir.DesugaringAsync && tcx.IsLangItem(def, middle.LangItemAsyncFnOnceOutput):
		return fcx.extractSigFromProjection(causeSpan, hasCauseSpan, proj)
	case kind.Tag == hir.ClosureCoroutineClosure && kind.Desugaring == hir.DesugaringAsync && tcx.IsLangItem(def, middle.LangItemFnOnceOutput):
		return fcx.extractSigFromProjectionAndFutureBound(causeSpan, hasCauseSpan, proj)
	}
	return nil
}

// extractSigFromProjection builds `fn(Args..) -> Output` from an Fn-family
// output projection.
func (fcx *FnCtxt) extractSigFromProjection(causeSpan base.Span, hasCauseSpan bool, proj ty.ProjectionPredicate) *expectedSig {
	proj = infer.ResolveVarsIfPossible(fcx.infcx, proj)
	argParamTy := proj.Alias.Args.TypeAt(1)
	if argParamTy.Kind() != ty.Tuple {
		return nil
	}
	sig := ty.NewFnSig(argParamTy.TupleFields().Slice(), proj.Term.Ty(), false, ty.Safe, ty.AbiRust)
	return &expectedSig{causeSpan: causeSpan, hasCauseSpan: hasCauseSpan, sig: sig}
}

// extractSigFromProjectionAndFutureBound handles `F: FnOnce(A) -> Fut,
// Fut: Future<Output = T>` for async closures: the arguments come from the
// FnOnce projection, the output from a Future projection on Fut if any.
func (fcx *FnCtxt) extractSigFromProjectionAndFutureBound(causeSpan base.Span, hasCauseSpan bool, proj ty.ProjectionPredicate) *expectedSig {
	proj = infer.ResolveVarsIfPossible(fcx.infcx, proj)
	argParamTy := proj.Alias.Args.TypeAt(1)
	if argParamTy.Kind() != ty.Tuple {
		return nil
	}
	ret := proj.Term.Ty()
	if !ret.IsTyVar() {
		return nil
	}
	var returnTy *ty.Ty
	for _, o := range fcx.obligationsForSelfTy(infer.TyVid(ret.InferTy().Index), false) {
		if p, ok := o.Predicate.AsProjection(); ok && fcx.tcx.IsLangItem(p.Alias.Def, middle.LangItemFutureOutput) {
			returnTy = p.Term.Ty()
			break
		}
	}
	if returnTy == nil {
		returnTy = fcx.infcx.NextTyVar(causeSpan)
	}
	sig := ty.NewFnSig(argParamTy.TupleFields().Slice(), returnTy, false, ty.Safe, ty.AbiRust)
	return &expectedSig{causeSpan: causeSpan, hasCauseSpan: hasCauseSpan, sig: sig}
}

// sigOfClosure computes the closure's signatures from the declaration and
// the expectation (rustc sig_of_closure).
func (fcx *FnCtxt) sigOfClosure(exprDef base.DefId, decl *hir.FnDecl, kind hir.ClosureKind, esig *expectedSig) closureSignatures {
	if esig != nil {
		return fcx.sigOfClosureWithExpectation(exprDef, decl, kind, *esig)
	}
	return fcx.sigOfClosureNoExpectation(exprDef, decl, kind)
}

// sigOfClosureNoExpectation uses the user-written types.
func (fcx *FnCtxt) sigOfClosureNoExpectation(exprDef base.DefId, decl *hir.FnDecl, kind hir.ClosureKind) closureSignatures {
	return fcx.closureSigs(exprDef, fcx.suppliedSigOfClosure(exprDef, decl, kind))
}

// sigOfClosureWithExpectation takes the expected signature and checks the
// user-written types against it, falling back to the user's types if
// they don't unify (rustc sig_of_closure_with_expectation).
func (fcx *FnCtxt) sigOfClosureWithExpectation(exprDef base.DefId, decl *hir.FnDecl, kind hir.ClosureKind, esig expectedSig) closureSignatures {
	if esig.sig.CVariadic() != decl.CVariadic {
		return fcx.sigOfClosureNoExpectation(exprDef, decl, kind)
	}
	if esig.sig.InputsAndOutput().Len() != len(decl.Inputs)+1 {
		base.Bugf("typeck: closure at %v takes %d arguments but %d are expected", fcx.tcx.DefSpan(exprDef), len(decl.Inputs), len(esig.sig.Inputs()))
	}
	boundSig := ty.NewFnSig(esig.sig.Inputs(), esig.sig.Output(), esig.sig.CVariadic(), ty.Safe, ty.AbiRustCall)
	sigs := fcx.closureSigs(exprDef, boundSig)
	ok, err := fcx.mergeSuppliedSigWithExpectation(exprDef, decl, kind, sigs)
	if err != nil {
		return fcx.sigOfClosureNoExpectation(exprDef, decl, kind)
	}
	return registerInferOk(fcx.rootCtxt, ok)
}

// mergeSuppliedSigWithExpectation equates the user-written argument and
// return types with the expected ones; the liberated signature takes the
// user's types (rustc merge_supplied_sig_with_expectation).
func (fcx *FnCtxt) mergeSuppliedSigWithExpectation(exprDef base.DefId, decl *hir.FnDecl, kind hir.ClosureKind, expected closureSignatures) (infer.InferOk[closureSignatures], error) {
	supplied := fcx.suppliedSigOfClosure(exprDef, decl, kind)
	return infer.CommitIfOkValue(fcx.infcx, func(infer.Snapshot) (infer.InferOk[closureSignatures], error) {
		var all infer.PredicateObligations
		suppliedIn := supplied.Inputs()
		expectedIn := expected.liberatedSig.Inputs()
		for i, hirTy := range decl.Inputs {
			if i >= len(suppliedIn) || i >= len(expectedIn) {
				break
			}
			obls, err := fcx.at(fcx.misc(hirTy.Span)).Eq(infer.DefineOpaqueTypes(true), expectedIn[i], suppliedIn[i])
			if err != nil {
				return infer.InferOk[closureSignatures]{}, err
			}
			all = append(all, obls...)
		}
		suppliedOut := supplied.Output()
		obls, err := fcx.at(fcx.misc(decl.Output.Span())).Eq(infer.DefineOpaqueTypes(true), expected.liberatedSig.Output(), suppliedOut)
		if err != nil {
			return infer.InferOk[closureSignatures]{}, err
		}
		all = append(all, obls...)
		inputs := make([]*ty.Ty, len(suppliedIn))
		for i, t := range suppliedIn {
			inputs[i] = fcx.deeplyResolveIgnoringRegions(t)
		}
		expected.liberatedSig = ty.NewFnSig(inputs, suppliedOut, expected.liberatedSig.CVariadic(), ty.Safe, ty.AbiRustCall)
		return infer.InferOk[closureSignatures]{Value: expected, Obligations: all}, nil
	})
}

// suppliedSigOfClosure lowers the user-written argument and return types,
// with inference variables for omitted ones (the async fn body's return
// type is deduced from the fn's `impl Future` return type) (rustc
// supplied_sig_of_closure).
func (fcx *FnCtxt) suppliedSigOfClosure(exprDef base.DefId, decl *hir.FnDecl, kind hir.ClosureKind) *ty.FnSig {
	tcx := fcx.tcx
	args := make([]*ty.Ty, len(decl.Inputs))
	for i, a := range decl.Inputs {
		args[i] = collect.LowerTy(fcx, a)
	}
	var ret *ty.Ty
	if decl.Output.Ty != nil {
		ret = collect.LowerTy(fcx, decl.Output.Ty)
	} else {
		ck := kind.Coroutine
		switch {
		case kind.Tag == hir.ClosureCoroutine && ck.Desugared && ck.Desugaring == hir.DesugaringAsync && ck.Source == hir.CoroutineSourceFn:
			ret = fcx.deduceFutureOutputFromObligations(exprDef)
			if ret == nil {
				ret = fcx.TyInfer(nil, decl.Output.Span())
			}
		case kind.Tag == hir.ClosureCoroutine && ck.Desugared && (ck.Desugaring == hir.DesugaringGen || ck.Desugaring == hir.DesugaringAsyncGen):
			ret = ty.Types.Unit
		default:
			ret = fcx.TyInfer(nil, decl.Output.Span())
		}
	}
	sig := ty.NewFnSig(args, ret, decl.CVariadic, ty.Safe, ty.AbiRustCall)
	return fcx.normalizeSig(tcx.DefSpan(exprDef), sig)
}

// deduceFutureOutputFromObligations returns the `T` of the `impl
// Future<Output = T>` return type of the async fn whose body is bodyDef,
// nil if not found (rustc deduce_future_output_from_obligations).
func (fcx *FnCtxt) deduceFutureOutputFromObligations(bodyDef base.DefId) *ty.Ty {
	tcx := fcx.tcx
	closureSpan := tcx.DefSpan(bodyDef)
	if fcx.retCoercion == nil {
		base.Bugf("typeck: async fn coroutine outside of a fn at %v", closureSpan)
	}
	retTy := fcx.deeplyResolveIgnoringRegionsWithObligations(fcx.retCoercion.expectedTyOf())

	var outputTy *ty.Ty
	switch {
	case retTy.IsTyVar():
		for _, o := range fcx.obligationsForSelfTy(infer.TyVid(retTy.InferTy().Index), false) {
			if p, ok := o.Predicate.AsProjection(); ok {
				if t := fcx.deduceFutureOutputFromProjection(o.Cause.Span, p); t != nil {
					outputTy = t
					break
				}
			}
		}
	case retTy.Kind() == ty.Alias && retTy.AliasKind() == ty.Opaque:
		for _, b := range tcx.ExplicitItemSelfBounds(retTy.DefId()) {
			if p, ok := ty.Instantiate(b.Pred, retTy.Args()).AsProjection(); ok {
				if t := fcx.deduceFutureOutputFromProjection(b.Span, p); t != nil {
					outputTy = t
					break
				}
			}
		}
	default:
		base.Bugf("typeck: invalid async fn coroutine return type %v at %v", retTy, closureSpan)
	}
	if outputTy == nil {
		return nil
	}
	outputTy = fcx.normalizeTy(closureSpan, outputTy)
	// The signature has the still-opaque types; replace them with
	// inference variables as for the fn's own signature.
	ok := infer.ReplaceOpaqueTypesWithInferenceVars(fcx.infcx, outputTy, bodyDef, closureSpan, fcx.paramEnv)
	fcx.registerPredicates(ok.Obligations)
	return ok.Value
}

// deduceFutureOutputFromProjection returns T of `<X as Future>::Output ==
// T`, nil for projections of other traits.
func (fcx *FnCtxt) deduceFutureOutputFromProjection(causeSpan base.Span, p ty.ProjectionPredicate) *ty.Ty {
	tcx := fcx.tcx
	traitDef := p.Alias.TraitDefId(tcx)
	if !tcx.IsLangItem(traitDef, middle.LangItemFuture) {
		return nil
	}
	if out := tcx.AssociatedItemDefIds(traitDef)[0]; out != p.Alias.Def {
		base.Bugf("typeck: projecting %v from Future, which is not Output %v at %v", p.Alias.Def, out, causeSpan)
	}
	return infer.ResolveVarsIfPossible(fcx.infcx, p.Term).Ty()
}

// closureSigs returns the bound signature and its normalized liberated
// form (rustc closure_sigs).
func (fcx *FnCtxt) closureSigs(exprDef base.DefId, boundSig *ty.FnSig) closureSignatures {
	return closureSignatures{boundSig: boundSig, liberatedSig: fcx.normalizeSig(fcx.tcx.DefSpan(exprDef), boundSig)}
}
