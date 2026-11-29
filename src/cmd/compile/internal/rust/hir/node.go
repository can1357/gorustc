package hir

import "cmd/compile/internal/rust/base"

// Node is any HIR node that has a HirId (rustc's Node enum). The
// implementations are the node pointer types:
//
//	*Param *Item *UseTree(nested) *ForeignItem *TraitItem *ImplItem
//	*Variant *FieldDef *AnonConst *ConstBlock *ConstArg *Expr *ExprField
//	*ConstArgExprField *Stmt *PathSegment *Ty *AssocItemConstraint
//	*TraitRef *OpaqueTy *TyPat *Pat *PatField *PatExpr *Arm *Block
//	*LetStmt *VariantData(the constructor, Node::Ctor) *GenericParam
//	*Crate *InferArg *WherePredicate *Synthetic *ErrNode
type Node interface{ isNode() }

func (*Param) isNode()               {}
func (*Item) isNode()                {}
func (*UseTree) isNode()             {}
func (*ForeignItem) isNode()         {}
func (*TraitItem) isNode()           {}
func (*ImplItem) isNode()            {}
func (*Variant) isNode()             {}
func (*FieldDef) isNode()            {}
func (*AnonConst) isNode()           {}
func (*ConstBlock) isNode()          {}
func (*ConstArg) isNode()            {}
func (*Expr) isNode()                {}
func (*ExprField) isNode()           {}
func (*ConstArgExprField) isNode()   {}
func (*Stmt) isNode()                {}
func (*PathSegment) isNode()         {}
func (*Ty) isNode()                  {}
func (*AssocItemConstraint) isNode() {}
func (*TraitRef) isNode()            {}
func (*OpaqueTy) isNode()            {}
func (*TyPat) isNode()               {}
func (*Pat) isNode()                 {}
func (*PatField) isNode()            {}
func (*PatExpr) isNode()             {}
func (*Arm) isNode()                 {}
func (*Block) isNode()               {}
func (*LetStmt) isNode()             {}
func (*VariantData) isNode()         {}
func (*GenericParam) isNode()        {}
func (*Crate) isNode()               {}
func (*InferArg) isNode()            {}
func (*WherePredicate) isNode()      {}
func (*Synthetic) isNode()           {}
func (*ErrNode) isNode()             {}

// Crate is the owner node of a crate root module (rustc's
// OwnerNode::Crate(&Mod), which knows its DefId implicitly).
type Crate struct {
	OwnerId base.DefId
	Mod     *Mod
}

// Synthetic is the owner node of a definition without source (created by
// query feeding).
type Synthetic struct {
	OwnerId base.DefId
}

// ErrNode fills node slots never encountered while indexing an owner; it
// only exists in broken owners.
type ErrNode struct {
	Span base.Span
}

// OwnerNode is the root node of an owner: *Item, *ForeignItem, *TraitItem,
// *ImplItem, *Crate or *Synthetic.
type OwnerNode interface {
	Node
	isOwnerNode()
}

func (*Item) isOwnerNode()        {}
func (*ForeignItem) isOwnerNode() {}
func (*TraitItem) isOwnerNode()   {}
func (*ImplItem) isOwnerNode()    {}
func (*Crate) isOwnerNode()       {}
func (*Synthetic) isOwnerNode()   {}

// OwnerDefId returns the owner's definition.
func OwnerDefId(o OwnerNode) base.DefId {
	switch o := o.(type) {
	case *Item:
		return o.OwnerId
	case *ForeignItem:
		return o.OwnerId
	case *TraitItem:
		return o.OwnerId
	case *ImplItem:
		return o.OwnerId
	case *Crate:
		return o.OwnerId
	case *Synthetic:
		return o.OwnerId
	}
	base.Bugf("unknown owner node %T", o)
	return base.NoDef
}

// OwnerSpan returns the owner's span (the inner span for a crate root, the
// dummy span for a synthetic owner).
func OwnerSpan(o OwnerNode) base.Span {
	switch o := o.(type) {
	case *Item:
		return o.Span
	case *ForeignItem:
		return o.Span
	case *TraitItem:
		return o.Span
	case *ImplItem:
		return o.Span
	case *Crate:
		return o.Mod.Spans.InnerSpan
	case *Synthetic:
		// No source (rustc's def_span of a synthetic definition is its
		// parent's; the dummy span is the hashing base of its empty tree).
		return base.Span{}
	}
	base.Bugf("OwnerSpan of %T", o)
	return base.Span{}
}

// AsOwner returns n as an owner node.
func AsOwner(n Node) (OwnerNode, bool) {
	o, ok := n.(OwnerNode)
	return o, ok
}

// NodeHirId returns the HirId of a node. For *UseTree (a nested use tree)
// and *ErrNode, which do not record their id, it panics.
func NodeHirId(n Node) HirId {
	switch n := n.(type) {
	case *Param:
		return n.HirId
	case *Item:
		return n.HirId()
	case *ForeignItem:
		return n.HirId()
	case *TraitItem:
		return n.HirId()
	case *ImplItem:
		return n.HirId()
	case *Variant:
		return n.HirId
	case *FieldDef:
		return n.HirId
	case *AnonConst:
		return n.HirId
	case *ConstBlock:
		return n.HirId
	case *ConstArg:
		return n.HirId
	case *Expr:
		return n.HirId
	case *ExprField:
		return n.HirId
	case *ConstArgExprField:
		return n.HirId
	case *Stmt:
		return n.HirId
	case *PathSegment:
		return n.HirId
	case *Ty:
		return n.HirId
	case *AssocItemConstraint:
		return n.HirId
	case *TraitRef:
		return n.HirRefId
	case *OpaqueTy:
		return n.HirId
	case *TyPat:
		return n.HirId
	case *Pat:
		return n.HirId
	case *PatField:
		return n.HirId
	case *PatExpr:
		return n.HirId
	case *Arm:
		return n.HirId
	case *Block:
		return n.HirId
	case *LetStmt:
		return n.HirId
	case *VariantData:
		return n.CtorId
	case *GenericParam:
		return n.HirId
	case *Crate:
		return MakeOwnerHirId(n.OwnerId)
	case *InferArg:
		return n.HirId
	case *WherePredicate:
		return n.HirId
	case *Synthetic:
		return MakeOwnerHirId(n.OwnerId)
	}
	base.Bugf("NodeHirId: node %T does not record its HirId", n)
	return HirId{}
}

// NodeSpan returns the span recorded in a node (rustc's indexer span,
// e.g. the pattern span for a Param).
func NodeSpan(n Node) base.Span {
	switch n := n.(type) {
	case *Param:
		return n.Pat.Span
	case *Item:
		return n.Span
	case *UseTree:
		return n.Prefix.Span
	case *ForeignItem:
		return n.Span
	case *TraitItem:
		return n.Span
	case *ImplItem:
		return n.Span
	case *Variant:
		return n.Span
	case *FieldDef:
		return n.Span
	case *AnonConst:
		return n.Span
	case *ConstBlock:
		return base.Span{}
	case *ConstArg:
		return n.Span
	case *Expr:
		return n.Span
	case *ExprField:
		return n.Span
	case *ConstArgExprField:
		return n.Span
	case *Stmt:
		return n.Span
	case *PathSegment:
		return n.Ident.Span
	case *Ty:
		return n.Span
	case *AssocItemConstraint:
		return n.Span
	case *TraitRef:
		return n.Path.Span
	case *OpaqueTy:
		return n.Span
	case *TyPat:
		return n.Span
	case *Pat:
		return n.Span
	case *PatField:
		return n.Span
	case *PatExpr:
		return n.Span
	case *Arm:
		return n.Span
	case *Block:
		return n.Span
	case *LetStmt:
		return n.Span
	case *GenericParam:
		return n.Span
	case *Crate:
		return n.Mod.Spans.InnerSpan
	case *InferArg:
		return n.Span
	case *WherePredicate:
		return n.Span
	case *ErrNode:
		return n.Span
	}
	return base.Span{}
}

// NodeIdent returns the identifier of a node, if it has one. A
// constructor (*VariantData) has none; use its parent.
func NodeIdent(n Node) (base.Ident, bool) {
	switch n := n.(type) {
	case *Item:
		return ItemKindIdent(n.Kind)
	case *TraitItem:
		return n.Ident, true
	case *ImplItem:
		return n.Ident, true
	case *ForeignItem:
		return n.Ident, true
	case *UseTree:
		if n.Kind == UseSingle {
			return n.Ident, true
		}
	case *FieldDef:
		return n.Ident, true
	case *Variant:
		return n.Ident, true
	case *PathSegment:
		return n.Ident, true
	case *GenericParam:
		return n.Name, true
	case *AssocItemConstraint:
		return n.Ident, true
	case *PatField:
		return n.Ident, true
	case *ExprField:
		return n.Ident, true
	case *ConstArgExprField:
		return n.Field, true
	}
	return base.Ident{}, false
}

// NodeFnSig returns the signature of a function-like item node.
func NodeFnSig(n Node) *FnSig {
	switch n := n.(type) {
	case *Item:
		if f, ok := n.Kind.(*ItemFn); ok {
			return &f.Sig
		}
	case *TraitItem:
		if f, ok := n.Kind.(*TraitItemFn); ok {
			return &f.Sig
		}
	case *ImplItem:
		if f, ok := n.Kind.(*ImplItemFn); ok {
			return &f.Sig
		}
	case *ForeignItem:
		if f, ok := n.Kind.(*ForeignItemFn); ok {
			return &f.Sig
		}
	}
	return nil
}

// NodeFnDecl returns the declaration of a function-like node (including
// closure expressions).
func NodeFnDecl(n Node) *FnDecl {
	if e, ok := n.(*Expr); ok {
		if c, ok := e.Kind.(*Closure); ok {
			return c.FnDecl
		}
		return nil
	}
	if sig := NodeFnSig(n); sig != nil {
		return sig.Decl
	}
	return nil
}

// NodeTy returns the type of consts, statics, type aliases, associated
// types, impl self types, generic param types/defaults and fields.
func NodeTy(n Node) *Ty {
	switch n := n.(type) {
	case *Item:
		switch k := n.Kind.(type) {
		case *ItemTyAlias:
			return k.Ty
		case *ItemStatic:
			return k.Ty
		case *ItemConst:
			return k.Ty
		case *Impl:
			return k.SelfTy
		}
	case *TraitItem:
		switch k := n.Kind.(type) {
		case *TraitItemConst:
			return k.Ty
		case *TraitItemType:
			return k.Default
		}
	case *ImplItem:
		switch k := n.Kind.(type) {
		case *ImplItemConst:
			return k.Ty
		case *ImplItemType:
			return k.Ty
		}
	case *ForeignItem:
		if k, ok := n.Kind.(*ForeignItemStatic); ok {
			return k.Ty
		}
	case *GenericParam:
		switch k := n.Kind.(type) {
		case *GenericParamType:
			return k.Default
		case *GenericParamConst:
			return k.Ty
		}
	case *FieldDef:
		return n.Ty
	}
	return nil
}

// NodeAliasTy returns the aliased type of a type alias item.
func NodeAliasTy(n Node) *Ty {
	if it, ok := n.(*Item); ok {
		if k, ok := it.Kind.(*ItemTyAlias); ok {
			return k.Ty
		}
	}
	return nil
}

// AssociatedBody returns the definition owning a body and the body, for
// nodes that have one.
func AssociatedBody(n Node) (base.DefId, BodyId, bool) {
	switch n := n.(type) {
	case *Item:
		switch k := n.Kind.(type) {
		case *ItemConst:
			if k.Rhs.IsBody() {
				return n.OwnerId, k.Rhs.Body, true
			}
		case *ItemStatic:
			return n.OwnerId, k.Body, true
		case *ItemFn:
			return n.OwnerId, k.Body, true
		case *ItemGlobalAsm:
			return n.OwnerId, k.FakeBody, true
		}
	case *TraitItem:
		switch k := n.Kind.(type) {
		case *TraitItemConst:
			if k.Rhs != nil && k.Rhs.IsBody() {
				return n.OwnerId, k.Rhs.Body, true
			}
		case *TraitItemFn:
			if k.Trait.Provided {
				return n.OwnerId, k.Trait.Body, true
			}
		}
	case *ImplItem:
		switch k := n.Kind.(type) {
		case *ImplItemConst:
			if k.Rhs.IsBody() {
				return n.OwnerId, k.Rhs.Body, true
			}
		case *ImplItemFn:
			return n.OwnerId, k.Body, true
		}
	case *Expr:
		if c, ok := n.Kind.(*Closure); ok {
			return c.DefId, c.Body, true
		}
	case *AnonConst:
		return n.DefId, n.Body, true
	case *ConstBlock:
		return n.DefId, n.Body, true
	}
	return base.NoDef, BodyId{}, false
}

// NodeBodyId returns the body of a node, if it has one.
func NodeBodyId(n Node) (BodyId, bool) {
	_, b, ok := AssociatedBody(n)
	return b, ok
}

// OwnerBodyId returns the body of an owner (fn, const, static), excluding
// the fake body of global_asm! (rustc's OwnerNode::body_id).
func OwnerBodyId(o OwnerNode) (BodyId, bool) {
	if it, ok := o.(*Item); ok {
		if _, isAsm := it.Kind.(*ItemGlobalAsm); isAsm {
			return BodyId{}, false
		}
	}
	return NodeBodyId(o)
}

// NodeGenerics returns the generics of an item-like node.
func NodeGenerics(n Node) *Generics {
	switch n := n.(type) {
	case *ForeignItem:
		if f, ok := n.Kind.(*ForeignItemFn); ok {
			return f.Generics
		}
	case *TraitItem:
		return n.Generics
	case *ImplItem:
		return n.Generics
	case *Item:
		return ItemKindGenerics(n.Kind)
	}
	return nil
}

// NodeFnKind returns the FnKind of a function-like node.
func NodeFnKind(n Node) (FnKind, bool) {
	switch n := n.(type) {
	case *Item:
		if f, ok := n.Kind.(*ItemFn); ok {
			return FnKind{Tag: FnKindItemFn, Ident: f.Ident, Generics: f.Generics, Header: &f.Sig.Header}, true
		}
	case *TraitItem:
		if f, ok := n.Kind.(*TraitItemFn); ok {
			return FnKind{Tag: FnKindMethod, Ident: n.Ident, Sig: &f.Sig}, true
		}
	case *ImplItem:
		if f, ok := n.Kind.(*ImplItemFn); ok {
			return FnKind{Tag: FnKindMethod, Ident: n.Ident, Sig: &f.Sig}, true
		}
	case *Expr:
		if _, ok := n.Kind.(*Closure); ok {
			return FnKind{Tag: FnKindClosure}, true
		}
	}
	return FnKind{}, false
}

// NodePath returns the path of a path type, path expression or path
// pattern expression.
func NodePath(n Node) QPath {
	switch n := n.(type) {
	case *Ty:
		if p, ok := n.Kind.(*TyPath); ok {
			return p.QPath
		}
	case *Expr:
		if p, ok := n.Kind.(*ExprPath); ok {
			return p.QPath
		}
	case *PatExpr:
		if p, ok := n.Kind.(*PatExprPath); ok {
			return p.QPath
		}
	}
	return nil
}

// ImplBlockOfTrait returns the impl if n is an impl of the given trait.
func ImplBlockOfTrait(n Node, trait base.DefId) *Impl {
	it, ok := n.(*Item)
	if !ok {
		return nil
	}
	impl, ok := it.Kind.(*Impl)
	if !ok || impl.OfTrait == nil {
		return nil
	}
	if id, ok := impl.OfTrait.TraitRef.TraitDefId(); ok && id == trait {
		return impl
	}
	return nil
}
