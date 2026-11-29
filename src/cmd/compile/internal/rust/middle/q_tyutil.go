package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// Queries provided by package tyutil: instance resolution, the
// specialization graph, vtable layout, dyn compatibility, drop glue
// analysis, impossible predicates, sizedness and inhabitedness (ports of
// rustc_ty_utils and the corresponding parts of rustc_trait_selection and
// rustc_middle). The Ty- and Instance-level helpers built on them live in
// q_tyutil_*.go.

// InstanceInput is an item with arguments and the typing env to resolve
// it in (rustc PseudoCanonicalInput<(DefId, GenericArgs)>).
type InstanceInput struct {
	Env  ty.TypingEnv
	Def  base.DefId
	Args ty.GenericArgs
}

// ResolveInstanceResult is the value of resolve_instance_raw: Instance
// when OK (rustc Ok(Some(instance))); OK is false when the instance cannot
// be determined yet (rustc Ok(None)), e.g. a trait method called on a type
// parameter.
type ResolveInstanceResult struct {
	Instance ty.Instance
	OK       bool
}

// DefArgs is an item with generic arguments (rustc (DefId, GenericArgs)).
type DefArgs struct {
	Def  base.DefId
	Args ty.GenericArgs
}

// VtableSlot is the value of supertrait_vtable_slot: the index of the
// supertrait's vtable pointer when OK; !OK means the source vtable can be
// reused as is (rustc None).
type VtableSlot struct {
	Slot int
	OK   bool
}

// AdtDropTys is the value of adt_drop_tys and its variants: the types
// (in terms of the ADT's generics) whose drop glue the ADT's drop glue
// depends on, or AlwaysRequiresDrop (rustc Err(AlwaysRequiresDrop)).
type AdtDropTys struct {
	Tys                []*ty.Ty
	AlwaysRequiresDrop bool
}

// AsyncDestructor describes the `AsyncDrop` impl of an ADT (rustc
// AsyncDestructor).
type AsyncDestructor struct {
	// ImplDid is the `impl AsyncDrop for Adt`.
	ImplDid base.DefId
}

var (
	// ResolveInstanceRawQuery: the instance that runs for an item with
	// arguments (rustc resolve_instance_raw).
	ResolveInstanceRawQuery = NewQuery[InstanceInput, ResolveInstanceResult]("resolve_instance_raw")
	// SpecializationGraphOfQuery: the specialization graph of a trait
	// over the impls of all crates (rustc specialization_graph_of).
	SpecializationGraphOfQuery = NewQuery[base.DefId, *SpecializationGraph]("specialization_graph_of")
	// ImplParentQuery: the impl a trait impl specializes, base.NoDef for
	// specialization roots (rustc impl_parent; computed per impl, without
	// building the trait's whole graph).
	ImplParentQuery = NewQuery[base.DefId, base.DefId]("impl_parent")
	// OwnExistentialVtableEntriesQuery: the methods of a trait (not its
	// supertraits) that get a vtable slot, in definition order (rustc
	// own_existential_vtable_entries).
	OwnExistentialVtableEntriesQuery = NewQuery[base.DefId, []base.DefId]("own_existential_vtable_entries")
	// VtableEntriesQuery: the vtable layout of a monomorphic trait ref
	// with a concrete self type (rustc vtable_entries).
	VtableEntriesQuery = NewQuery[ty.TraitRef, []VtblEntry]("vtable_entries")
	// FirstMethodVtableSlotQuery: for `dyn Sub: Super`, the first slot of
	// Super's methods in Sub's vtable (rustc first_method_vtable_slot).
	FirstMethodVtableSlotQuery = NewQuery[ty.TraitRef, int]("first_method_vtable_slot")
	// SupertraitVtableSlotQuery: for (dyn Sub, dyn Super), the slot of
	// Super's vtable pointer in Sub's vtable (rustc supertrait_vtable_slot).
	SupertraitVtableSlotQuery = NewQuery[[2]*ty.Ty, VtableSlot]("supertrait_vtable_slot")
	// GenericsRequireSizedSelfQuery: whether an item's where clauses
	// imply `Self: Sized` (rustc generics_require_sized_self).
	GenericsRequireSizedSelfQuery = NewQuery[base.DefId, bool]("generics_require_sized_self")
	// IsVtableSafeMethodQuery: whether a trait method can be called on a
	// trait object (rustc is_vtable_safe_method, memoized per method).
	IsVtableSafeMethodQuery = NewQuery[base.DefId, bool]("is_vtable_safe_method")
	// InstantiateAndCheckImpossibleClausesQuery: whether the where
	// clauses of an item instantiated with args cannot hold (rustc
	// instantiate_and_check_impossible_clauses).
	InstantiateAndCheckImpossibleClausesQuery = NewQuery[DefArgs, bool]("instantiate_and_check_impossible_clauses")
	// ImpossibleClausesQuery: whether some of the monomorphic clauses,
	// normalized in the fully monomorphized env, definitely do not hold
	// (rustc traits::impossible_clauses; ambiguity does not count).
	ImpossibleClausesQuery = NewQuery[ty.Clauses, bool]("impossible_clauses")
	// IsImpossibleAssociatedItemQuery: whether trait item [1] can never
	// be referenced through impl [0] (rustc is_impossible_associated_item).
	IsImpossibleAssociatedItemQuery = NewQuery[[2]base.DefId, bool]("is_impossible_associated_item")
	// NeedsDropRawQuery: whether a type has drop glue (rustc
	// needs_drop_raw); use [Ctxt.NeedsDrop].
	NeedsDropRawQuery = NewQuery[TyInput, bool]("needs_drop_raw")
	// NeedsAsyncDropRawQuery: whether a type has async drop glue (rustc
	// needs_async_drop_raw); use [Ctxt.NeedsAsyncDrop].
	NeedsAsyncDropRawQuery = NewQuery[TyInput, bool]("needs_async_drop_raw")
	// HasSignificantDropRawQuery: whether a type has a drop that is not
	// marked `#[rustc_insignificant_dtor]` (rustc has_significant_drop_raw);
	// use [Ctxt.HasSignificantDrop].
	HasSignificantDropRawQuery = NewQuery[TyInput, bool]("has_significant_drop_raw")
	// AdtDropTysQuery: the drop components of an ADT (rustc adt_drop_tys).
	AdtDropTysQuery = NewQuery[base.DefId, AdtDropTys]("adt_drop_tys")
	// AdtAsyncDropTysQuery: the async drop components of an ADT (rustc
	// adt_async_drop_tys).
	AdtAsyncDropTysQuery = NewQuery[base.DefId, AdtDropTys]("adt_async_drop_tys")
	// AdtSignificantDropTysQuery: the significant drop components of an
	// ADT (rustc adt_significant_drop_tys).
	AdtSignificantDropTysQuery = NewQuery[base.DefId, AdtDropTys]("adt_significant_drop_tys")
	// AdtAsyncDestructorQuery: the AsyncDrop impl of an ADT, nil if none
	// (rustc adt_async_destructor).
	AdtAsyncDestructorQuery = NewQuery[base.DefId, *AsyncDestructor]("adt_async_destructor")
	// UnsizingParamsForAdtQuery: per generic parameter of a struct,
	// whether only its last field mentions it (rustc
	// unsizing_params_for_adt).
	UnsizingParamsForAdtQuery = NewQuery[base.DefId, []bool]("unsizing_params_for_adt")
	// ImplSelfIsGuaranteedUnsizedQuery: whether the self type of a trait
	// impl has a str, slice or dyn tail (rustc
	// impl_self_is_guaranteed_unsized).
	ImplSelfIsGuaranteedUnsizedQuery = NewQuery[base.DefId, bool]("impl_self_is_guaranteed_unsized")
	// InhabitedPredicateForDefQuery: the inhabitedness of a struct, enum
	// or variant in terms of its generics (rustc
	// inhabited_predicate_for_def).
	InhabitedPredicateForDefQuery = NewQuery[base.DefId, *InhabitedPredicate]("inhabited_predicate_for_def")
	// InhabitedPredicateTypeQuery: the inhabitedness of an ADT, array or
	// tuple type (rustc inhabited_predicate_type); use
	// [Ctxt.InhabitedPredicate].
	InhabitedPredicateTypeQuery = NewQuery[*ty.Ty, *InhabitedPredicate]("inhabited_predicate_type")
	// IsOpsemInhabitedAdtCachedQuery: opsem inhabitedness of an ADT type
	// (rustc is_opsem_inhabited_adt_cached); use [Ctxt.IsOpsemInhabited].
	IsOpsemInhabitedAdtCachedQuery = NewQuery[TyInput, bool]("is_opsem_inhabited_adt_cached")
)

// ---- Specialization graph (rustc_middle::traits::specialization_graph) ----

// SpecNode is a node of a specialization graph: an impl, or the trait
// itself (the root), either of which can provide item definitions (rustc
// specialization_graph::Node).
type SpecNode struct {
	IsImpl bool
	Def    base.DefId
}

// ImplNode returns the node of impl.
func ImplNode(impl base.DefId) SpecNode { return SpecNode{IsImpl: true, Def: impl} }

// TraitNode returns the root node of trait.
func TraitNode(trait base.DefId) SpecNode { return SpecNode{Def: trait} }

// IsFromTrait reports whether n is the trait node.
func (n SpecNode) IsFromTrait() bool { return !n.IsImpl }

// Item returns the associated item implementing traitItem defined in this
// node; false if the node does not define it (an ancestor may).
func (n SpecNode) Item(tcx *Ctxt, traitItem base.DefId) (*ty.AssocItem, bool) {
	if !n.IsImpl {
		return tcx.AssociatedItem(traitItem), true
	}
	id, ok := tcx.ImplItemImplementorIds(n.Def)[traitItem]
	if !ok {
		return nil, false
	}
	return tcx.AssociatedItem(id), true
}

// SpecializationGraph is the specialization tree of one trait: the trait
// at the root, impls below, an edge from each impl to the impl it
// specializes (rustc specialization_graph::Graph).
type SpecializationGraph struct {
	Trait    base.DefId
	parent   map[base.DefId]base.DefId
	children map[base.DefId]*ty.TraitImpls
}

// NewSpecializationGraph builds a graph from the parent of every impl
// (the trait for roots) and the children of every node, grouped by
// simplified self type. The maps are owned by the graph afterwards.
func NewSpecializationGraph(trait base.DefId, parent map[base.DefId]base.DefId, children map[base.DefId]*ty.TraitImpls) *SpecializationGraph {
	return &SpecializationGraph{Trait: trait, parent: parent, children: children}
}

// Parent returns the parent of impl: the impl it specializes, or the trait
// for specialization roots.
func (g *SpecializationGraph) Parent(impl base.DefId) base.DefId {
	p, ok := g.parent[impl]
	if !ok {
		base.Bugf("middle: impl %v is not in the specialization graph of %v", impl, g.Trait)
	}
	return p
}

// Children returns the impls directly below node (an impl or the trait),
// nil if there are none.
func (g *SpecializationGraph) Children(node base.DefId) *ty.TraitImpls { return g.children[node] }

// SpecializationGraphOf returns the specialization graph of trait.
func (tcx *Ctxt) SpecializationGraphOf(trait base.DefId) *SpecializationGraph {
	return SpecializationGraphOfQuery.Get(tcx, trait)
}

// ImplParent returns the impl that impl specializes; false for
// specialization roots (rustc impl_parent).
func (tcx *Ctxt) ImplParent(impl base.DefId) (base.DefId, bool) {
	p := ImplParentQuery.Get(tcx, impl)
	return p, p.IsValid()
}

// Ancestors walks up the specialization graph from an impl to the trait
// (rustc specialization_graph::Ancestors).
type Ancestors struct {
	trait base.DefId
	cur   SpecNode
	done  bool
}

// Ancestors returns the walk from startImpl (included) to trait (rustc
// TraitDef::ancestors).
func (tcx *Ctxt) Ancestors(trait, startImpl base.DefId) Ancestors {
	return Ancestors{trait: trait, cur: ImplNode(startImpl)}
}

// Next returns the next node, or false after the trait node.
func (a *Ancestors) Next(tcx *Ctxt) (SpecNode, bool) {
	if a.done {
		return SpecNode{}, false
	}
	cur := a.cur
	if cur.IsImpl {
		if p, ok := tcx.ImplParent(cur.Def); ok {
			a.cur = ImplNode(p)
		} else {
			a.cur = TraitNode(a.trait)
		}
	} else {
		a.done = true
	}
	return cur, true
}

// LeafDef describes the most specialized definition of an associated item
// (rustc specialization_graph::LeafDef).
type LeafDef struct {
	// Item is the definition.
	Item *ty.AssocItem
	// DefiningNode is the node containing Item.
	DefiningNode SpecNode
	// FinalizingNode is the least specialized node that finalized the
	// definition, if HasFinalizingNode.
	FinalizingNode    SpecNode
	HasFinalizingNode bool
}

// IsFinal reports whether the definition cannot be specialized further.
func (l LeafDef) IsFinal() bool { return l.HasFinalizingNode }

// LeafDef finds the most specialized definition of traitItem along the
// walk (rustc Ancestors::leaf_def).
func (a Ancestors) LeafDef(tcx *Ctxt, traitItem base.DefId) (LeafDef, bool) {
	var fin SpecNode
	hasFin := false
	for {
		node, ok := a.Next(tcx)
		if !ok {
			return LeafDef{}, false
		}
		item, ok := node.Item(tcx, traitItem)
		if !ok {
			// Not mentioned: finalizes any default provided by an
			// ancestor (the least specialized such node is recorded).
			fin, hasFin = node, true
			continue
		}
		if !hasFin {
			specializable := tcx.Defaultness(item.Def).Default
			if !specializable && node.IsImpl {
				specializable = tcx.Defaultness(node.Def).Default
			}
			if !specializable {
				fin, hasFin = node, true
			}
		}
		return LeafDef{Item: item, DefiningNode: node, FinalizingNode: fin, HasFinalizingNode: hasFin}, true
	}
}

// AssocDef locates the definition of trait item traitItem for impl,
// looking through the specialization ancestors (rustc assoc_def).
func (tcx *Ctxt) AssocDef(impl, traitItem base.DefId) LeafDef {
	if id, ok := tcx.ImplItemImplementorIds(impl)[traitItem]; ok {
		node := ImplNode(impl)
		ld := LeafDef{Item: tcx.AssociatedItem(id), DefiningNode: node}
		if !tcx.Defaultness(id).Default {
			ld.FinalizingNode, ld.HasFinalizingNode = node, true
		}
		return ld
	}
	tr, ok := tcx.ImplTraitRef(impl)
	if !ok {
		base.Bugf("middle: AssocDef of inherent impl %v", impl)
	}
	if ld, ok := tcx.Ancestors(tr.Def, impl).LeafDef(tcx, traitItem); ok {
		return ld
	}
	base.Bugf("middle: no associated item %s for %s", tcx.ItemName(traitItem), tcx.DefPathStr(impl))
	return LeafDef{}
}

// ImplItemIsFinal reports whether an impl item cannot be specialized: it
// is not `default` and neither is its impl (rustc impl_item_is_final).
func (tcx *Ctxt) ImplItemIsFinal(item *ty.AssocItem) bool {
	return !tcx.Defaultness(item.Def).Default && !tcx.Defaultness(tcx.Parent(item.Def)).Default
}

// ---- Vtables (rustc_middle::ty::vtable) ----

// VtblEntryKind is the variant of a [VtblEntry].
type VtblEntryKind uint8

const (
	// VtblMetadataDropInPlace: the destructor of the type (header).
	VtblMetadataDropInPlace VtblEntryKind = iota
	// VtblMetadataSize: the size of the type (header).
	VtblMetadataSize
	// VtblMetadataAlign: the alignment of the type (header).
	VtblMetadataAlign
	// VtblVacant: a method that cannot be called through this vtable.
	VtblVacant
	// VtblMethod: a dispatchable method (Instance).
	VtblMethod
	// VtblTraitVPtr: the vtable of a supertrait, for upcasting (TraitRef).
	VtblTraitVPtr
)

// VtblEntry is one slot of a vtable (rustc VtblEntry).
type VtblEntry struct {
	Kind     VtblEntryKind
	Instance ty.Instance // VtblMethod
	TraitRef ty.TraitRef // VtblTraitVPtr
}

// Indices of the common vtable header entries.
const (
	CommonVtableEntriesDropInPlace = 0
	CommonVtableEntriesSize        = 1
	CommonVtableEntriesAlign       = 2
	// NumCommonVtableEntries is the length of the header.
	NumCommonVtableEntries = 3
)

// CommonVtableEntries returns the vtable header entries.
func CommonVtableEntries() []VtblEntry {
	return []VtblEntry{{Kind: VtblMetadataDropInPlace}, {Kind: VtblMetadataSize}, {Kind: VtblMetadataAlign}}
}

// VtblEntryString formats e as rustc's Debug impl does (`Method(<S as T>::f)`).
func (tcx *Ctxt) VtblEntryString(e VtblEntry) string {
	switch e.Kind {
	case VtblMetadataDropInPlace:
		return "MetadataDropInPlace"
	case VtblMetadataSize:
		return "MetadataSize"
	case VtblMetadataAlign:
		return "MetadataAlign"
	case VtblVacant:
		return "Vacant"
	case VtblMethod:
		return "Method(" + tcx.InstanceString(e.Instance) + ")"
	}
	return "TraitVPtr(" + ty.PrintTraitRef(tcx, e.TraitRef) + ")"
}

// OwnExistentialVtableEntries returns the methods of trait with a vtable
// slot.
func (tcx *Ctxt) OwnExistentialVtableEntries(trait base.DefId) []base.DefId {
	return OwnExistentialVtableEntriesQuery.Get(tcx, trait)
}

// CountOwnVtableEntries returns the number of vtable slots of trait's own
// methods.
func (tcx *Ctxt) CountOwnVtableEntries(trait base.DefId) int {
	return len(tcx.OwnExistentialVtableEntries(trait))
}

// VtableEntries returns the vtable layout for trait ref tr, whose self
// type is the concrete type.
func (tcx *Ctxt) VtableEntries(tr ty.TraitRef) []VtblEntry { return VtableEntriesQuery.Get(tcx, tr) }

// FirstMethodVtableSlot returns, for `dyn Sub: Super` (tr's self type is
// the trait object), the slot of Super's first method in Sub's vtable.
func (tcx *Ctxt) FirstMethodVtableSlot(tr ty.TraitRef) int {
	return FirstMethodVtableSlotQuery.Get(tcx, tr)
}

// SupertraitVtableSlot returns the slot of target's vtable pointer in the
// vtable of source (both trait objects); false if source's vtable can be
// used for target as is.
func (tcx *Ctxt) SupertraitVtableSlot(source, target *ty.Ty) (int, bool) {
	r := SupertraitVtableSlotQuery.Get(tcx, [2]*ty.Ty{source, target})
	return r.Slot, r.OK
}

// VtableMinEntries returns a lower bound of the number of entries of
// vtables of trait objects with the given principal (rustc
// vtable_min_entries; used by layout of `&dyn Trait`).
func (tcx *Ctxt) VtableMinEntries(principal ty.ExistentialTraitRef, hasPrincipal bool) int {
	n := NumCommonVtableEntries
	if !hasPrincipal {
		return n
	}
	for _, d := range tcx.SupertraitDefIds(principal.Def) {
		n += tcx.CountOwnVtableEntries(d)
	}
	return n
}

// ---- Dyn compatibility ----

// GenericsRequireSizedSelf reports whether def's where clauses imply
// `Self: Sized`.
func (tcx *Ctxt) GenericsRequireSizedSelf(def base.DefId) bool {
	return GenericsRequireSizedSelfQuery.Get(tcx, def)
}

// IsVtableSafeMethod reports whether trait method can be called on a
// trait object of its trait.
func (tcx *Ctxt) IsVtableSafeMethod(method base.DefId) bool {
	return IsVtableSafeMethodQuery.Get(tcx, method)
}

// ---- Impossible predicates ----

// InstantiateAndCheckImpossibleClauses reports whether the where clauses
// of def instantiated with args (plus the trait ref for trait items)
// cannot hold.
func (tcx *Ctxt) InstantiateAndCheckImpossibleClauses(def base.DefId, args ty.GenericArgs) bool {
	return InstantiateAndCheckImpossibleClausesQuery.Get(tcx, DefArgs{def, args})
}

// ImpossibleClauses reports whether some of the monomorphic clauses c
// cannot hold (rustc traits::impossible_clauses).
func (tcx *Ctxt) ImpossibleClauses(c ty.Clauses) bool { return ImpossibleClausesQuery.Get(tcx, c) }

// IsImpossibleAssociatedItem reports whether traitItem can never be
// referenced through impl.
func (tcx *Ctxt) IsImpossibleAssociatedItem(impl, traitItem base.DefId) bool {
	return IsImpossibleAssociatedItemQuery.Get(tcx, [2]base.DefId{impl, traitItem})
}

// ---- Sizedness ----

// UnsizingParamsForAdt returns, per generic parameter index of struct def,
// whether the parameter may be unsized by unsizing the struct.
func (tcx *Ctxt) UnsizingParamsForAdt(def base.DefId) []bool {
	return UnsizingParamsForAdtQuery.Get(tcx, def)
}

// ImplSelfIsGuaranteedUnsized reports whether the self type of trait impl
// impl ends in str, a slice or a trait object.
func (tcx *Ctxt) ImplSelfIsGuaranteedUnsized(impl base.DefId) bool {
	return ImplSelfIsGuaranteedUnsizedQuery.Get(tcx, impl)
}
