package hir

import (
	"cmp"
	"slices"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/syntax"
)

// ItemMacro is a `macro_rules!` or `macro` definition (ItemKind::Macro);
// Def is the definition's AST (body tokens and whether it is macro_rules).
type ItemMacro struct {
	Ident base.Ident
	Def   *syntax.MacroDef
	Kinds MacroKinds
}

// DefinedOpaque is one entry of a `#[define_opaque(..)]` attribute.
type DefinedOpaque struct {
	Span  base.Span
	DefId base.DefId
}

// AttributeMap holds the attributes of an owner's nodes by local id
// (rustc's AttributeMap); build it with [NewAttributeMap]. Nodes without
// attributes are absent. An owner decoded from metadata decodes the
// attributes of a node on first access.
type AttributeMap struct {
	// DefineOpaque is the preprocessed `#[define_opaque]` attribute of the
	// owner, nil if absent.
	DefineOpaque []DefinedOpaque

	keys []ItemLocalId // increasing
	vals [][]*syntax.Attribute
	lazy *lazyAttrs // instead of keys and vals
}

// NewAttributeMap returns the attribute map of an owner from the nodes
// with attributes (keys, in any order) and their attributes (vals[i] for
// keys[i]). It takes ownership of both slices.
func NewAttributeMap(keys []ItemLocalId, vals [][]*syntax.Attribute, defineOpaque []DefinedOpaque) AttributeMap {
	if len(keys) != len(vals) {
		base.Bugf("NewAttributeMap: %d keys, %d values", len(keys), len(vals))
	}
	if !slices.IsSorted(keys) {
		perm := make([]int, len(keys))
		for i := range perm {
			perm[i] = i
		}
		slices.SortFunc(perm, func(a, b int) int { return cmp.Compare(keys[a], keys[b]) })
		k, v := make([]ItemLocalId, len(keys)), make([][]*syntax.Attribute, len(keys))
		for i, j := range perm {
			k[i], v[i] = keys[j], vals[j]
		}
		keys, vals = k, v
	}
	for i := 1; i < len(keys); i++ {
		if keys[i] == keys[i-1] {
			base.Bugf("NewAttributeMap: node %d twice", keys[i])
		}
	}
	return AttributeMap{DefineOpaque: defineOpaque, keys: keys, vals: vals}
}

// Get returns the attributes of a node (nil if none).
func (m *AttributeMap) Get(id ItemLocalId) []*syntax.Attribute {
	if m.lazy != nil {
		return m.lazy.get(id)
	}
	if i, ok := slices.BinarySearch(m.keys, id); ok {
		return m.vals[i]
	}
	return nil
}

// All returns the local ids that have attributes, in increasing order, and
// their attributes; the caller must not modify them.
func (m *AttributeMap) All() ([]ItemLocalId, [][]*syntax.Attribute) {
	if m.lazy == nil {
		return m.keys, m.vals
	}
	keys := m.lazy.keys
	vals := make([][]*syntax.Attribute, len(keys))
	for i, l := range keys {
		vals[i] = m.Get(l)
	}
	return keys, vals
}

// Len returns the number of nodes with attributes.
func (m *AttributeMap) Len() int {
	if m.lazy != nil {
		return len(m.lazy.keys)
	}
	return len(m.keys)
}

// lazyAttrs are the attributes of a decoded owner, decoded per node on
// first access. Safe for concurrent use.
type lazyAttrs struct {
	keys []ItemLocalId // increasing
	offs []uint32      // offset of each node's encoding in data
	data []byte
	h    DecodeHooks
	vals []atomic.Pointer[[]*syntax.Attribute]
}

func (l *lazyAttrs) get(id ItemLocalId) []*syntax.Attribute {
	i, ok := slices.BinarySearch(l.keys, id)
	if !ok {
		return nil
	}
	if p := l.vals[i].Load(); p != nil {
		return *p
	}
	a := syntax.DecodeAttrs(codec.NewReader(l.data).At(int(l.offs[i])), l.h)
	if !l.vals[i].CompareAndSwap(nil, &a) {
		return *l.vals[i].Load()
	}
	return a
}
