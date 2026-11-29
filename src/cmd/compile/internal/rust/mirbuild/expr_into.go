package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

func mirBorrowKind(k thir.BorrowKind) mir.BorrowKind {
	if k == thir.BorrowShared {
		return mir.BorrowShared
	}
	return mir.BorrowMut
}

// exprIntoDest compiles e, storing its value into dest, which is assumed
// uninitialized (rustc expr_into_dest).
func (b *Builder) exprIntoDest(dest mir.Place, block mir.BasicBlock, e thir.ExprId) mir.BasicBlock {
	expr := b.thir.Expr(e)
	span := expr.Span
	si := b.sourceInfo(span)
	isBlockOrScope := false
	switch expr.Kind.(type) {
	case *thir.ExprBlock, *thir.ExprScope:
		isBlockOrScope = true
	}
	if !isBlockOrScope {
		b.blockContext.push(blockFrame{kind: frameSubExpr})
	}
	block = b.exprIntoDestInner(dest, block, e, expr, span, si)
	if !isBlockOrScope {
		b.blockContext.pop()
	}
	return block
}

func (b *Builder) exprIntoDestInner(dest mir.Place, block mir.BasicBlock, e thir.ExprId, expr *thir.Expr, span base.Span, si mir.SourceInfo) mir.BasicBlock {
	switch k := expr.Kind.(type) {
	case *thir.ExprScope:
		return b.inScope(k.RegionScope, si, explicitLint(k.HirId), func() mir.BasicBlock {
			return b.exprIntoDest(dest, block, k.Value)
		})
	case *thir.ExprBlock:
		return b.astBlock(dest, block, k.Block, si)
	case *thir.ExprMatch:
		return b.matchExpr(dest, block, k.Scrutinee, k.Arms, span)
	case *thir.ExprIf:
		thenSpan := b.thir.Expr(k.Then).Span
		thenSI := b.sourceInfo(thenSpan)
		conditionScope := b.localScope()
		var falseBlock mir.BasicBlock
		trueBlock := b.inScope(k.IfThenScope, thenSI, inherited, func() mir.BasicBlock {
			varSI := b.sourceInfo(thenSpan)
			if b.isLet(k.Cond) {
				vs := b.newSourceScope(thenSpan, inherited)
				b.sourceScope = vs
				varSI = mir.SourceInfo{Span: thenSpan, Scope: vs}
			}
			var tb mir.BasicBlock
			tb, falseBlock = b.inIfThenScope(conditionScope, thenSpan, func() mir.BasicBlock {
				t := b.lowerIfCondition(block, k.Cond, lowerIfCondArgs{
					tempScopeOverride:  someScope(conditionScope),
					variableSourceInfo: varSI,
					declareLetBindings: declareLetBindingsYes,
				})
				return b.exprIntoDest(dest, t, k.Then)
			})
			return tb
		})
		if k.HasElse {
			falseBlock = b.exprIntoDest(dest, falseBlock, k.Else)
		} else {
			end := span
			end.Lo = end.Hi
			b.cfg.pushAssignUnit(falseBlock, b.sourceInfo(end), dest)
		}
		join := b.cfg.startNewBlock()
		b.cfg.goTo(trueBlock, si, join)
		b.cfg.goTo(falseBlock, si, join)
		return join
	case *thir.ExprLet:
		base.Bugf("mirbuild: unexpected let expression outside of if or match-guard")
	case *thir.ExprNeverToAny:
		src := b.thir.Expr(k.Source)
		isCall := false
		switch src.Kind.(type) {
		case *thir.ExprCall, *thir.InlineAsmExpr:
			isCall = true
		}
		block, _ = b.asTemp(block, b.localTempLifetime(), k.Source, ty.Mut)
		if isCall {
			return block
		}
		b.cfg.terminate(block, si, &mir.Unreachable{})
		return b.cfg.startNewBlock()
	case *thir.ExprLogicalOp:
		conditionScope := b.localScope()
		trueBlock, falseBlock := b.inIfThenScope(conditionScope, span, func() mir.BasicBlock {
			return b.lowerIfCondition(block, k.Lhs, lowerIfCondArgs{
				tempScopeOverride:  someScope(conditionScope),
				variableSourceInfo: si,
				declareLetBindings: declareLetBindingsLetNotPermitted,
			})
		})
		shortCircuit, value, cont := falseBlock, false, trueBlock
		if k.Op == thir.LogicalOr {
			shortCircuit, value, cont = trueBlock, true, falseBlock
		}
		b.cfg.pushAssignConstant(shortCircuit, si, dest, mir.ConstOperand{Span: span, Const: mir.BoolConst(value)})
		rhsBlock := b.exprIntoDest(dest, cont, k.Rhs)
		join := b.cfg.startNewBlock()
		b.cfg.goTo(rhsBlock, si, join)
		b.cfg.goTo(shortCircuit, si, join)
		return join
	case *thir.ExprLoop:
		loopBlock := b.cfg.startNewBlock()
		b.cfg.goTo(block, si, loopBlock)
		return b.inBreakableScope(loopBlock, dest, span, func() (mir.BasicBlock, bool) {
			bodyBlock := b.cfg.startNewBlock()
			b.cfg.falseUnwind(loopBlock, si, bodyBlock)
			b.divergeFrom(loopBlock)
			tmp := b.getUnitTemp()
			end := b.exprIntoDest(tmp, bodyBlock, k.Body)
			b.cfg.goTo(end, si, loopBlock)
			return 0, false
		})
	case *thir.ExprLoopMatch:
		return b.loopMatchIntoDest(dest, block, k, span, si)
	case *thir.ExprCall:
		if expr := b.intrinsicCall(dest, block, k, si, span); expr != mir.NoBlock {
			return expr
		}
		var fun mir.Operand
		block, fun = b.asLocalOperand(block, k.Fun)
		args := b.cfg.a.args.slice(len(k.Args))
		for i, a := range k.Args {
			var op mir.Operand
			block, op = b.asLocalCallOperand(block, a)
			args[i] = mir.Spanned[mir.Operand]{Node: op, Span: b.thir.Expr(a).Span}
		}
		success := b.cfg.startNewBlock()
		b.recordOperandsMoved(args)
		cs := mir.CallOverloadedOperator
		if k.FromHirCall {
			cs = mir.CallNormal
		}
		b.cfg.terminate(block, si, b.cfg.a.calls.put(mir.Call{Func: fun, Args: args, Destination: dest, Target: success, Unwind: mir.UnwindActionContinue, CallSource: cs, FnSpan: k.FnSpan}))
		b.divergeFrom(block)
		return success
	case *thir.ExprByUse:
		var place mir.Place
		block, place = b.asPlace(block, k.Expr)
		t := b.placeTy(place)
		switch {
		case b.isCopy(t):
			b.cfg.pushAssign(block, si, dest, b.cfg.a.uses.put(mir.Use{Operand: mir.CopyOf(place)}))
		case b.tcx.IsUseClonedModuloRegions(b.typingEnv, t):
			// `expr.use` becomes `Clone::clone(&expr)`.
			success := b.cfg.startNewBlock()
			cloneTrait := b.tcx.RequireLangItem(middle.LangItemClone, k.Span)
			cloneFn := b.tcx.AssociatedItemDefIds(cloneTrait)[0]
			fn := b.cfg.zeroSized(ty.NewFnDef(cloneFn, ty.NewArgsFromTys(t)), span)
			refPlace := b.temp(ty.NewImmRef(t), k.Span)
			b.cfg.pushAssign(block, si, refPlace, b.cfg.a.refs.put(mir.Ref{Kind: mir.BorrowShared, Place: place}))
			b.cfg.terminate(block, si, b.cfg.a.calls.put(mir.Call{
				Func: fn, Args: []mir.Spanned[mir.Operand]{{Node: mir.MoveOf(refPlace)}},
				Destination: dest, Target: success, Unwind: mir.UnwindActionUnreachable,
				CallSource: mir.CallUse, FnSpan: span,
			}))
			return success
		default:
			b.cfg.pushAssign(block, si, dest, b.cfg.a.uses.put(mir.Use{Operand: mir.MoveOf(place)}))
		}
		return block
	case *thir.ExprValueExpr:
		return b.exprIntoDest(dest, block, k.Source)
	case *thir.ExprBorrow:
		var p mir.Place
		if k.BorrowKind == thir.BorrowShared {
			block, p = b.asReadOnlyPlace(block, k.Arg)
		} else {
			block, p = b.asPlace(block, k.Arg)
		}
		b.cfg.pushAssign(block, si, dest, b.cfg.a.refs.put(mir.Ref{Kind: mirBorrowKind(k.BorrowKind), Place: p}))
		return block
	case *thir.ExprRawBorrow:
		var p mir.Place
		if k.Mutability == ty.Immut {
			block, p = b.asReadOnlyPlace(block, k.Arg)
		} else {
			block, p = b.asPlace(block, k.Arg)
		}
		b.cfg.pushAssign(block, si, dest, b.cfg.a.rawPtrs.put(mir.RawPtr{Kind: mir.RawPtrKindFrom(k.Mutability), Place: p}))
		return block
	case *thir.AdtExpr:
		return b.adtIntoDest(dest, block, k, expr, si)
	case *thir.InlineAsmExpr:
		return b.inlineAsmIntoDest(dest, block, k, expr, si)
	case *thir.ExprAssign, *thir.ExprAssignOp:
		block = b.stmtExpr(block, e, optScope{})
		b.cfg.pushAssignUnit(block, si, dest)
		return block
	case *thir.ExprContinue, *thir.ExprConstContinue, *thir.ExprBreak, *thir.ExprReturn, *thir.ExprBecome:
		return b.stmtExpr(block, e, optScope{})
	case *thir.ExprVarRef, *thir.ExprUpvarRef, *thir.ExprPlaceTypeAscription, *thir.ExprValueTypeAscription,
		*thir.ExprPlaceUnwrapUnsafeBinder, *thir.ExprValueUnwrapUnsafeBinder:
		var p mir.Place
		block, p = b.asPlace(block, e)
		b.cfg.pushAssign(block, si, dest, b.cfg.a.uses.put(mir.Use{Operand: b.consumeByCopyOrMove(p)}))
		return block
	case *thir.ExprIndex, *thir.ExprDeref, *thir.ExprField:
		if !dest.Projection.IsEmpty() {
			b.pushLocal(mir.NewLocalDecl(expr.Ty, expr.Span))
		}
		var p mir.Place
		block, p = b.asPlace(block, e)
		b.cfg.pushAssign(block, si, dest, b.cfg.a.uses.put(mir.Use{Operand: b.consumeByCopyOrMove(p)}))
		return block
	case *thir.ExprYield:
		var v mir.Operand
		block, v = b.asOperand(block, b.localTempLifetime(), k.Value, mir.LocalInfo{}, needsTemporaryNo)
		resume := b.cfg.startNewBlock()
		b.cfg.terminate(block, si, b.cfg.a.yields.put(mir.Yield{Value: v, Resume: resume, ResumeArg: dest, Drop: mir.NoBlock}))
		b.coroutineDropCleanup(block)
		return resume
	case *thir.ExprReborrow:
		var p mir.Place
		block, p = b.asPlace(block, k.Source)
		b.cfg.pushAssign(block, si, dest, &mir.Reborrow{Ty: k.Target, Mutability: k.Mutability, Place: p})
		return block
	}
	var rv mir.Rvalue
	block, rv = b.asLocalRvalue(block, e)
	b.cfg.pushAssign(block, si, dest, rv)
	return block
}

// intrinsicCall lowers write_via_move / write_box_via_move without
// introducing copies; it returns NoBlock for other calls.
func (b *Builder) intrinsicCall(dest mir.Place, block mir.BasicBlock, k *thir.ExprCall, si mir.SourceInfo, span base.Span) mir.BasicBlock {
	if k.Ty.Kind() != ty.FnDef {
		return mir.NoBlock
	}
	in := b.tcx.Intrinsic(k.Ty.DefId())
	if in == nil || (in.Name != "write_via_move" && in.Name != "write_box_via_move") {
		return mir.NoBlock
	}
	block, _ = b.asLocalOperand(block, k.Fun)
	if len(k.Args) != 2 {
		base.Bugf("mirbuild: invalid %s call", in.Name)
	}
	var op mir.Operand
	block, op = b.asLocalOperand(block, k.Args[0])
	p, ok := op.GetPlace()
	if !ok {
		base.Bugf("mirbuild: invalid %s call", in.Name)
	}
	if in.Name == "write_via_move" {
		block = b.exprIntoDest(p.Deref(), block, k.Args[1])
		b.cfg.pushAssignUnit(block, si, dest)
		return block
	}
	place := p.Deref()
	place = mirutil.ProjectToField(b.tcx, b.localDecls, place, 1)
	place = mirutil.ProjectToField(b.tcx, b.localDecls, place, 0)
	block = b.exprIntoDest(place, block, k.Args[1])
	b.cfg.pushAssign(block, si, dest, b.cfg.a.uses.put(mir.Use{Operand: mir.MoveOf(p)}))
	return block
}

// adtIntoDest builds a struct, enum variant or union value (rustc
// expr_into_dest for ExprKind::Adt), desugaring functional record update.
func (b *Builder) adtIntoDest(dest mir.Place, block mir.BasicBlock, k *thir.AdtExpr, expr *thir.Expr, si mir.SourceInfo) mir.BasicBlock {
	activeField := mir.NoField
	if k.AdtDef.IsUnion() {
		activeField = mir.FieldIdx(k.Fields[0].Name)
	}
	scope := b.localTempLifetime()
	variant := k.AdtDef.Variant(k.VariantIndex)
	nfields := len(variant.Fields)
	// The given operands go on the scratch operand stack above base (the
	// field expressions may build aggregates themselves).
	sc := b.s
	base0 := len(sc.opBuf)
	sc.opBuf = append(sc.opBuf, make([]mir.Operand, nfields)...)
	sc.hasBuf = append(sc.hasBuf, make([]bool, nfields)...)
	for _, f := range k.Fields {
		var op mir.Operand
		block, op = b.asOperand(block, scope, f.Expr, mir.LocalInfo{Kind: mir.LocalAggregateTemp}, needsTemporaryMaybe)
		sc.opBuf[base0+int(f.Name)] = op
		sc.hasBuf[base0+int(f.Name)] = true
	}
	given, has := sc.opBuf[base0:], sc.hasBuf[base0:]
	var ops []mir.Operand
	switch k.Base.Kind {
	case thir.AdtBaseNone:
		ops = b.cfg.a.operands.slice(len(k.Fields))[:0]
		for i := range nfields {
			if has[i] {
				ops = append(ops, given[i])
			}
		}
	case thir.AdtBaseBase:
		var pb placeBuilder
		block, pb = b.asPlaceBuilder(block, k.Base.Fru.Base)
		given, has = sc.opBuf[base0:], sc.hasBuf[base0:]
		ops = b.cfg.a.operands.slice(nfields)[:0]
		for i := range nfields {
			if has[i] {
				ops = append(ops, given[i])
				continue
			}
			p := pb.cloneProject(mir.FieldElem(mir.FieldIdx(i), k.Base.Fru.FieldTypes[i]))
			ops = append(ops, b.consumeByCopyOrMove(p.toPlace(b)))
		}
	case thir.AdtBaseDefaultFields:
		ops = b.cfg.a.operands.slice(nfields)[:0]
		for i := range nfields {
			if has[i] {
				ops = append(ops, given[i])
				continue
			}
			def := variant.Fields[i].Value
			if def == base.NoDef {
				base.Bugf("mirbuild: missing mandatory field `%s`", variant.Fields[i].Name)
			}
			c := mir.UnevaluatedOf(mir.UnevaluatedConst{Def: def, Args: k.Args}, k.Base.DefaultFieldTypes[i])
			ops = append(ops, mir.ConstantOf(b.cfg.a.consts.put(mir.ConstOperand{Span: expr.Span, Const: c})))
		}
	}
	clear(sc.opBuf[base0:])
	sc.opBuf, sc.hasBuf = sc.opBuf[:base0], sc.hasBuf[:base0]
	if len(ops) == 0 {
		ops = nil
	}
	ak := b.cfg.a.aggKinds.put(mir.AggregateKind{Kind: mir.AggAdt, Def: k.AdtDef.Did, Variant: mir.VariantIdx(k.VariantIndex), Args: k.Args, ActiveField: activeField})
	b.cfg.pushAssign(block, si, dest, b.cfg.a.aggs.put(mir.Aggregate{Kind: ak, Operands: ops}))
	return block
}

func (b *Builder) inlineAsmIntoDest(dest mir.Place, block mir.BasicBlock, k *thir.InlineAsmExpr, expr *thir.Expr, si mir.SourceInfo) mir.BasicBlock {
	destBlock := b.cfg.startNewBlock()
	asmMacro := mir.AsmMacroOf(k.AsmMacro)
	var targets []mir.BasicBlock
	if !asmMacro.Diverges(k.Options) {
		targets = append(targets, destBlock)
	}
	ops := make([]mir.InlineAsmOperand, len(k.Operands))
	for i, op := range k.Operands {
		switch o := op.(type) {
		case *thir.AsmIn:
			var v mir.Operand
			block, v = b.asLocalOperand(block, o.Expr)
			ops[i] = mir.InlineAsmOperand{Kind: mir.AsmOpIn, Reg: o.Reg, Value: v}
		case *thir.AsmOut:
			ops[i] = mir.InlineAsmOperand{Kind: mir.AsmOpOut, Reg: o.Reg, Late: o.Late}
			if o.HasExpr {
				block, ops[i].Place = b.asPlace(block, o.Expr)
				ops[i].HasPlace = true
			}
		case *thir.AsmInOut:
			var p mir.Place
			block, p = b.asPlace(block, o.Expr)
			ops[i] = mir.InlineAsmOperand{Kind: mir.AsmOpInOut, Reg: o.Reg, Late: o.Late, Value: mir.CopyOf(p), Place: p, HasPlace: true}
		case *thir.AsmSplitInOut:
			var v mir.Operand
			block, v = b.asLocalOperand(block, o.InExpr)
			ops[i] = mir.InlineAsmOperand{Kind: mir.AsmOpInOut, Reg: o.Reg, Late: o.Late, Value: v}
			if o.HasOut {
				block, ops[i].Place = b.asPlace(block, o.OutExpr)
				ops[i].HasPlace = true
			}
		case *thir.AsmConst:
			c := mir.ConstOperand{Span: o.Span, Const: mir.UnevaluatedOf(mir.UnevaluatedConst{Def: o.Def, Args: o.Args}, o.Ty)}
			ops[i] = mir.InlineAsmOperand{Kind: mir.AsmOpConst, Const: &c}
		case *thir.AsmSymFn:
			c := b.asConstant(b.thir.Expr(o.Value))
			ops[i] = mir.InlineAsmOperand{Kind: mir.AsmOpSymFn, Const: &c}
		case *thir.AsmSymStatic:
			ops[i] = mir.InlineAsmOperand{Kind: mir.AsmOpSymStatic, Def: o.DefId}
		case *thir.AsmLabel:
			target := b.cfg.startNewBlock()
			idx := len(targets)
			targets = append(targets, target)
			tmp := b.getUnitTemp()
			end := b.astBlock(tmp, target, o.Block, si)
			b.cfg.terminate(end, si, b.cfg.a.gotos.put(mir.Goto{Target: destBlock}))
			ops[i] = mir.InlineAsmOperand{Kind: mir.AsmOpLabel, TargetIndex: idx}
		}
	}
	if !expr.Ty.IsNever() {
		b.cfg.pushAssignUnit(block, si, dest)
	}
	unwind := mir.UnwindActionUnreachable
	if k.Options&hir.AsmMayUnwind != 0 {
		unwind = mir.UnwindActionContinue
	}
	b.cfg.terminate(block, si, &mir.InlineAsm{AsmMacro: asmMacro, Template: k.Template, Operands: ops, Options: k.Options, LineSpans: k.LineSpans, Targets: targets, Unwind: unwind})
	if k.Options&hir.AsmMayUnwind != 0 {
		b.divergeFrom(block)
	}
	return destBlock
}

func (b *Builder) isLet(e thir.ExprId) bool {
	switch k := b.thir.Expr(e).Kind.(type) {
	case *thir.ExprLet:
		return true
	case *thir.ExprScope:
		return b.isLet(k.Value)
	}
	return false
}
