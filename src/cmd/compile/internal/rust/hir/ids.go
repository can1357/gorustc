// Package hir is the high-level intermediate representation of Rust: the
// resolved, desugared tree produced by AST lowering and consumed by item
// collection (package collect) and body type checking (package typeck).
//
// It is a port of rustc_hir (hir.rs, def.rs, intravisit.rs, pat_util.rs)
// plus the parts of rustc_hir_id and rustc_ast_ir it needs, with these
// deliberate differences:
//
//   - Lifetimes are erased. There are no lifetime nodes, lifetime generic
//     parameters or arguments, `for<...>` binders, outlives bounds or
//     precise-capturing lifetimes anywhere in the tree.
//   - Diagnostics-only data (error-recovery flags, most modifier spans,
//     ErrorGuaranteed payloads) is dropped.
//   - The program is compiled as a whole, so every LocalDefId of rustc is a
//     [base.DefId] here.
//
// Storage is owner-based as in rustc: every item-like (item, trait item,
// impl item, foreign item, crate root) is an owner whose nodes are numbered
// densely by [ItemLocalId]; see [OwnerNodes] and [OwnerInfo].
package hir

import (
	"fmt"

	"cmd/compile/internal/rust/base"
)

// ItemLocalId numbers the HIR nodes of one owner densely, starting at 0 for
// the owner itself.
type ItemLocalId uint32

// InvalidLocalId marks an absent local id (e.g. the parent of an owner node).
const InvalidLocalId ItemLocalId = ^ItemLocalId(0)

// HirId identifies a HIR node program-wide: the owner definition plus the
// node's index inside that owner.
type HirId struct {
	Owner base.DefId
	Local ItemLocalId
}

// InvalidHirId is the HirId used where no node applies.
var InvalidHirId = HirId{Owner: base.NoDef, Local: InvalidLocalId}

// MakeOwnerHirId returns the HirId of an owner's own node.
func MakeOwnerHirId(owner base.DefId) HirId { return HirId{Owner: owner} }

// IsOwner reports whether id names an owner node.
func (id HirId) IsOwner() bool { return id.Local == 0 }

// IsValid reports whether id names a node.
func (id HirId) IsValid() bool { return id.Local != InvalidLocalId }

// ExpectOwner returns the owner of an owner node's id and panics otherwise.
func (id HirId) ExpectOwner() base.DefId {
	if id.Local != 0 {
		base.Bugf("HirId %v is not an owner", id)
	}
	return id.Owner
}

func (id HirId) String() string {
	if !id.IsValid() {
		return "HirId(invalid)"
	}
	return fmt.Sprintf("HirId(%d:%d.%d)", id.Owner.Krate, id.Owner.Index, id.Local)
}

// BodyId names a body: it is the HirId of the body's value expression.
type BodyId struct {
	HirId HirId
}

// ItemId references a nested item owner from its parent.
type ItemId struct{ OwnerId base.DefId }

// HirId returns the item's owner HirId.
func (i ItemId) HirId() HirId { return MakeOwnerHirId(i.OwnerId) }

// TraitItemId references a trait item owner from its trait.
type TraitItemId struct{ OwnerId base.DefId }

// HirId returns the trait item's owner HirId.
func (i TraitItemId) HirId() HirId { return MakeOwnerHirId(i.OwnerId) }

// ImplItemId references an impl item owner from its impl.
type ImplItemId struct{ OwnerId base.DefId }

// HirId returns the impl item's owner HirId.
func (i ImplItemId) HirId() HirId { return MakeOwnerHirId(i.OwnerId) }

// ForeignItemId references a foreign item owner from its extern block.
type ForeignItemId struct{ OwnerId base.DefId }

// HirId returns the foreign item's owner HirId.
func (i ForeignItemId) HirId() HirId { return MakeOwnerHirId(i.OwnerId) }
