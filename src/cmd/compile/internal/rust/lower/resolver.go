// Package lower is AST → HIR lowering (a port of rustc_ast_lowering): the
// provider of the hir_owner query. Owners are lowered lazily, one at a
// time, from the fully expanded AST and the per-owner results of name
// resolution, which reach this package through the [Resolver] interface
// (implemented by package resolve). Lowering allocates no DefIds and is
// deterministic, so racing computations of the same owner are harmless.
//
// Lifetimes are erased (design §1): lifetime parameters, arguments,
// bounds, elision and `for<'a>` binders produce no HIR nodes.
package lower

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// Resolver gives lowering access to one crate's expanded AST and name
// resolution results (the lowering-relevant subset of rustc's
// ResolverAstLowering). Owner may be called concurrently from many
// goroutines.
type Resolver interface {
	// Owner returns the AST of the HIR owner def (an item, trait item,
	// impl item, foreign item, nested use tree's enclosing item or crate
	// root) together with the late resolution results for the nodes inside
	// it. It is called at most once per lowering of def; the result is
	// used by one goroutine only.
	Owner(tcx *middle.Ctxt, def base.DefId) OwnerResolution
}

// AstOwnerKind says which field of an [AstOwner] is set.
type AstOwnerKind uint8

const (
	AstOwnerCrate AstOwnerKind = iota
	AstOwnerItem
	AstOwnerTraitItem
	AstOwnerImplItem
	AstOwnerForeignItem
)

// AstOwner is the AST node of a HIR owner (rustc's AstOwner). Lowering
// never descends into nested owners (items in modules and blocks, assoc
// items, foreign items): it only references them through
// [OwnerResolution.DefId] of their NodeId.
type AstOwner struct {
	Kind    AstOwnerKind
	Crate   *syntax.Crate       // AstOwnerCrate
	Item    *syntax.Item        // AstOwnerItem
	Assoc   *syntax.AssocItem   // AstOwnerTraitItem, AstOwnerImplItem
	Foreign *syntax.ForeignItem // AstOwnerForeignItem
	// Body is the forced body of a lazy fn owner (its Fn.Body is nil and
	// Fn.Lazy set), Init the forced body or initializer of a lazy const or
	// static owner; nil otherwise. Forcing does not write into the AST, and
	// only the owner's own body can be lazy (owners nested in a forced body
	// are fully parsed).
	Body *syntax.Block
	Init *syntax.Expr
}

// Res is a resolution as name resolution reports it: a hir.Res, except
// that a local variable (R.Kind == hir.ResLocal) is identified by the
// NodeId of its binding pattern (Binding; R.Local is ignored). Lowering
// maps the binding to its HirId.
type Res struct {
	R       hir.Res
	Binding syntax.NodeId
}

// PartialRes is a path resolution: the resolution of a prefix of the path
// plus the number of trailing segments left to type checking (rustc's
// PartialRes).
type PartialRes struct {
	Base               Res
	UnresolvedSegments int
}

// SyntheticConst names an anonymous constant that rustc's lowering creates
// a definition for on the fly. Here the def collector of package resolve
// creates those definitions ahead of time, keyed by an AST NodeId.
type SyntheticConst uint8

const (
	// SyntheticLegacyConstArg is the anon const wrapping an argument moved
	// into the generic args of a `#[rustc_legacy_const_generics]` call
	// (callee in another crate); key: the argument expression's NodeId.
	SyntheticLegacyConstArg SyntheticConst = iota
	// SyntheticConstPathArg is the anon const of a generic argument written
	// as a plain path type (`f::<N>()`) that resolves in the value
	// namespace to something other than a const parameter; key: the Ty's
	// NodeId.
	SyntheticConstPathArg
	// SyntheticPatTyRangeMin and SyntheticPatTyRangeMax are the
	// `RangeMin`/`RangeMax` lang-item constants filling a missing start/end
	// of a pattern-type range (`u32 is 1..`); key: the TyPattern's NodeId.
	SyntheticPatTyRangeMin
	SyntheticPatTyRangeMax
)

// OwnerResolution is the per-owner part of name resolution: the AST node
// plus the results of resolving the paths, locals and labels inside it
// (rustc's PerOwnerResolverData plus the owner's entries of the crate-wide
// partial_res_map). All NodeIds are those of nodes inside the owner (or the
// owner's own NodeId). Methods return false/nil for nodes without an entry.
type OwnerResolution interface {
	// Ast returns the owner's AST node.
	Ast() AstOwner

	// PartialRes returns the resolution recorded for a NodeId: paths of
	// types, expressions, patterns, struct expressions/patterns, trait refs,
	// `use` globs and nested-use prefixes (keyed by the use tree's NodeId),
	// identifier patterns (a binding resolves to Res{ResLocal, Binding:
	// own id}; a later occurrence of the same binding in an or-pattern to
	// the first one; an identifier naming a unit struct/variant/const to its
	// definition), each path segment (keyed by the segment's NodeId), the
	// implicit `self` type (TyImplicitSelf's NodeId), impl items of trait
	// impls (the item's NodeId → the implemented trait item), `sym`
	// operands, `#[define_opaque]` paths and `impl(in path)`/`mut(in path)`
	// restriction paths (keyed by their NodeIds).
	PartialRes(id syntax.NodeId) (PartialRes, bool)

	// ImportRes returns the per-namespace resolutions of a simple `use`
	// leaf (keyed by the NodeId of the item or of the nested use tree);
	// absent namespaces hold hir.ResNone.
	ImportRes(id syntax.NodeId) (hir.PerNS[hir.Res], bool)

	// LabelRes returns the NodeId of the loop expression or block targeted
	// by a labeled `break`/`continue` (keyed by the break/continue
	// expression's NodeId). Labeled blocks are identified by the Block's
	// NodeId, loops by the loop expression's NodeId.
	LabelRes(id syntax.NodeId) (syntax.NodeId, bool)

	// DefId returns the definition the def collector created for a NodeId:
	// nested owners (items, assoc items, foreign items, nested use trees),
	// closures and coroutines (the closure expression's NodeId, the
	// CoroutineMarker.ClosureID of async/gen fns, closures and blocks),
	// anon consts and inline consts (AnonConst.ID), generic params,
	// argument-position const params (Param.ID), `impl Trait` (the
	// TyImplTrait.ID for both synthetic type params and opaque types; the
	// CoroutineMarker.ReturnImplTraitID for async fn return opaques),
	// fields, variants and constructors (VariantData.CtorID).
	DefId(id syntax.NodeId) (base.DefId, bool)

	// SyntheticDefId returns the definition of a lowering-synthesized anon
	// const (see [SyntheticConst]).
	SyntheticDefId(kind SyntheticConst, id syntax.NodeId) (base.DefId, bool)

	// TraitMap returns the traits in scope at a method call (the
	// MethodCall expression's NodeId) or at a path expression/pattern/type
	// whose resolution leaves segments to type checking (the node's NodeId).
	TraitMap(id syntax.NodeId) []hir.TraitCandidate
}
