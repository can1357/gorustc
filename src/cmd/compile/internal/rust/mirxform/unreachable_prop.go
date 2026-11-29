package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passUnreachablePropagation propagates `unreachable` terminators to
// predecessors whose successors are all unreachable, visiting blocks in
// postorder (rustc unreachable_prop.rs UnreachablePropagation).
var passUnreachablePropagation = &pass{name: "UnreachablePropagation", run: unreachablePropagation, policy: mirOptLevelAtLeast(2)}

func unreachablePropagation(tcx *middle.Ctxt, body *mir.Body) {
	patch := mir.NewMirPatch(body)
	unreachable := make([]bool, body.BasicBlocks.Len())
	for _, bb := range mir.Postorder(&body.BasicBlocks) {
		isUnreachable := false
		switch k := body.Block(bb).Term().Kind.(type) {
		case *mir.Unreachable:
			isUnreachable = true
		case *mir.Goto:
			// This unconditionally runs into an unreachable and is
			// therefore unreachable as well.
			if unreachable[k.Target] {
				patch.PatchTerminator(bb, &mir.Unreachable{})
				isUnreachable = true
			}
		case *mir.SwitchInt:
			isUnreachable = removeSuccessorsFromSwitch(tcx, bb, body, patch, func(b mir.BasicBlock) bool { return unreachable[b] })
		}
		if isUnreachable {
			unreachable[bb] = true
		}
	}
	patch.Apply(body)
	// Keep the unreachable blocks, but make them empty.
	blocks := body.BasicBlocks.Mut()
	for bb, u := range unreachable {
		if u {
			blocks[bb].Statements = blocks[bb].Statements[:0]
		}
	}
}

// removeSuccessorsFromSwitch queues in patch the removal of the targets
// of bb's SwitchInt for which isUnreachable holds, recording removed
// values as `assume` statements so code generation keeps the
// reachability facts, and reports whether the whole switch is
// unreachable (rustc remove_successors_from_switch).
func removeSuccessorsFromSwitch(tcx *middle.Ctxt, bb mir.BasicBlock, body *mir.Body, patch *mir.MirPatch, isUnreachable func(mir.BasicBlock) bool) bool {
	term := body.Block(bb).Term()
	sw, ok := term.Kind.(*mir.SwitchInt)
	if !ok {
		base.Bugf("remove_successors_from_switch: %v does not end in a SwitchInt", bb)
	}
	si := term.SourceInfo
	loc := body.TerminatorLoc(bb)

	discrTy := mirutil.OperandTy(tcx, body.LocalDecls, &sw.Discr)
	var bits uint
	switch discrTy.Kind() {
	case ty.Uint:
		bits = discrTy.UintTy().BitWidth()
	case ty.Int:
		bits = discrTy.IntTy().BitWidth()
	case ty.Char:
		bits = 32
	case ty.Bool:
		bits = 1
	default:
		base.Bugf("remove_successors_from_switch: unhandled type %v", discrTy)
	}
	discrSize := uint8((bits + 7) / 8)

	addAssumption := func(op mir.BinOp, v base.Uint128) {
		l := patch.NewTemp(ty.Types.Bool, si.Span)
		value := mir.ConstantOf(&mir.ConstOperand{Span: si.Span, Const: mir.ScalarConst(mir.ScalarFromUint(v, discrSize), discrTy)})
		cmp := &mir.BinaryOp{Op: op, Lhs: mir.CloneOperand(sw.Discr.ToCopy()), Rhs: value}
		patch.AddAssign(loc, mir.PlaceFromLocal(l), cmp)
		patch.AddStatement(loc, mir.Statement{Kind: mir.StmtIntrinsic, Intrinsic: &mir.NonDivergingIntrinsic{Kind: mir.IntrinsicAssume, Src: mir.MoveOf(mir.PlaceFromLocal(l))}})
	}

	otherwise := sw.Targets.Otherwise()
	otherwiseUnreachable := isUnreachable(otherwise)

	var values []base.Uint128
	var targets []mir.BasicBlock
	for i, v := range sw.Targets.Values {
		t := sw.Targets.Targets[i]
		u := isUnreachable(t)
		// The target is removed from the switch: record the inequality.
		if u && !otherwiseUnreachable {
			addAssumption(mir.BinNe, v)
		}
		if !u {
			values = append(values, v)
			targets = append(targets, t)
		}
	}

	numTargets := len(targets) + 1
	fullyUnreachable := numTargets == 1 && otherwiseUnreachable

	var k mir.TerminatorKind
	switch {
	case numTargets == 1 && otherwiseUnreachable:
		// All targets are unreachable: so is the switch.
		k = &mir.Unreachable{}
	case numTargets == 1:
		k = &mir.Goto{Target: otherwise}
	case numTargets == 2 && otherwiseUnreachable:
		// All targets but one are unreachable: record the equality.
		addAssumption(mir.BinEq, values[0])
		k = &mir.Goto{Target: targets[0]}
	case numTargets == len(sw.Targets.Targets):
		// Nothing has changed.
		return false
	default:
		k = &mir.SwitchInt{Discr: mir.CloneOperand(sw.Discr), Targets: mir.NewSwitchTargets(values, targets, otherwise)}
	}
	patch.PatchTerminator(bb, k)
	return fullyUnreachable
}
