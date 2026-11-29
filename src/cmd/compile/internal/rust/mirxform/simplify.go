package mirxform

// Port of rustc_mir_transform/src/simplify.rs: SimplifyCfg removes
// unnecessary blocks (goto chains, single-predecessor merges, dead blocks),
// SimplifyLocals removes unused locals and their definitions.
//
// Statement debuginfos (rustc StmtDebugInfo / after_last_stmt_debuginfos)
// are not modelled by this MIR, so the parts of rustc's algorithms that
// only move them around are omitted.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

var (
	passSimplifyCfgInitial          = &pass{name: "SimplifyCfg-initial", run: simplifyCfg, policy: optionalTrue}
	passSimplifyCfgPromoteConsts    = &pass{name: "SimplifyCfg-promote-consts", run: simplifyCfg, policy: optionalTrue}
	passSimplifyCfgRemoveFalseEdges = &pass{name: "SimplifyCfg-remove-false-edges", run: simplifyCfg, policy: optionalTrue}
	// passSimplifyCfgPostAnalysis runs at the beginning of analysis to
	// runtime lowering, before drop elaboration.
	passSimplifyCfgPostAnalysis = &pass{name: "SimplifyCfg-post-analysis", run: simplifyCfg, policy: optionalTrue}
	// passSimplifyCfgPreOptimizations runs at the end of analysis to
	// runtime lowering, after drop elaboration.
	passSimplifyCfgPreOptimizations              = &pass{name: "SimplifyCfg-pre-optimizations", run: simplifyCfg, policy: optionalTrue}
	passSimplifyCfgFinal                         = &pass{name: "SimplifyCfg-final", run: simplifyCfg, policy: optionalTrue}
	passSimplifyCfgMakeShim                      = &pass{name: "SimplifyCfg-make_shim", run: simplifyCfg, policy: optionalTrue}
	passSimplifyCfgAfterUnreachableEnumBranching = &pass{name: "SimplifyCfg-after-unreachable-enum-branching", run: simplifyCfg, policy: optionalTrue}
	passSimplifyLocalsBeforeConstProp            = &pass{name: "SimplifyLocals-before-const-prop", run: simplifyLocals, policy: mirOptLevelAtLeast(1)}
	passSimplifyLocalsAfterValueNumbering        = &pass{name: "SimplifyLocals-after-value-numbering", run: simplifyLocals, policy: mirOptLevelAtLeast(1)}
	passSimplifyLocalsFinal                      = &pass{name: "SimplifyLocals-final", run: simplifyLocals, policy: mirOptLevelAtLeast(1)}
)

// simplifyCfg collapses goto chains, merges blocks into their single goto
// predecessor, turns switches with identical targets into gotos (runtime
// MIR only) and removes dead blocks (rustc simplify_cfg).
func simplifyCfg(tcx *middle.Ctxt, body *mir.Body) {
	if newCfgSimplifier(tcx, body).simplify() {
		body.BasicBlocks.Invalidate()
	}
	removeDeadBlocks(body)
}

type cfgSimplifier struct {
	preserveSwitchReads bool
	blocks              []mir.BasicBlockData
	predCount           []uint32
	buf                 []mir.BasicBlock
}

func newCfgSimplifier(_ *middle.Ctxt, body *mir.Body) *cfgSimplifier {
	blocks := body.BasicBlocks.All()
	predCount := make([]uint32, len(blocks))
	// Dead blocks are not counted (unlike body predecessors).
	predCount[mir.StartBlock] = 1
	var buf []mir.BasicBlock
	for _, bb := range mir.Preorder(&body.BasicBlocks) {
		if t := blocks[bb].Terminator; t != nil {
			buf = mir.AppendSuccessors(buf[:0], t)
			for _, s := range buf {
				predCount[s]++
			}
		}
	}
	// SwitchInt reads are preserved on built and analysis MIR.
	return &cfgSimplifier{
		preserveSwitchReads: !body.Phase.IsRuntime(),
		blocks:              blocks,
		predCount:           predCount,
		buf:                 buf,
	}
}

// simplify reports whether it changed anything; the caller must then
// invalidate the CFG caches.
func (c *cfgSimplifier) simplify() bool {
	c.stripNops()
	var merged []mir.BasicBlock
	outerChanged := false
	for {
		changed := false
		for bbi := range c.blocks {
			bb := mir.BasicBlock(bbi)
			if c.predCount[bb] == 0 {
				continue
			}
			term := c.blocks[bb].Terminator
			if term == nil {
				base.Bugf("SimplifyCfg: invalid terminator state in %v", bb)
			}
			c.blocks[bb].Terminator = nil

			mir.SuccessorsMut(term, func(s *mir.BasicBlock) { c.collapseGotoChain(s, &changed) })

			innerChanged := true
			merged = merged[:0]
			for innerChanged {
				a := c.simplifyBranch(term)
				b := c.mergeSuccessor(&merged, &term)
				innerChanged = a || b
				changed = changed || innerChanged
			}

			n := 0
			for _, from := range merged {
				n += len(c.blocks[from].Statements)
			}
			if n > 0 {
				stmts := c.blocks[bb].Statements
				stmts = append(make([]mir.Statement, 0, len(stmts)+n), stmts...)
				for _, from := range merged {
					stmts = append(stmts, c.blocks[from].Statements...)
					c.blocks[from].Statements = nil
				}
				c.blocks[bb].Statements = stmts
			}
			c.blocks[bb].Terminator = term
		}
		if !changed {
			break
		}
		outerChanged = true
	}
	return outerChanged
}

// takeTerminatorIfSimpleGoto takes the terminator of bb if bb has no
// statements and ends in a goto. A missing terminator means we are in a
// loop; the loop then collapses to its entry.
func (c *cfgSimplifier) takeTerminatorIfSimpleGoto(bb mir.BasicBlock) *mir.Terminator {
	d := &c.blocks[bb]
	if len(d.Statements) != 0 || d.Terminator == nil {
		return nil
	}
	if _, ok := d.Terminator.Kind.(*mir.Goto); !ok {
		return nil
	}
	t := d.Terminator
	d.Terminator = nil
	return t
}

type gotoLink struct {
	bb   mir.BasicBlock
	term *mir.Terminator
}

// collapseGotoChain redirects *start to the end of the goto chain starting
// there, and every link of the chain too.
func (c *cfgSimplifier) collapseGotoChain(start *mir.BasicBlock, changed *bool) {
	var small [1]gotoLink
	chain := small[:0]
	current := *start
	for {
		t := c.takeTerminatorIfSimpleGoto(current)
		if t == nil {
			break
		}
		chain = append(chain, gotoLink{current, t})
		current = t.Kind.(*mir.Goto).Target
	}
	last := current
	if *start != last {
		*changed = true
	}
	*start = last
	for i := len(chain) - 1; i >= 0; i-- {
		cur, t := chain[i].bb, chain[i].term
		g := t.Kind.(*mir.Goto)
		if g.Target != last {
			*changed = true
		}
		g.Target = last
		if c.predCount[cur] == 1 {
			// The last reference to cur: its predecessor count moves to
			// the target.
			c.predCount[cur] = 0
		} else {
			c.predCount[last]++
			c.predCount[cur]--
		}
		c.blocks[cur].Terminator = t
	}
}

// mergeSuccessor merges the goto target of *term into the block being
// simplified if it has no other predecessor.
func (c *cfgSimplifier) mergeSuccessor(merged *[]mir.BasicBlock, term **mir.Terminator) bool {
	g, ok := (*term).Kind.(*mir.Goto)
	if !ok || c.predCount[g.Target] != 1 {
		return false
	}
	target := g.Target
	t := c.blocks[target].Terminator
	if t == nil {
		// Unreachable loop; cannot happen as no block is stranded.
		return false
	}
	c.blocks[target].Terminator = nil
	*term = t
	*merged = append(*merged, target)
	c.predCount[target] = 0
	return true
}

// simplifyBranch turns a switch whose successors are all the same block
// into a goto.
func (c *cfgSimplifier) simplifyBranch(term *mir.Terminator) bool {
	// Removing a SwitchInt may remove reads that result in UB.
	if c.preserveSwitchReads {
		return false
	}
	if _, ok := term.Kind.(*mir.SwitchInt); !ok {
		return false
	}
	first, ok := mir.IdenticalSuccessor(term)
	if !ok {
		return false
	}
	c.buf = mir.AppendSuccessors(c.buf[:0], term)
	c.predCount[first] -= uint32(len(c.buf) - 1)
	term.Kind = &mir.Goto{Target: first}
	return true
}

func (c *cfgSimplifier) stripNops() {
	for i := range c.blocks {
		stripNops(&c.blocks[i])
	}
}

// stripNops removes the Nop statements of d (rustc
// BasicBlockData::strip_nops).
func stripNops(d *mir.BasicBlockData) {
	out := d.Statements[:0]
	for _, s := range d.Statements {
		if s.Kind != mir.StmtNop {
			out = append(out, s)
		}
	}
	clear(d.Statements[len(out):])
	d.Statements = out
}

// isEmptyUnreachable reports whether d has no statements and ends in
// Unreachable.
func isEmptyUnreachable(d *mir.BasicBlockData) bool {
	if len(d.Statements) != 0 {
		return false
	}
	_, ok := d.Terminator.Kind.(*mir.Unreachable)
	return ok
}

// simplifyDuplicateSwitchTargets removes the values of a SwitchInt that
// jump to its otherwise target (rustc simplify_duplicate_switch_targets).
func simplifyDuplicateSwitchTargets(term *mir.Terminator) {
	sw, ok := term.Kind.(*mir.SwitchInt)
	if !ok {
		return
	}
	otherwise := sw.Targets.Otherwise()
	dup := false
	for _, t := range sw.Targets.Targets[:len(sw.Targets.Values)] {
		if t == otherwise {
			dup = true
			break
		}
	}
	if !dup {
		return
	}
	var vals []base.Uint128
	var tgts []mir.BasicBlock
	for i, v := range sw.Targets.Values {
		if t := sw.Targets.Targets[i]; t != otherwise {
			vals = append(vals, v)
			tgts = append(tgts, t)
		}
	}
	sw.Targets = mir.NewSwitchTargets(vals, tgts, otherwise)
}

// removeDeadBlocks removes the blocks unreachable from the start block and
// deduplicates empty reachable non-cleanup `unreachable` blocks, keeping
// block order (rustc remove_dead_blocks).
func removeDeadBlocks(body *mir.Body) {
	// CfgSimplifier leaves unreachable blocks without terminator behind.
	shouldDedup := func(d *mir.BasicBlockData) bool {
		return d.Terminator != nil && isEmptyUnreachable(d) && !d.IsCleanup
	}
	reachable := mir.ReachableBlocks(&body.BasicBlocks)
	blocks := body.BasicBlocks.All()
	nReachable, emptyUnreachable := 0, 0
	for i := range blocks {
		if reachable[i] {
			nReachable++
			if shouldDedup(&blocks[i]) {
				emptyUnreachable++
			}
		}
	}
	if len(blocks) == nReachable && emptyUnreachable <= 1 {
		return
	}

	replacements := make([]mir.BasicBlock, len(blocks))
	for i := range replacements {
		replacements[i] = mir.BasicBlock(i)
	}
	kept := blocks[:0]
	keptUnreachable := mir.NoBlock
	deduplicated := false
	for orig := range blocks {
		if !reachable[orig] {
			continue
		}
		used := mir.BasicBlock(len(kept))
		if shouldDedup(&blocks[orig]) {
			if keptUnreachable == mir.NoBlock {
				keptUnreachable = used
			}
			if keptUnreachable != used {
				replacements[orig] = keptUnreachable
				deduplicated = true
				continue
			}
		}
		replacements[orig] = used
		kept = append(kept, blocks[orig])
	}
	clear(blocks[len(kept):])

	// A deduplicated unreachable block can no longer be attributed to a
	// particular source location.
	if deduplicated {
		kept[keptUnreachable].Terminator.SourceInfo = mir.OutermostSourceInfo(base.Span{})
	}
	for i := range kept {
		mir.SuccessorsMut(kept[i].Term(), func(t *mir.BasicBlock) { *t = replacements[*t] })
	}
	body.BasicBlocks.SetBlocks(kept)
}

// simplifyLocals removes unused locals and their definitions and renumbers
// the remaining locals (rustc SimplifyLocals::run_pass).
func simplifyLocals(_ *middle.Ctxt, body *mir.Body) {
	used := newUsedLocals(body)
	removeUnusedDefinitionsHelper(used, body)
	m, removed := makeLocalMap(body, used)
	if removed {
		mir.WalkBodyMutPreservesCfg(&localUpdater{m: m}, body)
	}
}

// removeUnusedDefinitions removes the assignments, discriminant writes and
// storage markers of locals that are never used (rustc
// remove_unused_definitions).
func removeUnusedDefinitions(body *mir.Body) {
	removeUnusedDefinitionsHelper(newUsedLocals(body), body)
}

// makeLocalMap compacts body's local declarations to the used locals and
// returns the old-to-new mapping (NoLocal for removed locals) and whether
// any local was removed.
func makeLocalMap(body *mir.Body, used *usedLocals) ([]mir.Local, bool) {
	decls := body.LocalDecls
	m := make([]mir.Local, len(decls))
	next := mir.Local(0)
	for alive := range decls {
		l := mir.Local(alive)
		if !used.isUsed(l) {
			m[l] = mir.NoLocal
			continue
		}
		m[l] = next
		if l != next {
			decls[l], decls[next] = decls[next], decls[l]
		}
		next++
	}
	removed := int(next) != len(decls)
	clear(decls[next:])
	body.LocalDecls = decls[:next]
	return m, removed
}

// usedLocals counts the uses of each local (rustc UsedLocals). The return
// place, the arguments and locals in var debuginfo are always used.
type usedLocals struct {
	mir.VisitorBase
	increment  bool
	useCount   []uint32
	alwaysUsed []bool
}

func newUsedLocals(body *mir.Body) *usedLocals {
	n := len(body.LocalDecls)
	u := &usedLocals{increment: true, useCount: make([]uint32, n), alwaysUsed: debuginfoLocals(body)}
	u.alwaysUsed[mir.ReturnPlace] = true
	for _, a := range body.Args() {
		u.alwaysUsed[a] = true
	}
	mir.WalkBody(u, body)
	return u
}

// debuginfoLocals returns the locals that appear in var debuginfo (rustc
// rustc_mir_dataflow::debuginfo::debuginfo_locals).
func debuginfoLocals(body *mir.Body) []bool {
	set := make([]bool, len(body.LocalDecls))
	for i := range body.VarDebugInfo {
		d := &body.VarDebugInfo[i]
		if d.Const != nil {
			continue
		}
		set[d.Place.Local] = true
		for _, e := range d.Place.Projection.Slice() {
			if e.Kind == mir.ProjIndex {
				set[e.Local] = true
			}
		}
	}
	return set
}

func (u *usedLocals) isUsed(l mir.Local) bool { return u.alwaysUsed[l] || u.useCount[l] != 0 }

// statementRemoved updates the use counts for the removal of s.
func (u *usedLocals) statementRemoved(s *mir.Statement) {
	u.increment = false
	mir.WalkStatement(u, s, mir.StartLocation)
}

// visitLhs visits the destination of a definition: an indirect place is a
// use; otherwise only the locals of Index projections are counted.
func (u *usedLocals) visitLhs(place *mir.Place, loc mir.Location) {
	if place.IsIndirect() {
		u.VisitPlace(place, mir.CtxStore, loc)
		return
	}
	for _, e := range place.Projection.Slice() {
		if e.Kind == mir.ProjIndex {
			u.VisitLocal(e.Local, mir.CtxCopy, loc)
		}
	}
}

func (u *usedLocals) VisitStatement(s *mir.Statement, loc mir.Location) {
	switch s.Kind {
	case mir.StmtIntrinsic:
		mir.SuperStatement(u, s, loc)
	case mir.StmtConstEvalCounter, mir.StmtNop, mir.StmtStorageLive, mir.StmtStorageDead:
	case mir.StmtAssign:
		if mir.IsSafeToRemove(s.Rvalue) {
			u.visitLhs(&s.Place, loc)
			u.VisitRvalue(s.Rvalue, loc)
		} else {
			mir.SuperStatement(u, s, loc)
		}
	case mir.StmtSetDiscriminant:
		u.visitLhs(&s.Place, loc)
	}
}

func (u *usedLocals) VisitLocal(l mir.Local, ctx mir.PlaceContext, _ mir.Location) {
	if !ctx.IsUse() {
		return
	}
	if u.increment {
		u.useCount[l]++
		return
	}
	if u.useCount[l] == 0 {
		base.Bugf("SimplifyLocals: use count of %v underflows", l)
	}
	u.useCount[l]--
}

// removeUnusedDefinitionsHelper removes definitions of unused locals until
// a fixed point, updating used. A local may become unused during a sweep,
// so the loop must reach a fixed point for correctness.
func removeUnusedDefinitionsHelper(used *usedLocals, body *mir.Body) {
	for modified := true; modified; {
		modified = false
		blocks := body.BasicBlocks.All()
		for i := range blocks {
			d := &blocks[i]
			for j := range d.Statements {
				s := &d.Statements[j]
				var keep bool
				switch s.Kind {
				case mir.StmtStorageLive, mir.StmtStorageDead:
					keep = used.isUsed(s.Local)
				case mir.StmtAssign, mir.StmtSetDiscriminant:
					keep = used.isUsed(s.Place.Local)
				default:
					continue
				}
				if keep {
					continue
				}
				modified = true
				used.statementRemoved(s)
				s.MakeNop()
			}
			stripNops(d)
		}
	}
}

// localUpdater renumbers locals through m (rustc LocalUpdater).
type localUpdater struct {
	mir.MutVisitorBase
	m []mir.Local
}

func (u *localUpdater) VisitLocal(l *mir.Local, _ mir.PlaceContext, _ mir.Location) {
	n := u.m[*l]
	if n == mir.NoLocal {
		base.Bugf("SimplifyLocals: removed local %v still referenced", *l)
	}
	*l = n
}

// usedInStmtLocals is the set of locals used (not just storage-marked or
// named in debuginfo) anywhere in a body (rustc UsedInStmtLocals).
type usedInStmtLocals struct {
	mir.VisitorBase
	locals []bool
}

func newUsedInStmtLocals(body *mir.Body) *usedInStmtLocals {
	u := &usedInStmtLocals{locals: make([]bool, len(body.LocalDecls))}
	mir.WalkBody(u, body)
	return u
}

func (u *usedInStmtLocals) VisitLocal(l mir.Local, ctx mir.PlaceContext, _ mir.Location) {
	if ctx.IsUse() {
		u.locals[l] = true
	}
}

// removeUnusedStorageAnnotations turns the storage markers of unused
// locals into nops.
func (u *usedInStmtLocals) removeUnusedStorageAnnotations(body *mir.Body) {
	blocks := body.BasicBlocks.All()
	for i := range blocks {
		stmts := blocks[i].Statements
		for j := range stmts {
			s := &stmts[j]
			if (s.Kind == mir.StmtStorageLive || s.Kind == mir.StmtStorageDead) && !u.locals[s.Local] {
				s.MakeNop()
			}
		}
	}
}
