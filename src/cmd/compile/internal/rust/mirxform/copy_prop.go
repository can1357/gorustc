package mirxform

// Port of rustc_mir_transform/src/copy_prop.rs.

import (
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passCopyProp unifies locals that copy each other (rustc CopyProp): in
//
//	_a = rvalue; _b = move? _a; _c = move? _a; _d = move? _c
//
// where each local is assigned once, _b, _c and _d are replaced by _a.
var passCopyProp = &pass{name: "CopyProp", run: copyProp, policy: mirOptLevelAtLeast(1)}

func copyProp(tcx *middle.Ctxt, body *mir.Body) {
	ssa := newSsaLocals(tcx, body, bodyTypingEnv(tcx, body))
	n := len(body.LocalDecls)
	// Locals taking part in copy propagation as source or destination.
	unified := dataflow.NewDenseBitSet[mir.Local](n)
	anyReplacement := false
	for l, head := range ssa.copyClasses {
		if mir.Local(l) != head {
			anyReplacement = true
			unified.Insert(head)
			unified.Insert(mir.Local(l))
		}
	}
	if !anyReplacement {
		return
	}

	// With storage markers emitted, keep the heads' markers where
	// possible: remove them only if a head may be uninitialized at a use
	// of its class, or if a copy is borrowed (its uses are unknown).
	storageToRemove := unified
	if emitLifetimeMarkers(tcx.Crate(body.Source.DefId().Krate)) {
		storageToRemove = dataflow.NewDenseBitSet[mir.Local](n)
		for l, head := range ssa.copyClasses {
			if mir.Local(l) != head && ssa.borrowedLocals.Contains(mir.Local(l)) {
				storageToRemove.Insert(head)
			}
		}
		checker := &copyPropStorageChecker{maybeUninit: maybeUninitCursor(body), copyClasses: ssa.copyClasses, storageToRemove: storageToRemove}
		for _, bb := range mir.Preorder(&body.BasicBlocks) {
			mir.WalkBasicBlock(checker, body, bb)
		}
	}

	mir.WalkBodyMutPreservesCfg(&copyPropReplacer{copyClasses: ssa.copyClasses, unified: unified, storageToRemove: storageToRemove}, body)
	removeUnusedDefinitions(body)
}

// copyPropReplacer replaces every local by the head of its copy class
// (rustc copy_prop::Replacer).
type copyPropReplacer struct {
	mir.MutVisitorBase
	copyClasses     []mir.Local
	unified         *dataflow.DenseBitSet[mir.Local]
	storageToRemove *dataflow.DenseBitSet[mir.Local]
}

func (r *copyPropReplacer) VisitLocal(l *mir.Local, ctx mir.PlaceContext, _ mir.Location) {
	if !ctx.IsStorageMarker() {
		*l = r.copyClasses[*l]
	}
}

func (r *copyPropReplacer) VisitOperand(op *mir.Operand, loc mir.Location) {
	// A move out of a projection of a copy is a copy of the original
	// projection.
	if op.Kind == mir.OpMove && !op.Place.IsIndirectFirstProjection() && r.unified.Contains(op.Place.Local) {
		op.Kind = mir.OpCopy
	}
	mir.SuperOperandMut(r, op, loc)
}

func (r *copyPropReplacer) VisitStatement(s *mir.Statement, loc mir.Location) {
	// Both storage markers of a local must go (#107511).
	if (s.Kind == mir.StmtStorageLive || s.Kind == mir.StmtStorageDead) && r.storageToRemove.Contains(s.Local) {
		s.MakeNop()
	}
	mir.SuperStatementMut(r, s, loc)
	// Do not leave tautological assignments around.
	if s.Kind == mir.StmtAssign {
		if use, ok := s.Rvalue.(*mir.Use); ok && use.Operand.IsPlace() && use.Operand.Place == s.Place {
			s.MakeNop()
		}
	}
}

// copyPropStorageChecker marks the heads of copy classes that may be
// uninitialized at a use of a class member for storage marker removal
// (rustc copy_prop::StorageChecker).
type copyPropStorageChecker struct {
	mir.VisitorBase
	maybeUninit     *dataflow.ResultsCursor[*dataflow.DenseBitSet[mir.Local]]
	copyClasses     []mir.Local
	storageToRemove *dataflow.DenseBitSet[mir.Local]
}

func (c *copyPropStorageChecker) VisitLocal(l mir.Local, ctx mir.PlaceContext, loc mir.Location) {
	if !ctx.IsUse() {
		return
	}
	head := c.copyClasses[l]
	if head == l || c.storageToRemove.Contains(head) {
		return
	}
	c.maybeUninit.SeekBeforePrimaryEffect(loc)
	if c.maybeUninit.Get().Contains(head) {
		c.storageToRemove.Insert(head)
	}
}
