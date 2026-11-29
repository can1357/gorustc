package mirbuild

import (
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// category is rustc's Category of an expression.
type category uint8

const (
	categoryNone category = iota // ExprScope: no category
	categoryPlace
	categoryConstant
	categoryRvalueInto
	categoryRvalueAs
)

func categoryOf(k thir.ExprKind) category {
	switch k.(type) {
	case *thir.ExprScope:
		return categoryNone
	case *thir.ExprField, *thir.ExprDeref, *thir.ExprIndex, *thir.ExprUpvarRef, *thir.ExprVarRef,
		*thir.ExprPlaceTypeAscription, *thir.ExprValueTypeAscription,
		*thir.ExprPlaceUnwrapUnsafeBinder, *thir.ExprValueUnwrapUnsafeBinder:
		return categoryPlace
	case *thir.ExprLogicalOp, *thir.ExprMatch, *thir.ExprIf, *thir.ExprLet, *thir.ExprNeverToAny,
		*thir.ExprValueExpr, *thir.AdtExpr, *thir.ExprBorrow, *thir.ExprRawBorrow, *thir.ExprYield,
		*thir.ExprCall, *thir.ExprByUse, *thir.InlineAsmExpr,
		*thir.ExprLoop, *thir.ExprLoopMatch, *thir.ExprBlock, *thir.ExprBreak, *thir.ExprContinue,
		*thir.ExprConstContinue, *thir.ExprReturn, *thir.ExprBecome:
		return categoryRvalueInto
	case *thir.ExprArray, *thir.ExprTuple, *thir.ClosureExpr, *thir.ExprUnary, *thir.ExprBinary,
		*thir.ExprCast, *thir.ExprPointerCoercion, *thir.ExprRepeat, *thir.ExprAssign, *thir.ExprAssignOp,
		*thir.ExprReborrow, *thir.ExprThreadLocalRef, *thir.ExprWrapUnsafeBinder:
		return categoryRvalueAs
	case *thir.ExprConstBlock, *thir.ExprLiteral, *thir.ExprNonHirLiteral, *thir.ExprZstLiteral,
		*thir.ExprConstParam, *thir.ExprStaticRef, *thir.ExprNamedConst:
		return categoryConstant
	}
	base.Bugf("mirbuild: unknown THIR expression %T", k)
	return categoryNone
}

func (b *Builder) asLocalOperand(block mir.BasicBlock, e thir.ExprId) (mir.BasicBlock, mir.Operand) {
	return b.asOperand(block, b.localTempLifetime(), e, mir.LocalInfo{}, needsTemporaryMaybe)
}

func (b *Builder) asLocalCallOperand(block mir.BasicBlock, e thir.ExprId) (mir.BasicBlock, mir.Operand) {
	return b.asCallOperand(block, b.localTempLifetime(), e)
}

// asOperand compiles e into an operand valid until the end of scope
// (rustc as_operand).
func (b *Builder) asOperand(block mir.BasicBlock, scope tempLifetime, e thir.ExprId, info mir.LocalInfo, nt needsTemporary) (mir.BasicBlock, mir.Operand) {
	expr := b.thir.Expr(e)
	if s, ok := expr.Kind.(*thir.ExprScope); ok {
		var op mir.Operand
		block = b.inScope(s.RegionScope, b.sourceInfo(expr.Span), explicitLint(s.HirId), func() mir.BasicBlock {
			var bb mir.BasicBlock
			bb, op = b.asOperand(block, scope, s.Value, info, nt)
			return bb
		})
		return block, op
	}
	cat := categoryOf(expr.Kind)
	if cat == categoryConstant && (nt == needsTemporaryNo || !b.needsDrop(expr.Ty)) {
		c := b.asConstant(expr)
		return block, b.cfg.constant(c)
	}
	var tmp mir.Local
	block, tmp = b.asTemp(block, scope, e, ty.Mut)
	if info.Kind != mir.LocalBoring {
		d := &b.localDecls[tmp]
		if d.Info.Kind == mir.LocalBoring || d.Info.Kind == mir.LocalBlockTailTemp {
			d.Info = info
		}
	}
	return block, mir.MoveOf(mir.PlaceFromLocal(tmp))
}

// asCallOperand is asOperand for call arguments, passing unsized values
// moved out of a box by reference (rustc as_call_operand).
func (b *Builder) asCallOperand(block mir.BasicBlock, scope tempLifetime, e thir.ExprId) (mir.BasicBlock, mir.Operand) {
	expr := b.thir.Expr(e)
	if s, ok := expr.Kind.(*thir.ExprScope); ok {
		var op mir.Operand
		block = b.inScope(s.RegionScope, b.sourceInfo(expr.Span), explicitLint(s.HirId), func() mir.BasicBlock {
			var bb mir.BasicBlock
			bb, op = b.asCallOperand(block, scope, s.Value)
			return bb
		})
		return block, op
	}
	if b.tcx.CrateFeatures(b.def.Krate).Enabled("unsized_fn_params") && !b.isSized(expr.Ty) {
		if d, ok := expr.Kind.(*thir.ExprDeref); ok {
			var tmp mir.Local
			block, tmp = b.asTemp(block, scope, d.Arg, ty.Mut)
			return block, mir.MoveOf(mir.NewPlace(tmp, mir.DerefElem))
		}
	}
	return b.asOperand(block, scope, e, mir.LocalInfo{}, needsTemporaryMaybe)
}

func (b *Builder) isSized(t *ty.Ty) bool { return b.tcx.IsSized(b.typingEnv, t) }

// asTemp compiles e into a fresh temporary (rustc as_temp).
func (b *Builder) asTemp(block mir.BasicBlock, tl tempLifetime, e thir.ExprId, m ty.Mutability) (mir.BasicBlock, mir.Local) {
	expr := b.thir.Expr(e)
	si := b.sourceInfo(expr.Span)
	if s, ok := expr.Kind.(*thir.ExprScope); ok {
		var l mir.Local
		block = b.inScope(s.RegionScope, si, explicitLint(s.HirId), func() mir.BasicBlock {
			var bb mir.BasicBlock
			bb, l = b.asTemp(block, tl, s.Value, m)
			return bb
		})
		return block, l
	}
	dedup := b.fixedTempsScope.ok && tl.ok && b.fixedTempsScope.s == tl.scope
	var tmp mir.Local
	found := false
	if dedup {
		tmp, found = b.fixedTemps[e]
	}
	if !found {
		decl := mir.NewLocalDecl(expr.Ty, expr.Span)
		if m == ty.Immut {
			decl = decl.Immutable()
		}
		switch k := expr.Kind.(type) {
		case *thir.ExprStaticRef:
			decl.Info = mir.LocalInfo{Kind: mir.LocalStaticRef, Def: k.DefId}
		case *thir.ExprThreadLocalRef:
			decl.Info = mir.LocalInfo{Kind: mir.LocalStaticRef, Def: k.DefId, IsThreadLocal: true}
		case *thir.ExprNamedConst:
			decl.Info = mir.LocalInfo{Kind: mir.LocalConstRef, Def: k.DefId}
		case *thir.ExprConstParam:
			decl.Info = mir.LocalInfo{Kind: mir.LocalConstRef, Def: k.DefId}
		default:
			if tail, ok := b.blockContext.currentlyInBlockTail(); ok {
				decl.Info = mir.LocalInfo{Kind: mir.LocalBlockTailTemp, TailResultIgnored: tail.ignores, Span: tail.span}
			} else if tl.ok && tl.scope.Data.Kind == thir.ScopeIfThenRescope {
				decl.Info = mir.LocalInfo{Kind: mir.LocalIfThenRescopeTemp}
			}
		}
		tmp = b.pushLocal(decl)
	}
	if dedup {
		if b.fixedTemps == nil {
			b.fixedTemps = make(map[thir.ExprId]mir.Local)
		}
		b.fixedTemps[e] = tmp
	}
	place := mir.PlaceFromLocal(tmp)
	needStorage := true
	switch k := expr.Kind.(type) {
	case *thir.ExprBreak, *thir.ExprContinue, *thir.ExprReturn:
		needStorage = false
	case *thir.ExprBlock:
		blk := b.thir.Block(k.Block)
		if !blk.HasExpr && !blk.TargetedByBreak && expr.Ty.IsNever() {
			needStorage = false
		}
	}
	if needStorage {
		b.cfg.push(block, mir.NewStorageLive(si, tmp))
		if tl.ok {
			b.scheduleDropStorage(expr.Span, tl.scope, tmp)
		}
	}
	block = b.exprIntoDest(place, block, e)
	if tl.ok {
		b.scheduleDropValue(expr.Span, tl.scope, tmp)
	}
	return block, tmp
}

// temporaryScope is rustc's ScopeTree::temporary_scope for a THIR
// expression's temp_scope_id.
func (b *Builder) temporaryScope(e thir.ExprId) tempLifetime {
	s, ok := b.regionScopeTree.TemporaryScope(b.thir.Expr(e).TempScopeId)
	return tempLifetime{s, ok}
}

// asConstant compiles a constant expression (rustc as_constant).
func (b *Builder) asConstant(expr *thir.Expr) mir.ConstOperand {
	if s, ok := expr.Kind.(*thir.ExprScope); ok {
		return b.asConstant(b.thir.Expr(s.Value))
	}
	return asConstantInner(b.tcx, expr)
}

func asConstantInner(tcx *middle.Ctxt, expr *thir.Expr) mir.ConstOperand {
	span, t := expr.Span, expr.Ty
	switch k := expr.Kind.(type) {
	case *thir.ExprLiteral:
		return mir.ConstOperand{Span: span, Const: litToMirConstant(tcx, &k.Lit, t, k.Neg, span)}
	case *thir.ExprNonHirLiteral:
		return mir.ConstOperand{Span: span, Const: mir.ScalarConst(mir.ScalarFromInt(k.Lit), t)}
	case *thir.ExprZstLiteral:
		return mir.ConstOperand{Span: span, Const: mir.ZeroSizedConst(t)}
	case *thir.ExprNamedConst:
		return mir.ConstOperand{Span: span, Const: mir.UnevaluatedOf(mir.UnevaluatedConst{Def: k.DefId, Args: k.Args}, t)}
	case *thir.ExprConstParam:
		return mir.ConstOperand{Span: span, Const: mir.TyConstOf(t, ty.NewParamConst(k.Param.Index, k.Param.Name))}
	case *thir.ExprConstBlock:
		return mir.ConstOperand{Span: span, Const: mir.UnevaluatedOf(mir.UnevaluatedConst{Def: k.Did, Args: k.Args}, t)}
	case *thir.ExprStaticRef:
		id := tcx.AllocMap().ReserveAndSetStaticAlloc(k.DefId)
		return mir.ConstOperand{Span: span, Const: mir.ScalarConst(mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(id)}), k.Ty)}
	}
	base.Bugf("mirbuild: expression is not a valid constant: %T", expr.Kind)
	return mir.ConstOperand{}
}

// ctfeAllocSalt is rustc's CTFE_ALLOC_SALT.
const ctfeAllocSalt = 0

func allocateBytesDedup(tcx *middle.Ctxt, data []byte) mir.AllocId {
	return tcx.AllocMap().ReserveAndSetMemoryDedup(mir.AllocationFromBytes(data, 1, ty.Immut), ctfeAllocSalt)
}

// litToMirConstant is rustc's lit_to_mir_constant.
func litToMirConstant(tcx *middle.Ctxt, lit *hir.Lit, t *ty.Ty, neg bool, span base.Span) mir.Const {
	litTy := t
	if t.Kind() == ty.Pat {
		litTy = t.Elem()
	}
	trunc := func(n base.Uint128) mir.ConstValue {
		size := primitiveSize(litTy)
		return mir.ScalarValue(mir.ScalarFromUint(truncate(n, size*8), uint8(size)))
	}
	var v mir.ConstValue
	switch {
	case lit.Kind == hir.LitStr && litTy.Kind() == ty.Ref && litTy.Elem().IsStr():
		v = mir.SliceValue(allocateBytesDedup(tcx, []byte(lit.Str)), uint64(len(lit.Str)))
	case lit.Kind == hir.LitByteStr && litTy.Kind() == ty.Ref && litTy.Elem().IsSlice():
		v = mir.SliceValue(allocateBytesDedup(tcx, []byte(lit.Str)), uint64(len(lit.Str)))
	case lit.Kind == hir.LitByteStr && litTy.Kind() == ty.Ref && litTy.Elem().IsArray():
		id := allocateBytesDedup(tcx, []byte(lit.Str))
		v = mir.ScalarValue(mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(id)}))
	case lit.Kind == hir.LitCStr && litTy.Kind() == ty.Ref && isLangItemAdt(tcx, litTy.Elem(), middle.LangItemCStr):
		v = mir.SliceValue(allocateBytesDedup(tcx, []byte(lit.Str)), uint64(len(lit.Str)))
	case lit.Kind == hir.LitByte && litTy.Kind() == ty.Uint && litTy.UintTy() == ty.U8:
		v = mir.ScalarValue(mir.ScalarFromUint(base.U128From64(uint64(lit.Byte)), 1))
	case lit.Kind == hir.LitInt && litTy.Kind() == ty.Uint && !neg:
		v = trunc(lit.Int)
	case lit.Kind == hir.LitInt && litTy.Kind() == ty.Int:
		n := lit.Int
		if neg {
			n = base.Uint128{}.Sub(n)
		}
		v = trunc(n)
	case lit.Kind == hir.LitFloat && litTy.Kind() == ty.Float:
		s, ok := parseFloatIntoScalar(lit.Str, litTy.FloatTy(), neg)
		if !ok {
			base.Bugf("mirbuild: invalid float literal %q of type %v", lit.Str, litTy)
		}
		v = mir.ScalarValue(mir.ScalarFromInt(s))
	case lit.Kind == hir.LitBool && litTy.Kind() == ty.Bool:
		v = mir.ConstValueFromBool(lit.Bool)
	case lit.Kind == hir.LitChar && litTy.Kind() == ty.Char:
		v = mir.ScalarValue(mir.ScalarFromUint(base.U128From64(uint64(lit.Char)), 4))
	default:
		base.Bugf("mirbuild: invalid lit/ty combination in lit_to_mir_constant: %v: %v", lit, t)
	}
	return mir.ValConst(v, t)
}

func isLangItemAdt(tcx *middle.Ctxt, t *ty.Ty, item middle.LangItem) bool {
	if t.Kind() != ty.Adt {
		return false
	}
	d, ok := tcx.LangItem(item)
	return ok && d == t.AdtDef().Did
}

func truncate(n base.Uint128, bits uint) base.Uint128 {
	if bits >= 128 {
		return n
	}
	return n.And(base.U128From64(1).Shl(bits).Sub(base.U128From64(1)))
}

// parseFloatIntoScalar is rustc's parse_float_into_scalar: the literal
// correctly rounded (to nearest, ties to even) to the float type.
func parseFloatIntoScalar(num string, ft ty.FloatTy, neg bool) (ty.ScalarInt, bool) {
	clean := strings.ReplaceAll(num, "_", "")
	switch ft {
	case ty.F32:
		// Out-of-range literals round to ±inf like Rust's str::parse
		// (ParseFloat reports that as ErrRange with the rounded value).
		f, err := strconv.ParseFloat(clean, 32)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return ty.ScalarInt{}, false
		}
		f32 := float32(f)
		if neg {
			f32 = -f32
		}
		return ty.NewScalarInt(base.U128From64(uint64(math.Float32bits(f32))), 4), true
	case ty.F64:
		f, err := strconv.ParseFloat(clean, 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return ty.ScalarInt{}, false
		}
		if neg {
			f = -f
		}
		return ty.NewScalarInt(base.U128From64(math.Float64bits(f)), 8), true
	case ty.F16:
		return parseIEEE(clean, 5, 10, neg, 2)
	}
	return parseIEEE(clean, 15, 112, neg, 16)
}

// parseIEEE rounds a decimal literal to the IEEE-754 binary format with
// expBits exponent and mantBits fraction bits, size bytes wide.
func parseIEEE(num string, expBits, mantBits uint, neg bool, size uint8) (ty.ScalarInt, bool) {
	r, ok := new(big.Rat).SetString(num)
	if !ok || r.Sign() < 0 {
		return ty.ScalarInt{}, false
	}
	var bits base.Uint128
	if r.Sign() != 0 {
		bias := int(1)<<(expBits-1) - 1
		emin, emax := 1-bias, bias
		n, d := r.Num(), r.Denom()
		// e = floor(log2 r).
		e := n.BitLen() - d.BitLen()
		if cmpShifted(n, d, e) < 0 {
			e--
		}
		sub := e < emin
		if sub {
			e = emin
		}
		// q = r / 2^(e-mantBits), rounded to nearest even.
		q := new(big.Rat).Set(r)
		sh := e - int(mantBits)
		if sh > 0 {
			q.Quo(q, new(big.Rat).SetInt(new(big.Int).Lsh(big.NewInt(1), uint(sh))))
		} else {
			q.Mul(q, new(big.Rat).SetInt(new(big.Int).Lsh(big.NewInt(1), uint(-sh))))
		}
		m, rem := new(big.Int).QuoRem(q.Num(), q.Denom(), new(big.Int))
		c := new(big.Int).Lsh(rem, 1).Cmp(q.Denom())
		if c > 0 || c == 0 && m.Bit(0) == 1 {
			m.Add(m, big.NewInt(1))
		}
		if m.BitLen() > int(mantBits)+1 {
			m.Rsh(m, 1)
			e++
		}
		biased := uint64(e + bias)
		if sub && m.BitLen() <= int(mantBits) {
			biased = 0
		}
		if e > emax {
			bits = lowMask(expBits).Shl(mantBits)
		} else {
			frac := base.U128From64(0)
			lo := new(big.Int).And(m, new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), mantBits), big.NewInt(1)))
			frac = base.Uint128{Hi: new(big.Int).Rsh(lo, 64).Uint64(), Lo: new(big.Int).And(lo, new(big.Int).SetUint64(math.MaxUint64)).Uint64()}
			bits = base.U128From64(biased).Shl(mantBits).Or(frac)
		}
	}
	if neg {
		bits = bits.Or(base.U128From64(1).Shl(expBits + mantBits))
	}
	return ty.NewScalarInt(bits, size), true
}

// cmpShifted compares n with d*2^e.
func cmpShifted(n, d *big.Int, e int) int {
	if e >= 0 {
		return n.Cmp(new(big.Int).Lsh(d, uint(e)))
	}
	return new(big.Int).Lsh(n, uint(-e)).Cmp(d)
}

func lowMask(n uint) base.Uint128 {
	return base.U128From64(1).Shl(n).Sub(base.U128From64(1))
}
