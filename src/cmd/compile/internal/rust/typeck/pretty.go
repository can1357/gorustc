package typeck

import (
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// TypedExprAnn returns the expression annotation of `-Zunpretty=hir,typed`
// (rustc_driver_impl HirTypedAnn) for hir.PrettyOptions.ExprAnn: every
// expression prints as `(expr as Ty)` with the type the typeck results of
// the innermost enclosing body record for it.
func TypedExprAnn(tcx *middle.Ctxt) func(p *syntax.Printer, body hir.BodyId, e *hir.Expr, post bool) {
	return func(p *syntax.Printer, body hir.BodyId, e *hir.Expr, post bool) {
		if !post {
			p.Popen()
			return
		}
		owner := e.HirId.Owner
		known := true
		if body != (hir.BodyId{}) {
			owner = tcx.HirBodyOwnerDefId(body)
		} else {
			known = tcx.HirMaybeBodyOwnedBy(owner) != nil
		}
		if known {
			p.Space()
			p.Word("as")
			p.Space()
			p.Word(tcx.TyString(tcx.Typeck(owner).ExprTy(e)))
		}
		p.Pclose()
	}
}
