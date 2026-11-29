package mirxform

// Port of rustc_mir_transform/src/add_call_guards.rs: breaks the outgoing
// critical edges of calls (and of inline asm with outputs) by inserting
// goto blocks, so codegen can place edge actions after an invoke.

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

var (
	passCriticalCallEdges = &pass{name: "AddCallGuards", run: func(_ *middle.Ctxt, b *mir.Body) { addCallGuards(b, false) }}
	passAllCallEdges      = &pass{name: "AddCallGuards", run: func(_ *middle.Ctxt, b *mir.Body) { addCallGuards(b, true) }}
)

type callGuardWork struct {
	bb mir.BasicBlock
	// asmTarget is the index into InlineAsm.Targets, or -1 for a call.
	asmTarget int
}

func addCallGuards(body *mir.Body, allCallEdges bool) {
	blocks := body.BasicBlocks.All()
	predCount := make([]uint8, len(blocks))
	var buf []mir.BasicBlock
	for i := range blocks {
		buf = mir.AppendSuccessors(buf[:0], blocks[i].Term())
		for _, s := range buf {
			if predCount[s] < 255 {
				predCount[s]++
			}
		}
	}

	var work []callGuardWork
	for i := range blocks {
		switch k := blocks[i].Term().Kind.(type) {
		case *mir.Call:
			if k.Target != mir.NoBlock && predCount[k.Target] > 1 && (generatesInvoke(k.Unwind) || allCallEdges) {
				work = append(work, callGuardWork{mir.BasicBlock(i), -1})
			}
		case *mir.InlineAsm:
			if k.AsmMacro != mir.AsmMacroAsm || allCallEdges {
				continue
			}
			hasOutputs, hasLabels := false, false
			for j := range k.Operands {
				switch k.Operands[j].Kind {
				case mir.AsmOpInOut, mir.AsmOpOut:
					hasOutputs = true
				case mir.AsmOpLabel:
					hasLabels = true
				}
			}
			if hasOutputs && (hasLabels || generatesInvoke(k.Unwind)) {
				for ti, t := range k.Targets {
					if predCount[t] > 1 {
						work = append(work, callGuardWork{mir.BasicBlock(i), ti})
					}
				}
			}
		}
	}
	if len(work) == 0 {
		return
	}

	blocks = body.BasicBlocks.Mut()
	newBlocks := make([]mir.BasicBlockData, 0, len(work))
	for _, w := range work {
		d := &blocks[w.bb]
		t := d.Term()
		var dest *mir.BasicBlock
		if w.asmTarget < 0 {
			dest = &t.Kind.(*mir.Call).Target
		} else {
			dest = &t.Kind.(*mir.InlineAsm).Targets[w.asmTarget]
		}
		newBlocks = append(newBlocks, mir.BasicBlockData{
			Terminator: &mir.Terminator{SourceInfo: t.SourceInfo, Kind: &mir.Goto{Target: *dest}},
			IsCleanup:  d.IsCleanup,
		})
		*dest = mir.BasicBlock(len(blocks) + len(newBlocks) - 1)
	}
	body.BasicBlocks.SetBlocks(append(blocks, newBlocks...))
}

// generatesInvoke reports whether a terminator with this unwind action is
// code generated as an invoke rather than a call.
func generatesInvoke(u mir.UnwindAction) bool {
	return u.Kind == mir.UnwindCleanup || u.Kind == mir.UnwindTerminateAction
}
