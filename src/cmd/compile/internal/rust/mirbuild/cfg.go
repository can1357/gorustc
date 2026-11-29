package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// cfg is the control-flow graph under construction (rustc CFG). Blocks and
// statements live in reused scratch arrays during building; finish copies
// them into exact-size arrays of the result.
type cfg struct {
	a      *resultArena
	blocks []blockRec
	stmts  []stmtRec

	// dropBlocks and dropNeeds are dropTree.assignBlocks' scratch; the
	// blocks it returns are valid until the next drop tree is built.
	dropBlocks []mir.BasicBlock
	dropNeeds  []int
	// dropIdxs is buildExitTree's scratch.
	dropIdxs []dropIdx
}

// blockRec is a block under construction.
type blockRec struct {
	term      mir.Terminator
	hasTerm   bool
	isCleanup bool
	nstmts    int32
	// lastStmt is the index in cfg.stmts of the block's last statement,
	// -1 if none.
	lastStmt int32
}

// stmtRec is a statement of block bb, in push order.
type stmtRec struct {
	bb   mir.BasicBlock
	stmt mir.Statement
}

func (c *cfg) startNewBlock() mir.BasicBlock {
	c.blocks = append(c.blocks, blockRec{lastStmt: -1})
	return mir.BasicBlock(len(c.blocks) - 1)
}

func (c *cfg) startNewCleanupBlock() mir.BasicBlock {
	bb := c.startNewBlock()
	c.blocks[bb].isCleanup = true
	return bb
}

func (c *cfg) push(bb mir.BasicBlock, s mir.Statement) {
	r := &c.blocks[bb]
	r.lastStmt = int32(len(c.stmts))
	r.nstmts++
	c.stmts = append(c.stmts, stmtRec{bb, s})
}

// lastStatement returns the last statement of bb, if any.
func (c *cfg) lastStatement(bb mir.BasicBlock) (*mir.Statement, bool) {
	i := c.blocks[bb].lastStmt
	if i < 0 {
		return nil, false
	}
	return &c.stmts[i].stmt, true
}

func (c *cfg) pushAssign(bb mir.BasicBlock, si mir.SourceInfo, p mir.Place, rv mir.Rvalue) {
	c.push(bb, mir.NewAssign(si, p, rv))
}

func (c *cfg) pushAssignConstant(bb mir.BasicBlock, si mir.SourceInfo, p mir.Place, k mir.ConstOperand) {
	c.pushAssign(bb, si, p, c.a.uses.put(mir.Use{Operand: mir.ConstantOf(c.a.consts.put(k))}))
}

func (c *cfg) pushAssignUnit(bb mir.BasicBlock, si mir.SourceInfo, p mir.Place) {
	c.pushAssign(bb, si, p, c.a.uses.put(mir.Use{Operand: c.zeroSized(ty.Types.Unit, si.Span)}))
}

// zeroSized returns the constant operand of the zero-sized type t.
func (c *cfg) zeroSized(t *ty.Ty, span base.Span) mir.Operand {
	return mir.ConstantOf(c.a.consts.put(mir.ConstOperand{Span: span, Const: mir.ZeroSizedConst(t)}))
}

// constant returns a constant operand.
func (c *cfg) constant(k mir.ConstOperand) mir.Operand { return mir.ConstantOf(c.a.consts.put(k)) }

func (c *cfg) terminate(bb mir.BasicBlock, si mir.SourceInfo, k mir.TerminatorKind) {
	r := &c.blocks[bb]
	if r.hasTerm {
		base.Bugf("mirbuild: terminate: block %v already has a terminator", bb)
	}
	r.term = mir.Terminator{SourceInfo: si, Kind: k}
	r.hasTerm = true
}

// terminator returns bb's terminator for in-place updates; the pointer is
// invalidated by the next startNewBlock.
func (c *cfg) terminator(bb mir.BasicBlock) *mir.Terminator {
	if !c.blocks[bb].hasTerm {
		base.Bugf("mirbuild: block %v has no terminator", bb)
	}
	return &c.blocks[bb].term
}

func (c *cfg) goTo(origin mir.BasicBlock, si mir.SourceInfo, target mir.BasicBlock) {
	c.terminate(origin, si, c.a.gotos.put(mir.Goto{Target: target}))
}

// falseEdge stands for rustc's FalseEdge terminator: borrowck-only
// imaginary edges are dropped, leaving a Goto to the real target.
func (c *cfg) falseEdge(bb mir.BasicBlock, si mir.SourceInfo, realTarget, imaginaryTarget mir.BasicBlock) {
	c.goTo(bb, si, realTarget)
}

// falseUnwind stands for rustc's FalseUnwind terminator: a Goto to the
// real target. Callers still call divergeFrom so that the unwind blocks
// rustc creates for it exist (block numbering parity); the unwind tree
// linking ignores such Gotos.
func (c *cfg) falseUnwind(bb mir.BasicBlock, si mir.SourceInfo, realTarget mir.BasicBlock) {
	c.goTo(bb, si, realTarget)
}

// finishBlocks moves the blocks and statements into exact-size arrays.
func (c *cfg) finishBlocks(def base.DefId) []mir.BasicBlockData {
	blocks := c.a.blocks.slice(len(c.blocks))
	terms := c.a.terms.slice(len(c.blocks))
	stmts := c.a.stmts.slice(len(c.stmts))
	off := 0
	for i := range c.blocks {
		r := &c.blocks[i]
		if !r.hasTerm {
			base.Bugf("mirbuild: no terminator on block bb%d of %v", i, def)
		}
		terms[i] = r.term
		n := int(r.nstmts)
		blocks[i] = mir.BasicBlockData{Statements: stmts[off : off : off+n], Terminator: &terms[i], IsCleanup: r.isCleanup}
		off += n
	}
	for i := range c.stmts {
		bd := &blocks[c.stmts[i].bb]
		bd.Statements = append(bd.Statements, c.stmts[i].stmt)
	}
	for i := range blocks {
		if len(blocks[i].Statements) == 0 {
			blocks[i].Statements = nil
		}
	}
	return blocks
}

// newIf returns `switchInt(cond) -> [0: f, otherwise: t]` (rustc
// TerminatorKind::if_).
func (c *cfg) newIf(cond mir.Operand, t, f mir.BasicBlock) *mir.SwitchInt {
	vals := c.a.u128s.slice(1)
	targets := c.a.bbs.slice(2)
	targets[0], targets[1] = f, t
	return c.a.switches.put(mir.SwitchInt{Discr: cond, Targets: mir.SwitchTargets{Values: vals, Targets: targets}})
}

// switchTargets copies values and targets (with the otherwise target
// appended) into the arena.
func (c *cfg) switchTargets(values []base.Uint128, targets []mir.BasicBlock, otherwise mir.BasicBlock) mir.SwitchTargets {
	ts := c.a.bbs.slice(len(targets) + 1)
	copy(ts, targets)
	ts[len(targets)] = otherwise
	return mir.SwitchTargets{Values: c.a.u128s.copyOf(values), Targets: ts}
}
