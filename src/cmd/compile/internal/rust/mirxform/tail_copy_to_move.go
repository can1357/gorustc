package mirxform

// Port of rustc_mir_transform/src/tail_copy_to_move.rs.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passTailCopyToMove rewrites final-use copies before a return into moves
// so that MoveElimination can unify the copied local with the return
// place. At function return every local allocation is about to end, so a
// copy whose source is not accessed again on the path to the return can
// become a move, provided the rest of the path only writes unborrowed
// locals (plus storage markers, nops and gotos).
var passTailCopyToMove = &pass{name: "TailCopyToMove", run: tailCopyToMove, policy: func(c *passCtx) bool {
	return c.mirOptLevel >= 2 && c.opts.MirMoveElimination
}}

// tailState is a block of a return tail and the locals accessed after its
// end on the path to the return.
type tailState struct {
	block     mir.BasicBlock
	usedAfter *dataflow.DenseBitSet[mir.Local]
}

// tailCopyToMove walks backward from every Return through plain Goto
// predecessors (the return-tail tree), tracking the locals used later on
// the path.
func tailCopyToMove(_ *middle.Ctxt, body *mir.Body) {
	borrowed := dataflow.BorrowedLocals(body)
	predecessors := body.BasicBlocks.Predecessors()
	var stack []tailState

	// A return terminator implicitly uses the return place.
	for i, bd := range body.BasicBlocks.All() {
		if _, ok := bd.Term().Kind.(*mir.Return); ok {
			usedAfter := dataflow.NewDenseBitSet[mir.Local](len(body.LocalDecls))
			usedAfter.Insert(mir.ReturnPlace)
			stack = append(stack, tailState{block: mir.BasicBlock(i), usedAfter: usedAfter})
		}
	}

	for len(stack) > 0 {
		state := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !scanTailBlock(body, state.block, state.usedAfter, borrowed) {
			continue
		}
		// Continue only through predecessors whose terminator is a plain
		// Goto to this block; other terminators are control-flow or effect
		// boundaries.
		first := mir.NoBlock
		for _, pred := range predecessors[state.block] {
			g, ok := body.Block(pred).Term().Kind.(*mir.Goto)
			if !ok {
				continue
			}
			if g.Target != state.block {
				base.Bugf("mirxform: TailCopyToMove: goto predecessor %v does not target %v", pred, state.block)
			}
			if first == mir.NoBlock {
				first = pred
			} else {
				stack = append(stack, tailState{block: pred, usedAfter: state.usedAfter.Clone()})
			}
		}
		// The first predecessor takes the set without a copy.
		if first != mir.NoBlock {
			stack = append(stack, tailState{block: first, usedAfter: state.usedAfter})
		}
	}
}

// scanTailBlock scans block backward, rewriting final-use copies, while it
// is pure return-tail code; it reports whether the whole block was (rustc
// scan_block, Continue = true). usedAfter is updated to the locals whose
// allocation is accessed after the scanned point.
func scanTailBlock(body *mir.Body, block mir.BasicBlock, usedAfter, borrowed *dataflow.DenseBitSet[mir.Local]) bool {
	stmts := body.BasicBlocks.All()[block].Statements
	for i := len(stmts) - 1; i >= 0; i-- {
		s := &stmts[i]
		switch s.Kind {
		case mir.StmtStorageLive, mir.StmtStorageDead, mir.StmtNop:
			// Under RFC 3943's local lifetime semantics these markers do
			// not affect whether a copy is a final use.
		case mir.StmtAssign:
			// An indirect destination may touch any borrowed local; a
			// write to a borrowed local may start an allocation range whose
			// overlap with an earlier borrowed local must be kept.
			if s.Place.IsIndirectFirstProjection() || borrowed.Contains(s.Place.Local) {
				return false
			}
			recordPlaceLocals(s.Place, usedAfter)
			if !processTailRvalue(s.Rvalue, usedAfter) {
				return false
			}
		case mir.StmtSetDiscriminant:
			if s.Place.IsIndirectFirstProjection() || borrowed.Contains(s.Place.Local) {
				return false
			}
			// SetDiscriminant has a validity invariant on the rest of the
			// place, so the base local counts as accessed.
			recordPlaceLocals(s.Place, usedAfter)
		default:
			// Anything else may have effects this pass does not model.
			return false
		}
	}
	return true
}

// recordPlaceLocals adds the base local and the Index locals of place to
// usedAfter.
func recordPlaceLocals(place mir.Place, usedAfter *dataflow.DenseBitSet[mir.Local]) {
	usedAfter.Insert(place.Local)
	for _, e := range place.Projection.Slice() {
		if e.Kind == mir.ProjIndex {
			usedAfter.Insert(e.Local)
		}
	}
}

// processTailRvalue handles the right-hand side of an assignment in a
// pure return tail: only Use and Aggregate rvalues are modelled.
func processTailRvalue(rv mir.Rvalue, usedAfter *dataflow.DenseBitSet[mir.Local]) bool {
	switch rv := rv.(type) {
	case *mir.Use:
		return processTailOperand(&rv.Operand, usedAfter)
	case *mir.Aggregate:
		// Operands are evaluated left to right; scanning right to left
		// makes usedAfter include later uses in the same statement.
		for i := len(rv.Operands) - 1; i >= 0; i-- {
			if !processTailOperand(&rv.Operands[i], usedAfter) {
				return false
			}
		}
		return true
	}
	return false
}

// processTailOperand turns a copy of a local not used later into a move
// and records the locals the operand reads.
func processTailOperand(op *mir.Operand, usedAfter *dataflow.DenseBitSet[mir.Local]) bool {
	switch op.Kind {
	case mir.OpCopy, mir.OpMove:
		if op.Place.IsIndirectFirstProjection() {
			// May touch any borrowed local.
			return false
		}
		if op.Kind == mir.OpCopy && !usedAfter.Contains(op.Place.Local) {
			op.Kind = mir.OpMove
		}
		recordPlaceLocals(op.Place, usedAfter)
	}
	return true
}
