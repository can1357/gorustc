package traits

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Specialization helpers that need an inference context
// (rustc_trait_selection/src/traits/specialize/mod.rs) and the
// impossible-predicates checks of traits/mod.rs.

// NonBodyAnalysisInfcx returns an inference context in the non-body
// analysis typing mode (rustc TypingMode::non_body_analysis) restricted to
// view: the view of the crate owning the item analysed, or the whole
// program for crate-independent questions.
func NonBodyAnalysisInfcx(tcx *middle.Ctxt, view ty.CrateView) *infer.InferCtxt {
	return infer.NewBuilder(tcx).WithDefiningOpaqueTypes(nil).Build(ty.TypingMode{Kind: ty.TypingTypeck, Anchor: base.NoDef, View: view})
}

// NewInferCtxt returns an inference context for env's typing mode (rustc
// build_with_typing_env); Typeck-mode envs without a body define no
// opaque types.
func NewInferCtxt(tcx *middle.Ctxt, env ty.TypingEnv) *infer.InferCtxt {
	b := infer.NewBuilder(tcx)
	if env.Mode.Kind == ty.TypingTypeck {
		b = b.WithDefiningOpaqueTypes(nil)
	}
	return b.Build(env.Mode)
}

// TranslateArgs translates the arguments of an item of sourceImpl,
// given in terms of sourceImpl, into arguments for the same item in the
// impl or trait target that the source impl specializes (rustc
// translate_args).
func TranslateArgs(infcx *infer.InferCtxt, env ty.ParamEnv, sourceImpl base.DefId, sourceArgs ty.GenericArgs, target middle.SpecNode) ty.GenericArgs {
	return TranslateArgsWithCause(infcx, env, sourceImpl, sourceArgs, target, infer.DummyCause())
}

// TranslateArgsWithCause is [TranslateArgs] with a cause for the
// obligations (rustc translate_args_with_cause).
func TranslateArgsWithCause(infcx *infer.InferCtxt, env ty.ParamEnv, sourceImpl base.DefId, sourceArgs ty.GenericArgs, target middle.SpecNode, cause ObligationCause) ty.GenericArgs {
	tcx := infcx.Tcx()
	tr, _ := tcx.ImplTraitRef(sourceImpl)
	sourceTraitRef := ty.Instantiate(tr, sourceArgs)
	var targetArgs ty.GenericArgs
	if target.IsImpl {
		if target.Def == sourceImpl {
			return sourceArgs
		}
		a, ok := fulfillImplication(infcx, env, sourceTraitRef, sourceImpl, target.Def, cause)
		if !ok {
			base.Bugf("traits: translating arguments from %v to %v: the expected specialization failed to hold", sourceImpl, target.Def)
		}
		targetArgs = a
	} else {
		targetArgs = sourceTraitRef.Args
	}
	return sourceArgs.RebaseOnto(tcx, sourceImpl, targetArgs)
}

// TranslateArgsInEnv is [TranslateArgs] on a fresh inference context for
// env.
func TranslateArgsInEnv(tcx *middle.Ctxt, env ty.TypingEnv, sourceImpl base.DefId, sourceArgs ty.GenericArgs, target middle.SpecNode) ty.GenericArgs {
	infcx := NewInferCtxt(tcx, env)
	defer infcx.Release()
	return TranslateArgs(infcx, env.ParamEnv, sourceImpl, sourceArgs, target)
}

// FulfillImplication returns the arguments of targetImpl under which it
// applies to sourceTraitRef (an instance of sourceImpl's trait ref), if
// it does (rustc fulfill_implication).
func FulfillImplication(infcx *infer.InferCtxt, env ty.ParamEnv, sourceTraitRef ty.TraitRef, sourceImpl, targetImpl base.DefId) (ty.GenericArgs, bool) {
	return fulfillImplication(infcx, env, sourceTraitRef, sourceImpl, targetImpl, infer.DummyCause())
}

func fulfillImplication(infcx *infer.InferCtxt, env ty.ParamEnv, sourceTraitRef ty.TraitRef, sourceImpl, targetImpl base.DefId, cause ObligationCause) (ty.GenericArgs, bool) {
	tcx := infcx.Tcx()
	ocx := NewObligationCtxt(infcx)
	sourceTraitRef = OcxNormalize(ocx, cause, env, sourceTraitRef)
	if len(ocx.EvaluateObligationsErrorOnAmbiguity()) > 0 {
		return ty.GenericArgs{}, false
	}
	targetArgs := infcx.FreshArgsForItem(base.Span{}, targetImpl)
	ttr, _ := tcx.ImplTraitRef(targetImpl)
	targetTraitRef := OcxNormalize(ocx, cause, env, ty.Instantiate(ttr, targetArgs))
	if ocx.EqTraitRefs(cause, env, sourceTraitRef, targetTraitRef) != nil {
		return ty.GenericArgs{}, false
	}
	clauses := tcx.PredicatesOf(targetImpl).Instantiate(tcx, targetArgs)
	ocx.RegisterObligations(PredicatesForGenerics(func(int, base.Span) ObligationCause { return cause },
		func(p *ty.Predicate) *ty.Predicate { return OcxNormalize(ocx, cause, env, p) }, env, clauses))
	if len(ocx.EvaluateObligationsErrorOnAmbiguity()) > 0 {
		return ty.GenericArgs{}, false
	}
	return resolve(infcx, targetArgs), true
}

// SpecializesRaw reports whether impl1's trait ref, under impl1's where
// clauses, implies impl2's: the body of rustc's specializes query after its
// feature and polarity checks (const conditions do not exist here). It
// runs in impl1's crate view, where rustc checks it.
func SpecializesRaw(tcx *middle.Ctxt, impl1, impl2 base.DefId) bool {
	h := tcx.ImplTraitHeader(impl1)
	env := tcx.ParamEnv(impl1)
	infcx := NonBodyAnalysisInfcx(tcx, ty.ViewOf(impl1))
	defer infcx.Release()
	cause := infer.DummyCause()
	ocx := NewObligationCtxt(infcx)
	tr1 := OcxNormalize(ocx, cause, env, h.TraitRef)
	if len(ocx.EvaluateObligationsErrorOnAmbiguity()) > 0 {
		return false
	}
	args2 := infcx.FreshArgsForItem(base.Span{}, impl2)
	t2, _ := tcx.ImplTraitRef(impl2)
	tr2 := OcxNormalize(ocx, cause, env, ty.Instantiate(t2, args2))
	if ocx.EqTraitRefs(cause, env, tr1, tr2) != nil {
		return false
	}
	clauses := tcx.PredicatesOf(impl2).Instantiate(tcx, args2)
	ocx.RegisterObligations(PredicatesForGenerics(func(int, base.Span) ObligationCause { return cause },
		func(p *ty.Predicate) *ty.Predicate { return OcxNormalize(ocx, cause, env, p) }, env, clauses))
	return len(ocx.EvaluateObligationsErrorOnAmbiguity()) == 0
}

// ImpossiblePredicates reports whether some of the monomorphic predicates
// definitely do not hold (rustc impossible_clauses): they are normalized
// in the fully monomorphized env and only true errors count.
func ImpossiblePredicates(tcx *middle.Ctxt, preds []*ty.Predicate) bool {
	infcx := NewInferCtxt(tcx, ty.FullyMonomorphized)
	defer infcx.Release()
	env := ty.FullyMonomorphized.ParamEnv
	ocx := NewObligationCtxt(infcx)
	cause := infer.DummyCause()
	for _, p := range preds {
		ocx.RegisterObligation(infer.NewObligation(cause, env, OcxNormalize(ocx, cause, env, p)))
	}
	return len(ocx.TryEvaluateObligations()) > 0
}

// InstantiateAndCheckImpossiblePredicates instantiates the predicates of
// def (plus the trait ref for trait items) with args and checks the
// monomorphic ones with [ImpossiblePredicates] (rustc
// instantiate_and_check_impossible_clauses).
func InstantiateAndCheckImpossiblePredicates(tcx *middle.Ctxt, def base.DefId, args ty.GenericArgs) bool {
	var preds []*ty.Predicate
	for _, sp := range tcx.PredicatesOf(def).Instantiate(tcx, args) {
		preds = append(preds, sp.Pred)
	}
	if trait, ok := tcx.TraitOfAssoc(def); ok {
		preds = append(preds, ty.TraitRefFromAssoc(tcx, trait, args).ToPredicate())
	}
	out := preds[:0]
	for _, p := range preds {
		if !p.HasParam() {
			out = append(out, p)
		}
	}
	return ImpossiblePredicates(tcx, out)
}

// ImpossibleAssociatedItemRaw reports whether the where clauses of trait
// item traitItem that only mention the trait's parameters cannot hold for
// impl (rustc is_impossible_associated_item).
func ImpossibleAssociatedItemRaw(tcx *middle.Ctxt, impl, traitItem base.DefId) bool {
	generics := tcx.GenericsOf(traitItem)
	infcx := coherenceInfcx(tcx)
	defer infcx.Release()
	env := ty.EmptyParamEnv
	freshArgs := infcx.FreshArgsForItem(tcx.DefSpan(impl), impl)
	tr, _ := tcx.ImplTraitRef(impl)
	implTraitRef := ty.Instantiate(tr, freshArgs)
	ocx := NewObligationCtxt(infcx)
	for _, sp := range tcx.PredicatesOf(traitItem).Predicates {
		if referencesOwnGenerics(sp.Pred, generics) {
			continue
		}
		ocx.RegisterObligation(infer.NewObligation(infer.DummyCauseWithSpan(sp.Span), env, ty.Instantiate(sp.Pred, implTraitRef.Args)))
	}
	return len(ocx.TryEvaluateObligations()) > 0
}

// referencesOwnGenerics reports whether p mentions a parameter declared by
// the item itself rather than its parent trait (rustc
// ReferencesOnlyParentGenerics, inverted).
func referencesOwnGenerics(p *ty.Predicate, g *ty.Generics) bool {
	v := &ownParamVisitor{parentCount: uint32(g.ParentCount)}
	return p.VisitWith(v)
}

type ownParamVisitor struct{ parentCount uint32 }

func (v *ownParamVisitor) VisitTy(t *ty.Ty) bool {
	if t.Kind() == ty.Param {
		return t.ParamTy().Index >= v.parentCount
	}
	if !t.HasParam() {
		return false
	}
	return ty.SuperVisitTy(v, t)
}

func (v *ownParamVisitor) VisitConst(c *ty.Const) bool {
	if c.Kind() == ty.ConstParam {
		return c.ParamConst().Index >= v.parentCount
	}
	if !c.HasParam() {
		return false
	}
	return ty.SuperVisitConst(v, c)
}

// NormalizeParamEnvOrErrorInView elaborates and normalizes a param env on
// behalf of an item of the crate of view (rustc
// normalize_param_env_or_error).
func NormalizeParamEnvOrErrorInView(tcx *middle.Ctxt, unnormalized ty.ParamEnv, view ty.CrateView) ty.ParamEnv {
	var preds []*ty.Predicate
	cn := &constNormalizer{tcx: tcx, view: view}
	for _, c := range unnormalized.CallerBounds.Slice() {
		preds = append(preds, c.FoldWith(cn))
	}
	clauses := middle.Elaborate(tcx, preds)
	elaborated := ty.NewParamEnv(clauses...)
	if elaborated.Flags()&ty.HasAlias == 0 {
		return elaborated
	}
	return ty.NewParamEnv(doNormalizeClauses(tcx, view, elaborated, clauses)...)
}

// constNormalizer evaluates anonymous constants in where clauses (the
// ConstNormalizer of normalize_param_env_or_error).
type constNormalizer struct {
	tcx  *middle.Ctxt
	view ty.CrateView
}

func (c *constNormalizer) FoldTy(t *ty.Ty) *ty.Ty {
	if t.Flags()&ty.HasCtProjection == 0 {
		return t
	}
	return ty.SuperFoldTy(c, t)
}

func (c *constNormalizer) FoldConst(k *ty.Const) *ty.Const {
	if k.Kind() == ty.ConstUnevaluated {
		// With generic_const_exprs the where clauses hold generic const
		// expressions evaluated in their own param env, which would cycle
		// back here; rustc leaves them alone.
		if gceInView(c.tcx, c.view) {
			return k
		}
		switch c.tcx.DefKind(k.Unevaluated().Def) {
		case base.DefAnonConst, base.DefInlineConst:
			infcx := NonBodyAnalysisInfcx(c.tcx, c.view)
			r := evaluateConst(infcx, k, ty.EmptyParamEnv)
			infcx.Release()
			return r
		}
		return k
	}
	return ty.SuperFoldConst(c, k)
}

func doNormalizeClauses(tcx *middle.Ctxt, view ty.CrateView, env ty.ParamEnv, clauses []*ty.Predicate) []*ty.Predicate {
	infcx := NonBodyAnalysisInfcx(tcx, view)
	defer infcx.Release()
	ocx := NewObligationCtxt(infcx)
	cause := infer.DummyCause()
	out := make([]*ty.Predicate, len(clauses))
	for i, c := range clauses {
		out[i] = OcxNormalize(ocx, cause, env, c)
	}
	if errs := ocx.EvaluateObligationsErrorOnAmbiguity(); len(errs) > 0 {
		for i, c := range out {
			out[i] = replaceInferWithError(infcx, c)
		}
		return out
	}
	for i, c := range out {
		r, err := infer.FullyResolve(infcx, c)
		if err != nil {
			r = replaceInferWithError(infcx, c)
		}
		out[i] = r
	}
	return out
}

func replaceInferWithError(infcx *infer.InferCtxt, p *ty.Predicate) *ty.Predicate {
	f := &ty.BottomUpFolder{
		TyOp: func(t *ty.Ty) *ty.Ty {
			t = infcx.ShallowResolve(t)
			if t.IsTyOrNumericInfer() {
				return ty.Types.Error
			}
			return t
		},
		CtOp: func(c *ty.Const) *ty.Const {
			c = infcx.ShallowResolveConst(c)
			if c.Kind() == ty.ConstInfer {
				return ty.ErrorConst
			}
			return c
		},
	}
	return p.FoldWith(f)
}
