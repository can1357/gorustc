package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Method lookup: a port of rustc_hir_typeck/src/method/mod.rs. Probing is
// in method_probe.go (probe.rs), confirmation in method_confirm.go
// (confirm.rs). The diagnostic-only entry points (suggest.rs,
// prelude_edition_lints.rs, *_for_diagnostic) are not ported.

// MethodCallee is a resolved method: its def, the args it is instantiated
// with (trait/impl args followed by the method's own) and its
// instantiated, normalized signature (rustc MethodCallee).
type MethodCallee struct {
	DefId base.DefId
	Args  ty.GenericArgs
	Sig   *ty.FnSig
}

// TreatNotYetDefinedOpaques says how operator lookup treats opaque types
// of this body whose hidden type is not known yet. Both behave the same
// under the old trait solver (rustc's AsRigid is new-solver only).
type TreatNotYetDefinedOpaques uint8

const (
	TreatOpaquesAsInfer TreatNotYetDefinedOpaques = iota
	TreatOpaquesAsRigid
)

// lookupMethod resolves and confirms the method call `selfExpr.segment(args)`
// on a receiver of type selfTy, recording the receiver's adjustments
// (rustc lookup_method). The caller records the callee. Valid programs
// always resolve.
func (fcx *FnCtxt) lookupMethod(selfTy *ty.Ty, segment *hir.PathSegment, span base.Span, callExpr, selfExpr *hir.Expr, args []*hir.Expr) MethodCallee {
	scope := probeScope{kind: probeTraitsInScope}
	if only, ok := segment.Res.OptDefId(); ok {
		scope = probeScope{kind: probeSingle, single: only}
	}
	p := fcx.lookupProbe(segment.Ident, selfTy, callExpr, scope)
	res := fcx.confirmMethod(span, selfExpr, callExpr, selfTy, p, segment, args)
	if res.illegalSizedBound {
		base.Bugf("typeck: method `%s` at %v has a `Self: Sized` bound on a trait object", segment.Ident.Name, span)
	}
	return res.callee
}

// lookupProbe probes for the method methodName called on selfTy at
// callExpr (rustc lookup_probe).
func (fcx *FnCtxt) lookupProbe(methodName base.Ident, selfTy *ty.Ty, callExpr *hir.Expr, scope probeScope) *pick {
	p, err := fcx.probeForName(probeModeMethodCall, methodName, selfTy, callExpr.HirId, scope)
	if err != probeOk {
		base.Bugf("typeck: method `%s` on %v at %v: %v", methodName.Name, fcx.resolveVarsIfPossible(selfTy), methodName.Span, err)
	}
	return p
}

// lookupMethodForOperator looks up the method methodName of operator trait
// traitDef for selfTy (and rhs type optRhsTy, nil if none) without probing
// (rustc lookup_method_for_operator); false if the trait does not apply.
// The returned obligations include the trait's where clauses and the
// well-formedness of the signature.
func (fcx *FnCtxt) lookupMethodForOperator(cause infer.ObligationCause, methodName string, traitDef base.DefId, selfTy, optRhsTy *ty.Ty, treat TreatNotYetDefinedOpaques) (infer.InferOk[MethodCallee], bool) {
	tcx := fcx.tcx
	args := ty.ArgsForItem(tcx, traitDef, func(param *ty.GenericParamDef, _ []ty.GenericArg) ty.GenericArg {
		if param.Kind != ty.TypeParamKind {
			base.Bugf("typeck: operator trait %v has a const parameter", traitDef)
		}
		switch {
		case param.Index == 0:
			return ty.TypeArg(selfTy)
		case optRhsTy != nil:
			if param.Index != 1 {
				base.Bugf("typeck: operator trait %v has more than one parameter", traitDef)
			}
			return ty.TypeArg(optRhsTy)
		}
		return fcx.infcx.VarForDef(cause.Span, param)
	})
	obligation := infer.NewObligation(cause, fcx.paramEnv, ty.TraitRef{Def: traitDef, Args: args}.ToPredicate())
	// TreatOpaquesAsRigid is predicate_may_hold under the old solver.
	if !traits.PredicateMayHold(fcx.infcx, obligation) {
		return infer.InferOk[MethodCallee]{}, false
	}

	item := fcx.associatedValue(traitDef, base.Ident{Name: methodName})
	if item == nil {
		base.Bugf("typeck: expected associated item `%s` for operator trait %v", methodName, traitDef)
	}
	def := item.Def
	if !item.IsFn() {
		base.Bugf("typeck: expected `%s` to be an associated function", methodName)
	}

	var obligations infer.PredicateObligations
	n := traits.Normalize(fcx.infcx, obligation.Cause, fcx.paramEnv, tcx.FnSigInstantiated(def, args))
	fnSig := n.Value
	obligations = append(obligations, n.Obligations...)

	// The where clauses include `Self: Trait`, so they register the
	// trait obligation as well. rustc appends the normalization
	// obligations of the clauses after the clauses themselves.
	bounds := tcx.PredicatesOf(def).Instantiate(tcx, args)
	var normObligations infer.PredicateObligations
	obligations = append(obligations, traits.PredicatesForGenerics(
		func(int, base.Span) infer.ObligationCause { return obligation.Cause },
		func(p *ty.Predicate) *ty.Predicate {
			n := traits.Normalize(fcx.infcx, obligation.Cause, fcx.paramEnv, p)
			normObligations = append(normObligations, n.Obligations...)
			return n.Value
		},
		fcx.paramEnv, bounds)...)
	obligations = append(obligations, normObligations...)

	for _, t := range fnSig.InputsAndOutput().Slice() {
		obligations = append(obligations, infer.NewObligation(obligation.Cause, fcx.paramEnv, ty.NewWellFormed(ty.TypeArg(t).Term())))
	}
	return infer.InferOk[MethodCallee]{Value: MethodCallee{DefId: def, Args: args, Sig: fnSig}, Obligations: obligations}, true
}

// resolveFullyQualifiedCall resolves the associated item `<selfTy>::name`
// of a type-relative value path: an enum variant constructor first, then
// a probe in path mode (rustc resolve_fully_qualified_call). It records
// nothing; the caller writes the resolution.
func (fcx *FnCtxt) resolveFullyQualifiedCall(span base.Span, name base.Ident, selfTy *ty.Ty, selfTySpan base.Span, exprId hir.HirId) (hir.DefKind, base.DefId) {
	tcx := fcx.tcx
	var structVariant base.DefId
	hasStructVariant := false
	if selfTy.Kind() == ty.Adt && selfTy.AdtDef().IsEnum() {
		adt := selfTy.AdtDef()
		for i := range adt.Variants {
			v := &adt.Variants[i]
			if !fcx.hygienicEq(name, v.Def, v.Name, adt.Did) {
				continue
			}
			if v.HasCtor {
				return hirDefKind(tcx, v.CtorDef), v.CtorDef
			}
			structVariant, hasStructVariant = v.Def, true
			break
		}
	}

	p, err := fcx.probeForName(probeModePath, name, selfTy, exprId, probeScope{kind: probeTraitsInScope})
	if err != probeOk {
		if hasStructVariant {
			// rustc falls back to the variant (reported later).
			return hir.Kind(base.DefVariant), structVariant
		}
		base.Bugf("typeck: no associated item `%s` for %v at %v: %v", name.Name, fcx.resolveVarsIfPossible(selfTy), span, err)
	}
	return hir.Kind(p.item.Kind.DefKind()), p.item.Def
}

// associatedValue finds the value-namespace item named ident defined in
// the impl or trait def (rustc associated_value, hygienic).
func (fcx *FnCtxt) associatedValue(def base.DefId, ident base.Ident) *ty.AssocItem {
	for _, it := range fcx.tcx.AssociatedItems(def).FilterByNameUnhygienic(ident.Name) {
		if it.Namespace() == base.ValueNS && fcx.hygienicEq(ident, it.Def, it.Name, def) {
			return it
		}
	}
	return nil
}

// hygienicEq compares the use-site identifier use with the definition def
// named name whose parent is parent (rustc TyCtxt::hygienic_eq). When the
// use site carries no macros-2.0 marks and def was written directly in
// source, def's identifier has no marks either and the names decide; this
// avoids lowering def's HIR to get its identifier.
func (fcx *FnCtxt) hygienicEq(use base.Ident, def base.DefId, name string, parent base.DefId) bool {
	if use.Name != name {
		return false
	}
	tcx := fcx.tcx
	if use.Span.Ctxt.NormalizeToMacros20() == base.RootCtxt && tcx.ExpnThatDefined(def).IsRoot() {
		return true
	}
	expn := tcx.ExpnThatDefined(parent)
	sp, ok := tcx.DefIdentSpan(def)
	if !ok {
		sp = tcx.DefSpan(def)
	}
	return use.HygienicEq(base.Ident{Name: name, Span: sp}, expn)
}
