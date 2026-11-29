package dataflow

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
)

// Direction is the direction of an analysis (rustc Forward / Backward).
type Direction uint8

const (
	// Forward analyses flow from the entry of a block to its exit.
	Forward Direction = iota
	// Backward analyses flow from the exit of a block (terminator) to its
	// entry.
	Backward
)

// SwitchTargetIndex names an outgoing edge of a SwitchInt (rustc
// SwitchTargetIndex): Normal(Index), or the otherwise target.
type SwitchTargetIndex struct {
	Otherwise bool
	Index     int
}

// Analysis is a dataflow problem (rustc Analysis). D is the state type;
// embed AnalysisDefaults to get rustc's default methods.
//
// Convergence requires monotone transfer functions: if the state before a
// point grows, the state after it must grow too.
type Analysis[D Domain[D]] interface {
	// Direction returns Forward or Backward.
	Direction() Direction
	// BottomValue returns the initial state at the entry of every block.
	BottomValue(body *mir.Body) D
	// InitializeStartBlock mutates the entry state of the start block.
	// Backward analyses must leave it at the bottom value.
	InitializeStartBlock(body *mir.Body, state D)
	// ApplyEarlyStatementEffect applies the effect that happens just
	// before stmt.
	ApplyEarlyStatementEffect(state D, stmt *mir.Statement, loc mir.Location)
	// ApplyPrimaryStatementEffect applies the effect of stmt.
	ApplyPrimaryStatementEffect(state D, stmt *mir.Statement, loc mir.Location)
	// ApplyEarlyTerminatorEffect applies the effect that happens just
	// before term.
	ApplyEarlyTerminatorEffect(state D, term *mir.Terminator, loc mir.Location)
	// GetTerminatorEdges returns the outgoing edges of term; used by
	// forward analyses only, and called before
	// ApplyPrimaryTerminatorEffect.
	GetTerminatorEdges(state D, term *mir.Terminator, loc mir.Location) TerminatorEdges
	// ApplyPrimaryTerminatorEffect applies the effect of term, except the
	// effect of a successful return of a call (ApplyCallReturnEffect).
	ApplyPrimaryTerminatorEffect(state D, term *mir.Terminator, loc mir.Location)
	// ApplyCallReturnEffect applies the effect of a successful return
	// from the Call/Yield/InlineAsm terminating block.
	ApplyCallReturnEffect(state D, block mir.BasicBlock, places CallReturnPlaces)
	// GetSwitchIntData returns per-terminator data for SwitchInt edge
	// effects, or nil if the analysis has none for this terminator.
	GetSwitchIntData(block mir.BasicBlock, targets *mir.SwitchTargets, discr *mir.Operand) any
	// ApplySwitchIntEdgeEffect applies the effect of taking edge target
	// of a SwitchInt for which GetSwitchIntData returned data.
	ApplySwitchIntEdgeEffect(state D, data any, target SwitchTargetIndex)
}

// AnalysisDefaults supplies rustc's default Analysis methods: a forward
// direction, no early effects, the terminator's own edges, no primary
// terminator effect, no call return effect and no SwitchInt edge effects.
type AnalysisDefaults[D any] struct{}

// Direction returns Forward.
func (AnalysisDefaults[D]) Direction() Direction { return Forward }

// ApplyEarlyStatementEffect does nothing.
func (AnalysisDefaults[D]) ApplyEarlyStatementEffect(D, *mir.Statement, mir.Location) {}

// ApplyEarlyTerminatorEffect does nothing.
func (AnalysisDefaults[D]) ApplyEarlyTerminatorEffect(D, *mir.Terminator, mir.Location) {}

// GetTerminatorEdges returns EdgesOf(term).
func (AnalysisDefaults[D]) GetTerminatorEdges(_ D, term *mir.Terminator, _ mir.Location) TerminatorEdges {
	return EdgesOf(term)
}

// ApplyPrimaryTerminatorEffect does nothing.
func (AnalysisDefaults[D]) ApplyPrimaryTerminatorEffect(D, *mir.Terminator, mir.Location) {}

// ApplyCallReturnEffect does nothing.
func (AnalysisDefaults[D]) ApplyCallReturnEffect(D, mir.BasicBlock, CallReturnPlaces) {}

// GetSwitchIntData returns nil.
func (AnalysisDefaults[D]) GetSwitchIntData(mir.BasicBlock, *mir.SwitchTargets, *mir.Operand) any {
	return nil
}

// ApplySwitchIntEdgeEffect is never called when GetSwitchIntData returns
// nil.
func (AnalysisDefaults[D]) ApplySwitchIntEdgeEffect(D, any, SwitchTargetIndex) {
	base.Bugf("dataflow: ApplySwitchIntEdgeEffect without switch data")
}

// Effect distinguishes the early and primary effect of a statement or
// terminator; Early comes first.
type Effect uint8

const (
	EffectEarly Effect = iota
	EffectPrimary
)

// EffectIndex is one effect at one statement index of a block.
type EffectIndex struct {
	StatementIndex int
	Effect         Effect
}

func (e Effect) atIndex(i int) EffectIndex { return EffectIndex{i, e} }

// applyEffect calls the effect method of a for idx in block (rustc
// Analysis::apply_effect).
func applyEffect[D Domain[D]](a Analysis[D], state D, block mir.BasicBlock, bd *mir.BasicBlockData, idx EffectIndex) {
	loc := mir.Location{Block: block, StatementIndex: idx.StatementIndex}
	if idx.StatementIndex != len(bd.Statements) {
		stmt := &bd.Statements[idx.StatementIndex]
		if idx.Effect == EffectEarly {
			a.ApplyEarlyStatementEffect(state, stmt, loc)
		} else {
			a.ApplyPrimaryStatementEffect(state, stmt, loc)
		}
		return
	}
	term := bd.Term()
	if idx.Effect == EffectEarly {
		a.ApplyEarlyTerminatorEffect(state, term, loc)
	} else {
		a.ApplyPrimaryTerminatorEffect(state, term, loc)
	}
}

// CallReturnPlacesKind is the variant of CallReturnPlaces.
type CallReturnPlacesKind uint8

const (
	// ReturnCall: the destination of a Call.
	ReturnCall CallReturnPlacesKind = iota
	// ReturnYield: the resume argument of a Yield.
	ReturnYield
	// ReturnInlineAsm: the output places of an InlineAsm.
	ReturnInlineAsm
)

// CallReturnPlaces are the places written by a successful return from a
// Call, Yield or InlineAsm terminator (rustc CallReturnPlaces). Place is
// set for Call and Yield, Operands for InlineAsm.
type CallReturnPlaces struct {
	Kind     CallReturnPlacesKind
	Place    mir.Place
	Operands []mir.InlineAsmOperand
}

// ForEach calls f for every written place.
func (c CallReturnPlaces) ForEach(f func(mir.Place)) {
	if c.Kind != ReturnInlineAsm {
		f(c.Place)
		return
	}
	for i := range c.Operands {
		op := &c.Operands[i]
		if (op.Kind == mir.AsmOpOut || op.Kind == mir.AsmOpInOut) && op.HasPlace {
			f(op.Place)
		}
	}
}

// TerminatorEdgesKind is the variant of TerminatorEdges.
type TerminatorEdgesKind uint8

const (
	// EdgesNone: no successors (return, resume, unreachable, ...).
	EdgesNone TerminatorEdgesKind = iota
	// EdgesSingle: one successor, Target.
	EdgesSingle
	// EdgesDouble: two successors, Target and Second (the cleanup block).
	EdgesDouble
	// EdgesAssignOnReturn: Call, Yield and InlineAsm: the return targets
	// (ReturnTargets), an optional Cleanup block (NoBlock if none) and the
	// places written on return.
	EdgesAssignOnReturn
	// EdgesSwitchInt: a SwitchInt with Targets and Discr.
	EdgesSwitchInt
)

// TerminatorEdges are the outgoing edges of a terminator as the dataflow
// engine sees them (rustc TerminatorEdges).
type TerminatorEdges struct {
	Kind    TerminatorEdgesKind
	Target  mir.BasicBlock
	Second  mir.BasicBlock
	Cleanup mir.BasicBlock
	Place   CallReturnPlaces
	Targets *mir.SwitchTargets
	Discr   *mir.Operand

	ret    [2]mir.BasicBlock
	nret   uint8
	asmRet []mir.BasicBlock
}

// SingleEdge returns the edges of a terminator with one successor.
func SingleEdge(target mir.BasicBlock) TerminatorEdges {
	return TerminatorEdges{Kind: EdgesSingle, Target: target}
}

// ReturnTargets returns the return targets of an EdgesAssignOnReturn.
func (e *TerminatorEdges) ReturnTargets() []mir.BasicBlock {
	if e.asmRet != nil {
		return e.asmRet
	}
	return e.ret[:e.nret]
}

func unwindEdges(target mir.BasicBlock, u mir.UnwindAction) TerminatorEdges {
	if bb, ok := u.CleanupBlock(); ok {
		return TerminatorEdges{Kind: EdgesDouble, Target: target, Second: bb}
	}
	return SingleEdge(target)
}

// EdgesOf returns the edges of term (rustc Terminator::edges).
func EdgesOf(term *mir.Terminator) TerminatorEdges {
	switch k := term.Kind.(type) {
	case *mir.Return, *mir.TailCall, *mir.UnwindResume, *mir.UnwindTerminate, *mir.CoroutineDrop, *mir.Unreachable:
		return TerminatorEdges{Kind: EdgesNone}
	case *mir.Goto:
		return SingleEdge(k.Target)
	case *mir.Assert:
		return unwindEdges(k.Target, k.Unwind)
	case *mir.Drop:
		return unwindEdges(k.Target, k.Unwind)
	case *mir.Yield:
		e := TerminatorEdges{Kind: EdgesAssignOnReturn, Cleanup: mir.NoBlock,
			Place: CallReturnPlaces{Kind: ReturnYield, Place: k.ResumeArg}}
		e.ret[0], e.nret = k.Resume, 1
		if k.Drop != mir.NoBlock {
			e.ret[1], e.nret = k.Drop, 2
		}
		return e
	case *mir.Call:
		e := TerminatorEdges{Kind: EdgesAssignOnReturn, Cleanup: mir.NoBlock,
			Place: CallReturnPlaces{Kind: ReturnCall, Place: k.Destination}}
		if k.Target != mir.NoBlock {
			e.ret[0], e.nret = k.Target, 1
		}
		if bb, ok := k.Unwind.CleanupBlock(); ok {
			e.Cleanup = bb
		}
		return e
	case *mir.InlineAsm:
		e := TerminatorEdges{Kind: EdgesAssignOnReturn, Cleanup: mir.NoBlock,
			Place: CallReturnPlaces{Kind: ReturnInlineAsm, Operands: k.Operands}, asmRet: k.Targets}
		if e.asmRet == nil {
			e.asmRet = []mir.BasicBlock{}
		}
		if bb, ok := k.Unwind.CleanupBlock(); ok {
			e.Cleanup = bb
		}
		return e
	case *mir.SwitchInt:
		return TerminatorEdges{Kind: EdgesSwitchInt, Targets: &k.Targets, Discr: &k.Discr}
	}
	base.Bugf("dataflow: edges of %T", term.Kind)
	return TerminatorEdges{}
}

// Results is the fixpoint of an analysis: its state at the entry of every
// block (rustc Results). States elsewhere are recomputed by a
// ResultsCursor or VisitResults.
type Results[D Domain[D]] struct {
	Analysis    Analysis[D]
	EntryStates []D
}

// IterateToFixpoint solves analysis a on body (rustc
// Analysis::iterate_to_fixpoint). Blocks are processed in reverse
// postorder (postorder for backward analyses) with a min-rank dirty
// worklist: after a block changes the entry state of a block of lower or
// equal rank (a back edge), processing resumes there, so loop-free code
// is processed in one pass.
func IterateToFixpoint[D Domain[D]](a Analysis[D], body *mir.Body) *Results[D] {
	n := body.BasicBlocks.Len()
	entry := make([]D, n)
	for i := range entry {
		entry[i] = a.BottomValue(body)
	}
	a.InitializeStartBlock(body, entry[mir.StartBlock])
	backward := a.Direction() == Backward
	if backward && !entry[mir.StartBlock].Equal(a.BottomValue(body)) {
		base.Bugf("dataflow: InitializeStartBlock is not supported for backward analyses")
	}

	rpo := body.BasicBlocks.ReversePostorder()
	last := len(rpo) - 1
	const noRank = -1
	ranks := make([]int32, n)
	for i := range ranks {
		ranks[i] = noRank
	}
	for i, bb := range rpo {
		r := i
		if backward {
			r = last - i
		}
		ranks[bb] = int32(r)
	}
	dirty := NewFilledDenseBitSet[uint32](len(rpo))
	curr := uint32(0)
	state := a.BottomValue(body)
	e := engine[D]{a: a, body: body}
	prop := func(target mir.BasicBlock, s D) {
		r := ranks[target]
		if r == noRank {
			// A backward analysis may see an unreachable predecessor of a
			// reachable block; forward successors of reachable blocks are
			// reachable.
			if backward {
				return
			}
			base.Bugf("dataflow: forward propagation to unreachable %v", target)
		}
		if entry[target].Join(s) {
			dirty.Insert(uint32(r))
			curr = min(curr, uint32(r))
		}
	}
	for {
		i := int(curr)
		if backward {
			i = last - i
		}
		bb := rpo[i]
		dirty.Remove(curr)
		state.CloneFrom(entry[bb])
		if backward {
			e.backwardBlock(state, bb, prop)
		} else {
			e.forwardBlock(state, bb, prop)
		}
		r, ok := dirty.FirstSetAtOrAfter(curr)
		if !ok {
			break
		}
		curr = r
	}
	return &Results[D]{Analysis: a, EntryStates: entry}
}

// engine holds the per-run scratch state of IterateToFixpoint.
type engine[D Domain[D]] struct {
	a       Analysis[D]
	body    *mir.Body
	tmp     D
	haveTmp bool
}

func (e *engine[D]) scratch(from D) D {
	if !e.haveTmp {
		e.tmp, e.haveTmp = e.a.BottomValue(e.body), true
	}
	e.tmp.CloneFrom(from)
	return e.tmp
}

// forwardBlock is rustc Forward::apply_effects_in_block.
func (e *engine[D]) forwardBlock(state D, block mir.BasicBlock, propagate func(mir.BasicBlock, D)) {
	a := e.a
	bd := e.body.Block(block)
	for i := range bd.Statements {
		loc := mir.Location{Block: block, StatementIndex: i}
		a.ApplyEarlyStatementEffect(state, &bd.Statements[i], loc)
		a.ApplyPrimaryStatementEffect(state, &bd.Statements[i], loc)
	}
	term := bd.Term()
	loc := mir.Location{Block: block, StatementIndex: len(bd.Statements)}
	a.ApplyEarlyTerminatorEffect(state, term, loc)
	edges := a.GetTerminatorEdges(state, term, loc)
	a.ApplyPrimaryTerminatorEffect(state, term, loc)

	switch edges.Kind {
	case EdgesNone:
	case EdgesSingle:
		propagate(edges.Target, state)
	case EdgesDouble:
		propagate(edges.Target, state)
		propagate(edges.Second, state)
	case EdgesAssignOnReturn:
		// The unwind edge must not see the return assignments.
		if edges.Cleanup != mir.NoBlock {
			propagate(edges.Cleanup, state)
		}
		if rets := edges.ReturnTargets(); len(rets) > 0 {
			a.ApplyCallReturnEffect(state, block, edges.Place)
			for _, t := range rets {
				propagate(t, state)
			}
		}
	case EdgesSwitchInt:
		targets := edges.Targets
		if data := a.GetSwitchIntData(block, targets, edges.Discr); data != nil {
			for i := range targets.Values {
				tmp := e.scratch(state)
				a.ApplySwitchIntEdgeEffect(tmp, data, SwitchTargetIndex{Index: i})
				propagate(targets.Targets[i], tmp)
			}
			a.ApplySwitchIntEdgeEffect(state, data, SwitchTargetIndex{Otherwise: true})
			propagate(targets.Otherwise(), state)
		} else {
			for _, t := range targets.Targets {
				propagate(t, state)
			}
		}
	}
}

// backwardBlock is rustc Backward::apply_effects_in_block.
func (e *engine[D]) backwardBlock(state D, block mir.BasicBlock, propagate func(mir.BasicBlock, D)) {
	a := e.a
	bd := e.body.Block(block)
	term := bd.Term()
	loc := mir.Location{Block: block, StatementIndex: len(bd.Statements)}
	a.ApplyEarlyTerminatorEffect(state, term, loc)
	a.ApplyPrimaryTerminatorEffect(state, term, loc)
	for i := len(bd.Statements) - 1; i >= 0; i-- {
		loc := mir.Location{Block: block, StatementIndex: i}
		a.ApplyEarlyStatementEffect(state, &bd.Statements[i], loc)
		a.ApplyPrimaryStatementEffect(state, &bd.Statements[i], loc)
	}
	for _, pred := range e.body.BasicBlocks.Predecessors()[block] {
		edges := EdgesOf(e.body.Block(pred).Term())
		switch edges.Kind {
		case EdgesAssignOnReturn:
			isReturn := false
			for _, t := range edges.ReturnTargets() {
				if t == block {
					isReturn = true
					break
				}
			}
			if isReturn {
				tmp := e.scratch(state)
				a.ApplyCallReturnEffect(tmp, pred, edges.Place)
				propagate(pred, tmp)
			} else {
				propagate(pred, state)
			}
		case EdgesSwitchInt:
			if a.GetSwitchIntData(pred, edges.Targets, edges.Discr) != nil {
				base.Bugf("dataflow: SwitchInt edge effects are unsupported in backward analyses")
			}
			propagate(pred, state)
		default:
			propagate(pred, state)
		}
	}
}
