package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_mir_build/src/builder/matches/mod.rs: match expressions,
// `let`/`if let`/let-else, and pattern bindings. Borrowck-only statements
// (FakeRead, fake borrows, PlaceMention, AscribeUserType) are not emitted,
// but every block and local rustc allocates for them is, so numbering
// matches rustc's built MIR.

// lowerIfCondArgs are the arguments of lowerIfCondition usually forwarded
// to recursive calls (rustc LowerIfCondArgs).
type lowerIfCondArgs struct {
	// tempScopeOverride is the temp scope for the condition; absent (match
	// guards) means b.localScope().
	tempScopeOverride  optScope
	variableSourceInfo mir.SourceInfo
	declareLetBindings declareLetBindings
}

func (a lowerIfCondArgs) letNotPermitted() lowerIfCondArgs {
	a.declareLetBindings = declareLetBindingsLetNotPermitted
	return a
}

// declareLetBindings says whether lowering a `let` also declares its
// bindings.
type declareLetBindings uint8

const (
	declareLetBindingsYes declareLetBindings = iota
	// declareLetBindingsNo: the caller declares them (match guards,
	// let-else).
	declareLetBindingsNo
	// declareLetBindingsLetNotPermitted: `let` is a bug here (inside `||`
	// or `!`).
	declareLetBindingsLetNotPermitted
)

// scheduleDrops says whether binding functions schedule drops.
type scheduleDrops uint8

const (
	scheduleDropsYes scheduleDrops = iota
	scheduleDropsNo
)

type hasMatchGuard bool

// exhaustive: `let` and `match` are exhaustive, `if let` and let-else not.
type exhaustive bool

// lowerIfCondition lowers the condition of an `if` or similar construct
// within inIfThenScope and returns the block for the true arm.
func (b *Builder) lowerIfCondition(block mir.BasicBlock, exprId thir.ExprId, args lowerIfCondArgs) mir.BasicBlock {
	expr := b.thir.Expr(exprId)
	exprSpan := expr.Span

	switch k := expr.Kind.(type) {
	case *thir.ExprLogicalOp:
		if k.Op == thir.LogicalAnd {
			lhsTrue := b.lowerIfCondition(block, k.Lhs, args)
			return b.lowerIfCondition(lhsTrue, k.Rhs, args)
		}
		localScope := b.localScope()
		lhsTrue, lhsFalse := b.inIfThenScope(localScope, exprSpan, func() mir.BasicBlock {
			return b.lowerIfCondition(block, k.Lhs, args.letNotPermitted())
		})
		rhsTrue := b.lowerIfCondition(lhsFalse, k.Rhs, args.letNotPermitted())
		success := b.cfg.startNewBlock()
		b.cfg.goTo(lhsTrue, args.variableSourceInfo, success)
		b.cfg.goTo(rhsTrue, args.variableSourceInfo, success)
		return success
	case *thir.ExprUnary:
		if k.Op == hir.UnNot {
			localScope := b.localScope()
			trueBlock, falseBlock := b.inIfThenScope(localScope, exprSpan, func() mir.BasicBlock {
				return b.lowerIfCondition(block, k.Arg, args.letNotPermitted())
			})
			b.breakFromIfThenScope(trueBlock, args.variableSourceInfo)
			return falseBlock
		}
	case *thir.ExprScope:
		si := b.sourceInfo(exprSpan)
		return b.inScope(k.RegionScope, si, explicitLint(k.HirId), func() mir.BasicBlock {
			return b.lowerIfCondition(block, k.Value, args)
		})
	case *thir.ExprValueExpr:
		return b.lowerIfCondition(block, k.Source, args)
	case *thir.ExprLet:
		return b.lowerFallibleLet(block, k.Pat, k.Expr, args.variableSourceInfo.Scope, args.variableSourceInfo.Span, args.declareLetBindings)
	}

	// An ordinary boolean expression: lower it and branch on the result.
	tempScope := args.tempScopeOverride.s
	if !args.tempScopeOverride.ok {
		tempScope = b.localScope()
	}
	block, local := b.asTemp(block, tempLifetime{scope: tempScope, ok: true}, exprId, ty.Mut)
	operand := mir.MoveOf(mir.PlaceFromLocal(local))
	trueBlock := b.cfg.startNewBlock()
	falseBlock := b.cfg.startNewBlock()
	si := b.sourceInfo(exprSpan)
	b.cfg.terminate(block, si, b.cfg.newIf(operand, trueBlock, falseBlock))
	b.breakFromIfThenScope(falseBlock, si)
	return trueBlock
}

// matchExpr generates MIR for a `match` expression.
func (b *Builder) matchExpr(dest mir.Place, block mir.BasicBlock, scrutineeId thir.ExprId, arms []thir.ArmId, span base.Span) mir.BasicBlock {
	scrutineeSpan := b.thir.Expr(scrutineeId).Span
	block, scrutineePlace := b.lowerScrutinee(block, scrutineeId)

	matchStartSpan := base.Span{Lo: span.Lo, Hi: span.Lo, Ctxt: span.Ctxt}.To(scrutineeSpan)
	patterns := make([]patternAndGuard, len(arms))
	for i, a := range arms {
		arm := b.thir.Arm(a)
		patterns[i] = patternAndGuard{arm.Pattern, hasMatchGuard(arm.HasGuard)}
	}
	builtTree := b.lowerMatchTree(block, scrutineeSpan, scrutineePlace, matchStartSpan, patterns, true)
	return b.lowerMatchArms(dest, scrutineePlace, scrutineeSpan, arms, builtTree, b.sourceInfo(span))
}

// lowerScrutinee evaluates the scrutinee (the PlaceMention rustc adds is
// borrowck-only and omitted).
func (b *Builder) lowerScrutinee(block mir.BasicBlock, scrutineeId thir.ExprId) (mir.BasicBlock, placeBuilder) {
	return b.asPlaceBuilder(block, scrutineeId)
}

// lowerMatchArms lowers the bindings, guards and bodies of the arms of a
// match whose decision tree has been built.
func (b *Builder) lowerMatchArms(dest mir.Place, scrutineePlaceBuilder placeBuilder, scrutineeSpan base.Span, arms []thir.ArmId, tree builtMatchTree, outerSourceInfo mir.SourceInfo) mir.BasicBlock {
	armEndBlocks := make([]mir.BasicBlock, len(arms))
	for i, armId := range arms {
		arm := b.thir.Arm(armId)
		branch := tree.branches[i]
		armSourceInfo := b.sourceInfo(arm.Span)
		matchScope := b.localScope()
		guardScope := optScope{}
		if arm.HasGuard {
			gs := arm.Scope
			gs.Data = thir.ScopeData{Kind: thir.ScopeMatchGuard}
			guardScope = someScope(gs)
		}
		armEndBlocks[i] = b.inScope(arm.Scope, armSourceInfo, explicitLint(arm.HirId), func() mir.BasicBlock {
			return b.optInScope(guardScope.s, armSourceInfo, guardScope.ok, func() mir.BasicBlock {
				oldDedupScope := b.fixedTempsScope
				b.fixedTempsScope = guardScope

				scope := b.declareBindings(mir.NoSourceScope, arm.Span, arm.Pattern, arm.Guard, arm.HasGuard)
				armBlock := b.bindPattern(outerSourceInfo, branch, scrutineeSpan, &armMatchScope{arm, matchScope})

				b.fixedTempsScope = oldDedupScope
				if scope != mir.NoSourceScope {
					b.sourceScope = scope
				}
				return b.exprIntoDest(dest, armBlock, arm.Body)
			})
		})
	}

	endBlock := b.cfg.startNewBlock()
	endBrace := b.sourceInfo(base.Span{Lo: outerSourceInfo.Span.Hi - 1, Hi: outerSourceInfo.Span.Hi, Ctxt: outerSourceInfo.Span.Ctxt})
	for _, armBlock := range armEndBlocks {
		si := endBrace
		if last, ok := b.cfg.lastStatement(armBlock); ok {
			si = last.SourceInfo
		}
		b.cfg.goTo(armBlock, si, endBlock)
	}
	b.sourceScope = outerSourceInfo.Scope
	return endBlock
}

// armMatchScope is the arm and the enclosing match scope of a top-level
// match arm (rustc Option<(&Arm, region::Scope)>; nil for `let`).
type armMatchScope struct {
	arm        *thir.Arm
	matchScope thir.Scope
}

// bindPattern binds the variables of a match arm or `let` and checks the
// arm guard, lowering each or-pattern sub-branch separately, and returns
// the block the arm body (or code using the bindings) is lowered into.
func (b *Builder) bindPattern(outerSourceInfo mir.SourceInfo, branch matchTreeBranch, scrutineeSpan base.Span, ams *armMatchScope) mir.BasicBlock {
	if len(branch.subBranches) == 1 {
		return b.bindAndGuardMatchedCandidate(&branch.subBranches[0], scrutineeSpan, ams, scheduleDropsYes)
	}
	// Sub-branches are lowered in reverse so the drop order is that of the
	// first one; only the last lowered schedules drops.
	targetBlock := b.cfg.startNewBlock()
	for i := len(branch.subBranches) - 1; i >= 0; i-- {
		sd := scheduleDropsNo
		if i == 0 {
			sd = scheduleDropsYes
		}
		bindingEnd := b.bindAndGuardMatchedCandidate(&branch.subBranches[i], scrutineeSpan, ams, sd)
		b.cfg.goTo(bindingEnd, outerSourceInfo, targetBlock)
	}
	return targetBlock
}

// exprIntoPattern lowers `let PAT = init;` for an irrefutable pattern.
func (b *Builder) exprIntoPattern(block mir.BasicBlock, irrefutable *thir.Pat, init thir.ExprId) mir.BasicBlock {
	if bnd, ok := irrefutable.Kind.(*thir.PatBinding); ok && !bnd.Mode.ByRef.Yes && bnd.Subpattern == nil {
		// Write directly into the variable.
		place := b.storageLiveBinding(block, bnd.Var, irrefutable.Span, false, outsideGuard, scheduleDropsYes)
		block = b.exprIntoDest(place, block, init)
		b.scheduleDropForBinding(bnd.Var, irrefutable.Span, outsideGuard)
		return block
	}
	block, pb := b.lowerScrutinee(block, init)
	return b.placeIntoPattern(block, irrefutable, pb, true)
}

// placeIntoPattern matches the irrefutable pattern against initial and
// binds its variables. setMatchPlace only affects borrowck diagnostics
// data in rustc and is ignored.
func (b *Builder) placeIntoPattern(block mir.BasicBlock, irrefutable *thir.Pat, initial placeBuilder, setMatchPlace bool) mir.BasicBlock {
	tree := b.lowerMatchTree(block, irrefutable.Span, initial, irrefutable.Span, []patternAndGuard{{irrefutable, false}}, true)
	if len(tree.branches) != 1 {
		base.Bugf("mirbuild: irrefutable pattern with %d branches", len(tree.branches))
	}
	return b.bindPattern(b.sourceInfo(irrefutable.Span), tree.branches[0], irrefutable.Span, nil)
}

// declareBindings declares the bindings of pat (and of `let`s in guard if
// hasGuard) and returns the visibility scope created for them, or
// visibilityScope when it was already given (NoSourceScope if none was
// needed). Must be called in the bindings' drop scope.
func (b *Builder) declareBindings(visibilityScope mir.SourceScope, scopeSpan base.Span, pat *thir.Pat, guard thir.ExprId, hasGuard bool) mir.SourceScope {
	b.visitPrimaryBindingsSpecial(pat, func(name string, mode hir.BindingMode, v thir.LocalVarId, span base.Span, t *ty.Ty) {
		savedScope := b.sourceScope
		// rustc set_correct_source_scope_for_arg only opens lint-level scopes,
		// which THIR (without lint attributes) never needs.
		if visibilityScope == mir.NoSourceScope {
			visibilityScope = b.newSourceScope(scopeSpan, inherited)
		}
		si := mir.SourceInfo{Span: span, Scope: b.sourceScope}
		b.declareBinding(si, visibilityScope, name, mode, v, t, hasGuard)
		b.sourceScope = savedScope
	})
	if hasGuard {
		b.declareGuardBindings(guard, scopeSpan, visibilityScope)
	}
	return visibilityScope
}

// declareGuardBindings declares the bindings of `let`s in a guard.
func (b *Builder) declareGuardBindings(guardExpr thir.ExprId, scopeSpan base.Span, visibilityScope mir.SourceScope) {
	switch k := b.thir.Expr(guardExpr).Kind.(type) {
	case *thir.ExprLet:
		b.declareBindings(visibilityScope, scopeSpan, k.Pat, 0, false)
	case *thir.ExprScope:
		b.declareGuardBindings(k.Value, scopeSpan, visibilityScope)
	case *thir.ExprValueExpr:
		b.declareGuardBindings(k.Source, scopeSpan, visibilityScope)
	case *thir.ExprLogicalOp:
		if k.Op == thir.LogicalAnd {
			b.declareGuardBindings(k.Lhs, scopeSpan, visibilityScope)
			b.declareGuardBindings(k.Rhs, scopeSpan, visibilityScope)
		}
	}
}

// storageLiveBinding emits StorageLive for the variable and schedules its
// storage drop if requested.
func (b *Builder) storageLiveBinding(block mir.BasicBlock, v thir.LocalVarId, span base.Span, isShorthand bool, fg forGuard, sd scheduleDrops) mir.Place {
	localId := b.varLocalId(v, fg)
	b.cfg.push(block, mir.NewStorageLive(b.sourceInfo(span), localId))
	if rs, ok := b.regionScopeTree.VarScope(v.HirId.Local); ok && sd == scheduleDropsYes {
		b.scheduleDropStorage(span, rs, localId)
	}
	return mir.PlaceFromLocal(localId)
}

// scheduleDropForBinding schedules the value drop of the variable.
func (b *Builder) scheduleDropForBinding(v thir.LocalVarId, span base.Span, fg forGuard) {
	localId := b.varLocalId(v, fg)
	if rs, ok := b.regionScopeTree.VarScope(v.HirId.Local); ok {
		b.scheduleDropValue(span, rs, localId)
	}
}

// visitPrimaryBindings visits the leftmost occurrence of each variable
// bound by pattern.
func (b *Builder) visitPrimaryBindings(pattern *thir.Pat, f func(b *Builder, v thir.LocalVarId, span base.Span)) {
	pattern.WalkAlways(func(p *thir.Pat) {
		if bnd, ok := p.Kind.(*thir.PatBinding); ok && bnd.IsPrimary {
			f(b, bnd.Var, p.Span)
		}
	})
}

// visitPrimaryBindingsSpecial is rustc visit_primary_bindings_special
// without the user type projections.
func (b *Builder) visitPrimaryBindingsSpecial(pattern *thir.Pat, f func(name string, mode hir.BindingMode, v thir.LocalVarId, span base.Span, t *ty.Ty)) {
	switch k := pattern.Kind.(type) {
	case *thir.PatBinding:
		if k.IsPrimary {
			f(k.Name, k.Mode, k.Var, pattern.Span, k.Ty)
		}
		if k.Subpattern != nil {
			b.visitPrimaryBindingsSpecial(k.Subpattern, f)
		}
	case *thir.PatArray:
		b.visitSliceLike(k.Prefix, k.Slice, k.Suffix, f)
	case *thir.PatSlice:
		b.visitSliceLike(k.Prefix, k.Slice, k.Suffix, f)
	case *thir.PatDeref:
		b.visitPrimaryBindingsSpecial(k.Subpattern, f)
	case *thir.PatDerefPattern:
		b.visitPrimaryBindingsSpecial(k.Subpattern, f)
	case *thir.PatLeaf:
		for i := range k.Subpatterns {
			b.visitPrimaryBindingsSpecial(&k.Subpatterns[i].Pattern, f)
		}
	case *thir.PatVariant:
		for i := range k.Subpatterns {
			b.visitPrimaryBindingsSpecial(&k.Subpatterns[i].Pattern, f)
		}
	case *thir.PatOr:
		for i := range k.Pats {
			b.visitPrimaryBindingsSpecial(&k.Pats[i], f)
		}
	case *thir.PatGuard:
		b.visitPrimaryBindingsSpecial(k.Subpattern, f)
	}
}

func (b *Builder) visitSliceLike(prefix []thir.Pat, slice *thir.Pat, suffix []thir.Pat, f func(string, hir.BindingMode, thir.LocalVarId, base.Span, *ty.Ty)) {
	for i := range prefix {
		b.visitPrimaryBindingsSpecial(&prefix[i], f)
	}
	if slice != nil {
		b.visitPrimaryBindingsSpecial(slice, f)
	}
	for i := range suffix {
		b.visitPrimaryBindingsSpecial(&suffix[i], f)
	}
}

// patternExtraData is data of a pattern that does not affect which branch
// is taken (rustc PatternExtraData; ascriptions are borrowck-only and not
// modelled).
type patternExtraData struct {
	span     base.Span
	bindings []subpatternBindings
	isNever  bool
}

func (d *patternExtraData) isEmpty() bool { return len(d.bindings) == 0 }

// subpatternBindings is one binding, or (fromOrPattern) a placeholder for
// the bindings of an or-pattern (rustc SubpatternBindings).
type subpatternBindings struct {
	fromOrPattern bool
	one           binding
}

// flatPat is a pattern with its irrefutable parts simplified away.
type flatPat struct {
	matchPairs []matchPairTree
	extraData  patternExtraData
}

// candidate is a match arm or or-pattern alternative being lowered (rustc
// Candidate). Option<BasicBlock> fields use mir.NoBlock.
type candidate struct {
	// matchPairs: or-patterns are sorted to the end.
	matchPairs    []matchPairTree
	subcandidates []*candidate
	hasGuard      bool
	extraData     patternExtraData
	orSpan        base.Span
	hasOrSpan     bool

	preBindingBlock     mir.BasicBlock
	otherwiseBlock      mir.BasicBlock
	falseEdgeStartBlock mir.BasicBlock
}

func (b *Builder) newCandidate(place placeBuilder, pattern *thir.Pat, hasGuard hasMatchGuard) *candidate {
	return b.candidateFromFlatPat(b.newFlatPat(place, pattern), bool(hasGuard))
}

func (b *Builder) candidateFromFlatPat(fp flatPat, hasGuard bool) *candidate {
	c := b.s.cands.put(candidate{
		matchPairs:          fp.matchPairs,
		extraData:           fp.extraData,
		hasGuard:            hasGuard,
		preBindingBlock:     mir.NoBlock,
		otherwiseBlock:      mir.NoBlock,
		falseEdgeStartBlock: mir.NoBlock,
	})
	c.sortMatchPairs()
	return c
}

// sortMatchPairs stably moves or-patterns to the end.
func (c *candidate) sortMatchPairs() {
	mps := c.matchPairs
	firstOr := -1
	for i := range mps {
		if mps[i].isOr {
			firstOr = i
			break
		}
	}
	if firstOr < 0 {
		return
	}
	needs := false
	for i := firstOr + 1; i < len(mps); i++ {
		if !mps[i].isOr {
			needs = true
			break
		}
	}
	if !needs {
		return
	}
	out := make([]matchPairTree, 0, len(mps))
	for i := range mps {
		if !mps[i].isOr {
			out = append(out, mps[i])
		}
	}
	for i := range mps {
		if mps[i].isOr {
			out = append(out, mps[i])
		}
	}
	c.matchPairs = out
}

func (c *candidate) startsWithOrPattern() bool {
	return len(c.matchPairs) > 0 && c.matchPairs[0].isOr
}

// visitLeaves calls f on the leaf candidates in order.
func (c *candidate) visitLeaves(f func(*candidate)) {
	if len(c.subcandidates) == 0 {
		f(c)
		return
	}
	for _, s := range c.subcandidates {
		s.visitLeaves(f)
	}
}

// visitLeavesRev calls f on the leaf candidates in reverse order.
func (c *candidate) visitLeavesRev(f func(*candidate)) {
	if len(c.subcandidates) == 0 {
		f(c)
		return
	}
	for i := len(c.subcandidates) - 1; i >= 0; i-- {
		c.subcandidates[i].visitLeavesRev(f)
	}
}

// binding is a variable binding to establish (rustc Binding).
type binding struct {
	span        base.Span
	source      mir.Place
	varId       thir.LocalVarId
	bindingMode hir.BindingMode
	isShorthand bool
}

type testableCaseKind uint8

const (
	caseVariant testableCaseKind = iota
	caseConstant
	caseRange
	caseSlice
	caseDeref
	caseNever
)

// testableCase says what test a pattern needs and the desired outcome
// (rustc TestableCase).
type testableCase struct {
	kind         testableCaseKind
	adtDef       *ty.AdtDef     // caseVariant
	variantIndex mir.VariantIdx // caseVariant
	value        *ty.Const      // caseConstant
	constKind    patConstKind   // caseConstant
	rng          *thir.PatRange // caseRange
	sliceLen     uint64         // caseSlice
	sliceOp      sliceLenOp     // caseSlice
	temp         mir.Place      // caseDeref
	mutability   ty.Mutability  // caseDeref
}

// patConstKind classifies constant patterns (rustc PatConstKind).
type patConstKind uint8

const (
	constBool patConstKind = iota
	constIntOrChar
	constFloat
	constString
	constOther
)

// matchPairTree is a place and a test to perform on it, with sub-pairs
// that must match afterwards; or (isOr) an or-pattern.
type matchPairTree struct {
	isOr      bool
	orSubpats []flatPat // isOr

	place        mir.Place
	testableCase testableCase
	subpairs     []matchPairTree

	patternSpan base.Span
}

// clone deep-copies the tree (rustc derives Clone over owned vectors).
func (m *matchPairTree) clone() matchPairTree {
	c := *m
	if m.subpairs != nil {
		c.subpairs = cloneMatchPairs(m.subpairs)
	}
	if m.orSubpats != nil {
		c.orSubpats = make([]flatPat, len(m.orSubpats))
		for i := range m.orSubpats {
			c.orSubpats[i] = flatPat{
				matchPairs: cloneMatchPairs(m.orSubpats[i].matchPairs),
				extraData:  m.orSubpats[i].extraData,
			}
			c.orSubpats[i].extraData.bindings = append([]subpatternBindings(nil), m.orSubpats[i].extraData.bindings...)
		}
	}
	return c
}

func cloneMatchPairs(mps []matchPairTree) []matchPairTree {
	out := make([]matchPairTree, len(mps))
	for i := range mps {
		out[i] = mps[i].clone()
	}
	return out
}

// test is a runtime test to perform on a place.
type test struct {
	span base.Span
	kind testKind
}

type testKindTag uint8

const (
	testSwitch testKindTag = iota
	testSwitchInt
	testIf
	testStringEq
	testScalarEq
	testRange
	testSliceLen
	testDeref
	testNever
)

// testKind is rustc TestKind.
type testKind struct {
	tag        testKindTag
	adtDef     *ty.AdtDef     // testSwitch
	value      *ty.Const      // testStringEq (type str), testScalarEq
	rng        *thir.PatRange // testRange
	len        uint64         // testSliceLen
	op         sliceLenOp     // testSliceLen
	temp       mir.Place      // testDeref
	mutability ty.Mutability  // testDeref
}

// sliceLenOp is the slice-length constraint of a slice pattern.
type sliceLenOp uint8

const (
	sliceLenEqual sliceLenOp = iota
	sliceLenGreaterOrEqual
)

type testBranchKind uint8

const (
	branchSuccess testBranchKind = iota
	branchConstant
	branchVariant
	branchFailure
)

// testBranch is the branch taken after a test. It is comparable (value
// constants are interned).
type testBranch struct {
	kind    testBranchKind
	value   *ty.Const      // branchConstant
	variant mir.VariantIdx // branchVariant
}

var (
	successBranch = testBranch{kind: branchSuccess}
	failureBranch = testBranch{kind: branchFailure}
)

// matchTreeSubBranch is one way of matching a branch: control reaches
// successBlock on a match; a failing guard continues at otherwiseBlock.
type matchTreeSubBranch struct {
	span           base.Span
	successBlock   mir.BasicBlock
	otherwiseBlock mir.BasicBlock
	bindings       []binding
	isNever        bool
}

// matchTreeBranch is the output of match lowering for one arm.
type matchTreeBranch struct {
	subBranches []matchTreeSubBranch
}

// builtMatchTree is the result of lowering a match tree. Fake borrow
// temporaries are allocated as locals but not otherwise used.
type builtMatchTree struct {
	branches       []matchTreeBranch
	otherwiseBlock mir.BasicBlock
}

func subBranchFromCandidate(c *candidate, parents []*patternExtraData) matchTreeSubBranch {
	return matchTreeSubBranch{
		span:           c.extraData.span,
		successBlock:   c.preBindingBlock,
		otherwiseBlock: c.otherwiseBlock,
		bindings:       subBranchBindings(parents, c.extraData.bindings),
		isNever:        c.extraData.isNever,
	}
}

func matchTreeBranchFromCandidate(c *candidate) matchTreeBranch {
	var subs []matchTreeSubBranch
	var parents []*patternExtraData
	var walk func(c *candidate)
	walk = func(c *candidate) {
		if len(c.subcandidates) == 0 {
			subs = append(subs, subBranchFromCandidate(c, parents))
			return
		}
		parents = append(parents, &c.extraData)
		for _, s := range c.subcandidates {
			walk(s)
		}
		parents = parents[:len(parents)-1]
	}
	walk(c)
	return matchTreeBranch{subBranches: subs}
}

// subBranchBindings collects the bindings of a sub-branch in pattern
// order, inlining or-pattern alternatives.
func subBranchBindings(parents []*patternExtraData, leaf []subpatternBindings) []binding {
	all := make([]binding, 0, len(leaf))
	// remainder iterates the non-empty binding lists of the parents, then
	// the leaf.
	lists := make([][]subpatternBindings, 0, len(parents)+1)
	for _, p := range parents {
		if len(p.bindings) != 0 {
			lists = append(lists, p.bindings)
		}
	}
	if len(leaf) != 0 {
		lists = append(lists, leaf)
	}
	pos := 0
	next := func() ([]subpatternBindings, bool) {
		if pos >= len(lists) {
			return nil, false
		}
		pos++
		return lists[pos-1], true
	}
	var push func(cb []subpatternBindings)
	push = func(cb []subpatternBindings) {
		for _, sb := range cb {
			if !sb.fromOrPattern {
				all = append(all, sb.one)
				continue
			}
			if sub, ok := next(); ok {
				push(sub)
			}
		}
	}
	for {
		cb, ok := next()
		if !ok {
			break
		}
		push(cb)
	}
	return all
}

// patternAndGuard is one input pattern of lowerMatchTree.
type patternAndGuard struct {
	pat      *thir.Pat
	hasGuard hasMatchGuard
}

// lowerMatchTree creates the decision tree for the patterns, starting at
// block. For non-exhaustive matches the returned otherwiseBlock is the
// failure block.
func (b *Builder) lowerMatchTree(block mir.BasicBlock, scrutineeSpan base.Span, scrutineePlaceBuilder placeBuilder, matchStartSpan base.Span, patterns []patternAndGuard, exh exhaustive) builtMatchTree {
	candidates := b.s.candPtrs.slice(len(patterns))
	for i, p := range patterns {
		candidates[i] = b.newCandidate(scrutineePlaceBuilder, p.pat, p.hasGuard)
	}

	b.collectFakeBorrows(candidates, scrutineeSpan, scrutineePlaceBuilder.base)

	refs := b.s.candPtrs.slice(len(candidates))
	copy(refs, candidates)
	otherwiseBlock := b.matchCandidates(matchStartSpan, scrutineeSpan, block, refs)

	// False edges from each candidate to the next, as if arms were tested
	// in order.
	nextStart := mir.NoBlock
	if !exh {
		nextStart = otherwiseBlock
	}
	for i := len(candidates) - 1; i >= 0; i-- {
		c := candidates[i]
		hasGuard := c.hasGuard
		c.visitLeavesRev(func(leaf *candidate) {
			if nextStart != mir.NoBlock {
				si := b.sourceInfo(leaf.extraData.span)
				oldPreBinding := leaf.preBindingBlock
				newPreBinding := b.cfg.startNewBlock()
				b.falseEdges(oldPreBinding, newPreBinding, nextStart, si)
				leaf.preBindingBlock = newPreBinding
				if hasGuard {
					newOtherwise := b.cfg.startNewBlock()
					oldOtherwise := leaf.otherwiseBlock
					b.falseEdges(newOtherwise, oldOtherwise, nextStart, si)
					leaf.otherwiseBlock = newOtherwise
				}
			}
			if leaf.falseEdgeStartBlock == mir.NoBlock {
				base.Bugf("mirbuild: leaf candidate without false edge start block")
			}
			nextStart = leaf.falseEdgeStartBlock
		})
	}

	if exh {
		b.cfg.terminate(otherwiseBlock, b.sourceInfo(scrutineeSpan), &mir.Unreachable{})
	}

	branches := b.s.branches.slice(len(candidates))
	for i, c := range candidates {
		branches[i] = matchTreeBranchFromCandidate(c)
	}
	return builtMatchTree{branches: branches, otherwiseBlock: otherwiseBlock}
}

// matchCandidates generates code branching to the pre-binding block of the
// first matching candidate and returns the block reached when none
// matches.
func (b *Builder) matchCandidates(span, scrutineeSpan base.Span, startBlock mir.BasicBlock, candidates []*candidate) mir.BasicBlock {
	for {
		if len(candidates) == 0 {
			return startBlock
		}
		first := candidates[0]
		if first.falseEdgeStartBlock == mir.NoBlock {
			first.falseEdgeStartBlock = startBlock
		}
		var rest []*candidate
		switch {
		case len(first.matchPairs) == 0:
			startBlock = b.selectMatchedCandidate(first, startBlock)
			rest = candidates[1:]
		case anyStartsWithOr(candidates):
			startBlock, rest = b.expandAndMatchOrCandidates(span, scrutineeSpan, startBlock, candidates)
		default:
			startBlock, rest = b.testCandidates(span, scrutineeSpan, candidates, startBlock)
		}
		candidates = rest
	}
}

func anyStartsWithOr(cs []*candidate) bool {
	for _, c := range cs {
		if c.startsWithOrPattern() {
			return true
		}
	}
	return false
}

// selectMatchedCandidate records start as the candidate's pre-binding
// block and returns a new otherwise block, the start of the remaining
// candidates.
func (b *Builder) selectMatchedCandidate(c *candidate, startBlock mir.BasicBlock) mir.BasicBlock {
	if c.otherwiseBlock != mir.NoBlock || c.preBindingBlock != mir.NoBlock || len(c.subcandidates) != 0 {
		base.Bugf("mirbuild: candidate selected twice")
	}
	c.preBindingBlock = startBlock
	otherwise := b.cfg.startNewBlock()
	c.otherwiseBlock = otherwise
	return otherwise
}

// expandAndMatchOrCandidates expands as many leading or-patterns as
// possible, lowers the resulting candidates and returns the unprocessed
// ones.
func (b *Builder) expandAndMatchOrCandidates(span, scrutineeSpan base.Span, startBlock mir.BasicBlock, candidates []*candidate) (mir.BasicBlock, []*candidate) {
	expandUntil := len(candidates)
	for i, c := range candidates {
		if len(c.matchPairs) > 1 && c.startsWithOrPattern() {
			expandUntil = i + 1
			break
		}
	}
	toExpand, remaining := candidates[:expandUntil], candidates[expandUntil:]

	var expanded []*candidate
	for _, c := range toExpand {
		if c.startsWithOrPattern() {
			orPair := c.matchPairs[0]
			c.matchPairs = c.matchPairs[1:]
			b.createOrSubcandidates(c, orPair)
			expanded = append(expanded, c.subcandidates...)
		} else {
			expanded = append(expanded, c)
		}
	}

	remainderStart := b.matchCandidates(span, scrutineeSpan, startBlock, expanded)

	for _, c := range toExpand {
		if len(c.subcandidates) != 0 {
			b.mergeTrivialSubcandidates(c)
			b.removeNeverSubcandidates(c)
		}
	}
	if len(toExpand) > 0 {
		b.testRemainingMatchPairsAfterOr(span, scrutineeSpan, toExpand[len(toExpand)-1])
	}
	return remainderStart, remaining
}

// createOrSubcandidates expands an or-pattern match pair into
// subcandidates of c.
func (b *Builder) createOrSubcandidates(c *candidate, mp matchPairTree) {
	if !mp.isOr {
		base.Bugf("mirbuild: createOrSubcandidates on a non-or match pair")
	}
	c.orSpan, c.hasOrSpan = mp.patternSpan, true
	c.subcandidates = b.s.candPtrs.slice(len(mp.orSubpats))
	for i := range mp.orSubpats {
		c.subcandidates[i] = b.candidateFromFlatPat(mp.orSubpats[i], c.hasGuard)
	}
	c.subcandidates[0].falseEdgeStartBlock = c.falseEdgeStartBlock
}

// mergeTrivialSubcandidates merges subcandidates without bindings into
// their parent, avoiding exponential CFGs for `(1 | 2, 3 | 4, ...)`.
func (b *Builder) mergeTrivialSubcandidates(c *candidate) {
	if len(c.subcandidates) == 0 {
		base.Bugf("mirbuild: mergeTrivialSubcandidates without subcandidates")
	}
	if c.hasGuard {
		return
	}
	for _, s := range c.subcandidates {
		if len(s.subcandidates) != 0 || !s.extraData.isEmpty() {
			return
		}
	}
	lastOtherwise := mir.NoBlock
	shared := b.cfg.startNewBlock()
	if !c.hasOrSpan {
		base.Bugf("mirbuild: candidate with subcandidates but no or-span")
	}
	orSpan := c.orSpan
	c.hasOrSpan = false
	si := b.sourceInfo(orSpan)
	if c.falseEdgeStartBlock == mir.NoBlock {
		c.falseEdgeStartBlock = c.subcandidates[0].falseEdgeStartBlock
	}
	subs := c.subcandidates
	c.subcandidates = nil
	for _, s := range subs {
		b.cfg.goTo(s.preBindingBlock, si, shared)
		lastOtherwise = s.otherwiseBlock
	}
	c.preBindingBlock = shared
	if lastOtherwise == mir.NoBlock {
		base.Bugf("mirbuild: merged subcandidates without otherwise block")
	}
	c.otherwiseBlock = lastOtherwise
}

// removeNeverSubcandidates drops never-pattern subcandidates, whose
// bindings may be inconsistent with their siblings.
func (b *Builder) removeNeverSubcandidates(c *candidate) {
	if len(c.subcandidates) == 0 {
		return
	}
	falseEdgeStart := c.subcandidates[0].falseEdgeStartBlock
	kept := c.subcandidates[:0]
	for _, s := range c.subcandidates {
		if s.extraData.isNever {
			s.visitLeaves(func(leaf *candidate) {
				b.cfg.terminate(leaf.preBindingBlock, b.sourceInfo(leaf.extraData.span), &mir.Unreachable{})
			})
			continue
		}
		kept = append(kept, s)
	}
	for i := len(kept); i < len(c.subcandidates); i++ {
		c.subcandidates[i] = nil
	}
	c.subcandidates = kept
	if len(c.subcandidates) == 0 {
		next := b.cfg.startNewBlock()
		c.preBindingBlock = next
		c.otherwiseBlock = next
		if c.falseEdgeStartBlock == mir.NoBlock {
			c.falseEdgeStartBlock = falseEdgeStart
		}
	}
}

// testRemainingMatchPairsAfterOr tests the match pairs remaining after an
// or-pattern after each leaf subcandidate.
func (b *Builder) testRemainingMatchPairsAfterOr(span, scrutineeSpan base.Span, c *candidate) {
	if len(c.matchPairs) == 0 {
		return
	}
	orSpan := c.extraData.span
	if c.hasOrSpan {
		orSpan = c.orSpan
	}
	si := b.sourceInfo(orSpan)
	lastOtherwise := mir.NoBlock
	c.visitLeaves(func(leaf *candidate) { lastOtherwise = leaf.otherwiseBlock })

	remaining := c.matchPairs
	c.matchPairs = nil
	c.visitLeaves(func(leaf *candidate) {
		if len(leaf.matchPairs) != 0 {
			base.Bugf("mirbuild: leaf candidate with match pairs after or-pattern lowering")
		}
		leaf.matchPairs = cloneMatchPairs(remaining)
		orStart := leaf.preBindingBlock
		otherwise := b.matchCandidates(span, scrutineeSpan, orStart, []*candidate{leaf})
		orOtherwise := lastOtherwise
		if leaf.hasGuard {
			orOtherwise = leaf.otherwiseBlock
		}
		b.cfg.goTo(otherwise, si, orOtherwise)
	})
}

// pickTest picks the test for the first match pair of the first candidate.
func (b *Builder) pickTest(candidates []*candidate) (mir.Place, test) {
	mp := &candidates[0].matchPairs[0]
	t := b.pickTestForMatchPair(mp)
	if mp.isOr {
		base.Bugf("mirbuild: match pair must be testable")
	}
	return mp.place, t
}

// testCandidates performs one test, lowering the candidates of each
// outcome recursively, and returns the candidates the test did not
// apply to.
func (b *Builder) testCandidates(span, scrutineeSpan base.Span, candidates []*candidate, startBlock mir.BasicBlock) (mir.BasicBlock, []*candidate) {
	matchPlace, t := b.pickTest(candidates)
	targets, remaining := b.partitionCandidatesIntoBuckets(matchPlace, &t, candidates)

	remainderStart := b.cfg.startNewBlock()
	targetBlocks := targets.blocks[:0]
	for i, br := range targets.branches {
		branchStart := b.cfg.startNewBlock()
		branchOtherwise := b.matchCandidates(span, scrutineeSpan, branchStart, targets.cands[i])
		b.cfg.goTo(branchOtherwise, b.sourceInfo(span), remainderStart)
		targetBlocks = append(targetBlocks, branchBlock{br, branchStart})
	}
	targets.blocks = targetBlocks
	b.performTest(span, scrutineeSpan, startBlock, remainderStart, matchPlace, &t, targetBlocks)
	b.putTargets(targets)
	return remainderStart, remaining
}

// branchBlock is one entry of rustc's FxIndexMap<TestBranch, BasicBlock>.
type branchBlock struct {
	branch testBranch
	block  mir.BasicBlock
}

// lowerFallibleLet lowers a `let` in an `if` condition or match guard, or
// a let-else, within inIfThenScope. sourceScope is the visibility scope
// for its bindings (NoSourceScope if none).
func (b *Builder) lowerFallibleLet(block mir.BasicBlock, pat *thir.Pat, scrutineeId thir.ExprId, sourceScope mir.SourceScope, scopeSpan base.Span, dlb declareLetBindings) mir.BasicBlock {
	scrutineeSpan := b.thir.Expr(scrutineeId).Span
	block, scrutineePlaceBuilder := b.lowerScrutinee(block, scrutineeId)

	tree := b.lowerMatchTree(block, scrutineeSpan, scrutineePlaceBuilder, pat.Span, []patternAndGuard{{pat, false}}, false)
	if len(tree.branches) != 1 {
		base.Bugf("mirbuild: fallible let with %d branches", len(tree.branches))
	}
	falseBlock := tree.otherwiseBlock
	b.breakFromIfThenScope(falseBlock, b.sourceInfo(scrutineeSpan))

	switch dlb {
	case declareLetBindingsYes:
		b.declareBindings(sourceScope, pat.Span.To(scopeSpan), pat, 0, false)
	case declareLetBindingsLetNotPermitted:
		base.Bugf("mirbuild: let expression not expected in this context")
	}
	return b.bindPattern(b.sourceInfo(pat.Span), tree.branches[0], scrutineeSpan, nil)
}

// bindAndGuardMatchedCandidate establishes the bindings of a sub-branch,
// tests the arm guard if any, and returns the block where the guard
// succeeded.
func (b *Builder) bindAndGuardMatchedCandidate(sb *matchTreeSubBranch, scrutineeSpan base.Span, ams *armMatchScope, sd scheduleDrops) mir.BasicBlock {
	block := sb.successBlock
	if sb.isNever {
		b.cfg.terminate(block, b.sourceInfo(sb.span), &mir.Unreachable{})
		return b.cfg.startNewBlock()
	}

	if ams == nil || !ams.arm.HasGuard {
		b.bindMatchedCandidateForArmBody(block, sd, sb.bindings, false)
		return block
	}
	arm := ams.arm
	guard := arm.Guard

	b.bindMatchedCandidateForGuard(block, sb.bindings)
	frame := guardFrame{locals: make([]thir.LocalVarId, len(sb.bindings))}
	for i := range sb.bindings {
		frame.locals[i] = sb.bindings[i].varId
	}
	b.guardContext = append(b.guardContext, frame)

	var guardSpan base.Span
	guardTrue, guardFalse := b.inIfThenScope(ams.matchScope, guardSpan, func() mir.BasicBlock {
		guardSpan = b.thir.Expr(guard).Span
		return b.lowerIfCondition(block, guard, lowerIfCondArgs{
			variableSourceInfo: b.sourceInfo(arm.Span),
			declareLetBindings: declareLetBindingsNo,
		})
	})

	if sd == scheduleDropsNo {
		b.clearMatchArmAndGuardScopes(arm.Scope)
	}

	si := b.sourceInfo(guardSpan)
	b.guardContext = b.guardContext[:len(b.guardContext)-1]
	b.cfg.goTo(guardFalse, si, sb.otherwiseBlock)

	// Bind by-value bindings only after the guard succeeded.
	b.bindMatchedCandidateForArmBody(guardTrue, sd, sb.bindings, true)
	return guardTrue
}

// bindMatchedCandidateForGuard binds each variable for the guard as a
// reference to the matched place (by-ref bindings: a reference to the arm
// binding, which is created eagerly).
func (b *Builder) bindMatchedCandidateForGuard(block mir.BasicBlock, bindings []binding) {
	for i := range bindings {
		bnd := &bindings[i]
		si := b.sourceInfo(bnd.span)
		refForGuard := b.storageLiveBinding(block, bnd.varId, bnd.span, bnd.isShorthand, refWithinGuard, scheduleDropsYes)
		if !bnd.bindingMode.ByRef.Yes {
			b.cfg.pushAssign(block, si, refForGuard, b.cfg.a.refs.put(mir.Ref{Kind: mir.BorrowShared, Place: bnd.source}))
			continue
		}
		valueForArm := b.storageLiveBinding(block, bnd.varId, bnd.span, bnd.isShorthand, outsideGuard, scheduleDropsYes)
		var rv mir.Rvalue = b.cfg.a.refs.put(mir.Ref{Kind: refPatBorrowKind(mutabilityOf(bnd.bindingMode.ByRef.Mutability)), Place: bnd.source})
		if bnd.bindingMode.ByRef.Pinned == hir.Pinned {
			rv = b.pinBorrowedLocal(block, valueForArm.Local, rv, si)
		}
		b.cfg.pushAssign(block, si, valueForArm, rv)
		b.cfg.pushAssign(block, si, refForGuard, b.cfg.a.refs.put(mir.Ref{Kind: mir.BorrowShared, Place: valueForArm}))
	}
}

// bindMatchedCandidateForArmBody binds the variables for the arm body;
// onlyByValue restricts this to by-value bindings (after a guard, where
// by-ref bindings already exist).
func (b *Builder) bindMatchedCandidateForArmBody(block mir.BasicBlock, sd scheduleDrops, bindings []binding, onlyByValue bool) {
	for i := range bindings {
		bnd := &bindings[i]
		if onlyByValue && bnd.bindingMode.ByRef.Yes {
			continue
		}
		si := b.sourceInfo(bnd.span)
		local := b.storageLiveBinding(block, bnd.varId, bnd.span, bnd.isShorthand, outsideGuard, sd)
		if sd == scheduleDropsYes {
			b.scheduleDropForBinding(bnd.varId, bnd.span, outsideGuard)
		}
		var rv mir.Rvalue
		if !bnd.bindingMode.ByRef.Yes {
			rv = b.cfg.a.uses.put(mir.Use{Operand: b.consumeByCopyOrMove(bnd.source)})
		} else {
			rv = b.cfg.a.refs.put(mir.Ref{Kind: refPatBorrowKind(mutabilityOf(bnd.bindingMode.ByRef.Mutability)), Place: bnd.source})
			if bnd.bindingMode.ByRef.Pinned == hir.Pinned {
				rv = b.pinBorrowedLocal(block, local.Local, rv, si)
			}
		}
		b.cfg.pushAssign(block, si, local, rv)
	}
}

// pinBorrowedLocal turns the borrow into `Pin { __pointer: move tmp }`
// with `tmp = borrow` pushed into block.
func (b *Builder) pinBorrowedLocal(block mir.BasicBlock, local mir.Local, borrow mir.Rvalue, si mir.SourceInfo) mir.Rvalue {
	localTy := b.localDecls[local].Ty
	pinnedTy, ok := b.pinnedTy(localTy)
	if !ok {
		base.Bugf("mirbuild: expect type `Pin` for a pinned binding, found type %v", localTy)
	}
	pinnedTemp := mir.PlaceFromLocal(mir.Local(len(b.localDecls)))
	b.localDecls = append(b.localDecls, mir.NewLocalDecl(pinnedTy, si.Span))
	b.cfg.pushAssign(block, si, pinnedTemp, borrow)
	return b.cfg.a.aggs.put(mir.Aggregate{
		Kind: b.cfg.a.aggKinds.put(mir.AggregateKind{
			Kind:        mir.AggAdt,
			Def:         b.tcx.RequireLangItem(middle.LangItemPin, si.Span),
			Variant:     0,
			Args:        ty.NewArgsFromTys(pinnedTy),
			ActiveField: mir.NoField,
		}),
		Operands: []mir.Operand{mir.MoveOf(pinnedTemp)},
	})
}

// declareBinding declares the local of a binding, plus the guard's
// reference local when the arm has a guard.
func (b *Builder) declareBinding(si mir.SourceInfo, visibilityScope mir.SourceScope, name string, mode hir.BindingMode, v thir.LocalVarId, varTy *ty.Ty, hasGuard bool) {
	debugSourceInfo := mir.SourceInfo{Span: si.Span, Scope: visibilityScope}
	forArmBody := mir.Local(len(b.localDecls))
	b.localDecls = append(b.localDecls, mir.LocalDecl{
		Mutability: mutabilityOf(mode.Mut),
		Ty:         varTy,
		SourceInfo: si,
		Info:       mir.LocalInfo{Kind: mir.LocalUser, Binding: mir.BindingVar, ByRef: mode.ByRef.Yes},
	})
	emitDebug := b.shouldEmitDebugInfoForBinding(name, v)
	if emitDebug {
		b.varDebugInfo = append(b.varDebugInfo, mir.VarDebugInfo{Name: name, SourceInfo: debugSourceInfo, Place: mir.PlaceFromLocal(forArmBody)})
	}
	if !hasGuard {
		b.varIndices[v] = localsForNode{one: true, local: forArmBody}
		return
	}
	refForGuard := mir.Local(len(b.localDecls))
	b.localDecls = append(b.localDecls, mir.LocalDecl{
		Mutability: ty.Immut,
		Ty:         ty.NewImmRef(varTy),
		SourceInfo: si,
		Info:       mir.LocalInfo{Kind: mir.LocalUser, Binding: mir.BindingRefForGuard},
	})
	if emitDebug {
		b.varDebugInfo = append(b.varDebugInfo, mir.VarDebugInfo{Name: name, SourceInfo: debugSourceInfo, Place: mir.PlaceFromLocal(refForGuard)})
	}
	b.varIndices[v] = localsForNode{local: forArmBody, refForGuard: refForGuard}
}

// shouldEmitDebugInfoForBinding skips the `lhs` bindings introduced by
// destructuring-assignment desugaring.
func (b *Builder) shouldEmitDebugInfoForBinding(name string, v thir.LocalVarId) bool {
	if name != "lhs" {
		return true
	}
	for _, node := range b.tcx.HirParentIter(v.HirId) {
		if l, ok := node.(*hir.LetStmt); ok && l.Source == hir.LocalAssignDesugar {
			return false
		}
	}
	return true
}
