package syntax

import (
	"cmd/compile/internal/rust/base"
)

// This file ports rustc_ast::mut_visit: an in-place mutating AST walker.
//
// The protocol is the one of Visitor (see visit.go): every hook receives the
// driving visitor; DefaultMutVisitor's hooks walk the children; overrides
// call the Walk functions. Nodes are mutated in place through the pointers
// the hooks receive; an expression, pattern or type is replaced by
// assigning through its pointer (`*e = *replacement`). NodeIds and
// identifiers are passed by pointer so that they can be assigned.
//
// The FlatMap hooks let the macro expander and the cfg stripper replace one
// node of a list by zero or many: they append the node's replacements to
// out and return it (the default appends the walked node itself).
// FilterMapExpr returns nil to remove an expression from a list or
// statement.

// MutVisitor is an in-place AST visitor; see the file comment.
type MutVisitor interface {
	VisitCrate(v MutVisitor, c *Crate)
	VisitItem(v MutVisitor, it *Item)
	FlatMapItem(v MutVisitor, it *Item, out []*Item) []*Item
	VisitAssocItem(v MutVisitor, it *AssocItem, ctxt AssocCtxt)
	FlatMapAssocItem(v MutVisitor, it *AssocItem, ctxt AssocCtxt, out []*AssocItem) []*AssocItem
	VisitForeignItem(v MutVisitor, it *ForeignItem)
	FlatMapForeignItem(v MutVisitor, it *ForeignItem, out []*ForeignItem) []*ForeignItem
	VisitFn(v MutVisitor, fk FnKind, attrs []*Attribute, span base.Span, id NodeId)
	FlatMapStmt(v MutVisitor, s *Stmt, out []*Stmt) []*Stmt
	VisitLocal(v MutVisitor, l *Local)
	VisitBlock(v MutVisitor, b *Block)
	VisitExpr(v MutVisitor, e *Expr)
	FilterMapExpr(v MutVisitor, e *Expr) *Expr
	VisitMethodReceiverExpr(v MutVisitor, e *Expr)
	VisitArm(v MutVisitor, a *Arm)
	FlatMapArm(v MutVisitor, a *Arm, out []*Arm) []*Arm
	VisitExprField(v MutVisitor, f *ExprField)
	FlatMapExprField(v MutVisitor, f *ExprField, out []*ExprField) []*ExprField
	VisitPat(v MutVisitor, p *Pat)
	VisitPatField(v MutVisitor, f *PatField)
	FlatMapPatField(v MutVisitor, f *PatField, out []*PatField) []*PatField
	VisitTy(v MutVisitor, t *Ty)
	VisitTyPat(v MutVisitor, t *TyPattern)
	VisitAnonConst(v MutVisitor, c *AnonConst)
	VisitGenerics(v MutVisitor, g *Generics)
	VisitGenericParam(v MutVisitor, p *GenericParam)
	FlatMapGenericParam(v MutVisitor, p *GenericParam, out []*GenericParam) []*GenericParam
	VisitWherePredicate(v MutVisitor, p *WherePredicate)
	FlatMapWherePredicate(v MutVisitor, p *WherePredicate, out []*WherePredicate) []*WherePredicate
	VisitParamBound(v MutVisitor, b GenericBound, kind BoundKind)
	VisitPolyTraitRef(v MutVisitor, p *PolyTraitRef)
	VisitTraitRef(v MutVisitor, t *TraitRef)
	VisitPreciseCapturingArg(v MutVisitor, a PreciseCapturingArg)
	VisitLifetime(v MutVisitor, l *Lifetime, ctxt LifetimeCtxt)
	VisitPath(v MutVisitor, p *Path)
	VisitPathSegment(v MutVisitor, s *PathSegment)
	VisitGenericArgs(v MutVisitor, a GenericArgs)
	VisitGenericArg(v MutVisitor, a GenericArg)
	VisitAssocItemConstraint(v MutVisitor, c *AssocItemConstraint)
	VisitQSelf(v MutVisitor, q *QSelf)
	VisitFnDecl(v MutVisitor, d *FnDecl)
	VisitFnHeader(v MutVisitor, h *FnHeader)
	VisitFnRetTy(v MutVisitor, r *FnRetTy)
	VisitParam(v MutVisitor, p *Param)
	FlatMapParam(v MutVisitor, p *Param, out []*Param) []*Param
	VisitClosureBinder(v MutVisitor, b *ClosureBinder)
	VisitCoroutineMarker(v MutVisitor, m *CoroutineMarker)
	VisitContract(v MutVisitor, c *FnContract)
	VisitVariant(v MutVisitor, vr *Variant)
	FlatMapVariant(v MutVisitor, vr *Variant, out []*Variant) []*Variant
	VisitVariantData(v MutVisitor, d *VariantData)
	VisitFieldDef(v MutVisitor, f *FieldDef)
	FlatMapFieldDef(v MutVisitor, f *FieldDef, out []*FieldDef) []*FieldDef
	VisitVis(v MutVisitor, vis *Visibility)
	VisitUseTree(v MutVisitor, t *UseTree)
	VisitForeignMod(v MutVisitor, m *ForeignMod)
	VisitMacCall(v MutVisitor, m *MacCall)
	VisitMacroDef(v MutVisitor, m *MacroDef)
	VisitAttribute(v MutVisitor, a *Attribute)
	VisitInlineAsm(v MutVisitor, a *InlineAsm)
	VisitInlineAsmSym(v MutVisitor, s *InlineAsmSym)
	VisitFormatArgs(v MutVisitor, f *FormatArgs)
	VisitLabel(v MutVisitor, l *Label)
	VisitIdent(v MutVisitor, id *base.Ident)
	VisitId(v MutVisitor, id *NodeId)
}

// DefaultMutVisitor implements every MutVisitor hook by walking the
// node's children. Embed it and override hooks.
type DefaultMutVisitor struct{}

func (DefaultMutVisitor) VisitCrate(v MutVisitor, c *Crate) { MutWalkCrate(v, c) }
func (DefaultMutVisitor) VisitItem(v MutVisitor, it *Item)  { MutWalkItem(v, it) }
func (DefaultMutVisitor) FlatMapItem(v MutVisitor, it *Item, out []*Item) []*Item {
	v.VisitItem(v, it)
	return append(out, it)
}
func (DefaultMutVisitor) VisitAssocItem(v MutVisitor, it *AssocItem, ctxt AssocCtxt) {
	MutWalkAssocItem(v, it, ctxt)
}
func (DefaultMutVisitor) FlatMapAssocItem(v MutVisitor, it *AssocItem, ctxt AssocCtxt, out []*AssocItem) []*AssocItem {
	v.VisitAssocItem(v, it, ctxt)
	return append(out, it)
}
func (DefaultMutVisitor) VisitForeignItem(v MutVisitor, it *ForeignItem) { MutWalkForeignItem(v, it) }
func (DefaultMutVisitor) FlatMapForeignItem(v MutVisitor, it *ForeignItem, out []*ForeignItem) []*ForeignItem {
	v.VisitForeignItem(v, it)
	return append(out, it)
}
func (DefaultMutVisitor) VisitFn(v MutVisitor, fk FnKind, _ []*Attribute, _ base.Span, _ NodeId) {
	MutWalkFn(v, fk)
}
func (DefaultMutVisitor) FlatMapStmt(v MutVisitor, s *Stmt, out []*Stmt) []*Stmt {
	return MutWalkFlatMapStmt(v, s, out)
}
func (DefaultMutVisitor) VisitLocal(v MutVisitor, l *Local) { MutWalkLocal(v, l) }
func (DefaultMutVisitor) VisitBlock(v MutVisitor, b *Block) { MutWalkBlock(v, b) }
func (DefaultMutVisitor) VisitExpr(v MutVisitor, e *Expr)   { MutWalkExpr(v, e) }
func (DefaultMutVisitor) FilterMapExpr(v MutVisitor, e *Expr) *Expr {
	v.VisitExpr(v, e)
	return e
}
func (DefaultMutVisitor) VisitMethodReceiverExpr(v MutVisitor, e *Expr) { v.VisitExpr(v, e) }
func (DefaultMutVisitor) VisitArm(v MutVisitor, a *Arm)                 { MutWalkArm(v, a) }
func (DefaultMutVisitor) FlatMapArm(v MutVisitor, a *Arm, out []*Arm) []*Arm {
	v.VisitArm(v, a)
	return append(out, a)
}
func (DefaultMutVisitor) VisitExprField(v MutVisitor, f *ExprField) { MutWalkExprField(v, f) }
func (DefaultMutVisitor) FlatMapExprField(v MutVisitor, f *ExprField, out []*ExprField) []*ExprField {
	v.VisitExprField(v, f)
	return append(out, f)
}
func (DefaultMutVisitor) VisitPat(v MutVisitor, p *Pat)           { MutWalkPat(v, p) }
func (DefaultMutVisitor) VisitPatField(v MutVisitor, f *PatField) { MutWalkPatField(v, f) }
func (DefaultMutVisitor) FlatMapPatField(v MutVisitor, f *PatField, out []*PatField) []*PatField {
	v.VisitPatField(v, f)
	return append(out, f)
}
func (DefaultMutVisitor) VisitTy(v MutVisitor, t *Ty)               { MutWalkTy(v, t) }
func (DefaultMutVisitor) VisitTyPat(v MutVisitor, t *TyPattern)     { MutWalkTyPat(v, t) }
func (DefaultMutVisitor) VisitAnonConst(v MutVisitor, c *AnonConst) { MutWalkAnonConst(v, c) }
func (DefaultMutVisitor) VisitGenerics(v MutVisitor, g *Generics)   { MutWalkGenerics(v, g) }
func (DefaultMutVisitor) VisitGenericParam(v MutVisitor, p *GenericParam) {
	MutWalkGenericParam(v, p)
}
func (DefaultMutVisitor) FlatMapGenericParam(v MutVisitor, p *GenericParam, out []*GenericParam) []*GenericParam {
	v.VisitGenericParam(v, p)
	return append(out, p)
}
func (DefaultMutVisitor) VisitWherePredicate(v MutVisitor, p *WherePredicate) {
	MutWalkWherePredicate(v, p)
}
func (DefaultMutVisitor) FlatMapWherePredicate(v MutVisitor, p *WherePredicate, out []*WherePredicate) []*WherePredicate {
	v.VisitWherePredicate(v, p)
	return append(out, p)
}
func (DefaultMutVisitor) VisitParamBound(v MutVisitor, b GenericBound, _ BoundKind) {
	MutWalkParamBound(v, b)
}
func (DefaultMutVisitor) VisitPolyTraitRef(v MutVisitor, p *PolyTraitRef) { MutWalkPolyTraitRef(v, p) }
func (DefaultMutVisitor) VisitTraitRef(v MutVisitor, t *TraitRef) {
	v.VisitPath(v, &t.Path)
	v.VisitId(v, &t.RefID)
}
func (DefaultMutVisitor) VisitPreciseCapturingArg(v MutVisitor, a PreciseCapturingArg) {
	switch k := a.(type) {
	case *Lifetime:
		v.VisitLifetime(v, k, LifetimeCtxtGenericArg)
	case *PreciseCapturingPath:
		v.VisitPath(v, &k.Path)
		v.VisitId(v, &k.ID)
	}
}
func (DefaultMutVisitor) VisitLifetime(v MutVisitor, l *Lifetime, _ LifetimeCtxt) {
	v.VisitId(v, &l.ID)
	v.VisitIdent(v, &l.Ident)
}
func (DefaultMutVisitor) VisitPath(v MutVisitor, p *Path) {
	for i := range p.Segments {
		v.VisitPathSegment(v, &p.Segments[i])
	}
}
func (DefaultMutVisitor) VisitPathSegment(v MutVisitor, s *PathSegment) {
	v.VisitIdent(v, &s.Ident)
	v.VisitId(v, &s.ID)
	if s.Args != nil {
		v.VisitGenericArgs(v, s.Args)
	}
}
func (DefaultMutVisitor) VisitGenericArgs(v MutVisitor, a GenericArgs) { MutWalkGenericArgs(v, a) }
func (DefaultMutVisitor) VisitGenericArg(v MutVisitor, a GenericArg)   { MutWalkGenericArg(v, a) }
func (DefaultMutVisitor) VisitAssocItemConstraint(v MutVisitor, c *AssocItemConstraint) {
	MutWalkAssocItemConstraint(v, c)
}
func (DefaultMutVisitor) VisitQSelf(v MutVisitor, q *QSelf) { v.VisitTy(v, q.Ty) }
func (DefaultMutVisitor) VisitFnDecl(v MutVisitor, d *FnDecl) {
	d.Inputs = flatMapInPlace(d.Inputs, func(p *Param, out []*Param) []*Param { return v.FlatMapParam(v, p, out) })
	v.VisitFnRetTy(v, &d.Output)
}
func (DefaultMutVisitor) VisitFnHeader(v MutVisitor, h *FnHeader) {
	if h.CoroutineMarker != nil {
		v.VisitCoroutineMarker(v, h.CoroutineMarker)
	}
}
func (DefaultMutVisitor) VisitFnRetTy(v MutVisitor, r *FnRetTy) {
	if r.Ty != nil {
		v.VisitTy(v, r.Ty)
	}
}
func (DefaultMutVisitor) VisitParam(v MutVisitor, p *Param) { MutWalkParam(v, p) }
func (DefaultMutVisitor) FlatMapParam(v MutVisitor, p *Param, out []*Param) []*Param {
	v.VisitParam(v, p)
	return append(out, p)
}
func (DefaultMutVisitor) VisitClosureBinder(v MutVisitor, b *ClosureBinder) {
	b.GenericParams = mutGenericParams(v, b.GenericParams)
}
func (DefaultMutVisitor) VisitCoroutineMarker(v MutVisitor, m *CoroutineMarker) {
	v.VisitId(v, &m.ClosureID)
	v.VisitId(v, &m.ReturnImplTraitID)
}
func (DefaultMutVisitor) VisitContract(v MutVisitor, c *FnContract) {
	c.Declarations = mutStmts(v, c.Declarations)
	mutOptExpr(v, c.Requires)
	mutOptExpr(v, c.Ensures)
}
func (DefaultMutVisitor) VisitVariant(v MutVisitor, vr *Variant) { MutWalkVariant(v, vr) }
func (DefaultMutVisitor) FlatMapVariant(v MutVisitor, vr *Variant, out []*Variant) []*Variant {
	v.VisitVariant(v, vr)
	return append(out, vr)
}
func (DefaultMutVisitor) VisitVariantData(v MutVisitor, d *VariantData) {
	d.Fields = flatMapInPlace(d.Fields, func(f *FieldDef, out []*FieldDef) []*FieldDef { return v.FlatMapFieldDef(v, f, out) })
	if d.Kind != VariantStruct {
		v.VisitId(v, &d.CtorID)
	}
}
func (DefaultMutVisitor) VisitFieldDef(v MutVisitor, f *FieldDef) { MutWalkFieldDef(v, f) }
func (DefaultMutVisitor) FlatMapFieldDef(v MutVisitor, f *FieldDef, out []*FieldDef) []*FieldDef {
	v.VisitFieldDef(v, f)
	return append(out, f)
}
func (DefaultMutVisitor) VisitVis(v MutVisitor, vis *Visibility) {
	if vis.Kind == VisRestricted {
		v.VisitPath(v, vis.Path)
		v.VisitId(v, &vis.ID)
	}
}
func (DefaultMutVisitor) VisitUseTree(v MutVisitor, t *UseTree) {
	v.VisitPath(v, &t.Prefix)
	switch t.Kind {
	case UseTreeSimple:
		mutOptIdent(v, &t.Rename)
	case UseTreeNested:
		for i := range t.Nested {
			v.VisitUseTree(v, &t.Nested[i].Tree)
			v.VisitId(v, &t.Nested[i].ID)
		}
	}
}
func (DefaultMutVisitor) VisitForeignMod(v MutVisitor, m *ForeignMod) {
	m.Items = flatMapInPlace(m.Items, func(it *ForeignItem, out []*ForeignItem) []*ForeignItem {
		return v.FlatMapForeignItem(v, it, out)
	})
}
func (DefaultMutVisitor) VisitMacCall(v MutVisitor, m *MacCall) { v.VisitPath(v, &m.Path) }
func (DefaultMutVisitor) VisitMacroDef(v MutVisitor, m *MacroDef) {
	if m.EiiDeclaration != nil {
		v.VisitPath(v, &m.EiiDeclaration.ForeignItem)
	}
}
func (DefaultMutVisitor) VisitAttribute(v MutVisitor, a *Attribute) {
	if a.Kind != AttrNormal {
		return
	}
	item := &a.Normal.Item
	v.VisitPath(v, &item.Path)
	if item.Args.Kind == AttrArgsEq {
		v.VisitExpr(v, item.Args.Expr)
	}
}
func (DefaultMutVisitor) VisitInlineAsm(v MutVisitor, a *InlineAsm) { MutWalkInlineAsm(v, a) }
func (DefaultMutVisitor) VisitInlineAsmSym(v MutVisitor, s *InlineAsmSym) {
	v.VisitId(v, &s.ID)
	mutQSelf(v, s.QSelf)
	v.VisitPath(v, &s.Path)
}
func (DefaultMutVisitor) VisitFormatArgs(v MutVisitor, f *FormatArgs) {
	for i := range f.Arguments.arguments {
		arg := &f.Arguments.arguments[i]
		if arg.Kind.Kind != FormatArgNormal {
			v.VisitIdent(v, &arg.Kind.Ident)
		}
		v.VisitExpr(v, arg.Expr)
	}
}
func (DefaultMutVisitor) VisitLabel(v MutVisitor, l *Label)  { v.VisitIdent(v, &l.Ident) }
func (DefaultMutVisitor) VisitIdent(MutVisitor, *base.Ident) {}
func (DefaultMutVisitor) VisitId(MutVisitor, *NodeId)        {}

// flatMapInPlace replaces each element of xs by the elements f appends for
// it, reusing xs's storage when the result fits.
func flatMapInPlace[T any](xs []T, f func(T, []T) []T) []T {
	var scratch []T
	w := 0
	for r := 0; r < len(xs); r++ {
		scratch = f(xs[r], scratch[:0])
		n := len(scratch)
		if w+n <= r+1 {
			copy(xs[w:], scratch)
			w += n
			continue
		}
		out := make([]T, 0, len(xs)+n)
		out = append(out, xs[:w]...)
		out = append(out, scratch...)
		for r++; r < len(xs); r++ {
			scratch = f(xs[r], scratch[:0])
			out = append(out, scratch...)
		}
		return out
	}
	clear(xs[w:])
	return xs[:w]
}

// filterMapExprs applies FilterMapExpr to each element, dropping nils.
func filterMapExprs(v MutVisitor, es []*Expr) []*Expr {
	w := 0
	for _, e := range es {
		if r := v.FilterMapExpr(v, e); r != nil {
			es[w] = r
			w++
		}
	}
	clear(es[w:])
	return es[:w]
}

func mutAttrs(v MutVisitor, attrs []*Attribute) {
	for _, a := range attrs {
		v.VisitAttribute(v, a)
	}
}

func mutOptIdent(v MutVisitor, id *base.Ident) {
	if id.Name != "" {
		v.VisitIdent(v, id)
	}
}

func mutOptExpr(v MutVisitor, e *Expr) {
	if e != nil {
		v.VisitExpr(v, e)
	}
}

func mutOptTy(v MutVisitor, t *Ty) {
	if t != nil {
		v.VisitTy(v, t)
	}
}

func mutOptLabel(v MutVisitor, l *Label) {
	if l != nil {
		v.VisitLabel(v, l)
	}
}

func mutQSelf(v MutVisitor, q *QSelf) {
	if q != nil {
		v.VisitQSelf(v, q)
	}
}

func mutGenericParams(v MutVisitor, ps []*GenericParam) []*GenericParam {
	return flatMapInPlace(ps, func(p *GenericParam, out []*GenericParam) []*GenericParam {
		return v.FlatMapGenericParam(v, p, out)
	})
}

func mutBounds(v MutVisitor, bs []GenericBound, kind BoundKind) {
	for _, b := range bs {
		v.VisitParamBound(v, b, kind)
	}
}

func mutStmts(v MutVisitor, ss []*Stmt) []*Stmt {
	return flatMapInPlace(ss, func(s *Stmt, out []*Stmt) []*Stmt { return v.FlatMapStmt(v, s, out) })
}

func mutItems(v MutVisitor, its []*Item) []*Item {
	return flatMapInPlace(its, func(it *Item, out []*Item) []*Item { return v.FlatMapItem(v, it, out) })
}

func mutAssocItems(v MutVisitor, its []*AssocItem, ctxt AssocCtxt) []*AssocItem {
	return flatMapInPlace(its, func(it *AssocItem, out []*AssocItem) []*AssocItem {
		return v.FlatMapAssocItem(v, it, ctxt, out)
	})
}

func mutWhereClause(v MutVisitor, w *WhereClause) {
	w.Predicates = flatMapInPlace(w.Predicates, func(p *WherePredicate, out []*WherePredicate) []*WherePredicate {
		return v.FlatMapWherePredicate(v, p, out)
	})
}

func mutDefineOpaque(v MutVisitor, ps []OpaquePath) {
	for i := range ps {
		v.VisitId(v, &ps[i].ID)
		v.VisitPath(v, &ps[i].Path)
	}
}

func mutEiiImpl(v MutVisitor, e *EiiImpl) {
	if e == nil {
		return
	}
	v.VisitId(v, &e.NodeID)
	v.VisitPath(v, &e.EiiMacroPath)
	if e.KnownEiiMacroResolution != nil {
		v.VisitPath(v, e.KnownEiiMacroResolution)
	}
}

func mutRestriction(v MutVisitor, r *RestrictionKind) {
	if r.Restricted {
		v.VisitPath(v, r.Path)
		v.VisitId(v, &r.ID)
	}
}

// MutWalkCrate walks a crate's attributes and items.
func MutWalkCrate(v MutVisitor, c *Crate) {
	v.VisitId(v, &c.ID)
	mutAttrs(v, c.Attrs)
	c.Items = mutItems(v, c.Items)
}

// MutWalkItem walks an item.
func MutWalkItem(v MutVisitor, it *Item) {
	v.VisitId(v, &it.ID)
	mutAttrs(v, it.Attrs)
	v.VisitVis(v, &it.Vis)
	switch k := it.Kind.(type) {
	case *Fn:
		v.VisitFn(v, FnKind{Kind: FnKindFn, Ctxt: FnCtxt{Kind: FnCtxtFree}, Vis: &it.Vis, Fn: k}, it.Attrs, it.Span, it.ID)
	case *ItemExternCrate:
		v.VisitIdent(v, &k.Ident)
	case *ItemUse:
		v.VisitUseTree(v, &k.Tree)
	case *StaticItem:
		mutWalkStaticItem(v, k)
	case *ConstBlockItem:
		v.VisitId(v, &k.ID)
		v.VisitBlock(v, k.Block)
	case *ConstItem:
		mutWalkConstItem(v, k)
	case *ItemMod:
		v.VisitIdent(v, &k.Ident)
		k.Items = mutItems(v, k.Items)
	case *ForeignMod:
		v.VisitForeignMod(v, k)
	case *InlineAsm:
		v.VisitInlineAsm(v, k)
	case *TyAlias:
		mutWalkTyAlias(v, k)
	case *ItemEnum:
		v.VisitIdent(v, &k.Ident)
		v.VisitGenerics(v, &k.Generics)
		k.Def.Variants = flatMapInPlace(k.Def.Variants, func(vr *Variant, out []*Variant) []*Variant {
			return v.FlatMapVariant(v, vr, out)
		})
	case *ItemStruct:
		v.VisitIdent(v, &k.Ident)
		v.VisitGenerics(v, &k.Generics)
		v.VisitVariantData(v, &k.Data)
	case *ItemUnion:
		v.VisitIdent(v, &k.Ident)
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
		k.Items = mutAssocItems(v, k.Items, ctxt)
	case *Trait:
		mutRestriction(v, &k.ImplRestriction.Kind)
		v.VisitIdent(v, &k.Ident)
		v.VisitGenerics(v, &k.Generics)
		mutBounds(v, k.Bounds, BoundKindSuperTraits)
		k.Items = mutAssocItems(v, k.Items, AssocTrait)
	case *TraitAlias:
		v.VisitIdent(v, &k.Ident)
		v.VisitGenerics(v, &k.Generics)
		mutBounds(v, k.Bounds, BoundKindBound)
	case *MacCall:
		v.VisitMacCall(v, k)
	case *ItemMacroDef:
		v.VisitIdent(v, &k.Ident)
		v.VisitMacroDef(v, &k.Def)
	case *Delegation:
		mutWalkDelegation(v, k)
	case *DelegationMac:
		mutWalkDelegationMac(v, k)
	case *TestBinderConstraints:
		v.VisitGenerics(v, &k.Generics)
		mutWalkTestBinderBody(v, k.Body)
	default:
		base.Bugf("MutWalkItem: unknown item kind %T", k)
	}
}

// MutWalkAssocItem walks an associated item.
func MutWalkAssocItem(v MutVisitor, it *AssocItem, ctxt AssocCtxt) {
	v.VisitId(v, &it.ID)
	mutAttrs(v, it.Attrs)
	v.VisitVis(v, &it.Vis)
	switch k := it.Kind.(type) {
	case *ConstItem:
		mutWalkConstItem(v, k)
	case *Fn:
		v.VisitFn(v, FnKind{Kind: FnKindFn, Ctxt: FnCtxt{Kind: FnCtxtAssoc, Assoc: ctxt}, Vis: &it.Vis, Fn: k},
			it.Attrs, it.Span, it.ID)
	case *TyAlias:
		mutWalkTyAlias(v, k)
	case *MacCall:
		v.VisitMacCall(v, k)
	case *Delegation:
		mutWalkDelegation(v, k)
	case *DelegationMac:
		mutWalkDelegationMac(v, k)
	default:
		base.Bugf("MutWalkAssocItem: unknown kind %T", k)
	}
}

// MutWalkForeignItem walks a foreign item.
func MutWalkForeignItem(v MutVisitor, it *ForeignItem) {
	v.VisitId(v, &it.ID)
	mutAttrs(v, it.Attrs)
	v.VisitVis(v, &it.Vis)
	switch k := it.Kind.(type) {
	case *StaticItem:
		mutWalkStaticItem(v, k)
	case *Fn:
		v.VisitFn(v, FnKind{Kind: FnKindFn, Ctxt: FnCtxt{Kind: FnCtxtForeign}, Vis: &it.Vis, Fn: k}, it.Attrs, it.Span, it.ID)
	case *TyAlias:
		mutWalkTyAlias(v, k)
	case *MacCall:
		v.VisitMacCall(v, k)
	default:
		base.Bugf("MutWalkForeignItem: unknown kind %T", k)
	}
}

func mutWalkStaticItem(v MutVisitor, s *StaticItem) {
	v.VisitIdent(v, &s.Ident)
	v.VisitTy(v, s.Ty)
	mutOptExpr(v, s.Expr)
	mutDefineOpaque(v, s.DefineOpaque)
	mutEiiImpl(v, s.EiiImpl)
}

func mutWalkConstItem(v MutVisitor, c *ConstItem) {
	v.VisitIdent(v, &c.Ident)
	v.VisitGenerics(v, &c.Generics)
	v.VisitTy(v, c.Ty)
	mutOptExpr(v, c.Body)
	mutDefineOpaque(v, c.DefineOpaque)
}

func mutWalkTyAlias(v MutVisitor, t *TyAlias) {
	v.VisitIdent(v, &t.Ident)
	v.VisitGenerics(v, &t.Generics)
	mutWhereClause(v, &t.AfterWhereClause)
	mutBounds(v, t.Bounds, BoundKindBound)
	mutOptTy(v, t.Ty)
}

func mutWalkDelegation(v MutVisitor, d *Delegation) {
	v.VisitId(v, &d.ID)
	mutQSelf(v, d.QSelf)
	v.VisitPath(v, &d.Path)
	v.VisitIdent(v, &d.Ident)
	mutOptIdent(v, &d.Rename)
	if d.Body != nil {
		v.VisitBlock(v, d.Body)
	}
}

func mutWalkDelegationMac(v MutVisitor, d *DelegationMac) {
	mutQSelf(v, d.QSelf)
	v.VisitPath(v, &d.Prefix)
	for i := range d.Suffixes {
		v.VisitIdent(v, &d.Suffixes[i].Ident)
		mutOptIdent(v, &d.Suffixes[i].Rename)
	}
	if d.Body != nil {
		v.VisitBlock(v, d.Body)
	}
}

func mutWalkTestBinderBody(v MutVisitor, b *TestBinderBody) {
	for i := range b.Items {
		it := &b.Items[i]
		switch it.Kind {
		case TestBinderItemForall:
			f := it.Forall
			v.VisitId(v, &f.NodeID)
			v.VisitGenerics(v, &f.Generics)
			mutWalkTestBinderBody(v, &f.Body)
			for _, c := range f.AssertOnExit {
				mutWalkTestBinderConstraint(v, c)
			}
		case TestBinderItemExists:
			e := it.Exists
			v.VisitId(v, &e.NodeID)
			e.Params = mutGenericParams(v, e.Params)
			mutWalkTestBinderBody(v, &e.Body)
		case TestBinderItemRegionEquality:
			v.VisitLifetime(v, &it.RegionEquality.Lhs, LifetimeCtxtBound)
			v.VisitLifetime(v, &it.RegionEquality.Rhs, LifetimeCtxtBound)
		case TestBinderItemConstraint:
			mutWalkTestBinderConstraint(v, it.Constraint)
		case TestBinderItemPredicate:
			v.VisitWherePredicate(v, it.Predicate)
		}
	}
}

func mutWalkTestBinderConstraint(v MutVisitor, c *TestBinderConstraint) {
	switch c.Kind {
	case TestBinderAnd, TestBinderOr:
		for _, x := range c.Items {
			mutWalkTestBinderConstraint(v, x)
		}
	case TestBinderLifetime:
		v.VisitLifetime(v, &c.LhsLt, LifetimeCtxtBound)
		v.VisitLifetime(v, &c.RhsLt, LifetimeCtxtBound)
	case TestBinderPlaceholderOutlives:
		v.VisitTy(v, c.LhsTy)
		v.VisitLifetime(v, &c.RhsLt, LifetimeCtxtBound)
	case TestBinderAliasOutlives:
		b := c.Bound
		v.VisitId(v, &b.NodeID)
		b.Params = mutGenericParams(v, b.Params)
		v.VisitTy(v, b.Lhs)
		v.VisitLifetime(v, &b.Rhs, LifetimeCtxtBound)
	}
}

// MutWalkFn walks a function item or closure.
func MutWalkFn(v MutVisitor, fk FnKind) {
	if fk.Kind == FnKindFn {
		f := fk.Fn
		v.VisitIdent(v, &f.Ident)
		v.VisitFnHeader(v, &f.Sig.Header)
		v.VisitGenerics(v, &f.Generics)
		v.VisitFnDecl(v, f.Sig.Decl)
		if f.Contract != nil {
			v.VisitContract(v, f.Contract)
		}
		if f.Body != nil {
			v.VisitBlock(v, f.Body)
		}
		mutDefineOpaque(v, f.DefineOpaque)
		mutEiiImpl(v, f.EiiImpl)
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

// MutWalkParam walks a parameter.
func MutWalkParam(v MutVisitor, p *Param) {
	mutAttrs(v, p.Attrs)
	v.VisitTy(v, p.Ty)
	v.VisitPat(v, p.Pat)
	v.VisitId(v, &p.ID)
}

// MutWalkGenerics walks generic parameters and the where clause.
func MutWalkGenerics(v MutVisitor, g *Generics) {
	g.Params = mutGenericParams(v, g.Params)
	mutWhereClause(v, &g.WhereClause)
}

// MutWalkGenericParam walks a generic parameter.
func MutWalkGenericParam(v MutVisitor, p *GenericParam) {
	v.VisitId(v, &p.ID)
	v.VisitIdent(v, &p.Ident)
	mutAttrs(v, p.Attrs)
	mutBounds(v, p.Bounds, BoundKindBound)
	switch k := p.Kind.(type) {
	case *GenericParamType:
		mutOptTy(v, k.Default)
	case *GenericParamConst:
		v.VisitTy(v, k.Ty)
		if k.Default != nil {
			v.VisitAnonConst(v, k.Default)
		}
	}
}

// MutWalkWherePredicate walks a where predicate.
func MutWalkWherePredicate(v MutVisitor, p *WherePredicate) {
	mutAttrs(v, p.Attrs)
	switch k := p.Kind.(type) {
	case *WhereBoundPredicate:
		k.BoundGenericParams = mutGenericParams(v, k.BoundGenericParams)
		v.VisitTy(v, k.BoundedTy)
		mutBounds(v, k.Bounds, BoundKindBound)
	case *WhereRegionPredicate:
		v.VisitLifetime(v, &k.Lifetime, LifetimeCtxtBound)
		mutBounds(v, k.Bounds, BoundKindBound)
	}
	v.VisitId(v, &p.ID)
}

// MutWalkParamBound walks a generic bound.
func MutWalkParamBound(v MutVisitor, b GenericBound) {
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

// MutWalkPolyTraitRef walks a possibly higher-ranked trait reference.
func MutWalkPolyTraitRef(v MutVisitor, p *PolyTraitRef) {
	p.BoundGenericParams = mutGenericParams(v, p.BoundGenericParams)
	v.VisitTraitRef(v, &p.TraitRef)
}

// MutWalkGenericArgs walks generic arguments.
func MutWalkGenericArgs(v MutVisitor, a GenericArgs) {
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
		k.Inputs = flatMapInPlace(k.Inputs, func(p *Param, out []*Param) []*Param { return v.FlatMapParam(v, p, out) })
		v.VisitFnRetTy(v, &k.Output)
	}
}

// MutWalkGenericArg walks a generic argument.
func MutWalkGenericArg(v MutVisitor, a GenericArg) {
	switch k := a.(type) {
	case *Lifetime:
		v.VisitLifetime(v, k, LifetimeCtxtGenericArg)
	case *Ty:
		v.VisitTy(v, k)
	case *AnonConst:
		v.VisitAnonConst(v, k)
	}
}

// MutWalkAssocItemConstraint walks `Item = T` / `Item: Bounds`.
func MutWalkAssocItemConstraint(v MutVisitor, c *AssocItemConstraint) {
	v.VisitId(v, &c.ID)
	v.VisitIdent(v, &c.Ident)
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
		mutBounds(v, k.Bounds, BoundKindBound)
	}
}

// MutWalkAnonConst walks an anonymous constant.
func MutWalkAnonConst(v MutVisitor, c *AnonConst) {
	v.VisitId(v, &c.ID)
	v.VisitExpr(v, c.Value)
}

// MutWalkTy walks a type.
func MutWalkTy(v MutVisitor, t *Ty) {
	v.VisitId(v, &t.ID)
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
		k.GenericParams = mutGenericParams(v, k.GenericParams)
		v.VisitFnDecl(v, k.Decl)
	case *UnsafeBinderTy:
		k.GenericParams = mutGenericParams(v, k.GenericParams)
		v.VisitTy(v, k.InnerTy)
	case *TyTup:
		for _, e := range k.Elems {
			v.VisitTy(v, e)
		}
	case *TyPath:
		mutQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
	case *TyTraitObject:
		mutBounds(v, k.Bounds, BoundKindTraitObject)
	case *TyImplTrait:
		v.VisitId(v, &k.ID)
		mutBounds(v, k.Bounds, BoundKindImpl)
	case *TyParen:
		v.VisitTy(v, k.Ty)
	case *MacCall:
		v.VisitMacCall(v, k)
	case *TyPat:
		v.VisitTy(v, k.Ty)
		v.VisitTyPat(v, k.Pat)
	case *TyFieldOf:
		v.VisitTy(v, k.Ty)
		mutOptIdent(v, &k.Variant)
		v.VisitIdent(v, &k.Field)
	case *TyView:
		v.VisitTy(v, k.Ty)
	case *TyGcaMacro:
		v.VisitExpr(v, k.Expr)
	case *TyNever, *TyInfer, *TyImplicitSelf, *TyCVarArgs:
	default:
		base.Bugf("MutWalkTy: unknown kind %T", k)
	}
}

// MutWalkTyPat walks a pattern type's pattern.
func MutWalkTyPat(v MutVisitor, t *TyPattern) {
	v.VisitId(v, &t.ID)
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

// MutWalkPat walks a pattern.
func MutWalkPat(v MutVisitor, p *Pat) {
	v.VisitId(v, &p.ID)
	switch k := p.Kind.(type) {
	case *PatIdent:
		v.VisitIdent(v, &k.Ident)
		if k.Sub != nil {
			v.VisitPat(v, k.Sub)
		}
	case *PatStruct:
		mutQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
		k.Fields = flatMapInPlace(k.Fields, func(f *PatField, out []*PatField) []*PatField {
			return v.FlatMapPatField(v, f, out)
		})
	case *PatTupleStruct:
		mutQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
		mutPats(v, k.Pats)
	case *PatOr:
		mutPats(v, k.Pats)
	case *PatPath:
		mutQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
	case *PatTuple:
		mutPats(v, k.Pats)
	case *PatDeref:
		v.VisitPat(v, k.Pat)
	case *PatRef:
		v.VisitPat(v, k.Pat)
	case *PatExpr:
		v.VisitExpr(v, k.Expr)
	case *PatRange:
		mutOptExpr(v, k.Start)
		mutOptExpr(v, k.End)
	case *PatSlice:
		mutPats(v, k.Pats)
	case *PatGuard:
		v.VisitPat(v, k.Pat)
		v.VisitExpr(v, k.Guard.Cond)
	case *PatParen:
		v.VisitPat(v, k.Pat)
	case *MacCall:
		v.VisitMacCall(v, k)
	case *PatMissing, *PatWild, *PatRest, *PatNever:
	default:
		base.Bugf("MutWalkPat: unknown kind %T", k)
	}
}

func mutPats(v MutVisitor, ps []*Pat) {
	for _, p := range ps {
		v.VisitPat(v, p)
	}
}

// MutWalkPatField walks a struct pattern field.
func MutWalkPatField(v MutVisitor, f *PatField) {
	v.VisitIdent(v, &f.Ident)
	v.VisitPat(v, f.Pat)
	mutAttrs(v, f.Attrs)
	v.VisitId(v, &f.ID)
}

// MutWalkFlatMapStmt walks a statement and returns it, or the statements
// it became: an item statement whose item is flat-mapped away disappears,
// and an expression statement whose expression is filtered out
// disappears. A visitor that turns one statement into several must
// override FlatMapStmt (statement NodeIds may not be duplicated).
func MutWalkFlatMapStmt(v MutVisitor, s *Stmt, out []*Stmt) []*Stmt {
	v.VisitId(v, &s.ID)
	switch k := s.Kind.(type) {
	case *Local:
		v.VisitLocal(v, k)
	case *StmtItem:
		items := v.FlatMapItem(v, k.Item, nil)
		switch len(items) {
		case 0:
			return out
		case 1:
			k.Item = items[0]
		default:
			base.Bugf("cloning statement NodeIds is prohibited by default; the visitor should implement custom statement visiting")
		}
	case *StmtExpr:
		e := v.FilterMapExpr(v, k.Expr)
		if e == nil {
			return out
		}
		k.Expr = e
	case *StmtSemi:
		e := v.FilterMapExpr(v, k.Expr)
		if e == nil {
			return out
		}
		k.Expr = e
	case *MacCallStmt:
		mutAttrs(v, k.Attrs)
		v.VisitMacCall(v, k.Mac)
	case *StmtEmpty:
	default:
		base.Bugf("MutWalkFlatMapStmt: unknown kind %T", k)
	}
	return append(out, s)
}

// MutWalkLocal walks a `let` statement.
func MutWalkLocal(v MutVisitor, l *Local) {
	v.VisitId(v, &l.ID)
	v.VisitPat(v, l.Pat)
	mutOptTy(v, l.Ty)
	mutOptExpr(v, l.Init)
	if l.Else != nil {
		v.VisitBlock(v, l.Else)
	}
	mutAttrs(v, l.Attrs)
}

// MutWalkBlock walks a block's statements.
func MutWalkBlock(v MutVisitor, b *Block) {
	b.Stmts = mutStmts(v, b.Stmts)
	v.VisitId(v, &b.ID)
}

// MutWalkArm walks a match arm.
func MutWalkArm(v MutVisitor, a *Arm) {
	mutAttrs(v, a.Attrs)
	v.VisitPat(v, a.Pat)
	if a.Guard != nil {
		v.VisitExpr(v, a.Guard.Cond)
	}
	mutOptExpr(v, a.Body)
	v.VisitId(v, &a.ID)
}

// MutWalkExprField walks a struct expression field.
func MutWalkExprField(v MutVisitor, f *ExprField) {
	mutAttrs(v, f.Attrs)
	v.VisitId(v, &f.ID)
	v.VisitIdent(v, &f.Ident)
	v.VisitExpr(v, f.Expr)
}

// MutWalkExpr walks an expression in execution order.
func MutWalkExpr(v MutVisitor, e *Expr) {
	v.VisitId(v, &e.ID)
	mutAttrs(v, e.Attrs)
	switch k := e.Kind.(type) {
	case *ExprArray:
		k.Elems = filterMapExprs(v, k.Elems)
	case *ExprConstBlock:
		v.VisitAnonConst(v, k.AnonConst)
	case *ExprRepeat:
		v.VisitExpr(v, k.Elem)
		v.VisitAnonConst(v, k.Count)
	case *StructExpr:
		mutQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
		k.Fields = flatMapInPlace(k.Fields, func(f *ExprField, out []*ExprField) []*ExprField {
			return v.FlatMapExprField(v, f, out)
		})
		if k.Rest.Kind == StructRestBase {
			v.VisitExpr(v, k.Rest.Base)
		}
	case *ExprTup:
		k.Elems = filterMapExprs(v, k.Elems)
	case *ExprCall:
		v.VisitExpr(v, k.Func)
		k.Args = filterMapExprs(v, k.Args)
	case *MethodCall:
		v.VisitMethodReceiverExpr(v, k.Receiver)
		v.VisitPathSegment(v, &k.Seg)
		k.Args = filterMapExprs(v, k.Args)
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
		mutOptExpr(v, k.Else)
	case *ExprWhile:
		v.VisitExpr(v, k.Cond)
		v.VisitBlock(v, k.Body)
		mutOptLabel(v, k.Label)
	case *ForLoop:
		v.VisitPat(v, k.Pat)
		v.VisitExpr(v, k.Iter)
		v.VisitBlock(v, k.Body)
		mutOptLabel(v, k.Label)
	case *ExprLoop:
		v.VisitBlock(v, k.Body)
		mutOptLabel(v, k.Label)
	case *ExprMatch:
		v.VisitExpr(v, k.Scrutinee)
		k.Arms = flatMapInPlace(k.Arms, func(a *Arm, out []*Arm) []*Arm { return v.FlatMapArm(v, a, out) })
	case *Closure:
		v.VisitFn(v, FnKind{Kind: FnKindClosure, Closure: k}, e.Attrs, e.Span, e.ID)
	case *ExprBlock:
		v.VisitBlock(v, k.Block)
		mutOptLabel(v, k.Label)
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
		v.VisitIdent(v, &k.Ident)
	case *ExprIndex:
		v.VisitExpr(v, k.Expr)
		v.VisitExpr(v, k.Index)
	case *ExprRange:
		mutOptExpr(v, k.Start)
		mutOptExpr(v, k.End)
	case *ExprPath:
		mutQSelf(v, k.QSelf)
		v.VisitPath(v, &k.Path)
	case *ExprBreak:
		mutOptLabel(v, k.Label)
		mutOptExpr(v, k.Expr)
	case *ExprContinue:
		mutOptLabel(v, k.Label)
	case *ExprRet:
		mutOptExpr(v, k.Expr)
	case *ExprYeet:
		mutOptExpr(v, k.Expr)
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
		for i := range k.Fields {
			v.VisitIdent(v, &k.Fields[i])
		}
	case *ExprYield:
		mutOptExpr(v, k.Expr)
	case *ExprTry:
		v.VisitExpr(v, k.Expr)
	case *ExprTryBlock:
		v.VisitBlock(v, k.Block)
		mutOptTy(v, k.Ty)
	case *ExprUnsafeBinderCast:
		v.VisitExpr(v, k.Expr)
		mutOptTy(v, k.Ty)
	case *ExprGcaMacro:
		v.VisitExpr(v, k.Expr)
	case *ExprLit, *ExprIncludedBytes, *ExprUnderscore:
	default:
		base.Bugf("MutWalkExpr: unknown kind %T", k)
	}
}

// MutWalkVariant walks an enum variant.
func MutWalkVariant(v MutVisitor, vr *Variant) {
	mutAttrs(v, vr.Attrs)
	v.VisitId(v, &vr.ID)
	v.VisitVis(v, &vr.Vis)
	v.VisitIdent(v, &vr.Ident)
	v.VisitVariantData(v, &vr.Data)
	if vr.DisrExpr != nil {
		v.VisitAnonConst(v, vr.DisrExpr)
	}
}

// MutWalkFieldDef walks a field definition.
func MutWalkFieldDef(v MutVisitor, f *FieldDef) {
	mutAttrs(v, f.Attrs)
	v.VisitId(v, &f.ID)
	v.VisitVis(v, &f.Vis)
	if x := f.Extras; x != nil {
		mutRestriction(v, &x.MutRestriction.Kind)
		if x.Default != nil {
			v.VisitAnonConst(v, x.Default)
		}
	}
	mutOptIdent(v, &f.Ident)
	v.VisitTy(v, f.Ty)
}

// MutWalkInlineAsm walks asm operands.
func MutWalkInlineAsm(v MutVisitor, a *InlineAsm) {
	for i := range a.Operands {
		op := &a.Operands[i]
		switch op.Kind {
		case AsmOperandIn, AsmOperandInOut:
			v.VisitExpr(v, op.Expr)
		case AsmOperandOut:
			mutOptExpr(v, op.Expr)
		case AsmOperandSplitInOut:
			v.VisitExpr(v, op.Expr)
			mutOptExpr(v, op.OutExpr)
		case AsmOperandConst:
			v.VisitAnonConst(v, op.AnonConst)
		case AsmOperandSym:
			v.VisitInlineAsmSym(v, op.Sym)
		case AsmOperandLabel:
			v.VisitBlock(v, op.Block)
		}
	}
}
