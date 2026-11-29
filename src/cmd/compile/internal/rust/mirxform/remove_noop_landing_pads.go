package mirxform

// Port of rustc_mir_transform/src/remove_noop_landing_pads.rs.

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passRemoveNoopLandingPads removes landing pads that do nothing and
// replaces unwind edges to them with UnwindAction::Continue. It is enabled
// by default when the panic strategy unwinds.
var passRemoveNoopLandingPads = &pass{name: "RemoveNoopLandingPads", run: removeNoopLandingPads, policy: func(c *passCtx) bool { return c.panicUnwinds() }}

func removeNoopLandingPads(tcx *middle.Ctxt, body *mir.Body) {
	hasResume := false
	for i := range body.BasicBlocks.All() {
		if _, ok := body.Block(mir.BasicBlock(i)).Term().Kind.(*mir.UnwindResume); ok {
			hasResume = true
			break
		}
	}
	if !hasResume {
		return
	}
	nops, found := findNoopLandingPads(body)
	if !found {
		return
	}

	// Make sure there is a resume block without statements.
	patch := mir.NewMirPatch(body)
	resume := patch.ResumeBlock()
	patch.Apply(body)

	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		t := blocks[i].Term()
		if u := mir.Unwind(t); u != nil && u.Kind == mir.UnwindCleanup && nops[u.Block] {
			*u = mir.UnwindActionContinue
		}
		mir.SuccessorsMut(t, func(s *mir.BasicBlock) {
			if *s != resume && nops[*s] {
				*s = resume
			}
		})
	}
}

// findNoopLandingPads returns the blocks that are no-op landing pads and
// whether there is any. Blocks are visited in postorder so that successors
// are classified before their predecessors. (rustc's post-monomorphization
// variant, which also treats drops of types without drop glue as no-ops,
// is not part of this pass.)
func findNoopLandingPads(body *mir.Body) ([]bool, bool) {
	nops := make([]bool, body.BasicBlocks.Len())
	found := false
	var buf []mir.BasicBlock
	for _, bb := range mir.Postorder(&body.BasicBlocks) {
		var ok bool
		ok, buf = isNopLandingPad(body.Block(bb), nops, buf)
		if ok {
			nops[bb] = true
			found = true
		}
	}
	return nops, found
}

func isNopLandingPad(d *mir.BasicBlockData, nops []bool, buf []mir.BasicBlock) (bool, []mir.BasicBlock) {
	for i := range d.Statements {
		s := &d.Statements[i]
		switch s.Kind {
		case mir.StmtStorageLive, mir.StmtStorageDead, mir.StmtConstEvalCounter, mir.StmtNop:
		case mir.StmtAssign:
			switch s.Rvalue.(type) {
			case *mir.Use, *mir.Discriminant:
				// Writing to a local (e.g. a drop flag) keeps the pad a
				// no-op.
				if _, ok := s.Place.AsLocal(); !ok {
					return false, buf
				}
			default:
				return false, buf
			}
		default:
			return false, buf
		}
	}
	t := d.Term()
	switch t.Kind.(type) {
	case *mir.Goto, *mir.UnwindResume, *mir.SwitchInt:
		buf = mir.AppendSuccessors(buf[:0], t)
		for _, s := range buf {
			if !nops[s] {
				return false, buf
			}
		}
		return true, buf
	}
	return false, buf
}
