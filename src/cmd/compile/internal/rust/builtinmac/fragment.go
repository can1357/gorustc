package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// AstFragmentKind is the position a macro invocation stands in, which
// decides what its output is parsed as (rustc's AstFragmentKind).
type AstFragmentKind uint8

const (
	FragOptExpr AstFragmentKind = iota
	FragMethodReceiverExpr
	FragExpr
	FragPat
	FragTy
	FragStmts
	FragItems
	FragTraitItems
	FragImplItems
	FragTraitImplItems
	FragForeignItems
	FragArms
	FragExprFields
	FragPatFields
	FragGenericParams
	FragParams
	FragFieldDefs
	FragVariants
	FragWherePredicates
	FragCrate
)

var fragKindNames = [...]string{
	FragOptExpr: "expression", FragMethodReceiverExpr: "expression", FragExpr: "expression",
	FragPat: "pattern", FragTy: "type", FragStmts: "statement", FragItems: "item",
	FragTraitItems: "trait item", FragImplItems: "impl item", FragTraitImplItems: "impl item",
	FragForeignItems: "foreign item", FragArms: "match arm", FragExprFields: "field expression",
	FragPatFields: "field pattern", FragGenericParams: "generic parameter", FragParams: "function parameter",
	FragFieldDefs: "field", FragVariants: "variant", FragWherePredicates: "where predicate", FragCrate: "crate",
}

// Name describes the kind as rustc's AstFragmentKind::name does.
func (k AstFragmentKind) Name() string { return fragKindNames[k] }

// AstFragment is a piece of AST produced by a macro (rustc's AstFragment).
// Only the field selected by Kind is meaningful: Expr for the expression
// kinds (nil for an absent FragOptExpr), Pat, Ty, Stmts, Items, AssocItems
// for trait/impl items, ForeignItems, Arms, ExprFields, PatFields,
// GenericParams, Params, FieldDefs, Variants, WherePredicates, Crate.
type AstFragment struct {
	Kind            AstFragmentKind
	Expr            *syntax.Expr
	Pat             *syntax.Pat
	Ty              *syntax.Ty
	Stmts           []*syntax.Stmt
	Items           []*syntax.Item
	AssocItems      []*syntax.AssocItem
	ForeignItems    []*syntax.ForeignItem
	Arms            []*syntax.Arm
	ExprFields      []*syntax.ExprField
	PatFields       []*syntax.PatField
	GenericParams   []*syntax.GenericParam
	Params          []*syntax.Param
	FieldDefs       []*syntax.FieldDef
	Variants        []*syntax.Variant
	WherePredicates []*syntax.WherePredicate
	Crate           *syntax.Crate
}

// ExprFragment returns an expression fragment.
func ExprFragment(e *syntax.Expr) AstFragment { return AstFragment{Kind: FragExpr, Expr: e} }

// ItemsFragment returns an items fragment.
func ItemsFragment(items []*syntax.Item) AstFragment {
	return AstFragment{Kind: FragItems, Items: items}
}

// AnnotatableKind is the tag of an Annotatable.
type AnnotatableKind uint8

const (
	AnnItem AnnotatableKind = iota
	AnnAssocItem
	AnnForeignItem
	AnnStmt
	AnnExpr
	AnnArm
	AnnExprField
	AnnPatField
	AnnGenericParam
	AnnParam
	AnnFieldDef
	AnnVariant
	AnnWherePredicate
	AnnCrate
)

// Annotatable is an AST node an attribute macro or derive is applied to
// (rustc's Annotatable). Only the field selected by Kind is set, plus
// AssocCtxt for AnnAssocItem.
type Annotatable struct {
	Kind           AnnotatableKind
	Item           *syntax.Item
	AssocItem      *syntax.AssocItem
	AssocCtxt      syntax.AssocCtxt
	ForeignItem    *syntax.ForeignItem
	Stmt           *syntax.Stmt
	Expr           *syntax.Expr
	Arm            *syntax.Arm
	ExprField      *syntax.ExprField
	PatField       *syntax.PatField
	GenericParam   *syntax.GenericParam
	Param          *syntax.Param
	FieldDef       *syntax.FieldDef
	Variant        *syntax.Variant
	WherePredicate *syntax.WherePredicate
	Crate          *syntax.Crate
}

// ItemAnnotatable wraps an item.
func ItemAnnotatable(it *syntax.Item) Annotatable { return Annotatable{Kind: AnnItem, Item: it} }

// StmtAnnotatable wraps a statement.
func StmtAnnotatable(s *syntax.Stmt) Annotatable { return Annotatable{Kind: AnnStmt, Stmt: s} }

// Span returns the span of the annotated node.
func (a *Annotatable) Span() base.Span {
	switch a.Kind {
	case AnnItem:
		return a.Item.Span
	case AnnAssocItem:
		return a.AssocItem.Span
	case AnnForeignItem:
		return a.ForeignItem.Span
	case AnnStmt:
		return a.Stmt.Span
	case AnnExpr:
		return a.Expr.Span
	case AnnArm:
		return a.Arm.Span
	case AnnExprField:
		return a.ExprField.Span
	case AnnPatField:
		return a.PatField.Pat.Span
	case AnnGenericParam:
		return a.GenericParam.Ident.Span
	case AnnParam:
		return a.Param.Span
	case AnnFieldDef:
		return a.FieldDef.Span
	case AnnVariant:
		return a.Variant.Span
	case AnnWherePredicate:
		return a.WherePredicate.Span
	}
	return a.Crate.Spans.InnerSpan
}

// Attrs returns the attributes of the annotated node.
func (a *Annotatable) Attrs() []*syntax.Attribute {
	switch a.Kind {
	case AnnItem:
		return a.Item.Attrs
	case AnnAssocItem:
		return a.AssocItem.Attrs
	case AnnForeignItem:
		return a.ForeignItem.Attrs
	case AnnStmt:
		return a.Stmt.Attrs()
	case AnnExpr:
		return a.Expr.Attrs
	case AnnArm:
		return a.Arm.Attrs
	case AnnExprField:
		return a.ExprField.Attrs
	case AnnPatField:
		return a.PatField.Attrs
	case AnnGenericParam:
		return a.GenericParam.Attrs
	case AnnParam:
		return a.Param.Attrs
	case AnnFieldDef:
		return a.FieldDef.Attrs
	case AnnVariant:
		return a.Variant.Attrs
	case AnnWherePredicate:
		return a.WherePredicate.Attrs
	}
	return a.Crate.Attrs
}

// Clone returns a deep copy of a (rustc's `Annotatable::clone`).
func (a *Annotatable) Clone() Annotatable {
	c := Annotatable{Kind: a.Kind, AssocCtxt: a.AssocCtxt}
	switch a.Kind {
	case AnnItem:
		c.Item = CloneItem(a.Item)
	case AnnAssocItem:
		c.AssocItem = CloneAssocItem(a.AssocItem)
	case AnnForeignItem:
		c.ForeignItem = CloneForeignItem(a.ForeignItem)
	case AnnStmt:
		c.Stmt = CloneStmt(a.Stmt)
	case AnnExpr:
		c.Expr = CloneExpr(a.Expr)
	case AnnArm:
		c.Arm = CloneArm(a.Arm)
	case AnnExprField:
		c.ExprField = CloneExprField(a.ExprField)
	case AnnPatField:
		c.PatField = ClonePatField(a.PatField)
	case AnnGenericParam:
		c.GenericParam = CloneGenericParam(a.GenericParam)
	case AnnParam:
		c.Param = CloneParam(a.Param)
	case AnnFieldDef:
		c.FieldDef = CloneFieldDef(a.FieldDef)
	case AnnVariant:
		c.Variant = CloneVariant(a.Variant)
	case AnnWherePredicate:
		c.WherePredicate = CloneWherePredicate(a.WherePredicate)
	case AnnCrate:
		c.Crate = CloneCrate(a.Crate)
	}
	return c
}
