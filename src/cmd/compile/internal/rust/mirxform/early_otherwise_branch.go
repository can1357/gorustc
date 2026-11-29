package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passEarlyOtherwiseBranch turns a switch whose targets each switch on a
// second value for one matching case into a comparison of both values
// followed by a single switch (rustc early_otherwise_branch.rs
// EarlyOtherwiseBranch):
//
//	match (x, y) { (A, A) => .., (B, B) => .., _ => o }
//
// becomes `if discr(x) != discr(y) { o } else { match x { .. } }`.
var passEarlyOtherwiseBranch = &pass{name: "EarlyOtherwiseBranch", run: earlyOtherwiseBranch, policy: mirOptLevelAtLeast(2)}

// eobOptimization describes one transformation (rustc OptimizationData).
type eobOptimization struct {
	destination mir.BasicBlock
	childPlace  mir.Place
	childTy     *ty.Ty
	childSource mir.SourceInfo
	// needHoistDiscriminant: the children read the discriminant of
	// childPlace in a statement (else they switch on it directly).
	needHoistDiscriminant bool
}

func earlyOtherwiseBranch(tcx *middle.Ctxt, body *mir.Body) {
	shouldCleanup := false
	// Blocks created by the transformation are not considered.
	n := body.BasicBlocks.Len()
	for i := range n {
		parent := mir.BasicBlock(i)
		opt, ok := evaluateEobCandidate(tcx, body, parent)
		if !ok {
			continue
		}
		shouldCleanup = true

		pd := body.Block(parent)
		sw := pd.Term().Kind.(*mir.SwitchInt)
		// Always correct since only Copy types are switched on.
		parentOp := mir.CloneOperand(sw.Discr.ToCopy())
		parentTy := mirutil.OperandTy(tcx, body.LocalDecls, &parentOp)
		parentEnd := mir.Location{Block: parent, StatementIndex: len(pd.Statements)}

		patch := mir.NewMirPatch(body)
		var second mir.Operand
		if opt.needHoistDiscriminant {
			// `_s` of the pass description.
			tmp := patch.NewTemp(opt.childTy, opt.childSource.Span)
			patch.AddAssign(parentEnd, mir.PlaceFromLocal(tmp), &mir.Discriminant{Place: opt.childPlace})
			second = mir.MoveOf(mir.PlaceFromLocal(tmp))
		} else {
			second = mir.CopyOf(opt.childPlace)
		}

		// `_t = Ne(Q, _s)`.
		compTemp := patch.NewTemp(mirutil.BinOpTy(tcx, mir.BinNe, parentTy, opt.childTy), opt.childSource.Span)
		patch.AddAssign(parentEnd, mir.PlaceFromLocal(compTemp), &mir.BinaryOp{Op: mir.BinNe, Lhs: mir.CloneOperand(parentOp), Rhs: second})

		values := make([]base.Uint128, len(sw.Targets.Values))
		targets := make([]mir.BasicBlock, len(sw.Targets.Values))
		for j, v := range sw.Targets.Values {
			child := body.Block(sw.Targets.Targets[j]).Term().Kind.(*mir.SwitchInt)
			values[j] = v
			targets[j] = child.Targets.TargetForValue(v)
		}
		// The otherwise is the same target or unreachable.
		eqSwitch := mir.BasicBlockData{
			Terminator: &mir.Terminator{SourceInfo: pd.Term().SourceInfo, Kind: &mir.SwitchInt{
				// Switch on the first discriminant, so the second one
				// can be marked dead.
				Discr:   parentOp,
				Targets: mir.NewSwitchTargets(values, targets, sw.Targets.Otherwise()),
			}},
			IsCleanup: pd.IsCleanup,
		}
		eqBB := patch.NewBlock(eqSwitch)
		patch.PatchTerminator(parent, mir.NewIf(mir.MoveOf(mir.PlaceFromLocal(compTemp)), opt.destination, eqBB))
		patch.Apply(body)
	}
	// The transformation adds blocks and makes others dead.
	if shouldCleanup {
		simplifyCfg(tcx, body)
	}
}

func evaluateEobCandidate(tcx *middle.Ctxt, body *mir.Body, parent mir.BasicBlock) (eobOptimization, bool) {
	pd := body.Block(parent)
	// A cleanup parent may need more handling.
	if pd.IsCleanup {
		return eobOptimization{}, false
	}
	sw, ok := pd.Term().Kind.(*mir.SwitchInt)
	if !ok || len(sw.Targets.Values) == 0 {
		return eobOptimization{}, false
	}
	parentTy := mirutil.OperandTy(tcx, body.LocalDecls, &sw.Discr)
	child := body.Block(sw.Targets.Targets[0])
	childSw, ok := child.Term().Kind.(*mir.SwitchInt)
	if !ok {
		return eobOptimization{}, false
	}
	childTy := mirutil.OperandTy(tcx, body.LocalDecls, &childSw.Discr)
	if childTy != parentTy {
		return eobOptimization{}, false
	}
	// Only children that switch on a place directly or on the
	// discriminant read by their single statement are handled.
	if len(child.Statements) > 1 {
		return eobOptimization{}, false
	}
	needHoist := len(child.Statements) == 1
	otherwiseIsEmptyUnreachable := isEmptyUnreachable(body.Block(sw.Targets.Otherwise()))
	var childPlace mir.Place
	if needHoist {
		s := &child.Statements[0]
		if s.Kind != mir.StmtAssign {
			return eobOptimization{}, false
		}
		d, ok := s.Rvalue.(*mir.Discriminant)
		if !ok {
			return eobOptimization{}, false
		}
		childPlace = d.Place
	} else {
		if childSw.Discr.Kind != mir.OpCopy {
			return eobOptimization{}, false
		}
		childPlace = childSw.Discr.Place
	}
	destination := sw.Targets.Otherwise()
	if otherwiseIsEmptyUnreachable {
		destination = childSw.Targets.Otherwise()
	}
	// The transformation must be legal for every branch.
	for j, v := range sw.Targets.Values {
		if !verifyEobCandidateBranch(body.Block(sw.Targets.Targets[j]), v, childPlace, destination, needHoist, otherwiseIsEmptyUnreachable) {
			return eobOptimization{}, false
		}
	}
	return eobOptimization{
		destination:           destination,
		childPlace:            childPlace,
		childTy:               childTy,
		childSource:           child.Term().SourceInfo,
		needHoistDiscriminant: needHoist,
	}, true
}

func verifyEobCandidateBranch(branch *mir.BasicBlockData, value base.Uint128, place mir.Place, destination mir.BasicBlock, needHoist, otherwiseIsEmptyUnreachable bool) bool {
	// The terminator must be a SwitchInt.
	sw, ok := branch.Term().Kind.(*mir.SwitchInt)
	if !ok {
		return false
	}
	if !otherwiseIsEmptyUnreachable {
		// Hoisting the discriminant read out of one arm could compute
		// the discriminant of an invalid value (rust#95162), and
		// hoisting a dereference could dereference a pointer the
		// otherwise path never does (rust#159591).
		if needHoist {
			return false
		}
		if p, ok := sw.Discr.GetPlace(); ok && !p.IsStableOffset() {
			return false
		}
	}
	if needHoist {
		// Exactly one statement assigning the discriminant of place to
		// a local the switch moves out of.
		if len(branch.Statements) != 1 {
			return false
		}
		s := &branch.Statements[0]
		if s.Kind != mir.StmtAssign {
			return false
		}
		d, ok := s.Rvalue.(*mir.Discriminant)
		if !ok || d.Place != place {
			return false
		}
		if !s.Place.Projection.IsEmpty() || sw.Discr.Kind != mir.OpMove || sw.Discr.Place != s.Place {
			return false
		}
	} else {
		// No statements, and a switch on the same place.
		if len(branch.Statements) != 0 {
			return false
		}
		if sw.Discr.Kind != mir.OpCopy || sw.Discr.Place != place {
			return false
		}
	}
	// A missed switch must fall through to destination.
	if destination != sw.Targets.Otherwise() {
		return false
	}
	// Exactly one branch, for value.
	return len(sw.Targets.Values) == 1 && sw.Targets.Values[0] == value
}
