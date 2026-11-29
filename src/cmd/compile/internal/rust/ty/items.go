package ty

import (
	"cmd/compile/internal/rust/base"
)

// Visibility is the visibility of an item (rustc Visibility<ModId>):
// public, or restricted to a module and its descendants.
type Visibility struct {
	// Public is true for `pub` items.
	Public bool
	// Module is the module the item is restricted to when !Public.
	Module base.DefId
}

// VisPublic is the public visibility.
var VisPublic = Visibility{Public: true, Module: base.NoDef}

// VisRestricted returns the visibility restricted to module m.
func VisRestricted(m base.DefId) Visibility { return Visibility{Module: m} }

// IsAccessibleFrom reports whether an item with visibility v is accessible
// from module m: v is public, or m is v's module or a descendant of it.
func (v Visibility) IsAccessibleFrom(env ParentEnv, m base.DefId) bool {
	if v.Public {
		return true
	}
	return IsDescendantOf(env, m, v.Module)
}

// IsAtLeast reports whether v is at least as visible as other.
func (v Visibility) IsAtLeast(env ParentEnv, other Visibility) bool {
	if other.Public {
		return v.Public
	}
	return v.IsAccessibleFrom(env, other.Module)
}

// IsDescendantOf reports whether def is ancestor or one of its descendants
// (following parents within the crate).
func IsDescendantOf(env ParentEnv, def, ancestor base.DefId) bool {
	if def.Krate != ancestor.Krate {
		return false
	}
	for {
		if def == ancestor {
			return true
		}
		if def.Index == 0 {
			return false
		}
		def = env.Parent(def)
	}
}

// Constness is whether a function, impl or trait is const.
type Constness uint8

const (
	ConstnessNotConst Constness = iota
	ConstnessConst
)

// Defaultness is whether an associated item is `default` (specializable),
// and whether a trait item has a default body.
type Defaultness struct {
	// Default: `default fn`/`default type` in an impl, or a trait item
	// with a provided body/value.
	Default bool
	// HasValue: for Default trait items, whether a default value exists
	// (rustc Defaultness::Default { has_value }).
	HasValue bool
}

// Final is the defaultness of ordinary items.
var Final = Defaultness{}

// IsFinal reports whether the item cannot be specialized.
func (d Defaultness) IsFinal() bool { return !d.Default }

// TraitSpecializationKind is the `#[rustc_specialization_trait]` /
// `#[rustc_unsafe_specialization_marker]` marker of a trait.
type TraitSpecializationKind uint8

const (
	SpecializationNone TraitSpecializationKind = iota
	SpecializationMarker
	SpecializationAlwaysApplicable
)

// TraitDef is the definition of a trait (rustc TraitDef).
type TraitDef struct {
	Def    base.DefId
	Safety Safety
	// Constness is ConstnessConst for `const trait`.
	Constness Constness
	// ParenSugar: `#[rustc_paren_sugar]` (Fn traits): printed `Fn(A) -> R`.
	ParenSugar bool
	// HasAutoImpl: an auto trait.
	HasAutoImpl bool
	// IsMarker: `#[marker]`.
	IsMarker bool
	// IsCoinductive: `#[rustc_coinductive]` (or auto trait).
	IsCoinductive bool
	// IsFundamental: `#[fundamental]`.
	IsFundamental bool
	// SkipArrayDuringMethodDispatch and SkipBoxedSliceDuringMethodDispatch:
	// `#[rustc_skip_during_method_dispatch(array, boxed_slice)]`.
	SkipArrayDuringMethodDispatch      bool
	SkipBoxedSliceDuringMethodDispatch bool
	SpecializationKind                 TraitSpecializationKind
	// MustImplementOneOf: `#[rustc_must_implement_one_of]` method names.
	MustImplementOneOf []string
	// ForceDynIncompatible: `#[rustc_dyn_incompatible_trait]`.
	ForceDynIncompatible bool
	// DenyExplicitImpl: `#[rustc_deny_explicit_impl]`.
	DenyExplicitImpl bool
}

// AssocKind distinguishes associated consts, fns and types.
type AssocKind uint8

const (
	AssocConst AssocKind = iota
	AssocFn
	AssocType
)

// Namespace returns the namespace the item is bound in.
func (k AssocKind) Namespace() base.Namespace {
	if k == AssocType {
		return base.TypeNS
	}
	return base.ValueNS
}

// DefKind returns the corresponding DefKind.
func (k AssocKind) DefKind() base.DefKind {
	return [...]base.DefKind{base.DefAssocConst, base.DefAssocFn, base.DefAssocTy}[k]
}

// AssocContainerKind says where an associated item is defined.
type AssocContainerKind uint8

const (
	ContainerTrait AssocContainerKind = iota
	ContainerInherentImpl
	ContainerTraitImpl
)

// RpititKind distinguishes the synthesized associated types of
// return-position `impl Trait` in traits.
type RpititKind uint8

const (
	// NotRpitit: an ordinary named associated type.
	NotRpitit RpititKind = iota
	// RpititTrait: the type in the trait; Opaque is the opaque type def.
	RpititTrait
	// RpititImpl: the type in an impl.
	RpititImpl
)

// AssocItem is an associated item of a trait or impl (rustc AssocItem).
type AssocItem struct {
	Def  base.DefId
	Kind AssocKind
	// Name is empty for RPITIT types.
	Name string
	// HasSelf: an associated fn with a `self` receiver (a method).
	HasSelf   bool
	Container AssocContainerKind
	// TraitItem is the trait item implemented (ContainerTraitImpl), or
	// base.NoDef.
	TraitItem base.DefId
	// Rpitit describes synthesized RPITIT associated types: the fn they
	// come from (RpititFn) and, in traits, the opaque (RpititOpaque).
	Rpitit       RpititKind
	RpititFn     base.DefId
	RpititOpaque base.DefId
}

// IsFn reports an associated fn.
func (a *AssocItem) IsFn() bool { return a.Kind == AssocFn }

// IsMethod reports an associated fn with a self receiver.
func (a *AssocItem) IsMethod() bool { return a.Kind == AssocFn && a.HasSelf }

// IsType reports an associated type.
func (a *AssocItem) IsType() bool { return a.Kind == AssocType }

// IsImplTraitInTrait reports a synthesized RPITIT type.
func (a *AssocItem) IsImplTraitInTrait() bool { return a.Rpitit != NotRpitit }

// Namespace returns the namespace the item is bound in.
func (a *AssocItem) Namespace() base.Namespace { return a.Kind.Namespace() }

// TraitItemDefId returns the implemented trait item of a trait impl item.
func (a *AssocItem) TraitItemDefId() (base.DefId, bool) {
	return a.TraitItem, a.Container == ContainerTraitImpl && a.TraitItem.IsValid()
}

// TraitItemOrSelf returns the implemented trait item, or the item itself.
func (a *AssocItem) TraitItemOrSelf() base.DefId {
	if a.Container == ContainerTraitImpl {
		return a.TraitItem
	}
	return a.Def
}

// AssocItems is the ordered set of associated items of a trait or impl,
// with lookup by name.
type AssocItems struct {
	items  []*AssocItem
	byName map[string][]int
}

// NewAssocItems builds the set from items in definition order.
func NewAssocItems(items []*AssocItem) *AssocItems {
	s := &AssocItems{items: items, byName: make(map[string][]int, len(items))}
	for i, it := range items {
		if it.Name != "" {
			s.byName[it.Name] = append(s.byName[it.Name], i)
		}
	}
	return s
}

// InDefinitionOrder returns the items in definition order. The slice is
// shared and must not be modified.
func (s *AssocItems) InDefinitionOrder() []*AssocItem { return s.items }

// Len returns the number of items.
func (s *AssocItems) Len() int { return len(s.items) }

// FilterByNameUnhygienic returns the items named name.
func (s *AssocItems) FilterByNameUnhygienic(name string) []*AssocItem {
	idx := s.byName[name]
	out := make([]*AssocItem, len(idx))
	for i, j := range idx {
		out[i] = s.items[j]
	}
	return out
}

// FindByNameAndKind returns the item named name of the given kind.
// Hygienic comparison of the identifier (rustc find_by_ident_and_kind) is
// the caller's responsibility: it needs the resolver's hygiene data.
func (s *AssocItems) FindByNameAndKind(name string, kind AssocKind) *AssocItem {
	for _, j := range s.byName[name] {
		if s.items[j].Kind == kind {
			return s.items[j]
		}
	}
	return nil
}

// FindByNameAndNamespace returns the item named name in namespace ns.
func (s *AssocItems) FindByNameAndNamespace(name string, ns base.Namespace) *AssocItem {
	for _, j := range s.byName[name] {
		if s.items[j].Namespace() == ns {
			return s.items[j]
		}
	}
	return nil
}

// FindByTraitItem returns the impl item implementing trait item def.
func (s *AssocItems) FindByTraitItem(def base.DefId) *AssocItem {
	for _, it := range s.items {
		if it.Container == ContainerTraitImpl && it.TraitItem == def {
			return it
		}
	}
	return nil
}

// ImplTraitHeader is the header of a trait impl (rustc ImplTraitHeader).
type ImplTraitHeader struct {
	TraitRef  TraitRef
	Polarity  ImplPolarity
	Safety    Safety
	Constness Constness
}

// ImplSubject is what an impl is for: a trait ref (trait impls) or a
// self type (inherent impls).
type ImplSubject struct {
	IsTrait  bool
	TraitRef TraitRef // IsTrait
	SelfTy   *Ty      // !IsTrait
}

// TraitImpls are the impls of one trait, split into blanket impls and impls
// indexed by their simplified self type (rustc TraitImpls).
type TraitImpls struct {
	BlanketImpls []base.DefId
	// NonBlanket groups the other impls by simplified self type, in order
	// of first insertion (rustc's FxIndexMap order).
	NonBlanket []TraitImplGroup
	index      map[SimplifiedType]int
}

// TraitImplGroup is the impls of a trait for one simplified self type.
type TraitImplGroup struct {
	SelfTy SimplifiedType
	Impls  []base.DefId
}

// Add records impl, whose self type simplifies to st (ok) or does not
// simplify (!ok: a blanket impl). It must only be called while building the
// value, before it is shared.
func (t *TraitImpls) Add(impl base.DefId, st SimplifiedType, ok bool) {
	if !ok {
		t.BlanketImpls = append(t.BlanketImpls, impl)
		return
	}
	if t.index == nil {
		t.index = make(map[SimplifiedType]int)
	}
	i, found := t.index[st]
	if !found {
		i = len(t.NonBlanket)
		t.index[st] = i
		t.NonBlanket = append(t.NonBlanket, TraitImplGroup{SelfTy: st})
	}
	t.NonBlanket[i].Impls = append(t.NonBlanket[i].Impls, impl)
}

// ImplsFor returns the non-blanket impls for simplified self type st.
func (t *TraitImpls) ImplsFor(st SimplifiedType) []base.DefId {
	if i, ok := t.index[st]; ok {
		return t.NonBlanket[i].Impls
	}
	return nil
}

// IsEmpty reports whether there are no impls.
func (t *TraitImpls) IsEmpty() bool { return len(t.BlanketImpls) == 0 && len(t.NonBlanket) == 0 }

// ForEachRelevantImpl calls f for every impl that may apply to selfTy
// (rustc for_each_relevant_impl): first the non-blanket impls for selfTy's
// simplified type (for every integer/float type if selfTy is an
// integer/float variable, every non-blanket impl for a type variable, none
// for parameters, aliases and errors), then all blanket impls. It stops
// early when f returns false.
func (t *TraitImpls) ForEachRelevantImpl(selfTy *Ty, f func(impl base.DefId) bool) {
	visit := func(impls []base.DefId) bool {
		for _, i := range impls {
			if !f(i) {
				return false
			}
		}
		return true
	}
	switch selfTy.kind {
	case Bool, Char, Int, Uint, Float, Adt, Foreign, Str, Array, Slice, RawPtr, Ref, FnDef, FnPtr,
		Dynamic, Closure, CoroutineClosure, Coroutine, Never, Tuple:
		st, _ := SimplifyType(selfTy, TreatParamsAsRigid)
		if !visit(t.ImplsFor(st)) {
			return
		}
	case Pat:
		if st, ok := SimplifyType(selfTy, TreatParamsAsRigid); ok && !visit(t.ImplsFor(st)) {
			return
		}
	case Infer:
		switch InferKind(selfTy.sub) {
		case IntVar:
			for _, it := range [...]IntTy{I8, I16, I32, I64, I128, Isize} {
				if !visit(t.ImplsFor(SimplifiedType{Kind: SimpInt, Sub: uint8(it)})) {
					return
				}
			}
			for _, ut := range [...]UintTy{U8, U16, U32, U64, U128, Usize} {
				if !visit(t.ImplsFor(SimplifiedType{Kind: SimpUint, Sub: uint8(ut)})) {
					return
				}
			}
		case FloatVar:
			for _, ft := range [...]FloatTy{F16, F32, F64, F128} {
				if !visit(t.ImplsFor(SimplifiedType{Kind: SimpFloat, Sub: uint8(ft)})) {
					return
				}
			}
		case TyVar:
			for _, g := range t.NonBlanket {
				if !visit(g.Impls) {
					return
				}
			}
		default:
			base.Bugf("ty: ForEachRelevantImpl: unexpected self type %v", selfTy)
		}
	case Alias, Error, CoroutineWitness, Param:
		// Only blanket impls apply.
	}
	visit(t.BlanketImpls)
}

// IntrinsicDef describes a `#[rustc_intrinsic]` function.
type IntrinsicDef struct {
	Name string
	// MustBeOverridden: the intrinsic has no meaningful body; every
	// backend must implement calls to it.
	MustBeOverridden bool
	// ConstStableIndirect: `#[rustc_intrinsic_const_stable_indirect]`.
	ConstStableIndirect bool
}
