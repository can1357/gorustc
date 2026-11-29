package hir

import "cmd/compile/internal/rust/base"

// This file ports rustc_hir::intravisit.
//
// Every method of [Visitor] is a hook. The default behavior, provided by
// embedding [VisitorBase], recursively walks the node through the matching
// Walk* function. Walks visit a body in execution order: a pre-order
// traversal is consistent with the reverse post-order of the CFG on each
// node's initial point (e.g. a let's initializer is visited before its
// pattern, an assignment's rhs before its lhs).
//
// Nested items and bodies are not part of their parent's tree: by default
// VisitNestedItem & co. do nothing. Set VisitorBase.Bodies to visit nested
// bodies (rustc's nested_filter::OnlyBodies) and VisitorBase.Items as well
// to visit nested items (nested_filter::All).
//
// Unlike rustc, visit methods return nothing; a visitor that wants to stop
// early records that and stops calling the Walk functions.

// FnKindTag is the variant of an [FnKind].
type FnKindTag uint8

const (
	// FnKindItemFn is a free function: Ident, Generics, Header are set.
	FnKindItemFn FnKindTag = iota
	// FnKindMethod is an associated function: Ident, Sig are set.
	FnKindMethod
	// FnKindClosure is a closure.
	FnKindClosure
)

// FnKind describes the function whose declaration and body VisitFn visits.
type FnKind struct {
	Tag      FnKindTag
	Ident    base.Ident
	Generics *Generics
	Header   *FnHeader
	Sig      *FnSig
}

// HeaderOf returns the fn header, nil for closures.
func (k FnKind) HeaderOf() *FnHeader {
	switch k.Tag {
	case FnKindItemFn:
		return k.Header
	case FnKindMethod:
		return &k.Sig.Header
	}
	return nil
}

// InferKind says where a `_` visited by VisitInfer was: exactly one field
// is set (rustc's InferKind::Ty, ::Const, ::Ambig).
type InferKind struct {
	Ty    *Ty
	Const *ConstArg
	Ambig *InferArg
}

// BodyMap retrieves bodies by id; *OwnerNodes implements it for the bodies
// of its owner.
type BodyMap interface {
	Body(id BodyId) *Body
}

// ItemMap retrieves nested item-likes by id.
type ItemMap interface {
	Item(id ItemId) *Item
	TraitItem(id TraitItemId) *TraitItem
	ImplItem(id ImplItemId) *ImplItem
	ForeignItem(id ForeignItemId) *ForeignItem
}

// Visitor is the HIR visitor. Embed [VisitorBase] for the default methods
// and override the ones you need, calling the Walk* function to continue
// into children.
type Visitor interface {
	VisitNestedItem(id ItemId)
	VisitNestedTraitItem(id TraitItemId)
	VisitNestedImplItem(id ImplItemId)
	VisitNestedForeignItem(id ForeignItemId)
	VisitNestedBody(id BodyId)

	VisitParam(p *Param)
	VisitItem(i *Item)
	VisitBody(b *Body)
	VisitId(id HirId)
	VisitName(name string)
	VisitIdent(ident base.Ident)
	VisitMod(m *Mod, sp base.Span, id HirId)
	VisitForeignItem(i *ForeignItem)
	VisitLocal(l *LetStmt)
	VisitBlock(b *Block)
	VisitStmt(s *Stmt)
	VisitArm(a *Arm)
	VisitPat(p *Pat)
	VisitPatField(f *PatField)
	VisitPatExpr(e *PatExpr)
	VisitLit(id HirId, lit *Lit, negated bool)
	VisitAnonConst(c *AnonConst)
	VisitInlineConst(c *ConstBlock)
	VisitGenericArg(a GenericArg)
	// VisitTy is never called with a TyInfer type; those go to VisitInfer.
	VisitTy(t *Ty)
	VisitConstItemRhs(c *ConstItemRhs)
	// VisitConstArg is never called with ConstArgInfer; those go to
	// VisitInfer.
	VisitConstArg(c *ConstArg)
	VisitInfer(id HirId, sp base.Span, kind InferKind)
	VisitExpr(e *Expr)
	VisitExprField(f *ExprField)
	VisitConstArgExprField(f *ConstArgExprField)
	VisitPatternTypePattern(p *TyPat)
	VisitGenericParam(p *GenericParam)
	VisitConstParamDefault(param HirId, ct *ConstArg)
	VisitGenerics(g *Generics)
	VisitWherePredicate(p *WherePredicate)
	VisitFnRetTy(r *FnRetTy)
	VisitFnDecl(d *FnDecl)
	VisitFn(fk FnKind, decl *FnDecl, body BodyId, sp base.Span, def base.DefId)
	VisitUse(tree *UseTree, id HirId, def base.DefId)
	VisitTraitItem(t *TraitItem)
	VisitTraitItemRef(id TraitItemId)
	VisitImplItem(i *ImplItem)
	VisitForeignItemRef(id ForeignItemId)
	VisitImplItemRef(id ImplItemId)
	VisitTraitRef(t *TraitRef)
	VisitParamBound(b *PolyTraitRef)
	VisitPolyTraitRef(t *PolyTraitRef)
	VisitOpaqueTy(o *OpaqueTy)
	VisitVariantData(d *VariantData)
	VisitFieldDef(f *FieldDef)
	VisitEnumDef(d *EnumDef)
	VisitVariant(v *Variant)
	VisitLabel(l *Label)
	// VisitQPath's id and span are those of the enclosing type, pattern,
	// expression, ...
	VisitQPath(q QPath, id HirId, sp base.Span)
	VisitPath(p *Path, id HirId)
	VisitPathSegment(s *PathSegment)
	VisitGenericArgs(a *GenericArgs)
	VisitAssocItemConstraint(c *AssocItemConstraint)
	VisitDefaultness(d Defaultness)
	VisitInlineAsm(asm *InlineAsm, id HirId)
}

// VisitorBase provides the default Visitor methods. Self must be set to
// the embedding visitor so that walks dispatch to its overrides.
type VisitorBase struct {
	Self Visitor
	// Bodies, when non-nil, makes VisitNestedBody visit nested bodies.
	Bodies BodyMap
	// Items, when non-nil, makes VisitNested{Item,TraitItem,ImplItem,
	// ForeignItem} visit nested item-likes.
	Items ItemMap
}

func (b *VisitorBase) self() Visitor {
	if b.Self == nil {
		base.Bugf("hir.VisitorBase.Self not set")
	}
	return b.Self
}

func (b *VisitorBase) VisitNestedItem(id ItemId) {
	if b.Items != nil {
		b.self().VisitItem(b.Items.Item(id))
	}
}
func (b *VisitorBase) VisitNestedTraitItem(id TraitItemId) {
	if b.Items != nil {
		b.self().VisitTraitItem(b.Items.TraitItem(id))
	}
}
func (b *VisitorBase) VisitNestedImplItem(id ImplItemId) {
	if b.Items != nil {
		b.self().VisitImplItem(b.Items.ImplItem(id))
	}
}
func (b *VisitorBase) VisitNestedForeignItem(id ForeignItemId) {
	if b.Items != nil {
		b.self().VisitForeignItem(b.Items.ForeignItem(id))
	}
}
func (b *VisitorBase) VisitNestedBody(id BodyId) {
	if b.Bodies != nil {
		b.self().VisitBody(b.Bodies.Body(id))
	}
}

func (b *VisitorBase) VisitParam(p *Param)                   { WalkParam(b.self(), p) }
func (b *VisitorBase) VisitItem(i *Item)                     { WalkItem(b.self(), i) }
func (b *VisitorBase) VisitBody(body *Body)                  { WalkBody(b.self(), body) }
func (b *VisitorBase) VisitId(HirId)                         {}
func (b *VisitorBase) VisitName(string)                      {}
func (b *VisitorBase) VisitIdent(ident base.Ident)           { b.self().VisitName(ident.Name) }
func (b *VisitorBase) VisitMod(m *Mod, _ base.Span, _ HirId) { WalkMod(b.self(), m) }
func (b *VisitorBase) VisitForeignItem(i *ForeignItem)       { WalkForeignItem(b.self(), i) }
func (b *VisitorBase) VisitLocal(l *LetStmt)                 { WalkLocal(b.self(), l) }
func (b *VisitorBase) VisitBlock(blk *Block)                 { WalkBlock(b.self(), blk) }
func (b *VisitorBase) VisitStmt(s *Stmt)                     { WalkStmt(b.self(), s) }
func (b *VisitorBase) VisitArm(a *Arm)                       { WalkArm(b.self(), a) }
func (b *VisitorBase) VisitPat(p *Pat)                       { WalkPat(b.self(), p) }
func (b *VisitorBase) VisitPatField(f *PatField)             { WalkPatField(b.self(), f) }
func (b *VisitorBase) VisitPatExpr(e *PatExpr)               { WalkPatExpr(b.self(), e) }
func (b *VisitorBase) VisitLit(HirId, *Lit, bool)            {}
func (b *VisitorBase) VisitAnonConst(c *AnonConst)           { WalkAnonConst(b.self(), c) }
func (b *VisitorBase) VisitInlineConst(c *ConstBlock)        { WalkInlineConst(b.self(), c) }
func (b *VisitorBase) VisitGenericArg(a GenericArg)          { WalkGenericArg(b.self(), a) }
func (b *VisitorBase) VisitTy(t *Ty)                         { WalkTy(b.self(), t) }
func (b *VisitorBase) VisitConstItemRhs(c *ConstItemRhs)     { WalkConstItemRhs(b.self(), c) }
func (b *VisitorBase) VisitConstArg(c *ConstArg)             { WalkConstArg(b.self(), c) }
func (b *VisitorBase) VisitInfer(id HirId, _ base.Span, _ InferKind) {
	b.self().VisitId(id)
}
func (b *VisitorBase) VisitExpr(e *Expr)           { WalkExpr(b.self(), e) }
func (b *VisitorBase) VisitExprField(f *ExprField) { WalkExprField(b.self(), f) }
func (b *VisitorBase) VisitConstArgExprField(f *ConstArgExprField) {
	WalkConstArgExprField(b.self(), f)
}
func (b *VisitorBase) VisitPatternTypePattern(p *TyPat)  { WalkTyPat(b.self(), p) }
func (b *VisitorBase) VisitGenericParam(p *GenericParam) { WalkGenericParam(b.self(), p) }
func (b *VisitorBase) VisitConstParamDefault(_ HirId, ct *ConstArg) {
	WalkConstParamDefault(b.self(), ct)
}
func (b *VisitorBase) VisitGenerics(g *Generics)             { WalkGenerics(b.self(), g) }
func (b *VisitorBase) VisitWherePredicate(p *WherePredicate) { WalkWherePredicate(b.self(), p) }
func (b *VisitorBase) VisitFnRetTy(r *FnRetTy)               { WalkFnRetTy(b.self(), r) }
func (b *VisitorBase) VisitFnDecl(d *FnDecl)                 { WalkFnDecl(b.self(), d) }
func (b *VisitorBase) VisitFn(fk FnKind, d *FnDecl, body BodyId, _ base.Span, def base.DefId) {
	WalkFn(b.self(), fk, d, body, def)
}
func (b *VisitorBase) VisitUse(tree *UseTree, id HirId, _ base.DefId) {
	WalkUse(b.self(), tree, id)
}
func (b *VisitorBase) VisitTraitItem(t *TraitItem)               { WalkTraitItem(b.self(), t) }
func (b *VisitorBase) VisitTraitItemRef(id TraitItemId)          { b.self().VisitNestedTraitItem(id) }
func (b *VisitorBase) VisitImplItem(i *ImplItem)                 { WalkImplItem(b.self(), i) }
func (b *VisitorBase) VisitForeignItemRef(id ForeignItemId)      { b.self().VisitNestedForeignItem(id) }
func (b *VisitorBase) VisitImplItemRef(id ImplItemId)            { b.self().VisitNestedImplItem(id) }
func (b *VisitorBase) VisitTraitRef(t *TraitRef)                 { WalkTraitRef(b.self(), t) }
func (b *VisitorBase) VisitParamBound(p *PolyTraitRef)           { b.self().VisitPolyTraitRef(p) }
func (b *VisitorBase) VisitPolyTraitRef(t *PolyTraitRef)         { WalkPolyTraitRef(b.self(), t) }
func (b *VisitorBase) VisitOpaqueTy(o *OpaqueTy)                 { WalkOpaqueTy(b.self(), o) }
func (b *VisitorBase) VisitVariantData(d *VariantData)           { WalkVariantData(b.self(), d) }
func (b *VisitorBase) VisitFieldDef(f *FieldDef)                 { WalkFieldDef(b.self(), f) }
func (b *VisitorBase) VisitEnumDef(d *EnumDef)                   { WalkEnumDef(b.self(), d) }
func (b *VisitorBase) VisitVariant(v *Variant)                   { WalkVariant(b.self(), v) }
func (b *VisitorBase) VisitLabel(l *Label)                       { b.self().VisitIdent(l.Ident) }
func (b *VisitorBase) VisitQPath(q QPath, id HirId, _ base.Span) { WalkQPath(b.self(), q, id) }
func (b *VisitorBase) VisitPath(p *Path, _ HirId)                { WalkPath(b.self(), p) }
func (b *VisitorBase) VisitPathSegment(s *PathSegment)           { WalkPathSegment(b.self(), s) }
func (b *VisitorBase) VisitGenericArgs(a *GenericArgs)           { WalkGenericArgs(b.self(), a) }
func (b *VisitorBase) VisitAssocItemConstraint(c *AssocItemConstraint) {
	WalkAssocItemConstraint(b.self(), c)
}
func (b *VisitorBase) VisitDefaultness(Defaultness)            {}
func (b *VisitorBase) VisitInlineAsm(asm *InlineAsm, id HirId) { WalkInlineAsm(b.self(), asm, id) }

// VisitTyUnambig visits a type in a position where `_` is a type: TyInfer
// goes to VisitInfer, everything else to VisitTy.
func VisitTyUnambig(v Visitor, t *Ty) {
	if _, ok := t.Kind.(*TyInfer); ok {
		v.VisitInfer(t.HirId, t.Span, InferKind{Ty: t})
		return
	}
	v.VisitTy(t)
}

// VisitConstArgUnambig visits a const argument in a position where `_` is a
// const: ConstArgInfer goes to VisitInfer, everything else to
// VisitConstArg.
func VisitConstArgUnambig(v Visitor, c *ConstArg) {
	if _, ok := c.Kind.(*ConstArgInfer); ok {
		v.VisitInfer(c.HirId, c.Span, InferKind{Const: c})
		return
	}
	v.VisitConstArg(c)
}

func WalkParam(v Visitor, p *Param) {
	v.VisitId(p.HirId)
	v.VisitPat(p.Pat)
}

func WalkItem(v Visitor, item *Item) {
	v.VisitId(item.HirId())
	switch k := item.Kind.(type) {
	case *ItemExternCrate:
		if k.OrigName != "" {
			v.VisitName(k.OrigName)
		}
		v.VisitIdent(k.Ident)
	case *UseTree:
		v.VisitUse(k, item.HirId(), item.OwnerId)
	case *ItemStatic:
		v.VisitIdent(k.Ident)
		VisitTyUnambig(v, k.Ty)
		v.VisitNestedBody(k.Body)
	case *ItemConst:
		v.VisitIdent(k.Ident)
		v.VisitGenerics(k.Generics)
		VisitTyUnambig(v, k.Ty)
		v.VisitConstItemRhs(k.Rhs)
	case *ItemFn:
		v.VisitIdent(k.Ident)
		v.VisitFn(FnKind{Tag: FnKindItemFn, Ident: k.Ident, Generics: k.Generics, Header: &k.Sig.Header},
			k.Sig.Decl, k.Body, item.Span, item.OwnerId)
	case *ItemMacro:
		v.VisitIdent(k.Ident)
	case *ItemMod:
		v.VisitIdent(k.Ident)
		v.VisitMod(k.Mod, item.Span, item.HirId())
	case *ItemForeignMod:
		for _, id := range k.Items {
			v.VisitForeignItemRef(id)
		}
	case *ItemGlobalAsm:
		v.VisitNestedBody(k.FakeBody)
	case *ItemTyAlias:
		v.VisitIdent(k.Ident)
		v.VisitGenerics(k.Generics)
		VisitTyUnambig(v, k.Ty)
	case *ItemEnum:
		v.VisitIdent(k.Ident)
		v.VisitGenerics(k.Generics)
		v.VisitEnumDef(&k.Def)
	case *Impl:
		v.VisitGenerics(k.Generics)
		if k.OfTrait != nil {
			v.VisitTraitRef(k.OfTrait.TraitRef)
		}
		VisitTyUnambig(v, k.SelfTy)
		for _, id := range k.Items {
			v.VisitImplItemRef(id)
		}
	case *ItemStruct:
		v.VisitIdent(k.Ident)
		v.VisitGenerics(k.Generics)
		v.VisitVariantData(k.Data)
	case *ItemUnion:
		v.VisitIdent(k.Ident)
		v.VisitGenerics(k.Generics)
		v.VisitVariantData(k.Data)
	case *ItemTrait:
		if k.ImplRestriction != nil {
			for _, s := range k.ImplRestriction.Segments {
				v.VisitPathSegment(s)
			}
		}
		v.VisitIdent(k.Ident)
		v.VisitGenerics(k.Generics)
		for _, b := range k.Bounds {
			v.VisitParamBound(b)
		}
		for _, id := range k.Items {
			v.VisitTraitItemRef(id)
		}
	case *ItemTraitAlias:
		v.VisitIdent(k.Ident)
		v.VisitGenerics(k.Generics)
		for _, b := range k.Bounds {
			v.VisitParamBound(b)
		}
	default:
		base.Bugf("WalkItem: unknown item kind %T", item.Kind)
	}
}

func WalkBody(v Visitor, b *Body) {
	for _, p := range b.Params {
		v.VisitParam(p)
	}
	v.VisitExpr(b.Value)
}

func WalkMod(v Visitor, m *Mod) {
	for _, id := range m.ItemIds {
		v.VisitNestedItem(id)
	}
}

func WalkForeignItem(v Visitor, fi *ForeignItem) {
	v.VisitId(fi.HirId())
	v.VisitIdent(fi.Ident)
	switch k := fi.Kind.(type) {
	case *ForeignItemFn:
		v.VisitGenerics(k.Generics)
		v.VisitFnDecl(k.Sig.Decl)
		for _, id := range k.ParamIdents {
			if id != nil {
				v.VisitIdent(*id)
			}
		}
	case *ForeignItemStatic:
		VisitTyUnambig(v, k.Ty)
	case *ForeignItemType:
	default:
		base.Bugf("WalkForeignItem: unknown kind %T", fi.Kind)
	}
}

func WalkLocal(v Visitor, l *LetStmt) {
	// The initializer dominates the local's definition, so it comes first.
	if l.Init != nil {
		v.VisitExpr(l.Init)
	}
	v.VisitId(l.HirId)
	v.VisitPat(l.Pat)
	if l.Els != nil {
		v.VisitBlock(l.Els)
	}
	if l.Ty != nil {
		VisitTyUnambig(v, l.Ty)
	}
}

func WalkBlock(v Visitor, b *Block) {
	v.VisitId(b.HirId)
	for _, s := range b.Stmts {
		v.VisitStmt(s)
	}
	if b.Expr != nil {
		v.VisitExpr(b.Expr)
	}
}

func WalkStmt(v Visitor, s *Stmt) {
	v.VisitId(s.HirId)
	switch k := s.Kind.(type) {
	case *LetStmt:
		v.VisitLocal(k)
	case *StmtItem:
		v.VisitNestedItem(k.Item)
	case *StmtExpr:
		v.VisitExpr(k.Expr)
	case *StmtSemi:
		v.VisitExpr(k.Expr)
	default:
		base.Bugf("WalkStmt: unknown kind %T", s.Kind)
	}
}

func WalkArm(v Visitor, a *Arm) {
	v.VisitId(a.HirId)
	v.VisitPat(a.Pat)
	if a.Guard != nil {
		v.VisitExpr(a.Guard)
	}
	v.VisitExpr(a.Body)
}

func WalkTyPat(v Visitor, p *TyPat) {
	v.VisitId(p.HirId)
	switch k := p.Kind.(type) {
	case *TyPatRange:
		VisitConstArgUnambig(v, k.Start)
		VisitConstArgUnambig(v, k.End)
	case *TyPatOr:
		for _, q := range k.Pats {
			v.VisitPatternTypePattern(q)
		}
	case *TyPatNotNull, *TyPatErr:
	default:
		base.Bugf("WalkTyPat: unknown kind %T", p.Kind)
	}
}

func WalkPat(v Visitor, p *Pat) {
	v.VisitId(p.HirId)
	switch k := p.Kind.(type) {
	case *PatTupleStruct:
		v.VisitQPath(k.QPath, p.HirId, p.Span)
		for _, q := range k.Pats {
			v.VisitPat(q)
		}
	case *PatStruct:
		v.VisitQPath(k.QPath, p.HirId, p.Span)
		for _, f := range k.Fields {
			v.VisitPatField(f)
		}
	case *PatOr:
		for _, q := range k.Pats {
			v.VisitPat(q)
		}
	case *PatTuple:
		for _, q := range k.Pats {
			v.VisitPat(q)
		}
	case *PatDeref:
		v.VisitPat(k.Sub)
	case *PatRef:
		v.VisitPat(k.Sub)
	case *PatBinding:
		v.VisitIdent(k.Ident)
		if k.Sub != nil {
			v.VisitPat(k.Sub)
		}
	case *PatExpr:
		v.VisitPatExpr(k)
	case *PatRange:
		if k.Lo != nil {
			v.VisitPatExpr(k.Lo)
		}
		if k.Hi != nil {
			v.VisitPatExpr(k.Hi)
		}
	case *PatMissing, *PatNever, *PatWild, *PatErr:
	case *PatSlice:
		for _, q := range k.Before {
			v.VisitPat(q)
		}
		if k.Slice != nil {
			v.VisitPat(k.Slice)
		}
		for _, q := range k.After {
			v.VisitPat(q)
		}
	case *PatGuard:
		v.VisitPat(k.Sub)
		v.VisitExpr(k.Cond)
	default:
		base.Bugf("WalkPat: unknown kind %T", p.Kind)
	}
}

func WalkPatField(v Visitor, f *PatField) {
	v.VisitId(f.HirId)
	v.VisitIdent(f.Ident)
	v.VisitPat(f.Pat)
}

func WalkPatExpr(v Visitor, e *PatExpr) {
	v.VisitId(e.HirId)
	switch k := e.Kind.(type) {
	case *PatExprLit:
		v.VisitLit(e.HirId, &k.Lit, k.Negated)
	case *PatExprPath:
		v.VisitQPath(k.QPath, e.HirId, e.Span)
	default:
		base.Bugf("WalkPatExpr: unknown kind %T", e.Kind)
	}
}

func WalkAnonConst(v Visitor, c *AnonConst) {
	v.VisitId(c.HirId)
	v.VisitNestedBody(c.Body)
}

func WalkInlineConst(v Visitor, c *ConstBlock) {
	v.VisitId(c.HirId)
	v.VisitNestedBody(c.Body)
}

func WalkExpr(v Visitor, e *Expr) {
	v.VisitId(e.HirId)
	switch k := e.Kind.(type) {
	case *ExprArray:
		for _, x := range k.Elems {
			v.VisitExpr(x)
		}
	case *ConstBlock:
		v.VisitInlineConst(k)
	case *ExprRepeat:
		v.VisitExpr(k.Elem)
		VisitConstArgUnambig(v, k.Count)
	case *ExprStruct:
		v.VisitQPath(k.QPath, e.HirId, e.Span)
		for _, f := range k.Fields {
			v.VisitExprField(f)
		}
		if k.Tail.Kind == StructTailBase {
			v.VisitExpr(k.Tail.Base)
		}
	case *ExprTup:
		for _, x := range k.Elems {
			v.VisitExpr(x)
		}
	case *ExprCall:
		v.VisitExpr(k.Fn)
		for _, x := range k.Args {
			v.VisitExpr(x)
		}
	case *ExprMethodCall:
		v.VisitPathSegment(k.Segment)
		v.VisitExpr(k.Receiver)
		for _, x := range k.Args {
			v.VisitExpr(x)
		}
	case *ExprUse:
		v.VisitExpr(k.Expr)
	case *ExprBinary:
		v.VisitExpr(k.Lhs)
		v.VisitExpr(k.Rhs)
	case *ExprAddrOf:
		v.VisitExpr(k.Expr)
	case *ExprUnary:
		v.VisitExpr(k.Expr)
	case *ExprCast:
		v.VisitExpr(k.Expr)
		VisitTyUnambig(v, k.Ty)
	case *ExprType:
		v.VisitExpr(k.Expr)
		VisitTyUnambig(v, k.Ty)
	case *ExprDropTemps:
		v.VisitExpr(k.Expr)
	case *LetExpr:
		// Same order as WalkLocal.
		v.VisitExpr(k.Init)
		v.VisitPat(k.Pat)
		if k.Ty != nil {
			VisitTyUnambig(v, k.Ty)
		}
	case *ExprIf:
		v.VisitExpr(k.Cond)
		v.VisitExpr(k.Then)
		if k.Else != nil {
			v.VisitExpr(k.Else)
		}
	case *ExprLoop:
		if k.Label != nil {
			v.VisitLabel(k.Label)
		}
		v.VisitBlock(k.Body)
	case *ExprMatch:
		v.VisitExpr(k.Scrutinee)
		for _, a := range k.Arms {
			v.VisitArm(a)
		}
	case *Closure:
		v.VisitFn(FnKind{Tag: FnKindClosure}, k.FnDecl, k.Body, e.Span, k.DefId)
	case *ExprBlock:
		if k.Label != nil {
			v.VisitLabel(k.Label)
		}
		v.VisitBlock(k.Block)
	case *ExprAssign:
		v.VisitExpr(k.Rhs)
		v.VisitExpr(k.Lhs)
	case *ExprAssignOp:
		v.VisitExpr(k.Rhs)
		v.VisitExpr(k.Lhs)
	case *ExprFieldAccess:
		v.VisitExpr(k.Expr)
		v.VisitIdent(k.Field)
	case *ExprIndex:
		v.VisitExpr(k.Base)
		v.VisitExpr(k.Index)
	case *ExprPath:
		v.VisitQPath(k.QPath, e.HirId, e.Span)
	case *ExprBreak:
		if k.Dest.Label != nil {
			v.VisitLabel(k.Dest.Label)
		}
		if k.Value != nil {
			v.VisitExpr(k.Value)
		}
	case *ExprContinue:
		if k.Dest.Label != nil {
			v.VisitLabel(k.Dest.Label)
		}
	case *ExprRet:
		if k.Value != nil {
			v.VisitExpr(k.Value)
		}
	case *ExprBecome:
		v.VisitExpr(k.Expr)
	case *InlineAsm:
		v.VisitInlineAsm(k, e.HirId)
	case *ExprOffsetOf:
		VisitTyUnambig(v, k.Container)
		for _, f := range k.Fields {
			v.VisitIdent(f)
		}
	case *ExprYield:
		v.VisitExpr(k.Value)
	case *ExprUnsafeBinderCast:
		v.VisitExpr(k.Expr)
		if k.Ty != nil {
			VisitTyUnambig(v, k.Ty)
		}
	case *ExprLit:
		v.VisitLit(e.HirId, &k.Lit, false)
	case *ExprErr:
	default:
		base.Bugf("WalkExpr: unknown kind %T", e.Kind)
	}
}

func WalkExprField(v Visitor, f *ExprField) {
	v.VisitId(f.HirId)
	v.VisitIdent(f.Ident)
	v.VisitExpr(f.Expr)
}

func WalkConstArgExprField(v Visitor, f *ConstArgExprField) {
	v.VisitId(f.HirId)
	v.VisitIdent(f.Field)
	VisitConstArgUnambig(v, f.Expr)
}

func WalkGenericArg(v Visitor, a GenericArg) {
	switch a := a.(type) {
	case *Ty:
		v.VisitTy(a)
	case *ConstArg:
		v.VisitConstArg(a)
	case *InferArg:
		v.VisitInfer(a.HirId, a.Span, InferKind{Ambig: a})
	default:
		base.Bugf("WalkGenericArg: unknown arg %T", a)
	}
}

func WalkTy(v Visitor, t *Ty) {
	v.VisitId(t.HirId)
	switch k := t.Kind.(type) {
	case *TySlice:
		VisitTyUnambig(v, k.Elem)
	case *TyPtr:
		VisitTyUnambig(v, k.Elem)
	case *TyRef:
		VisitTyUnambig(v, k.Elem)
	case *TyNever:
	case *TyTup:
		for _, e := range k.Elems {
			VisitTyUnambig(v, e)
		}
	case *FnPtrTy:
		v.VisitFnDecl(k.Decl)
	case *UnsafeBinderTy:
		VisitTyUnambig(v, k.Inner)
	case *TyPath:
		v.VisitQPath(k.QPath, t.HirId, t.Span)
	case *OpaqueTy:
		v.VisitOpaqueTy(k)
	case *TyTraitAscription:
		for _, b := range k.Bounds {
			v.VisitParamBound(b)
		}
	case *TyArray:
		VisitTyUnambig(v, k.Elem)
		VisitConstArgUnambig(v, k.Len)
	case *TyTraitObject:
		for _, b := range k.Bounds {
			v.VisitPolyTraitRef(b)
		}
	case *TyErr:
	case *TyPattern:
		VisitTyUnambig(v, k.Base)
		v.VisitPatternTypePattern(k.Pat)
	case *TyFieldOf:
		VisitTyUnambig(v, k.Base)
		if k.Variant != nil {
			v.VisitIdent(*k.Variant)
		}
		v.VisitIdent(k.Field)
	case *TyView:
		VisitTyUnambig(v, k.Base)
		for _, f := range k.Fields {
			v.VisitIdent(f)
		}
	case *TyInfer:
		base.Bugf("WalkTy on TyInfer: use VisitTyUnambig")
	default:
		base.Bugf("WalkTy: unknown kind %T", t.Kind)
	}
}

func WalkConstItemRhs(v Visitor, c *ConstItemRhs) {
	if c.Direct != nil {
		VisitConstArgUnambig(v, c.Direct)
		return
	}
	v.VisitNestedBody(c.Body)
}

func WalkConstArg(v Visitor, c *ConstArg) {
	v.VisitId(c.HirId)
	switch k := c.Kind.(type) {
	case *ConstArgTup:
		for _, e := range k.Elems {
			VisitConstArgUnambig(v, e)
		}
	case *ConstArgStruct:
		v.VisitQPath(k.QPath, c.HirId, k.QPath.Span())
		for _, f := range k.Fields {
			v.VisitConstArgExprField(f)
		}
	case *ConstArgTupleCall:
		v.VisitQPath(k.QPath, c.HirId, k.QPath.Span())
		for _, a := range k.Args {
			VisitConstArgUnambig(v, a)
		}
	case *ConstArgArray:
		for _, a := range k.Elems {
			VisitConstArgUnambig(v, a)
		}
	case *ConstArgPath:
		v.VisitQPath(k.QPath, c.HirId, k.QPath.Span())
	case *ConstArgAnon:
		v.VisitAnonConst(k.Anon)
	case *ConstArgError, *ConstArgLiteral:
	case *ConstArgInfer:
		base.Bugf("WalkConstArg on ConstArgInfer: use VisitConstArgUnambig")
	default:
		base.Bugf("WalkConstArg: unknown kind %T", c.Kind)
	}
}

func WalkGenericParam(v Visitor, p *GenericParam) {
	v.VisitId(p.HirId)
	v.VisitIdent(p.Name)
	switch k := p.Kind.(type) {
	case *GenericParamType:
		if k.Default != nil {
			VisitTyUnambig(v, k.Default)
		}
	case *GenericParamConst:
		VisitTyUnambig(v, k.Ty)
		if k.Default != nil {
			v.VisitConstParamDefault(p.HirId, k.Default)
		}
	default:
		base.Bugf("WalkGenericParam: unknown kind %T", p.Kind)
	}
}

func WalkConstParamDefault(v Visitor, ct *ConstArg) { VisitConstArgUnambig(v, ct) }

func WalkGenerics(v Visitor, g *Generics) {
	for _, p := range g.Params {
		v.VisitGenericParam(p)
	}
	for _, p := range g.Predicates {
		v.VisitWherePredicate(p)
	}
}

func WalkWherePredicate(v Visitor, p *WherePredicate) {
	v.VisitId(p.HirId)
	VisitTyUnambig(v, p.BoundedTy)
	for _, b := range p.Bounds {
		v.VisitParamBound(b)
	}
}

func WalkFnDecl(v Visitor, d *FnDecl) {
	for _, t := range d.Inputs {
		VisitTyUnambig(v, t)
	}
	v.VisitFnRetTy(&d.Output)
}

func WalkFnRetTy(v Visitor, r *FnRetTy) {
	if r.Ty != nil {
		VisitTyUnambig(v, r.Ty)
	}
}

func WalkFn(v Visitor, fk FnKind, d *FnDecl, body BodyId, _ base.DefId) {
	v.VisitFnDecl(d)
	WalkFnKind(v, fk)
	v.VisitNestedBody(body)
}

func WalkFnKind(v Visitor, fk FnKind) {
	if fk.Tag == FnKindItemFn {
		v.VisitGenerics(fk.Generics)
	}
}

func WalkUse(v Visitor, tree *UseTree, id HirId) {
	v.VisitId(id)
	for _, r := range PresentItems(tree.Prefix.Res) {
		v.VisitPath(&Path{Span: tree.Prefix.Span, Res: r, Segments: tree.Prefix.Segments}, id)
	}
	switch tree.Kind {
	case UseSingle:
		v.VisitIdent(tree.Ident)
	case UseGlob:
	case UseNested:
		for _, n := range tree.Nested {
			v.VisitUse(n.Tree, n.HirId, n.DefId)
		}
	}
}

func WalkTraitItem(v Visitor, ti *TraitItem) {
	id := ti.HirId()
	v.VisitIdent(ti.Ident)
	v.VisitGenerics(ti.Generics)
	v.VisitDefaultness(ti.Defaultness)
	v.VisitId(id)
	switch k := ti.Kind.(type) {
	case *TraitItemConst:
		VisitTyUnambig(v, k.Ty)
		if k.Rhs != nil {
			v.VisitConstItemRhs(k.Rhs)
		}
	case *TraitItemFn:
		if k.Trait.Provided {
			v.VisitFn(FnKind{Tag: FnKindMethod, Ident: ti.Ident, Sig: &k.Sig}, k.Sig.Decl, k.Trait.Body,
				ti.Span, ti.OwnerId)
		} else {
			v.VisitFnDecl(k.Sig.Decl)
			for _, p := range k.Trait.ParamIdents {
				if p != nil {
					v.VisitIdent(*p)
				}
			}
		}
	case *TraitItemType:
		for _, b := range k.Bounds {
			v.VisitParamBound(b)
		}
		if k.Default != nil {
			VisitTyUnambig(v, k.Default)
		}
	default:
		base.Bugf("WalkTraitItem: unknown kind %T", ti.Kind)
	}
}

func WalkImplItem(v Visitor, ii *ImplItem) {
	v.VisitIdent(ii.Ident)
	v.VisitGenerics(ii.Generics)
	v.VisitId(ii.HirId())
	if ii.ImplKind.Trait {
		v.VisitDefaultness(ii.ImplKind.Defaultness)
	}
	switch k := ii.Kind.(type) {
	case *ImplItemConst:
		VisitTyUnambig(v, k.Ty)
		v.VisitConstItemRhs(k.Rhs)
	case *ImplItemFn:
		v.VisitFn(FnKind{Tag: FnKindMethod, Ident: ii.Ident, Sig: &k.Sig}, k.Sig.Decl, k.Body, ii.Span, ii.OwnerId)
	case *ImplItemType:
		VisitTyUnambig(v, k.Ty)
	default:
		base.Bugf("WalkImplItem: unknown kind %T", ii.Kind)
	}
}

func WalkTraitRef(v Visitor, t *TraitRef) {
	v.VisitId(t.HirRefId)
	v.VisitPath(t.Path, t.HirRefId)
}

func WalkPolyTraitRef(v Visitor, t *PolyTraitRef) { v.VisitTraitRef(t.TraitRef) }

func WalkOpaqueTy(v Visitor, o *OpaqueTy) {
	v.VisitId(o.HirId)
	for _, b := range o.Bounds {
		v.VisitParamBound(b)
	}
}

func WalkVariantData(v Visitor, d *VariantData) {
	if id, ok := d.CtorHirId(); ok {
		v.VisitId(id)
	}
	for _, f := range d.Fields {
		v.VisitFieldDef(f)
	}
}

func WalkFieldDef(v Visitor, f *FieldDef) {
	if f.MutRestriction != nil {
		for _, s := range f.MutRestriction.Segments {
			v.VisitPathSegment(s)
		}
	}
	v.VisitId(f.HirId)
	v.VisitIdent(f.Ident)
	if f.Default != nil {
		v.VisitAnonConst(f.Default)
	}
	VisitTyUnambig(v, f.Ty)
}

func WalkEnumDef(v Visitor, d *EnumDef) {
	for _, vr := range d.Variants {
		v.VisitVariant(vr)
	}
}

func WalkVariant(v Visitor, vr *Variant) {
	v.VisitIdent(vr.Ident)
	v.VisitId(vr.HirId)
	v.VisitVariantData(vr.Data)
	if vr.DisrExpr != nil {
		v.VisitAnonConst(vr.DisrExpr)
	}
}

func WalkQPath(v Visitor, q QPath, id HirId) {
	switch q := q.(type) {
	case *QPathResolved:
		if q.QSelf != nil {
			VisitTyUnambig(v, q.QSelf)
		}
		v.VisitPath(q.Path, id)
	case *QPathTypeRelative:
		VisitTyUnambig(v, q.QSelf)
		v.VisitPathSegment(q.Segment)
	default:
		base.Bugf("WalkQPath: unknown qpath %T", q)
	}
}

func WalkPath(v Visitor, p *Path) {
	for _, s := range p.Segments {
		v.VisitPathSegment(s)
	}
}

func WalkPathSegment(v Visitor, s *PathSegment) {
	v.VisitIdent(s.Ident)
	v.VisitId(s.HirId)
	if s.Args != nil {
		v.VisitGenericArgs(s.Args)
	}
}

func WalkGenericArgs(v Visitor, a *GenericArgs) {
	for _, arg := range a.Args {
		v.VisitGenericArg(arg)
	}
	for _, c := range a.Constraints {
		v.VisitAssocItemConstraint(c)
	}
}

func WalkAssocItemConstraint(v Visitor, c *AssocItemConstraint) {
	v.VisitId(c.HirId)
	v.VisitIdent(c.Ident)
	if c.GenArgs != nil {
		v.VisitGenericArgs(c.GenArgs)
	}
	switch k := c.Kind.(type) {
	case *ConstraintEquality:
		switch t := k.Term.(type) {
		case *Ty:
			VisitTyUnambig(v, t)
		case *ConstArg:
			VisitConstArgUnambig(v, t)
		default:
			base.Bugf("WalkAssocItemConstraint: unknown term %T", k.Term)
		}
	case *ConstraintBound:
		for _, b := range k.Bounds {
			v.VisitParamBound(b)
		}
	default:
		base.Bugf("WalkAssocItemConstraint: unknown kind %T", c.Kind)
	}
}

func WalkInlineAsm(v Visitor, asm *InlineAsm, id HirId) {
	for _, op := range asm.Operands {
		switch o := op.Op.(type) {
		case *AsmIn:
			v.VisitExpr(o.Expr)
		case *AsmInOut:
			v.VisitExpr(o.Expr)
		case *AsmOut:
			if o.Expr != nil {
				v.VisitExpr(o.Expr)
			}
		case *AsmSplitInOut:
			v.VisitExpr(o.InExpr)
			if o.OutExpr != nil {
				v.VisitExpr(o.OutExpr)
			}
		case *AsmConst:
			v.VisitInlineConst(o.AnonConst)
		case *AsmSymFn:
			v.VisitExpr(o.Expr)
		case *AsmSymStatic:
			v.VisitQPath(o.QPath, id, op.Span)
		case *AsmLabel:
			v.VisitBlock(o.Block)
		default:
			base.Bugf("WalkInlineAsm: unknown operand %T", op.Op)
		}
	}
}
