package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

func (b *Builder) asLocalRvalue(block mir.BasicBlock, e thir.ExprId) (mir.BasicBlock, mir.Rvalue) {
	return b.asRvalue(block, b.localTempLifetime(), e)
}

// asRvalue compiles e into an rvalue (rustc as_rvalue).
func (b *Builder) asRvalue(block mir.BasicBlock, scope tempLifetime, e thir.ExprId) (mir.BasicBlock, mir.Rvalue) {
	expr := b.thir.Expr(e)
	span := expr.Span
	si := b.sourceInfo(span)
	switch k := expr.Kind.(type) {
	case *thir.ExprThreadLocalRef:
		return block, &mir.ThreadLocalRef{Def: k.DefId}
	case *thir.ExprScope:
		var rv mir.Rvalue
		block = b.inScope(k.RegionScope, si, explicitLint(k.HirId), func() mir.BasicBlock {
			var bb mir.BasicBlock
			bb, rv = b.asRvalue(block, scope, k.Value)
			return bb
		})
		return block, rv
	case *thir.ExprRepeat:
		if n, ok := k.Count.TryToTargetUsize(); ok && n == 0 {
			return b.buildZeroRepeat(block, k.Value, scope, si)
		}
		var op mir.Operand
		block, op = b.asOperand(block, scope, k.Value, mir.LocalInfo{}, needsTemporaryNo)
		return block, b.cfg.a.repeats.put(mir.Repeat{Operand: op, Count: k.Count})
	case *thir.ExprBinary:
		var lhs, rhs mir.Operand
		block, lhs = b.asOperand(block, scope, k.Lhs, mir.LocalInfo{}, needsTemporaryMaybe)
		block, rhs = b.asOperand(block, scope, k.Rhs, mir.LocalInfo{}, needsTemporaryNo)
		return b.buildBinaryOp(block, binOpFromHir(k.Op), span, expr.Ty, lhs, rhs)
	case *thir.ExprUnary:
		var arg mir.Operand
		block, arg = b.asOperand(block, scope, k.Arg, mir.LocalInfo{}, needsTemporaryNo)
		op := mir.UnNot
		if k.Op == hir.UnNeg {
			op = mir.UnNeg
		}
		if b.checkOverflow && op == mir.UnNeg && expr.Ty.IsSigned() {
			minval := b.minvalLiteral(span, expr.Ty)
			isMin := b.temp(ty.Types.Bool, span)
			b.cfg.pushAssign(block, si, isMin, b.cfg.a.binOps.put(mir.BinaryOp{Op: mir.BinEq, Lhs: arg.ToCopy(), Rhs: minval}))
			block = b.assert(block, mir.MoveOf(isMin), false, b.cfg.a.assertMsgs.put(mir.AssertKind{Kind: mir.AssertOverflowNeg, A: arg.ToCopy()}), span)
		}
		return block, b.cfg.a.unOps.put(mir.UnaryOp{Op: op, Operand: arg})
	case *thir.ExprCast:
		src := b.thir.Expr(k.Source)
		var source mir.Operand
		var fromTy *ty.Ty
		if src.Ty.Kind() == ty.Adt && src.Ty.AdtDef().IsEnum() {
			discrTy := src.Ty.AdtDef().Repr.DiscrType().ToTy()
			var tmp mir.Local
			block, tmp = b.asTemp(block, scope, k.Source, ty.Immut)
			discr := b.temp(discrTy, src.Span)
			b.cfg.pushAssign(block, si, discr, b.cfg.a.discrs.put(mir.Discriminant{Place: mir.PlaceFromLocal(tmp)}))
			source, fromTy = mir.MoveOf(discr), discrTy
		} else {
			fromTy = src.Ty
			block, source = b.asOperand(block, scope, k.Source, mir.LocalInfo{}, needsTemporaryNo)
		}
		return block, b.cfg.a.casts.put(mir.Cast{Kind: mirCastKind(fromTy, expr.Ty), Operand: source, Ty: expr.Ty})
	case *thir.ExprPointerCoercion:
		var source mir.Operand
		block, source = b.asOperand(block, scope, k.Source, mir.LocalInfo{}, needsTemporaryNo)
		origin := mir.CoercionImplicit
		if k.IsFromAsCast {
			origin = mir.CoercionAsCast
		}
		return block, b.cfg.a.casts.put(mir.Cast{Kind: mir.PointerCoercionCast(k.Cast, origin), Operand: source, Ty: expr.Ty})
	case *thir.ExprArray:
		elTy := expr.Ty.SequenceElementType()
		ops := b.cfg.a.operands.slice(len(k.Fields))
		for i, f := range k.Fields {
			block, ops[i] = b.asOperand(block, scope, f, mir.LocalInfo{}, needsTemporaryMaybe)
		}
		return block, b.cfg.a.aggs.put(mir.Aggregate{Kind: b.cfg.a.aggKinds.put(mir.AggregateKind{Kind: mir.AggArray, Ty: elTy, ActiveField: mir.NoField}), Operands: ops})
	case *thir.ExprTuple:
		ops := b.cfg.a.operands.slice(len(k.Fields))
		for i, f := range k.Fields {
			block, ops[i] = b.asOperand(block, scope, f, mir.LocalInfo{}, needsTemporaryMaybe)
		}
		return block, b.cfg.a.aggs.put(mir.Aggregate{Kind: b.cfg.a.aggKinds.put(mir.AggregateKind{Kind: mir.AggTuple, ActiveField: mir.NoField}), Operands: ops})
	case *thir.ClosureExpr:
		ops := b.cfg.a.operands.slice(len(k.Upvars))
		for i, up := range k.Upvars {
			ue := b.thir.Expr(up)
			if categoryOf(ue.Kind) == categoryPlace {
				var p mir.Place
				block, p = b.asPlace(block, up)
				ops[i] = b.consumeByCopyOrMove(p)
				continue
			}
			if bw, ok := ue.Kind.(*thir.ExprBorrow); ok && bw.BorrowKind == thir.BorrowMut {
				block, ops[i] = b.limitCaptureMutability(ue.Span, ue.Ty, scope, block, bw.Arg)
				continue
			}
			block, ops[i] = b.asOperand(block, scope, up, mir.LocalInfo{}, needsTemporaryMaybe)
		}
		ak := b.cfg.a.aggKinds.put(mir.AggregateKind{Def: k.ClosureId, Args: k.Args.Args, ActiveField: mir.NoField})
		switch k.Args.Kind {
		case ty.UpvarArgsClosure:
			ak.Kind = mir.AggClosure
		case ty.UpvarArgsCoroutine:
			ak.Kind = mir.AggCoroutine
		default:
			ak.Kind = mir.AggCoroutineClosure
		}
		return block, b.cfg.a.aggs.put(mir.Aggregate{Kind: ak, Operands: ops})
	case *thir.ExprAssign, *thir.ExprAssignOp:
		block = b.stmtExpr(block, e, optScope{})
		return block, b.cfg.a.uses.put(mir.Use{Operand: b.cfg.zeroSized(ty.Types.Unit, span)})
	case *thir.ExprLiteral, *thir.ExprNamedConst, *thir.ExprNonHirLiteral, *thir.ExprZstLiteral,
		*thir.ExprConstParam, *thir.ExprConstBlock, *thir.ExprStaticRef:
		c := b.asConstant(expr)
		return block, b.cfg.a.uses.put(mir.Use{Operand: b.cfg.constant(c)})
	case *thir.ExprWrapUnsafeBinder:
		var op mir.Operand
		block, op = b.asOperand(block, scope, k.Source, mir.LocalInfo{}, needsTemporaryMaybe)
		return block, &mir.WrapUnsafeBinder{Operand: op, Ty: expr.Ty}
	case *thir.ExprByUse:
		var op mir.Operand
		block, op = b.asOperand(block, scope, k.Expr, mir.LocalInfo{}, needsTemporaryNo)
		return block, b.cfg.a.uses.put(mir.Use{Operand: op})
	case *thir.ExprReborrow:
		var tmp mir.Local
		block, tmp = b.asTemp(block, scope, k.Source, k.Mutability)
		return block, &mir.Reborrow{Ty: k.Target, Mutability: k.Mutability, Place: mir.PlaceFromLocal(tmp)}
	}
	var op mir.Operand
	block, op = b.asOperand(block, scope, e, mir.LocalInfo{}, needsTemporaryNo)
	return block, b.cfg.a.uses.put(mir.Use{Operand: op})
}

// binOpFromHir maps a non-lazy HIR binary operator to the MIR operator.
func binOpFromHir(op hir.BinOpKind) mir.BinOp {
	switch op {
	case hir.BinAdd:
		return mir.BinAdd
	case hir.BinSub:
		return mir.BinSub
	case hir.BinMul:
		return mir.BinMul
	case hir.BinDiv:
		return mir.BinDiv
	case hir.BinRem:
		return mir.BinRem
	case hir.BinBitXor:
		return mir.BinBitXor
	case hir.BinBitAnd:
		return mir.BinBitAnd
	case hir.BinBitOr:
		return mir.BinBitOr
	case hir.BinShl:
		return mir.BinShl
	case hir.BinShr:
		return mir.BinShr
	case hir.BinEq:
		return mir.BinEq
	case hir.BinLt:
		return mir.BinLt
	case hir.BinLe:
		return mir.BinLe
	case hir.BinNe:
		return mir.BinNe
	case hir.BinGe:
		return mir.BinGe
	case hir.BinGt:
		return mir.BinGt
	}
	base.Bugf("mirbuild: lazy operator %v reached binary op lowering", op)
	return 0
}

// binOpFromAssignOp maps a compound assignment to its MIR operator.
func binOpFromAssignOp(op hir.AssignOpKind) mir.BinOp {
	return [...]mir.BinOp{mir.BinAdd, mir.BinSub, mir.BinMul, mir.BinDiv, mir.BinRem, mir.BinBitXor, mir.BinBitAnd, mir.BinBitOr, mir.BinShl, mir.BinShr}[op]
}

// buildBinaryOp emits op with its overflow, shift and division checks
// (rustc build_binary_op).
func (b *Builder) buildBinaryOp(block mir.BasicBlock, op mir.BinOp, span base.Span, t *ty.Ty, lhs, rhs mir.Operand) (mir.BasicBlock, mir.Rvalue) {
	si := b.sourceInfo(span)
	boolTy := ty.Types.Bool
	switch {
	case (op == mir.BinAdd || op == mir.BinSub || op == mir.BinMul) && b.checkOverflow && t.IsIntegral():
		resultTup := ty.NewTup(t, boolTy)
		result := b.temp(resultTup, span)
		ow, _ := op.WrappingToOverflowing()
		b.cfg.pushAssign(block, si, result, b.cfg.a.binOps.put(mir.BinaryOp{Op: ow, Lhs: lhs.ToCopy(), Rhs: rhs.ToCopy()}))
		val := result.ProjectDeeper(mir.FieldElem(0, t))
		of := result.ProjectDeeper(mir.FieldElem(1, boolTy))
		block = b.assert(block, mir.MoveOf(of), false, b.cfg.a.assertMsgs.put(mir.AssertKind{Kind: mir.AssertOverflow, Op: op, A: lhs, B: rhs}), span)
		return block, b.cfg.a.uses.put(mir.Use{Operand: mir.MoveOf(val)})
	case (op == mir.BinShl || op == mir.BinShr) && b.checkOverflow && t.IsIntegral():
		lhsBits := primitiveSize(t) * 8
		rhsTy := b.operandTy(rhs)
		rhsSize := primitiveSize(rhsTy)
		var unsignedRhs mir.Operand
		var unsignedTy *ty.Ty
		switch rhsTy.Kind() {
		case ty.Uint:
			unsignedRhs, unsignedTy = rhs.ToCopy(), rhsTy
		case ty.Int:
			unsignedTy = ty.NewUint(rhsTy.IntTy().ToUnsigned())
			rt := b.temp(unsignedTy, span)
			b.cfg.pushAssign(block, si, rt, b.cfg.a.casts.put(mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: rhs.ToCopy(), Ty: unsignedTy}))
			unsignedRhs = mir.MoveOf(rt)
		default:
			base.Bugf("mirbuild: only integers are shiftable")
		}
		bitsOp := b.cfg.constant(mir.ConstOperand{Span: span, Const: mir.ScalarConst(mir.ScalarFromUint(base.U128From64(uint64(lhsBits)), uint8(rhsSize)), unsignedTy)})
		inbounds := b.temp(boolTy, span)
		b.cfg.pushAssign(block, si, inbounds, b.cfg.a.binOps.put(mir.BinaryOp{Op: mir.BinLt, Lhs: unsignedRhs, Rhs: bitsOp}))
		block = b.assert(block, mir.MoveOf(inbounds), true, b.cfg.a.assertMsgs.put(mir.AssertKind{Kind: mir.AssertOverflow, Op: op, A: lhs.ToCopy(), B: rhs.ToCopy()}), span)
		return block, b.cfg.a.binOps.put(mir.BinaryOp{Op: op, Lhs: lhs, Rhs: rhs})
	case (op == mir.BinDiv || op == mir.BinRem) && t.IsIntegral():
		zeroErr := b.cfg.a.assertMsgs.put(mir.AssertKind{Kind: mir.AssertDivisionByZero, A: lhs.ToCopy()})
		if op == mir.BinRem {
			zeroErr.Kind = mir.AssertRemainderByZero
		}
		overflowErr := b.cfg.a.assertMsgs.put(mir.AssertKind{Kind: mir.AssertOverflow, Op: op, A: lhs.ToCopy(), B: rhs.ToCopy()})
		isZero := b.temp(boolTy, span)
		zero := b.zeroLiteral(span, t)
		b.cfg.pushAssign(block, si, isZero, b.cfg.a.binOps.put(mir.BinaryOp{Op: mir.BinEq, Lhs: rhs.ToCopy(), Rhs: zero}))
		block = b.assert(block, mir.MoveOf(isZero), false, zeroErr, span)
		if t.IsSigned() {
			neg1 := b.neg1Literal(span, t)
			min := b.minvalLiteral(span, t)
			isNeg1 := b.temp(boolTy, span)
			isMin := b.temp(boolTy, span)
			of := b.temp(boolTy, span)
			b.cfg.pushAssign(block, si, isNeg1, b.cfg.a.binOps.put(mir.BinaryOp{Op: mir.BinEq, Lhs: rhs.ToCopy(), Rhs: neg1}))
			b.cfg.pushAssign(block, si, isMin, b.cfg.a.binOps.put(mir.BinaryOp{Op: mir.BinEq, Lhs: lhs.ToCopy(), Rhs: min}))
			b.cfg.pushAssign(block, si, of, b.cfg.a.binOps.put(mir.BinaryOp{Op: mir.BinBitAnd, Lhs: mir.MoveOf(isNeg1), Rhs: mir.MoveOf(isMin)}))
			block = b.assert(block, mir.MoveOf(of), false, overflowErr, span)
		}
		return block, b.cfg.a.binOps.put(mir.BinaryOp{Op: op, Lhs: lhs, Rhs: rhs})
	}
	return block, b.cfg.a.binOps.put(mir.BinaryOp{Op: op, Lhs: lhs, Rhs: rhs})
}

// checkConstness probes through unsizing operations that can be
// const-folded (rustc check_constness).
func (b *Builder) checkConstness(k thir.ExprKind) bool {
	for {
		switch x := k.(type) {
		case *thir.ExprValueTypeAscription:
			k = b.thir.Expr(x.Source).Kind
		case *thir.ExprValueExpr:
			k = b.thir.Expr(x.Source).Kind
		case *thir.ExprPointerCoercion:
			if x.Cast.Kind != ty.Unsize {
				return false
			}
			k = b.thir.Expr(x.Source).Kind
		case *thir.ExprScope:
			k = b.thir.Expr(x.Value).Kind
		default:
			return categoryOf(k) == categoryConstant
		}
	}
}

func (b *Builder) buildZeroRepeat(block mir.BasicBlock, value thir.ExprId, scope tempLifetime, outer mir.SourceInfo) (mir.BasicBlock, mir.Rvalue) {
	ve := b.thir.Expr(value)
	elemTy := ve.Ty
	if !b.checkConstness(ve.Kind) {
		var op mir.Operand
		block, op = b.asOperand(block, scope, value, mir.LocalInfo{}, needsTemporaryNo)
		if op.Kind == mir.OpMove {
			success := b.cfg.startNewBlock()
			b.cfg.terminate(block, outer, b.cfg.a.drops.put(mir.Drop{Place: op.Place, Target: success, Unwind: mir.UnwindActionContinue, Drop: mir.NoBlock}))
			b.divergeFrom(block)
			block = success
		}
		b.recordOperandsMoved([]mir.Spanned[mir.Operand]{{Node: op}})
	}
	return block, b.cfg.a.aggs.put(mir.Aggregate{Kind: b.cfg.a.aggKinds.put(mir.AggregateKind{Kind: mir.AggArray, Ty: elemTy, ActiveField: mir.NoField})})
}

// limitCaptureMutability turns a mutable-borrow capture of an immutable
// variable into a unique borrow (rustc limit_capture_mutability). MIR does
// not distinguish ClosureCapture borrows from plain mutable borrows.
func (b *Builder) limitCaptureMutability(span base.Span, upvarTy *ty.Ty, scope tempLifetime, block mir.BasicBlock, arg thir.ExprId) (mir.BasicBlock, mir.Operand) {
	si := b.sourceInfo(span)
	tmp := b.pushLocal(mir.NewLocalDecl(upvarTy, span))
	b.cfg.push(block, mir.NewStorageLive(si, tmp))
	block, pb := b.asPlaceBuilder(block, arg)
	argPlace := pb.toPlace(b)
	b.cfg.pushAssign(block, si, mir.PlaceFromLocal(tmp), b.cfg.a.refs.put(mir.Ref{Kind: mir.BorrowMut, Place: argPlace}))
	if scope.ok {
		b.scheduleDropStorage(span, scope.scope, tmp)
		b.scheduleDropValue(span, scope.scope, tmp)
	}
	return block, mir.MoveOf(mir.PlaceFromLocal(tmp))
}

func (b *Builder) neg1Literal(span base.Span, t *ty.Ty) mir.Operand {
	bits := primitiveSize(t) * 8
	return b.literalOperand(span, b.constFromBits(truncate(base.Uint128{}.Not(), bits), t))
}

func (b *Builder) minvalLiteral(span base.Span, t *ty.Ty) mir.Operand {
	bits := primitiveSize(t) * 8
	return b.literalOperand(span, b.constFromBits(base.U128From64(1).Shl(bits-1), t))
}

// castTyKind is rustc's CastTy.
type castTyKind uint8

const (
	castNone castTyKind = iota
	castInt
	castBool
	castChar
	castCEnum
	castFloat
	castPtr
	castFnPtr
)

func castTyOf(t *ty.Ty) castTyKind {
	switch t.Kind() {
	case ty.Bool:
		return castBool
	case ty.Char:
		return castChar
	case ty.Int, ty.Uint:
		return castInt
	case ty.Float:
		return castFloat
	case ty.Adt:
		if a := t.AdtDef(); a.IsEnum() && a.IsPayloadfree() {
			return castCEnum
		}
	case ty.RawPtr:
		return castPtr
	case ty.FnPtr:
		return castFnPtr
	}
	return castNone
}

func (k castTyKind) isIntLike() bool {
	return k == castInt || k == castCEnum || k == castBool || k == castChar
}

// mirCastKind is rustc's mir_cast_kind.
func mirCastKind(from, to *ty.Ty) mir.CastKind {
	f, c := castTyOf(from), castTyOf(to)
	switch {
	case f.isIntLike() && c.isIntLike():
		return mir.SimpleCast(mir.CastIntToInt)
	case (f == castPtr || f == castFnPtr) && c == castInt:
		return mir.SimpleCast(mir.CastPointerExposeProvenance)
	case f == castInt && c == castPtr:
		return mir.SimpleCast(mir.CastPointerWithExposedProvenance)
	case f == castFnPtr && c == castPtr:
		return mir.SimpleCast(mir.CastFnPtrToPtr)
	case f == castFloat && c == castInt:
		return mir.SimpleCast(mir.CastFloatToInt)
	case f == castInt && c == castFloat:
		return mir.SimpleCast(mir.CastIntToFloat)
	case f == castFloat && c == castFloat:
		return mir.SimpleCast(mir.CastFloatToFloat)
	case f == castPtr && c == castPtr:
		return mir.SimpleCast(mir.CastPtrToPtr)
	}
	base.Bugf("mirbuild: attempting to cast non-castable types %v and %v", from, to)
	return mir.CastKind{}
}
