package middle

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/thir"
)

// The region scope tree of a body (port of rustc_middle/src/middle/region.rs):
// the parent links of the statically describable scopes (thir.Scope) that
// bound the lifetimes of temporaries and variables, used by THIR and MIR
// building for drop scheduling. See rustc's documentation of
// region::Scope for the shape of the tree; destruction scopes are
// represented as enclosing parents of their node scopes. The Scope value
// type lives in package thir so that THIR does not import middle.
//
// Not ported: backwards_incompatible_scope and TempLifetime's
// backwards_incompatible field (lint-only).

// ScopeHirId returns the HirId of the node of scope s in the tree's body,
// false if the tree has no root body (rustc Scope::hir_id).
func (t *ScopeTree) ScopeHirId(s thir.Scope) (hir.HirId, bool) {
	if !t.RootBody.IsValid() {
		return hir.InvalidHirId, false
	}
	return hir.HirId{Owner: t.RootBody.Owner, Local: s.LocalId}, true
}

// ScopeTree is the region scope tree of one body (rustc ScopeTree). It is
// built single-threaded by the region resolver with the Record* methods
// and immutable afterwards. It belongs to the THIR of its body
// (ThirBody.ScopeTree) and is released with it.
//
// Storage is dense (perf design R5): one record per HIR node id of the
// body, in a slice indexed by ItemLocalId relative to the smallest id
// seen, holding the parents of the node's Node and Destruction scopes; the
// rarer data (variable scopes, parents of call-site, arguments, if-then
// and match-guard scopes, extended temporary scopes, remainder scopes of
// blocks) is in side slices. Small bodies fit the arrays
// embedded in the tree; the zero value (after Init) is an empty tree.
type ScopeTree struct {
	// RootBody is the HirId of the body's value expression;
	// hir.InvalidHirId if the tree is empty.
	RootBody hir.HirId

	base   hir.ItemLocalId
	nodes  []scopeNode
	extras []scopeExtra
	// rems holds the parents of the remainder scopes of the blocks, in a
	// range per block (scopeExtra.remBase/remLen).
	rems []packedScope

	smallNodes  [24]scopeNode
	smallExtras [6]scopeExtra
	smallRems   [4]packedScope
}

// packedScope is a thir.Scope in 8 bytes: the kind in the low 3 bits of d,
// the first statement index of a remainder above them.
type packedScope struct {
	id hir.ItemLocalId
	d  uint32
}

func pack(s thir.Scope) packedScope {
	if s.Data.FirstStatementIndex >= 1<<29 {
		base.Bugf("middle: statement index %d too large", s.Data.FirstStatementIndex)
	}
	return packedScope{s.LocalId, uint32(s.Data.Kind) | s.Data.FirstStatementIndex<<3}
}

func (p packedScope) unpack() thir.Scope {
	return thir.Scope{LocalId: p.id, Data: thir.ScopeData{Kind: thir.ScopeDataKind(p.d & 7), FirstStatementIndex: p.d >> 3}}
}

// scopeNode is the record of one HIR node id (24 bytes).
type scopeNode struct {
	nodeParent packedScope // parent of the Node scope
	dtorParent packedScope // parent of the Destruction scope
	extra      int32       // index+1 of the scopeExtra record, 0 if none
	flags      scopeFlags
}

// scopeExtra is the rarely needed part of a node's record.
type scopeExtra struct {
	// a is the parent of the node's CallSite, IfThen, IfThenRescope or
	// MatchGuard scope (a node has at most one of them), b of its
	// Arguments scope.
	a, b     packedScope
	extTemp  packedScope // extended temporary scope of the expression
	varScope packedScope // scope the variable (a binding) is declared in
	// remBase/remLen locate the parents of the block's remainder scopes
	// in ScopeTree.rems.
	remBase, remLen int32
}

type scopeFlags uint16

const (
	hasNodeParent scopeFlags = 1 << iota
	hasDtorParent
	hasVarScope
	hasExtTemp       // extTemp is recorded
	extTempScope     // the extended temporary scope exists (else: never dropped)
	hasA             // extra.a is the parent of the scope of kind aKind
	hasArgs          // extra.b is the parent of the Arguments scope
	aKindShift   = 8 // the kind of the scope extra.a belongs to
)

// NewScopeTree returns an empty tree for the body rootBody.
func NewScopeTree(rootBody hir.HirId) *ScopeTree {
	t := new(ScopeTree)
	t.Init(rootBody)
	return t
}

// Init makes t, a zero ScopeTree, an empty tree for the body rootBody.
func (t *ScopeTree) Init(rootBody hir.HirId) {
	t.RootBody = rootBody
	t.base, t.nodes, t.extras, t.rems = 0, nil, nil, nil
}

// Reserve sizes the tree for the node ids lo..hi (an estimate: other ids
// still grow it).
func (t *ScopeTree) Reserve(lo, hi hir.ItemLocalId) {
	if len(t.nodes) != 0 || hi < lo {
		return
	}
	t.base = lo
	n := int(hi-lo) + 1
	if n <= len(t.smallNodes) {
		t.nodes = t.smallNodes[:n:n]
	} else {
		t.nodes = make([]scopeNode, n)
	}
}

// node returns the record of id, nil if none was created.
func (t *ScopeTree) node(id hir.ItemLocalId) *scopeNode {
	if id < t.base || int(id-t.base) >= len(t.nodes) {
		return nil
	}
	return &t.nodes[id-t.base]
}

// extra returns the extra record of n, nil if none.
func (t *ScopeTree) extra(n *scopeNode) *scopeExtra {
	if n == nil || n.extra == 0 {
		return nil
	}
	return &t.extras[n.extra-1]
}

// slot returns the record of id, growing the table to cover it.
func (t *ScopeTree) slot(id hir.ItemLocalId) *scopeNode {
	switch {
	case len(t.nodes) == 0:
		t.base = id
		t.nodes = t.smallNodes[:1]
	case id < t.base:
		// Ids are mostly visited in increasing order; a smaller one
		// re-bases the table.
		n := int(t.base-id) + len(t.nodes)
		grown := make([]scopeNode, n, max(n, 2*len(t.nodes)))
		copy(grown[t.base-id:], t.nodes)
		t.nodes, t.base = grown, id
	case int(id-t.base) >= len(t.nodes):
		n := int(id-t.base) + 1
		if n > cap(t.nodes) {
			grown := make([]scopeNode, n, max(n, 2*cap(t.nodes)))
			copy(grown, t.nodes)
			t.nodes = grown
		}
		t.nodes = t.nodes[:n]
	}
	return &t.nodes[id-t.base]
}

// extraSlot returns the extra record of id, creating it.
func (t *ScopeTree) extraSlot(id hir.ItemLocalId) *scopeExtra {
	n := t.slot(id)
	if n.extra == 0 {
		if t.extras == nil {
			t.extras = t.smallExtras[:0]
		}
		t.extras = append(t.extras, scopeExtra{})
		n.extra = int32(len(t.extras))
	}
	return &t.extras[n.extra-1]
}

// ReserveRemainders makes room for the remainder scopes of the first n
// statements of block (an optimization: recording grows the room too).
func (t *ScopeTree) ReserveRemainders(block hir.ItemLocalId, n int) {
	if e := t.extraSlot(block); int(e.remLen) < n {
		t.growRemainders(e, n)
	}
}

func (t *ScopeTree) growRemainders(e *scopeExtra, n int) {
	if t.rems == nil {
		t.rems = t.smallRems[:0]
	}
	start := len(t.rems)
	t.rems = slices.Grow(t.rems, n)[:start+n]
	clear(t.rems[start:])
	copy(t.rems[start:], t.rems[e.remBase:e.remBase+e.remLen])
	e.remBase, e.remLen = int32(start), int32(n)
}

// RecordScopeParent records parent as the enclosing scope of child
// (nothing if hasParent is false). Each child gets at most one parent.
func (t *ScopeTree) RecordScopeParent(child thir.Scope, parent thir.Scope, hasParent bool) {
	if !hasParent {
		return
	}
	if _, dup := t.OptEnclScope(child); dup {
		base.Bugf("middle: scope %v already has a parent", child)
	}
	p := pack(parent)
	switch k := child.Data.Kind; k {
	case thir.ScopeNode:
		n := t.slot(child.LocalId)
		n.nodeParent, n.flags = p, n.flags|hasNodeParent
	case thir.ScopeDestruction:
		n := t.slot(child.LocalId)
		n.dtorParent, n.flags = p, n.flags|hasDtorParent
	case thir.ScopeArguments:
		t.extraSlot(child.LocalId).b = p
		t.slot(child.LocalId).flags |= hasArgs
	case thir.ScopeRemainder:
		e := t.extraSlot(child.LocalId)
		i := int(child.Data.FirstStatementIndex)
		if i >= int(e.remLen) {
			t.growRemainders(e, max(i+1, 2*int(e.remLen)))
		}
		// The id is stored plus one: a zero slot is unset.
		t.rems[int(e.remBase)+i] = packedScope{p.id + 1, p.d}
	default:
		n := t.slot(child.LocalId)
		if n.flags&hasA != 0 {
			base.Bugf("middle: node %d has two of the call-site/if-then/guard scopes", child.LocalId)
		}
		t.extraSlot(child.LocalId).a = p
		n = t.slot(child.LocalId)
		n.flags |= hasA | scopeFlags(k)<<aKindShift
	}
}

// RecordVarScope records the scope variable var is declared in.
func (t *ScopeTree) RecordVarScope(v hir.ItemLocalId, lifetime thir.Scope) {
	if v == lifetime.LocalId {
		base.Bugf("middle: variable %d is its own scope", v)
	}
	t.extraSlot(v).varScope = pack(lifetime)
	t.slot(v).flags |= hasVarScope
}

// RecordExtendedTempScope records the extended temporary scope of the
// expression v; ok false means its temporaries are never dropped.
func (t *ScopeTree) RecordExtendedTempScope(v hir.ItemLocalId, lifetime thir.Scope, ok bool) {
	if ok && v == lifetime.LocalId {
		base.Bugf("middle: expression %d is its own temporary scope", v)
	}
	t.extraSlot(v).extTemp = pack(lifetime)
	n := t.slot(v)
	n.flags = (n.flags | hasExtTemp) &^ extTempScope
	if ok {
		n.flags |= extTempScope
	}
}

// OptEnclScope returns the narrowest scope enclosing id.
func (t *ScopeTree) OptEnclScope(id thir.Scope) (thir.Scope, bool) {
	n := t.node(id.LocalId)
	if n == nil {
		return thir.Scope{}, false
	}
	var p packedScope
	switch k := id.Data.Kind; k {
	case thir.ScopeNode:
		if n.flags&hasNodeParent == 0 {
			return thir.Scope{}, false
		}
		p = n.nodeParent
	case thir.ScopeDestruction:
		if n.flags&hasDtorParent == 0 {
			return thir.Scope{}, false
		}
		p = n.dtorParent
	case thir.ScopeArguments:
		if n.flags&hasArgs == 0 {
			return thir.Scope{}, false
		}
		p = t.extra(n).b
	case thir.ScopeRemainder:
		e := t.extra(n)
		i := int(id.Data.FirstStatementIndex)
		if e == nil || i >= int(e.remLen) || t.rems[int(e.remBase)+i].id == 0 {
			return thir.Scope{}, false
		}
		r := t.rems[int(e.remBase)+i]
		p = packedScope{r.id - 1, r.d}
	default:
		if n.flags&hasA == 0 || thir.ScopeDataKind(n.flags>>aKindShift) != k {
			return thir.Scope{}, false
		}
		p = t.extra(n).a
	}
	return p.unpack(), true
}

// VarScope returns the scope of the local variable varId.
func (t *ScopeTree) VarScope(varId hir.ItemLocalId) (thir.Scope, bool) {
	if n := t.node(varId); n != nil && n.flags&hasVarScope != 0 {
		return t.extra(n).varScope.unpack(), true
	}
	return thir.Scope{}, false
}

// IsSubscopeOf reports whether subscope equals or is lexically nested in
// superscope.
func (t *ScopeTree) IsSubscopeOf(subscope, superscope thir.Scope) bool {
	s := subscope
	for s != superscope {
		p, ok := t.OptEnclScope(s)
		if !ok {
			return false
		}
		s = p
	}
	return true
}

// DefaultTemporaryScope returns the scope of non-lifetime-extended
// temporaries created in inner: the innermost enclosing scope whose parent
// is a destruction scope, or the innermost enclosing IfThenRescope /
// MatchGuard scope. It is an internal compiler error if there is none.
func (t *ScopeTree) DefaultTemporaryScope(inner thir.Scope) thir.Scope {
	id := inner
	for {
		p, ok := t.OptEnclScope(id)
		if !ok {
			break
		}
		switch p.Data.Kind {
		case thir.ScopeDestruction:
			return id
		case thir.ScopeIfThenRescope, thir.ScopeMatchGuard:
			return p
		}
		id = p
	}
	base.Bugf("middle: no enclosing temporary scope for %v", inner)
	return thir.Scope{}
}

// TemporaryScope returns the scope in which the temporaries created by
// expression exprId are dropped (rustc temporary_scope's temp_lifetime).
// ok is false for temporaries extended by a const, static or const block,
// which are never dropped.
func (t *ScopeTree) TemporaryScope(exprId hir.ItemLocalId) (scope thir.Scope, ok bool) {
	if n := t.node(exprId); n != nil && n.flags&hasExtTemp != 0 {
		return t.extra(n).extTemp.unpack(), n.flags&extTempScope != 0
	}
	return t.DefaultTemporaryScope(thir.NodeScope(exprId)), true
}
