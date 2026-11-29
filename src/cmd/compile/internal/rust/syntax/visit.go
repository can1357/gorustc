package syntax

import (
	"cmd/compile/internal/rust/base"
)

// This file ports rustc_ast::visit: a read-only AST walker.
//
// A Visitor has one hook per node kind. Every hook receives the visitor
// that is driving the walk as its first argument, so that a hook can visit
// children through the full visitor: an implementation embeds
// DefaultVisitor (whose hooks just walk the children) and overrides the
// hooks it cares about, calling the matching Walk function where rustc's
// visitor would call `walk_*`, and `v.VisitX(v, child)` to visit a child.
//
// The walk visits a function body in execution order, as rustc's does.

// AssocCtxt says where an associated item appears.
type AssocCtxt uint8

const (
	AssocTrait        AssocCtxt = iota // in a trait definition
	AssocInherentImpl                  // in an inherent impl
	AssocTraitImpl                     // in a trait impl
)

// FnCtxtKind is the tag of an FnCtxt.
type FnCtxtKind uint8

const (
	FnCtxtFree FnCtxtKind = iota
	FnCtxtForeign
	FnCtxtAssoc
)

// FnCtxt says where a function appears; Assoc is set for FnCtxtAssoc.
type FnCtxt struct {
	Kind  FnCtxtKind
	Assoc AssocCtxt
}

// BoundKind says where a generic bound appears.
type BoundKind uint8

const (
	BoundKindBound       BoundKind = iota // `<T: Bound>`, `where T: Bound`, `type A: Bound`
	BoundKindImpl                         // `impl Bound`
	BoundKindTraitObject                  // `dyn Bound`
	BoundKindSuperTraits                  // `trait A: Bound`
)

// LifetimeCtxt says where a lifetime appears.
type LifetimeCtxt uint8

const (
	LifetimeCtxtRef        LifetimeCtxt = iota // `&'a T`
	LifetimeCtxtBound                          // `T: 'a`, `'a: 'b`
	LifetimeCtxtGenericArg                     // `Foo<'a>`
)

// FnKindTag is the tag of an FnKind.
type FnKindTag uint8

const (
	FnKindFn      FnKindTag = iota // a function item
	FnKindClosure                  // a closure
)

// FnKind is a function or closure passed to VisitFn. Ctxt, Vis and Fn are
// set for FnKindFn; Closure for FnKindClosure.
type FnKind struct {
	Kind    FnKindTag
	Ctxt    FnCtxt
	Vis     *Visibility
	Fn      *Fn
	Closure *Closure
}

// Decl returns the function's declaration.
func (fk FnKind) Decl() *FnDecl {
	if fk.Kind == FnKindFn {
		return fk.Fn.Sig.Decl
	}
	return fk.Closure.FnDecl
}

// Header returns the function header of a function item.
func (fk FnKind) Header() *FnHeader {
	if fk.Kind == FnKindFn {
		return &fk.Fn.Sig.Header
	}
	return nil
}

// Visitor is a read-only AST visitor; see the file comment.
type Visitor interface {
	VisitCrate(v Visitor, c *Crate)
	VisitItem(v Visitor, it *Item)
	VisitAssocItem(v Visitor, it *AssocItem, ctxt AssocCtxt)
	VisitForeignItem(v Visitor, it *ForeignItem)
	VisitFn(v Visitor, fk FnKind, attrs []*Attribute, span base.Span, id NodeId)
	VisitStmt(v Visitor, s *Stmt)
	VisitLocal(v Visitor, l *Local)
	VisitBlock(v Visitor, b *Block)
	VisitExpr(v Visitor, e *Expr)
	VisitMethodReceiverExpr(v Visitor, e *Expr)
	VisitArm(v Visitor, a *Arm)
	VisitExprField(v Visitor, f *ExprField)
	VisitPat(v Visitor, p *Pat)
	VisitPatField(v Visitor, f *PatField)
	VisitTy(v Visitor, t *Ty)
	VisitTyPat(v Visitor, t *TyPattern)
	VisitAnonConst(v Visitor, c *AnonConst)
	VisitGenerics(v Visitor, g *Generics)
	VisitGenericParam(v Visitor, p *GenericParam)
	VisitWherePredicate(v Visitor, p *WherePredicate)
	VisitParamBound(v Visitor, b GenericBound, kind BoundKind)
	VisitPolyTraitRef(v Visitor, p *PolyTraitRef)
	VisitTraitRef(v Visitor, t *TraitRef)
	VisitPreciseCapturingArg(v Visitor, a PreciseCapturingArg)
	VisitLifetime(v Visitor, l *Lifetime, ctxt LifetimeCtxt)
	VisitPath(v Visitor, p *Path)
	VisitPathSegment(v Visitor, s *PathSegment)
	VisitGenericArgs(v Visitor, a GenericArgs)
	VisitGenericArg(v Visitor, a GenericArg)
	VisitAssocItemConstraint(v Visitor, c *AssocItemConstraint)
	VisitQSelf(v Visitor, q *QSelf)
	VisitFnDecl(v Visitor, d *FnDecl)
	VisitFnHeader(v Visitor, h *FnHeader)
	VisitFnRetTy(v Visitor, r *FnRetTy)
	VisitParam(v Visitor, p *Param)
	VisitClosureBinder(v Visitor, b *ClosureBinder)
	VisitCoroutineMarker(v Visitor, m *CoroutineMarker)
	VisitContract(v Visitor, c *FnContract)
	VisitVariant(v Visitor, vr *Variant)
	VisitVariantData(v Visitor, d *VariantData)
	VisitFieldDef(v Visitor, f *FieldDef)
	VisitVis(v Visitor, vis *Visibility)
	VisitUseTree(v Visitor, t *UseTree)
	VisitForeignMod(v Visitor, m *ForeignMod)
	VisitMacCall(v Visitor, m *MacCall)
	VisitMacroDef(v Visitor, m *MacroDef)
	VisitAttribute(v Visitor, a *Attribute)
	VisitInlineAsm(v Visitor, a *InlineAsm)
	VisitInlineAsmSym(v Visitor, s *InlineAsmSym)
	VisitFormatArgs(v Visitor, f *FormatArgs)
	VisitLabel(v Visitor, l *Label)
	VisitIdent(v Visitor, id base.Ident)
	VisitId(v Visitor, id NodeId)
}

// DefaultVisitor implements every Visitor hook by walking the node's
// children. Embed it and override hooks.
type DefaultVisitor struct{}

func (DefaultVisitor) VisitCrate(v Visitor, c *Crate) { WalkCrate(v, c) }
func (DefaultVisitor) VisitItem(v Visitor, it *Item)  { WalkItem(v, it) }
func (DefaultVisitor) VisitAssocItem(v Visitor, it *AssocItem, ctxt AssocCtxt) {
	WalkAssocItem(v, it, ctxt)
}
func (DefaultVisitor) VisitForeignItem(v Visitor, it *ForeignItem) { WalkForeignItem(v, it) }
func (DefaultVisitor) VisitFn(v Visitor, fk FnKind, _ []*Attribute, _ base.Span, _ NodeId) {
	WalkFn(v, fk)
}
func (DefaultVisitor) VisitStmt(v Visitor, s *Stmt)                 { WalkStmt(v, s) }
func (DefaultVisitor) VisitLocal(v Visitor, l *Local)               { WalkLocal(v, l) }
func (DefaultVisitor) VisitBlock(v Visitor, b *Block)               { WalkBlock(v, b) }
func (DefaultVisitor) VisitExpr(v Visitor, e *Expr)                 { WalkExpr(v, e) }
func (DefaultVisitor) VisitMethodReceiverExpr(v Visitor, e *Expr)   { v.VisitExpr(v, e) }
func (DefaultVisitor) VisitArm(v Visitor, a *Arm)                   { WalkArm(v, a) }
func (DefaultVisitor) VisitExprField(v Visitor, f *ExprField)       { WalkExprField(v, f) }
func (DefaultVisitor) VisitPat(v Visitor, p *Pat)                   { WalkPat(v, p) }
func (DefaultVisitor) VisitPatField(v Visitor, f *PatField)         { WalkPatField(v, f) }
func (DefaultVisitor) VisitTy(v Visitor, t *Ty)                     { WalkTy(v, t) }
func (DefaultVisitor) VisitTyPat(v Visitor, t *TyPattern)           { WalkTyPat(v, t) }
func (DefaultVisitor) VisitAnonConst(v Visitor, c *AnonConst)       { WalkAnonConst(v, c) }
func (DefaultVisitor) VisitGenerics(v Visitor, g *Generics)         { WalkGenerics(v, g) }
func (DefaultVisitor) VisitGenericParam(v Visitor, p *GenericParam) { WalkGenericParam(v, p) }
func (DefaultVisitor) VisitWherePredicate(v Visitor, p *WherePredicate) {
	WalkWherePredicate(v, p)
}
func (DefaultVisitor) VisitParamBound(v Visitor, b GenericBound, _ BoundKind) { WalkParamBound(v, b) }
func (DefaultVisitor) VisitPolyTraitRef(v Visitor, p *PolyTraitRef)           { WalkPolyTraitRef(v, p) }
func (DefaultVisitor) VisitTraitRef(v Visitor, t *TraitRef)                   { WalkTraitRef(v, t) }
func (DefaultVisitor) VisitPreciseCapturingArg(v Visitor, a PreciseCapturingArg) {
	WalkPreciseCapturingArg(v, a)
}
func (DefaultVisitor) VisitLifetime(v Visitor, l *Lifetime, _ LifetimeCtxt) { WalkLifetime(v, l) }
func (DefaultVisitor) VisitPath(v Visitor, p *Path)                         { WalkPath(v, p) }
func (DefaultVisitor) VisitPathSegment(v Visitor, s *PathSegment)           { WalkPathSegment(v, s) }
func (DefaultVisitor) VisitGenericArgs(v Visitor, a GenericArgs)            { WalkGenericArgs(v, a) }
func (DefaultVisitor) VisitGenericArg(v Visitor, a GenericArg)              { WalkGenericArg(v, a) }
func (DefaultVisitor) VisitAssocItemConstraint(v Visitor, c *AssocItemConstraint) {
	WalkAssocItemConstraint(v, c)
}
func (DefaultVisitor) VisitQSelf(v Visitor, q *QSelf)                 { v.VisitTy(v, q.Ty) }
func (DefaultVisitor) VisitFnDecl(v Visitor, d *FnDecl)               { WalkFnDecl(v, d) }
func (DefaultVisitor) VisitFnHeader(v Visitor, h *FnHeader)           { WalkFnHeader(v, h) }
func (DefaultVisitor) VisitFnRetTy(v Visitor, r *FnRetTy)             { WalkFnRetTy(v, r) }
func (DefaultVisitor) VisitParam(v Visitor, p *Param)                 { WalkParam(v, p) }
func (DefaultVisitor) VisitClosureBinder(v Visitor, b *ClosureBinder) { WalkClosureBinder(v, b) }
func (DefaultVisitor) VisitCoroutineMarker(v Visitor, m *CoroutineMarker) {
	v.VisitId(v, m.ClosureID)
	v.VisitId(v, m.ReturnImplTraitID)
}
func (DefaultVisitor) VisitContract(v Visitor, c *FnContract)     { WalkContract(v, c) }
func (DefaultVisitor) VisitVariant(v Visitor, vr *Variant)        { WalkVariant(v, vr) }
func (DefaultVisitor) VisitVariantData(v Visitor, d *VariantData) { WalkVariantData(v, d) }
func (DefaultVisitor) VisitFieldDef(v Visitor, f *FieldDef)       { WalkFieldDef(v, f) }
func (DefaultVisitor) VisitVis(v Visitor, vis *Visibility)        { WalkVis(v, vis) }
func (DefaultVisitor) VisitUseTree(v Visitor, t *UseTree)         { WalkUseTree(v, t) }
func (DefaultVisitor) VisitForeignMod(v Visitor, m *ForeignMod) {
	for _, it := range m.Items {
		v.VisitForeignItem(v, it)
	}
}
func (DefaultVisitor) VisitMacCall(v Visitor, m *MacCall) { v.VisitPath(v, &m.Path) }
func (DefaultVisitor) VisitMacroDef(v Visitor, m *MacroDef) {
	if m.EiiDeclaration != nil {
		v.VisitPath(v, &m.EiiDeclaration.ForeignItem)
	}
}
func (DefaultVisitor) VisitAttribute(v Visitor, a *Attribute)       { WalkAttribute(v, a) }
func (DefaultVisitor) VisitInlineAsm(v Visitor, a *InlineAsm)       { WalkInlineAsm(v, a) }
func (DefaultVisitor) VisitInlineAsmSym(v Visitor, s *InlineAsmSym) { WalkInlineAsmSym(v, s) }
func (DefaultVisitor) VisitFormatArgs(v Visitor, f *FormatArgs)     { WalkFormatArgs(v, f) }
func (DefaultVisitor) VisitLabel(v Visitor, l *Label)               { v.VisitIdent(v, l.Ident) }
func (DefaultVisitor) VisitIdent(Visitor, base.Ident)               {}
func (DefaultVisitor) VisitId(Visitor, NodeId)                      {}

func visitAttrs(v Visitor, attrs []*Attribute) {
	for _, a := range attrs {
		v.VisitAttribute(v, a)
	}
}

func visitOptIdent(v Visitor, id base.Ident) {
	if id.Name != "" {
		v.VisitIdent(v, id)
	}
}

func visitGenericParams(v Visitor, ps []*GenericParam) {
	for _, p := range ps {
		v.VisitGenericParam(v, p)
	}
}

func visitBounds(v Visitor, bs []GenericBound, kind BoundKind) {
	for _, b := range bs {
		v.VisitParamBound(v, b, kind)
	}
}

func visitExprs(v Visitor, es []*Expr) {
	for _, e := range es {
		v.VisitExpr(v, e)
	}
}

func visitOptExpr(v Visitor, e *Expr) {
	if e != nil {
		v.VisitExpr(v, e)
	}
}

func visitOptTy(v Visitor, t *Ty) {
	if t != nil {
		v.VisitTy(v, t)
	}
}

func visitOptLabel(v Visitor, l *Label) {
	if l != nil {
		v.VisitLabel(v, l)
	}
}

func visitQSelf(v Visitor, q *QSelf) {
	if q != nil {
		v.VisitQSelf(v, q)
	}
}

func visitDefineOpaque(v Visitor, ps []OpaquePath) {
	for i := range ps {
		v.VisitId(v, ps[i].ID)
		v.VisitPath(v, &ps[i].Path)
	}
}

func visitEiiImpl(v Visitor, e *EiiImpl) {
	if e == nil {
		return
	}
	v.VisitId(v, e.NodeID)
	v.VisitPath(v, &e.EiiMacroPath)
	if e.KnownEiiMacroResolution != nil {
		v.VisitPath(v, e.KnownEiiMacroResolution)
	}
}

func visitRestriction(v Visitor, r *RestrictionKind) {
	if r.Restricted {
		v.VisitPath(v, r.Path)
		v.VisitId(v, r.ID)
	}
}

func visitWhereClause(v Visitor, w *WhereClause) {
	for _, p := range w.Predicates {
		v.VisitWherePredicate(v, p)
	}
}

// WalkCrate walks a crate's attributes and items.
func WalkCrate(v Visitor, c *Crate) {
	v.VisitId(v, c.ID)
	visitAttrs(v, c.Attrs)
	for _, it := range c.Items {
		v.VisitItem(v, it)
	}
}

// WalkItem walks an item.
func WalkItem(v Visitor, it *Item) {
	v.VisitId(v, it.ID)
	visitAttrs(v, it.Attrs)
	v.VisitVis(v, &it.Vis)
	switch k := it.Kind.(type) {
	case *Fn:
		v.VisitFn(v, FnKind{Kind: FnKindFn, Ctxt: FnCtxt{Kind: FnCtxtFree}, Vis: &it.Vis, Fn: k}, it.Attrs, it.Span, it.ID)
	case *ItemExternCrate:
		v.VisitIdent(v, k.Ident)
	case *ItemUse:
		v.VisitUseTree(v, &k.Tree)
	case *StaticItem:
		walkStaticItem(v, k)
	case *ConstBlockItem:
		v.VisitId(v, k.ID)
		v.VisitBlock(v, k.Block)
	case *ConstItem:
		walkConstItem(v, k)
	case *ItemMod:
		v.VisitIdent(v, k.Ident)
		for _, it := range k.Items {
			v.VisitItem(v, it)
		}
	case *ForeignMod:
		v.VisitForeignMod(v, k)
	case *InlineAsm:
		v.VisitInlineAsm(v, k)
	case *TyAlias:
		walkTyAlias(v, k)
	case *ItemEnum:
		v.VisitIdent(v, k.Ident)
		v.VisitGenerics(v, &k.Generics)
		for _, vr := range k.Def.Variants {
			v.VisitVariant(v, vr)
		}
	case *ItemStruct:
		v.VisitIdent(v, k.Ident)
		v.VisitGenerics(v, &k.Generics)
		v.VisitVariantData(v, &k.Data)
	case *ItemUnion:
		v.VisitIdent(v, k.Ident)
		v.VisitGenerics(v, &k.Generics)
		v.VisitVariantData(v, &k.Data)
	case *Impl:
		v.VisitGenerics(v, &k.Generics)
		ctxt := AssocInherentImpl
		if k.OfTrait != nil {
			ctxt = AssocTraitImpl
			v.VisitTraitRef(v, &k.OfTrait.TraitRef)
		}
		v.VisitTy(v, k.SelfTy)
		for _, ai := range k.Items {
			v.VisitAssocItem(v, ai, ctxt)
		}
	case *Trait:
		visitRestriction(v, &k.ImplRestriction.Kind)
		v.VisitIdent(v, k.Ident)
		v.VisitGenerics(v, &k.Generics)
		visitBounds(v, k.Bounds, BoundKindSuperTraits)
		for _, ai := range k.Items {
			v.VisitAssocItem(v, ai, AssocTrait)
		}
	case *TraitAlias:
		v.VisitIdent(v, k.Ident)
		v.VisitGenerics(v, &k.Generics)
		visitBounds(v, k.Bounds, BoundKindBound)
	case *MacCall:
		v.VisitMacCall(v, k)
	case *ItemMacroDef:
		v.VisitIdent(v, k.Ident)
		v.VisitMacroDef(v, &k.Def)
	case *Delegation:
		walkDelegation(v, k)
	case *DelegationMac:
		walkDelegationMac(v, k)
	case *TestBinderConstraints:
		v.VisitGenerics(v, &k.Generics)
		walkTestBinderBody(v, k.Body)
	default:
		base.Bugf("WalkItem: unknown item kind %T", k)
	}
}

// WalkAssocItem walks an associated item.
func WalkAssocItem(v Visitor, it *AssocItem, ctxt AssocCtxt) {
	v.VisitId(v, it.ID)
	visitAttrs(v, it.Attrs)
	v.VisitVis(v, &it.Vis)
	switch k := it.Kind.(type) {
	case *ConstItem:
		walkConstItem(v, k)
	case *Fn:
		v.VisitFn(v, FnKind{Kind: FnKindFn, Ctxt: FnCtxt{Kind: FnCtxtAssoc, Assoc: ctxt}, Vis: &it.Vis, Fn: k},
			it.Attrs, it.Span, it.ID)
	case *TyAlias:
		walkTyAlias(v, k)
	case *MacCall:
		v.VisitMacCall(v, k)
	case *Delegation:
		walkDelegation(v, k)
	case *DelegationMac:
		walkDelegationMac(v, k)
	default:
		base.Bugf("WalkAssocItem: unknown kind %T", k)
	}
}

// WalkForeignItem walks a foreign item.
func WalkForeignItem(v Visitor, it *ForeignItem) {
	v.VisitId(v, it.ID)
	visitAttrs(v, it.Attrs)
	v.VisitVis(v, &it.Vis)
	switch k := it.Kind.(type) {
	case *StaticItem:
		walkStaticItem(v, k)
	case *Fn:
		v.VisitFn(v, FnKind{Kind: FnKindFn, Ctxt: FnCtxt{Kind: FnCtxtForeign}, Vis: &it.Vis, Fn: k}, it.Attrs, it.Span, it.ID)
	case *TyAlias:
		walkTyAlias(v, k)
	case *MacCall:
		v.VisitMacCall(v, k)
	default:
		base.Bugf("WalkForeignItem: unknown kind %T", k)
	}
}

func walkStaticItem(v Visitor, s *StaticItem) {
	v.VisitIdent(v, s.Ident)
	v.VisitTy(v, s.Ty)
	visitOptExpr(v, s.Expr)
	visitDefineOpaque(v, s.DefineOpaque)
	visitEiiImpl(v, s.EiiImpl)
}

func walkConstItem(v Visitor, c *ConstItem) {
	v.VisitIdent(v, c.Ident)
	v.VisitGenerics(v, &c.Generics)
	v.VisitTy(v, c.Ty)
	visitOptExpr(v, c.Body)
	visitDefineOpaque(v, c.DefineOpaque)
}

func walkTyAlias(v Visitor, t *TyAlias) {
	v.VisitIdent(v, t.Ident)
	v.VisitGenerics(v, &t.Generics)
	visitWhereClause(v, &t.AfterWhereClause)
	visitBounds(v, t.Bounds, BoundKindBound)
	visitOptTy(v, t.Ty)
}

func walkDelegation(v Visitor, d *Delegation) {
	v.VisitId(v, d.ID)
	visitQSelf(v, d.QSelf)
	v.VisitPath(v, &d.Path)
	v.VisitIdent(v, d.Ident)
	visitOptIdent(v, d.Rename)
	if d.Body != nil {
		v.VisitBlock(v, d.Body)
	}
}

func walkDelegationMac(v Visitor, d *DelegationMac) {
	visitQSelf(v, d.QSelf)
	v.VisitPath(v, &d.Prefix)
	for _, s := range d.Suffixes {
		v.VisitIdent(v, s.Ident)
		visitOptIdent(v, s.Rename)
	}
	if d.Body != nil {
		v.VisitBlock(v, d.Body)
	}
}

func walkTestBinderBody(v Visitor, b *TestBinderBody) {
	for i := range b.Items {
		it := &b.Items[i]
		switch it.Kind {
		case TestBinderItemForall:
			f := it.Forall
			v.VisitId(v, f.NodeID)
			v.VisitGenerics(v, &f.Generics)
			walkTestBinderBody(v, &f.Body)
			for _, c := range f.AssertOnExit {
				walkTestBinderConstraint(v, c)
			}
		case TestBinderItemExists:
			e := it.Exists
			v.VisitId(v, e.NodeID)
			visitGenericParams(v, e.Params)
			walkTestBinderBody(v, &e.Body)
		case TestBinderItemRegionEquality:
			v.VisitLifetime(v, &it.RegionEquality.Lhs, LifetimeCtxtBound)
			v.VisitLifetime(v, &it.RegionEquality.Rhs, LifetimeCtxtBound)
		case TestBinderItemConstraint:
			walkTestBinderConstraint(v, it.Constraint)
		case TestBinderItemPredicate:
			v.VisitWherePredicate(v, it.Predicate)
		}
	}
}

func walkTestBinderConstraint(v Visitor, c *TestBinderConstraint) {
	switch c.Kind {
	case TestBinderAnd, TestBinderOr:
		for _, x := range c.Items {
			walkTestBinderConstraint(v, x)
		}
	case TestBinderLifetime:
		v.VisitLifetime(v, &c.LhsLt, LifetimeCtxtBound)
		v.VisitLifetime(v, &c.RhsLt, LifetimeCtxtBound)
	case TestBinderPlaceholderOutlives:
		v.VisitTy(v, c.LhsTy)
		v.VisitLifetime(v, &c.RhsLt, LifetimeCtxtBound)
	case TestBinderAliasOutlives:
		b := c.Bound
		v.VisitId(v, b.NodeID)
		visitGenericParams(v, b.Params)
		v.VisitTy(v, b.Lhs)
		v.VisitLifetime(v, &b.Rhs, LifetimeCtxtBound)
	}
}

// WalkFn walks a function item or closure.
func WalkFn(v Visitor, fk FnKind) {
	if fk.Kind == FnKindFn {
		f := fk.Fn
		v.VisitIdent(v, f.Ident)
		v.VisitFnHeader(v, &f.Sig.Header)
		v.VisitGenerics(v, &f.Generics)
		v.VisitFnDecl(v, f.Sig.Decl)
		if f.Contract != nil {
			v.VisitContract(v, f.Contract)
		}
		if f.Body != nil {
			v.VisitBlock(v, f.Body)
		}
		visitDefineOpaque(v, f.DefineOpaque)
		visitEiiImpl(v, f.EiiImpl)
		return
	}
	c := fk.Closure
	v.VisitClosureBinder(v, &c.Binder)
	if c.CoroutineMarker != nil {
		v.VisitCoroutineMarker(v, c.CoroutineMarker)
	}
	v.VisitFnDecl(v, c.FnDecl)
	v.VisitExpr(v, c.Body)
}

// WalkFnHeader walks a function header.
func WalkFnHeader(v Visitor, h *FnHeader) {
	if h.CoroutineMarker != nil {
		v.VisitCoroutineMarker(v, h.CoroutineMarker)
	}
}

// WalkFnDecl walks parameters and return type.
func WalkFnDecl(v Visitor, d *FnDecl) {
	for _, p := range d.Inputs {
		v.VisitParam(v, p)
	}
	v.VisitFnRetTy(v, &d.Output)
}

// WalkFnRetTy walks a return type.
func WalkFnRetTy(v Visitor, r *FnRetTy) { visitOptTy(v, r.Ty) }

// WalkParam walks a parameter.
func WalkParam(v Visitor, p *Param) {
	visitAttrs(v, p.Attrs)
	v.VisitTy(v, p.Ty)
	v.VisitPat(v, p.Pat)
	v.VisitId(v, p.ID)
}

// WalkContract walks a function contract.
func WalkContract(v Visitor, c *FnContract) {
	for _, s := range c.Declarations {
		v.VisitStmt(v, s)
	}
	visitOptExpr(v, c.Requires)
	visitOptExpr(v, c.Ensures)
}

// WalkClosureBinder walks `for<..>` of a closure.
func WalkClosureBinder(v Visitor, b *ClosureBinder) { visitGenericParams(v, b.GenericParams) }

// WalkGenerics walks generic parameters and the where clause.
func WalkGenerics(v Visitor, g *Generics) {
	visitGenericParams(v, g.Params)
	visitWhereClause(v, &g.WhereClause)
}

// WalkGenericParam walks a generic parameter.
func WalkGenericParam(v Visitor, p *GenericParam) {
	v.VisitId(v, p.ID)
	v.VisitIdent(v, p.Ident)
	visitAttrs(v, p.Attrs)
	visitBounds(v, p.Bounds, BoundKindBound)
	switch k := p.Kind.(type) {
	case *GenericParamType:
		visitOptTy(v, k.Default)
	case *GenericParamConst:
		v.VisitTy(v, k.Ty)
		if k.Default != nil {
			v.VisitAnonConst(v, k.Default)
		}
	}
}

// WalkWherePredicate walks a where predicate.
func WalkWherePredicate(v Visitor, p *WherePredicate) {
	visitAttrs(v, p.Attrs)
	switch k := p.Kind.(type) {
	case *WhereBoundPredicate:
		visitGenericParams(v, k.BoundGenericParams)
		v.VisitTy(v, k.BoundedTy)
		visitBounds(v, k.Bounds, BoundKindBound)
	case *WhereRegionPredicate:
		v.VisitLifetime(v, &k.Lifetime, LifetimeCtxtBound)
		visitBounds(v, k.Bounds, BoundKindBound)
	}
	v.VisitId(v, p.ID)
}

// WalkParamBound walks a generic bound.
func WalkParamBound(v Visitor, b GenericBound) {
	switch k := b.(type) {
	case *PolyTraitRef:
		v.VisitPolyTraitRef(v, k)
	case *Lifetime:
		v.VisitLifetime(v, k, LifetimeCtxtBound)
	case *PreciseCapturing:
		for _, a := range k.Args {
			v.VisitPreciseCapturingArg(v, a)
		}
	}
}

// WalkPolyTraitRef walks a possibly higher-ranked trait reference.
func WalkPolyTraitRef(v Visitor, p *PolyTraitRef) {
	visitGenericParams(v, p.BoundGenericParams)
	v.VisitTraitRef(v, &p.TraitRef)
}

// WalkTraitRef walks a trait reference.
func WalkTraitRef(v Visitor, t *TraitRef) {
	v.VisitPath(v, &t.Path)
	v.VisitId(v, t.RefID)
}

// WalkPreciseCapturingArg walks an argument of `use<..>`.
func WalkPreciseCapturingArg(v Visitor, a PreciseCapturingArg) {
	switch k := a.(type) {
	case *Lifetime:
		v.VisitLifetime(v, k, LifetimeCtxtGenericArg)
	case *PreciseCapturingPath:
		v.VisitPath(v, &k.Path)
		v.VisitId(v, k.ID)
	}
}

// WalkLifetime walks a lifetime.
func WalkLifetime(v Visitor, l *Lifetime) {
	v.VisitId(v, l.ID)
	v.VisitIdent(v, l.Ident)
}

// WalkPath walks a path's segments.
func WalkPath(v Visitor, p *Path) {
	for i := range p.Segments {
		v.VisitPathSegment(v, &p.Segments[i])
	}
}

// WalkPathSegment walks a path segment.
func WalkPathSegment(v Visitor, s *PathSegment) {
	v.VisitIdent(v, s.Ident)
	v.VisitId(v, s.ID)
	if s.Args != nil {
		v.VisitGenericArgs(v, s.Args)
	}
}

// WalkGenericArgs walks generic arguments.
func WalkGenericArgs(v Visitor, a GenericArgs) {
	switch k := a.(type) {
	case *AngleBracketedArgs:
		for _, arg := range k.Args {
			if c, ok := arg.(*AssocItemConstraint); ok {
				v.VisitAssocItemConstraint(v, c)
			} else {
				v.VisitGenericArg(v, arg.(GenericArg))
			}
		}
	case *ParenthesizedArgs:
		for _, p := range k.Inputs {
			v.VisitParam(v, p)
		}
		v.VisitFnRetTy(v, &k.Output)
	}
}

// WalkGenericArg walks a generic argument.
func WalkGenericArg(v Visitor, a GenericArg) {
	switch k := a.(type) {
	case *Lifetime:
		v.VisitLifetime(v, k, LifetimeCtxtGenericArg)
	case *Ty:
		v.VisitTy(v, k)
	case *AnonConst:
		v.VisitAnonConst(v, k)
	}
}

// WalkAssocItemConstraint walks `Item = T` / `Item: Bounds`.
func WalkAssocItemConstraint(v Visitor, c *AssocItemConstraint) {
	v.VisitId(v, c.ID)
	v.VisitIdent(v, c.Ident)
	if c.GenArgs != nil {
		v.VisitGenericArgs(v, c.GenArgs)
	}
	switch k := c.Kind.(type) {
	case *AssocConstraintEquality:
		switch t := k.Term.(type) {
		case *Ty:
			v.VisitTy(v, t)
		case *AnonConst:
			v.VisitAnonConst(v, t)
		}
	case *AssocConstraintBound:
		visitBounds(v, k.Bounds, BoundKindBound)
	}
}

// WalkAnonConst walks an anonymous constant.
func WalkAnonConst(v Visitor, c *AnonConst) {
	v.VisitId(v, c.ID)
	v.VisitExpr(v, c.Value)
}

// WalkTy walks a type.
func WalkTy(v Visitor, t *Ty) {
	v.VisitId(v, t.ID)
	switch k := t.Kind.(type) {
	case *TySlice:
		v.VisitTy(v, k.Elem)
	case *TyArray:
		v.VisitTy(v, k.Elem)
		v.VisitAnonConst(v, k.Len)
	case *TyPtr:
		v.VisitTy(v, k.Elem)
	case *TyRef:
		if k.Lifetime != nil {
			v.VisitLifetime(v, k.Lifetime, LifetimeCtxtRef)
		}
		v.VisitTy(v, k.Elem)
	case *TyPinnedRef:
		if k.Lifetime != nil {
			v.VisitLifetime(v, k.Lifetime, LifetimeCtxtRef)
		}
		v.VisitTy(v, k.Elem)
	case *FnPtrTy:
		visitGenericParams(v, k.GenericParams)
		v.VisitFnDecl(v, k.Decl)
	case *UnsafeBinderTy:
		visitGenericParams(v, k.GenericParams)
		v.VisitTy(v, k.InnerTy)
	case *TyTup:
		for _, e := range k.Elems {
			v.VisitTy(v, e)
		}
	case *TyPath:
		visitQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
	case *TyTraitObject:
		visitBounds(v, k.Bounds, BoundKindTraitObject)
	case *TyImplTrait:
		v.VisitId(v, k.ID)
		visitBounds(v, k.Bounds, BoundKindImpl)
	case *TyParen:
		v.VisitTy(v, k.Ty)
	case *MacCall:
		v.VisitMacCall(v, k)
	case *TyPat:
		v.VisitTy(v, k.Ty)
		v.VisitTyPat(v, k.Pat)
	case *TyFieldOf:
		v.VisitTy(v, k.Ty)
		visitOptIdent(v, k.Variant)
		v.VisitIdent(v, k.Field)
	case *TyView:
		v.VisitTy(v, k.Ty)
	case *TyGcaMacro:
		v.VisitExpr(v, k.Expr)
	case *TyNever, *TyInfer, *TyImplicitSelf, *TyCVarArgs:
	default:
		base.Bugf("WalkTy: unknown kind %T", k)
	}
}

// WalkTyPat walks a pattern type's pattern.
func WalkTyPat(v Visitor, t *TyPattern) {
	v.VisitId(v, t.ID)
	switch k := t.Kind.(type) {
	case *TyPatRange:
		if k.Start != nil {
			v.VisitAnonConst(v, k.Start)
		}
		if k.End != nil {
			v.VisitAnonConst(v, k.End)
		}
	case *TyPatOr:
		for _, p := range k.Pats {
			v.VisitTyPat(v, p)
		}
	}
}

// WalkPat walks a pattern.
func WalkPat(v Visitor, p *Pat) {
	v.VisitId(v, p.ID)
	switch k := p.Kind.(type) {
	case *PatIdent:
		v.VisitIdent(v, k.Ident)
		if k.Sub != nil {
			v.VisitPat(v, k.Sub)
		}
	case *PatStruct:
		visitQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
		for _, f := range k.Fields {
			v.VisitPatField(v, f)
		}
	case *PatTupleStruct:
		visitQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
		visitPats(v, k.Pats)
	case *PatOr:
		visitPats(v, k.Pats)
	case *PatPath:
		visitQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
	case *PatTuple:
		visitPats(v, k.Pats)
	case *PatDeref:
		v.VisitPat(v, k.Pat)
	case *PatRef:
		v.VisitPat(v, k.Pat)
	case *PatExpr:
		v.VisitExpr(v, k.Expr)
	case *PatRange:
		visitOptExpr(v, k.Start)
		visitOptExpr(v, k.End)
	case *PatSlice:
		visitPats(v, k.Pats)
	case *PatGuard:
		v.VisitPat(v, k.Pat)
		v.VisitExpr(v, k.Guard.Cond)
	case *PatParen:
		v.VisitPat(v, k.Pat)
	case *MacCall:
		v.VisitMacCall(v, k)
	case *PatMissing, *PatWild, *PatRest, *PatNever:
	default:
		base.Bugf("WalkPat: unknown kind %T", k)
	}
}

func visitPats(v Visitor, ps []*Pat) {
	for _, p := range ps {
		v.VisitPat(v, p)
	}
}

// WalkPatField walks a struct pattern field.
func WalkPatField(v Visitor, f *PatField) {
	v.VisitIdent(v, f.Ident)
	v.VisitPat(v, f.Pat)
	visitAttrs(v, f.Attrs)
	v.VisitId(v, f.ID)
}

// WalkStmt walks a statement.
func WalkStmt(v Visitor, s *Stmt) {
	v.VisitId(v, s.ID)
	switch k := s.Kind.(type) {
	case *Local:
		v.VisitLocal(v, k)
	case *StmtItem:
		v.VisitItem(v, k.Item)
	case *StmtExpr:
		v.VisitExpr(v, k.Expr)
	case *StmtSemi:
		v.VisitExpr(v, k.Expr)
	case *MacCallStmt:
		visitAttrs(v, k.Attrs)
		v.VisitMacCall(v, k.Mac)
	case *StmtEmpty:
	default:
		base.Bugf("WalkStmt: unknown kind %T", k)
	}
}

// WalkLocal walks a `let` statement.
func WalkLocal(v Visitor, l *Local) {
	v.VisitId(v, l.ID)
	v.VisitPat(v, l.Pat)
	visitOptTy(v, l.Ty)
	visitOptExpr(v, l.Init)
	if l.Else != nil {
		v.VisitBlock(v, l.Else)
	}
	visitAttrs(v, l.Attrs)
}

// WalkBlock walks a block's statements.
func WalkBlock(v Visitor, b *Block) {
	for _, s := range b.Stmts {
		v.VisitStmt(v, s)
	}
	v.VisitId(v, b.ID)
}

// WalkArm walks a match arm.
func WalkArm(v Visitor, a *Arm) {
	visitAttrs(v, a.Attrs)
	v.VisitPat(v, a.Pat)
	if a.Guard != nil {
		v.VisitExpr(v, a.Guard.Cond)
	}
	visitOptExpr(v, a.Body)
	v.VisitId(v, a.ID)
}

// WalkExprField walks a struct expression field.
func WalkExprField(v Visitor, f *ExprField) {
	visitAttrs(v, f.Attrs)
	v.VisitId(v, f.ID)
	v.VisitIdent(v, f.Ident)
	v.VisitExpr(v, f.Expr)
}

// WalkExpr walks an expression in execution order.
func WalkExpr(v Visitor, e *Expr) {
	v.VisitId(v, e.ID)
	visitAttrs(v, e.Attrs)
	switch k := e.Kind.(type) {
	case *ExprArray:
		visitExprs(v, k.Elems)
	case *ExprConstBlock:
		v.VisitAnonConst(v, k.AnonConst)
	case *ExprRepeat:
		v.VisitExpr(v, k.Elem)
		v.VisitAnonConst(v, k.Count)
	case *StructExpr:
		visitQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
		for _, f := range k.Fields {
			v.VisitExprField(v, f)
		}
		if k.Rest.Kind == StructRestBase {
			v.VisitExpr(v, k.Rest.Base)
		}
	case *ExprTup:
		visitExprs(v, k.Elems)
	case *ExprCall:
		v.VisitExpr(v, k.Func)
		visitExprs(v, k.Args)
	case *MethodCall:
		v.VisitMethodReceiverExpr(v, k.Receiver)
		v.VisitPathSegment(v, &k.Seg)
		visitExprs(v, k.Args)
	case *ExprBinary:
		v.VisitExpr(v, k.Lhs)
		v.VisitExpr(v, k.Rhs)
	case *ExprAddrOf:
		v.VisitExpr(v, k.Expr)
	case *ExprUnary:
		v.VisitExpr(v, k.Expr)
	case *ExprCast:
		v.VisitExpr(v, k.Expr)
		v.VisitTy(v, k.Ty)
	case *ExprType:
		v.VisitExpr(v, k.Expr)
		v.VisitTy(v, k.Ty)
	case *ExprLet:
		v.VisitPat(v, k.Pat)
		v.VisitExpr(v, k.Expr)
	case *ExprIf:
		v.VisitExpr(v, k.Cond)
		v.VisitBlock(v, k.Then)
		visitOptExpr(v, k.Else)
	case *ExprWhile:
		v.VisitExpr(v, k.Cond)
		v.VisitBlock(v, k.Body)
		visitOptLabel(v, k.Label)
	case *ForLoop:
		v.VisitPat(v, k.Pat)
		v.VisitExpr(v, k.Iter)
		v.VisitBlock(v, k.Body)
		visitOptLabel(v, k.Label)
	case *ExprLoop:
		v.VisitBlock(v, k.Body)
		visitOptLabel(v, k.Label)
	case *ExprMatch:
		v.VisitExpr(v, k.Scrutinee)
		for _, a := range k.Arms {
			v.VisitArm(v, a)
		}
	case *Closure:
		v.VisitFn(v, FnKind{Kind: FnKindClosure, Closure: k}, e.Attrs, e.Span, e.ID)
	case *ExprBlock:
		v.VisitBlock(v, k.Block)
		visitOptLabel(v, k.Label)
	case *ExprGen:
		v.VisitBlock(v, k.Block)
	case *ExprAwait:
		v.VisitExpr(v, k.Expr)
	case *ExprMove:
		v.VisitExpr(v, k.Expr)
	case *ExprUse:
		v.VisitExpr(v, k.Expr)
	case *ExprAssign:
		v.VisitExpr(v, k.Lhs)
		v.VisitExpr(v, k.Rhs)
	case *ExprAssignOp:
		v.VisitExpr(v, k.Lhs)
		v.VisitExpr(v, k.Rhs)
	case *ExprFieldAccess:
		v.VisitExpr(v, k.Expr)
		v.VisitIdent(v, k.Ident)
	case *ExprIndex:
		v.VisitExpr(v, k.Expr)
		v.VisitExpr(v, k.Index)
	case *ExprRange:
		visitOptExpr(v, k.Start)
		visitOptExpr(v, k.End)
	case *ExprPath:
		visitQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
	case *ExprBreak:
		visitOptLabel(v, k.Label)
		visitOptExpr(v, k.Expr)
	case *ExprContinue:
		visitOptLabel(v, k.Label)
	case *ExprRet:
		visitOptExpr(v, k.Expr)
	case *ExprYeet:
		visitOptExpr(v, k.Expr)
	case *ExprBecome:
		v.VisitExpr(v, k.Expr)
	case *MacCall:
		v.VisitMacCall(v, k)
	case *ExprParen:
		v.VisitExpr(v, k.Expr)
	case *InlineAsm:
		v.VisitInlineAsm(v, k)
	case *FormatArgs:
		v.VisitFormatArgs(v, k)
	case *ExprOffsetOf:
		v.VisitTy(v, k.Container)
		for _, f := range k.Fields {
			v.VisitIdent(v, f)
		}
	case *ExprYield:
		visitOptExpr(v, k.Expr)
	case *ExprTry:
		v.VisitExpr(v, k.Expr)
	case *ExprTryBlock:
		v.VisitBlock(v, k.Block)
		visitOptTy(v, k.Ty)
	case *ExprUnsafeBinderCast:
		v.VisitExpr(v, k.Expr)
		visitOptTy(v, k.Ty)
	case *ExprGcaMacro:
		v.VisitExpr(v, k.Expr)
	case *ExprLit, *ExprIncludedBytes, *ExprUnderscore:
	default:
		base.Bugf("WalkExpr: unknown kind %T", k)
	}
}

// WalkVariant walks an enum variant.
func WalkVariant(v Visitor, vr *Variant) {
	visitAttrs(v, vr.Attrs)
	v.VisitId(v, vr.ID)
	v.VisitVis(v, &vr.Vis)
	v.VisitIdent(v, vr.Ident)
	v.VisitVariantData(v, &vr.Data)
	if vr.DisrExpr != nil {
		v.VisitAnonConst(v, vr.DisrExpr)
	}
}

// WalkVariantData walks a struct's or variant's fields.
func WalkVariantData(v Visitor, d *VariantData) {
	for _, f := range d.Fields {
		v.VisitFieldDef(v, f)
	}
	if d.Kind != VariantStruct {
		v.VisitId(v, d.CtorID)
	}
}

// WalkFieldDef walks a field definition.
func WalkFieldDef(v Visitor, f *FieldDef) {
	visitAttrs(v, f.Attrs)
	v.VisitId(v, f.ID)
	v.VisitVis(v, &f.Vis)
	if x := f.Extras; x != nil {
		visitRestriction(v, &x.MutRestriction.Kind)
		if x.Default != nil {
			v.VisitAnonConst(v, x.Default)
		}
	}
	visitOptIdent(v, f.Ident)
	v.VisitTy(v, f.Ty)
}

// WalkVis walks a visibility.
func WalkVis(v Visitor, vis *Visibility) {
	if vis.Kind == VisRestricted {
		v.VisitPath(v, vis.Path)
		v.VisitId(v, vis.ID)
	}
}

// WalkUseTree walks a use tree.
func WalkUseTree(v Visitor, t *UseTree) {
	v.VisitPath(v, &t.Prefix)
	switch t.Kind {
	case UseTreeSimple:
		visitOptIdent(v, t.Rename)
	case UseTreeNested:
		for i := range t.Nested {
			v.VisitUseTree(v, &t.Nested[i].Tree)
			v.VisitId(v, t.Nested[i].ID)
		}
	}
}

// WalkAttribute walks an attribute's path and `= expr` argument.
func WalkAttribute(v Visitor, a *Attribute) {
	if a.Kind != AttrNormal {
		return
	}
	item := &a.Normal.Item
	v.VisitPath(v, &item.Path)
	if item.Args.Kind == AttrArgsEq {
		v.VisitExpr(v, item.Args.Expr)
	}
}

// WalkInlineAsm walks asm operands.
func WalkInlineAsm(v Visitor, a *InlineAsm) {
	for i := range a.Operands {
		op := &a.Operands[i]
		switch op.Kind {
		case AsmOperandIn, AsmOperandInOut:
			v.VisitExpr(v, op.Expr)
		case AsmOperandOut:
			visitOptExpr(v, op.Expr)
		case AsmOperandSplitInOut:
			v.VisitExpr(v, op.Expr)
			visitOptExpr(v, op.OutExpr)
		case AsmOperandConst:
			v.VisitAnonConst(v, op.AnonConst)
		case AsmOperandSym:
			v.VisitInlineAsmSym(v, op.Sym)
		case AsmOperandLabel:
			v.VisitBlock(v, op.Block)
		}
	}
}

// WalkInlineAsmSym walks a `sym` operand.
func WalkInlineAsmSym(v Visitor, s *InlineAsmSym) {
	v.VisitId(v, s.ID)
	visitQSelf(v, s.QSelf)
	v.VisitPath(v, &s.Path)
}

// WalkFormatArgs walks format_args! arguments.
func WalkFormatArgs(v Visitor, f *FormatArgs) {
	for i := range f.Arguments.arguments {
		arg := &f.Arguments.arguments[i]
		if arg.Kind.Kind != FormatArgNormal {
			v.VisitIdent(v, arg.Kind.Ident)
		}
		v.VisitExpr(v, arg.Expr)
	}
}
