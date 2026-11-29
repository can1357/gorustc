package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// astBlock builds a block expression into dest (rustc ast_block).
func (b *Builder) astBlock(dest mir.Place, block mir.BasicBlock, id thir.BlockId, si mir.SourceInfo) mir.BasicBlock {
	blk := b.thir.Block(id)
	return b.inScope(blk.RegionScope, si, inherited, func() mir.BasicBlock {
		if blk.TargetedByBreak {
			return b.inBreakableScope(mir.NoBlock, dest, blk.Span, func() (mir.BasicBlock, bool) {
				return b.astBlockStmts(dest, block, blk), true
			})
		}
		return b.astBlockStmts(dest, block, blk)
	})
}

func (b *Builder) astBlockStmts(dest mir.Place, block mir.BasicBlock, blk *thir.Block) mir.BasicBlock {
	span := blk.Span
	// The let scopes of this block are pushed on the builder's shared
	// stack above letBase.
	letBase := len(b.s.letScopes)
	outerSourceScope := b.sourceScope
	lastRemainderScope := blk.RegionScope
	si := b.sourceInfo(span)
	for _, sid := range blk.Stmts {
		switch s := b.thir.Stmt(sid).Kind.(type) {
		case *thir.StmtExpr:
			b.blockContext.push(blockFrame{kind: frameStatement, ignores: true})
			block = b.inScope(s.Scope, si, inherited, func() mir.BasicBlock {
				return b.stmtExpr(block, s.Expr, someScope(s.Scope))
			})
		case *thir.StmtLet:
			_, wild := s.Pattern.Kind.(*thir.PatWild)
			b.blockContext.push(blockFrame{kind: frameStatement, ignores: wild})
			switch {
			case s.HasInitializer && s.HasElse:
				elseSpan := b.thir.Block(s.ElseBlock).Span
				dummy := b.temp(ty.Types.Never, elseSpan)
				failureEntry := b.cfg.startNewBlock()
				failureEnd := b.astBlock(dummy, failureEntry, s.ElseBlock, b.sourceInfo(elseSpan))
				b.cfg.terminate(failureEnd, b.sourceInfo(elseSpan), &mir.Unreachable{})

				remainderSpan := b.tcx.ScopeSpan(s.RemainderScope, b.regionScopeTree)
				b.pushScope(s.RemainderScope)
				b.s.letScopes = append(b.s.letScopes, s.RemainderScope)
				vis := b.newSourceScope(remainderSpan, inherited)
				initSpan := b.thir.Expr(s.Initializer).Span
				var falseBlock mir.BasicBlock
				trueBlock := b.inScope(s.InitScope, si, explicitLint(s.HirId), func() mir.BasicBlock {
					b.declareBindings(vis, remainderSpan, s.Pattern, 0, false)
					tb, fb := b.inIfThenScope(lastRemainderScope, elseSpan, func() mir.BasicBlock {
						return b.lowerFallibleLet(block, s.Pattern, s.Initializer, mir.NoSourceScope, initSpan, declareLetBindingsNo)
					})
					falseBlock = fb
					return tb
				})
				block = trueBlock
				b.cfg.goTo(falseBlock, si, failureEntry)
				b.sourceScope = vis
				lastRemainderScope = s.RemainderScope
			case s.HasElse:
				base.Bugf("mirbuild: initializer is missing, but else block is present in this let binding")
			default:
				b.pushScope(s.RemainderScope)
				b.s.letScopes = append(b.s.letScopes, s.RemainderScope)
				remainderSpan := b.tcx.ScopeSpan(s.RemainderScope, b.regionScopeTree)
				vis := b.newSourceScope(remainderSpan, inherited)
				if s.HasInitializer {
					block = b.inScope(s.InitScope, si, explicitLint(s.HirId), func() mir.BasicBlock {
						b.declareBindings(vis, remainderSpan, s.Pattern, 0, false)
						return b.exprIntoPattern(block, s.Pattern, s.Initializer)
					})
				} else {
					b.inScope(s.InitScope, si, explicitLint(s.HirId), func() mir.BasicBlock {
						b.declareBindings(vis, remainderSpan, s.Pattern, 0, false)
						return block
					})
					b.visitPrimaryBindings(s.Pattern, func(b *Builder, v thir.LocalVarId, span base.Span) {
						b.storageLiveBinding(block, v, span, false, outsideGuard, scheduleDropsYes)
						b.scheduleDropForBinding(v, span, outsideGuard)
					})
				}
				b.sourceScope = vis
				lastRemainderScope = s.RemainderScope
			}
		}
		if f := b.blockContext.pop(); f.kind != frameStatement {
			base.Bugf("mirbuild: expected statement frame")
		}
	}
	destTy := b.placeTy(dest)
	if blk.HasExpr {
		ex := b.thir.Expr(blk.Expr)
		ignored := destTy.IsUnit() || b.blockContext.currentlyIgnoresTailResults()
		b.blockContext.push(blockFrame{kind: frameTailExpr, ignores: ignored, span: ex.Span})
		block = b.exprIntoDest(dest, block, blk.Expr)
		if f := b.blockContext.pop(); f.kind != frameTailExpr {
			base.Bugf("mirbuild: expected tail expression frame")
		}
	} else if destTy.IsUnit() || (destTy.Kind() == ty.Alias && destTy.AliasKind() == ty.Opaque) {
		b.cfg.pushAssignUnit(block, si, dest)
	}
	for i := len(b.s.letScopes) - 1; i >= letBase; i-- {
		block = b.popScope(b.s.letScopes[i], block)
	}
	b.s.letScopes = b.s.letScopes[:letBase]
	b.sourceScope = outerSourceScope
	return block
}
