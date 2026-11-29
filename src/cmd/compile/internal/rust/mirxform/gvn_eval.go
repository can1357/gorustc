package mirxform

// Constant evaluation of GVN values (rustc gvn.rs eval_to_const,
// op_to_prop_const, may_have_provenance) on consteval.Ecx.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/consteval"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// evalToConst evaluates value, memoized.
func (s *vnState) evalToConst(index vnIndex) (consteval.OpTy, bool) {
	switch e := s.evaluated[index]; e.state {
	case 1:
		return consteval.OpTy{}, false
	case 2:
		return e.op, true
	}
	op, ok := s.evalToConstInner(index)
	if ok {
		s.evaluated[index] = vnEval{state: 2, op: op}
	} else {
		s.evaluated[index] = vnEval{state: 1}
	}
	return op, ok
}

// isScalarOrPairRepr reports Scalar or ScalarPair backend repr.
func isScalarOrPairRepr(l layout.TyAndLayout) bool {
	return l.BackendRepr.Kind == layout.ReprScalar || l.BackendRepr.Kind == layout.ReprScalarPair
}

func (s *vnState) evalToConstInner(index vnIndex) (consteval.OpTy, bool) {
	t := s.ty(index)
	// Layouts inside coroutines may cause query cycles.
	if s.isCoroutine && !t.IsScalar() {
		return consteval.OpTy{}, false
	}
	l, ok := s.ecx.LayoutOf(t)
	if !ok {
		return consteval.OpTy{}, false
	}
	fail := consteval.OpTy{}
	if l.IsZST() {
		return consteval.ImmTyUninit(l), true
	}
	ecx := s.ecx
	v := s.get(index)
	switch v.kind {
	case vnOpaque, vnArgument, vnRuntimeChecks:
		// Runtime checks stay symbolic.
		return fail, false
	case vnRepeat:
		// Only an uninit element is cheap to evaluate (rust#139355).
		c, ok := s.evalToConst(v.a)
		if ok && c.IsImmediateUninit() {
			return consteval.ImmTyUninit(l), true
		}
		return fail, false
	case vnConstant:
		return ecx.EvalMirConstant(v.konst)
	case vnAggregate:
		fields := make([]consteval.OpTy, len(v.list))
		for i, f := range v.list {
			if fields[i], ok = s.evalToConst(f); !ok {
				return fail, false
			}
		}
		if !isScalarOrPairRepr(l) {
			return fail, false
		}
		dest, ok := ecx.Allocate(l)
		if !ok {
			return fail, false
		}
		variantDest := dest
		if t.IsEnum() {
			if variantDest, ok = ecx.ProjectDowncastPlace(dest, mir.VariantIdx(v.idx)); !ok {
				return fail, false
			}
		}
		for i, op := range fields {
			fd, ok := ecx.ProjectFieldPlace(variantDest, mir.FieldIdx(i))
			if !ok || !ecx.CopyOp(op, fd) {
				return fail, false
			}
		}
		variant := mir.VariantIdx(0)
		if t.IsEnum() {
			variant = mir.VariantIdx(v.idx)
		}
		if !ecx.WriteDiscriminant(variant, dest) || !ecx.AllocMarkImmutable(dest.Ptr().Prov.AllocId()) {
			return fail, false
		}
		return dest.ToOp(), true
	case vnUnion:
		field, ok := s.evalToConst(v.a)
		if !ok {
			return fail, false
		}
		if field.Layout().IsZST() {
			return consteval.ImmTyUninit(l), true
		}
		if !isScalarOrPairRepr(l) {
			return fail, false
		}
		dest, ok := ecx.Allocate(l)
		if !ok {
			return fail, false
		}
		fd, ok := ecx.ProjectFieldPlace(dest, mir.FieldIdx(v.idx))
		if !ok || !ecx.CopyOp(field, fd) || !ecx.AllocMarkImmutable(dest.Ptr().Prov.AllocId()) {
			return fail, false
		}
		return dest.ToOp(), true
	case vnRawPtr:
		pointer, ok := s.evalToConst(v.a)
		if !ok {
			return fail, false
		}
		metadata, ok := s.evalToConst(v.b)
		if !ok {
			return fail, false
		}
		// Pointers have no fields to project.
		data, ok := ecx.ReadPointer(pointer)
		if !ok {
			return fail, false
		}
		var meta mir.Scalar
		hasMeta := !metadata.Layout().IsZST()
		if hasMeta {
			if meta, ok = ecx.ReadScalar(metadata); !ok {
				return fail, false
			}
		}
		return consteval.ImmTyFromImmediate(consteval.NewPointerWithMeta(data, meta, hasMeta), l), true
	case vnProjection:
		b, ok := s.evalToConst(v.a)
		if !ok {
			return fail, false
		}
		// Constant indices were turned into ConstantIndex.
		if v.elem.kind == mir.ProjIndex {
			return fail, false
		}
		e := v.elem.placeElem(0)
		e.Ty = l.Ty
		return ecx.Project(b, e)
	case vnAddress:
		if !v.addrDeref {
			// There is no stack to point to.
			return fail, false
		}
		pointer, ok := s.evalToConst(v.a)
		if !ok {
			return fail, false
		}
		mp, ok := ecx.DerefPointer(pointer)
		if !ok {
			return fail, false
		}
		for _, e := range v.proj {
			if e.kind == mir.ProjIndex {
				return fail, false
			}
			if mp, ok = ecx.ProjectPlace(mp, e.placeElem(0)); !ok {
				return fail, false
			}
		}
		return consteval.ImmTyFromImmediate(mp.ToRef(), l), true
	case vnDiscriminant:
		b, ok := s.evalToConst(v.a)
		if !ok {
			return fail, false
		}
		variant, ok := ecx.ReadDiscriminant(b)
		if !ok {
			return fail, false
		}
		return ecx.DiscriminantForVariant(b.Layout().Ty, variant)
	case vnUnaryOp:
		o, ok := s.evalToConst(v.a)
		if !ok {
			return fail, false
		}
		if o, ok = ecx.ReadImmediate(o); !ok {
			return fail, false
		}
		return ecx.UnaryOp(mir.UnOp(v.op), o)
	case vnBinaryOp:
		lhs, ok := s.evalToConst(v.a)
		if !ok {
			return fail, false
		}
		rhs, ok := s.evalToConst(v.b)
		if !ok {
			return fail, false
		}
		if lhs, ok = ecx.ReadImmediate(lhs); !ok {
			return fail, false
		}
		if rhs, ok = ecx.ReadImmediate(rhs); !ok {
			return fail, false
		}
		return ecx.BinaryOp(mir.BinOp(v.op), lhs, rhs)
	case vnCast:
		return s.evalCast(v, l)
	}
	base.Bugf("mirxform: GVN: evaluating value kind %d", v.kind)
	return fail, false
}

func (s *vnState) evalCast(v *vnValue, l layout.TyAndLayout) (consteval.OpTy, bool) {
	ecx := s.ecx
	fail := consteval.OpTy{}
	switch k := v.cast; k.Kind {
	case mir.CastIntToInt, mir.CastIntToFloat:
		o, ok := s.evalToConst(v.a)
		if !ok {
			return fail, false
		}
		if o, ok = ecx.ReadImmediate(o); !ok {
			return fail, false
		}
		return ecx.IntToIntOrFloat(o, l)
	case mir.CastFloatToFloat, mir.CastFloatToInt:
		o, ok := s.evalToConst(v.a)
		if !ok {
			return fail, false
		}
		if o, ok = ecx.ReadImmediate(o); !ok {
			return fail, false
		}
		return ecx.FloatToFloatOrInt(o, l)
	case mir.CastTransmute, mir.CastSubtype:
		o, ok := s.evalToConst(v.a)
		if !ok {
			return fail, false
		}
		if o.IsImmediateUninit() {
			return consteval.ImmTyUninit(l), true
		}
		// Offset on immediates only supports projections matching the
		// immediate's type, but can do transmutes between same-layout
		// types that do not turn pointers into integers.
		if _, isImm := o.AsImmediate(); isImm {
			if !canTransmuteImmediate(o.Layout().BackendRepr, l.BackendRepr) {
				return fail, false
			}
		}
		return ecx.Offset(o, 0, l)
	case mir.CastPointerCoercion:
		switch k.Coercion.Kind {
		case ty.Unsize:
			src, ok := s.evalToConst(v.a)
			if !ok {
				return fail, false
			}
			dest, ok := ecx.Allocate(l)
			if !ok || !ecx.UnsizeInto(src, l, dest) || !ecx.AllocMarkImmutable(dest.Ptr().Prov.AllocId()) {
				return fail, false
			}
			return dest.ToOp(), true
		case ty.UnsafeFnPointer:
			src, ok := s.evalToConst(v.a)
			if !ok {
				return fail, false
			}
			if src, ok = ecx.ReadImmediate(src); !ok {
				return fail, false
			}
			imm, ok := src.AsImmediate()
			if !ok {
				return fail, false
			}
			return consteval.ImmTyFromImmediate(imm, l), true
		}
	case mir.CastFnPtrToPtr, mir.CastPtrToPtr:
		src, ok := s.evalToConst(v.a)
		if !ok {
			return fail, false
		}
		if src, ok = ecx.ReadImmediate(src); !ok {
			return fail, false
		}
		return ecx.PtrToPtr(src, l)
	}
	return fail, false
}

// canTransmuteImmediate is GVN's check that an immediate of repr from can
// be reinterpreted as repr to: same scalar sizes (and pair offset), no
// pointers.
func canTransmuteImmediate(from, to layout.BackendRepr) bool {
	switch {
	case from.Kind == layout.ReprScalar && to.Kind == layout.ReprScalar:
		return from.A.Size() == to.A.Size() && from.A.Primitive().Kind != layout.PrimPointer
	case from.Kind == layout.ReprScalarPair && to.Kind == layout.ReprScalarPair:
		return from.A.Size() == to.A.Size() && from.B.Size() == to.B.Size() && from.BOffset == to.BOffset &&
			from.A.Primitive().Kind != layout.PrimPointer && from.B.Primitive().Kind != layout.PrimPointer
	}
	return false
}

// tryAsEvaluatedConstant returns the evaluation of index as a constant
// that can be written in MIR: not too large, without pointers (pointers
// may lose their identity in codegen, rust#128775).
func (s *vnState) tryAsEvaluatedConstant(index vnIndex) (mir.Const, bool) {
	op, ok := s.evalToConst(index)
	if !ok {
		return mir.Const{}, false
	}
	v, ok := opToPropConst(s.tcx, s.ecx, op)
	if !ok || s.mayHaveProvenance(v, uint64(op.Layout().Size)) {
		return mir.Const{}, false
	}
	return mir.ValConst(v, op.Layout().Ty), true
}

// opToPropConst turns an evaluated value into a constant value (rustc
// gvn::op_to_prop_const).
func opToPropConst(tcx *middle.Ctxt, ecx *consteval.Ecx, op consteval.OpTy) (mir.ConstValue, bool) {
	l := op.Layout()
	// Unsized locals are not propagated.
	if l.IsUnsized() {
		return mir.ConstValue{}, false
	}
	if l.IsZST() {
		return mir.ZeroSizedValue, true
	}
	// Large constants would just be memcpy'd; entirely uninit ones are
	// worth it as codegen handles them specially.
	if !op.IsImmediateUninit() && !isScalarOrPairRepr(l) {
		return mir.ConstValue{}, false
	}
	if l.BackendRepr.Kind == layout.ReprScalar && !l.BackendRepr.A.Union {
		if sc, ok := ecx.ReadScalar(op); ok {
			// Do not leak pointers (rust#128775).
			if _, ok := sc.TryToScalarInt(); !ok {
				return mir.ConstValue{}, false
			}
			return mir.ScalarValue(sc), true
		}
	}
	// A value already in an allocation is interned and referenced.
	if mp, ok := op.AsMPlace(); ok {
		id, off, ok := ecx.PtrTryGetAllocId(mp.Ptr())
		if !ok {
			return mir.ConstValue{}, false
		}
		// Values with provenance are not interned (rust#128775).
		if has, ok := ecx.HasProvenanceInAlloc(id); !ok || has {
			return mir.ConstValue{}, false
		}
		if !ecx.InternConstAllocForConstprop(id) {
			return mir.ConstValue{}, false
		}
		// The allocation may be a static, which codegen cannot use as
		// Indirect; misaligned values are copied too.
		if ga := tcx.GlobalAlloc(id); ga.Kind == mir.GlobalMemory && ga.Memory.Align >= l.Align.Bytes() && off%l.Align.Bytes() == 0 {
			return mir.IndirectValue(id, off), true
		}
	}
	// Copy into a new allocation.
	id, ok := ecx.InternWithTempAlloc(l, func(dst consteval.MPlaceTy) bool { return ecx.CopyOp(op, dst) })
	if !ok {
		return mir.ConstValue{}, false
	}
	return mir.IndirectValue(id, 0), true
}

// mayHaveProvenance reports whether v may contain a pointer in its first
// size bytes (rustc may_have_provenance).
func (s *vnState) mayHaveProvenance(v mir.ConstValue, size uint64) bool {
	switch v.Kind {
	case mir.ConstValZeroSized:
		return false
	case mir.ConstValScalar:
		return v.Scalar.IsPtr
	case mir.ConstValSlice:
		return true
	}
	ga := s.tcx.GlobalAlloc(v.AllocId)
	if ga.Kind != mir.GlobalMemory {
		base.Bugf("mirxform: GVN: indirect constant in non-memory allocation %v", v.AllocId)
	}
	a := ga.Memory
	start, end := v.Offset, v.Offset+size
	if len(a.Provenance.RangePtrs(start, end)) != 0 {
		return true
	}
	for _, f := range a.Provenance.Bytes {
		if f.Offset >= start && f.Offset < end {
			return true
		}
	}
	return false
}
