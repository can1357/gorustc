package expand

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/syntax"
)

// This file ports placeholders.rs and the AstFragment helpers of expand.rs
// (the `ast_fragments!` macro): placeholder construction, visiting a
// fragment, and replacing placeholders by expanded fragments.

// macPlaceholder is the empty macro call of a placeholder.
func macPlaceholder() *syntax.MacCall {
	return &syntax.MacCall{Args: &syntax.DelimArgs{Delim: syntax.Paren}}
}

// placeholder returns the placeholder fragment standing for invocation id
// in position kind (rustc's `placeholder`). vis, if non-nil, is the
// visibility of a placeholder field.
func placeholder(kind AstFragmentKind, id syntax.NodeId, vis *syntax.Visibility) AstFragment {
	var v syntax.Visibility
	if vis != nil {
		v = *vis
	}
	expr := func() *syntax.Expr { return &syntax.Expr{ID: id, Kind: macPlaceholder()} }
	ty := func() *syntax.Ty { return &syntax.Ty{ID: id, Kind: macPlaceholder()} }
	pat := func() *syntax.Pat { return &syntax.Pat{ID: id, Kind: macPlaceholder()} }
	f := AstFragment{Kind: kind}
	switch kind {
	case builtinmac.FragCrate:
		f.Crate = &syntax.Crate{ID: id, IsPlaceholder: true}
	case builtinmac.FragExpr, builtinmac.FragOptExpr, builtinmac.FragMethodReceiverExpr:
		f.Expr = expr()
	case builtinmac.FragItems:
		f.Items = []*syntax.Item{{ID: id, Vis: v, Kind: macPlaceholder()}}
	case builtinmac.FragTraitItems, builtinmac.FragImplItems, builtinmac.FragTraitImplItems:
		f.AssocItems = []*syntax.AssocItem{{ID: id, Vis: v, Kind: macPlaceholder()}}
	case builtinmac.FragForeignItems:
		f.ForeignItems = []*syntax.ForeignItem{{ID: id, Vis: v, Kind: macPlaceholder()}}
	case builtinmac.FragPat:
		f.Pat = pat()
	case builtinmac.FragTy:
		f.Ty = ty()
	case builtinmac.FragStmts:
		f.Stmts = []*syntax.Stmt{{ID: id, Kind: &syntax.MacCallStmt{Mac: macPlaceholder(), Style: syntax.MacStmtBraces}}}
	case builtinmac.FragArms:
		f.Arms = []*syntax.Arm{{ID: id, Body: expr(), Pat: pat(), IsPlaceholder: true}}
	case builtinmac.FragExprFields:
		f.ExprFields = []*syntax.ExprField{{ID: id, Expr: expr(), IsPlaceholder: true}}
	case builtinmac.FragPatFields:
		f.PatFields = []*syntax.PatField{{ID: id, Pat: pat(), IsPlaceholder: true}}
	case builtinmac.FragGenericParams:
		f.GenericParams = []*syntax.GenericParam{{ID: id, Kind: &syntax.GenericParamLifetime{}, IsPlaceholder: true}}
	case builtinmac.FragParams:
		f.Params = []*syntax.Param{{ID: id, Pat: pat(), Ty: ty(), IsPlaceholder: true}}
	case builtinmac.FragFieldDefs:
		f.FieldDefs = []*syntax.FieldDef{{ID: id, Ty: ty(), Vis: v, IsPlaceholder: true}}
	case builtinmac.FragVariants:
		f.Variants = []*syntax.Variant{{ID: id, Vis: v, Data: syntax.VariantData{Kind: syntax.VariantStruct}, IsPlaceholder: true}}
	case builtinmac.FragWherePredicates:
		f.WherePredicates = []*syntax.WherePredicate{{ID: id, IsPlaceholder: true,
			Kind: &syntax.WhereBoundPredicate{BoundedTy: ty()}}}
	default:
		base.Bugf("placeholder: fragment kind %d", kind)
	}
	return f
}

// addPlaceholders appends placeholders for ids to a list fragment (rustc's
// `AstFragment::add_placeholders`).
func addPlaceholders(f *AstFragment, ids []syntax.NodeId) {
	for _, id := range ids {
		p := placeholder(f.Kind, id, nil)
		switch f.Kind {
		case builtinmac.FragStmts:
			f.Stmts = append(f.Stmts, p.Stmts...)
		case builtinmac.FragItems:
			f.Items = append(f.Items, p.Items...)
		case builtinmac.FragTraitItems, builtinmac.FragImplItems, builtinmac.FragTraitImplItems:
			f.AssocItems = append(f.AssocItems, p.AssocItems...)
		case builtinmac.FragForeignItems:
			f.ForeignItems = append(f.ForeignItems, p.ForeignItems...)
		case builtinmac.FragArms:
			f.Arms = append(f.Arms, p.Arms...)
		case builtinmac.FragExprFields:
			f.ExprFields = append(f.ExprFields, p.ExprFields...)
		case builtinmac.FragPatFields:
			f.PatFields = append(f.PatFields, p.PatFields...)
		case builtinmac.FragGenericParams:
			f.GenericParams = append(f.GenericParams, p.GenericParams...)
		case builtinmac.FragParams:
			f.Params = append(f.Params, p.Params...)
		case builtinmac.FragFieldDefs:
			f.FieldDefs = append(f.FieldDefs, p.FieldDefs...)
		case builtinmac.FragVariants:
			f.Variants = append(f.Variants, p.Variants...)
		case builtinmac.FragWherePredicates:
			f.WherePredicates = append(f.WherePredicates, p.WherePredicates...)
		default:
			base.Bugf("unexpected AST fragment kind %d for placeholders", f.Kind)
		}
	}
}

// flatMap replaces each element of xs by the elements f appends for it.
func flatMap[T any](xs []T, f func(T, []T) []T) []T {
	var out []T
	changed := false
	var scratch []T
	for i, x := range xs {
		scratch = f(x, scratch[:0])
		if !changed && len(scratch) == 1 && any(scratch[0]) == any(x) {
			continue
		}
		if !changed {
			changed = true
			out = make([]T, 0, len(xs)+len(scratch))
			out = append(out, xs[:i]...)
		}
		out = append(out, scratch...)
	}
	if !changed {
		return xs
	}
	return out
}

// assocCtxtOf returns the associated item context of an assoc-item
// fragment kind.
func assocCtxtOf(k AstFragmentKind) syntax.AssocCtxt {
	switch k {
	case builtinmac.FragTraitItems:
		return syntax.AssocTrait
	case builtinmac.FragImplItems:
		return syntax.AssocInherentImpl
	}
	return syntax.AssocTraitImpl
}

// fragKindOfAssocCtxt is the inverse of assocCtxtOf.
func fragKindOfAssocCtxt(c syntax.AssocCtxt) AstFragmentKind {
	switch c {
	case syntax.AssocTrait:
		return builtinmac.FragTraitItems
	case syntax.AssocInherentImpl:
		return builtinmac.FragImplItems
	}
	return builtinmac.FragTraitImplItems
}

// mutVisitFragment is rustc's `AstFragment::mut_visit_with`.
func mutVisitFragment(f *AstFragment, v syntax.MutVisitor) {
	switch f.Kind {
	case builtinmac.FragOptExpr:
		if f.Expr != nil {
			f.Expr = v.FilterMapExpr(v, f.Expr)
		}
	case builtinmac.FragMethodReceiverExpr:
		v.VisitMethodReceiverExpr(v, f.Expr)
	case builtinmac.FragExpr:
		v.VisitExpr(v, f.Expr)
	case builtinmac.FragPat:
		v.VisitPat(v, f.Pat)
	case builtinmac.FragTy:
		v.VisitTy(v, f.Ty)
	case builtinmac.FragCrate:
		v.VisitCrate(v, f.Crate)
	case builtinmac.FragStmts:
		f.Stmts = flatMap(f.Stmts, func(s *syntax.Stmt, out []*syntax.Stmt) []*syntax.Stmt { return v.FlatMapStmt(v, s, out) })
	case builtinmac.FragItems:
		f.Items = flatMap(f.Items, func(it *syntax.Item, out []*syntax.Item) []*syntax.Item { return v.FlatMapItem(v, it, out) })
	case builtinmac.FragTraitItems, builtinmac.FragImplItems, builtinmac.FragTraitImplItems:
		ctxt := assocCtxtOf(f.Kind)
		f.AssocItems = flatMap(f.AssocItems, func(it *syntax.AssocItem, out []*syntax.AssocItem) []*syntax.AssocItem {
			return v.FlatMapAssocItem(v, it, ctxt, out)
		})
	case builtinmac.FragForeignItems:
		f.ForeignItems = flatMap(f.ForeignItems, func(it *syntax.ForeignItem, out []*syntax.ForeignItem) []*syntax.ForeignItem {
			return v.FlatMapForeignItem(v, it, out)
		})
	case builtinmac.FragArms:
		f.Arms = flatMap(f.Arms, func(a *syntax.Arm, out []*syntax.Arm) []*syntax.Arm { return v.FlatMapArm(v, a, out) })
	case builtinmac.FragExprFields:
		f.ExprFields = flatMap(f.ExprFields, func(x *syntax.ExprField, out []*syntax.ExprField) []*syntax.ExprField {
			return v.FlatMapExprField(v, x, out)
		})
	case builtinmac.FragPatFields:
		f.PatFields = flatMap(f.PatFields, func(x *syntax.PatField, out []*syntax.PatField) []*syntax.PatField {
			return v.FlatMapPatField(v, x, out)
		})
	case builtinmac.FragGenericParams:
		f.GenericParams = flatMap(f.GenericParams, func(x *syntax.GenericParam, out []*syntax.GenericParam) []*syntax.GenericParam {
			return v.FlatMapGenericParam(v, x, out)
		})
	case builtinmac.FragParams:
		f.Params = flatMap(f.Params, func(x *syntax.Param, out []*syntax.Param) []*syntax.Param { return v.FlatMapParam(v, x, out) })
	case builtinmac.FragFieldDefs:
		f.FieldDefs = flatMap(f.FieldDefs, func(x *syntax.FieldDef, out []*syntax.FieldDef) []*syntax.FieldDef {
			return v.FlatMapFieldDef(v, x, out)
		})
	case builtinmac.FragVariants:
		f.Variants = flatMap(f.Variants, func(x *syntax.Variant, out []*syntax.Variant) []*syntax.Variant {
			return v.FlatMapVariant(v, x, out)
		})
	case builtinmac.FragWherePredicates:
		f.WherePredicates = flatMap(f.WherePredicates, func(x *syntax.WherePredicate, out []*syntax.WherePredicate) []*syntax.WherePredicate {
			return v.FlatMapWherePredicate(v, x, out)
		})
	}
}

// expectFromAnnotatables builds a fragment of kind k from attribute macro
// or derive output (rustc's `expect_from_annotatables`).
func expectFromAnnotatables(k AstFragmentKind, items []Annotatable) AstFragment {
	f := AstFragment{Kind: k}
	want := func(a *Annotatable, kind builtinmac.AnnotatableKind) {
		if a.Kind != kind {
			base.Bugf("expected annotatable kind %d for fragment kind %s, got %d", kind, k.Name(), a.Kind)
		}
	}
	for i := range items {
		a := &items[i]
		switch k {
		case builtinmac.FragArms:
			want(a, builtinmac.AnnArm)
			f.Arms = append(f.Arms, a.Arm)
		case builtinmac.FragExprFields:
			want(a, builtinmac.AnnExprField)
			f.ExprFields = append(f.ExprFields, a.ExprField)
		case builtinmac.FragPatFields:
			want(a, builtinmac.AnnPatField)
			f.PatFields = append(f.PatFields, a.PatField)
		case builtinmac.FragGenericParams:
			want(a, builtinmac.AnnGenericParam)
			f.GenericParams = append(f.GenericParams, a.GenericParam)
		case builtinmac.FragParams:
			want(a, builtinmac.AnnParam)
			f.Params = append(f.Params, a.Param)
		case builtinmac.FragFieldDefs:
			want(a, builtinmac.AnnFieldDef)
			f.FieldDefs = append(f.FieldDefs, a.FieldDef)
		case builtinmac.FragVariants:
			want(a, builtinmac.AnnVariant)
			f.Variants = append(f.Variants, a.Variant)
		case builtinmac.FragWherePredicates:
			want(a, builtinmac.AnnWherePredicate)
			f.WherePredicates = append(f.WherePredicates, a.WherePredicate)
		case builtinmac.FragItems:
			want(a, builtinmac.AnnItem)
			f.Items = append(f.Items, a.Item)
		case builtinmac.FragImplItems, builtinmac.FragTraitImplItems, builtinmac.FragTraitItems:
			want(a, builtinmac.AnnAssocItem)
			f.AssocItems = append(f.AssocItems, a.AssocItem)
		case builtinmac.FragForeignItems:
			want(a, builtinmac.AnnForeignItem)
			f.ForeignItems = append(f.ForeignItems, a.ForeignItem)
		case builtinmac.FragStmts:
			want(a, builtinmac.AnnStmt)
			f.Stmts = append(f.Stmts, a.Stmt)
		case builtinmac.FragExpr, builtinmac.FragMethodReceiverExpr, builtinmac.FragOptExpr:
			want(a, builtinmac.AnnExpr)
			if f.Expr == nil {
				f.Expr = a.Expr
			}
		case builtinmac.FragCrate:
			want(a, builtinmac.AnnCrate)
			if f.Crate == nil {
				f.Crate = a.Crate
			}
		default:
			base.Bugf("patterns and types aren't annotatable")
		}
	}
	if f.Expr == nil && (k == builtinmac.FragExpr || k == builtinmac.FragMethodReceiverExpr) {
		base.Bugf("expected exactly one expression")
	}
	if k == builtinmac.FragCrate && f.Crate == nil {
		base.Bugf("expected exactly one crate")
	}
	return f
}

// placeholderExpander replaces placeholders by their expanded fragments
// (rustc's PlaceholderExpander).
type placeholderExpander struct {
	syntax.DefaultMutVisitor
	expanded map[syntax.NodeId]*AstFragment
}

func (p *placeholderExpander) add(id syntax.NodeId, f *AstFragment) {
	mutVisitFragment(f, p)
	p.expanded[id] = f
}

func (p *placeholderExpander) remove(id syntax.NodeId) *AstFragment {
	f, ok := p.expanded[id]
	if !ok {
		base.Bugf("no expanded fragment for placeholder %d", id)
	}
	delete(p.expanded, id)
	return f
}

func (p *placeholderExpander) FlatMapArm(v syntax.MutVisitor, a *syntax.Arm, out []*syntax.Arm) []*syntax.Arm {
	if a.IsPlaceholder {
		return append(out, p.remove(a.ID).Arms...)
	}
	syntax.MutWalkArm(v, a)
	return append(out, a)
}

func (p *placeholderExpander) FlatMapExprField(v syntax.MutVisitor, f *syntax.ExprField, out []*syntax.ExprField) []*syntax.ExprField {
	if f.IsPlaceholder {
		return append(out, p.remove(f.ID).ExprFields...)
	}
	syntax.MutWalkExprField(v, f)
	return append(out, f)
}

func (p *placeholderExpander) FlatMapPatField(v syntax.MutVisitor, f *syntax.PatField, out []*syntax.PatField) []*syntax.PatField {
	if f.IsPlaceholder {
		return append(out, p.remove(f.ID).PatFields...)
	}
	syntax.MutWalkPatField(v, f)
	return append(out, f)
}

func (p *placeholderExpander) FlatMapGenericParam(v syntax.MutVisitor, g *syntax.GenericParam, out []*syntax.GenericParam) []*syntax.GenericParam {
	if g.IsPlaceholder {
		return append(out, p.remove(g.ID).GenericParams...)
	}
	syntax.MutWalkGenericParam(v, g)
	return append(out, g)
}

func (p *placeholderExpander) FlatMapParam(v syntax.MutVisitor, x *syntax.Param, out []*syntax.Param) []*syntax.Param {
	if x.IsPlaceholder {
		return append(out, p.remove(x.ID).Params...)
	}
	syntax.MutWalkParam(v, x)
	return append(out, x)
}

func (p *placeholderExpander) FlatMapFieldDef(v syntax.MutVisitor, f *syntax.FieldDef, out []*syntax.FieldDef) []*syntax.FieldDef {
	if f.IsPlaceholder {
		return append(out, p.remove(f.ID).FieldDefs...)
	}
	syntax.MutWalkFieldDef(v, f)
	return append(out, f)
}

func (p *placeholderExpander) FlatMapVariant(v syntax.MutVisitor, x *syntax.Variant, out []*syntax.Variant) []*syntax.Variant {
	if x.IsPlaceholder {
		return append(out, p.remove(x.ID).Variants...)
	}
	syntax.MutWalkVariant(v, x)
	return append(out, x)
}

func (p *placeholderExpander) FlatMapWherePredicate(v syntax.MutVisitor, x *syntax.WherePredicate, out []*syntax.WherePredicate) []*syntax.WherePredicate {
	if x.IsPlaceholder {
		return append(out, p.remove(x.ID).WherePredicates...)
	}
	syntax.MutWalkWherePredicate(v, x)
	return append(out, x)
}

func (p *placeholderExpander) FlatMapItem(v syntax.MutVisitor, it *syntax.Item, out []*syntax.Item) []*syntax.Item {
	if _, ok := it.Kind.(*syntax.MacCall); ok {
		return append(out, p.remove(it.ID).Items...)
	}
	syntax.MutWalkItem(v, it)
	return append(out, it)
}

func (p *placeholderExpander) FlatMapAssocItem(v syntax.MutVisitor, it *syntax.AssocItem, ctxt syntax.AssocCtxt, out []*syntax.AssocItem) []*syntax.AssocItem {
	if _, ok := it.Kind.(*syntax.MacCall); ok {
		return append(out, p.remove(it.ID).AssocItems...)
	}
	syntax.MutWalkAssocItem(v, it, ctxt)
	return append(out, it)
}

func (p *placeholderExpander) FlatMapForeignItem(v syntax.MutVisitor, it *syntax.ForeignItem, out []*syntax.ForeignItem) []*syntax.ForeignItem {
	if _, ok := it.Kind.(*syntax.MacCall); ok {
		return append(out, p.remove(it.ID).ForeignItems...)
	}
	syntax.MutWalkForeignItem(v, it)
	return append(out, it)
}

func (p *placeholderExpander) VisitExpr(v syntax.MutVisitor, e *syntax.Expr) {
	if _, ok := e.Kind.(*syntax.MacCall); ok {
		*e = *p.remove(e.ID).Expr
		return
	}
	syntax.MutWalkExpr(v, e)
}

func (p *placeholderExpander) VisitMethodReceiverExpr(v syntax.MutVisitor, e *syntax.Expr) {
	p.VisitExpr(v, e)
}

func (p *placeholderExpander) FilterMapExpr(v syntax.MutVisitor, e *syntax.Expr) *syntax.Expr {
	if _, ok := e.Kind.(*syntax.MacCall); ok {
		return p.remove(e.ID).Expr
	}
	syntax.MutWalkExpr(v, e)
	return e
}

func (p *placeholderExpander) FlatMapStmt(v syntax.MutVisitor, s *syntax.Stmt, out []*syntax.Stmt) []*syntax.Stmt {
	mac, ok := s.Kind.(*syntax.MacCallStmt)
	if !ok {
		return syntax.MutWalkFlatMapStmt(v, s, out)
	}
	stmts := p.remove(s.ID).Stmts
	if mac.Style == syntax.MacStmtSemicolon {
		// The invocation's semicolon applies to the last statement, or
		// becomes an empty statement (rust-lang/rust#61733).
		empty := &syntax.Stmt{Kind: &syntax.StmtEmpty{}}
		if n := len(stmts); n > 0 {
			last := stmts[n-1]
			if last.HasTrailingSemicolon() {
				stmts = append(stmts, empty)
			} else {
				stmts[n-1] = addTrailingSemicolon(last)
			}
		} else {
			stmts = append(stmts, empty)
		}
	}
	return append(out, stmts...)
}

func (p *placeholderExpander) VisitPat(v syntax.MutVisitor, pat *syntax.Pat) {
	if _, ok := pat.Kind.(*syntax.MacCall); ok {
		*pat = *p.remove(pat.ID).Pat
		return
	}
	syntax.MutWalkPat(v, pat)
}

func (p *placeholderExpander) VisitTy(v syntax.MutVisitor, t *syntax.Ty) {
	if _, ok := t.Kind.(*syntax.MacCall); ok {
		*t = *p.remove(t.ID).Ty
		return
	}
	syntax.MutWalkTy(v, t)
}

func (p *placeholderExpander) VisitCrate(v syntax.MutVisitor, c *syntax.Crate) {
	if c.IsPlaceholder {
		*c = *p.remove(c.ID).Crate
		return
	}
	syntax.MutWalkCrate(v, c)
}

// addTrailingSemicolon is rustc's `Stmt::add_trailing_semicolon`.
func addTrailingSemicolon(s *syntax.Stmt) *syntax.Stmt {
	switch k := s.Kind.(type) {
	case *syntax.StmtExpr:
		s.Kind = &syntax.StmtSemi{Expr: k.Expr}
	case *syntax.MacCallStmt:
		k.Style = syntax.MacStmtSemicolon
	}
	return s
}
