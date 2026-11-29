package traits

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Impl overlap (rustc_trait_selection/src/traits/coherence.rs), the part
// the specialization graph needs.

// OverlapMode selects the overlap rules (rustc OverlapMode).
type OverlapMode uint8

const (
	// OverlapStable: implicit negative reasoning only.
	OverlapStable OverlapMode = iota
	// OverlapWithNegative: implicit negative reasoning and negative impls
	// (`#![feature(with_negative_coherence)]`).
	OverlapWithNegative
	// OverlapStrict: negative impls only (`#[rustc_strict_coherence]`).
	OverlapStrict
)

func (m OverlapMode) useNegativeImpl() bool { return m == OverlapStrict || m == OverlapWithNegative }

func (m OverlapMode) useImplicitNegative() bool {
	return m == OverlapStable || m == OverlapWithNegative
}

// ImplHeader is an impl's header instantiated with fresh variables (rustc
// ImplHeader).
type ImplHeader struct {
	ImplDef    base.DefId
	ImplArgs   ty.GenericArgs
	SelfTy     *ty.Ty
	TraitRef   ty.TraitRef
	IsTrait    bool
	Predicates []*ty.Predicate
}

// OverlapResult describes how two impls overlap (rustc OverlapResult).
type OverlapResult struct {
	// Impl is the unified header, resolved.
	Impl ImplHeader
	// OverflowingPredicates are predicates whose evaluation overflowed.
	OverflowingPredicates []*ty.Predicate
}

// OverlappingImpls reports whether two trait impls may apply to the same
// trait ref, and the overlap if so (rustc overlapping_trait_impls).
func OverlappingImpls(tcx *middle.Ctxt, impl1, impl2 base.DefId, mode OverlapMode) (*OverlapResult, bool) {
	a1, _ := tcx.ImplTraitRef(impl1)
	a2, _ := tcx.ImplTraitRef(impl2)
	if !ty.RelateInferInfer.ArgsMayUnify(a1.Args, a2.Args) {
		return nil, false
	}
	return overlap(tcx, impl1, impl2, mode, true)
}

// OverlappingInherentImpls reports whether two inherent impls may apply to
// the same self type (rustc overlapping_inherent_impls).
func OverlappingInherentImpls(tcx *middle.Ctxt, impl1, impl2 base.DefId, mode OverlapMode) (*OverlapResult, bool) {
	return overlap(tcx, impl1, impl2, mode, false)
}

func freshImplHeader(infcx *infer.InferCtxt, impl base.DefId, isTrait bool) ImplHeader {
	tcx := infcx.Tcx()
	args := infcx.FreshArgsForItem(base.Span{}, impl)
	h := ImplHeader{ImplDef: impl, ImplArgs: args, SelfTy: ty.Instantiate(tcx.TypeOf(impl), args), IsTrait: isTrait}
	if isTrait {
		tr, _ := tcx.ImplTraitRef(impl)
		h.TraitRef = ty.Instantiate(tr, args)
	}
	for _, sp := range tcx.PredicatesOf(impl).Instantiate(tcx, args) {
		h.Predicates = append(h.Predicates, sp.Pred)
	}
	return h
}

// coherenceCrateOf is the crate whose coherence check compares impl1 and
// impl2: the later of the two in the topologically sorted crate graph
// (the downstream crate, which sees both impls).
func coherenceCrateOf(impl1, impl2 base.DefId) base.CrateNum {
	return max(impl1.Krate, impl2.Krate)
}

func coherenceInfcx(tcx *middle.Ctxt) *infer.InferCtxt {
	return infer.NewBuilder(tcx).Build(ty.TypingMode{Kind: ty.TypingCoherence, Anchor: base.NoDef})
}

func overlap(tcx *middle.Ctxt, impl1, impl2 base.DefId, mode OverlapMode, isTrait bool) (*OverlapResult, bool) {
	if mode.useNegativeImpl() {
		if implIntersectionHasNegativeObligation(tcx, impl1, impl2, isTrait) ||
			implIntersectionHasNegativeObligation(tcx, impl2, impl1, isTrait) {
			return nil, false
		}
	}
	infcx := coherenceInfcx(tcx)
	defer infcx.Release()
	defer withCoherenceCrate(infcx, coherenceCrateOf(impl1, impl2))()
	env := ty.EmptyParamEnv
	h1 := freshImplHeader(infcx, impl1, isTrait)
	h2 := freshImplHeader(infcx, impl2, isTrait)
	obls, ok := equateImplHeaders(infcx, env, &h1, &h2)
	if !ok {
		return nil, false
	}
	for _, p := range h1.Predicates {
		obls = append(obls, infer.NewObligation(infer.DummyCause(), env, p))
	}
	for _, p := range h2.Predicates {
		obls = append(obls, infer.NewObligation(infer.DummyCause(), env, p))
	}
	var overflowing []*ty.Predicate
	if mode.useImplicitNegative() {
		impossible, of := implIntersectionHasImpossibleObligation(infcx, obls)
		if impossible {
			return nil, false
		}
		overflowing = of
	}
	h := h1
	h.ImplArgs = resolve(infcx, h.ImplArgs)
	h.SelfTy = resolve(infcx, h.SelfTy)
	h.TraitRef = resolve(infcx, h.TraitRef)
	for i, p := range h.Predicates {
		h.Predicates[i] = resolve(infcx, p)
	}
	return &OverlapResult{Impl: h, OverflowingPredicates: overflowing}, true
}

func equateImplHeaders(infcx *infer.InferCtxt, env ty.ParamEnv, a, b *ImplHeader) (PredicateObligations, bool) {
	switch {
	case a.IsTrait && b.IsTrait:
		return eqTraitRefs(infcx, infer.DummyCause(), env, infer.DefineOpaqueTypesYes, a.TraitRef, b.TraitRef)
	case !a.IsTrait && !b.IsTrait:
		return eqTys(infcx, infer.DummyCause(), env, infer.DefineOpaqueTypesYes, a.SelfTy, b.SelfTy)
	}
	base.Bugf("traits: equate_impl_headers given mismatched impl kinds")
	return nil, false
}

// implIntersectionHasImpossibleObligation reports whether some obligation
// of the impls' intersection definitely fails (rustc
// impl_intersection_has_impossible_obligation).
func implIntersectionHasImpossibleObligation(infcx *infer.InferCtxt, obls PredicateObligations) (bool, []*ty.Predicate) {
	for _, o := range obls {
		r, overflow := evaluateObligation(infcx, o)
		if !overflow && !r.MayApply() {
			return true, nil
		}
	}
	ocx := NewObligationCtxt(infcx)
	ocx.RegisterObligations(obls)
	if errs := ocx.TryEvaluateObligations(); len(errs) > 0 {
		for _, e := range errs {
			if e.IsTrueError() {
				return true, nil
			}
		}
	}
	ocx2 := NewObligationCtxt(infcx)
	ocx2.RegisterObligations(ocx.PendingObligations())
	var overflowing []*ty.Predicate
	for _, e := range ocx2.EvaluateObligationsErrorOnAmbiguity() {
		if e.IsTrueError() {
			return true, nil
		}
		if e.Overflow {
			overflowing = append(overflowing, e.Obligation.Predicate)
		}
	}
	return false, overflowing
}

// implIntersectionHasNegativeObligation reports whether a where clause of
// impl2 is negated in the intersection of the impls (rustc
// impl_intersection_has_negative_obligation). Inference variables left by
// the intersection are replaced by fresh rigid types standing for rustc's
// placeholders.
func implIntersectionHasNegativeObligation(tcx *middle.Ctxt, impl1, impl2 base.DefId, isTrait bool) bool {
	infcx := coherenceInfcx(tcx)
	defer infcx.Release()
	h1 := freshImplHeader(infcx, impl1, isTrait)
	h2 := freshImplHeader(infcx, impl2, isTrait)
	if _, ok := equateImplHeaders(infcx, ty.EmptyParamEnv, &h1, &h2); !ok {
		return false
	}
	plugInferWithPlaceholders(infcx, ty.NewArgs(append(append([]ty.GenericArg(nil), h1.ImplArgs.Slice()...), h2.ImplArgs.Slice()...)...))
	args1 := resolve(infcx, h1.ImplArgs)
	if args1.Flags()&ty.HasInfer != 0 {
		base.Bugf("traits: inference variables left after plugging placeholders")
	}
	env := ty.Instantiate(tcx.ParamEnv(impl1), args1)
	var preds []*ty.Predicate
	for _, sp := range tcx.PredicatesOf(impl2).Instantiate(tcx, h2.ImplArgs) {
		preds = append(preds, sp.Pred)
	}
	for _, c := range middle.ElaboratePredicates(tcx, preds).ElaborateSized().Collect() {
		if tryProveNegatedWhereClause(infcx, c, env) {
			return true
		}
	}
	return false
}

// placeholderBase is the parameter index from which plugged placeholders
// are numbered; real generics never get this far.
const placeholderBase = 1 << 24

func plugInferWithPlaceholders(infcx *infer.InferCtxt, args ty.GenericArgs) {
	n := uint32(0)
	var visit func(a ty.GenericArg)
	visit = func(a ty.GenericArg) {
		a = infcx.ShallowResolveArg(a)
		if a.Flags()&ty.HasInfer == 0 {
			return
		}
		if t := a.Ty(); t != nil && t.Kind() == ty.Infer {
			p := ty.NewParam(placeholderBase+n, "!placeholder")
			n++
			if _, ok := eqTys(infcx, infer.DummyCause(), ty.EmptyParamEnv, infer.DefineOpaqueTypesYes, t, p); !ok {
				base.Bugf("traits: plugging a placeholder failed")
			}
			return
		}
		if c := a.Const(); c != nil && c.Kind() == ty.ConstInfer {
			p := ty.NewParamConst(placeholderBase+n, "!placeholder")
			n++
			if _, ok := eqConsts(infcx, infer.DummyCause(), ty.EmptyParamEnv, infer.DefineOpaqueTypesYes, c, p); !ok {
				base.Bugf("traits: plugging a placeholder failed")
			}
			return
		}
		w := ty.NewWalker(a)
		w.Next()
		for {
			c, ok := w.Next()
			if !ok {
				return
			}
			w.SkipCurrentSubtree()
			visit(c)
		}
	}
	for _, a := range args.Slice() {
		visit(a)
	}
}

func tryProveNegatedWhereClause(root *infer.InferCtxt, clause *ty.Predicate, env ty.ParamEnv) bool {
	tp, ok := clause.AsTrait()
	if !ok {
		return false
	}
	tp.Polarity = tp.Polarity.Flip()
	infcx := root.ForkWithTypingMode(ty.TypingMode{Kind: ty.TypingTypeck, Anchor: base.NoDef})
	ocx := NewObligationCtxt(infcx)
	ocx.RegisterObligation(infer.NewObligation(infer.DummyCause(), env, ty.NewTraitPredicate(tp)))
	return len(ocx.EvaluateObligationsErrorOnAmbiguity()) == 0
}
