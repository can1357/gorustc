package traits

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_trait_selection/src/traits/normalize.rs and
// query/normalize.rs.

// Normalize normalizes v in env, returning the normalized value and the
// obligations it depends on (rustc At::normalize).
func Normalize[T ty.Foldable[T]](infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, v T) Normalized[T] {
	if v.Flags()&ty.HasInfer != 0 {
		v = resolve(infcx, v)
	}
	if !needsNormalization(infcx, v.Flags()) {
		return Normalized[T]{Value: v}
	}
	s := NewSelectionContext(infcx)
	var obls PredicateObligations
	r := normalizeWithDepthTo(s, env, cause, 0, v, &obls)
	return Normalized[T]{Value: r, Obligations: obls}
}

// NormalizeWithDepth is rustc normalize_with_depth.
func NormalizeWithDepth[T ty.Foldable[T]](s *SelectionContext, env ty.ParamEnv, cause ObligationCause, depth int, v T) Normalized[T] {
	var obls PredicateObligations
	r := normalizeWithDepthTo(s, env, cause, depth, v, &obls)
	return Normalized[T]{Value: r, Obligations: obls}
}

// NormalizeWithDepthTo is rustc normalize_with_depth_to.
func NormalizeWithDepthTo[T ty.Foldable[T]](s *SelectionContext, env ty.ParamEnv, cause ObligationCause, depth int, v T, obls *PredicateObligations) T {
	return normalizeWithDepthTo(s, env, cause, depth, v, obls)
}

func normalizeWithDepthTo[T ty.Foldable[T]](s *SelectionContext, env ty.ParamEnv, cause ObligationCause, depth int, v T, obls *PredicateObligations) T {
	if v.Flags()&ty.HasInfer != 0 {
		v = resolve(s.infcx, v)
	}
	if !needsNormalization(s.infcx, v.Flags()) {
		return v
	}
	if p, ok := any(v).(*ty.Predicate); ok && !predicateAllowsNormalization(p) {
		return v
	}
	n := &assocTypeNormalizer{s: s, env: env, cause: cause, depth: depth, obligations: obls}
	return v.FoldWith(n)
}

// predicateAllowsNormalization is rustc allow_normalization: well-formed
// predicates are not normalized.
func predicateAllowsNormalization(p *ty.Predicate) bool { return p.Kind() != ty.PredWellFormed }

// needsNormalization reports whether flags contain something the current
// typing mode normalizes: opaque types only after analysis (rustc
// needs_normalization).
func needsNormalization(infcx *infer.InferCtxt, f ty.TypeFlags) bool {
	flags := ty.HasAlias
	switch infcx.TypingMode().Kind {
	case ty.TypingTypeck, ty.TypingPostTypeck, ty.TypingCoherence:
		flags &^= ty.HasTyOpaque
	}
	return f&flags != 0
}

// assocTypeNormalizer replaces projections, free and inherent aliases,
// revealed opaque types and evaluable constants by their values (rustc
// AssocTypeNormalizer).
type assocTypeNormalizer struct {
	s           *SelectionContext
	env         ty.ParamEnv
	cause       ObligationCause
	obligations *PredicateObligations
	depth       int
}

func (n *assocTypeNormalizer) FoldTy(t *ty.Ty) *ty.Ty {
	if !needsNormalization(n.s.infcx, t.Flags()) {
		return t
	}
	if t.Kind() != ty.Alias {
		return ty.SuperFoldTy(n, t)
	}
	a := t.Alias()
	switch a.Kind {
	case ty.Opaque:
		switch n.s.typingMode().Kind {
		case ty.TypingPostAnalysis, ty.TypingCodegen:
			if !withinRecursionLimit(n.depth) {
				base.Unsupportedf(n.cause.Span, "overflow normalizing the opaque type %v", t)
			}
			args := a.Args.FoldWith(n)
			concrete := ty.Instantiate(n.s.tcx.TypeOf(a.Def), args)
			n.depth++
			r := n.FoldTy(concrete)
			n.depth--
			return r
		}
		return ty.SuperFoldTy(n, t)
	case ty.Projection:
		return n.normalizeTraitProjection(a.ToTerm()).Ty()
	case ty.Inherent:
		return n.normalizeInherentProjection(a.ToTerm()).Ty()
	}
	return n.normalizeFreeAlias(a.ToTerm()).Ty()
}

func (n *assocTypeNormalizer) normalizeTraitProjection(alias ty.AliasTerm) ty.Term {
	alias = alias.FoldWith(n)
	return normalizeProjectionTerm(n.s, n.env, alias, n.cause, n.depth, n.obligations)
}

func (n *assocTypeNormalizer) normalizeInherentProjection(alias ty.AliasTerm) ty.Term {
	alias = alias.FoldWith(n)
	return NormalizeInherentProjection(n.s, n.env, alias, n.cause, n.depth, n.obligations)
}

func (n *assocTypeNormalizer) normalizeFreeAlias(alias ty.AliasTerm) ty.Term {
	tcx := n.s.tcx
	if !withinRecursionLimit(n.depth) {
		base.Unsupportedf(n.cause.Span, "overflow expanding the type alias %v (recursive type alias?)", alias.ToTerm())
	}
	for _, sp := range tcx.PredicatesOf(alias.Def).InstantiateOwn(alias.Args) {
		c := n.cause
		c.Code = &infer.ObligationCauseCode{Kind: infer.CauseWhereClause, Def: alias.Def, Span: sp.Span, Parent: n.cause.Code}
		*n.obligations = append(*n.obligations, infer.NewObligation(c, n.env, sp.Pred))
	}
	n.depth++
	defer func() { n.depth-- }()
	if !alias.Kind.IsType() {
		base.Unsupportedf(n.cause.Span, "normalizing free consts in the type system (min_generic_const_args)")
	}
	return ty.TypeTerm(ty.Instantiate(tcx.TypeOf(alias.Def), alias.Args).FoldWith(n))
}

func (n *assocTypeNormalizer) FoldConst(c *ty.Const) *ty.Const {
	if !needsNormalization(n.s.infcx, c.Flags()) || gceInView(n.s.tcx, n.s.view()) {
		return c
	}
	if c.Kind() != ty.ConstUnevaluated {
		return ty.SuperFoldConst(n, c)
	}
	switch n.s.tcx.DefKind(c.Unevaluated().Def) {
	case base.DefAnonConst, base.DefInlineConst:
		c = ty.SuperFoldConst(n, c)
		c = evaluateConst(n.s.infcx, c, n.env)
	default:
		base.Unsupportedf(n.cause.Span, "normalizing a constant item or associated constant used directly in the type system (min_generic_const_args): %v", c)
	}
	return ty.SuperFoldConst(n, c)
}

// QueryNormalize fully normalizes v, failing (ok=false) if normalization
// is ambiguous or produces unprovable obligations (rustc
// At::query_normalize; the canonical normalize_canonicalized_* queries
// run in place on the same inference context).
func QueryNormalize[T ty.Foldable[T]](infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, v T) (Normalized[T], bool) {
	if !needsNormalization(infcx, v.Flags()) {
		return Normalized[T]{Value: v}, true
	}
	if p, ok := any(v).(*ty.Predicate); ok && !predicateAllowsNormalization(p) {
		return Normalized[T]{Value: v}, true
	}
	q := &queryNormalizer{infcx: infcx, cause: cause, env: env, cache: map[*ty.Ty]*ty.Ty{}}
	r := v.FoldWith(q)
	if q.failed {
		return Normalized[T]{}, false
	}
	return Normalized[T]{Value: r, Obligations: q.obligations}, true
}

type queryNormalizer struct {
	infcx       *infer.InferCtxt
	cause       ObligationCause
	env         ty.ParamEnv
	obligations PredicateObligations
	cache       map[*ty.Ty]*ty.Ty
	anonDepth   int
	failed      bool
}

func (q *queryNormalizer) FoldTy(t *ty.Ty) *ty.Ty {
	if q.failed || !needsNormalization(q.infcx, t.Flags()) {
		return t
	}
	if r, ok := q.cache[t]; ok {
		return r
	}
	var res *ty.Ty
	if t.Kind() != ty.Alias {
		res = ty.SuperFoldTy(q, t)
	} else {
		a := t.Alias()
		switch a.Kind {
		case ty.Opaque:
			switch q.infcx.TypingMode().Kind {
			case ty.TypingPostAnalysis, ty.TypingCodegen:
				args := a.Args.FoldWith(q)
				if !withinRecursionLimit(q.anonDepth) {
					return ty.Types.Error
				}
				concrete := ty.Instantiate(q.infcx.Tcx().TypeOf(a.Def), args)
				q.anonDepth++
				if concrete == t {
					concrete = ty.Types.Error
				}
				res = q.FoldTy(concrete)
				q.anonDepth--
			default:
				res = ty.SuperFoldTy(q, t)
			}
		default:
			term, ok := q.tryFoldFreeOrAssoc(a.ToTerm())
			if !ok {
				q.failed = true
				return t
			}
			res = term.Ty()
		}
	}
	q.cache[t] = res
	return res
}

func (q *queryNormalizer) FoldConst(c *ty.Const) *ty.Const {
	if q.failed || !needsNormalization(q.infcx, c.Flags()) {
		return c
	}
	if c.Kind() != ty.ConstUnevaluated {
		return ty.SuperFoldConst(q, c)
	}
	switch q.infcx.Tcx().DefKind(c.Unevaluated().Def) {
	case base.DefAnonConst, base.DefInlineConst:
		c = evaluateConst(q.infcx, c, q.env)
	default:
		base.Unsupportedf(q.cause.Span, "normalizing a constant item or associated constant used directly in the type system (min_generic_const_args): %v", c)
	}
	return ty.SuperFoldConst(q, c)
}

// tryFoldFreeOrAssoc normalizes one alias completely (rustc
// try_fold_free_or_assoc with the normalize_canonicalized_projection /
// free_alias / inherent_projection queries inlined).
func (q *queryNormalizer) tryFoldFreeOrAssoc(alias ty.AliasTerm) (ty.Term, bool) {
	alias = alias.FoldWith(q)
	if q.failed {
		return ty.Term{}, false
	}
	infcx := q.infcx
	tcx := infcx.Tcx()
	ocx := NewObligationCtxt(infcx)
	var normalized ty.Term
	switch alias.Kind {
	case ty.ProjectionTy, ty.ProjectionConst:
		s := NewSelectionContext(infcx)
		var obls PredicateObligations
		normalized = normalizeProjectionTerm(s, q.env, alias, q.cause, 0, &obls)
		ocx.RegisterObligations(obls)
	case ty.FreeTy, ty.FreeConst:
		for _, sp := range tcx.PredicatesOf(alias.Def).InstantiateOwn(alias.Args) {
			ocx.RegisterObligation(infer.NewObligation(q.cause, q.env, sp.Pred))
		}
		if !alias.Kind.IsType() {
			base.Unsupportedf(q.cause.Span, "normalizing free consts in the type system (min_generic_const_args)")
		}
		normalized = ty.TypeTerm(ty.Instantiate(tcx.TypeOf(alias.Def), alias.Args))
	case ty.InherentTy, ty.InherentConst:
		s := NewSelectionContext(infcx)
		var obls PredicateObligations
		normalized = NormalizeInherentProjection(s, q.env, alias, q.cause, 0, &obls)
		ocx.RegisterObligations(obls)
	default:
		base.Bugf("traits: query normalizing unexpected alias kind %d", alias.Kind)
	}
	if errs := ocx.EvaluateObligationsErrorOnAmbiguity(); len(errs) > 0 {
		for _, e := range errs {
			if e.Code == CodeAmbiguity && e.Overflow {
				reportOverflow(e.Obligation)
			}
		}
		return ty.Term{}, false
	}
	normalized = resolve(infcx, normalized)
	if !alias.Kind.IsType() || normalized.Flags()&ty.HasCtProjection != 0 || alias.Kind == ty.FreeTy {
		if normalized != alias.ToTerm() {
			normalized = normalized.FoldWith(q)
		}
	}
	return normalized, !q.failed
}

// DeeplyNormalize normalizes v and solves all resulting obligations,
// failing with the errors if they do not hold (rustc
// At::deeply_normalize). The engine must have no pending obligations.
func DeeplyNormalize[T ty.Foldable[T]](infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, v T, engine *FulfillmentContext) (T, []*FulfillmentError) {
	if engine.HasPendingObligations() {
		base.Bugf("traits: deeply_normalize called with pending obligations")
	}
	n := Normalize(infcx, cause, env, v)
	engine.RegisterPredicateObligations(infcx, n.Obligations)
	errs := engine.EvaluateObligationsErrorOnAmbiguity(infcx)
	r := resolve(infcx, n.Value)
	if len(errs) > 0 {
		engine.CollectRemainingErrors(infcx)
		return r, errs
	}
	return r, nil
}

// StructurallyNormalizeTerm normalizes the outermost alias of t,
// registering the obligations in engine and failing with the errors of
// evaluating them (rustc structurally_normalize_term, old solver).
func StructurallyNormalizeTerm(infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, t ty.Term, engine *FulfillmentContext) (ty.Term, []*FulfillmentError) {
	if isInferTerm(t) {
		base.Bugf("traits: structurally_normalize_term: should have resolved vars before calling")
	}
	n := Normalize(infcx, cause, env, t)
	engine.RegisterPredicateObligations(infcx, n.Obligations)
	return n.Value, nil
}

// StructurallyNormalizeTy is [StructurallyNormalizeTerm] for types.
func StructurallyNormalizeTy(infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, t *ty.Ty, engine *FulfillmentContext) (*ty.Ty, []*FulfillmentError) {
	r, errs := StructurallyNormalizeTerm(infcx, cause, env, ty.TypeTerm(t), engine)
	if errs != nil {
		return nil, errs
	}
	return r.Ty(), nil
}

// StructurallyNormalizeConst is [StructurallyNormalizeTerm] for consts.
func StructurallyNormalizeConst(infcx *infer.InferCtxt, cause ObligationCause, env ty.ParamEnv, c *ty.Const, engine *FulfillmentContext) (*ty.Const, []*FulfillmentError) {
	r, errs := StructurallyNormalizeTerm(infcx, cause, env, ty.ConstTerm(c), engine)
	if errs != nil {
		return nil, errs
	}
	return r.Const(), nil
}

// tryNormalizeAfterErasingRegions is the provider body of
// try_normalize_generic_arg_after_erasing_regions.
func tryNormalizeAfterErasingRegions(tcx *middle.Ctxt, in middle.ArgInput) middle.NormalizeResult {
	infcx, env := NewInferCtxt(tcx, in.Env), in.Env.ParamEnv
	defer infcx.Release()
	n, ok := QueryNormalize(infcx, infer.DummyCause(), env, in.Arg)
	if !ok {
		return middle.NormalizeResult{}
	}
	if len(n.Obligations) > 0 {
		base.Bugf("traits: normalizing %v in %v left obligations %v", in.Arg, in.Env, n.Obligations[0].Predicate)
	}
	r := resolve(infcx, n.Value)
	if r.Flags()&ty.HasInfer != 0 {
		return middle.NormalizeResult{}
	}
	return middle.NormalizeResult{Arg: r, OK: true}
}

// gceInView reports whether the crate analysed in view enables
// generic_const_exprs (rustc's `tcx.features().generic_const_exprs()`,
// the local crate's features): constants are then left unnormalized, as
// generic const expressions are unified structurally. Whole-program
// (post-analysis) normalization always evaluates.
func gceInView(tcx *middle.Ctxt, view ty.CrateView) bool {
	c, ok := view.Crate()
	return ok && tcx.FeatureEnabled(c, "generic_const_exprs")
}
