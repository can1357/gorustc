package hir

import "cmd/compile/internal/rust/base"

// Item is an item owner (fn, struct, impl, mod, ...).
type Item struct {
	OwnerId base.DefId
	Kind    ItemKind
	Span    base.Span
	VisSpan base.Span
	// Eii is set for statics and fns with an EII attribute.
	Eii bool
}

// HirId returns the item's owner HirId.
func (i *Item) HirId() HirId { return MakeOwnerHirId(i.OwnerId) }

// ItemId returns a reference to the item.
func (i *Item) ItemId() ItemId { return ItemId{OwnerId: i.OwnerId} }

// IsAdt reports whether i is an enum, struct or union.
func (i *Item) IsAdt() bool {
	switch i.Kind.(type) {
	case *ItemEnum, *ItemStruct, *ItemUnion:
		return true
	}
	return false
}

// IsStructOrUnion reports whether i is a struct or union.
func (i *Item) IsStructOrUnion() bool {
	switch i.Kind.(type) {
	case *ItemStruct, *ItemUnion:
		return true
	}
	return false
}

// ItemKind is one of the Item* variant types, or *UseTree (ItemKind::Use)
// or *Impl (ItemKind::Impl).
type ItemKind interface{ isItemKind() }

// ItemExternCrate is `extern crate orig as ident;` (OrigName empty when not
// renamed).
type ItemExternCrate struct {
	OrigName string
	Ident    base.Ident
}

// ItemStatic is a `static` item.
type ItemStatic struct {
	Mutbl Mutability
	Ident base.Ident
	Ty    *Ty
	Body  BodyId
}

// ItemConst is a `const` item.
type ItemConst struct {
	Ident    base.Ident
	Generics *Generics
	Ty       *Ty
	Rhs      *ConstItemRhs
}

// ItemFn is a function. For a function without body (only possible with
// errors or intrinsics), Body is synthesized and HasBody is false.
type ItemFn struct {
	Sig      FnSig
	Ident    base.Ident
	Generics *Generics
	Body     BodyId
	HasBody  bool
}

// ItemMod is a module.
type ItemMod struct {
	Ident base.Ident
	Mod   *Mod
}

// ItemForeignMod is an `extern "abi" { ... }` block.
type ItemForeignMod struct {
	Abi   ExternAbi
	Items []ForeignItemId
}

// ItemGlobalAsm is a `global_asm!`; FakeBody holds a single InlineAsm
// expression for type checking the sym operands.
type ItemGlobalAsm struct {
	Asm      *InlineAsm
	FakeBody BodyId
}

// ItemTyAlias is `type Ident<..> = Ty;`.
type ItemTyAlias struct {
	Ident    base.Ident
	Generics *Generics
	Ty       *Ty
}

// ItemEnum is an enum.
type ItemEnum struct {
	Ident    base.Ident
	Generics *Generics
	Def      EnumDef
}

// ItemStruct is a struct.
type ItemStruct struct {
	Ident    base.Ident
	Generics *Generics
	Data     *VariantData
}

// ItemUnion is a union.
type ItemUnion struct {
	Ident    base.Ident
	Generics *Generics
	Data     *VariantData
}

// ItemTrait is a trait.
type ItemTrait struct {
	// ImplRestriction is nil for an unrestricted trait.
	ImplRestriction *Restriction
	Constness       Constness
	IsAuto          IsAuto
	Safety          Safety
	Ident           base.Ident
	Generics        *Generics
	Bounds          []*PolyTraitRef
	Items           []TraitItemId
}

// ItemTraitAlias is `trait A = B + C;`.
type ItemTraitAlias struct {
	Constness Constness
	Ident     base.Ident
	Generics  *Generics
	Bounds    []*PolyTraitRef
}

// Impl is an impl block (ItemKind::Impl).
type Impl struct {
	Generics *Generics
	// OfTrait is nil for an inherent impl.
	OfTrait   *TraitImplHeader
	SelfTy    *Ty
	Items     []ImplItemId
	Constness Constness
}

// TraitImplHeader is the trait part of a trait impl.
type TraitImplHeader struct {
	Safety          Safety
	Polarity        ImplPolarity
	Defaultness     Defaultness
	DefaultnessSpan base.Span
	TraitRef        *TraitRef
}

func (*ItemExternCrate) isItemKind() {}
func (*UseTree) isItemKind()         {}
func (*ItemStatic) isItemKind()      {}
func (*ItemConst) isItemKind()       {}
func (*ItemFn) isItemKind()          {}
func (*ItemMacro) isItemKind()       {}
func (*ItemMod) isItemKind()         {}
func (*ItemForeignMod) isItemKind()  {}
func (*ItemGlobalAsm) isItemKind()   {}
func (*ItemTyAlias) isItemKind()     {}
func (*ItemEnum) isItemKind()        {}
func (*ItemStruct) isItemKind()      {}
func (*ItemUnion) isItemKind()       {}
func (*ItemTrait) isItemKind()       {}
func (*ItemTraitAlias) isItemKind()  {}
func (*Impl) isItemKind()            {}

// ItemKindIdent returns the name an item kind defines, if any.
func ItemKindIdent(k ItemKind) (base.Ident, bool) {
	switch k := k.(type) {
	case *ItemExternCrate:
		return k.Ident, true
	case *UseTree:
		if k.Kind == UseSingle {
			return k.Ident, true
		}
	case *ItemStatic:
		return k.Ident, true
	case *ItemConst:
		return k.Ident, true
	case *ItemFn:
		return k.Ident, true
	case *ItemMacro:
		return k.Ident, true
	case *ItemMod:
		return k.Ident, true
	case *ItemTyAlias:
		return k.Ident, true
	case *ItemEnum:
		return k.Ident, true
	case *ItemStruct:
		return k.Ident, true
	case *ItemUnion:
		return k.Ident, true
	case *ItemTrait:
		return k.Ident, true
	case *ItemTraitAlias:
		return k.Ident, true
	}
	return base.Ident{}, false
}

// ItemKindGenerics returns the generics of an item kind, if it has them.
func ItemKindGenerics(k ItemKind) *Generics {
	switch k := k.(type) {
	case *ItemFn:
		return k.Generics
	case *ItemTyAlias:
		return k.Generics
	case *ItemConst:
		return k.Generics
	case *ItemEnum:
		return k.Generics
	case *ItemStruct:
		return k.Generics
	case *ItemUnion:
		return k.Generics
	case *ItemTrait:
		return k.Generics
	case *ItemTraitAlias:
		return k.Generics
	case *Impl:
		return k.Generics
	}
	return nil
}

// Restriction is an `impl(in path)` / `mut(in path)` restriction: outside
// Module the restricted operation is not allowed.
type Restriction struct {
	Module   base.DefId
	Segments []*PathSegment
	Span     base.Span
}

// Mod is the contents of a module (also the crate root).
type Mod struct {
	Spans   ModSpans
	ItemIds []ItemId
}

// ModSpans are the spans of a module.
type ModSpans struct {
	// InnerSpan is from the first token after `{` to the last before `}`
	// (the whole file for out-of-line modules).
	InnerSpan     base.Span
	InjectUseSpan base.Span
}

// EnumDef is the variant list of an enum.
type EnumDef struct {
	Variants []*Variant
}

// Variant is an enum variant.
type Variant struct {
	Ident base.Ident
	// HirId and DefId are of the variant (not its constructor).
	HirId    HirId
	DefId    base.DefId
	Data     *VariantData
	DisrExpr *AnonConst
	Span     base.Span
}

// VariantDataKind is the shape of a struct or variant.
type VariantDataKind uint8

const (
	// VariantStruct: `{ fields }`.
	VariantStruct VariantDataKind = iota
	// VariantTuple: `(fields)`, with a function constructor.
	VariantTuple
	// VariantUnit: no fields, with a constant constructor.
	VariantUnit
)

// VariantData holds the fields and constructor of a struct or variant. As a
// Node it stands for the constructor (rustc's Node::Ctor).
type VariantData struct {
	Kind   VariantDataKind
	Fields []*FieldDef
	// CtorId and CtorDef identify the constructor of tuple and unit shapes.
	CtorId  HirId
	CtorDef base.DefId
}

// CtorKind returns the constructor kind; false for struct shapes.
func (v *VariantData) CtorKind() (base.CtorKind, bool) {
	switch v.Kind {
	case VariantTuple:
		return base.CtorFn, true
	case VariantUnit:
		return base.CtorConst, true
	}
	return 0, false
}

// CtorHirId returns the constructor's HirId.
func (v *VariantData) CtorHirId() (HirId, bool) {
	if v.Kind == VariantStruct {
		return HirId{}, false
	}
	return v.CtorId, true
}

// CtorDefId returns the constructor's DefId.
func (v *VariantData) CtorDefId() (base.DefId, bool) {
	if v.Kind == VariantStruct {
		return base.NoDef, false
	}
	return v.CtorDef, true
}

// FieldDef is a field of a struct, union or variant.
type FieldDef struct {
	Span    base.Span
	VisSpan base.Span
	// MutRestriction is nil for an unrestricted field.
	MutRestriction *Restriction
	Ident          base.Ident
	HirId          HirId
	DefId          base.DefId
	Ty             *Ty
	Safety         Safety
	// Default is the default value (`field: T = expr`), or nil.
	Default *AnonConst
}

// IsPositional reports whether the field is a tuple field (`0`, `1`, ...).
func (f *FieldDef) IsPositional() bool {
	return f.Ident.Name != "" && f.Ident.Name[0] >= '0' && f.Ident.Name[0] <= '9'
}

// UseKindTag is the shape of a use tree.
type UseKindTag uint8

const (
	// UseSingle imports one name, Ident (after `as`).
	UseSingle UseKindTag = iota
	// UseGlob is `prefix::*`.
	UseGlob
	// UseNested is `prefix::{...}`; each nested tree is its own item owner
	// (with the HirId/DefId given in Nested).
	UseNested
)

// UseTree is a `use` item (ItemKind::Use); as a Node it is a nested tree
// (Node::NestedUseTree).
type UseTree struct {
	Prefix *UsePath
	Kind   UseKindTag
	Ident  base.Ident      // UseSingle
	Nested []NestedUseTree // UseNested
}

// NestedUseTree is one element of `use prefix::{...}`.
type NestedUseTree struct {
	Tree  *UseTree
	HirId HirId
	DefId base.DefId
}

// Resolutions returns the per-namespace resolutions of every leaf of the
// tree.
func (u *UseTree) Resolutions() []PerNS[Res] {
	if u.Kind != UseNested {
		return []PerNS[Res]{u.Prefix.Res}
	}
	var out []PerNS[Res]
	for _, n := range u.Nested {
		out = append(out, n.Tree.Resolutions()...)
	}
	return out
}

// TraitItem is an item in a trait: required or provided.
type TraitItem struct {
	Ident       base.Ident
	OwnerId     base.DefId
	Generics    *Generics
	Kind        TraitItemKind
	Span        base.Span
	Defaultness Defaultness
}

// HirId returns the trait item's owner HirId.
func (t *TraitItem) HirId() HirId { return MakeOwnerHirId(t.OwnerId) }

// TraitItemKind is *TraitItemConst, *TraitItemFn or *TraitItemType.
type TraitItemKind interface{ isTraitItemKind() }

// TraitItemConst is an associated const, with a default value if Rhs is
// non-nil.
type TraitItemConst struct {
	Ty  *Ty
	Rhs *ConstItemRhs
}

// TraitItemFn is an associated function.
type TraitItemFn struct {
	Sig   FnSig
	Trait TraitFn
}

// TraitItemType is an associated type with bounds and an optional default.
type TraitItemType struct {
	Bounds  []*PolyTraitRef
	Default *Ty
}

func (*TraitItemConst) isTraitItemKind() {}
func (*TraitItemFn) isTraitItemKind()    {}
func (*TraitItemType) isTraitItemKind()  {}

// TraitFn is a trait method's body: Provided with Body, or required with
// only ParamIdents (nil entries where no name was written).
type TraitFn struct {
	Provided    bool
	Body        BodyId
	ParamIdents []*base.Ident
}

// ImplItem is an item in an impl block.
type ImplItem struct {
	Ident    base.Ident
	OwnerId  base.DefId
	Generics *Generics
	Kind     ImplItemKind
	ImplKind ImplItemImplKind
	Span     base.Span
}

// HirId returns the impl item's owner HirId.
func (i *ImplItem) HirId() HirId { return MakeOwnerHirId(i.OwnerId) }

// ImplItemImplKind says whether the item is in an inherent impl (with its
// visibility span) or a trait impl (with defaultness and the implemented
// trait item).
type ImplItemImplKind struct {
	Trait          bool
	VisSpan        base.Span   // inherent
	Defaultness    Defaultness // trait
	TraitItemDefId base.DefId  // trait
}

// ImplItemKind is *ImplItemConst, *ImplItemFn or *ImplItemType.
type ImplItemKind interface{ isImplItemKind() }

// ImplItemConst is an associated const.
type ImplItemConst struct {
	Ty  *Ty
	Rhs *ConstItemRhs
}

// ImplItemFn is a method or associated function.
type ImplItemFn struct {
	Sig  FnSig
	Body BodyId
}

// ImplItemType is an associated type.
type ImplItemType struct{ Ty *Ty }

func (*ImplItemConst) isImplItemKind() {}
func (*ImplItemFn) isImplItemKind()    {}
func (*ImplItemType) isImplItemKind()  {}

// ForeignItem is an item in an extern block.
type ForeignItem struct {
	Ident   base.Ident
	Kind    ForeignItemKind
	OwnerId base.DefId
	Span    base.Span
	VisSpan base.Span
}

// HirId returns the foreign item's owner HirId.
func (f *ForeignItem) HirId() HirId { return MakeOwnerHirId(f.OwnerId) }

// ForeignItemKind is *ForeignItemFn, *ForeignItemStatic or
// *ForeignItemType.
type ForeignItemKind interface{ isForeignItemKind() }

// ForeignItemFn is a foreign function.
type ForeignItemFn struct {
	Sig         FnSig
	ParamIdents []*base.Ident
	Generics    *Generics
}

// ForeignItemStatic is a foreign static.
type ForeignItemStatic struct {
	Ty     *Ty
	Mutbl  Mutability
	Safety Safety
}

// ForeignItemType is a foreign type `type T;`.
type ForeignItemType struct{}

func (*ForeignItemFn) isForeignItemKind()     {}
func (*ForeignItemStatic) isForeignItemKind() {}
func (*ForeignItemType) isForeignItemKind()   {}
