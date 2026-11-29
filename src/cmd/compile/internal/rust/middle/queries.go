package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// Queries over ty data. Each is declared with rustc's query name; results
// keyed by an item are in terms of that item's own generics (rustc's
// EarlyBinder): instantiate them with ty.Instantiate. Providers are
// registered by the stages (collect, resolve, traits, ...).

// TraitAssocName names an associated item of a trait by name.
type TraitAssocName struct {
	Trait base.DefId
	Name  string
}

// TypeParamPredicatesKey asks for the bounds on a type parameter that are
// in scope in an item and mention an associated item name.
type TypeParamPredicatesKey struct {
	Item  base.DefId
	Param base.DefId
	Name  string
}

// SizedTraitKind distinguishes `Sized` and `MetaSized` (rustc
// SizedTraitKind).
type SizedTraitKind uint8

const (
	SizedTrait SizedTraitKind = iota
	MetaSizedTrait
)

// SizednessKey asks for the sizedness constraint of an ADT.
type SizednessKey struct {
	Adt  base.DefId
	Kind SizedTraitKind
}

var (
	// VisibilityQuery: the visibility of a definition (rustc visibility).
	VisibilityQuery = NewQuery[base.DefId, ty.Visibility]("visibility")
	// GenericsOfQuery: the generic parameters of an item (rustc
	// generics_of).
	GenericsOfQuery = NewQuery[base.DefId, *ty.Generics]("generics_of")
	// PredicatesOfQuery: the where clauses of an item including implied
	// ones, parents linked through Parent (rustc clauses_of, formerly
	// predicates_of).
	PredicatesOfQuery = NewQuery[base.DefId, *ty.GenericPredicates]("predicates_of")
	// ExplicitPredicatesOfQuery: the explicitly written where clauses
	// (rustc explicit_clauses_of / explicit_predicates_of).
	ExplicitPredicatesOfQuery = NewQuery[base.DefId, *ty.GenericPredicates]("explicit_predicates_of")
	// ExplicitSuperPredicatesOfQuery: a trait's `Self: Bound` supertrait
	// bounds (rustc explicit_super_clauses_of).
	ExplicitSuperPredicatesOfQuery = NewQuery[base.DefId, []ty.SpannedPredicate]("explicit_super_predicates_of")
	// ExplicitImpliedPredicatesOfQuery: the super bounds plus bounds on
	// associated types of Self in the trait's where clauses (rustc
	// explicit_implied_clauses_of).
	ExplicitImpliedPredicatesOfQuery = NewQuery[base.DefId, []ty.SpannedPredicate]("explicit_implied_predicates_of")
	// ExplicitSupertraitsContainingAssocItemQuery: the supertrait bounds of
	// a trait whose traits define an associated item with the name (rustc
	// explicit_supertraits_containing_assoc_item).
	ExplicitSupertraitsContainingAssocItemQuery = NewQuery[TraitAssocName, []ty.SpannedPredicate]("explicit_supertraits_containing_assoc_item")
	// TypeParamPredicatesQuery: bounds on a type parameter mentioning an
	// associated item name, for resolving `T::Assoc` (rustc
	// type_param_clauses).
	TypeParamPredicatesQuery = NewQuery[TypeParamPredicatesKey, []ty.SpannedPredicate]("type_param_predicates")
	// ExplicitItemBoundsQuery: the bounds of an associated type or opaque
	// type as written (rustc explicit_item_bounds).
	ExplicitItemBoundsQuery = NewQuery[base.DefId, []ty.SpannedPredicate]("explicit_item_bounds")
	// ExplicitItemSelfBoundsQuery: the subset of explicit item bounds on
	// the item itself (rustc explicit_item_self_bounds).
	ExplicitItemSelfBoundsQuery = NewQuery[base.DefId, []ty.SpannedPredicate]("explicit_item_self_bounds")
	// ItemBoundsQuery: elaborated item bounds (rustc item_bounds).
	ItemBoundsQuery = NewQuery[base.DefId, ty.Clauses]("item_bounds")
	// ItemSelfBoundsQuery: elaborated bounds on the item itself (rustc
	// item_self_bounds).
	ItemSelfBoundsQuery = NewQuery[base.DefId, ty.Clauses]("item_self_bounds")
	// ItemNonSelfBoundsQuery: item bounds not on the item itself (rustc
	// item_non_self_bounds).
	ItemNonSelfBoundsQuery = NewQuery[base.DefId, ty.Clauses]("item_non_self_bounds")
	// TypeOfQuery: the type of an item, field, impl self type, type alias
	// or type parameter default (rustc type_of).
	TypeOfQuery = NewQuery[base.DefId, *ty.Ty]("type_of")
	// ConstParamDefaultQuery: the default of a const parameter (rustc
	// const_param_default).
	ConstParamDefaultQuery = NewQuery[base.DefId, *ty.Const]("const_param_default")
	// FnSigQuery: the signature of a fn item, method, constructor or
	// closure-like (rustc fn_sig).
	FnSigQuery = NewQuery[base.DefId, *ty.FnSig]("fn_sig")
	// AdtDefQuery: the definition of a struct, enum or union (rustc
	// adt_def).
	AdtDefQuery = NewQuery[base.DefId, *ty.AdtDef]("adt_def")
	// AdtDestructorQuery: the Drop impl of an ADT, nil if none (rustc
	// adt_destructor).
	AdtDestructorQuery = NewQuery[base.DefId, *ty.Destructor]("adt_destructor")
	// AdtSizednessConstraintQuery: the type that must be Sized/MetaSized
	// for the ADT to be, nil if none (rustc adt_sizedness_constraint).
	AdtSizednessConstraintQuery = NewQuery[SizednessKey, *ty.Ty]("adt_sizedness_constraint")
	// TraitDefQuery: the definition of a trait or trait alias (rustc
	// trait_def).
	TraitDefQuery = NewQuery[base.DefId, *ty.TraitDef]("trait_def")
	// ImplTraitHeaderQuery: the header of a trait impl; nil for inherent
	// impls (rustc impl_trait_header).
	ImplTraitHeaderQuery = NewQuery[base.DefId, *ty.ImplTraitHeader]("impl_trait_header")
	// ConstnessQuery: whether a fn, impl or trait is const (rustc
	// constness).
	ConstnessQuery = NewQuery[base.DefId, ty.Constness]("constness")
	// AsyncnessQuery: whether a fn is `async` (rustc asyncness).
	AsyncnessQuery = NewQuery[base.DefId, bool]("asyncness")
	// CoroutineKindQuery: the coroutine kind of a closure-like def; the
	// zero value for plain closures (rustc coroutine_kind).
	CoroutineKindQuery = NewQuery[base.DefId, ty.CoroutineKind]("coroutine_kind")
	// CoroutineForClosureQuery: the coroutine returned by a
	// coroutine-closure (rustc coroutine_for_closure).
	CoroutineForClosureQuery = NewQuery[base.DefId, base.DefId]("coroutine_for_closure")
	// CoroutineByMoveBodyDefIdQuery: the synthetic by-move body of a
	// coroutine returned by a coroutine-closure (rustc
	// coroutine_by_move_body_def_id).
	CoroutineByMoveBodyDefIdQuery = NewQuery[base.DefId, base.DefId]("coroutine_by_move_body_def_id")
	// AssociatedItemDefIdsQuery: the associated items of a trait or impl
	// in definition order (rustc associated_item_def_ids).
	AssociatedItemDefIdsQuery = NewQuery[base.DefId, []base.DefId]("associated_item_def_ids")
	// AssociatedItemQuery: an associated item (rustc associated_item).
	AssociatedItemQuery = NewQuery[base.DefId, *ty.AssocItem]("associated_item")
	// AssociatedItemsQuery: the associated items of a trait or impl (rustc
	// associated_items).
	AssociatedItemsQuery = NewQuery[base.DefId, *ty.AssocItems]("associated_items")
	// ImplItemImplementorIdsQuery: for a trait impl, trait item -> impl
	// item (rustc impl_item_implementor_ids).
	ImplItemImplementorIdsQuery = NewQuery[base.DefId, map[base.DefId]base.DefId]("impl_item_implementor_ids")
	// AssociatedTypesForImplTraitsInTraitOrImplQuery: for a trait or
	// impl, fn -> synthesized RPITIT associated types (rustc
	// associated_types_for_impl_traits_in_trait_or_impl).
	AssociatedTypesForImplTraitsInTraitOrImplQuery = NewQuery[base.DefId, map[base.DefId][]base.DefId]("associated_types_for_impl_traits_in_trait_or_impl")
	// InherentImplsQuery: the inherent impls of an ADT, foreign type or
	// trait object principal (rustc inherent_impls).
	InherentImplsQuery = NewQuery[base.DefId, []base.DefId]("inherent_impls")
	// IncoherentImplsQuery: `#[rustc_allow_incoherent_impl]` inherent
	// impls for a simplified type, over all crates (rustc
	// incoherent_impls).
	IncoherentImplsQuery = NewQuery[ty.SimplifiedType, []base.DefId]("incoherent_impls")
	// TraitImplsOfQuery: all impls of a trait over all crates (rustc
	// trait_impls_of).
	TraitImplsOfQuery = NewQuery[base.DefId, *ty.TraitImpls]("trait_impls_of")
	// TraitsInCrateQuery: the traits defined in a crate (rustc traits).
	TraitsInCrateQuery = NewQuery[base.CrateNum, []base.DefId]("traits")
	// TraitImplsInCrateQuery: the trait impls defined in a crate (rustc
	// trait_impls_in_crate).
	TraitImplsInCrateQuery = NewQuery[base.CrateNum, []base.DefId]("trait_impls_in_crate")
	// ParamEnvQuery: the param env of an item (rustc param_env).
	ParamEnvQuery = NewQuery[base.DefId, ty.ParamEnv]("param_env")
	// IntrinsicQuery: the intrinsic a fn is, nil if not an intrinsic
	// (rustc intrinsic_raw).
	IntrinsicQuery = NewQuery[base.DefId, *ty.IntrinsicDef]("intrinsic_raw")
	// DefaultnessQuery: whether an associated item or impl is `default`,
	// or a trait item has a default (rustc defaultness).
	DefaultnessQuery = NewQuery[base.DefId, ty.Defaultness]("defaultness")
	// IsDynCompatibleQuery: whether a trait is dyn-compatible (rustc
	// is_dyn_compatible).
	IsDynCompatibleQuery = NewQuery[base.DefId, bool]("is_dyn_compatible")
	// SpecializesQuery: whether impl [0] specializes impl [1] (rustc
	// specializes).
	SpecializesQuery = NewQuery[[2]base.DefId, bool]("specializes")
)

// Visibility returns the visibility of def.
func (tcx *Ctxt) Visibility(def base.DefId) ty.Visibility { return VisibilityQuery.Get(tcx, def) }

// GenericsOf returns the generics of def.
func (tcx *Ctxt) GenericsOf(def base.DefId) *ty.Generics { return GenericsOfQuery.Get(tcx, def) }

// PredicatesOf returns the predicates of def (rustc clauses_of).
func (tcx *Ctxt) PredicatesOf(def base.DefId) *ty.GenericPredicates {
	return PredicatesOfQuery.Get(tcx, def)
}

// ExplicitPredicatesOf returns the explicit predicates of def.
func (tcx *Ctxt) ExplicitPredicatesOf(def base.DefId) *ty.GenericPredicates {
	return ExplicitPredicatesOfQuery.Get(tcx, def)
}

// ExplicitSuperPredicatesOf returns the supertrait bounds of trait def.
func (tcx *Ctxt) ExplicitSuperPredicatesOf(def base.DefId) []ty.SpannedPredicate {
	return ExplicitSuperPredicatesOfQuery.Get(tcx, def)
}

// ExplicitImpliedPredicatesOf returns the implied bounds of trait def.
func (tcx *Ctxt) ExplicitImpliedPredicatesOf(def base.DefId) []ty.SpannedPredicate {
	return ExplicitImpliedPredicatesOfQuery.Get(tcx, def)
}

// ExplicitSupertraitsContainingAssocItem returns the supertrait bounds of
// trait that lead to an associated item named name.
func (tcx *Ctxt) ExplicitSupertraitsContainingAssocItem(trait base.DefId, name string) []ty.SpannedPredicate {
	return ExplicitSupertraitsContainingAssocItemQuery.Get(tcx, TraitAssocName{trait, name})
}

// TypeParamPredicates returns the bounds on param in scope in item that
// mention an associated item named name.
func (tcx *Ctxt) TypeParamPredicates(item, param base.DefId, name string) []ty.SpannedPredicate {
	return TypeParamPredicatesQuery.Get(tcx, TypeParamPredicatesKey{item, param, name})
}

// ExplicitItemBounds returns the written bounds of an associated or opaque
// type.
func (tcx *Ctxt) ExplicitItemBounds(def base.DefId) []ty.SpannedPredicate {
	return ExplicitItemBoundsQuery.Get(tcx, def)
}

// ExplicitItemSelfBounds returns the written bounds on the item itself.
func (tcx *Ctxt) ExplicitItemSelfBounds(def base.DefId) []ty.SpannedPredicate {
	return ExplicitItemSelfBoundsQuery.Get(tcx, def)
}

// ItemBounds returns the elaborated item bounds.
func (tcx *Ctxt) ItemBounds(def base.DefId) ty.Clauses { return ItemBoundsQuery.Get(tcx, def) }

// ItemSelfBounds returns the elaborated bounds on the item itself.
func (tcx *Ctxt) ItemSelfBounds(def base.DefId) ty.Clauses { return ItemSelfBoundsQuery.Get(tcx, def) }

// ItemNonSelfBounds returns the elaborated item bounds not on the item.
func (tcx *Ctxt) ItemNonSelfBounds(def base.DefId) ty.Clauses {
	return ItemNonSelfBoundsQuery.Get(tcx, def)
}

// TypeOf returns the type of def.
func (tcx *Ctxt) TypeOf(def base.DefId) *ty.Ty { return TypeOfQuery.Get(tcx, def) }

// ConstParamDefault returns the default of const parameter def.
func (tcx *Ctxt) ConstParamDefault(def base.DefId) *ty.Const {
	return ConstParamDefaultQuery.Get(tcx, def)
}

// FnSig returns the signature of def.
func (tcx *Ctxt) FnSig(def base.DefId) *ty.FnSig { return FnSigQuery.Get(tcx, def) }

// AdtDef returns the ADT definition of def.
func (tcx *Ctxt) AdtDef(def base.DefId) *ty.AdtDef { return AdtDefQuery.Get(tcx, def) }

// AdtDestructor returns the Drop impl method of ADT def, if any.
func (tcx *Ctxt) AdtDestructor(def base.DefId) *ty.Destructor {
	return AdtDestructorQuery.Get(tcx, def)
}

// AdtSizednessConstraint returns the type that must satisfy kind for the
// ADT to, or nil.
func (tcx *Ctxt) AdtSizednessConstraint(def base.DefId, kind SizedTraitKind) *ty.Ty {
	return AdtSizednessConstraintQuery.Get(tcx, SizednessKey{def, kind})
}

// TraitDef returns the definition of trait def.
func (tcx *Ctxt) TraitDef(def base.DefId) *ty.TraitDef { return TraitDefQuery.Get(tcx, def) }

// ImplTraitHeader returns the header of a trait impl, or nil for an
// inherent impl.
func (tcx *Ctxt) ImplTraitHeader(impl base.DefId) *ty.ImplTraitHeader {
	return ImplTraitHeaderQuery.Get(tcx, impl)
}

// ImplTraitRef returns the trait ref of a trait impl (rustc
// impl_opt_trait_ref).
func (tcx *Ctxt) ImplTraitRef(impl base.DefId) (ty.TraitRef, bool) {
	if h := tcx.ImplTraitHeader(impl); h != nil {
		return h.TraitRef, true
	}
	return ty.TraitRef{}, false
}

// ImplPolarity returns the polarity of an impl (positive for inherent
// impls).
func (tcx *Ctxt) ImplPolarity(impl base.DefId) ty.ImplPolarity {
	if h := tcx.ImplTraitHeader(impl); h != nil {
		return h.Polarity
	}
	return ty.ImplPositive
}

// ImplSubject returns what impl is for: its trait ref or its self type
// (rustc impl_subject).
func (tcx *Ctxt) ImplSubject(impl base.DefId) ty.ImplSubject {
	if tr, ok := tcx.ImplTraitRef(impl); ok {
		return ty.ImplSubject{IsTrait: true, TraitRef: tr}
	}
	return ty.ImplSubject{SelfTy: tcx.TypeOf(impl)}
}

// Constness returns whether def is const.
func (tcx *Ctxt) Constness(def base.DefId) ty.Constness { return ConstnessQuery.Get(tcx, def) }

// IsConstFn reports whether def is a const fn: a tuple constructor, or a
// fn, method or closure declared const (rustc is_const_fn).
func (tcx *Ctxt) IsConstFn(def base.DefId) bool {
	d := tcx.DefData(def)
	switch d.Kind {
	case base.DefCtor:
		return d.CtorKind == base.CtorFn
	case base.DefFn, base.DefAssocFn, base.DefClosure:
		return tcx.Constness(def) == ty.ConstnessConst
	}
	return false
}

// Asyncness reports whether fn def is async.
func (tcx *Ctxt) Asyncness(def base.DefId) bool { return AsyncnessQuery.Get(tcx, def) }

// CoroutineKind returns the coroutine kind of def (zero for non-coroutines).
func (tcx *Ctxt) CoroutineKind(def base.DefId) ty.CoroutineKind {
	switch tcx.DefKind(def) {
	case base.DefClosure, base.DefSyntheticCoroutineBody:
		return CoroutineKindQuery.Get(tcx, def)
	}
	return ty.CoroutineKind{}
}

// IsCoroutine reports whether def is a coroutine (not a plain closure).
func (tcx *Ctxt) IsCoroutine(def base.DefId) bool { return tcx.CoroutineKind(def).IsCoroutine() }

// CoroutineForClosure returns the coroutine of coroutine-closure def.
func (tcx *Ctxt) CoroutineForClosure(def base.DefId) base.DefId {
	return CoroutineForClosureQuery.Get(tcx, def)
}

// CoroutineByMoveBodyDefId returns the by-move body of coroutine def.
func (tcx *Ctxt) CoroutineByMoveBodyDefId(def base.DefId) base.DefId {
	return CoroutineByMoveBodyDefIdQuery.Get(tcx, def)
}

// AssociatedItemDefIds returns the associated items of a trait or impl.
func (tcx *Ctxt) AssociatedItemDefIds(def base.DefId) []base.DefId {
	return AssociatedItemDefIdsQuery.Get(tcx, def)
}

// AssociatedItem returns the associated item def.
func (tcx *Ctxt) AssociatedItem(def base.DefId) *ty.AssocItem {
	return AssociatedItemQuery.Get(tcx, def)
}

// OptAssociatedItem returns the associated item def if def is one.
func (tcx *Ctxt) OptAssociatedItem(def base.DefId) (*ty.AssocItem, bool) {
	if !tcx.IsAssoc(def) {
		return nil, false
	}
	return tcx.AssociatedItem(def), true
}

// AssociatedItems returns the associated items of a trait or impl.
func (tcx *Ctxt) AssociatedItems(def base.DefId) *ty.AssocItems {
	return AssociatedItemsQuery.Get(tcx, def)
}

// ImplItemImplementorIds returns trait item -> impl item for a trait impl.
func (tcx *Ctxt) ImplItemImplementorIds(impl base.DefId) map[base.DefId]base.DefId {
	return ImplItemImplementorIdsQuery.Get(tcx, impl)
}

// AssociatedTypesForImplTraitsInTraitOrImpl returns fn -> RPITIT types for
// a trait or impl.
func (tcx *Ctxt) AssociatedTypesForImplTraitsInTraitOrImpl(def base.DefId) map[base.DefId][]base.DefId {
	return AssociatedTypesForImplTraitsInTraitOrImplQuery.Get(tcx, def)
}

// InherentImpls returns the inherent impls of def.
func (tcx *Ctxt) InherentImpls(def base.DefId) []base.DefId { return InherentImplsQuery.Get(tcx, def) }

// IncoherentImpls returns the incoherent inherent impls for st.
func (tcx *Ctxt) IncoherentImpls(st ty.SimplifiedType) []base.DefId {
	if tcx.g.depsOn {
		tcx.recordAllCrateTables(CrateTableIncoherentImpls)
	}
	return IncoherentImplsQuery.Get(tcx, st)
}

// TraitImplsOf returns all impls of trait.
//
// With dependency recording on, the impl set of trait in every crate is
// recorded (absence included).
func (tcx *Ctxt) TraitImplsOf(trait base.DefId) *ty.TraitImpls {
	if tcx.g.depsOn {
		tcx.recordTraitImpls(trait)
	}
	return TraitImplsOfQuery.Get(tcx, trait)
}

// ForEachRelevantImpl calls f for each impl of trait that may apply to
// selfTy, stopping when f returns false (rustc for_each_relevant_impl).
func (tcx *Ctxt) ForEachRelevantImpl(trait base.DefId, selfTy *ty.Ty, f func(impl base.DefId) bool) {
	tcx.TraitImplsOf(trait).ForEachRelevantImpl(selfTy, f)
}

// AllImpls returns every impl of trait, blanket impls first (rustc
// all_impls).
func (tcx *Ctxt) AllImpls(trait base.DefId) []base.DefId {
	ti := tcx.TraitImplsOf(trait)
	out := append([]base.DefId(nil), ti.BlanketImpls...)
	for _, g := range ti.NonBlanket {
		out = append(out, g.Impls...)
	}
	return out
}

// TraitsInCrate returns the traits defined in crate c.
func (tcx *Ctxt) TraitsInCrate(c base.CrateNum) []base.DefId { return TraitsInCrateQuery.Get(tcx, c) }

// TraitImplsInCrate returns the trait impls defined in crate c.
func (tcx *Ctxt) TraitImplsInCrate(c base.CrateNum) []base.DefId {
	return TraitImplsInCrateQuery.Get(tcx, c)
}

// ParamEnv returns the param env of def.
func (tcx *Ctxt) ParamEnv(def base.DefId) ty.ParamEnv { return ParamEnvQuery.Get(tcx, def) }

// Intrinsic returns the intrinsic def is, or nil (rustc intrinsic).
func (tcx *Ctxt) Intrinsic(def base.DefId) *ty.IntrinsicDef {
	switch tcx.DefKind(def) {
	case base.DefFn, base.DefAssocFn:
		return IntrinsicQuery.Get(tcx, def)
	}
	return nil
}

// IsIntrinsic reports whether def is the intrinsic named name.
func (tcx *Ctxt) IsIntrinsic(def base.DefId, name string) bool {
	i := tcx.Intrinsic(def)
	return i != nil && i.Name == name
}

// Defaultness returns the defaultness of def.
func (tcx *Ctxt) Defaultness(def base.DefId) ty.Defaultness { return DefaultnessQuery.Get(tcx, def) }

// IsDynCompatible reports whether trait is dyn-compatible.
func (tcx *Ctxt) IsDynCompatible(trait base.DefId) bool { return IsDynCompatibleQuery.Get(tcx, trait) }

// Specializes reports whether impl a specializes impl b.
func (tcx *Ctxt) Specializes(a, b base.DefId) bool {
	return SpecializesQuery.Get(tcx, [2]base.DefId{a, b})
}

// TraitIsAuto reports whether trait is an auto trait (rustc trait_is_auto).
func (tcx *Ctxt) TraitIsAuto(trait base.DefId) bool { return tcx.TraitDef(trait).HasAutoImpl }

// TraitIsCoinductive reports whether trait is coinductive.
func (tcx *Ctxt) TraitIsCoinductive(trait base.DefId) bool { return tcx.TraitDef(trait).IsCoinductive }

// TraitIsAlias reports whether def is a trait alias.
func (tcx *Ctxt) TraitIsAlias(def base.DefId) bool { return tcx.DefKind(def) == base.DefTraitAlias }

// ParamDefault returns the default of a generic parameter in terms of its
// item's generics (rustc GenericParamDef::default_value).
func (tcx *Ctxt) ParamDefault(p *ty.GenericParamDef) (ty.GenericArg, bool) {
	return p.DefaultValue(tcx)
}

// IdentityArgs returns the identity arguments of def.
func (tcx *Ctxt) IdentityArgs(def base.DefId) ty.GenericArgs { return ty.IdentityArgs(tcx, def) }

// TypeOfInstantiated returns type_of(def) instantiated with args.
func (tcx *Ctxt) TypeOfInstantiated(def base.DefId, args ty.GenericArgs) *ty.Ty {
	return ty.Instantiate(tcx.TypeOf(def), args)
}

// FnSigInstantiated returns fn_sig(def) instantiated with args.
func (tcx *Ctxt) FnSigInstantiated(def base.DefId, args ty.GenericArgs) *ty.FnSig {
	return ty.Instantiate(tcx.FnSig(def), args)
}

// TypeName returns std::any::type_name of t.
func (tcx *Ctxt) TypeName(t *ty.Ty) string { return ty.TypeName(tcx, t) }

// TyString formats t as rustc's Display (`ty.to_string()`): trimmed
// paths, as in -Zunpretty=hir,typed and diagnostics.
func (tcx *Ctxt) TyString(t *ty.Ty) string { return ty.Display(tcx, t) }

// TyDebugString formats t as rustc's Display under with_no_trimmed_paths
// (MIR local declarations, `{:?}` of types): `std::vec::Vec<i32>`.
func (tcx *Ctxt) TyDebugString(t *ty.Ty) string { return ty.Print(tcx, t) }

// InstanceString formats an instance as rustc's Display (trimmed paths).
func (tcx *Ctxt) InstanceString(i ty.Instance) string { return ty.DisplayStyle.Instance(tcx, i) }

var _ ty.PrintEnv = (*Ctxt)(nil)
var _ ty.PredicatesEnv = (*Ctxt)(nil)
var _ ty.AutoTraitEnv = (*Ctxt)(nil)

// NewGenericAdt returns the lang item ADT item applied to t, filling the
// remaining parameters with their defaults (rustc Ty::new_generic_adt).
func (tcx *Ctxt) NewGenericAdt(item LangItem, t *ty.Ty) *ty.Ty {
	def := tcx.RequireLangItem(item, base.Span{})
	args := ty.ArgsForItem(tcx, def, func(p *ty.GenericParamDef, prev []ty.GenericArg) ty.GenericArg {
		if p.Index == 0 {
			return ty.TypeArg(t)
		}
		d, ok := p.DefaultValue(tcx)
		if !ok {
			base.Bugf("middle: NewGenericAdt: parameter %s of %v has no default", p.Name, item)
		}
		return ty.Instantiate(d, ty.NewArgs(prev...))
	})
	return ty.NewAdt(tcx.AdtDef(def), args)
}

// NewBox returns `Box<t>` with the default allocator (rustc Ty::new_box).
func (tcx *Ctxt) NewBox(t *ty.Ty) *ty.Ty { return tcx.NewGenericAdt(LangItemOwnedBox, t) }
