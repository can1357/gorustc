package dataflow

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
)

// ResultsCursor gives random access to the state of an analysis at any
// point of a body (rustc ResultsCursor). Seeking forward (in the
// analysis direction) within a block is incremental; seeking backward
// restarts from the block's entry state.
type ResultsCursor[D Domain[D]] struct {
	body    *mir.Body
	results *Results[D]
	state   D

	block     mir.BasicBlock
	hasEffect bool
	effect    EffectIndex

	// stateNeedsReset is set when state was modified by a custom effect
	// (or not yet initialized); the next seek resets to a block entry.
	stateNeedsReset bool
	reachable       []bool
}

// NewResultsCursor returns a cursor over results of body. The cursor
// does not modify results.
func NewResultsCursor[D Domain[D]](body *mir.Body, results *Results[D]) *ResultsCursor[D] {
	return &ResultsCursor[D]{
		body:            body,
		results:         results,
		state:           results.Analysis.BottomValue(body),
		block:           mir.StartBlock,
		stateNeedsReset: true,
		reachable:       mir.ReachableBlocks(&body.BasicBlocks),
	}
}

// Cursor returns a cursor over r (rustc into_results_cursor).
func (r *Results[D]) Cursor(body *mir.Body) *ResultsCursor[D] { return NewResultsCursor(body, r) }

// Get returns the state at the current position. It is owned by the
// cursor and changes on the next seek.
func (c *ResultsCursor[D]) Get() D { return c.state }

// Body returns the body the analysis ran on.
func (c *ResultsCursor[D]) Body() *mir.Body { return c.body }

// Analysis returns the analysis that produced the results.
func (c *ResultsCursor[D]) Analysis() Analysis[D] { return c.results.Analysis }

// Results returns the underlying results.
func (c *ResultsCursor[D]) Results() *Results[D] { return c.results }

func (c *ResultsCursor[D]) seekToBlockEntry(block mir.BasicBlock) {
	if !c.reachable[block] {
		base.Bugf("dataflow: cursor seek to unreachable %v", block)
	}
	c.state.CloneFrom(c.results.EntryStates[block])
	c.block, c.hasEffect = block, false
	c.stateNeedsReset = false
}

// SeekToBlockStart moves to the state before the first statement of
// block (for backward analyses: the state propagated to predecessors,
// ignoring edge effects).
func (c *ResultsCursor[D]) SeekToBlockStart(block mir.BasicBlock) {
	if c.results.Analysis.Direction() == Forward {
		c.seekToBlockEntry(block)
	} else {
		c.seekAfter(mir.Location{Block: block}, EffectPrimary)
	}
}

// SeekToBlockEnd moves to the state after the terminator of block (for
// forward analyses: the state propagated to successors, ignoring edge
// effects).
func (c *ResultsCursor[D]) SeekToBlockEnd(block mir.BasicBlock) {
	if c.results.Analysis.Direction() == Backward {
		c.seekToBlockEntry(block)
	} else {
		c.seekAfter(c.body.TerminatorLoc(block), EffectPrimary)
	}
}

// SeekBeforePrimaryEffect moves to the state at target after its early
// effect and before its primary effect.
func (c *ResultsCursor[D]) SeekBeforePrimaryEffect(target mir.Location) {
	c.seekAfter(target, EffectEarly)
}

// SeekAfterPrimaryEffect moves to the state at target after its primary
// effect.
func (c *ResultsCursor[D]) SeekAfterPrimaryEffect(target mir.Location) {
	c.seekAfter(target, EffectPrimary)
}

func (c *ResultsCursor[D]) seekAfter(target mir.Location, effect Effect) {
	bd := c.body.Block(target.Block)
	if target.StatementIndex > len(bd.Statements) {
		base.Bugf("dataflow: cursor seek past terminator: %v", target)
	}
	backward := c.results.Analysis.Direction() == Backward
	if c.stateNeedsReset || c.block != target.Block {
		c.seekToBlockEntry(target.Block)
	} else if c.hasEffect {
		ord := cmpInt(c.effect.StatementIndex, target.StatementIndex)
		if backward {
			ord = -ord
		}
		if ord == 0 {
			ord = cmpInt(int(c.effect.Effect), int(effect))
		}
		switch {
		case ord == 0:
			return
		case ord > 0:
			c.seekToBlockEntry(target.Block)
		}
	}

	var idx EffectIndex
	switch {
	case c.hasEffect:
		idx = nextIndex(backward, c.effect)
	case backward:
		idx = EffectEarly.atIndex(len(bd.Statements))
	default:
		idx = EffectEarly.atIndex(0)
	}
	targetIdx := effect.atIndex(target.StatementIndex)
	a := c.results.Analysis
	for {
		applyEffect(a, c.state, target.Block, bd, idx)
		if idx == targetIdx {
			break
		}
		idx = nextIndex(backward, idx)
	}
	c.hasEffect, c.effect = true, targetIdx
}

func nextIndex(backward bool, idx EffectIndex) EffectIndex {
	if idx.Effect == EffectEarly {
		return EffectPrimary.atIndex(idx.StatementIndex)
	}
	if backward {
		return EffectEarly.atIndex(idx.StatementIndex - 1)
	}
	return EffectEarly.atIndex(idx.StatementIndex + 1)
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// ApplyCustomEffect applies f to the cursor's state, e.g. a call return
// effect; the next seek resets to a block entry.
func (c *ResultsCursor[D]) ApplyCustomEffect(f func(a Analysis[D], state D)) {
	f(c.results.Analysis, c.state)
	c.stateNeedsReset = true
}
