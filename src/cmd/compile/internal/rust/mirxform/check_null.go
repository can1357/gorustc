package mirxform

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passCheckNull inserts null checks before accesses through raw pointers
// and borrows of places behind them; with UB checks enabled this is part
// of their semantics (rustc check_null.rs CheckNull).
var passCheckNull = &pass{name: "CheckNull", run: checkNull, policy: func(c *passCtx) bool { return c.ubChecks() }}

func checkNull(tcx *middle.Ctxt, body *mir.Body) {
	checkPointers(tcx, body, nil, insertNullCheck, false)
}

// insertNullCheck computes whether the access through pointer is allowed:
// borrows require a non-null pointer, other accesses only for non-zero
// sized pointees (rustc insert_null_check).
func insertNullCheck(tcx *middle.Ctxt, pointer mir.Place, pointeeTy *ty.Ty, ctx mir.PlaceContext, decls *[]mir.LocalDecl, stmts *[]mir.Statement, si mir.SourceInfo) pointerCheck {
	// Cast the pointer to a *const ().
	constRawPtr := ty.NewImmPtr(ty.Types.Unit)
	thinPtr := pushDecl(decls, constRawPtr, si)
	*stmts = append(*stmts, mir.NewAssign(si, thinPtr, &mir.Cast{Kind: mir.SimpleCast(mir.CastPtrToPtr), Operand: mir.CopyOf(pointer), Ty: constRawPtr}))

	// Transmute it to a usize (`ptr.addr()`).
	addr := pushDecl(decls, ty.Types.Usize, si)
	*stmts = append(*stmts, mir.NewAssign(si, addr, &mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: mir.CopyOf(thinPtr), Ty: ty.Types.Usize}))

	var shouldCheck mir.Operand
	var kind mir.AssertKindTag
	switch ctx {
	case mir.CtxSharedBorrow, mir.CtxBorrow:
		// Borrows of null are UB even for zero-sized pointees.
		shouldCheck = mir.ConstantOf(&mir.ConstOperand{Span: si.Span, Const: mir.BoolConst(true)})
		kind = mir.AssertNullReferenceConstructed
	default:
		// Other uses of null are UB only for non-zero-sized pointees.
		sizeDef := tcx.RequireLangItem(middle.LangItemSizeOf, si.Span)
		size := mirutil.UnevaluatedConstant(tcx, sizeDef, ty.NewArgsFromTys(pointeeTy), si.Span)
		p := pushDecl(decls, ty.Types.Bool, si)
		*stmts = append(*stmts, mir.NewAssign(si, p, &mir.BinaryOp{Op: mir.BinNe, Lhs: size, Rhs: usizeConst(0, si)}))
		shouldCheck = mir.CopyOf(p)
		kind = mir.AssertNullPointerDereference
	}

	// Whether the pointer is null.
	isNull := pushDecl(decls, ty.Types.Bool, si)
	*stmts = append(*stmts, mir.NewAssign(si, isNull, &mir.BinaryOp{Op: mir.BinEq, Lhs: mir.CopyOf(addr), Rhs: usizeConst(0, si)}))

	// A null pointer whose use must be checked fails.
	fail := pushDecl(decls, ty.Types.Bool, si)
	*stmts = append(*stmts, mir.NewAssign(si, fail, &mir.BinaryOp{Op: mir.BinBitAnd, Lhs: mir.CopyOf(isNull), Rhs: shouldCheck}))

	isOk := pushDecl(decls, ty.Types.Bool, si)
	*stmts = append(*stmts, mir.NewAssign(si, isOk, &mir.UnaryOp{Op: mir.UnNot, Operand: mir.CopyOf(fail)}))

	return pointerCheck{cond: mir.CopyOf(isOk), msg: &mir.AssertKind{Kind: kind}}
}
