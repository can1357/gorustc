package mirxform

// Port of rustc_mir_transform/src/dead_store_elimination.rs. rustc keeps
// the debug information of a removed `_x = &place` (with _x in var
// debuginfo) as a statement debuginfo; those are not modelled (see
// simplify.go), so such statements are simply removed.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passDeadStoreEliminationInitial and passDeadStoreEliminationFinal remove
// stores to locals that are not (transitively) live afterwards and turn
// copies of dead locals in call arguments into moves (rustc
// DeadStoreElimination::{Initial, Final}). The pass is idempotent, also
// across DestinationPropagation, which relies on it.
var (
	passDeadStoreEliminationInitial = &pass{name: "DeadStoreElimination-initial", run: deadStoreElimination, policy: mirOptLevelAtLeast(2)}
	passDeadStoreEliminationFinal   = &pass{name: "DeadStoreElimination-final", run: deadStoreElimination, policy: mirOptLevelAtLeast(2)}
)

func deadStoreElimination(tcx *middle.Ctxt, body *mir.Body) {
	if eliminateDeadStores(tcx, body) {
		newUsedInStmtLocals(body).removeUnusedStorageAnnotations(body)
		blocks := body.BasicBlocks.All()
		for i := range blocks {
			stripNops(&blocks[i])
		}
	}
}

type blockArg struct {
	bb  mir.BasicBlock
	arg int
}

// eliminateDeadStores performs the optimization and reports whether a
// statement was removed (rustc dead_store_elimination::eliminate).
func eliminateDeadStores(tcx *middle.Ctxt, body *mir.Body) bool {
	borrowed := dataflow.BorrowedLocals(body)
	// Locals in debuginfo stay live so that stores to them are kept.
	debuginfo := dataflow.DebuginfoLocals(body)
	live := dataflow.NewMaybeTransitiveLiveLocals(borrowed, debuginfo).IterateToFixpoint(body).Cursor(body)

	var callOperandsToMove []blockArg
	var patch []mir.Location
	var state *dataflow.DenseBitSet[mir.Local]
	for _, bb := range mir.Preorder(&body.BasicBlocks) {
		bd := body.Block(bb)
		if call, ok := bd.Term().Kind.(*mir.Call); ok {
			loc := mir.Location{Block: bb, StatementIndex: len(bd.Statements)}
			// Between the evaluation of the arguments and the write of
			// the destination.
			live.SeekToBlockEnd(bb)
			if state == nil {
				state = live.Get().Clone()
			} else {
				state.CloneFrom(live.Get())
			}
			tf := &dataflow.LivenessTransferFunction{State: state}
			// An index of the destination place must not be moved from.
			dest := call.Destination
			mir.WalkPlace(tf, &dest, mir.CtxCall, loc)
			// The transfer function ignores destinations that are plain
			// locals (killed by the call); they must not be moved from
			// in the arguments.
			if !dest.IsIndirect() {
				state.Insert(dest.Local)
			}
			for i := len(call.Args) - 1; i >= 0; i-- {
				arg := &call.Args[i].Node
				// Disaligned fields of packed ADTs may be passed as
				// pointers to the field, which is UB in the callee.
				if arg.Kind == mir.OpCopy && !arg.Place.IsIndirect() && !borrowed.Contains(arg.Place.Local) && !state.Contains(arg.Place.Local) {
					if _, _, packed := mostPackedProjection(tcx, body.LocalDecls, arg.Place); !packed {
						callOperandsToMove = append(callOperandsToMove, blockArg{bb, i})
					}
				}
				// arg is read: no other argument may be moved from it.
				mir.WalkOperand(tf, arg, loc)
			}
		}
		for i := len(bd.Statements) - 1; i >= 0; i-- {
			stmt := &bd.Statements[i]
			dest, ok := dataflow.CanBeRemovedIfDead(stmt, borrowed, debuginfo)
			if !ok {
				continue
			}
			loc := mir.Location{Block: bb, StatementIndex: i}
			live.SeekBeforePrimaryEffect(loc)
			if !live.Get().Contains(dest.Local) {
				patch = append(patch, loc)
			}
		}
	}
	if len(patch) == 0 && len(callOperandsToMove) == 0 {
		return false
	}
	blocks := body.BasicBlocks.All()
	for _, loc := range patch {
		blocks[loc.Block].Statements[loc.StatementIndex].MakeNop()
	}
	for _, ba := range callOperandsToMove {
		call := blocks[ba.bb].Term().Kind.(*mir.Call)
		arg := &call.Args[ba.arg].Node
		if arg.Kind != mir.OpCopy {
			base.Bugf("mirxform: DeadStoreElimination: argument %d of %v is not a copy", ba.arg, ba.bb)
		}
		arg.Kind = mir.OpMove
	}
	return len(patch) != 0
}
