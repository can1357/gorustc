package dataflow

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
)

// ResultsVisitor observes the state of an analysis at every effect of the
// visited blocks (rustc ResultsVisitor). Embed ResultsVisitorDefaults for
// no-op defaults.
type ResultsVisitor[D any] interface {
	// VisitBlockExit is called after all effects of block in the
	// analysis direction (forward: block end; backward: block start).
	VisitBlockExit(state D, block mir.BasicBlock)
	VisitAfterEarlyStatementEffect(state D, stmt *mir.Statement, loc mir.Location)
	VisitAfterPrimaryStatementEffect(state D, stmt *mir.Statement, loc mir.Location)
	VisitAfterEarlyTerminatorEffect(state D, term *mir.Terminator, loc mir.Location)
	// VisitAfterPrimaryTerminatorEffect is called without the call
	// return effect applied.
	VisitAfterPrimaryTerminatorEffect(state D, term *mir.Terminator, loc mir.Location)
}

// ResultsVisitorDefaults implements every ResultsVisitor method as a no-op.
type ResultsVisitorDefaults[D any] struct{}

func (ResultsVisitorDefaults[D]) VisitBlockExit(D, mir.BasicBlock)                                 {}
func (ResultsVisitorDefaults[D]) VisitAfterEarlyStatementEffect(D, *mir.Statement, mir.Location)   {}
func (ResultsVisitorDefaults[D]) VisitAfterPrimaryStatementEffect(D, *mir.Statement, mir.Location) {}
func (ResultsVisitorDefaults[D]) VisitAfterEarlyTerminatorEffect(D, *mir.Terminator, mir.Location) {}
func (ResultsVisitorDefaults[D]) VisitAfterPrimaryTerminatorEffect(D, *mir.Terminator, mir.Location) {
}

// VisitResults calls vis for every effect of every block in blocks, which
// must all be reachable (rustc visit_results).
func VisitResults[D Domain[D]](body *mir.Body, blocks []mir.BasicBlock, results *Results[D], vis ResultsVisitor[D]) {
	state := results.Analysis.BottomValue(body)
	reachable := mir.ReachableBlocks(&body.BasicBlocks)
	for _, bb := range blocks {
		if !reachable[bb] {
			base.Bugf("dataflow: visiting results of unreachable %v", bb)
		}
		state.CloneFrom(results.EntryStates[bb])
		visitResultsInBlock(results.Analysis, state, bb, body.Block(bb), vis)
	}
}

// VisitResultsInBlock calls vis for every effect of block.
func VisitResultsInBlock[D Domain[D]](body *mir.Body, block mir.BasicBlock, results *Results[D], vis ResultsVisitor[D]) {
	VisitResults(body, []mir.BasicBlock{block}, results, vis)
}

// VisitReachableResults calls vis for every effect of every reachable
// block, in preorder (rustc visit_results over traversal::reachable).
func VisitReachableResults[D Domain[D]](body *mir.Body, results *Results[D], vis ResultsVisitor[D]) {
	VisitResults(body, mir.Preorder(&body.BasicBlocks), results, vis)
}

// visitResultsInBlock is rustc Direction::visit_results_in_block.
func visitResultsInBlock[D Domain[D]](a Analysis[D], state D, block mir.BasicBlock, bd *mir.BasicBlockData, vis ResultsVisitor[D]) {
	term := bd.Term()
	tloc := mir.Location{Block: block, StatementIndex: len(bd.Statements)}
	if a.Direction() == Backward {
		a.ApplyEarlyTerminatorEffect(state, term, tloc)
		vis.VisitAfterEarlyTerminatorEffect(state, term, tloc)
		a.ApplyPrimaryTerminatorEffect(state, term, tloc)
		vis.VisitAfterPrimaryTerminatorEffect(state, term, tloc)
		for i := len(bd.Statements) - 1; i >= 0; i-- {
			loc := mir.Location{Block: block, StatementIndex: i}
			stmt := &bd.Statements[i]
			a.ApplyEarlyStatementEffect(state, stmt, loc)
			vis.VisitAfterEarlyStatementEffect(state, stmt, loc)
			a.ApplyPrimaryStatementEffect(state, stmt, loc)
			vis.VisitAfterPrimaryStatementEffect(state, stmt, loc)
		}
		vis.VisitBlockExit(state, block)
		return
	}
	for i := range bd.Statements {
		loc := mir.Location{Block: block, StatementIndex: i}
		stmt := &bd.Statements[i]
		a.ApplyEarlyStatementEffect(state, stmt, loc)
		vis.VisitAfterEarlyStatementEffect(state, stmt, loc)
		a.ApplyPrimaryStatementEffect(state, stmt, loc)
		vis.VisitAfterPrimaryStatementEffect(state, stmt, loc)
	}
	a.ApplyEarlyTerminatorEffect(state, term, tloc)
	vis.VisitAfterEarlyTerminatorEffect(state, term, tloc)
	a.ApplyPrimaryTerminatorEffect(state, term, tloc)
	vis.VisitAfterPrimaryTerminatorEffect(state, term, tloc)
	vis.VisitBlockExit(state, block)
}
