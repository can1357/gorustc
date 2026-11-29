package consteval

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Statements, rvalues and the simple terminators (rustc interpret/step.rs).

func (ecx *interp) evalStatement(s *mir.Statement) {
	switch s.Kind {
	case mir.StmtAssign:
		ecx.evalRvalueIntoPlace(s.Rvalue, s.Place)
	case mir.StmtSetDiscriminant:
		ecx.writeDiscriminant(mir.VariantIdx(s.VariantIndex), ecx.evalPlace(s.Place))
	case mir.StmtStorageLive:
		ecx.storageLive(s.Local)
	case mir.StmtStorageDead:
		ecx.storageDead(s.Local)
	case mir.StmtIntrinsic:
		ecx.evalNonDivergingIntrinsic(s.Intrinsic)
	case mir.StmtConstEvalCounter, mir.StmtNop:
	default:
		base.Bugf("consteval: statement kind %d", s.Kind)
	}
}

// evalNonDivergingIntrinsic runs `assume` and `copy_nonoverlapping`
// statements (rustc eval_nondiverging_intrinsic).
func (ecx *interp) evalNonDivergingIntrinsic(in *mir.NonDivergingIntrinsic) {
	switch in.Kind {
	case mir.IntrinsicAssume:
		if !ecx.readBool(ecx.evalOperand(&in.Src)) {
			ecx.throwf("`assume` called with `false`")
		}
	case mir.IntrinsicCopyNonOverlapping:
		src := ecx.evalOperand(&in.Src)
		dst := ecx.evalOperand(&in.Dst)
		ecx.copyIntrinsic(src, dst, ecx.evalOperand(&in.Count), true)
	}
}

// fastScalar returns the value of an operand that is a scalar held
// directly by an unprojected immediate local or a scalar constant of
// monomorphic type, without building an opTy (the interpreter's hot path).
func (ecx *interp) fastScalar(op *mir.Operand) (mir.Scalar, *ty.Ty, bool) {
	switch op.Kind {
	case mir.OpCopy, mir.OpMove:
		if !op.Place.Projection.IsEmpty() {
			return mir.Scalar{}, nil, false
		}
		fi := len(ecx.stack) - 1
		ls := ecx.local(fi, op.Place.Local)
		if !ls.live || ls.inMem || ls.imm.kind != immScalar {
			return mir.Scalar{}, nil, false
		}
		return ls.imm.a, ecx.localLayout(fi, op.Place.Local).Ty, true
	case mir.OpConstant:
		c := &op.Const.Const
		if c.Kind == mir.ConstVal && c.Val.Kind == mir.ConstValScalar && c.Ty.Flags()&monoFlags == 0 {
			return c.Val.Scalar, c.Ty, true
		}
	}
	return mir.Scalar{}, nil, false
}

// fastDest returns the state of an unprojected local destination that
// holds immediates of type t, or nil.
func (ecx *interp) fastDest(place mir.Place, t *ty.Ty) *localState {
	if !place.Projection.IsEmpty() {
		return nil
	}
	fi := len(ecx.stack) - 1
	ls := ecx.local(fi, place.Local)
	if !ls.live || ls.inMem {
		return nil
	}
	l := ecx.localLayout(fi, place.Local)
	if t != nil && l.Ty != t || !isImmLayout(l) {
		return nil
	}
	return ls
}

// sizeOfInt returns the byte size of an integer type.
func sizeOfInt(t *ty.Ty) uint8 {
	if t.Kind() == ty.Int {
		return uint8(t.IntTy().BitWidth() / 8)
	}
	return uint8(t.UintTy().BitWidth() / 8)
}

func isScalarPrim(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Int, ty.Uint, ty.Bool, ty.Char, ty.Float:
		return true
	}
	return false
}

func (ecx *interp) evalRvalueIntoPlace(rv mir.Rvalue, place mir.Place) {
	switch rv := rv.(type) {
	case *mir.BinaryOp:
		if a, at, ok := ecx.fastScalar(&rv.Lhs); ok && isScalarPrim(at) {
			if b, bt, ok := ecx.fastScalar(&rv.Rhs); ok {
				if ls := ecx.fastDest(place, nil); ls != nil {
					if !a.IsPtr && !b.IsPtr && (at.Kind() == ty.Int || at.Kind() == ty.Uint) {
						res, overflow, ub := binaryIntOp(rv.Op, a.Int, at.Kind() == ty.Int, b.Int, bt.Kind() == ty.Int)
						if ub != "" {
							ecx.throwf("%s", ub)
						}
						im := &ls.imm
						im.a.IsPtr, im.a.Int = false, res
						if rv.Op.IsOverflowing() {
							im.kind = immPair
							im.b.IsPtr, im.b.Int = false, ty.ScalarIntFromBool(overflow)
						} else {
							im.kind = immScalar
						}
						return
					}
					ls.imm = ecx.binaryScalarOp(rv.Op, a, at, b, bt)
					return
				}
			}
		}
	case *mir.Use:
		if s, t, ok := ecx.fastScalar(&rv.Operand); ok {
			if ls := ecx.fastDest(place, t); ls != nil {
				ls.imm.kind, ls.imm.a = immScalar, s
				return
			}
		}
	}
	dest := ecx.evalPlace(place)
	switch rv := rv.(type) {
	case *mir.Use:
		ecx.copyOp(ecx.evalOperand(&rv.Operand), dest)
	case *mir.CopyForDeref:
		ecx.copyOp(ecx.evalPlaceToOp(rv.Place), dest)
	case *mir.BinaryOp:
		l := ecx.evalOperand(&rv.Lhs)
		r := ecx.evalOperand(&rv.Rhs)
		ecx.writeImm(ecx.binaryOp(rv.Op, l, r), dest)
	case *mir.UnaryOp:
		ecx.writeImm(ecx.unaryOp(rv.Op, ecx.evalOperand(&rv.Operand)), dest)
	case *mir.Aggregate:
		ecx.writeAggregate(rv, dest)
	case *mir.Repeat:
		ecx.writeRepeat(&rv.Operand, dest)
	case *mir.Ref:
		mp := ecx.forceAllocation(ecx.evalPlace(rv.Place))
		if rv.Kind == mir.BorrowShared {
			mp.ptr.Prov = ecx.retagSharedRef(mp.ptr.Prov, dest.lay.Ty)
		}
		ecx.writeImm(mp.toRef(), dest)
	case *mir.RawPtr:
		mp := ecx.forceAllocation(ecx.evalPlace(rv.Place))
		ecx.writeImm(mp.toRef(), dest)
	case *mir.Reborrow:
		ecx.copyOp(ecx.evalPlaceToOp(rv.Place), dest)
	case *mir.ThreadLocalRef:
		ecx.throwf("cannot access thread local static `%s`", ecx.tcx.DefPathStr(rv.Def))
	case *mir.Cast:
		if rv.Kind.Kind == mir.CastIntToInt && rv.Ty.Flags()&monoFlags == 0 {
			if s, st, ok := ecx.fastScalar(&rv.Operand); ok && !s.IsPtr && (st.Kind() == ty.Int || st.Kind() == ty.Uint) &&
				(rv.Ty.Kind() == ty.Int || rv.Ty.Kind() == ty.Uint) && dest.lay.Ty == rv.Ty {
				ecx.writeImm(immFromScalar(scalarFromInt(castIntToInt(s.Int, st.Kind() == ty.Int, sizeOfInt(rv.Ty)))), dest)
				return
			}
		}
		src := ecx.evalOperand(&rv.Operand)
		ecx.cast(src, rv.Kind, ecx.monoTy(ecx.frame().info, rv.Ty), dest)
	case *mir.Discriminant:
		op := ecx.evalPlaceToOp(rv.Place)
		v := ecx.readDiscriminant(op)
		ecx.writeImm(immFromScalar(ecx.discriminantForVariant(op.lay.Ty, v)), dest)
	case *mir.WrapUnsafeBinder:
		ecx.copyOp(ecx.evalOperand(&rv.Operand), dest)
	default:
		base.Bugf("consteval: rvalue %T", rv)
	}
}

// retagSharedRef marks the provenance of a fresh shared reference of type
// refTy: immutable if the pointee is Freeze, else shared-ref (rustc
// CompileTimeMachine::retag_ptr_value, which const eval applies to every
// `&` rvalue).
func (ecx *interp) retagSharedRef(p mir.CtfeProvenance, refTy *ty.Ty) mir.CtfeProvenance {
	if p == 0 || p.Immutable() || refTy.Kind() != ty.Ref || refTy.Mutbl() != ty.Immut {
		return p
	}
	if ecx.tcx.IsFreeze(ecx.env, refTy.Elem()) {
		return p.AsImmutable()
	}
	return p.AsSharedRef()
}

// writeAggregate builds an aggregate in dest (rustc write_aggregate).
func (ecx *interp) writeAggregate(rv *mir.Aggregate, dest placeTy) {
	k := rv.Kind
	if k.Kind == mir.AggRawPtr {
		data := ecx.readPointer(ecx.evalOperand(&rv.Operands[0]))
		meta := ecx.evalOperand(&rv.Operands[1])
		imm := immFromScalar(ptrScalar(data))
		if meta.lay.Size != 0 {
			imm = immFromPair(ptrScalar(data), ecx.readScalarOp(meta))
		}
		ecx.writeImm(imm, dest)
		return
	}
	variant := mir.VariantIdx(0)
	vdest := dest
	if k.Kind == mir.AggAdt {
		variant = k.Variant
		if dest.lay.Ty.IsEnum() {
			vdest = memPlace(ecx.forceAllocation(dest), ecx.variantLayout(dest.lay, int(variant)))
		}
	}
	// Single-field immediates: write the field value directly when the
	// aggregate has the field's representation (newtypes, 1-tuples).
	if vdest.isLocal && len(rv.Operands) == 1 && k.ActiveField == mir.NoField && !dest.lay.Ty.IsEnum() {
		op := ecx.evalOperand(&rv.Operands[0])
		off := uint64(vdest.lay.Fields.Offset(0))
		if off == 0 && op.lay.Size == vdest.lay.Size && isImmLayout(vdest.lay) && op.isImm && reprCompatible(op.lay, vdest.lay) {
			ecx.writeImm(op.imm, vdest)
			return
		}
		ecx.writeField(vdest, 0, op)
		return
	}
	if vdest.isLocal && isImmLayout(vdest.lay) && vdest.lay.BackendRepr.Kind == layout.ReprScalarPair && len(rv.Operands) == 2 && k.ActiveField == mir.NoField {
		if ecx.writePairAggregate(rv, vdest) {
			return
		}
	}
	for i := range rv.Operands {
		f := i
		if k.ActiveField != mir.NoField {
			f = int(k.ActiveField)
		}
		ecx.writeField(vdest, f, ecx.evalOperand(&rv.Operands[i]))
	}
	ecx.writeDiscriminant(variant, dest)
}

// writePairAggregate writes a two-field aggregate of ScalarPair layout
// into an immediate local without going through memory.
func (ecx *interp) writePairAggregate(rv *mir.Aggregate, dest placeTy) bool {
	l := dest.lay
	o0, o1 := uint64(l.Fields.Offset(0)), uint64(l.Fields.Offset(1))
	a := ecx.evalOperand(&rv.Operands[0])
	b := ecx.evalOperand(&rv.Operands[1])
	if !a.isImm || !b.isImm || a.imm.kind != immScalar || b.imm.kind != immScalar {
		return false
	}
	r := l.BackendRepr
	switch {
	case o0 == 0 && o1 == uint64(r.BOffset) && uint64(a.lay.Size) == uint64(r.A.Size()) && uint64(b.lay.Size) == uint64(r.B.Size()):
		ecx.writeImm(immFromPair(a.imm.a, b.imm.a), dest)
	case o1 == 0 && o0 == uint64(r.BOffset) && uint64(b.lay.Size) == uint64(r.A.Size()) && uint64(a.lay.Size) == uint64(r.B.Size()):
		ecx.writeImm(immFromPair(b.imm.a, a.imm.a), dest)
	default:
		return false
	}
	return true
}

// writeField copies op into field f of dest.
func (ecx *interp) writeField(dest placeTy, f int, op opTy) {
	mp := ecx.forceAllocation(dest)
	fmp, fl := ecx.projectFieldMem(mp, dest.lay, f)
	ecx.copyOp(op, memPlace(fmp, fl))
}

// writeRepeat fills the array dest with copies of an operand (rustc
// write_repeat).
func (ecx *interp) writeRepeat(op *mir.Operand, dest placeTy) {
	src := ecx.evalOperand(op)
	mp := ecx.forceAllocation(dest)
	n := ecx.lenOf(mp, dest.lay)
	if n == 0 {
		return
	}
	el := ecx.elemLayout(dest.lay)
	ecx.copyOp(src, memPlace(mp, el))
	size := uint64(el.Size)
	ecx.memCopy(mp.ptr, wrappingOffset(mp.ptr, size), size, n-1, true)
}

// evalTerminator executes a terminator (rustc eval_terminator).
func (ecx *interp) evalTerminator(t *mir.Terminator) {
	switch k := t.Kind.(type) {
	case *mir.Return:
		ecx.returnFromFrame()
	case *mir.Goto:
		ecx.goToBlock(k.Target)
	case *mir.SwitchInt:
		var d ty.ScalarInt
		if s, _, ok := ecx.fastScalar(&k.Discr); ok {
			d = ecx.scalarInt(s)
		} else {
			d = ecx.readIntOp(ecx.evalOperand(&k.Discr))
		}
		bits := uint(d.Size()) * 8
		v := d.Data()
		target := k.Targets.Otherwise()
		for i, x := range k.Targets.Values {
			if x.Truncate(bits) == v {
				target = k.Targets.Targets[i]
				break
			}
		}
		ecx.goToBlock(target)
	case *mir.Call:
		ecx.evalCall(k)
	case *mir.TailCall:
		ecx.evalTailCall(k)
	case *mir.Drop:
		ecx.evalDrop(k)
	case *mir.Assert:
		cond := ecx.readBool(ecx.evalOperand(&k.Cond))
		if cond == k.Expected {
			ecx.goToBlock(k.Target)
			return
		}
		ecx.throwf("%s", ecx.assertMessage(k.Msg))
	case *mir.Unreachable:
		ecx.throwf("entering unreachable code")
	case *mir.UnwindTerminate:
		ecx.throwf("%s", k.Reason.AsStr())
	case *mir.UnwindResume:
		ecx.throwf("unwinding is not supported during const evaluation")
	case *mir.InlineAsm:
		ecx.throwf("inline assembly is not supported")
	default:
		base.Bugf("consteval: terminator %s should have been eliminated by MIR passes", t.Kind.Name())
	}
}

// assertMessage formats a failed assertion as rustc's Display for
// AssertKind<ConstInt>.
func (ecx *interp) assertMessage(m *mir.AssertKind) string {
	val := func(op *mir.Operand) string {
		o := ecx.evalOperand(op)
		return constIntString(ecx.readIntOp(o), o.lay.Ty)
	}
	dbg := func(op *mir.Operand) string {
		o := ecx.evalOperand(op)
		s := ecx.readIntOp(o)
		if o.lay.Ty.Kind() == ty.Int {
			return s.Signed().BigSigned().String()
		}
		return s.Data().String()
	}
	switch m.Kind {
	case mir.AssertBoundsCheck:
		return fmt.Sprintf("index out of bounds: the length is %s but the index is %s", dbg(&m.A), dbg(&m.B))
	case mir.AssertOverflow:
		switch m.Op {
		case mir.BinShl:
			return fmt.Sprintf("attempt to shift left by `%s`, which would overflow", val(&m.B))
		case mir.BinShr:
			return fmt.Sprintf("attempt to shift right by `%s`, which would overflow", val(&m.B))
		}
		return fmt.Sprintf("attempt to compute `%s %s %s`, which would overflow", val(&m.A), m.Op.HirStr(), val(&m.B))
	case mir.AssertOverflowNeg:
		return fmt.Sprintf("attempt to negate `%s`, which would overflow", val(&m.A))
	case mir.AssertDivisionByZero:
		return fmt.Sprintf("attempt to divide `%s` by zero", val(&m.A))
	case mir.AssertRemainderByZero:
		return fmt.Sprintf("attempt to calculate the remainder of `%s` with a divisor of zero", val(&m.A))
	case mir.AssertMisalignedPointerDereference:
		return fmt.Sprintf("misaligned pointer dereference: address must be a multiple of %s but is %s", val(&m.A), val(&m.B))
	case mir.AssertNullPointerDereference:
		return "null pointer dereference occurred"
	case mir.AssertNullReferenceConstructed:
		return "null reference produced"
	case mir.AssertInvalidEnumConstruction:
		return fmt.Sprintf("trying to construct an enum from an invalid value `%s`", val(&m.A))
	case mir.AssertResumedAfterReturn:
		return "coroutine resumed after completion"
	case mir.AssertResumedAfterPanic:
		return "coroutine resumed after panicking"
	case mir.AssertResumedAfterDrop:
		return "coroutine resumed after async drop"
	}
	return "assertion failed"
}
