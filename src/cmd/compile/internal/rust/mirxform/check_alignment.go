package mirxform

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passCheckAlignment inserts alignment checks before accesses through raw
// pointers; with UB checks enabled this is part of their semantics (rustc
// check_alignment.rs CheckAlignment).
var passCheckAlignment = &pass{name: "CheckAlignment", run: checkAlignment, policy: func(c *passCtx) bool { return c.ubChecks() }}

func checkAlignment(tcx *middle.Ctxt, body *mir.Body) {
	// Trivially aligned pointees are skipped. References to fields
	// (`&(*ptr).a`) must be aligned for the field type.
	excluded := []*ty.Ty{ty.Types.Bool, ty.Types.I8, ty.Types.U8}
	checkPointers(tcx, body, excluded, insertAlignmentCheck, true)
}

// insertAlignmentCheck computes whether pointer is aligned for pointeeTy;
// the check fails with MisalignedPointerDereference (rustc
// insert_alignment_check). x86_64 has reliable alignment up to the
// maximum, so the mask is not limited further.
func insertAlignmentCheck(tcx *middle.Ctxt, pointer mir.Place, pointeeTy *ty.Ty, _ mir.PlaceContext, decls *[]mir.LocalDecl, stmts *[]mir.Statement, si mir.SourceInfo) pointerCheck {
	// Cast the pointer to a *const ().
	constRawPtr := ty.NewImmPtr(ty.Types.Unit)
	thinPtr := pushDecl(decls, constRawPtr, si)
	*stmts = append(*stmts, mir.NewAssign(si, thinPtr, &mir.Cast{Kind: mir.SimpleCast(mir.CastPtrToPtr), Operand: mir.CopyOf(pointer), Ty: constRawPtr}))

	// Transmute it to a usize (`ptr.addr()`).
	addr := pushDecl(decls, ty.Types.Usize, si)
	*stmts = append(*stmts, mir.NewAssign(si, addr, &mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: mir.CopyOf(thinPtr), Ty: ty.Types.Usize}))

	// The alignment of the pointee, minus one: the alignment mask.
	alignDef := tcx.RequireLangItem(middle.LangItemAlignOf, si.Span)
	alignment := mirutil.UnevaluatedConstant(tcx, alignDef, ty.NewArgsFromTys(pointeeTy), si.Span)
	mask := pushDecl(decls, ty.Types.Usize, si)
	*stmts = append(*stmts, mir.NewAssign(si, mask, &mir.BinaryOp{Op: mir.BinSub, Lhs: mir.CloneOperand(alignment), Rhs: usizeConst(1, si)}))

	// The address bits under the mask.
	bits := pushDecl(decls, ty.Types.Usize, si)
	*stmts = append(*stmts, mir.NewAssign(si, bits, &mir.BinaryOp{Op: mir.BinBitAnd, Lhs: mir.CopyOf(addr), Rhs: mir.CopyOf(mask)}))

	// They must all be zero.
	isOk := pushDecl(decls, ty.Types.Bool, si)
	*stmts = append(*stmts, mir.NewAssign(si, isOk, &mir.BinaryOp{Op: mir.BinEq, Lhs: mir.CopyOf(bits), Rhs: usizeConst(0, si)}))

	return pointerCheck{
		cond: mir.CopyOf(isOk),
		msg:  &mir.AssertKind{Kind: mir.AssertMisalignedPointerDereference, A: alignment, B: mir.CopyOf(addr)},
	}
}
