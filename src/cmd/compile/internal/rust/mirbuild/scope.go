package mirbuild

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/thir"
)

// Scopes and drops (port of rustc_mir_build/src/builder/scope.rs). See the
// rustc module documentation for the SEME-region model; the
// lint-only DropKind::ForLint (backwards_incompatible drops) does not
// exist here because it only emits BackwardIncompatibleDropHint
// statements, which are not part of the gorustc MIR model.

// scopes is rustc's Scopes.
type scopes struct {
	scopes          []scope
	breakableScopes []breakableScope
	// constContinuableScopes are the enclosing `#[loop_match]` scopes
	// that `#[const_continue]` can jump into.
	constContinuableScopes []constContinuableScope
	// ifThenScopes is the stack of if-then scopes; the innermost is the
	// current one (rustc keeps one and restores the previous by hand).
	ifThenScopes   []ifThenScope
	unwindDrops    dropTree
	coroutineDrops dropTree
}

// scope is one entry of the scope stack (rustc Scope).
type scope struct {
	sourceScope mir.SourceScope
	regionScope thir.Scope
	drops       []dropData
	movedLocals []mir.Local
	// cachedUnwindBlock / cachedCoroutineDropBlock are noDrop when absent.
	cachedUnwindBlock        dropIdx
	cachedCoroutineDropBlock dropIdx
}

type dropKind uint8

const (
	dropValue dropKind = iota
	dropStorage
)

type dropData struct {
	sourceInfo mir.SourceInfo
	local      mir.Local
	kind       dropKind
}

type breakableScope struct {
	regionScope      thir.Scope
	breakDestination mir.Place
	breakDrops       dropTree
	continueDrops    *dropTree
	// spareContinue keeps a continue tree for reuse by the next loop in
	// this stack slot.
	spareContinue *dropTree
}

type ifThenScope struct {
	regionScope thir.Scope
	elseDrops   dropTree
}

// breakableTargetKind is rustc's BreakableTarget.
type breakableTargetKind uint8

const (
	targetContinue breakableTargetKind = iota
	targetBreak
	targetReturn
)

type breakableTarget struct {
	kind  breakableTargetKind
	scope thir.Scope
}

type dropIdx uint32

const (
	rootNode dropIdx = 0
	noDrop   dropIdx = ^dropIdx(0)
)

// dropTree is a tree of deferred drops (rustc DropTree).
type dropTree struct {
	dropNodes        []dropNode
	existingDropsMap map[dropNodeKey]dropIdx
	entryPoints      []dropEntry
}

type dropNode struct {
	data dropData
	next dropIdx
}

type dropNodeKey struct {
	next  dropIdx
	local mir.Local
}

type dropEntry struct {
	to   dropIdx
	from mir.BasicBlock
}

func newDropTree() dropTree {
	var t dropTree
	t.reset()
	return t
}

// reset empties t, keeping its storage.
func (t *dropTree) reset() {
	fake := dropData{sourceInfo: mir.OutermostSourceInfo(base.Span{}), local: mir.NoLocal, kind: dropStorage}
	t.dropNodes = append(t.dropNodes[:0], dropNode{data: fake, next: noDrop})
	if t.existingDropsMap == nil {
		t.existingDropsMap = map[dropNodeKey]dropIdx{}
	} else {
		clear(t.existingDropsMap)
	}
	t.entryPoints = t.entryPoints[:0]
}

func (s *scope) needsCleanup() bool {
	for _, d := range s.drops {
		if d.kind == dropValue {
			return true
		}
	}
	return false
}

func (s *scope) invalidateCache() {
	s.cachedUnwindBlock = noDrop
	s.cachedCoroutineDropBlock = noDrop
}

func (t *dropTree) addDrop(data dropData, next dropIdx) dropIdx {
	k := dropNodeKey{next, data.local}
	if i, ok := t.existingDropsMap[k]; ok {
		return i
	}
	t.dropNodes = append(t.dropNodes, dropNode{data, next})
	i := dropIdx(len(t.dropNodes) - 1)
	t.existingDropsMap[k] = i
	return i
}

func (t *dropTree) addEntryPoint(from mir.BasicBlock, to dropIdx) {
	t.entryPoints = append(t.entryPoints, dropEntry{to, from})
}

// dropTreeBuilder says how a drop tree creates blocks and links entry
// points (rustc DropTreeBuilder).
type dropTreeBuilder uint8

const (
	exitScopesBuilder dropTreeBuilder = iota
	coroutineDropBuilder
	unwindBuilder
)

func (k dropTreeBuilder) makeBlock(c *cfg) mir.BasicBlock {
	if k == unwindBuilder {
		return c.startNewCleanupBlock()
	}
	return c.startNewBlock()
}

func (k dropTreeBuilder) linkEntryPoint(c *cfg, from, to mir.BasicBlock) {
	term := c.terminator(from)
	switch k {
	case exitScopesBuilder:
		if _, ok := term.Kind.(*mir.UnwindResume); !ok {
			base.Bugf("mirbuild: unexpected dummy terminator kind %s", term.Kind.Name())
		}
		term.Kind = c.a.gotos.put(mir.Goto{Target: to})
	case coroutineDropBuilder:
		switch t := term.Kind.(type) {
		case *mir.Yield:
			t.Drop = to
		case *mir.Drop:
			t.Drop = to
		default:
			base.Bugf("mirbuild: cannot enter coroutine drop tree from %s", term.Kind.Name())
		}
	case unwindBuilder:
		switch t := term.Kind.(type) {
		case *mir.Drop:
			if bb, ok := t.Unwind.CleanupBlock(); ok {
				c.goTo(bb, term.SourceInfo, to)
			} else {
				t.Unwind = mir.UnwindActionCleanup(to)
			}
		case *mir.Call:
			t.Unwind = mir.UnwindActionCleanup(to)
		case *mir.Assert:
			t.Unwind = mir.UnwindActionCleanup(to)
		case *mir.InlineAsm:
			t.Unwind = mir.UnwindActionCleanup(to)
		case *mir.Goto:
			// A FalseUnwind of rustc: the unwind edge is borrowck-only.
		default:
			base.Bugf("mirbuild: cannot unwind from %s", term.Kind.Name())
		}
	}
}

func (t *dropTree) buildMir(c *cfg, k dropTreeBuilder, rootBlock mir.BasicBlock) []mir.BasicBlock {
	blocks := t.assignBlocks(c, k, rootBlock)
	t.linkBlocks(c, blocks)
	return blocks
}

func (t *dropTree) assignBlocks(c *cfg, k dropTreeBuilder, rootBlock mir.BasicBlock) []mir.BasicBlock {
	const (
		blockNone   = -2
		blockOwn    = -1
		blockShares = 0 // >= 0: index of the StorageDead drop shared with
	)
	n := len(t.dropNodes)
	blocks := slices.Grow(c.dropBlocks[:0], n)[:n]
	for i := range blocks {
		blocks[i] = mir.NoBlock
	}
	blocks[rootNode] = rootBlock
	needsBlock := slices.Grow(c.dropNeeds[:0], n)[:n]
	for i := range needsBlock {
		needsBlock[i] = blockNone
	}
	c.dropBlocks, c.dropNeeds = blocks, needsBlock
	if rootBlock != mir.NoBlock {
		needsBlock[rootNode] = blockOwn
	}
	slices.SortFunc(t.entryPoints, func(a, b dropEntry) int {
		if a.to != b.to {
			if a.to < b.to {
				return -1
			}
			return 1
		}
		if a.from < b.from {
			return -1
		} else if a.from > b.from {
			return 1
		}
		return 0
	})
	eps := t.entryPoints
	for i := n - 1; i >= 0; i-- {
		idx := dropIdx(i)
		node := &t.dropNodes[i]
		if len(eps) > 0 && eps[len(eps)-1].to == idx {
			if blocks[idx] == mir.NoBlock {
				blocks[idx] = k.makeBlock(c)
			}
			needsBlock[idx] = blockOwn
			for len(eps) > 0 && eps[len(eps)-1].to == idx {
				from := eps[len(eps)-1].from
				eps = eps[:len(eps)-1]
				k.linkEntryPoint(c, from, blocks[idx])
			}
		}
		switch nb := needsBlock[idx]; {
		case nb == blockNone:
			continue
		case nb == blockOwn:
			if blocks[idx] == mir.NoBlock {
				blocks[idx] = k.makeBlock(c)
			}
		default:
			blocks[idx] = blocks[nb]
		}
		if node.data.kind == dropValue {
			needsBlock[node.next] = blockOwn
		} else if idx != rootNode {
			switch needsBlock[node.next] {
			case blockNone:
				needsBlock[node.next] = i
			case blockOwn:
			default:
				needsBlock[node.next] = blockOwn
			}
		}
	}
	if len(eps) != 0 {
		base.Bugf("mirbuild: drop tree entry points left over")
	}
	t.entryPoints = eps
	return blocks
}

func (t *dropTree) linkBlocks(c *cfg, blocks []mir.BasicBlock) {
	for i := len(t.dropNodes) - 1; i >= 0; i-- {
		block := blocks[i]
		if block == mir.NoBlock {
			continue
		}
		node := &t.dropNodes[i]
		switch {
		case node.data.kind == dropValue:
			c.terminate(block, node.data.sourceInfo, c.a.drops.put(mir.Drop{
				Place:  mir.PlaceFromLocal(node.data.local),
				Target: blocks[node.next],
				Unwind: mir.UnwindActionTerminate(mir.TerminateInCleanup),
				Drop:   mir.NoBlock,
			}))
		case i == int(rootNode):
		default:
			c.push(block, mir.NewStorageDead(node.data.sourceInfo, node.data.local))
			if target := blocks[node.next]; target != block {
				si := node.data.sourceInfo
				si.Span = base.Span{}
				c.goTo(block, si, target)
			}
		}
	}
}

// reset empties s for the next body, keeping all storage.
func (s *scopes) reset() {
	s.scopes = s.scopes[:0]
	s.breakableScopes = s.breakableScopes[:0]
	s.constContinuableScopes = s.constContinuableScopes[:0]
	s.ifThenScopes = s.ifThenScopes[:0]
	s.unwindDrops.reset()
	s.coroutineDrops.reset()
}

// pushScope pushes a scope, reusing the drop lists of the stack slot.
func (s *scopes) pushScope(rs thir.Scope, vis mir.SourceScope) {
	n := len(s.scopes)
	var drops []dropData
	var moved []mir.Local
	if n < cap(s.scopes) {
		old := &s.scopes[:n+1][n]
		drops, moved = old.drops[:0], old.movedLocals[:0]
	}
	s.scopes = append(s.scopes, scope{sourceScope: vis, regionScope: rs, drops: drops, movedLocals: moved, cachedUnwindBlock: noDrop, cachedCoroutineDropBlock: noDrop})
}

func (s *scopes) popScope(rs thir.Scope) {
	top := s.scopes[len(s.scopes)-1]
	if top.regionScope != rs {
		base.Bugf("mirbuild: popping scope %v, top is %v", rs, top.regionScope)
	}
	s.scopes = s.scopes[:len(s.scopes)-1]
}

func (s *scopes) stackIndex(rs thir.Scope) int {
	for i := len(s.scopes) - 1; i >= 0; i-- {
		if s.scopes[i].regionScope == rs {
			return i
		}
	}
	base.Bugf("mirbuild: region scope %v does not enclose", rs)
	return 0
}

func (s *scopes) topmost() thir.Scope {
	if len(s.scopes) == 0 {
		base.Bugf("mirbuild: topmost scope: no scopes present")
	}
	return s.scopes[len(s.scopes)-1].regionScope
}

// inBreakableScope starts a scope that `break`, `continue` and `return`
// can target (rustc in_breakable_scope). f returns the normal exit block
// and whether there is one.
func (b *Builder) inBreakableScope(loopBlock mir.BasicBlock, dest mir.Place, span base.Span, f func() (mir.BasicBlock, bool)) mir.BasicBlock {
	rs := b.scopes.topmost()
	// Reuse the drop trees of the stack slot.
	n := len(b.scopes.breakableScopes)
	var bs breakableScope
	var spareContinue *dropTree
	if n < cap(b.scopes.breakableScopes) {
		old := &b.scopes.breakableScopes[:n+1][n]
		bs.breakDrops = old.breakDrops
		spareContinue = old.continueDrops
		if spareContinue == nil {
			spareContinue = old.spareContinue
		}
	}
	bs.regionScope, bs.breakDestination = rs, dest
	bs.breakDrops.reset()
	if loopBlock != mir.NoBlock {
		if spareContinue == nil {
			spareContinue = &dropTree{}
		}
		spareContinue.reset()
		bs.continueDrops = spareContinue
	} else {
		bs.spareContinue = spareContinue
	}
	b.scopes.breakableScopes = append(b.scopes.breakableScopes, bs)
	normal, hasNormal := f()
	n = len(b.scopes.breakableScopes) - 1
	bs = b.scopes.breakableScopes[n]
	b.scopes.breakableScopes = b.scopes.breakableScopes[:n]
	if bs.regionScope != rs {
		base.Bugf("mirbuild: breakable scope mismatch")
	}
	breakBlock, hasBreak := b.buildExitTree(&bs.breakDrops, rs, span, mir.NoBlock)
	if bs.continueDrops != nil {
		b.buildExitTree(bs.continueDrops, rs, span, loopBlock)
	}
	switch {
	case hasNormal && !hasBreak:
		return normal
	case !hasNormal && hasBreak:
		return breakBlock
	case !hasNormal && !hasBreak:
		return b.cfg.startNewBlock()
	}
	target := b.cfg.startNewBlock()
	si := b.sourceInfo(span)
	b.cfg.goTo(normal, si, target)
	b.cfg.goTo(breakBlock, si, target)
	return target
}

// inIfThenScope tracks the drops of the else paths of an `if` condition or
// match guard (rustc in_if_then_scope).
func (b *Builder) inIfThenScope(rs thir.Scope, span base.Span, f func() mir.BasicBlock) (trueBlock, falseBlock mir.BasicBlock) {
	st := &b.scopes.ifThenScopes
	n := len(*st)
	var its ifThenScope
	if n < cap(*st) {
		its.elseDrops = (*st)[:n+1][n].elseDrops
	}
	its.regionScope = rs
	its.elseDrops.reset()
	*st = append(*st, its)
	trueBlock = f()
	its = (*st)[n]
	*st = (*st)[:n]
	if its.regionScope != rs {
		base.Bugf("mirbuild: if-then scope mismatch")
	}
	fb, ok := b.buildExitTree(&its.elseDrops, rs, span, mir.NoBlock)
	if !ok {
		fb = b.cfg.startNewBlock()
	}
	return trueBlock, fb
}

// inScope pushes rs, builds f in it and pops it (rustc in_scope). An
// explicit lint level opens a source scope where the node's lint root
// differs from the current one.
func (b *Builder) inScope(rs thir.Scope, si mir.SourceInfo, ll lintLevel, f func() mir.BasicBlock) mir.BasicBlock {
	sourceScope := b.sourceScope
	if ll.explicit {
		b.maybeNewSourceScope(si.Span, ll.hirId, b.sourceScopeLintRoots[sourceScope])
	}
	b.pushScope(rs)
	block := f()
	block = b.popScope(rs, block)
	b.sourceScope = sourceScope
	return block
}

// optInScope runs f in scope rs if ok, else in the current scope.
func (b *Builder) optInScope(rs thir.Scope, si mir.SourceInfo, ok bool, f func() mir.BasicBlock) mir.BasicBlock {
	if ok {
		return b.inScope(rs, si, inherited, f)
	}
	return f()
}

func (b *Builder) pushScope(rs thir.Scope) { b.scopes.pushScope(rs, b.sourceScope) }

// popScope pops rs, adding its drops to the end of block.
func (b *Builder) popScope(rs thir.Scope, block mir.BasicBlock) mir.BasicBlock {
	block = b.leaveTopScope(block)
	b.scopes.popScope(rs)
	return block
}

// breakScope sets up the drops for breaking from block to target (rustc
// break_scope).
func (b *Builder) breakScope(block mir.BasicBlock, value thir.ExprId, hasValue bool, target breakableTarget, si mir.SourceInfo) mir.BasicBlock {
	findScope := func(s thir.Scope) int {
		for i := len(b.scopes.breakableScopes) - 1; i >= 0; i-- {
			if b.scopes.breakableScopes[i].regionScope == s {
				return i
			}
		}
		base.Bugf("mirbuild: no enclosing breakable scope found")
		return 0
	}
	var breakIndex int
	var dest mir.Place
	hasDest := true
	switch target.kind {
	case targetReturn:
		if b.scopes.breakableScopes[0].breakDestination != mir.ReturnPlaceP {
			base.Bugf("mirbuild: `return` in item with no return scope")
		}
		breakIndex, dest = 0, mir.ReturnPlaceP
	case targetBreak:
		breakIndex = findScope(target.scope)
		dest = b.scopes.breakableScopes[breakIndex].breakDestination
	case targetContinue:
		breakIndex = findScope(target.scope)
		hasDest = false
	}
	switch {
	case hasDest && hasValue:
		b.blockContext.push(blockFrame{kind: frameSubExpr})
		block = b.exprIntoDest(dest, block, value)
		b.blockContext.pop()
	case hasDest:
		b.cfg.pushAssignUnit(block, si, dest)
	case hasValue:
		base.Bugf("mirbuild: `return`, `become` and `break` with value must have a destination")
	}
	rs := b.scopes.breakableScopes[breakIndex].regionScope
	stackIndex := b.scopes.stackIndex(rs)
	var drops *dropTree
	if hasDest {
		drops = &b.scopes.breakableScopes[breakIndex].breakDrops
	} else {
		drops = b.scopes.breakableScopes[breakIndex].continueDrops
		if drops == nil {
			base.Bugf("mirbuild: unlabelled `continue` within labelled block")
		}
	}
	idx := rootNode
	for _, sc := range b.scopes.scopes[stackIndex+1:] {
		for _, d := range sc.drops {
			idx = drops.addDrop(d, idx)
		}
	}
	drops.addEntryPoint(block, idx)
	// A dummy terminator, replaced by a Goto when the exit tree is built.
	b.cfg.terminate(block, si, &mir.UnwindResume{})
	return b.cfg.startNewBlock()
}

// breakFromIfThenScope breaks out of the enclosing if-then scope because a
// condition is false (rustc break_from_if_then_scope).
func (b *Builder) breakFromIfThenScope(block mir.BasicBlock, si mir.SourceInfo) {
	if len(b.scopes.ifThenScopes) == 0 {
		base.Bugf("mirbuild: no if-then scope found")
	}
	its := &b.scopes.ifThenScopes[len(b.scopes.ifThenScopes)-1]
	stackIndex := b.scopes.stackIndex(its.regionScope)
	idx := rootNode
	for _, sc := range b.scopes.scopes[stackIndex+1:] {
		for _, d := range sc.drops {
			idx = its.elseDrops.addDrop(d, idx)
		}
	}
	its.elseDrops.addEntryPoint(block, idx)
	b.cfg.terminate(block, si, &mir.UnwindResume{})
}

// breakForTailCall emits the drops of every scope before a `become`
// (rustc break_for_tail_call).
func (b *Builder) breakForTailCall(block mir.BasicBlock, args []mir.Spanned[mir.Operand], si mir.SourceInfo) mir.BasicBlock {
	var argDrops []dropData
	for i := len(args) - 1; i >= 0; i-- {
		switch op := args[i].Node; op.Kind {
		case mir.OpCopy:
			base.Bugf("mirbuild: copy op in tail call args")
		case mir.OpMove:
			l, ok := op.Place.AsLocal()
			if !ok {
				base.Bugf("mirbuild: projection in tail call args")
			}
			if b.needsDrop(b.localDecls[l].Ty) {
				argDrops = append(argDrops, dropData{sourceInfo: si, local: l, kind: dropValue})
			}
		}
	}
	n := len(b.scopes.scopes)
	unwindTo := b.divergeCleanupTarget(b.scopes.scopes[n-2].regionScope)
	ud := &b.scopes.unwindDrops
	for j := n - 2; j >= 1; j-- {
		sc := &b.scopes.scopes[j]
		for k := len(sc.drops) - 1; k >= 0; k-- {
			d := sc.drops[k]
			if !b.needsDrop(b.localDecls[d.local].Ty) {
				continue
			}
			switch d.kind {
			case dropValue:
				unwindTo = ud.dropNodes[unwindTo].next
				entry := unwindTo
				for _, ad := range argDrops {
					entry = ud.addDrop(ad, entry)
				}
				ud.addEntryPoint(block, entry)
				next := b.cfg.startNewBlock()
				b.cfg.terminate(block, d.sourceInfo, b.cfg.a.drops.put(mir.Drop{Place: mir.PlaceFromLocal(d.local), Target: next, Unwind: mir.UnwindActionContinue, Drop: mir.NoBlock}))
				block = next
			case dropStorage:
				b.cfg.push(block, mir.NewStorageDead(d.sourceInfo, d.local))
			}
		}
	}
	return block
}

// isAsyncDrop reports whether local is dropped asynchronously in a
// coroutine (rustc is_async_drop_impl): AsyncDrop types, coroutines, and
// types whose drop glue needs an async drop.
func (b *Builder) isAsyncDrop(local mir.Local) bool {
	t := b.localDecls[local].Ty
	if b.tcx.IsAsyncDrop(b.typingEnv, t) || t.IsCoroutine() {
		return true
	}
	return b.tcx.NeedsAsyncDrop(b.typingEnv, t)
}

func (b *Builder) leaveTopScope(block mir.BasicBlock) mir.BasicBlock {
	sc := &b.scopes.scopes[len(b.scopes.scopes)-1]
	needsCleanup := sc.needsCleanup()
	isCoroutine := b.coroutine != nil
	unwindTo := noDrop
	if needsCleanup {
		unwindTo = b.divergeCleanup()
	}
	sc = &b.scopes.scopes[len(b.scopes.scopes)-1]
	droplineTo := noDrop
	if isCoroutine {
		for _, d := range sc.drops {
			if d.kind == dropValue && b.isAsyncDrop(d.local) {
				droplineTo = b.divergeDropline()
				break
			}
		}
	}
	sc = &b.scopes.scopes[len(b.scopes.scopes)-1]
	return buildScopeDrops(&b.cfg, &b.scopes.unwindDrops, &b.scopes.coroutineDrops, sc, block, unwindTo, droplineTo, isCoroutine && needsCleanup, b.argCount, b.isAsyncDrop)
}

// newSourceScope creates a source scope nested in the current one.
func (b *Builder) newSourceScope(span base.Span, ll lintLevel) mir.SourceScope {
	parent := b.sourceScope
	root := b.sourceScopeLintRoots[parent]
	if ll.explicit {
		root = ll.hirId
	}
	b.sourceScopes = append(b.sourceScopes, mir.SourceScopeData{
		Span: span, ParentScope: parent, InlinedParentScope: mir.NoSourceScope,
	})
	b.sourceScopeLintRoots = append(b.sourceScopeLintRoots, root)
	return mir.SourceScope(len(b.sourceScopes) - 1)
}

// maybeNewSourceScope opens a source scope if the lint roots of currentId
// and parentId differ (rustc maybe_new_source_scope).
func (b *Builder) maybeNewSourceScope(span base.Span, currentId, parentId hir.HirId) {
	currentRoot := b.maybeLintLevelRootBounded(currentId)
	parentRoot := parentId
	if parentId != b.hirId {
		parentRoot = b.maybeLintLevelRootBounded(parentId)
	}
	if currentRoot != parentRoot {
		b.sourceScope = b.newSourceScope(span, explicitLint(currentRoot))
	}
}

// maybeLintLevelRootBounded walks up from origId to the body owner and
// returns the first node with a lint-level attribute, or the body owner
// (rustc maybe_lint_level_root_bounded).
func (b *Builder) maybeLintLevelRootBounded(origId hir.HirId) hir.HirId {
	if origId.Owner != b.hirId.Owner {
		base.Bugf("mirbuild: lint root of %v outside owner %v", origId, b.hirId)
	}
	id := origId
	for id != b.hirId {
		if hasLintLevelAttr(b.tcx.HirAttrs(id)) {
			return id
		}
		next := b.tcx.ParentHirId(id)
		if next == id {
			base.Bugf("mirbuild: lint traversal reached the root of the crate")
		}
		id = next
		if int(id.Local) < len(b.lintLevelRootsCache) && b.lintLevelRootsCache[id.Local] {
			break
		}
	}
	if int(origId.Local) >= len(b.lintLevelRootsCache) {
		b.lintLevelRootsCache = append(b.lintLevelRootsCache, make([]bool, int(origId.Local)+1-len(b.lintLevelRootsCache))...)
	}
	b.lintLevelRootsCache[origId.Local] = true
	return b.hirId
}

// hasLintLevelAttr reports whether attrs contain a lint-level attribute
// naming at least one lint (rustc's AttributeKind::LintCheck, which is only
// produced for a non-empty lint list).
func hasLintLevelAttr(attrs []*syntax.Attribute) bool {
	for _, a := range attrs {
		if !a.HasAnyName("allow", "warn", "deny", "forbid", "expect") {
			continue
		}
		list, ok := a.MetaItemList()
		if !ok {
			continue
		}
		for _, m := range list {
			if m.Item != nil && !m.Item.HasName("reason") {
				return true
			}
		}
	}
	return false
}

func (b *Builder) sourceInfo(span base.Span) mir.SourceInfo {
	return mir.SourceInfo{Span: span, Scope: b.sourceScope}
}

// localScope returns the scope operands live until (rustc local_scope).
func (b *Builder) localScope() thir.Scope { return b.scopes.topmost() }

func (b *Builder) localTempLifetime() tempLifetime { return tempLifetime{b.localScope(), true} }

func (b *Builder) scheduleDrop(span base.Span, rs thir.Scope, local mir.Local, kind dropKind) {
	invalidate := kind == dropValue || b.coroutine != nil
	for i := len(b.scopes.scopes) - 1; i >= 0; i-- {
		sc := &b.scopes.scopes[i]
		if invalidate {
			sc.invalidateCache()
		}
		if sc.regionScope == rs {
			sp := b.tcx.ScopeSpan(rs, b.regionScopeTree)
			end := sp
			if end.Hi > end.Lo {
				end.Lo = end.Hi - 1
			}
			sc.drops = append(sc.drops, dropData{sourceInfo: mir.SourceInfo{Span: end, Scope: sc.sourceScope}, local: local, kind: kind})
			return
		}
	}
	base.Bugf("mirbuild: region scope %v not in scope to drop %v", rs, local)
}

// scheduleDropStorage schedules StorageDead of local at the exit of rs.
func (b *Builder) scheduleDropStorage(span base.Span, rs thir.Scope, local mir.Local) {
	if int(local) <= b.argCount {
		base.Bugf("mirbuild: schedule_drop called with body argument %v", local)
	}
	b.scheduleDrop(span, rs, local, dropStorage)
}

// scheduleDropValue schedules a drop of local at the exit of rs if its
// type needs dropping.
func (b *Builder) scheduleDropValue(span base.Span, rs thir.Scope, local mir.Local) {
	if !b.needsDrop(b.localDecls[local].Ty) {
		return
	}
	b.scheduleDrop(span, rs, local, dropValue)
}

// recordOperandsMoved suppresses the non-unwind drops of locals moved into
// a call (rustc record_operands_moved).
func (b *Builder) recordOperandsMoved(ops []mir.Spanned[mir.Operand]) {
	ls := b.localScope()
	sc := &b.scopes.scopes[len(b.scopes.scopes)-1]
	if sc.regionScope != ls {
		base.Bugf("mirbuild: local scope is not the topmost scope")
	}
	for _, op := range ops {
		if op.Node.Kind != mir.OpMove {
			continue
		}
		l, ok := op.Node.Place.AsLocal()
		if !ok {
			continue
		}
		for _, d := range sc.drops {
			if d.local == l && d.kind == dropValue {
				sc.movedLocals = append(sc.movedLocals, l)
				break
			}
		}
	}
}

func (b *Builder) divergeCleanup() dropIdx { return b.divergeCleanupTarget(b.scopes.topmost()) }

func (b *Builder) divergeCleanupTarget(target thir.Scope) dropIdx {
	t := b.scopes.stackIndex(target)
	uncached, cached := 0, rootNode
	for i := t; i >= 0; i-- {
		if c := b.scopes.scopes[i].cachedUnwindBlock; c != noDrop {
			uncached, cached = i+1, c
			break
		}
	}
	if uncached > t {
		return cached
	}
	isCoroutine := b.coroutine != nil
	for i := uncached; i <= t; i++ {
		sc := &b.scopes.scopes[i]
		for _, d := range sc.drops {
			if isCoroutine || d.kind == dropValue {
				cached = b.scopes.unwindDrops.addDrop(d, cached)
			}
		}
		sc.cachedUnwindBlock = cached
	}
	return cached
}

// divergeFrom prepares the cleanup path of a terminator that can unwind
// (rustc diverge_from).
func (b *Builder) divergeFrom(start mir.BasicBlock) {
	next := b.divergeCleanup()
	b.scopes.unwindDrops.addEntryPoint(start, next)
}

func (b *Builder) divergeDropline() dropIdx { return b.divergeDroplineTarget(b.scopes.topmost()) }

func (b *Builder) divergeDroplineTarget(target thir.Scope) dropIdx {
	t := b.scopes.stackIndex(target)
	uncached, cached := 0, rootNode
	for i := t; i >= 0; i-- {
		if c := b.scopes.scopes[i].cachedCoroutineDropBlock; c != noDrop {
			uncached, cached = i+1, c
			break
		}
	}
	if uncached > t {
		return cached
	}
	for i := uncached; i <= t; i++ {
		sc := &b.scopes.scopes[i]
		for _, d := range sc.drops {
			cached = b.scopes.coroutineDrops.addDrop(d, cached)
		}
		sc.cachedCoroutineDropBlock = cached
	}
	return cached
}

// coroutineDropCleanup sets up the drops for dropping a coroutine
// suspended at the Yield ending yieldBlock.
func (b *Builder) coroutineDropCleanup(yieldBlock mir.BasicBlock) {
	d := b.divergeDropline()
	b.scopes.coroutineDrops.addEntryPoint(yieldBlock, d)
}

// buildDropAndReplace drops place and assigns value to it (rustc
// build_drop_and_replace).
func (b *Builder) buildDropAndReplace(block mir.BasicBlock, span base.Span, place mir.Place, value mir.Rvalue) mir.BasicBlock {
	si := b.sourceInfo(span)
	assign := b.cfg.startNewBlock()
	b.cfg.pushAssign(assign, si, place, value)
	assignUnwind := b.cfg.startNewCleanupBlock()
	b.cfg.pushAssign(assignUnwind, si, place, mir.CloneRvalue(value))
	b.cfg.terminate(block, si, b.cfg.a.drops.put(mir.Drop{Place: place, Target: assign, Unwind: mir.UnwindActionCleanup(assignUnwind), Replace: true, Drop: mir.NoBlock}))
	b.divergeFrom(block)
	return assign
}

// assert emits an Assert terminator and returns the success block.
func (b *Builder) assert(block mir.BasicBlock, cond mir.Operand, expected bool, msg *mir.AssertKind, span base.Span) mir.BasicBlock {
	si := b.sourceInfo(span)
	success := b.cfg.startNewBlock()
	b.cfg.terminate(block, si, b.cfg.a.asserts.put(mir.Assert{Cond: cond, Expected: expected, Msg: msg, Target: success, Unwind: mir.UnwindActionContinue}))
	b.divergeFrom(block)
	return success
}

// clearMatchArmAndGuardScopes unschedules the drops of the top two scopes
// (the arm scope rs and its guard scope).
func (b *Builder) clearMatchArmAndGuardScopes(rs thir.Scope) {
	n := len(b.scopes.scopes)
	if n < 2 {
		base.Bugf("mirbuild: matches with guards should introduce separate scopes")
	}
	arm, guard := &b.scopes.scopes[n-2], &b.scopes.scopes[n-1]
	if arm.regionScope != rs || guard.regionScope.Data.Kind != thir.ScopeMatchGuard || guard.regionScope.LocalId != rs.LocalId {
		base.Bugf("mirbuild: unexpected arm/guard scopes")
	}
	arm.drops = arm.drops[:0]
	arm.invalidateCache()
	guard.drops = guard.drops[:0]
	guard.invalidateCache()
}

// buildScopeDrops emits the drops of sc at the end of block (rustc
// build_scope_drops; coroutine async drops are not supported).
func buildScopeDrops(c *cfg, unwindDrops, coroutineDrops *dropTree, sc *scope, block mir.BasicBlock, unwindTo, droplineTo dropIdx, storageDeadOnUnwind bool, argCount int, isAsyncDrop func(mir.Local) bool) mir.BasicBlock {
	for i := len(sc.drops) - 1; i >= 0; i-- {
		d := sc.drops[i]
		switch d.kind {
		case dropValue:
			unwindTo = unwindDrops.dropNodes[unwindTo].next
			if droplineTo != noDrop {
				droplineTo = coroutineDrops.dropNodes[droplineTo].next
			}
			if slices.Contains(sc.movedLocals, d.local) {
				continue
			}
			unwindDrops.addEntryPoint(block, unwindTo)
			if droplineTo != noDrop && isAsyncDrop(d.local) {
				coroutineDrops.addEntryPoint(block, droplineTo)
			}
			next := c.startNewBlock()
			c.terminate(block, d.sourceInfo, c.a.drops.put(mir.Drop{Place: mir.PlaceFromLocal(d.local), Target: next, Unwind: mir.UnwindActionContinue, Drop: mir.NoBlock}))
			block = next
		case dropStorage:
			if storageDeadOnUnwind {
				unwindTo = unwindDrops.dropNodes[unwindTo].next
			}
			if droplineTo != noDrop {
				droplineTo = coroutineDrops.dropNodes[droplineTo].next
			}
			if int(d.local) <= argCount {
				base.Bugf("mirbuild: StorageDead of argument %v", d.local)
			}
			c.push(block, mir.NewStorageDead(d.sourceInfo, d.local))
		}
	}
	return block
}

// buildExitTree lowers the drop tree of a breakable scope, if-then scope
// or loop continue path (rustc build_exit_tree).
func (b *Builder) buildExitTree(drops *dropTree, elseScope thir.Scope, span base.Span, continueBlock mir.BasicBlock) (mir.BasicBlock, bool) {
	blocks := drops.buildMir(&b.cfg, exitScopesBuilder, continueBlock)
	isCoroutine := b.coroutine != nil
	hasValue := false
	for i := range drops.dropNodes {
		if drops.dropNodes[i].data.kind == dropValue {
			hasValue = true
			break
		}
	}
	if hasValue {
		unwindTarget := b.divergeCleanupTarget(elseScope)
		unwindIndices := append(b.cfg.dropIdxs[:0], unwindTarget)
		for i := 1; i < len(drops.dropNodes); i++ {
			node := drops.dropNodes[i]
			switch node.data.kind {
			case dropStorage:
				if isCoroutine {
					unwindIndices = append(unwindIndices, b.scopes.unwindDrops.addDrop(node.data, unwindIndices[node.next]))
				} else {
					unwindIndices = append(unwindIndices, unwindIndices[node.next])
				}
			case dropValue:
				ud := b.scopes.unwindDrops.addDrop(node.data, unwindIndices[node.next])
				b.scopes.unwindDrops.addEntryPoint(blocks[i], unwindIndices[node.next])
				unwindIndices = append(unwindIndices, ud)
			}
		}
		b.cfg.dropIdxs = unwindIndices[:0]
	}
	hasAsync := false
	if isCoroutine {
		for i := range drops.dropNodes {
			if d := drops.dropNodes[i].data; d.kind == dropValue && b.isAsyncDrop(d.local) {
				hasAsync = true
				break
			}
		}
	}
	if hasAsync {
		droplineIndices := []dropIdx{b.divergeDroplineTarget(elseScope)}
		for i := 1; i < len(drops.dropNodes); i++ {
			node := drops.dropNodes[i]
			cd := b.scopes.coroutineDrops.addDrop(node.data, droplineIndices[node.next])
			if node.data.kind == dropValue && b.isAsyncDrop(node.data.local) {
				b.scopes.coroutineDrops.addEntryPoint(blocks[i], droplineIndices[node.next])
			}
			droplineIndices = append(droplineIndices, cd)
		}
	}
	if blocks[rootNode] == mir.NoBlock {
		return 0, false
	}
	return blocks[rootNode], true
}

// buildDropTrees builds the unwind and coroutine drop trees.
func (b *Builder) buildDropTrees() {
	if b.coroutine != nil {
		b.buildCoroutineDropTrees()
		return
	}
	resume := mir.NoBlock
	buildUnwindTree(&b.cfg, &b.scopes.unwindDrops, b.fnSpan, &resume)
}

func (b *Builder) buildCoroutineDropTrees() {
	drops := &b.scopes.coroutineDrops
	// Cloned: building the unwind tree below reuses the scratch.
	blocks := slices.Clone(drops.buildMir(&b.cfg, coroutineDropBuilder, mir.NoBlock))
	if root := blocks[rootNode]; root != mir.NoBlock {
		b.cfg.terminate(root, mir.OutermostSourceInfo(b.fnSpan), &mir.CoroutineDrop{})
	}
	resume := mir.NoBlock
	buildUnwindTree(&b.cfg, &b.scopes.unwindDrops, b.fnSpan, &resume)
	for i := range drops.dropNodes {
		node := &drops.dropNodes[i]
		if node.data.kind == dropValue && blocks[i] != mir.NoBlock {
			drops.entryPoints = append(drops.entryPoints, dropEntry{node.next, blocks[i]})
		}
	}
	buildUnwindTree(&b.cfg, drops, b.fnSpan, &resume)
}

func buildUnwindTree(c *cfg, drops *dropTree, fnSpan base.Span, resume *mir.BasicBlock) {
	blocks := drops.buildMir(c, unwindBuilder, *resume)
	if *resume == mir.NoBlock && blocks[rootNode] != mir.NoBlock {
		c.terminate(blocks[rootNode], mir.OutermostSourceInfo(fnSpan), &mir.UnwindResume{})
		*resume = blocks[rootNode]
	}
}
