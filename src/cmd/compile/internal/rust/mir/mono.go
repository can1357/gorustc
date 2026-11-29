package mir

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// MonoItemKind is the variant of a [MonoItem].
type MonoItemKind uint8

const (
	// MonoFn: the function Instance.
	MonoFn MonoItemKind = iota
	// MonoStatic: the static Def.
	MonoStatic
	// MonoGlobalAsm: the `global_asm!` item Def.
	MonoGlobalAsm
)

// MonoItem is a unit of code generation (rustc MonoItem). It is
// comparable.
type MonoItem struct {
	Kind     MonoItemKind
	Instance ty.Instance
	Def      base.DefId
}

// MonoFnItem returns MonoItem::Fn(i).
func MonoFnItem(i ty.Instance) MonoItem { return MonoItem{Kind: MonoFn, Instance: i} }

// MonoStaticItem returns MonoItem::Static(def).
func MonoStaticItem(def base.DefId) MonoItem { return MonoItem{Kind: MonoStatic, Def: def} }

// MonoGlobalAsmItem returns MonoItem::GlobalAsm(def).
func MonoGlobalAsmItem(def base.DefId) MonoItem { return MonoItem{Kind: MonoGlobalAsm, Def: def} }

// DefId returns the def of the item.
func (m MonoItem) DefId() base.DefId {
	if m.Kind == MonoFn {
		return m.Instance.DefId()
	}
	return m.Def
}

// InstantiationMode says how a mono item is instantiated in object files
// (rustc InstantiationMode).
type InstantiationMode uint8

const (
	// GloballyShared: one copy with external linkage.
	GloballyShared InstantiationMode = iota
	// GloballySharedMayConflict: one copy whose symbol needs extra
	// mangling because other crates may have a local copy.
	GloballySharedMayConflict
	// LocalCopy: each codegen unit using it gets an internal copy.
	LocalCopy
)

// Linkage is the object-file linkage of a symbol (rustc
// rustc_hir::attrs::Linkage).
type Linkage uint8

const (
	LinkageExternal Linkage = iota
	LinkageAvailableExternally
	LinkageCommon
	LinkageExternalWeak
	LinkageInternal
	LinkageLinkOnceAny
	LinkageLinkOnceODR
	LinkageWeakAny
	LinkageWeakODR
)

// Visibility is the dynamic-linking visibility of a symbol (rustc
// mono::Visibility).
type Visibility uint8

const (
	VisibilityDefault Visibility = iota
	VisibilityHidden
	VisibilityProtected
)

// MonoItemData is the placement of an item in a codegen unit (rustc
// MonoItemData).
type MonoItemData struct {
	Inlined      bool
	Linkage      Linkage
	Visibility   Visibility
	SizeEstimate int
}

// CodegenUnit is a group of mono items compiled together (rustc
// CodegenUnit). Items keeps insertion order.
type CodegenUnit struct {
	Name         string
	Items        []MonoItem
	Data         map[MonoItem]MonoItemData
	SizeEstimate int
	Primary      bool
}

// NewCodegenUnit returns an empty unit.
func NewCodegenUnit(name string) *CodegenUnit {
	return &CodegenUnit{Name: name, Data: make(map[MonoItem]MonoItemData)}
}

// Add places item with data, keeping the first placement of duplicates.
func (c *CodegenUnit) Add(item MonoItem, data MonoItemData) {
	if _, ok := c.Data[item]; ok {
		return
	}
	c.Items = append(c.Items, item)
	c.Data[item] = data
	c.SizeEstimate += data.SizeEstimate
}

// CollectionMode selects which items the mono collector walks (rustc
// CollectionMode).
type CollectionMode uint8

const (
	// UsedItems: items used by the code that is actually generated.
	UsedItems CollectionMode = iota
	// MentionedItems: items mentioned anywhere in the body, for
	// post-mono error checking.
	MentionedItems
)
