package typeck

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Core helpers of FnCtxt: a port of the non-diagnostic parts of
// rustc_hir_typeck/src/fn_ctxt/_impl.rs and inspect_obligations.rs (old
// solver).

// ---- resolution of inference variables ----

// resolveVarsIfPossible resolves the inference variables of t as far as
// currently known (rustc resolve_vars_if_possible).
func (fcx *FnCtxt) resolveVarsIfPossible(t *ty.Ty) *ty.Ty {
	return infer.ResolveVarsIfPossible(fcx.infcx, t)
}

// deeplyResolveIgnoringRegions is rustc's deeply_resolve_ignoring_regions
// (an alias of resolve_vars_if_possible without regions).
func (fcx *FnCtxt) deeplyResolveIgnoringRegions(t *ty.Ty) *ty.Ty {
	if !t.HasInfer() {
		return t
	}
	return infer.ResolveVarsIfPossible(fcx.infcx, t)
}

// deeplyResolveIgnoringRegionsWithObligations resolves the variables of t,
// selecting pending obligations first if that may help.
func (fcx *FnCtxt) deeplyResolveIgnoringRegionsWithObligations(t *ty.Ty) *ty.Ty {
	if !t.HasInfer() {
		return t
	}
	t = fcx.deeplyResolveIgnoringRegions(t)
	if !t.HasInfer() {
		return t
	}
	fcx.selectObligationsWherePossible()
	return fcx.deeplyResolveIgnoringRegions(t)
}

// deeplyResolveConstWithObligations is the const version.
func (fcx *FnCtxt) deeplyResolveConstWithObligations(c *ty.Const) *ty.Const {
	if c.Flags()&ty.HasInfer == 0 {
		return c
	}
	c = infer.ResolveVarsIfPossible(fcx.infcx, c)
	if c.Flags()&ty.HasInfer == 0 {
		return c
	}
	fcx.selectObligationsWherePossible()
	return infer.ResolveVarsIfPossible(fcx.infcx, c)
}

// shallowResolve resolves t by one level if it is an inference variable.
func (fcx *FnCtxt) shallowResolve(t *ty.Ty) *ty.Ty { return fcx.infcx.ShallowResolve(t) }

// structurallyResolveType resolves t by one level, selecting obligations
// if needed. A type variable that stays unresolved is the point where
// rustc reports "type annotations needed".
func (fcx *FnCtxt) structurallyResolveType(sp base.Span, t *ty.Ty) *ty.Ty {
	t = fcx.deeplyResolveIgnoringRegionsWithObligations(t)
	if t.IsTyVar() {
		base.Bugf("typeck: type annotations needed at %v (%v)", sp, t)
	}
	return t
}

// tryStructurallyResolveType resolves t by one level, selecting
// obligations if needed, and may return a type variable (rustc
// try_structurally_resolve_type).
func (fcx *FnCtxt) tryStructurallyResolveType(_ base.Span, t *ty.Ty) *ty.Ty {
	return fcx.deeplyResolveIgnoringRegionsWithObligations(t)
}

// tryStructurallyResolveConst resolves a const variable if possible.
func (fcx *FnCtxt) tryStructurallyResolveConst(_ base.Span, c *ty.Const) *ty.Const {
	return fcx.deeplyResolveConstWithObligations(c)
}

// structurallyResolveConst resolves c; an unresolved const variable is an
// inference failure.
func (fcx *FnCtxt) structurallyResolveConst(sp base.Span, c *ty.Const) *ty.Const {
	c = fcx.tryStructurallyResolveConst(sp, c)
	if c.Kind() == ty.ConstInfer {
		base.Bugf("typeck: type annotations needed for const at %v", sp)
	}
	return c
}

// ---- obligations ----

// selectObligationsWherePossible makes as much progress on pending
// obligations as possible. Errors cannot happen in valid programs.
func (fcx *FnCtxt) selectObligationsWherePossible() {
	if fcx.selectedOnce && !fcx.registeredSince && fcx.infcx.Epoch() == fcx.selectedEpoch {
		return // nothing changed since the last select: it would be a no-op
	}
	for _, e := range fcx.fulfill.TryEvaluateObligations(fcx.infcx) {
		if e.IsTrueError() {
			base.Bugf("typeck: unsatisfied obligation in %v at %v: %v", fcx.bodyDefId, e.Obligation.Cause.Span, e)
		}
	}
	fcx.selectedOnce, fcx.registeredSince, fcx.selectedEpoch = true, false, fcx.infcx.Epoch()
}

// reportAmbiguityErrors turns obligations still pending at the end of type
// checking into errors (they are inference failures in rustc).
func (fcx *FnCtxt) reportAmbiguityErrors() {
	errs := fcx.fulfill.CollectRemainingErrors(fcx.infcx)
	if len(errs) > 0 {
		base.Bugf("typeck: ambiguous obligation in %v at %v: %v", fcx.bodyDefId, errs[0].Obligation.Cause.Span, errs[0])
	}
}

// drainStalledCoroutineObligations removes the obligations stalled on
// coroutines defined in this body (rustc keeps them in
// coroutine_stalled_predicates for borrowck; they are dropped here).
func (fcx *FnCtxt) drainStalledCoroutineObligations() {
	fcx.selectObligationsWherePossible()
	for _, d := range fcx.infcx.DefiningOpaqueTypes() {
		if fcx.tcx.IsCoroutine(d) {
			fcx.fulfill.DrainStalledObligationsForCoroutines(fcx.infcx)
			return
		}
	}
}

// normalizeTy normalizes the associated types in t, registering the
// obligations that requires (rustc FnCtxt::normalize).
func (fcx *FnCtxt) normalizeTy(span base.Span, t *ty.Ty) *ty.Ty {
	return normalizeIn(fcx, span, t)
}

// normalizePred normalizes a predicate.
func (fcx *FnCtxt) normalizePred(span base.Span, p *ty.Predicate) *ty.Predicate {
	return normalizeIn(fcx, span, p)
}

// normalizeSig normalizes a fn signature.
func (fcx *FnCtxt) normalizeSig(span base.Span, s *ty.FnSig) *ty.FnSig {
	return normalizeIn(fcx, span, s)
}

func normalizeIn[T ty.Foldable[T]](fcx *FnCtxt, span base.Span, v T) T {
	// Opaque types are not normalized while type-checking (they are
	// defined, not revealed), so only projections, free and inherent
	// aliases and unevaluated constants need the normalizer.
	if v.Flags()&(ty.HasTyProjection|ty.HasTyFreeAlias|ty.HasTyInherent|ty.HasCtProjection) == 0 {
		return v
	}
	n := traits.Normalize(fcx.infcx, fcx.misc(span), fcx.paramEnv, v)
	fcx.registerPredicates(n.Obligations)
	return n.Value
}

// registerBound registers `t: def` unless t is an error.
func (fcx *FnCtxt) registerBound(t *ty.Ty, def base.DefId, cause infer.ObligationCause) {
	// See onlyChecksValidity: a bound on a known type only checks it.
	if !t.HasError() && t.Flags()&(ty.HasInfer|ty.HasAlias) != 0 {
		fcx.registeredSince = true
		fcx.fulfill.RegisterBound(fcx.infcx, fcx.paramEnv, t, def, cause)
	}
}

// requireTypeMeets registers `t: def`.
func (fcx *FnCtxt) requireTypeMeets(t *ty.Ty, span base.Span, code infer.CauseCodeKind, def base.DefId) {
	fcx.registerBound(t, def, fcx.cause(span, code))
}

// requireTypeIsSized registers `t: Sized`.
func (fcx *FnCtxt) requireTypeIsSized(t *ty.Ty, span base.Span, code infer.CauseCodeKind) {
	if !t.HasError() {
		fcx.requireTypeMeets(t, span, code, fcx.tcx.RequireLangItem(middle.LangItemSized, span))
	}
}

// requireTypeIsSizedDeferred registers `t: Sized` after closure analysis.
func (fcx *FnCtxt) requireTypeIsSizedDeferred(t *ty.Ty, span base.Span, code infer.CauseCodeKind) {
	if !t.HasError() {
		fcx.deferredSizedObligations = append(fcx.deferredSizedObligations, deferredSized{t, span, code})
	}
}

// requireTypeHasStaticAlignment requires `t: Sized` unless its tail is
// trivially sized or a slice.
func (fcx *FnCtxt) requireTypeHasStaticAlignment(t *ty.Ty, span base.Span) {
	if t.HasError() {
		return
	}
	tail := fcx.tcx.StructTailRaw(t, func(t *ty.Ty) *ty.Ty { return fcx.normalizeTy(span, t) }, func() {})
	if fcx.tcx.HasTrivialSizedness(tail, middle.SizedTrait) || tail.Kind() == ty.Slice {
		return
	}
	fcx.requireTypeMeets(t, span, infer.CauseMisc, fcx.tcx.RequireLangItem(middle.LangItemSized, span))
}

// registerWfObligation registers that term must be well-formed.
func (fcx *FnCtxt) registerWfObligation(term ty.GenericArg, span base.Span) {
	fcx.registerPredicate(infer.NewObligation(fcx.cause(span, infer.CauseWellFormed), fcx.paramEnv, ty.NewWellFormed(term.Term())))
}

// addWfBounds registers that every argument in args is well-formed.
func (fcx *FnCtxt) addWfBounds(args ty.GenericArgs, span base.Span) {
	for _, a := range args.Slice() {
		fcx.registerWfObligation(a, span)
	}
}

// addRequiredObligationsForHir registers the where clauses of def
// instantiated with args (rustc add_required_obligations_for_hir).
func (fcx *FnCtxt) addRequiredObligationsForHir(span base.Span, def base.DefId, args ty.GenericArgs, id hir.HirId) {
	fcx.addRequiredObligationsWithCode(span, def, args, func(idx int, sp base.Span) infer.ObligationCause {
		return infer.NewCause(span, fcx.bodyDefId, &infer.ObligationCauseCode{Kind: infer.CauseWhereClauseInExpr, Def: def, Span: sp, Index: int(id.Local)})
	})
}

// addRequiredObligationsWithCode registers the where clauses of def
// instantiated with args with the given causes.
func (fcx *FnCtxt) addRequiredObligationsWithCode(span base.Span, def base.DefId, args ty.GenericArgs, cause func(idx int, sp base.Span) infer.ObligationCause) {
	// traits.PredicatesForGenerics over PredicatesOf(def).Instantiate,
	// without materializing either list and building causes only for the
	// obligations that are registered.
	fcx.addRequiredObligationsOf(span, fcx.tcx.PredicatesOf(def), args, 0, cause)
}

// addRequiredObligationsOf registers the predicates of p (parents first)
// starting at index idx and returns the index after the last one.
func (fcx *FnCtxt) addRequiredObligationsOf(span base.Span, p *ty.GenericPredicates, args ty.GenericArgs, idx int, cause func(idx int, sp base.Span) infer.ObligationCause) int {
	if p.Parent.IsValid() {
		idx = fcx.addRequiredObligationsOf(span, fcx.tcx.PredicatesOf(p.Parent), args, idx, cause)
	}
	for _, sp := range p.Predicates {
		pred := fcx.normalizePred(span, ty.Instantiate(sp.Pred, args))
		if !onlyChecksValidity(pred) {
			fcx.registerPredicate(infer.NewObligation(cause(idx, sp.Span), fcx.paramEnv, pred))
		}
		idx++
	}
	return idx
}

// UseSubtyping says whether obligationsForSelfTy considers type
// variables related by subtyping.
type UseSubtyping bool

// obligationsForSelfTy returns the pending obligations whose self type is
// the unresolved type variable v (rustc obligations_for_self_ty, old
// solver).
func (fcx *FnCtxt) obligationsForSelfTy(v infer.TyVid, subtyping UseSubtyping) infer.PredicateObligations {
	var out infer.PredicateObligations
	for _, o := range fcx.fulfill.PendingObligations() {
		if fcx.predicateHasSelfTy(o.Predicate, v, subtyping) {
			out = append(out, o)
		}
	}
	return out
}

func (fcx *FnCtxt) predicateHasSelfTy(p *ty.Predicate, v infer.TyVid, subtyping UseSubtyping) bool {
	switch p.Kind() {
	case ty.PredTrait:
		return fcx.typeMatchesExpectedVid(p.Trait().SelfTy(), v, subtyping)
	case ty.PredProjection:
		pp := p.Projection()
		if pp.Alias.Kind == ty.ProjectionTy || pp.Alias.Kind == ty.ProjectionConst {
			return fcx.typeMatchesExpectedVid(pp.SelfTy(), v, subtyping)
		}
	}
	return false
}

func (fcx *FnCtxt) typeMatchesExpectedVid(t *ty.Ty, expected infer.TyVid, subtyping UseSubtyping) bool {
	t = fcx.shallowResolve(t)
	if !t.IsTyVar() {
		return false
	}
	found := infer.TyVid(t.InferTy().Index)
	if subtyping {
		return fcx.infcx.SubUnificationTableRootVar(expected) == fcx.infcx.SubUnificationTableRootVar(found)
	}
	return fcx.infcx.RootVar(expected) == fcx.infcx.RootVar(found)
}

// typeVarIsSized reports whether a pending obligation requires v: Sized.
func (fcx *FnCtxt) typeVarIsSized(v infer.TyVid) bool {
	sized, ok := fcx.tcx.LangItem(middle.LangItemSized)
	if !ok {
		return false
	}
	for _, o := range fcx.obligationsForSelfTy(v, true) {
		if tp, ok := o.Predicate.AsTrait(); ok && tp.Def() == sized {
			return true
		}
	}
	return false
}

// ---- writing results ----

// localTy returns the type of local variable id.
func (fcx *FnCtxt) localTy(span base.Span, id hir.HirId) *ty.Ty {
	if int(id.Local) < len(fcx.locals) {
		if t := fcx.locals[id.Local]; t != nil {
			return t
		}
	}
	base.Bugf("typeck: no type for local variable %v at %v", id, span)
	return nil
}

// setLocalTy records the type of local variable id.
func (fcx *FnCtxt) setLocalTy(id hir.HirId, t *ty.Ty) {
	i := int(id.Local)
	if i >= len(fcx.locals) {
		fcx.locals = append(fcx.locals, make([]*ty.Ty, i+1-len(fcx.locals))...)
	}
	fcx.locals[i] = t
}

// optLocalTy returns the type of local id, nil if none.
func (fcx *FnCtxt) optLocalTy(id hir.HirId) *ty.Ty {
	if int(id.Local) < len(fcx.locals) {
		return fcx.locals[id.Local]
	}
	return nil
}

// writeTy records the type of node id.
func (fcx *FnCtxt) writeTy(id hir.HirId, t *ty.Ty) {
	fcx.results.NodeTypes().Insert(id, t)
}

// writeFieldIndex records the field index of a field access/expression
// field/pattern field.
func (fcx *FnCtxt) writeFieldIndex(id hir.HirId, index int) {
	fcx.results.FieldIndices().Insert(id, index)
}

// writeResolution records the resolution of a type-relative path or
// method call.
func (fcx *FnCtxt) writeResolution(id hir.HirId, kind hir.DefKind, def base.DefId) {
	fcx.results.TypeDependentDefs().Insert(id, ty.TypeDependentDef{Kind: kind, DefId: def})
}

// writeMethodCallAndEnforceEffects records a method call's resolution and
// generic args (const effects are not enforced: constness is erased).
func (fcx *FnCtxt) writeMethodCallAndEnforceEffects(id hir.HirId, _ base.Span, method MethodCallee) {
	fcx.writeResolution(id, hir.Kind(base.DefAssocFn), method.DefId)
	fcx.writeArgs(id, method.Args)
}

// writeSplattedResolution records a splatted call.
func (fcx *FnCtxt) writeSplattedResolution(id hir.HirId, d ty.SplattedDef, calleeArgs ty.GenericArgs, hasArgs bool) {
	fcx.results.SplattedDefs().Insert(id, d)
	if hasArgs {
		fcx.writeArgs(id, calleeArgs)
	}
}

// writeArgs records the generic args a node was instantiated with.
func (fcx *FnCtxt) writeArgs(id hir.HirId, args ty.GenericArgs) {
	if !args.IsEmpty() {
		fcx.results.NodeArgsTable().Insert(id, args)
	}
}

// nodeTy returns the type recorded for node id.
func (fcx *FnCtxt) nodeTy(id hir.HirId) *ty.Ty {
	t, ok := fcx.results.NodeTypes().Get(id)
	if !ok {
		base.Bugf("typeck: no type for node %v in %v", id, fcx.bodyDefId)
	}
	return t
}

// nodeTyOpt returns the type recorded for node id, nil if none.
func (fcx *FnCtxt) nodeTyOpt(id hir.HirId) *ty.Ty {
	t, _ := fcx.results.NodeTypes().Get(id)
	return t
}

// applyAdjustments records the adjustments of expr, composing them with
// existing ones as rustc does.
func (fcx *FnCtxt) applyAdjustments(expr *hir.Expr, adj []ty.Adjustment) {
	if len(adj) == 0 {
		return
	}
	for _, a := range adj {
		if a.Kind.Kind == ty.AdjustNeverToAny && a.Target.IsTyVar() {
			fcx.divergingTypeVars = append(fcx.divergingTypeVars, infer.TyVid(a.Target.InferTy().Index))
		}
	}
	autoborrowMut := false
	for _, a := range adj {
		if a.IsRegionBorrow() && a.Kind.Borrow.Mutability() == ty.Mut {
			autoborrowMut = true
		}
	}
	tbl := fcx.results.Adjustments()
	if prev, ok := tbl.Get(expr.HirId); ok {
		switch {
		case len(prev) == 1 && prev[0].Kind.Kind == ty.AdjustNeverToAny:
			// NeverToAny can target any type: retarget instead of stacking.
			tbl.Insert(expr.HirId, []ty.Adjustment{{Kind: prev[0].Kind, Target: adj[len(adj)-1].Target}})
		case len(prev) == 2 && prev[0].Kind.Kind == ty.AdjustDeref && prev[1].IsRegionBorrow() &&
			adj[0].Kind.Kind == ty.AdjustDeref:
			// A reborrow has no effect before a dereference.
			tbl.Insert(expr.HirId, adj)
		default:
			base.Bugf("typeck: while adjusting %v, can't compose %v and %v", expr.HirId, prev, adj)
		}
	} else {
		tbl.Insert(expr.HirId, adj)
	}
	// A mutable auto-borrow is `&mut <expr>`: implicit Deref/Index in expr
	// become DerefMut/IndexMut.
	if autoborrowMut {
		fcx.convertPlaceDerefsToMutable(expr)
	}
}

// ---- lowering ----

// lowerTyRaw lowers a HIR type without normalizing.
func (fcx *FnCtxt) lowerTyRaw(t *hir.Ty) *ty.Ty { return collect.LowerTy(fcx, t) }

// lowerTy lowers a HIR type, registers it as well-formed and normalizes
// it (rustc FnCtxt::lower_ty).
func (fcx *FnCtxt) lowerTy(t *hir.Ty) LoweredTy {
	raw := collect.LowerTy(fcx, t)
	fcx.registerWfObligation(ty.TypeArg(raw), t.Span)
	return fcx.loweredTyFromRaw(t.Span, raw)
}

// lowerTySavingUserProvidedTy lowers a type annotation (user type
// annotations are borrowck-only and not saved).
func (fcx *FnCtxt) lowerTySavingUserProvidedTy(t *hir.Ty) *ty.Ty {
	return fcx.lowerTy(t).Normalized
}

// lowerConstArg lowers a const argument of type t.
func (fcx *FnCtxt) lowerConstArg(c *hir.ConstArg, t *ty.Ty) *ty.Const {
	ct := collect.LowerConstArg(fcx, c, t)
	fcx.registerWfObligation(ty.ConstArg(ct), c.Span)
	return ct
}

// fieldTy returns the normalized type of field instantiated with args.
func (fcx *FnCtxt) fieldTy(span base.Span, field *ty.FieldDef, args ty.GenericArgs) *ty.Ty {
	return fcx.normalizeTy(span, fcx.tcx.TypeOfInstantiated(field.Did, args))
}

// makeOverloadedPlaceReturnType peels the `&T` returned by an overloaded
// Deref/Index method to the place type T.
func (fcx *FnCtxt) makeOverloadedPlaceReturnType(method MethodCallee) *ty.Ty {
	t, ok := method.Sig.Output().BuiltinDeref(true)
	if !ok {
		base.Bugf("typeck: overloaded place method returns %v", method.Sig.Output())
	}
	return t
}

// withBreakableCtxt runs f with ctxt pushed as the breakable for id and
// returns the popped context.
func (fcx *FnCtxt) withBreakableCtxt(id hir.HirId, ctxt *breakableCtxt, f func() *ty.Ty) (*breakableCtxt, *ty.Ty) {
	eb := &fcx.enclosingBreakables
	index := len(eb.stack)
	eb.stack = append(eb.stack, ctxt)
	eb.ids = append(eb.ids, id)
	r := f()
	if len(eb.stack) != index+1 {
		base.Bugf("typeck: breakable stack mismatch")
	}
	c := eb.stack[index]
	eb.stack[index] = nil
	eb.stack, eb.ids = eb.stack[:index], eb.ids[:index]
	return c, r
}

// exprInPlace reports whether expression id is inside the left-hand side
// of an assignment.
func (fcx *FnCtxt) exprInPlace(id hir.HirId) bool {
	for {
		parent, ok := fcx.tcx.ParentHirNode(id).(*hir.Expr)
		if !ok {
			return false
		}
		switch k := parent.Kind.(type) {
		case *hir.ExprAssign:
			if k.Lhs.HirId == id {
				return true
			}
		case *hir.ExprAssignOp:
			if k.Lhs.HirId == id {
				return true
			}
		}
		id = parent.HirId
	}
}

// recordDeferredCallResolution defers a closure call until the closure's
// kind is known.
func (fcx *FnCtxt) recordDeferredCallResolution(closure base.DefId, r *deferredCallResolution) {
	if fcx.deferredCallResolutions == nil {
		fcx.deferredCallResolutions = make(map[base.DefId][]*deferredCallResolution)
	}
	fcx.deferredCallResolutions[closure] = append(fcx.deferredCallResolutions[closure], r)
}

// removeDeferredCallResolutions removes and returns the deferred calls of
// closure.
func (fcx *FnCtxt) removeDeferredCallResolutions(closure base.DefId) []*deferredCallResolution {
	r := fcx.deferredCallResolutions[closure]
	delete(fcx.deferredCallResolutions, closure)
	return r
}

// edition returns the edition of span (macro-generated code has the
// edition of the defining crate).
func (fcx *FnCtxt) spanEdition(sp base.Span) base.Edition {
	return sp.Edition(fcx.tcx.Sess().Sources)
}

func (fcx *FnCtxt) String() string { return fmt.Sprintf("FnCtxt(%v)", fcx.bodyDefId) }

// hirDefKind returns the full hir.DefKind (with ctor/static payloads) of a
// definition.
func hirDefKind(tcx *middle.Ctxt, def base.DefId) hir.DefKind {
	d := tcx.DefData(def)
	switch d.Kind {
	case base.DefCtor:
		return hir.CtorDefKind(d.CtorOf, d.CtorKind)
	case base.DefStatic:
		m := hir.Not
		if d.StaticMut {
			m = hir.Mut
		}
		return hir.StaticDefKind(hir.Safe, m, d.StaticNested)
	case base.DefImpl:
		return hir.ImplDefKind(d.ImplOfTrait)
	}
	return hir.Kind(d.Kind)
}

// adjustIdent normalizes the use-site identifier id for comparison with
// the definitions of scope (rustc TyCtxt::adjust_ident).
func (fcx *FnCtxt) adjustIdent(id base.Ident, scope base.DefId) base.Ident {
	id.Span.NormalizeToMacros20AndAdjust(fcx.tcx.ExpnThatDefined(scope))
	return id
}

// adjustIdentAndGetScope is adjustIdent also returning the module the
// identifier is resolved from for privacy (rustc
// adjust_ident_and_get_scope with the body's module as block).
func (fcx *FnCtxt) adjustIdentAndGetScope(id base.Ident, scope base.DefId) (base.Ident, base.DefId) {
	mod := fcx.modId
	if expn, ok := id.Span.NormalizeToMacros20AndAdjust(fcx.tcx.ExpnThatDefined(scope)); ok {
		if pm := expn.ExpnData().ParentModule; pm.IsValid() {
			mod = pm
		}
	}
	return id, mod
}

// defIdentMatches reports whether the definition def named name (a field
// or variant) is the one the adjusted identifier id refers to: names and
// macros-2.0-normalized syntax contexts must agree (rustc compares
// `field.ident(tcx).normalize_to_macros_2_0() == ident`).
func (fcx *FnCtxt) defIdentMatches(def base.DefId, name string, id base.Ident) bool {
	if id.Name != name {
		return false
	}
	sp, ok := fcx.tcx.DefIdentSpan(def)
	if !ok {
		sp = fcx.tcx.DefSpan(def)
	}
	return sp.NormalizeToMacros20().Ctxt == id.Span.Ctxt
}

// findFieldIndex returns the index of the field of variant v (of ADT
// scope) named by the use-site identifier id.
func (fcx *FnCtxt) findFieldIndex(v *ty.VariantDef, scope base.DefId, id base.Ident) (int, bool) {
	adj := fcx.adjustIdent(id, scope)
	for i := range v.Fields {
		if fcx.defIdentMatches(v.Fields[i].Did, v.Fields[i].Name, adj) {
			return i, true
		}
	}
	return 0, false
}
