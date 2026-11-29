package tyutil

import (
	"math"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Dyn compatibility (rustc_trait_selection/src/traits/dyn_compatibility.rs),
// reduced to booleans: gorustc never reports the violations.

func init() {
	providers = append(providers, func() {
		middle.IsDynCompatibleQuery.Provide(isDynCompatible)
		middle.GenericsRequireSizedSelfQuery.Provide(genericsRequireSizedSelf)
		middle.IsVtableSafeMethodQuery.Provide(isVtableSafeMethod)
	})
}

// isDynCompatible reports whether trait and its supertraits have no
// dyn-compatibility violation (rustc is_dyn_compatible).
func isDynCompatible(tcx *middle.Ctxt, trait base.DefId) bool {
	for _, d := range tcx.SupertraitDefIds(trait) {
		if traitHasViolation(tcx, d) {
			return false
		}
	}
	return true
}

// traitHasViolation is rustc dyn_compatibility_violations_for_trait
// reduced to "is there one". Supertrait bounds with non-lifetime binders
// and `const` supertraits cannot be expressed in ty.
func traitHasViolation(tcx *middle.Ctxt, trait base.DefId) bool {
	for _, it := range tcx.AssociatedItems(trait).InDefinitionOrder() {
		if assocItemHasViolation(tcx, trait, it) {
			return true
		}
	}
	if tcx.GenericsRequireSizedSelf(trait) || tcx.TraitDef(trait).ForceDynIncompatible {
		return true
	}
	// Self in supertrait or where clause arguments.
	for _, sp := range tcx.PredicatesOf(trait).Predicates {
		if predicateReferencesSelf(tcx, trait, sp.Pred, false) {
			return true
		}
	}
	// Self in associated type bounds (GATs with `Self: Sized` exempt).
	for _, it := range tcx.AssociatedItems(trait).InDefinitionOrder() {
		if !it.IsType() || tcx.GenericsRequireSizedSelf(it.Def) {
			continue
		}
		for _, sp := range tcx.ExplicitItemBounds(it.Def) {
			if predicateReferencesSelf(tcx, trait, sp.Pred, true) {
				return true
			}
		}
	}
	return false
}

// predicateReferencesSelf reports whether a clause mentions Self outside
// its self type (rustc predicate_references_self).
func predicateReferencesSelf(tcx *middle.Ctxt, trait base.DefId, p *ty.Predicate, allowSelfProjections bool) bool {
	v := newIllegalSelfVisitor(tcx, trait, allowSelfProjections)
	switch p.Kind() {
	case ty.PredTrait:
		return argsReferenceSelf(v, p.Trait().TraitRef.Args.Slice()[1:])
	case ty.PredProjection:
		return argsReferenceSelf(v, p.Projection().Alias.Args.Slice()[1:])
	case ty.PredConstArgHasType:
		_, t := p.ConstArgHasType()
		return t.VisitWith(v)
	}
	return false
}

func argsReferenceSelf(v *illegalSelfVisitor, args []ty.GenericArg) bool {
	for _, a := range args {
		if a.VisitWith(v) {
			return true
		}
	}
	return false
}

// genericsRequireSizedSelf reports whether def's where clauses, elaborated,
// contain `Self: Sized` (rustc generics_require_sized_self).
func genericsRequireSizedSelf(tcx *middle.Ctxt, def base.DefId) bool {
	sized, ok := tcx.LangItem(middle.LangItemSized)
	if !ok {
		return false
	}
	var preds []*ty.Predicate
	for _, sp := range tcx.PredicatesOf(def).InstantiateIdentity(tcx) {
		preds = append(preds, sp.Pred)
	}
	for _, p := range middle.Elaborate(tcx, preds) {
		if tp, ok := p.AsTrait(); ok && tp.Def() == sized && isSelfParam(tp.SelfTy()) {
			return true
		}
	}
	return false
}

func isSelfParam(t *ty.Ty) bool { return t.Kind() == ty.Param && t.ParamTy().Index == 0 }

// assocItemHasViolation is rustc dyn_compatibility_violations_for_assoc_item
// reduced to "is there one".
func assocItemHasViolation(tcx *middle.Ctxt, trait base.DefId, it *ty.AssocItem) bool {
	// `final` items and items requiring `Self: Sized` are exempt.
	if tcx.Defaultness(it.Def).IsFinal() || tcx.GenericsRequireSizedSelf(it.Def) {
		return false
	}
	switch it.Kind {
	case ty.AssocConst:
		if tcx.FeatureEnabled(trait.Krate, "gca_min_const_items") {
			base.Unsupportedf(tcx.DefSpan(it.Def), "associated consts in dyn-compatible traits (feature gca_min_const_items)")
		}
		return true
	case ty.AssocFn:
		return methodHasVirtualCallViolation(tcx, trait, it)
	}
	// Generic associated types; RPITIT types are checked on their fns.
	return !it.IsImplTraitInTrait() && !tcx.GenericsOf(it.Def).IsOwnEmpty()
}

// isVtableSafeMethod reports whether a trait method can be called on a
// trait object (rustc is_vtable_safe_method).
func isVtableSafeMethod(tcx *middle.Ctxt, method base.DefId) bool {
	if tcx.GenericsRequireSizedSelf(method) {
		return false
	}
	return !methodHasVirtualCallViolation(tcx, tcx.Parent(method), tcx.AssociatedItem(method))
}

// methodHasVirtualCallViolation reports whether method cannot be called on
// a trait object (rustc virtual_call_violations_for_method non-empty).
func methodHasVirtualCallViolation(tcx *middle.Ctxt, trait base.DefId, method *ty.AssocItem) bool {
	if !method.IsMethod() {
		return true
	}
	sig := tcx.FnSig(method.Def)
	v := newIllegalSelfVisitor(tcx, trait, true)
	for _, in := range sig.Inputs()[1:] {
		if in.VisitWith(v) {
			return true
		}
	}
	if sig.Output().VisitWith(v) {
		return true
	}
	if tcx.Asyncness(method.Def) || referencesImplTraitInTrait(tcx, sig.Output()) {
		return true
	}
	if sig.CVariadic() {
		return true
	}
	// Generic methods cannot be monomorphized behind a vtable.
	if types, consts := tcx.GenericsOf(method.Def).OwnCounts(); types > 0 || consts > 0 {
		return true
	}
	// `self: Self` is allowed as a special case.
	if recv := sig.Input(0); !isSelfParam(recv) && !receiverIsDispatchable(tcx, method, recv) {
		return true
	}
	for _, sp := range tcx.PredicatesOf(method.Def).Predicates {
		// `where Self: AutoTrait` is fine: auto traits are only
		// implemented by trait objects that name them.
		if tp, ok := sp.Pred.AsTrait(); ok && tp.Polarity == ty.Positive && isSelfParam(tp.SelfTy()) && tcx.TraitIsAuto(tp.Def()) {
			continue
		}
		if sp.Pred.VisitWith(v) {
			return true
		}
	}
	return false
}

// referencesImplTraitInTrait reports whether t mentions an RPITIT
// projection (rustc IllegalRpititVisitor).
func referencesImplTraitInTrait(tcx *middle.Ctxt, t *ty.Ty) bool {
	for a := range t.Walk() {
		if x := a.Ty(); x != nil && x.Kind() == ty.Alias && x.AliasKind() == ty.Projection && isImplTraitInTrait(tcx, x.DefId()) {
			return true
		}
	}
	return false
}

func isImplTraitInTrait(tcx *middle.Ctxt, def base.DefId) bool {
	return tcx.DefKind(def) == base.DefAssocTy && tcx.AssociatedItem(def).IsImplTraitInTrait()
}

// receiverIsDispatchable reports whether method's receiver type can be
// dispatched on when Self is a trait object: with a fresh parameter U such
// that `Self: Unsize<U>` and `U: Trait`, the receiver must implement
// `DispatchFromDyn<Receiver[Self => U]>` (rustc receiver_is_dispatchable).
func receiverIsDispatchable(tcx *middle.Ctxt, method *ty.AssocItem, recv *ty.Ty) bool {
	if recv.HasError() {
		return false
	}
	unsize, ok1 := tcx.LangItem(middle.LangItemUnsize)
	dfd, ok2 := tcx.LangItem(middle.LangItemDispatchFromDyn)
	if !ok1 || !ok2 {
		return false
	}
	if recv.Kind() == ty.Ref && isSelfParam(recv.Elem()) {
		// `&Self` and `&mut Self`: `&T: DispatchFromDyn<&U>` holds for
		// every `T: Unsize<U>` (core's impl), so skip the solver.
		return true
	}
	u := ty.NewParam(math.MaxUint32, "RustaceansAreAwesome")
	withSelf := func(def base.DefId) ty.GenericArgs {
		return ty.ArgsForItem(tcx, def, func(p *ty.GenericParamDef, _ []ty.GenericArg) ty.GenericArg {
			if p.Index == 0 {
				return ty.TypeArg(u)
			}
			return p.ToArg()
		})
	}
	unsizedRecv := ty.Instantiate(recv, withSelf(method.Def))

	var clauses []*ty.Predicate
	for _, sp := range tcx.PredicatesOf(method.Def).InstantiateIdentity(tcx) {
		clauses = append(clauses, sp.Pred)
	}
	clauses = append(clauses, ty.NewTraitRef(unsize, ty.TypeArg(ty.Types.SelfParam), ty.TypeArg(u)).ToPredicate())
	trait := tcx.Parent(method.Def)
	targs := withSelf(trait)
	clauses = append(clauses, ty.TraitRef{Def: trait, Args: targs}.ToPredicate())
	traitPreds := tcx.PredicatesOf(trait)
	for _, sp := range traitPreds.Instantiate(tcx, targs) {
		if sp.Pred.Kind() == ty.PredTrait {
			clauses = append(clauses, sp.Pred)
		}
	}
	for _, sp := range traitPreds.InstantiateIdentity(tcx) {
		pp, ok := sp.Pred.AsProjection()
		if !ok || !argsMention(pp.Alias.Args, ty.Types.SelfParam) {
			continue
		}
		clauses = append(clauses, ty.Instantiate(sp.Pred, targs))
	}
	metaSized := tcx.RequireLangItem(middle.LangItemMetaSized, base.Span{})
	clauses = append(clauses, ty.NewTraitRef(metaSized, ty.TypeArg(u)).ToPredicate())

	penv := traits.NormalizeParamEnvOrErrorInView(tcx, ty.NewParamEnv(clauses...), ty.ViewOf(trait))
	env := ty.NonBodyAnalysisEnv(trait, penv)
	pred := ty.NewTraitRef(dfd, ty.TypeArg(recv), ty.TypeArg(unsizedRecv)).ToPredicate()
	return tcx.PredicateMustHold(env, pred)
}

func argsMention(args ty.GenericArgs, t *ty.Ty) bool {
	for _, a := range args.Slice() {
		if x := a.Ty(); x != nil {
			for b := range x.Walk() {
				if b.Ty() == t {
					return true
				}
			}
		}
	}
	return false
}

// illegalSelfVisitor finds references to Self that cannot be expressed in
// a trait object type: anything but projections of the trait's own
// supertraits, whose values the object type records (rustc
// IllegalSelfTypeVisitor). Visiting returns true on the first illegal
// reference.
type illegalSelfVisitor struct {
	tcx         *middle.Ctxt
	trait       base.DefId
	allowProj   bool
	supertraits []ty.TraitRef
	haveSupers  bool
}

func newIllegalSelfVisitor(tcx *middle.Ctxt, trait base.DefId, allowProj bool) *illegalSelfVisitor {
	return &illegalSelfVisitor{tcx: tcx, trait: trait, allowProj: allowProj}
}

func (v *illegalSelfVisitor) isSupertraitOfCurrentTrait(tr ty.TraitRef) bool {
	if !v.haveSupers {
		v.supertraits = v.tcx.Supertraits(ty.IdentityTraitRef(v.tcx, v.trait))
		v.haveSupers = true
	}
	for _, s := range v.supertraits {
		if s == tr {
			return true
		}
	}
	return false
}

func (v *illegalSelfVisitor) VisitTy(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Param:
		return isSelfParam(t)
	case ty.Alias:
		if t.AliasKind() == ty.Projection {
			if isImplTraitInTrait(v.tcx, t.DefId()) {
				// Denied separately.
				return false
			}
			if v.allowProj && v.isSupertraitOfCurrentTrait(t.Alias().TraitRef(v.tcx)) {
				return false
			}
		}
	}
	return ty.SuperVisitTy(v, t)
}

func (v *illegalSelfVisitor) VisitConst(c *ty.Const) bool { return ty.SuperVisitConst(v, c) }
