package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// stmtExpr builds the statements evaluating e for its side effects
// (rustc stmt_expr); stmtScope is the scope of statement temporaries.
func (b *Builder) stmtExpr(block mir.BasicBlock, e thir.ExprId, stmtScope optScope) mir.BasicBlock {
	expr := b.thir.Expr(e)
	span := expr.Span
	si := b.sourceInfo(span)
	switch k := expr.Kind.(type) {
	case *thir.ExprScope:
		return b.inScope(k.RegionScope, si, explicitLint(k.HirId), func() mir.BasicBlock {
			return b.stmtExpr(block, k.Value, stmtScope)
		})
	case *thir.ExprAssign:
		lhsExpr := b.thir.Expr(k.Lhs)
		b.blockContext.push(blockFrame{kind: frameSubExpr})
		var rhs mir.Rvalue
		var lhs mir.Place
		block, rhs = b.asLocalRvalue(block, k.Rhs)
		block, lhs = b.asPlace(block, k.Lhs)
		if b.needsDrop(lhsExpr.Ty) {
			block = b.buildDropAndReplace(block, lhsExpr.Span, lhs, rhs)
		} else {
			b.cfg.pushAssign(block, si, lhs, rhs)
		}
		b.blockContext.pop()
		return block
	case *thir.ExprAssignOp:
		lhsTy := b.thir.Expr(k.Lhs).Ty
		b.blockContext.push(blockFrame{kind: frameSubExpr})
		var rhs mir.Operand
		var lhs mir.Place
		block, rhs = b.asLocalOperand(block, k.Rhs)
		block, lhs = b.asPlace(block, k.Lhs)
		var result mir.Rvalue
		block, result = b.buildBinaryOp(block, binOpFromAssignOp(k.Op), span, lhsTy, mir.CopyOf(lhs), rhs)
		b.cfg.pushAssign(block, si, lhs, result)
		b.blockContext.pop()
		return block
	case *thir.ExprContinue:
		return b.breakScope(block, 0, false, breakableTarget{targetContinue, k.Label}, si)
	case *thir.ExprBreak:
		return b.breakScope(block, k.Value, k.HasValue, breakableTarget{targetBreak, k.Label}, si)
	case *thir.ExprConstContinue:
		return b.breakConstContinuableScope(block, k.Value, k.Label, si)
	case *thir.ExprReturn:
		return b.breakScope(block, k.Value, k.HasValue, breakableTarget{kind: targetReturn}, si)
	case *thir.ExprBecome:
		v := b.thir.Expr(k.Value)
		sc, ok := v.Kind.(*thir.ExprScope)
		if !ok {
			base.Bugf("mirbuild: `become` operand is not a scope")
		}
		call, ok := b.thir.Expr(sc.Value).Kind.(*thir.ExprCall)
		if !ok {
			base.Bugf("mirbuild: `become` operand is not a call")
		}
		return b.inScope(sc.RegionScope, si, explicitLint(sc.HirId), func() mir.BasicBlock {
			var fun mir.Operand
			block, fun = b.asLocalOperand(block, call.Fun)
			args := b.cfg.a.args.slice(len(call.Args))
			for i, a := range call.Args {
				var op mir.Operand
				block, op = b.asLocalCallOperand(block, a)
				args[i] = mir.Spanned[mir.Operand]{Node: op, Span: b.thir.Expr(a).Span}
			}
			b.recordOperandsMoved(args)
			block = b.breakForTailCall(block, args, si)
			b.cfg.terminate(block, si, &mir.TailCall{Func: fun, Args: args, FnSpan: call.FnSpan})
			return b.cfg.startNewBlock()
		})
	}
	if !stmtScope.ok {
		base.Bugf("mirbuild: stmt_expr on a general expression without a statement scope")
	}
	adjusted := false
	var adjustedSpan base.Span
	if blk, ok := expr.Kind.(*thir.ExprBlock); ok && b.thir.Block(blk.Block).HasExpr {
		x := b.thir.Expr(b.thir.Block(blk.Block).Expr)
	loop:
		for {
			switch xk := x.Kind.(type) {
			case *thir.ExprBlock:
				nb := b.thir.Block(xk.Block)
				if !nb.HasExpr {
					break loop
				}
				x = b.thir.Expr(nb.Expr)
			case *thir.ExprScope:
				x = b.thir.Expr(xk.Value)
			default:
				break loop
			}
		}
		b.blockContext.push(blockFrame{kind: frameTailExpr, ignores: true, span: x.Span})
		adjusted, adjustedSpan = true, x.Span
	}
	var tmp mir.Local
	block, tmp = b.asTemp(block, tempLifetime{stmtScope.s, true}, e, ty.Immut)
	if adjusted {
		b.localDecls[tmp].SourceInfo.Span = adjustedSpan
		b.blockContext.pop()
	}
	return block
}
