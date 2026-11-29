package middle

import (
	"fmt"
	"iter"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/syntax"
)

// The HIR map: typed accessors over the HIR queries with rustc's names
// (rustc_middle/src/hir/map.rs and hir/mod.rs, the `hir_*` methods of
// TyCtxt).

// OptHirOwnerNodes returns the nodes of owner def, or nil if def is not an
// owner (rustc opt_hir_owner_nodes).
func (tcx *Ctxt) OptHirOwnerNodes(def base.DefId) *hir.OwnerNodes {
	if !tcx.IsHirOwner(def) {
		return nil
	}
	info := HirOwnerQuery.Get(tcx, def)
	if info == nil {
		return nil
	}
	tcx.RecordOwnerSig(def)
	return info.Nodes
}

// HirOwnerInfo returns everything lowering produced for owner def.
func (tcx *Ctxt) HirOwnerInfo(def base.DefId) *hir.OwnerInfo {
	if !tcx.IsHirOwner(def) {
		base.Bugf("middle: %s is not a HIR owner", tcx.DefPathDebugStr(def))
	}
	info := HirOwnerQuery.Get(tcx, def)
	if info == nil {
		base.Bugf("middle: no HIR for owner %s", tcx.DefPathDebugStr(def))
	}
	// Dependency recording: owner-level reads count as signature reads;
	// HirBody and HirNode of nodes inside bodies add the bodies.
	tcx.RecordOwnerSig(def)
	return info
}

// HirOwnerNodes returns the nodes of owner def (rustc hir_owner_nodes).
func (tcx *Ctxt) HirOwnerNodes(def base.DefId) *hir.OwnerNodes { return tcx.HirOwnerInfo(def).Nodes }

// HirOwnerNode returns the root node of owner def (rustc hir_owner_node /
// expect_hir_owner_node).
func (tcx *Ctxt) HirOwnerNode(def base.DefId) hir.OwnerNode {
	return tcx.HirOwnerNodes(def).OwnerNode()
}

// HirAttrMap returns the attributes of the nodes of owner def (rustc
// hir_attr_map).
func (tcx *Ctxt) HirAttrMap(owner base.DefId) *hir.AttributeMap {
	return &tcx.HirOwnerInfo(owner).Attrs
}

// InScopeTraits returns the traits in scope at node id (rustc
// in_scope_traits).
func (tcx *Ctxt) InScopeTraits(id hir.HirId) []hir.TraitCandidate {
	return tcx.HirOwnerInfo(id.Owner).TraitsAt(id.Local)
}

// LocalDefIdToHirId returns the HIR node of def (rustc
// local_def_id_to_hir_id).
func (tcx *Ctxt) LocalDefIdToHirId(def base.DefId) hir.HirId {
	if tcx.IsHirOwner(def) {
		return hir.MakeOwnerHirId(def)
	}
	return LocalDefIdToHirIdQuery.Get(tcx, def)
}

// HirNode returns the node with HirId id (rustc hir_node).
func (tcx *Ctxt) HirNode(id hir.HirId) hir.Node {
	o := tcx.HirOwnerNodes(id.Owner)
	if id.Local != 0 && tcx.recording() && nodeInBody(o, id.Local) {
		tcx.RecordOwnerBody(id.Owner)
	}
	return o.NodeAt(id.Local)
}

// nodeInBody reports whether node l of o lies inside a body (expression-
// level nodes, or types, paths and the like nested in one), for
// dependency recording.
func nodeInBody(o *hir.OwnerNodes, l hir.ItemLocalId) bool {
	for {
		switch o.NodeAt(l).(type) {
		case *hir.Expr, *hir.Stmt, *hir.Block, *hir.Pat, *hir.PatField, *hir.PatExpr, *hir.Arm,
			*hir.LetStmt, *hir.ExprField, *hir.Param, *hir.ConstBlock, *hir.AnonConst:
			return true
		case *hir.Item, *hir.TraitItem, *hir.ImplItem, *hir.ForeignItem, *hir.Crate, *hir.GenericParam,
			*hir.WherePredicate, *hir.FieldDef, *hir.Variant, *hir.VariantData, *hir.OpaqueTy, *hir.UseTree:
			return false
		}
		if l == 0 {
			return false
		}
		l = o.ParentAt(l)
	}
}

// HirNodeByDefId returns the node of def (rustc hir_node_by_def_id).
func (tcx *Ctxt) HirNodeByDefId(def base.DefId) hir.Node {
	return tcx.HirNode(tcx.LocalDefIdToHirId(def))
}

// HirGetIfLocal returns the HIR node of def; false for definitions without
// HIR (rustc hir_get_if_local; every definition is local here, but
// synthetic definitions have no source node).
func (tcx *Ctxt) HirGetIfLocal(def base.DefId) (hir.Node, bool) {
	n := tcx.HirNodeByDefId(def)
	if _, synth := n.(*hir.Synthetic); synth {
		return nil, false
	}
	return n, true
}

// HirOwnerParent returns the HirId of the node owner is nested in: the
// block or other node of the enclosing owner for items in bodies, the
// enclosing owner's node otherwise, and the owner itself for crate roots
// (rustc hir_owner_parent).
func (tcx *Ctxt) HirOwnerParent(owner base.DefId) hir.HirId {
	p, ok := tcx.OptParent(owner)
	if !ok {
		return hir.MakeOwnerHirId(owner)
	}
	po := tcx.LocalDefIdToHirId(p).Owner
	local, _ := tcx.HirOwnerInfo(po).ParentOf(owner)
	return hir.HirId{Owner: po, Local: local}
}

// ParentHirId returns the parent of node id; the crate root is its own
// parent (rustc parent_hir_id).
func (tcx *Ctxt) ParentHirId(id hir.HirId) hir.HirId {
	if id.Local == 0 {
		return tcx.HirOwnerParent(id.Owner)
	}
	return hir.HirId{Owner: id.Owner, Local: tcx.HirOwnerNodes(id.Owner).ParentAt(id.Local)}
}

// ParentHirNode returns the parent node of id (rustc parent_hir_node).
func (tcx *Ctxt) ParentHirNode(id hir.HirId) hir.Node { return tcx.HirNode(tcx.ParentHirId(id)) }

// HirParentIdIter yields the ancestors of id, nearest first, up to and
// including the crate root, crossing owner boundaries (rustc
// hir_parent_id_iter).
func (tcx *Ctxt) HirParentIdIter(id hir.HirId) iter.Seq[hir.HirId] {
	return func(yield func(hir.HirId) bool) {
		cur := id
		for {
			p := tcx.ParentHirId(cur)
			if p == cur {
				return
			}
			if !yield(p) {
				return
			}
			cur = p
		}
	}
}

// HirParentIter yields the ancestors of id with their nodes (rustc
// hir_parent_iter).
func (tcx *Ctxt) HirParentIter(id hir.HirId) iter.Seq2[hir.HirId, hir.Node] {
	return func(yield func(hir.HirId, hir.Node) bool) {
		for p := range tcx.HirParentIdIter(id) {
			if !yield(p, tcx.HirNode(p)) {
				return
			}
		}
	}
}

// HirParentOwnerIter yields the owners enclosing id, nearest first, ending
// with the crate root (rustc hir_parent_owner_iter).
func (tcx *Ctxt) HirParentOwnerIter(id hir.HirId) iter.Seq2[base.DefId, hir.OwnerNode] {
	return func(yield func(base.DefId, hir.OwnerNode) bool) {
		cur := id
		for {
			var parent hir.HirId
			if cur.Local != 0 {
				parent = hir.MakeOwnerHirId(cur.Owner)
			} else {
				parent = tcx.HirOwnerParent(cur.Owner)
				if parent == cur {
					return
				}
				parent = hir.MakeOwnerHirId(parent.Owner)
			}
			cur = parent
			if !yield(cur.Owner, tcx.HirOwnerNode(cur.Owner)) {
				return
			}
		}
	}
}

// HirGetParentItem returns the owner of id, or for an owner the enclosing
// owner (rustc hir_get_parent_item).
func (tcx *Ctxt) HirGetParentItem(id hir.HirId) base.DefId {
	if id.Local != 0 {
		return id.Owner
	}
	for def := range tcx.HirParentOwnerIter(id) {
		return def
	}
	return CrateRoot(id.Owner.Krate)
}

// ParentModuleFromDefId returns the module containing def; a crate root is
// its own (rustc parent_module_from_def_id).
func (tcx *Ctxt) ParentModuleFromDefId(def base.DefId) base.DefId {
	for {
		p, ok := tcx.OptParent(def)
		if !ok {
			return def
		}
		def = p
		if tcx.DefKind(def) == base.DefMod {
			return def
		}
	}
}

// IsForeignItem reports whether def is an item of an extern block (rustc
// is_foreign_item).
func (tcx *Ctxt) IsForeignItem(def base.DefId) bool {
	p, ok := tcx.OptParent(def)
	return ok && tcx.DefKind(p) == base.DefForeignMod
}

// HirGetForeignAbi returns the ABI of the extern block containing foreign
// item id (rustc hir_get_foreign_abi).
func (tcx *Ctxt) HirGetForeignAbi(id hir.HirId) hir.ExternAbi {
	parent := tcx.HirGetParentItem(id)
	if it, ok := tcx.HirOwnerNode(parent).(*hir.Item); ok {
		if fm, ok := it.Kind.(*hir.ItemForeignMod); ok {
			return fm.Abi
		}
	}
	base.Bugf("middle: expected foreign mod as parent of %v", id)
	return 0
}

// HirBody returns a body (rustc hir_body).
func (tcx *Ctxt) HirBody(id hir.BodyId) *hir.Body {
	o := tcx.HirOwnerNodes(id.HirId.Owner)
	tcx.RecordOwnerBody(id.HirId.Owner)
	return o.Body(id)
}

// HirBodyOwner returns the node owning body id (rustc hir_body_owner).
func (tcx *Ctxt) HirBodyOwner(id hir.BodyId) hir.HirId { return tcx.ParentHirId(id.HirId) }

// HirBodyOwnerDefId returns the definition owning body id (rustc
// hir_body_owner_def_id).
func (tcx *Ctxt) HirBodyOwnerDefId(id hir.BodyId) base.DefId {
	def, _, ok := hir.AssociatedBody(tcx.ParentHirNode(id.HirId))
	if !ok {
		base.Bugf("middle: body %v has no owner", id.HirId)
	}
	return def
}

// HirBodyIdOf returns the body def owns, if any.
func (tcx *Ctxt) HirBodyIdOf(def base.DefId) (hir.BodyId, bool) {
	n, ok := tcx.HirGetIfLocal(def)
	if !ok {
		return hir.BodyId{}, false
	}
	return hir.NodeBodyId(n)
}

// HirMaybeBodyOwnedBy returns the body of def, nil if it has none (rustc
// hir_maybe_body_owned_by).
func (tcx *Ctxt) HirMaybeBodyOwnedBy(def base.DefId) *hir.Body {
	b, ok := tcx.HirBodyIdOf(def)
	if !ok {
		return nil
	}
	return tcx.HirBody(b)
}

// HirBodyOwnedBy returns the body of def, which must have one (rustc
// hir_body_owned_by).
func (tcx *Ctxt) HirBodyOwnedBy(def base.DefId) *hir.Body {
	b := tcx.HirMaybeBodyOwnedBy(def)
	if b == nil {
		base.Bugf("middle: %s has no associated body", tcx.DefPathDebugStr(def))
	}
	return b
}

// HirBodyParamIdents returns the names of the parameters of a body (nil
// for patterns that are not bindings or `_`) (rustc hir_body_param_idents).
func (tcx *Ctxt) HirBodyParamIdents(id hir.BodyId) []*base.Ident {
	b := tcx.HirBody(id)
	out := make([]*base.Ident, len(b.Params))
	for i, p := range b.Params {
		switch k := p.Pat.Kind.(type) {
		case *hir.PatBinding:
			id := k.Ident
			out[i] = &id
		case *hir.PatWild:
			out[i] = &base.Ident{Name: "_", Span: p.Pat.Span}
		}
	}
	return out
}

// BodyOwnerKind returns the kind of body owner def is (rustc
// hir_body_owner_kind).
func (tcx *Ctxt) BodyOwnerKind(def base.DefId) hir.BodyOwnerKind {
	d := tcx.DefData(def)
	switch d.Kind {
	case base.DefConst, base.DefAssocConst, base.DefAnonConst:
		return hir.BodyOwnerConst
	case base.DefInlineConst:
		return hir.BodyOwnerInlineConst
	case base.DefCtor, base.DefFn, base.DefAssocFn:
		return hir.BodyOwnerFn
	case base.DefClosure, base.DefSyntheticCoroutineBody:
		return hir.BodyOwnerClosure
	case base.DefStatic:
		if !d.StaticNested {
			if d.StaticMut {
				return hir.BodyOwnerStaticMut
			}
			return hir.BodyOwnerStatic
		}
	case base.DefGlobalAsm:
		return hir.BodyOwnerGlobalAsm
	}
	base.Bugf("middle: %s is not a body node: %v", tcx.DefPathDebugStr(def), d.Kind)
	return 0
}

// HirBodyConstContext returns the const context of the body of def; false
// for runtime bodies (rustc hir_body_const_context).
func (tcx *Ctxt) HirBodyConstContext(def base.DefId) (hir.ConstContext, bool) {
	switch tcx.BodyOwnerKind(def) {
	case hir.BodyOwnerConst:
		return hir.ConstContextConst, true
	case hir.BodyOwnerInlineConst:
		return hir.ConstContextConstNoFnPromotion, true
	case hir.BodyOwnerStatic:
		return hir.ConstContextStatic, true
	case hir.BodyOwnerStaticMut:
		return hir.ConstContextStaticMut, true
	case hir.BodyOwnerFn, hir.BodyOwnerClosure:
		if tcx.IsCtor(def) || !tcx.IsConstFn(def) {
			return 0, false
		}
		if tcx.IsComptime(def) {
			return hir.ConstContextConstNoFnPromotion, true
		}
		return hir.ConstContextConstFn, true
	}
	return 0, false
}

// IsComptime reports whether fn def is `#[rustc_comptime]` (rustc
// Constness::Const { always: true }): callable only at compile time and
// never code generated.
func (tcx *Ctxt) IsComptime(def base.DefId) bool {
	switch tcx.DefKind(def) {
	case base.DefFn, base.DefAssocFn:
	default:
		return false
	}
	n, ok := tcx.HirGetIfLocal(def)
	if !ok {
		return false
	}
	sig := hir.NodeFnSig(n)
	return sig != nil && sig.Header.Constness == hir.ConstnessAlways
}

// HirEnclosingBodyOwner returns the nearest definition with a body
// enclosing id (rustc hir_enclosing_body_owner).
func (tcx *Ctxt) HirEnclosingBodyOwner(id hir.HirId) base.DefId {
	for _, n := range tcx.HirParentIter(id) {
		if def, _, ok := hir.AssociatedBody(n); ok {
			return def
		}
	}
	base.Bugf("middle: no enclosing body owner for %v", id)
	return base.NoDef
}

// HirGetEnclosingScope returns the nearest enclosing item-like with a
// scope or block (rustc hir_get_enclosing_scope).
func (tcx *Ctxt) HirGetEnclosingScope(id hir.HirId) (hir.HirId, bool) {
	for pid, n := range tcx.HirParentIter(id) {
		switch n := n.(type) {
		case *hir.Item:
			switch n.Kind.(type) {
			case *hir.ItemFn, *hir.ItemConst, *hir.ItemStatic, *hir.ItemMod, *hir.ItemEnum,
				*hir.ItemStruct, *hir.ItemUnion, *hir.ItemTrait, *hir.Impl:
				return pid, true
			}
		case *hir.ForeignItem:
			if _, ok := n.Kind.(*hir.ForeignItemFn); ok {
				return pid, true
			}
		case *hir.TraitItem:
			if _, ok := n.Kind.(*hir.TraitItemFn); ok {
				return pid, true
			}
		case *hir.ImplItem:
			if _, ok := n.Kind.(*hir.ImplItemFn); ok {
				return pid, true
			}
		case *hir.Block:
			return pid, true
		}
	}
	return hir.HirId{}, false
}

// HirExpectItem returns the item owner def (rustc hir_expect_item).
func (tcx *Ctxt) HirExpectItem(def base.DefId) *hir.Item {
	if it, ok := tcx.HirOwnerNode(def).(*hir.Item); ok {
		return it
	}
	base.Bugf("middle: expected item, found %s", tcx.HirIdToString(hir.MakeOwnerHirId(def)))
	return nil
}

// HirExpectTraitItem returns the trait item owner def.
func (tcx *Ctxt) HirExpectTraitItem(def base.DefId) *hir.TraitItem {
	if it, ok := tcx.HirOwnerNode(def).(*hir.TraitItem); ok {
		return it
	}
	base.Bugf("middle: expected trait item, found %s", tcx.HirIdToString(hir.MakeOwnerHirId(def)))
	return nil
}

// HirExpectImplItem returns the impl item owner def.
func (tcx *Ctxt) HirExpectImplItem(def base.DefId) *hir.ImplItem {
	if it, ok := tcx.HirOwnerNode(def).(*hir.ImplItem); ok {
		return it
	}
	base.Bugf("middle: expected impl item, found %s", tcx.HirIdToString(hir.MakeOwnerHirId(def)))
	return nil
}

// HirExpectForeignItem returns the foreign item owner def.
func (tcx *Ctxt) HirExpectForeignItem(def base.DefId) *hir.ForeignItem {
	if it, ok := tcx.HirOwnerNode(def).(*hir.ForeignItem); ok {
		return it
	}
	base.Bugf("middle: expected foreign item, found %s", tcx.HirIdToString(hir.MakeOwnerHirId(def)))
	return nil
}

// HirExpectOpaqueTy returns the opaque type node of def (rustc
// hir_expect_opaque_ty).
func (tcx *Ctxt) HirExpectOpaqueTy(def base.DefId) *hir.OpaqueTy {
	if o, ok := tcx.HirNodeByDefId(def).(*hir.OpaqueTy); ok {
		return o
	}
	base.Bugf("middle: expected opaque type, found %s", tcx.HirIdToString(tcx.LocalDefIdToHirId(def)))
	return nil
}

// HirExpectGenericParam returns the generic parameter node of def.
func (tcx *Ctxt) HirExpectGenericParam(def base.DefId) *hir.GenericParam {
	if p, ok := tcx.HirNodeByDefId(def).(*hir.GenericParam); ok {
		return p
	}
	base.Bugf("middle: expected generic param, found %s", tcx.HirIdToString(tcx.LocalDefIdToHirId(def)))
	return nil
}

// HirExpectExpr returns the expression id (rustc hir_expect_expr).
func (tcx *Ctxt) HirExpectExpr(id hir.HirId) *hir.Expr {
	if e, ok := tcx.HirNode(id).(*hir.Expr); ok {
		return e
	}
	base.Bugf("middle: expected expr, found %s", tcx.HirIdToString(id))
	return nil
}

// HirExpectClosure returns the closure expression of closure def and its
// payload.
func (tcx *Ctxt) HirExpectClosure(def base.DefId) (*hir.Expr, *hir.Closure) {
	e := tcx.HirExpectExpr(tcx.LocalDefIdToHirId(def))
	c, ok := e.Kind.(*hir.Closure)
	if !ok {
		base.Bugf("middle: expected closure, found %s", tcx.HirIdToString(e.HirId))
	}
	return e, c
}

// HirFnDeclByHirId returns the declaration of a fn-like node, nil if none
// (rustc hir_fn_decl_by_hir_id).
func (tcx *Ctxt) HirFnDeclByHirId(id hir.HirId) *hir.FnDecl { return hir.NodeFnDecl(tcx.HirNode(id)) }

// HirFnSigByHirId returns the signature of a fn item-like node, nil if
// none (rustc hir_fn_sig_by_hir_id).
func (tcx *Ctxt) HirFnSigByHirId(id hir.HirId) *hir.FnSig { return hir.NodeFnSig(tcx.HirNode(id)) }

// HirGetFnOutput returns the return type of owner def, if it is fn-like
// (rustc hir_get_fn_output).
func (tcx *Ctxt) HirGetFnOutput(def base.DefId) (*hir.FnRetTy, bool) {
	if !tcx.IsHirOwner(def) {
		return nil, false
	}
	d := hir.NodeFnDecl(tcx.HirOwnerNode(def))
	if d == nil {
		return nil, false
	}
	return &d.Output, true
}

// HirGetGenerics returns the generics of owner def, nil if it has none
// (rustc hir_get_generics).
func (tcx *Ctxt) HirGetGenerics(def base.DefId) *hir.Generics {
	if !tcx.IsHirOwner(def) {
		return nil
	}
	nodes := tcx.OptHirOwnerNodes(def)
	if nodes == nil {
		return nil
	}
	return hir.NodeGenerics(nodes.OwnerNode())
}

// HirTyParamOwner returns the item declaring type parameter def; a trait or
// trait alias owns its `Self` (rustc hir_ty_param_owner).
func (tcx *Ctxt) HirTyParamOwner(def base.DefId) base.DefId {
	switch k := tcx.DefKind(def); k {
	case base.DefTrait, base.DefTraitAlias:
		return def
	case base.DefLifetimeParam, base.DefTyParam, base.DefConstParam:
		return tcx.Parent(def)
	default:
		base.Bugf("middle: HirTyParamOwner: %s is a %v, not a type parameter", tcx.DefPathDebugStr(def), k)
	}
	return base.NoDef
}

// HirTyParamName returns the name of type parameter def (`Self` for a
// trait) (rustc hir_ty_param_name).
func (tcx *Ctxt) HirTyParamName(def base.DefId) string {
	switch k := tcx.DefKind(def); k {
	case base.DefTrait, base.DefTraitAlias:
		return "Self"
	case base.DefLifetimeParam, base.DefTyParam, base.DefConstParam:
		return tcx.ItemName(def)
	default:
		base.Bugf("middle: HirTyParamName: %s is a %v, not a type parameter", tcx.DefPathDebugStr(def), k)
	}
	return ""
}

// HirKrateAttrs returns the inner attributes of crate c (rustc
// hir_krate_attrs).
func (tcx *Ctxt) HirKrateAttrs(c base.CrateNum) []*syntax.Attribute { return tcx.Attrs(CrateRoot(c)) }

// HirRustcCoherenceIsCore reports `#![rustc_coherence_is_core]` on crate c.
func (tcx *Ctxt) HirRustcCoherenceIsCore(c base.CrateNum) bool {
	return syntax.ContainsAttrName(tcx.HirKrateAttrs(c), "rustc_coherence_is_core")
}

// HirAttrs returns the attributes of HIR node id (rustc hir_attrs).
func (tcx *Ctxt) HirAttrs(id hir.HirId) []*syntax.Attribute {
	return tcx.HirAttrMap(id.Owner).Get(id.Local)
}

// HasAttr reports whether def has an attribute with the single-segment
// path name (rustc has_attr).
func (tcx *Ctxt) HasAttr(def base.DefId, name string) bool {
	return syntax.ContainsAttrName(tcx.Attrs(def), name)
}

// GetAttr returns the first attribute of def named name, nil if none
// (rustc get_attr).
func (tcx *Ctxt) GetAttr(def base.DefId, name string) *syntax.Attribute {
	return syntax.FindAttrByName(tcx.Attrs(def), name)
}

// GetAttrs returns every attribute of def named name (rustc get_attrs).
func (tcx *Ctxt) GetAttrs(def base.DefId, name string) []*syntax.Attribute {
	var out []*syntax.Attribute
	for _, a := range tcx.Attrs(def) {
		if a.HasName(name) {
			out = append(out, a)
		}
	}
	return out
}

// HasAttrPath reports whether def has an attribute with the multi-segment
// path (rustc get_attrs_by_path), e.g. ("rustc", "skip").
func (tcx *Ctxt) HasAttrPath(def base.DefId, path ...string) bool {
	for _, a := range tcx.Attrs(def) {
		if a.PathMatches(path...) {
			return true
		}
	}
	return false
}

// HirOptIdent returns the identifier of node id: the binding name of a
// binding pattern, the struct/variant name of a constructor (rustc
// hir_opt_ident).
func (tcx *Ctxt) HirOptIdent(id hir.HirId) (base.Ident, bool) {
	switch n := tcx.HirNode(id).(type) {
	case *hir.Pat:
		if b, ok := n.Kind.(*hir.PatBinding); ok {
			return b.Ident, true
		}
		return base.Ident{}, false
	case *hir.VariantData:
		return hir.NodeIdent(tcx.ParentHirNode(id))
	case *hir.Variant:
		return n.Ident, true
	default:
		return hir.NodeIdent(n)
	}
}

// HirIdent returns the identifier of node id, which must have one.
func (tcx *Ctxt) HirIdent(id hir.HirId) base.Ident {
	i, ok := tcx.HirOptIdent(id)
	if !ok {
		base.Bugf("middle: no name for %s", tcx.HirIdToString(id))
	}
	return i
}

// HirName returns the name of node id (rustc hir_name).
func (tcx *Ctxt) HirName(id hir.HirId) string { return tcx.HirIdent(id).Name }

// DefIdentSpan returns the span of def's identifier (rustc def_ident_span).
func (tcx *Ctxt) DefIdentSpan(def base.DefId) (base.Span, bool) {
	if tcx.DefKind(def) == base.DefMod && def.Index == 0 {
		return base.Span{}, false
	}
	n, ok := tcx.HirGetIfLocal(def)
	if !ok {
		return base.Span{}, false
	}
	i, ok := tcx.HirOptIdent(hir.NodeHirId(n))
	return i.Span, ok
}

// untilWithin returns outer cut after end's ancestor inside outer, or
// outer (rustc hir_span's until_within).
func untilWithin(outer, end base.Span) base.Span {
	if e, ok := findAncestorInside(end, outer); ok {
		outer.Hi = e.Hi
	}
	return outer
}

func spanContains(outer, s base.Span) bool { return outer.Lo <= s.Lo && s.Hi <= outer.Hi }

// findAncestorInside walks s's macro call sites until one lies inside
// outer (rustc Span::find_ancestor_inside).
func findAncestorInside(s, outer base.Span) (base.Span, bool) {
	for !spanContains(outer, s) {
		var ok bool
		if s, ok = s.ParentCallsite(); !ok {
			return base.Span{}, false
		}
	}
	return s, true
}

// findAncestorInSameCtxt walks s's macro call sites until one has other's
// syntax context (rustc Span::find_ancestor_in_same_ctxt).
func findAncestorInSameCtxt(s, other base.Span) (base.Span, bool) {
	for s.Ctxt != other.Ctxt {
		var ok bool
		if s, ok = s.ParentCallsite(); !ok {
			return base.Span{}, false
		}
	}
	return s, true
}

// findAncestorInsideSameCtxt combines both conditions (rustc
// Span::find_ancestor_inside_same_ctxt).
func findAncestorInsideSameCtxt(s, outer base.Span) (base.Span, bool) {
	for !spanContains(outer, s) || s.Ctxt != outer.Ctxt {
		var ok bool
		if s, ok = s.ParentCallsite(); !ok {
			return base.Span{}, false
		}
	}
	return s, true
}

// HirSpan returns the "header" span of node id: an item up to its name and
// generics, a fn up to its signature (rustc hir_span; def_span uses it).
func (tcx *Ctxt) HirSpan(id hir.HirId) base.Span {
	n := tcx.HirNode(id)
	switch n.(type) {
	case *hir.Item, *hir.TraitItem, *hir.ImplItem, *hir.ForeignItem:
		if sig := hir.NodeFnSig(n); sig != nil {
			// The item's syntax context, not the visibility's.
			outer := hir.NodeSpan(n)
			if sp, ok := findAncestorInSameCtxt(sig.Span, outer); ok {
				return sp
			}
			return outer
		}
	}
	named := func(item base.Span, ident base.Ident, g *hir.Generics) base.Span {
		sp := untilWithin(item, ident.Span)
		if g != nil && !g.Span.IsDummy() {
			if gs, ok := findAncestorInside(g.Span, item); ok {
				sp = sp.To(gs)
			}
		}
		return sp
	}
	switch n := n.(type) {
	case *hir.Item:
		switch k := n.Kind.(type) {
		case *hir.Impl:
			return untilWithin(n.Span, k.Generics.WhereClauseSpan)
		case *hir.ItemConst:
			return untilWithin(n.Span, k.Ty.Span)
		case *hir.ItemStatic:
			return untilWithin(n.Span, k.Ty.Span)
		case *hir.ItemTrait:
			end := k.Generics.Span
			if len(k.Bounds) > 0 {
				end = k.Bounds[len(k.Bounds)-1].Span
			}
			return untilWithin(n.Span, end)
		case *hir.UseTree:
			if sp, ok := findAncestorInSameCtxt(k.Prefix.Span, n.Span); ok {
				return sp
			}
			return n.Span
		}
		if ident, ok := hir.ItemKindIdent(n.Kind); ok {
			return named(n.Span, ident, hir.ItemKindGenerics(n.Kind))
		}
		return n.Span
	case *hir.TraitItem:
		switch k := n.Kind.(type) {
		case *hir.TraitItemConst:
			return untilWithin(n.Span, k.Ty.Span)
		case *hir.TraitItemType:
			end := n.Generics.Span
			if len(k.Bounds) > 0 {
				end = k.Bounds[len(k.Bounds)-1].Span
			}
			return untilWithin(n.Span, end)
		}
	case *hir.ImplItem:
		if k, ok := n.Kind.(*hir.ImplItemConst); ok {
			return untilWithin(n.Span, k.Ty.Span)
		}
		return named(n.Span, n.Ident, n.Generics)
	case *hir.ForeignItem:
		if k, ok := n.Kind.(*hir.ForeignItemStatic); ok {
			return untilWithin(n.Span, k.Ty.Span)
		}
		return named(n.Span, n.Ident, nil)
	case *hir.Variant:
		return named(n.Span, n.Ident, nil)
	case *hir.VariantData:
		return tcx.HirSpan(tcx.ParentHirId(id))
	case *hir.Expr:
		if c, ok := n.Kind.(*hir.Closure); ok {
			// The closure expression's syntax context; an async fn body's
			// fn_decl_span (the signature) is outside the expression.
			if sp, ok := findAncestorInsideSameCtxt(c.FnDeclSpan, n.Span); ok {
				return sp
			}
			return n.Span
		}
	}
	return tcx.HirSpanWithBody(id)
}

// HirSpanWithBody returns the full span of node id, bodies included (rustc
// hir_span_with_body).
func (tcx *Ctxt) HirSpanWithBody(id hir.HirId) base.Span {
	switch n := tcx.HirNode(id).(type) {
	case *hir.Param:
		return n.Span
	case *hir.ConstBlock:
		return tcx.HirBody(n.Body).Value.Span
	case *hir.PathSegment:
		sp := n.Ident.Span
		if n.Args != nil && !n.Args.SpanExt.IsDummy() {
			sp.Hi = n.Args.SpanExt.Hi
		}
		return sp
	case *hir.VariantData:
		return tcx.HirSpanWithBody(tcx.ParentHirId(id))
	case *hir.UseTree:
		return n.Prefix.Span
	case hir.Node:
		return hir.NodeSpan(n)
	}
	return base.Span{}
}

// HirIdToString describes node id for debugging (rustc hir_id_to_string).
func (tcx *Ctxt) HirIdToString(id hir.HirId) string {
	switch n := tcx.HirNode(id).(type) {
	case *hir.Item:
		return fmt.Sprintf("%v (item %T %s)", id, n.Kind, tcx.DefPathStr(n.OwnerId))
	case *hir.ForeignItem:
		return fmt.Sprintf("%v (foreign item %s)", id, tcx.DefPathStr(n.OwnerId))
	case *hir.ImplItem:
		return fmt.Sprintf("%v (impl item `%s` in %s)", id, n.Ident.Name, tcx.DefPathStr(n.OwnerId))
	case *hir.TraitItem:
		return fmt.Sprintf("%v (trait item `%s` in %s)", id, n.Ident.Name, tcx.DefPathStr(n.OwnerId))
	case *hir.Variant:
		return fmt.Sprintf("%v (variant `%s` in %s)", id, n.Ident.Name, tcx.DefPathStr(n.DefId))
	case *hir.FieldDef:
		return fmt.Sprintf("%v (field `%s` in %s)", id, n.Ident.Name, tcx.DefPathStr(n.DefId))
	case *hir.GenericParam:
		return fmt.Sprintf("%v (generic_param %s)", id, tcx.DefPathStr(n.DefId))
	case *hir.Crate:
		return "(root_crate)"
	case hir.Node:
		return fmt.Sprintf("%v (%T)", id, n)
	}
	return id.String()
}

// AnonConstKind says how an anonymous constant participates in the type
// system (rustc ty::AnonConstKind).
type AnonConstKind uint8

const (
	// AnonConstMCG: a const argument without generic parameters in scope
	// (min_const_generics).
	AnonConstMCG AnonConstKind = iota
	// AnonConstGCE: a const argument under generic_const_exprs.
	AnonConstGCE
	// AnonConstRepeatExprCount: a repeat count, which sees the parent's
	// generics (backwards compatibility hack #76200).
	AnonConstRepeatExprCount
	// AnonConstNonTypeSystemInline: the operand of an inline const or asm
	// const.
	AnonConstNonTypeSystemInline
	// AnonConstNonTypeSystemAnon: enum discriminants, field defaults,
	// pattern type bounds and other anon consts outside const arguments.
	AnonConstNonTypeSystemAnon
)

// AnonConstKindOf classifies anon const def (rustc anon_const_kind).
func (tcx *Ctxt) AnonConstKindOf(def base.DefId) AnonConstKind {
	if tcx.DefKind(def) != base.DefAnonConst {
		base.Bugf("middle: AnonConstKindOf of %v", tcx.DefKind(def))
	}
	id := tcx.LocalDefIdToHirId(def)
	pid := tcx.ParentHirId(id)
	switch p := tcx.HirNode(pid).(type) {
	case *hir.ConstArg:
		switch {
		case tcx.FeatureEnabled(def.Krate, "generic_const_exprs"):
			return AnonConstGCE
		case tcx.FeatureEnabled(def.Krate, "gca"):
			return AnonConstMCG
		}
		if e, ok := tcx.ParentHirNode(pid).(*hir.Expr); ok {
			if r, ok := e.Kind.(*hir.ExprRepeat); ok && r.Count.HirId == pid {
				return AnonConstRepeatExprCount
			}
		}
		return AnonConstMCG
	case *hir.Expr:
		switch p.Kind.(type) {
		case *hir.ConstBlock, *hir.InlineAsm:
			return AnonConstNonTypeSystemInline
		}
	}
	return AnonConstNonTypeSystemAnon
}

// OpaqueTyOrigin returns where opaque type def came from (rustc
// opaque_ty_origin).
func (tcx *Ctxt) OpaqueTyOrigin(def base.DefId) hir.OpaqueTyOrigin {
	return tcx.HirExpectOpaqueTy(def).Origin
}

// IsTypeAliasImplTrait reports whether opaque def is a `type X = impl
// Trait` (not in an associated type) (rustc is_type_alias_impl_trait).
func (tcx *Ctxt) IsTypeAliasImplTrait(def base.DefId) bool {
	if tcx.DefKind(def) != base.DefOpaqueTy {
		return false
	}
	o := tcx.OpaqueTyOrigin(def)
	return o.Kind == hir.OriginTyAlias && !o.InAssocTy
}
