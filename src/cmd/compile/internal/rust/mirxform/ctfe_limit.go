package mirxform

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passCtfeLimit appends a ConstEvalCounter statement to every block that
// ends in a call or has a back edge (a loop), so that const evaluation can
// enforce its step limit (rustc CtfeLimit).
var passCtfeLimit = &pass{name: "CtfeLimit", run: ctfeLimit, policy: optionalTrue}

func ctfeLimit(_ *middle.Ctxt, body *mir.Body) {
	doms := body.BasicBlocks.Dominators()
	var indices []mir.BasicBlock
	var buf []mir.BasicBlock
	for i := range body.BasicBlocks.All() {
		bb := mir.BasicBlock(i)
		term := body.Block(bb).Term()
		switch term.Kind.(type) {
		case *mir.Call, *mir.TailCall:
			indices = append(indices, bb)
			continue
		}
		// Back edges in a CFG indicate loops.
		if !doms.IsReachable(bb) {
			continue
		}
		buf = mir.AppendSuccessors(buf[:0], term)
		for _, succ := range buf {
			if doms.Dominates(succ, bb) {
				indices = append(indices, bb)
				break
			}
		}
	}
	// Appending statements preserves the CFG.
	blocks := body.BasicBlocks.All()
	for _, bb := range indices {
		d := &blocks[bb]
		d.Statements = append(d.Statements, mir.Statement{SourceInfo: d.Term().SourceInfo, Kind: mir.StmtConstEvalCounter})
	}
}
