package syntax

// DropTokens clears the token streams that AST nodes keep only as input
// for attribute and derive macros, cfg_eval and proc macros: the Tokens
// fields of Item, AssocItem, ForeignItem, Variant, FieldDef, GenericParam,
// WherePredicate, Param, PatField, Stmt, Arm, ExprField and Expr, and the
// whole-attribute Tokens of normal attributes. These streams are slices of
// the lexed source file (or of macro output), so while any of them is
// reachable the file's entire token tree stays alive.
//
// Call it once the crate is fully expanded: nothing after expansion reads
// these fields. What stays: macro call arguments, macro definition bodies
// and attribute arguments (AttrArgs), which the pretty printers, lowering
// and the metadata codec use. Attribute.AttrTokens of a normal attribute
// returns an empty stream afterwards.
func DropTokens(c *Crate) {
	WalkCrate(tokenDropper{}, c)
}

type tokenDropper struct{ DefaultVisitor }

func (tokenDropper) VisitItem(v Visitor, it *Item) {
	it.Tokens = TokenStream{}
	WalkItem(v, it)
}

func (tokenDropper) VisitAssocItem(v Visitor, it *AssocItem, ctxt AssocCtxt) {
	it.Tokens = TokenStream{}
	WalkAssocItem(v, it, ctxt)
}

func (tokenDropper) VisitForeignItem(v Visitor, it *ForeignItem) {
	it.Tokens = TokenStream{}
	WalkForeignItem(v, it)
}

func (tokenDropper) VisitVariant(v Visitor, vr *Variant) {
	vr.Tokens = TokenStream{}
	WalkVariant(v, vr)
}

func (tokenDropper) VisitFieldDef(v Visitor, f *FieldDef) {
	f.Tokens = TokenStream{}
	WalkFieldDef(v, f)
}

func (tokenDropper) VisitGenericParam(v Visitor, p *GenericParam) {
	p.Tokens = TokenStream{}
	WalkGenericParam(v, p)
}

func (tokenDropper) VisitWherePredicate(v Visitor, p *WherePredicate) {
	p.Tokens = TokenStream{}
	WalkWherePredicate(v, p)
}

func (tokenDropper) VisitParam(v Visitor, p *Param) {
	p.Tokens = TokenStream{}
	WalkParam(v, p)
}

func (tokenDropper) VisitPatField(v Visitor, f *PatField) {
	f.Tokens = TokenStream{}
	WalkPatField(v, f)
}

func (tokenDropper) VisitStmt(v Visitor, s *Stmt) {
	s.Tokens = TokenStream{}
	WalkStmt(v, s)
}

func (tokenDropper) VisitArm(v Visitor, a *Arm) {
	a.Tokens = TokenStream{}
	WalkArm(v, a)
}

func (tokenDropper) VisitExprField(v Visitor, f *ExprField) {
	f.Tokens = TokenStream{}
	WalkExprField(v, f)
}

func (tokenDropper) VisitExpr(v Visitor, e *Expr) {
	e.Tokens = TokenStream{}
	WalkExpr(v, e)
}

func (tokenDropper) VisitAttribute(v Visitor, a *Attribute) {
	if a.Kind == AttrNormal {
		a.Normal.Tokens = TokenStream{}
	}
	WalkAttribute(v, a)
}
