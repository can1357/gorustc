package thirbuild

import "cmd/compile/internal/rust/thir"

// arena holds the per-body slabs the THIR's most frequent variant structs
// and id lists are carved from (perf design R4); rare variants are
// allocated individually. It lives in the cx and dies with the THIR.
type arena struct {
	adtExpr        thir.Slab[thir.AdtExpr]
	exprBinary     thir.Slab[thir.ExprBinary]
	exprBlock      thir.Slab[thir.ExprBlock]
	exprBorrow     thir.Slab[thir.ExprBorrow]
	exprCall       thir.Slab[thir.ExprCall]
	exprConstBlock thir.Slab[thir.ExprConstBlock]
	exprConstParam thir.Slab[thir.ExprConstParam]
	exprDeref      thir.Slab[thir.ExprDeref]
	exprField      thir.Slab[thir.ExprField]
	exprIf         thir.Slab[thir.ExprIf]
	exprLiteral    thir.Slab[thir.ExprLiteral]
	exprLogicalOp  thir.Slab[thir.ExprLogicalOp]
	exprMatch      thir.Slab[thir.ExprMatch]
	exprNamedConst thir.Slab[thir.ExprNamedConst]
	exprScope      thir.Slab[thir.ExprScope]
	exprTuple      thir.Slab[thir.ExprTuple]
	exprVarRef     thir.Slab[thir.ExprVarRef]
	pat            thir.Slab[thir.Pat]
	patBinding     thir.Slab[thir.PatBinding]
	patVariant     thir.Slab[thir.PatVariant]
	stmtExpr       thir.Slab[thir.StmtExpr]
	stmtLet        thir.Slab[thir.StmtLet]
	exprIds        thir.ListSlab[thir.ExprId]
	armIds         thir.ListSlab[thir.ArmId]
	stmtIds        thir.ListSlab[thir.StmtId]
	fieldExprs     thir.ListSlab[thir.FieldExpr]
	fieldPats      thir.ListSlab[thir.FieldPat]
	pats           thir.ListSlab[thir.Pat]
}

// inlineBufs are the first chunks of the node slices and the hottest slabs,
// embedded in the cx so that a small body needs no allocation of its own
// for them. They are sized for the small bodies that dominate (accessors,
// trait method forwarding: about 5 HIR expressions); larger bodies get
// exactly sized arrays instead.
type inlineBufs struct {
	exprs    [16]thir.Expr
	stmts    [2]thir.Stmt
	blocks   [2]thir.Block
	params   [2]thir.Param
	scopes   [8]thir.ExprScope
	varRefs  [3]thir.ExprVarRef
	pats     [2]thir.Pat
	bindings [2]thir.PatBinding
	calls    [2]thir.ExprCall
	lits     [1]thir.ExprLiteral
	stmtExpr [2]thir.StmtExpr
	exprIds  [6]thir.ExprId
	stmtIds  [2]thir.StmtId
}

// ids returns xs copied into the arena.
func (c *cx) ids(xs ...thir.ExprId) []thir.ExprId {
	s := c.a.exprIds.Make(len(xs))
	copy(s, xs)
	return s
}
