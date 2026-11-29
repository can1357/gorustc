package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// `#[loop_match]` / `#[const_continue]` lowering (rustc into.rs
// ExprKind::LoopMatch, scope.rs in_const_continuable_scope and
// break_const_continuable_scope, matches/mod.rs static_pattern_match).

// constContinuableScope is rustc's ConstContinuableScope: the scope of a
// `#[loop_match]` that its `#[const_continue]`s jump into.
type constContinuableScope struct {
	regionScope        thir.Scope
	statePlace         mir.Place
	arms               []thir.ArmId
	builtMatchTree     builtMatchTree
	constContinueDrops dropTree
}

// isSupportedLoopMatchType reports whether the state of a `#[loop_match]`
// can be matched statically: integers, floats, bool, char and fieldless
// enums.
func isSupportedLoopMatchType(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Uint, ty.Int, ty.Float, ty.Bool, ty.Char:
		return true
	case ty.Adt:
		a := t.AdtDef()
		if !a.IsEnum() {
			return false
		}
		for i := range a.Variants {
			if len(a.Variants[i].Fields) != 0 {
				return false
			}
		}
		return true
	}
	return false
}

// loopMatchIntoDest lowers a `#[loop_match]`: a loop containing a labeled
// block containing a match whose arm blocks `#[const_continue]` can jump
// to directly.
func (b *Builder) loopMatchIntoDest(dest mir.Place, block mir.BasicBlock, k *thir.ExprLoopMatch, span base.Span, si mir.SourceInfo) mir.BasicBlock {
	stateTy := b.thir.Expr(k.State).Ty
	if !isSupportedLoopMatchType(stateTy) {
		base.Bugf("mirbuild: unsupported #[loop_match] state type %v", stateTy)
	}
	md := k.MatchData
	loopBlock := b.cfg.startNewBlock()
	b.cfg.goTo(block, si, loopBlock)
	return b.inBreakableScope(loopBlock, dest, span, func() (mir.BasicBlock, bool) {
		bodyBlock := b.cfg.startNewBlock()
		b.cfg.falseUnwind(loopBlock, si, bodyBlock)
		b.divergeFrom(loopBlock)

		scrutineeSpan := b.thir.Expr(md.Scrutinee).Span
		bodyBlock, scrutinee := b.lowerScrutinee(bodyBlock, md.Scrutinee)
		matchStartSpan := base.Span{Lo: md.Span.Lo, Hi: md.Span.Lo, Ctxt: md.Span.Ctxt}.To(scrutineeSpan)
		patterns := make([]patternAndGuard, len(md.Arms))
		for i, a := range md.Arms {
			arm := b.thir.Arm(a)
			if arm.HasGuard {
				base.Bugf("mirbuild: #[loop_match] arm with a guard")
			}
			patterns[i] = patternAndGuard{arm.Pattern, false}
		}
		tree := b.lowerMatchTree(bodyBlock, scrutineeSpan, scrutinee, matchStartSpan, patterns, true)
		statePlace := scrutinee.toPlace(b)
		stateResult := b.temp(stateTy, span)
		end := b.inScope(k.RegionScope, si, inherited, func() mir.BasicBlock {
			return b.inConstContinuableScope(md.Arms, tree, statePlace, span, func() mir.BasicBlock {
				blk := b.inBreakableScope(mir.NoBlock, stateResult, span, func() (mir.BasicBlock, bool) {
					return b.lowerMatchArms(stateResult, scrutinee, scrutineeSpan, md.Arms, tree, b.sourceInfo(md.Span)), true
				})
				b.cfg.pushAssign(blk, si, statePlace, b.cfg.a.uses.put(mir.Use{Operand: b.consumeByCopyOrMove(stateResult)}))
				return blk
			})
		})
		b.cfg.goTo(end, si, loopBlock)
		return 0, false
	})
}

// inConstContinuableScope runs f in a scope `#[const_continue]` can target
// (rustc in_const_continuable_scope).
func (b *Builder) inConstContinuableScope(arms []thir.ArmId, tree builtMatchTree, statePlace mir.Place, span base.Span, f func() mir.BasicBlock) mir.BasicBlock {
	rs := b.scopes.topmost()
	b.scopes.constContinuableScopes = append(b.scopes.constContinuableScopes, constContinuableScope{
		regionScope: rs, statePlace: statePlace, arms: arms, builtMatchTree: tree, constContinueDrops: newDropTree(),
	})
	normal := f()
	n := len(b.scopes.constContinuableScopes) - 1
	sc := b.scopes.constContinuableScopes[n]
	b.scopes.constContinuableScopes = b.scopes.constContinuableScopes[:n]
	if sc.regionScope != rs {
		base.Bugf("mirbuild: const-continuable scope mismatch")
	}
	breakBlock, ok := b.buildExitTree(&sc.constContinueDrops, rs, span, mir.NoBlock)
	if !ok {
		return normal
	}
	target := b.cfg.startNewBlock()
	si := b.sourceInfo(span)
	b.cfg.goTo(normal, si, target)
	b.cfg.goTo(breakBlock, si, target)
	return target
}

// breakConstContinuableScope lowers `#[const_continue] break 'label value`:
// it assigns the state and jumps straight to the arm the constant value
// selects (rustc break_const_continuable_scope).
func (b *Builder) breakConstContinuableScope(block mir.BasicBlock, value thir.ExprId, label thir.Scope, si mir.SourceInfo) mir.BasicBlock {
	span := si.Span
	sc, ok := b.thir.Expr(value).Kind.(*thir.ExprScope)
	if !ok {
		base.Bugf("mirbuild: #[const_continue] value must be a scope")
	}
	value = sc.Value
	expr := b.thir.Expr(value)
	var constant mir.ConstOperand
	switch k := expr.Kind.(type) {
	case *thir.AdtExpr:
		if k.Base.Kind != thir.AdtBaseNone || len(k.Fields) != 0 {
			base.Bugf("mirbuild: #[const_continue] value with fields")
		}
		variant := ty.NewValueConst(ty.Types.U32, ty.LeafValTree(ty.NewScalarInt(base.U128From64(uint64(k.VariantIndex)), 4)))
		constant = mir.ConstOperand{Span: expr.Span, Const: mir.TyConstOf(expr.Ty, ty.NewValueConst(expr.Ty, ty.BranchValTree(variant)))}
	case *thir.ExprLiteral, *thir.ExprNonHirLiteral, *thir.ExprZstLiteral, *thir.ExprNamedConst:
		constant = b.asConstant(expr)
	default:
		base.Bugf("mirbuild: #[const_continue] value is not a monomorphic constant")
	}

	breakIndex := -1
	for i := len(b.scopes.constContinuableScopes) - 1; i >= 0; i-- {
		if b.scopes.constContinuableScopes[i].regionScope == label {
			breakIndex = i
			break
		}
	}
	if breakIndex < 0 {
		base.Bugf("mirbuild: no enclosing const-continuable scope found")
	}
	ccs := &b.scopes.constContinuableScopes[breakIndex]
	stateLocal, ok := ccs.statePlace.AsLocal()
	if !ok {
		base.Bugf("mirbuild: #[loop_match] state is not a local")
	}
	stateTy := b.localDecls[stateLocal].Ty
	statePlace := ccs.statePlace
	var discrTy *ty.Ty
	var rvalue mir.Rvalue
	switch stateTy.Kind() {
	case ty.Adt:
		discrTy = stateTy.AdtDef().Repr.DiscrType().ToTy()
		rvalue = b.cfg.a.discrs.put(mir.Discriminant{Place: statePlace})
	case ty.Uint, ty.Int, ty.Float, ty.Bool, ty.Char:
		discrTy = stateTy
		rvalue = b.cfg.a.uses.put(mir.Use{Operand: mir.CopyOf(statePlace)})
	default:
		base.Bugf("mirbuild: unsupported #[loop_match] state %v", stateTy)
	}
	valtree := b.evalMirConstantToValtree(constant)
	realTarget, found := b.staticPatternMatch(valtree, ccs.arms, &ccs.builtMatchTree)
	if !found {
		base.Bugf("mirbuild: #[const_continue] value matches no arm")
	}

	b.blockContext.push(blockFrame{kind: frameSubExpr})
	block = b.exprIntoDest(statePlace, block, value)
	b.blockContext.pop()

	discr := b.temp(discrTy, span)
	ccs = &b.scopes.constContinuableScopes[breakIndex]
	stackIndex := b.scopes.stackIndex(ccs.regionScope)
	b.cfg.pushAssign(block, si, discr, rvalue)
	dropAndContinue := b.cfg.startNewBlock()
	imaginary := b.cfg.startNewBlock()
	b.cfg.falseEdge(block, si, dropAndContinue, imaginary)

	idx := rootNode
	for _, s := range b.scopes.scopes[stackIndex+1:] {
		for _, d := range s.drops {
			idx = ccs.constContinueDrops.addDrop(d, idx)
		}
	}
	ccs.constContinueDrops.addEntryPoint(imaginary, idx)
	b.cfg.terminate(imaginary, si, &mir.UnwindResume{})

	rs := ccs.regionScope
	drops := newDropTree()
	idx = rootNode
	for _, s := range b.scopes.scopes[stackIndex+1:] {
		for _, d := range s.drops {
			idx = drops.addDrop(d, idx)
		}
	}
	drops.addEntryPoint(dropAndContinue, idx)
	b.cfg.terminate(dropAndContinue, si, &mir.UnwindResume{})
	b.buildExitTree(&drops, rs, span, realTarget)
	return b.cfg.startNewBlock()
}

// evalMirConstantToValtree is rustc's
// eval_unevaluated_mir_constant_to_valtree.
func (b *Builder) evalMirConstantToValtree(c mir.ConstOperand) ty.ValTree {
	switch c.Const.Kind {
	case mir.ConstTy:
		if c.Const.TyConst.Kind() == ty.ConstValue {
			return c.Const.TyConst.ValTree()
		}
	case mir.ConstVal:
		if s, ok := c.Const.Val.TryToScalarInt(); ok {
			return ty.LeafValTree(s)
		}
	case mir.ConstUnevaluated:
		u := c.Const.Uneval
		inst, ok := b.tcx.TryResolveInstance(b.typingEnv, u.Def, u.Args)
		if !ok {
			base.Bugf("mirbuild: #[const_continue] constant is too generic")
		}
		v, badTy, err := b.tcx.ConstEvalGlobalIdForTypeck(b.typingEnv, mir.GlobalId{Instance: inst, Promoted: u.Promoted}, c.Span)
		if err != nil || badTy != nil {
			base.Bugf("mirbuild: #[const_continue] constant does not evaluate to a value tree")
		}
		return v
	}
	base.Bugf("mirbuild: unexpected #[const_continue] constant %v", c.Const.Kind)
	return ty.ValTree{}
}

// staticPatternMatch picks the arm block a constant value would select
// at run time (rustc static_pattern_match): top-level or-patterns, enum
// variants, integer/char/float values and ranges, bools and wildcards.
func (b *Builder) staticPatternMatch(v ty.ValTree, arms []thir.ArmId, tree *builtMatchTree) (mir.BasicBlock, bool) {
	for i, a := range arms {
		pat := b.thir.Arm(a).Pattern
		branch := &tree.branches[i]
		if or, ok := pat.Kind.(*thir.PatOr); ok {
			for j := range or.Pats {
				sub := &branch.subBranches[len(branch.subBranches)-1]
				if j < len(branch.subBranches) {
					sub = &branch.subBranches[j]
				}
				if staticPatternMatchInner(v, &or.Pats[j]) {
					return sub.successBlock, true
				}
			}
		} else if staticPatternMatchInner(v, pat) {
			return branch.subBranches[0].successBlock, true
		}
	}
	return mir.NoBlock, false
}

func staticPatternMatchInner(v ty.ValTree, pat *thir.Pat) bool {
	switch k := pat.Kind.(type) {
	case *thir.PatWild:
		return true
	case *thir.PatBinding:
		if k.Subpattern == nil {
			return true
		}
		return staticPatternMatchInner(v, k.Subpattern)
	case *thir.PatVariant:
		return int(variantOfValTree(v)) == k.VariantIndex
	case *thir.PatLeaf:
		if pat.Ty.Kind() == ty.Adt && pat.Ty.AdtDef().IsEnum() && len(k.Subpatterns) == 0 {
			return variantOfValTree(v) == 0
		}
	case *thir.PatConstant:
		if pat.Ty.IsBool() {
			return v.Leaf().Data() == k.Value.ValTree().Leaf().Data()
		}
		r := thir.PatRange{Lo: thir.FiniteBoundary(k.Value.ValTree()), Hi: thir.FiniteBoundary(k.Value.ValTree()), End: hir.RangeIncluded, Ty: pat.Ty}
		in, _ := r.Contains(ty.NewValueConst(pat.Ty, v))
		return in
	case *thir.PatRange:
		in, _ := k.Contains(ty.NewValueConst(k.Ty, v))
		return in
	}
	base.Bugf("mirbuild: unsupported pattern %T in #[loop_match]", pat.Kind)
	return false
}

func variantOfValTree(v ty.ValTree) uint64 {
	br := v.Branch()
	if len(br) != 1 {
		base.Bugf("mirbuild: malformed valtree for an enum")
	}
	return br[0].ValTree().Leaf().Data().Lo
}
