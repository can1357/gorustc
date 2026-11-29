package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passLowerSliceLenCalls lowers calls of `<[T]>::len` (the slice_len_fn
// lang item) to a PtrMetadata operation; it must run before inlining
// (rustc LowerSliceLenCalls, mir-opt-level >= 1).
var passLowerSliceLenCalls = &pass{name: "LowerSliceLenCalls", run: lowerSliceLenCalls, policy: mirOptLevelAtLeast(1)}

func lowerSliceLenCalls(tcx *middle.Ctxt, body *mir.Body) {
	sliceLen, ok := tcx.LangItem(middle.LangItemSliceLen)
	if !ok {
		// There is no lang item to compare to.
		return
	}
	// rustc keeps its CFG caches here (the return successor is unchanged),
	// but a dropped cleanup edge changes the predecessors, so invalidate.
	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		lowerSliceLenCall(&blocks[i], sliceLen)
	}
}

func lowerSliceLenCall(block *mir.BasicBlockData, sliceLen base.DefId) {
	term := block.Term()
	call, ok := term.Kind.(*mir.Call)
	if !ok || call.Target == mir.NoBlock || call.CallSource != mir.CallNormal || len(call.Args) != 1 {
		return
	}
	if def, _, ok := call.Func.ConstFnDef(); !ok || def != sliceLen {
		return
	}
	// Turn `_5 = core::slice::<impl [u8]>::len(move _6) -> bb1` into
	// `_5 = PtrMetadata(move _6); goto bb1`.
	rv := &mir.UnaryOp{Op: mir.UnPtrMetadata, Operand: mir.CloneOperand(call.Args[0].Node)}
	block.Statements = append(block.Statements, mir.NewAssign(term.SourceInfo, call.Destination, rv))
	term.Kind = &mir.Goto{Target: call.Target}
}
