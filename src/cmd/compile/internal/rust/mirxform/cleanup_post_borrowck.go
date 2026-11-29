package mirxform

// Port of rustc_mir_transform/src/cleanup_post_borrowck.rs. This MIR has no
// AscribeUserType, FakeRead, fake borrows, Coverage or
// BackwardIncompatibleDropHint statements, no FalseEdge/FalseUnwind
// terminators and no user type annotations, so what remains is turning
// the ArrayToPointer and MutToConstPointer coercions into PtrToPtr casts:
// borrowck needed to tell coercions from casts, later passes do not.

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

var passCleanupPostBorrowck = &pass{name: "CleanupPostBorrowck", run: cleanupPostBorrowck}

func cleanupPostBorrowck(_ *middle.Ctxt, body *mir.Body) {
	blocks := body.BasicBlocks.All()
	for i := range blocks {
		stmts := blocks[i].Statements
		for j := range stmts {
			s := &stmts[j]
			if s.Kind != mir.StmtAssign {
				continue
			}
			c, ok := s.Rvalue.(*mir.Cast)
			if !ok || c.Kind.Kind != mir.CastPointerCoercion {
				continue
			}
			switch c.Kind.Coercion.Kind {
			case ty.ArrayToPointer, ty.MutToConstPointer:
				c.Kind = mir.SimpleCast(mir.CastPtrToPtr)
			}
		}
	}
}
