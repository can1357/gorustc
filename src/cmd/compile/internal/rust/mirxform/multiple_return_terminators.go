package mirxform

// Port of rustc_mir_transform/src/multiple_return_terminators.rs.

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passMultipleReturnTerminators replaces gotos to blocks containing only a
// return with a return (rustc runs it at -Zmir-opt-level=4).
var passMultipleReturnTerminators = &pass{name: "MultipleReturnTerminators", run: multipleReturnTerminators, policy: mirOptLevelAtLeast(4)}

func multipleReturnTerminators(_ *middle.Ctxt, body *mir.Body) {
	blocks := body.BasicBlocks.Mut()
	simpleReturn := make([]bool, len(blocks))
	for i := range blocks {
		if _, ok := blocks[i].Term().Kind.(*mir.Return); ok && len(blocks[i].Statements) == 0 {
			simpleReturn[i] = true
		}
	}
	for i := range blocks {
		t := blocks[i].Term()
		if g, ok := t.Kind.(*mir.Goto); ok && simpleReturn[g.Target] {
			t.Kind = &mir.Return{}
		}
	}
	removeDeadBlocks(body)
}
