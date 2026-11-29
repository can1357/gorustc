package syntax

import (
	"cmd/compile/internal/rust/base"
)

// Item is a module-level item (also used for items in statement position).
type Item struct {
	Attrs  []*Attribute
	ID     NodeId
	Span   base.Span
	Vis    Visibility
	Kind   ItemKind
	Tokens TokenStream
}

// AssocItem is an item in a trait or impl.
type AssocItem struct {
	Attrs  []*Attribute
	ID     NodeId
	Span   base.Span
	Vis    Visibility
	Kind   AssocItemKind
	Tokens TokenStream
}

// ForeignItem is an item in an `extern { ... }` block.
type ForeignItem struct {
	Attrs  []*Attribute
	ID     NodeId
	Span   base.Span
	Vis    Visibility
	Kind   ForeignItemKind
	Tokens TokenStream
}

// ItemKind is the kind of an item. Implementations: *ItemExternCrate,
// *ItemUse, *StaticItem, *ConstItem, *ConstBlockItem, *Fn, *ItemMod,
// *ForeignMod, *InlineAsm (global_asm!), *TyAlias, *ItemEnum, *ItemStruct,
// *ItemUnion, *Trait, *TraitAlias, *Impl, *MacCall, *ItemMacroDef,
// *Delegation, *DelegationMac, *TestBinderConstraints.
type ItemKind interface{ itemKind() }

// AssocItemKind is the kind of an associated item. Implementations:
// *ConstItem, *Fn, *TyAlias, *MacCall, *Delegation, *DelegationMac.
type AssocItemKind interface{ assocItemKind() }

// ForeignItemKind is the kind of a foreign item. Implementations:
// *StaticItem, *Fn, *TyAlias, *MacCall.
type ForeignItemKind interface{ foreignItemKind() }

// ItemExternCrate is `extern crate orig as ident;`; OrigName is "" when
// there is no `as`.
type ItemExternCrate struct {
	OrigName string
	Ident    base.Ident
}

// ItemUse is a `use` declaration.
type ItemUse struct {
	Tree UseTree
}

// UseTreeKind is the tag of a UseTree.
type UseTreeKind uint8

const (
	UseTreeSimple UseTreeKind = iota // `prefix` or `prefix as rename`
	UseTreeNested                    // `prefix::{...}`
	UseTreeGlob                      // `prefix::*`
)

// UseTree is a (sub)tree of a `use` declaration. Rename (Name "" if
// absent) is set for simple trees; Nested and NestedSpan for nested ones;
// GlobSpan for globs.
type UseTree struct {
	Prefix     Path
	Kind       UseTreeKind
	Rename     base.Ident
	Nested     []UseTreeAndId
	NestedSpan base.Span
	GlobSpan   base.Span
}

// Ident returns the name a simple use tree binds.
func (t *UseTree) Ident() base.Ident {
	if t.Kind != UseTreeSimple {
		base.Bugf("UseTree.Ident on non-simple tree")
	}
	if t.Rename.Name != "" {
		return t.Rename
	}
	return t.Prefix.Segments[len(t.Prefix.Segments)-1].Ident
}

// UseTreeAndId is a nested use tree with its own id.
type UseTreeAndId struct {
	Tree UseTree
	ID   NodeId
}

// OpaquePath is one entry of `#[define_opaque(path)]`.
type OpaquePath struct {
	ID   NodeId
	Path Path
}

// EiiImpl is an externally implementable item implementation attribute on a
// function or static.
type EiiImpl struct {
	NodeID                  NodeId
	EiiMacroPath            Path
	KnownEiiMacroResolution *Path
	ImplSafety              Safety
	Span                    base.Span
	InnerSpan               base.Span
	IsDefault               bool
}

// StaticItem is `static mut ident: ty = expr;`. It implements ItemKind and
// ForeignItemKind.
type StaticItem struct {
	Ident        base.Ident
	Ty           *Ty
	Safety       Safety
	Mutability   Mutability
	Expr         *Expr
	DefineOpaque []OpaquePath // nil when absent
	EiiImpl      *EiiImpl
	// Lazy is the unparsed expression of a skeleton parse; at most one of
	// Expr and Lazy is set.
	Lazy *LazyBody
}

// ConstItem is `const ident<generics>: ty = body;`. It implements
// ItemKind and AssocItemKind.
type ConstItem struct {
	Defaultness  Defaultness
	Ident        base.Ident
	Generics     Generics
	Ty           *Ty
	Body         *Expr
	DefineOpaque []OpaquePath
	// Lazy is the unparsed body of a skeleton parse; at most one of Body
	// and Lazy is set.
	Lazy *LazyBody
}

// ConstBlockItem is a module-level `const { ... }` block.
type ConstBlockItem struct {
	ID    NodeId
	Span  base.Span
	Block *Block
}

// FnContract holds `contract_requires`/`contract_ensures` clauses.
type FnContract struct {
	Declarations []*Stmt
	Requires     *Expr
	Ensures      *Expr
}

// Fn is a function. It implements ItemKind, AssocItemKind and
// ForeignItemKind. Body is nil for declarations without body and for
// bodies kept unparsed by a skeleton parse (Lazy).
type Fn struct {
	Defaultness  Defaultness
	Ident        base.Ident
	Generics     Generics
	Sig          FnSig
	Contract     *FnContract
	DefineOpaque []OpaquePath
	Body         *Block
	EiiImpl      *EiiImpl
	// Lazy is the unparsed body of a skeleton parse; at most one of Body
	// and Lazy is set. Visitors do not enter lazy bodies.
	Lazy *LazyBody
}

// ModSpans are the spans of a module's contents.
type ModSpans struct {
	InnerSpan     base.Span
	InjectUseSpan base.Span
}

// ItemMod is `unsafe mod ident { items }` or the out-of-line `mod ident;`.
// An out-of-line module is parsed unloaded (Loaded false); the expander
// loads its file after cfg evaluation and fills Items, Spans and sets
// Loaded. Inline is true for modules written in place.
type ItemMod struct {
	Safety Safety
	Ident  base.Ident
	Loaded bool
	Inline bool
	Items  []*Item
	Spans  ModSpans
}

// ForeignMod is `unsafe extern "abi" { items }`.
type ForeignMod struct {
	ExternSpan base.Span
	Safety     Safety
	Abi        *StrLit
	Items      []*ForeignItem
}

// TyAlias is `type Ident<G>: Bounds where .. = Ty where ..;`. It implements
// ItemKind, AssocItemKind and ForeignItemKind.
type TyAlias struct {
	Defaultness      Defaultness
	Ident            base.Ident
	Generics         Generics
	AfterWhereClause WhereClause
	Bounds           []GenericBound
	Ty               *Ty
}

// EnumDef holds an enum's variants.
type EnumDef struct {
	Variants []*Variant
}

// ItemEnum is `enum Ident<G> { variants }`.
type ItemEnum struct {
	Ident    base.Ident
	Generics Generics
	Def      EnumDef
}

// ItemStruct is a struct definition.
type ItemStruct struct {
	Ident    base.Ident
	Generics Generics
	Data     VariantData
}

// ItemUnion is a union definition.
type ItemUnion struct {
	Ident    base.Ident
	Generics Generics
	Data     VariantData
}

// Variant is an enum variant.
type Variant struct {
	Attrs         []*Attribute
	ID            NodeId
	Span          base.Span
	Vis           Visibility
	Ident         base.Ident
	Data          VariantData
	DisrExpr      *AnonConst
	IsPlaceholder bool
	Tokens        TokenStream
}

// VariantDataKind is the shape of a struct or variant.
type VariantDataKind uint8

const (
	VariantStruct VariantDataKind = iota // `{ a: A }`
	VariantTuple                         // `(A)`
	VariantUnit                          // no fields
)

// VariantData holds a struct's or variant's fields; CtorID is the
// constructor's id for tuple and unit shapes.
type VariantData struct {
	Kind   VariantDataKind
	Fields []*FieldDef
	CtorID NodeId
}

// FieldDefExtras holds rarely used field properties.
type FieldDefExtras struct {
	Safety         Safety
	MutRestriction MutRestriction
	Default        *AnonConst
}

// FieldDef is a struct/variant field; Ident.Name is "" for tuple fields.
type FieldDef struct {
	Attrs         []*Attribute
	ID            NodeId
	Span          base.Span
	Vis           Visibility
	Extras        *FieldDefExtras
	Ident         base.Ident
	Ty            *Ty
	IsPlaceholder bool
	Tokens        TokenStream
}

// DefaultValue returns the field's default value expression, if any.
func (f *FieldDef) DefaultValue() *AnonConst {
	if f.Extras == nil {
		return nil
	}
	return f.Extras.Default
}

// Trait is `impl(crate) const unsafe auto trait Ident<G>: Bounds { items }`.
type Trait struct {
	ImplRestriction ImplRestriction
	Constness       Const
	Safety          Safety
	IsAuto          bool
	Ident           base.Ident
	Generics        Generics
	Bounds          []GenericBound
	Items           []*AssocItem
}

// TraitAlias is `const trait Ident<G> = Bounds;`.
type TraitAlias struct {
	Constness Const
	Ident     base.Ident
	Generics  Generics
	Bounds    []GenericBound
}

// TraitImplHeader is the trait part of a trait impl.
type TraitImplHeader struct {
	Defaultness Defaultness
	Safety      Safety
	Polarity    ImplPolarity
	TraitRef    TraitRef
}

// Impl is an inherent impl (OfTrait nil) or trait impl.
type Impl struct {
	Generics  Generics
	Constness Const
	OfTrait   *TraitImplHeader
	SelfTy    *Ty
	Items     []*AssocItem
}

// ItemMacroDef is a macro definition item.
type ItemMacroDef struct {
	Ident base.Ident
	Def   MacroDef
}

// DelegationSourceKind says where a delegation item came from.
type DelegationSourceKind uint8

const (
	DelegationSingle DelegationSourceKind = iota
	DelegationList                        // expanded from a list delegation
	DelegationGlob                        // expanded from a glob delegation
)

// DelegationSource is the origin of a delegation; Expn is the expansion of
// the list delegation for DelegationList.
type DelegationSource struct {
	Kind DelegationSourceKind
	Expn base.ExpnId
}

// Delegation is `reuse <QSelf>::path as rename { body }`.
type Delegation struct {
	ID     NodeId
	QSelf  *QSelf
	Path   Path
	Ident  base.Ident
	Rename base.Ident
	Body   *Block
	Source DelegationSource
}

// DelegationSuffix is one `name as rename` of a list delegation.
type DelegationSuffix struct {
	Ident  base.Ident
	Rename base.Ident
}

// DelegationMac is `reuse prefix::{a, b as c} { body }` or
// `reuse prefix::* { body }` (Glob).
type DelegationMac struct {
	QSelf    *QSelf
	Prefix   Path
	Suffixes []DelegationSuffix
	Glob     bool
	GlobSpan base.Span
	Body     *Block
}

// TestBinderConstraints is the internal `rustc_test_binder` item used by
// rustc's own type system tests.
type TestBinderConstraints struct {
	Generics Generics
	Body     *TestBinderBody
}

// TestBinderBody is a list of test binder items.
type TestBinderBody struct {
	Span  base.Span
	Items []TestBinderItem
}

// TestBinderItemKind is the tag of a TestBinderItem.
type TestBinderItemKind uint8

const (
	TestBinderItemForall TestBinderItemKind = iota
	TestBinderItemExists
	TestBinderItemRegionEquality
	TestBinderItemConstraint
	TestBinderItemPredicate
)

// TestBinderItem is one item of a test binder body; the field matching
// Kind is set.
type TestBinderItem struct {
	Kind           TestBinderItemKind
	Forall         *TestBinderForall
	Exists         *TestBinderExists
	RegionEquality *TestBinderRegionEquality
	Constraint     *TestBinderConstraint
	Predicate      *WherePredicate
}

// TestBinderRegionEquality is `'a == 'b`.
type TestBinderRegionEquality struct {
	Lhs, Rhs Lifetime
}

// TestBinderForall is a universally quantified test binder.
type TestBinderForall struct {
	Span         base.Span
	NodeID       NodeId
	Generics     Generics
	Body         TestBinderBody
	AssertOnExit []*TestBinderConstraint // nil when absent
	HasAssert    bool
}

// TestBinderExists is an existentially quantified test binder.
type TestBinderExists struct {
	Span   base.Span
	NodeID NodeId
	Params []*GenericParam
	Body   TestBinderBody
}

// TestBinderConstraintKind is the tag of a TestBinderConstraint.
type TestBinderConstraintKind uint8

const (
	TestBinderAnd TestBinderConstraintKind = iota
	TestBinderOr
	TestBinderAmbiguity
	TestBinderLifetime
	TestBinderPlaceholderOutlives
	TestBinderAliasOutlives
)

// TestBinderConstraint is a constraint of a test binder. Fields per kind:
// And/Or: Items. Ambiguity: Span. Lifetime: LhsLt, RhsLt.
// PlaceholderOutlives: LhsTy, RhsLt. AliasOutlives: Bound.
type TestBinderConstraint struct {
	Kind  TestBinderConstraintKind
	Items []*TestBinderConstraint
	Span  base.Span
	LhsLt Lifetime
	RhsLt Lifetime
	LhsTy *Ty
	Bound *TestBinderBoundTypeConstraint
}

// TestBinderBoundTypeConstraint is `for<..> Ty: 'a`.
type TestBinderBoundTypeConstraint struct {
	Span   base.Span
	NodeID NodeId
	Params []*GenericParam
	Lhs    *Ty
	Rhs    Lifetime
}

func (*ItemExternCrate) itemKind()       {}
func (*ItemUse) itemKind()               {}
func (*StaticItem) itemKind()            {}
func (*ConstItem) itemKind()             {}
func (*ConstBlockItem) itemKind()        {}
func (*Fn) itemKind()                    {}
func (*ItemMod) itemKind()               {}
func (*ForeignMod) itemKind()            {}
func (*InlineAsm) itemKind()             {}
func (*TyAlias) itemKind()               {}
func (*ItemEnum) itemKind()              {}
func (*ItemStruct) itemKind()            {}
func (*ItemUnion) itemKind()             {}
func (*Trait) itemKind()                 {}
func (*TraitAlias) itemKind()            {}
func (*Impl) itemKind()                  {}
func (*MacCall) itemKind()               {}
func (*ItemMacroDef) itemKind()          {}
func (*Delegation) itemKind()            {}
func (*DelegationMac) itemKind()         {}
func (*TestBinderConstraints) itemKind() {}

func (*ConstItem) assocItemKind()     {}
func (*Fn) assocItemKind()            {}
func (*TyAlias) assocItemKind()       {}
func (*MacCall) assocItemKind()       {}
func (*Delegation) assocItemKind()    {}
func (*DelegationMac) assocItemKind() {}

func (*StaticItem) foreignItemKind() {}
func (*Fn) foreignItemKind()         {}
func (*TyAlias) foreignItemKind()    {}
func (*MacCall) foreignItemKind()    {}

// ItemIdent returns the name an item kind declares, if any.
func ItemIdent(k ItemKind) (base.Ident, bool) {
	switch k := k.(type) {
	case *ItemExternCrate:
		return k.Ident, true
	case *StaticItem:
		return k.Ident, true
	case *ConstItem:
		return k.Ident, true
	case *ConstBlockItem:
		return base.Ident{Name: KwUnderscore}, true
	case *Fn:
		return k.Ident, true
	case *ItemMod:
		return k.Ident, true
	case *TyAlias:
		return k.Ident, true
	case *ItemEnum:
		return k.Ident, true
	case *ItemStruct:
		return k.Ident, true
	case *ItemUnion:
		return k.Ident, true
	case *Trait:
		return k.Ident, true
	case *TraitAlias:
		return k.Ident, true
	case *ItemMacroDef:
		return k.Ident, true
	case *Delegation:
		return k.Ident, true
	}
	return base.Ident{}, false
}

// ItemGenerics returns the generics of an item kind, if it has any.
func ItemGenerics(k ItemKind) *Generics {
	switch k := k.(type) {
	case *ConstItem:
		return &k.Generics
	case *Fn:
		return &k.Generics
	case *TyAlias:
		return &k.Generics
	case *ItemEnum:
		return &k.Generics
	case *ItemStruct:
		return &k.Generics
	case *ItemUnion:
		return &k.Generics
	case *Trait:
		return &k.Generics
	case *TraitAlias:
		return &k.Generics
	case *Impl:
		return &k.Generics
	}
	return nil
}

// ItemDescr describes an item kind as rustc's `ItemKind::descr`.
func ItemDescr(k ItemKind) string {
	switch k.(type) {
	case *ItemExternCrate:
		return "extern crate"
	case *ItemUse:
		return "`use` import"
	case *StaticItem:
		return "static item"
	case *ConstItem:
		return "constant item"
	case *ConstBlockItem:
		return "const block"
	case *Fn:
		return "function"
	case *ForeignMod:
		return "extern block"
	case *ItemMod:
		return "module"
	case *InlineAsm:
		return "global asm item"
	case *TyAlias:
		return "type alias"
	case *ItemEnum:
		return "enum"
	case *ItemStruct:
		return "struct"
	case *ItemUnion:
		return "union"
	case *Trait:
		return "trait"
	case *TraitAlias:
		return "trait alias"
	case *MacCall, *ItemMacroDef, *DelegationMac:
		return "item macro invocation"
	case *Impl:
		return "implementation"
	case *Delegation:
		return "delegated function"
	case *TestBinderConstraints:
		return "test binder constraints"
	}
	return "item"
}
