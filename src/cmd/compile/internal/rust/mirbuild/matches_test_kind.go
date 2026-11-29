package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_mir_build/src/builder/matches/test.rs: choosing and
// performing tests.

// pickTestForMatchPair returns the test deciding whether mp applies.
func (b *Builder) pickTestForMatchPair(mp *matchPairTree) test {
	if mp.isOr {
		base.Bugf("mirbuild: or-patterns should have already been handled")
	}
	tc := &mp.testableCase
	var k testKind
	switch tc.kind {
	case caseVariant:
		k = testKind{tag: testSwitch, adtDef: tc.adtDef}
	case caseConstant:
		switch tc.constKind {
		case constBool:
			k = testKind{tag: testIf}
		case constIntOrChar:
			k = testKind{tag: testSwitchInt}
		case constString:
			k = testKind{tag: testStringEq, value: tc.value}
		default:
			k = testKind{tag: testScalarEq, value: tc.value}
		}
	case caseRange:
		k = testKind{tag: testRange, rng: tc.rng}
	case caseSlice:
		k = testKind{tag: testSliceLen, len: tc.sliceLen, op: tc.sliceOp}
	case caseDeref:
		k = testKind{tag: testDeref, temp: tc.temp, mutability: tc.mutability}
	case caseNever:
		k = testKind{tag: testNever}
	}
	return test{span: mp.patternSpan, kind: k}
}

// valueConst is rustc Const::from_ty_value.
func valueConst(c *ty.Const) mir.Const { return mir.TyConstOf(c.Ty(), c) }

// performTest emits test on place in block, branching to the target
// blocks of its outcomes (otherwiseBlock for outcomes without one).
func (b *Builder) performTest(matchStartSpan, scrutineeSpan base.Span, block, otherwiseBlock mir.BasicBlock, place mir.Place, t *test, targetBlocks []branchBlock) {
	targetBlock := func(br testBranch) mir.BasicBlock {
		for _, tb := range targetBlocks {
			if tb.branch == br {
				return tb.block
			}
		}
		return otherwiseBlock
	}
	si := b.sourceInfo(t.span)

	switch t.kind.tag {
	case testSwitch:
		adt := t.kind.adtDef
		otherwise := targetBlock(failureBranch)
		blockOf := make(map[mir.VariantIdx]mir.BasicBlock, len(targetBlocks))
		for _, tb := range targetBlocks {
			if tb.branch.kind == branchVariant {
				blockOf[tb.branch.variant] = tb.block
			}
		}
		var values []base.Uint128
		var targets []mir.BasicBlock
		for i, d := range b.adtDiscriminants(adt) {
			if bb, ok := blockOf[mir.VariantIdx(i)]; ok {
				values = append(values, d.Val)
				targets = append(targets, bb)
			}
		}
		discrTy := adt.Repr.DiscrType().ToTy()
		discr := b.temp(discrTy, t.span)
		b.cfg.pushAssign(block, b.sourceInfo(scrutineeSpan), discr, b.cfg.a.discrs.put(mir.Discriminant{Place: place}))
		b.cfg.terminate(block, b.sourceInfo(matchStartSpan), b.cfg.a.switches.put(mir.SwitchInt{
			Discr:   mir.MoveOf(discr),
			Targets: b.cfg.switchTargets(values, targets, otherwise),
		}))

	case testSwitchInt:
		otherwise := targetBlock(failureBranch)
		var values []base.Uint128
		var targets []mir.BasicBlock
		for _, tb := range targetBlocks {
			if tb.branch.kind == branchConstant {
				values = append(values, tb.branch.value.ValTree().Leaf().Data())
				targets = append(targets, tb.block)
			}
		}
		b.cfg.terminate(block, b.sourceInfo(matchStartSpan), b.cfg.a.switches.put(mir.SwitchInt{
			Discr:   mir.CopyOf(place),
			Targets: b.cfg.switchTargets(values, targets, otherwise),
		}))

	case testIf:
		b.cfg.terminate(block, b.sourceInfo(matchStartSpan), b.cfg.newIf(mir.CopyOf(place), targetBlock(successBranch), targetBlock(failureBranch)))

	case testStringEq:
		success := targetBlock(successBranch)
		fail := targetBlock(failureBranch)
		refStrTy := ty.NewImmRef(ty.Types.Str)
		value := t.kind.value
		if !value.Ty().IsStr() {
			base.Bugf("mirbuild: unexpected value type for StringEq test: %v", value)
		}
		expected := b.literalOperand(t.span, valueConst(ty.NewValueConst(refStrTy, value.ValTree())))
		actualRef := b.temp(refStrTy, t.span)
		b.cfg.pushAssign(block, b.sourceInfo(t.span), actualRef, b.cfg.a.refs.put(mir.Ref{Kind: mir.BorrowShared, Place: place}))
		b.stringCompare(block, success, fail, si, expected, mir.CopyOf(actualRef))

	case testScalarEq:
		success := targetBlock(successBranch)
		fail := targetBlock(failureBranch)
		value := t.kind.value
		expectedTy := value.Ty()
		expected := b.literalOperand(t.span, valueConst(value))
		actual := place
		if value.Ty().Kind() == ty.Pat {
			baseTy := value.Ty().Elem()
			transmuted := b.temp(baseTy, t.span)
			b.cfg.pushAssign(block, b.sourceInfo(scrutineeSpan), transmuted, b.cfg.a.casts.put(mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: mir.CopyOf(actual), Ty: baseTy}))
			transmutedExpect := b.temp(baseTy, t.span)
			b.cfg.pushAssign(block, b.sourceInfo(t.span), transmutedExpect, b.cfg.a.casts.put(mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: expected, Ty: baseTy}))
			actual = transmuted
			expected = mir.CopyOf(transmutedExpect)
			expectedTy = baseTy
		}
		if !expectedTy.IsScalar() {
			base.Bugf("mirbuild: ScalarEq test on non-scalar type %v", expectedTy)
		}
		b.compare(block, success, fail, si, mir.BinEq, expected, mir.CopyOf(actual))

	case testRange:
		rng := t.kind.rng
		success := targetBlock(successBranch)
		fail := targetBlock(failureBranch)
		val := mir.CopyOf(place)
		var intermediate mir.BasicBlock
		switch {
		case !rng.Lo.IsFinite():
			intermediate = block
		case !rng.Hi.IsFinite():
			intermediate = success
		default:
			intermediate = b.cfg.startNewBlock()
		}
		if rng.Lo.IsFinite() {
			lo := b.literalOperand(t.span, valueConst(ty.NewValueConst(rng.Ty, rng.Lo.Value)))
			b.compare(block, intermediate, fail, si, mir.BinLe, lo, val)
		}
		if rng.Hi.IsFinite() {
			hi := b.literalOperand(t.span, valueConst(ty.NewValueConst(rng.Ty, rng.Hi.Value)))
			op := mir.BinLe
			if rng.End == hir.RangeExcluded {
				op = mir.BinLt
			}
			b.compare(intermediate, success, fail, si, op, val, hi)
		}

	case testSliceLen:
		actual := b.temp(ty.Types.Usize, t.span)
		lengthOp := b.lenOfSliceOrArray(block, place, t.span, si)
		b.cfg.pushAssign(block, si, actual, b.cfg.a.uses.put(mir.Use{Operand: lengthOp}))
		expected := b.pushUsize(block, si, t.kind.len)
		op := mir.BinEq
		if t.kind.op == sliceLenGreaterOrEqual {
			op = mir.BinGe
		}
		b.compare(block, targetBlock(successBranch), targetBlock(failureBranch), si, op, mir.MoveOf(actual), mir.MoveOf(expected))

	case testDeref:
		b.callDeref(block, targetBlock(successBranch), place, t.kind.mutability, b.placeTy(place), t.kind.temp, t.span)

	case testNever:
		b.cfg.terminate(block, si, &mir.Unreachable{})
	}
}

// adtDiscriminants returns the discriminants of an enum's variants.
func (b *Builder) adtDiscriminants(adt *ty.AdtDef) []ty.Discr {
	it := adt.Repr.DiscrType()
	size := uint64(8)
	if !it.Pointer {
		size = 1 << uint(it.Fixed)
	}
	return adt.Discriminants(func(d base.DefId) base.Uint128 {
		v, err := b.tcx.ConstEvalPoly(d)
		if err != nil {
			base.Bugf("mirbuild: explicit discriminant %v of %v failed to evaluate", d, adt.Did)
		}
		bits, ok := v.TryToBits(size)
		if !ok {
			base.Bugf("mirbuild: explicit discriminant %v of %v is not a scalar", d, adt.Did)
		}
		return bits
	})
}

// callDeref emits `temp = <ty as Deref>::deref(&place)` (or DerefMut).
func (b *Builder) callDeref(block, target mir.BasicBlock, place mir.Place, m ty.Mutability, t *ty.Ty, temp mir.Place, span base.Span) {
	item, method := middle.LangItemDeref, "deref"
	if m == ty.Mut {
		item, method = middle.LangItemDerefMut, "deref_mut"
	}
	si := b.sourceInfo(span)
	traitDef := b.tcx.RequireLangItem(item, span)
	fn := b.traitMethod(traitDef, method, ty.NewArgsFromTys(t))
	refSrc := b.temp(ty.NewRef(t, m), span)
	b.cfg.pushAssign(block, si, refSrc, b.cfg.a.refs.put(mir.Ref{Kind: refPatBorrowKind(m), Place: place}))
	b.cfg.terminate(block, si, b.cfg.a.calls.put(mir.Call{
		Func:        mir.ConstantOf(&mir.ConstOperand{Span: span, Const: fn}),
		Args:        []mir.Spanned[mir.Operand]{{Node: mir.MoveOf(refSrc), Span: span}},
		Destination: temp,
		Target:      target,
		Unwind:      mir.UnwindActionContinue,
		CallSource:  mir.CallMisc,
		FnSpan:      si.Span,
	}))
}

// compare emits `result = left op right` and branches on it.
func (b *Builder) compare(block, success, fail mir.BasicBlock, si mir.SourceInfo, op mir.BinOp, left, right mir.Operand) {
	result := b.temp(ty.Types.Bool, si.Span)
	b.cfg.pushAssign(block, si, result, b.cfg.a.binOps.put(mir.BinaryOp{Op: op, Lhs: left, Rhs: right}))
	b.cfg.terminate(block, si, mir.NewIf(mir.MoveOf(result), success, fail))
}

// stringCompare compares two `&str` with `<str as PartialEq>::eq`.
func (b *Builder) stringCompare(block, success, fail mir.BasicBlock, si mir.SourceInfo, expect, val mir.Operand) {
	strTy := ty.Types.Str
	eqDef := b.tcx.RequireLangItem(middle.LangItemPartialEq, si.Span)
	fn := b.traitMethod(eqDef, "eq", ty.NewArgsFromTys(strTy, strTy))
	eqResult := b.temp(ty.Types.Bool, si.Span)
	eqBlock := b.cfg.startNewBlock()
	b.cfg.terminate(block, si, b.cfg.a.calls.put(mir.Call{
		Func:        mir.ConstantOf(&mir.ConstOperand{Span: si.Span, Const: fn}),
		Args:        []mir.Spanned[mir.Operand]{{Node: val}, {Node: expect}},
		Destination: eqResult,
		Target:      eqBlock,
		Unwind:      mir.UnwindActionContinue,
		CallSource:  mir.CallMatchCmp,
		FnSpan:      si.Span,
	}))
	b.divergeFrom(block)
	b.cfg.terminate(eqBlock, si, mir.NewIf(mir.MoveOf(eqResult), success, fail))
}

// traitMethod returns the zero-sized fn item constant of the trait's
// method name instantiated with args.
func (b *Builder) traitMethod(traitDef base.DefId, name string, args ty.GenericArgs) mir.Const {
	for _, item := range b.tcx.AssociatedItems(traitDef).FilterByNameUnhygienic(name) {
		if item.IsFn() {
			return mir.ZeroSizedConst(b.tcx.TypeOfInstantiated(item.Def, args))
		}
	}
	base.Bugf("mirbuild: trait method %s not found", name)
	return mir.Const{}
}
