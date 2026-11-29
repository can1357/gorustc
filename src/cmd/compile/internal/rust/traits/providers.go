package traits

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Register installs the providers of the trait-system queries: param_env
// and param_env_normalized_for_post_analysis (rustc_ty_utils),
// try_normalize_generic_arg_after_erasing_regions, codegen_select_candidate
// and evaluate_obligation (rustc_traits), the is_*_raw queries
// (rustc_ty_utils::common_traits) and the global trait caches.
func Register() {
	middle.ParamEnvQuery.Provide(paramEnv)
	middle.ParamEnvNormalizedForPostAnalysisQuery.Provide(paramEnvNormalizedForPostAnalysis)
	middle.TryNormalizeGenericArgAfterErasingRegionsQuery.Provide(tryNormalizeAfterErasingRegions)
	middle.CodegenSelectCandidateQuery.Provide(codegenSelectCandidate)
	middle.EvaluateObligationQuery.Provide(evaluateObligationProvider)
	middle.TraitSystemCachesQuery.Provide(provideGlobalCaches)
	middle.IsCopyRawQuery.Provide(isTraitRaw(middle.LangItemCopy))
	middle.IsUseClonedRawQuery.Provide(isTraitRaw(middle.LangItemUseCloned))
	middle.IsSizedRawQuery.Provide(isTraitRaw(middle.LangItemSized))
	middle.IsFreezeRawQuery.Provide(isTraitRaw(middle.LangItemFreeze))
	middle.IsUnsafeUnpinRawQuery.Provide(isTraitRaw(middle.LangItemUnsafeUnpin))
	middle.IsUnpinRawQuery.Provide(isTraitRaw(middle.LangItemUnpin))
	middle.IsAsyncDropRawQuery.Provide(isTraitRaw(middle.LangItemAsyncDrop))
	if statsEnabled {
		middle.RegisterStatsWriter(WriteStats)
	}
}

func isTypeckChild(tcx *middle.Ctxt, def base.DefId) bool {
	switch tcx.DefKind(def) {
	case base.DefClosure, base.DefSyntheticCoroutineBody, base.DefInlineConst:
		return true
	}
	return false
}

// paramEnv is rustc_ty_utils::ty::param_env.
func paramEnv(tcx *middle.Ctxt, def base.DefId) ty.ParamEnv {
	if isTypeckChild(tcx, def) {
		return tcx.ParamEnv(tcx.TypeckRoot(def))
	}
	var clauses []*ty.Predicate
	for _, sp := range tcx.PredicatesOf(def).InstantiateIdentity(tcx) {
		clauses = append(clauses, sp.Pred)
	}
	if tcx.DefKind(def) == base.DefAssocFn {
		item := tcx.AssociatedItem(def)
		if d := tcx.Defaultness(def); item.Container == ty.ContainerTrait && (!d.Default || d.HasValue) {
			f := &implTraitInTraitFinder{tcx: tcx, fn: def, clauses: &clauses, seen: map[base.DefId]bool{}}
			tcx.FnSig(def).VisitWith(f)
		}
	}
	return NormalizeParamEnvOrErrorInView(tcx, ty.NewParamEnv(clauses...), ty.ViewOf(def))
}

// implTraitInTraitFinder adds `<Self as Trait>::RPITIT == default type`
// clauses for the RPITITs of a trait method with a default body (rustc
// ImplTraitInTraitFinder).
type implTraitInTraitFinder struct {
	tcx     *middle.Ctxt
	fn      base.DefId
	clauses *[]*ty.Predicate
	seen    map[base.DefId]bool
}

func (f *implTraitInTraitFinder) VisitTy(t *ty.Ty) bool {
	if t.Kind() == ty.Alias && t.AliasKind() == ty.Projection && !f.seen[t.DefId()] {
		if item, ok := f.tcx.OptAssociatedItem(t.DefId()); ok && item.Rpitit != ty.NotRpitit && item.RpititFn == f.fn {
			f.seen[t.DefId()] = true
			a := t.Alias()
			def := ty.Instantiate(f.tcx.TypeOf(a.Def), a.Args)
			*f.clauses = append(*f.clauses, ty.NewProjectionPredicate(ty.ProjectionPredicate{Alias: a.ToTerm(), Term: ty.TypeTerm(def)}))
			for _, b := range f.tcx.ItemBounds(a.Def).Slice() {
				ty.Instantiate(b, a.Args).VisitWith(f)
			}
		}
	}
	return ty.SuperVisitTy(f, t)
}

func (f *implTraitInTraitFinder) VisitConst(c *ty.Const) bool { return ty.SuperVisitConst(f, c) }

func paramEnvNormalizedForPostAnalysis(tcx *middle.Ctxt, def base.DefId) ty.ParamEnv {
	return ty.ParamEnv{CallerBounds: tcx.RevealOpaqueTypesInBounds(tcx.ParamEnv(def).CallerBounds)}
}

// codegenSelectCandidate is rustc_traits::codegen::codegen_select_candidate.
func codegenSelectCandidate(tcx *middle.Ctxt, key middle.TraitRefInput) middle.CodegenSelectResult {
	infcx, env := NewInferCtxt(tcx, key.Env), key.Env.ParamEnv
	defer infcx.Release()
	s := NewSelectionContext(infcx)
	o := infer.NewObligation(infer.DummyCause(), env, key.TraitRef.ToPredicate())
	src, err := s.Select(o)
	switch {
	case err != nil && err.Kind == SelUnimplemented:
		return middle.CodegenSelectResult{Err: middle.CodegenUnimplemented}
	case err != nil:
		base.Bugf("traits: encountered error %v selecting %v during codegen", err, key.TraitRef)
	case src == nil:
		return middle.CodegenSelectResult{Err: middle.CodegenAmbiguity}
	}
	ocx := NewObligationCtxt(infcx)
	ocx.RegisterObligations(src.Nested)
	if errs := ocx.EvaluateObligationsErrorOnAmbiguity(); len(errs) > 0 {
		for _, e := range errs {
			if e.Code == CodeAmbiguity && e.Overflow {
				reportOverflow(e.Obligation)
			}
		}
		return middle.CodegenSelectResult{Err: middle.CodegenUnimplemented}
	}
	out := src.Erase()
	out.Args = resolve(infcx, out.Args)
	if out.Args.HasInfer() {
		return middle.CodegenSelectResult{Err: middle.CodegenUnconstrainedParam}
	}
	return middle.CodegenSelectResult{Source: out}
}

// evaluateObligationProvider is rustc_traits::evaluate_obligation: it
// evaluates the goal in a fresh context in Canonical query mode.
func evaluateObligationProvider(tcx *middle.Ctxt, in middle.PredicateInput) middle.EvaluateObligationResult {
	infcx, env := NewInferCtxt(tcx, in.Env), in.Env.ParamEnv
	defer infcx.Release()
	r, overflow := evaluateObligation(infcx, infer.NewObligation(infer.DummyCause(), env, in.Pred))
	return middle.EvaluateObligationResult{Result: r, Overflow: overflow}
}

// isTraitRaw is rustc_ty_utils::common_traits::is_trait_raw.
func isTraitRaw(item middle.LangItem) middle.Provider[middle.TyInput, bool] {
	return func(tcx *middle.Ctxt, in middle.TyInput) bool {
		infcx, env := NewInferCtxt(tcx, in.Env), in.Env.ParamEnv
		defer infcx.Release()
		def := tcx.RequireLangItem(item, base.Span{})
		return TypeKnownToMeetBoundModuloRegions(infcx, env, in.Ty, def)
	}
}
