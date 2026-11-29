package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// This file ports the cast parts of rvalue.rs and the unsizing helpers of
// rustc_codegen_ssa/src/base.rs (unsized_info, unsize_ptr,
// coerce_unsized_into).

// codegenCast evaluates a Cast rvalue.
func (fx *fnCx) codegenCast(rv *mir.Cast, op operandRef, l layout.TyAndLayout) operandRef {
	src := op.layout.Ty
	switch rv.Kind.Kind {
	case mir.CastPointerCoercion:
		switch rv.Kind.Coercion.Kind {
		case ty.ReifyFnPointer:
			if src.Kind() != ty.FnDef {
				base.Bugf("codegen: reifying %v", src)
			}
			inst, ok := fx.tcx.ResolveInstanceForFnPtr(codegenEnv, src.DefId(), src.Args())
			if !ok {
				base.Bugf("codegen: cannot resolve %v for a fn pointer", src)
			}
			if inst.Def.Tag == ty.InstIntrinsic {
				base.Unsupportedf(fx.span, "codegen: taking the address of intrinsic %v", inst)
			}
			return immOperand(single(fx.fb.SymbolAddr(fx.cx.fnSym(fx.tcx, inst, fx.span), 0)), l)
		case ty.ClosureFnPointer:
			if src.Kind() != ty.Closure {
				base.Bugf("codegen: closure fn pointer from %v", src)
			}
			inst := fx.tcx.ResolveClosureInstance(src.DefId(), src.Args(), ty.ClosureFnOnce)
			return immOperand(single(fx.fb.SymbolAddr(fx.cx.fnSym(fx.tcx, inst, fx.span), 0)), l)
		case ty.UnsafeFnPointer, ty.MutToConstPointer, ty.ArrayToPointer:
			return retype(fx.loadIfRef(op), l)
		case ty.Unsize:
			op = fx.loadIfRef(op)
			var data val
			var info backend.Value
			switch op.kind {
			case opPair:
				data, info = op.a, op.b.lo
			case opImm:
				data = op.a
			default:
				base.Bugf("codegen: unsizing %v operand", src)
			}
			d, m := fx.unsizePtr(data.lo, src, l.Ty, info)
			return pairOperand(single(d), single(m), l)
		}
	case mir.CastPointerExposeProvenance:
		v := fx.ptrData(op)
		return fx.intToInt(single(fx.fb.PtrToInt(v)), layout.IntPrim(layout.I64, false), l, false)
	case mir.CastPointerWithExposedProvenance:
		v := fx.immOf(op)
		x := fx.intCast(v, op.layout.BackendRepr.A.Value, layout.IntPrim(layout.I64, false), isSignedTy(op.layout.Ty))
		return immOperand(single(fx.fb.IntToPtr(fx.asInt(x.lo))), l)
	case mir.CastIntToInt:
		return fx.intToInt(fx.immOf(op), op.layout.BackendRepr.A.Value, l, isSignedTy(src))
	case mir.CastFloatToInt:
		v := fx.immOf(op).lo
		signed := l.Ty.Kind() == ty.Int
		t, wide := scalarType(l.BackendRepr.A, fx.span)
		if wide {
			return immOperand(fx.wfromFloat(v, signed), l)
		}
		if signed {
			return immOperand(single(fx.fb.FcvtToSintSat(t, v)), l)
		}
		return immOperand(single(fx.fb.FcvtToUintSat(t, v)), l)
	case mir.CastIntToFloat:
		v := fx.immOf(op)
		t, _ := scalarType(l.BackendRepr.A, fx.span)
		signed := isSignedTy(src)
		if v.wide() {
			return immOperand(single(fx.wtoFloat(v, signed, t)), l)
		}
		x := fx.asInt(v.lo)
		if signed {
			return immOperand(single(fx.fb.FcvtFromSint(t, x)), l)
		}
		return immOperand(single(fx.fb.FcvtFromUint(t, x)), l)
	case mir.CastFloatToFloat:
		v := fx.immOf(op).lo
		t, _ := scalarType(l.BackendRepr.A, fx.span)
		switch {
		case v.Type() == t:
			return immOperand(single(v), l)
		case t == backend.F64:
			return immOperand(single(fx.fb.Fpromote(v)), l)
		}
		return immOperand(single(fx.fb.Fdemote(v)), l)
	case mir.CastPtrToPtr, mir.CastFnPtrToPtr:
		op = fx.loadIfRef(op)
		switch {
		case op.kind == opPair && l.BackendRepr.Kind == layout.ReprScalar:
			return immOperand(op.a, l)
		case op.kind == opImm && l.BackendRepr.Kind == layout.ReprScalar:
			return immOperand(single(fx.toPtr(op.a.lo)), l)
		}
		return retype(op, l)
	case mir.CastTransmute, mir.CastBoxDerefTransmute:
		return fx.transmuteOperand(op, l)
	case mir.CastSubtype:
		return retype(op, l)
	}
	base.Bugf("codegen: cast %s", rv.Kind.Kind.Name())
	return operandRef{}
}

// toPtr converts an integer-or-pointer value to Ptr.
func (fx *fnCx) toPtr(v backend.Value) backend.Value {
	if v.Type() == backend.Ptr {
		return v
	}
	return fx.fb.IntToPtr(v)
}

// ptrData returns the data pointer of a thin or wide pointer operand.
func (fx *fnCx) ptrData(op operandRef) backend.Value {
	op = fx.loadIfRef(op)
	if op.kind == opPair {
		return op.a.lo
	}
	return op.immediate().lo
}

// intToInt casts an integer immediate to the integer layout l.
func (fx *fnCx) intToInt(v val, from layout.Primitive, l layout.TyAndLayout, signed bool) operandRef {
	return immOperand(fx.intCast(v, from, l.BackendRepr.A.Value, signed), l)
}

// transmuteOperand reinterprets the bits of op as layout l (rustc
// codegen_transmute_operand).
func (fx *fnCx) transmuteOperand(op operandRef, l layout.TyAndLayout) operandRef {
	if l.IsUninhabited() {
		fx.fb.Trap()
		fx.fb.SwitchToBlock(fx.fb.CreateBlock())
		return fx.undefOperand(l)
	}
	if op.layout.Size != l.Size || l.IsZST() {
		if l.IsZST() {
			return zstOperand(l)
		}
		base.Bugf("codegen: transmute between sizes %d and %d", op.layout.Size, l.Size)
	}
	op = fx.loadIfRef(op)
	sr, dr := op.layout.BackendRepr, l.BackendRepr
	switch {
	case op.kind == opImm && dr.Kind == layout.ReprScalar:
		return immOperand(fx.bitcastScalar(op.a, dr.A), l)
	case op.kind == opPair && dr.Kind == layout.ReprScalarPair && sr.BOffset == dr.BOffset &&
		sr.A.Size() == dr.A.Size() && sr.B.Size() == dr.B.Size():
		return pairOperand(fx.bitcastScalar(op.a, dr.A), fx.bitcastScalar(op.b, dr.B), l)
	}
	tmp := fx.newSlotSized(int64(l.Size), max(l.Align, op.layout.Align), l)
	fx.storeOperand(op, placeRef{tmp.placeValue, op.layout})
	return fx.loadOperand(tmp)
}

// transmuteInto stores op's bytes into dest.
func (fx *fnCx) transmuteInto(op operandRef, dest placeRef) {
	if dest.layout.IsUninhabited() {
		fx.fb.Trap()
		fx.fb.SwitchToBlock(fx.fb.CreateBlock())
		return
	}
	fx.storeOperand(op, placeRef{dest.placeValue, op.layout})
}

// bitcastScalar reinterprets an immediate as scalar s of the same size.
func (fx *fnCx) bitcastScalar(v val, s layout.Scalar) val {
	t, wide := scalarType(s, fx.span)
	if wide || v.wide() {
		return v
	}
	x := v.lo
	switch {
	case x.Type() == t:
		return v
	case t == backend.Ptr:
		return single(fx.fb.IntToPtr(fx.asInt(x)))
	case x.Type() == backend.Ptr:
		x = fx.fb.PtrToInt(x)
		if t == backend.I64 {
			return single(x)
		}
	}
	return single(fx.fb.Bitcast(t, x))
}

// undefOperand returns some value of layout l for unreachable code.
func (fx *fnCx) undefOperand(l layout.TyAndLayout) operandRef {
	switch l.BackendRepr.Kind {
	case layout.ReprScalar:
		return immOperand(fx.scalarConst(l.BackendRepr.A, base.Uint128{}), l)
	case layout.ReprScalarPair:
		return pairOperand(fx.scalarConst(l.BackendRepr.A, base.Uint128{}), fx.scalarConst(l.BackendRepr.B, base.Uint128{}), l)
	}
	if l.IsZST() {
		return zstOperand(l)
	}
	return fx.loadOperand(fx.newSlot(l))
}

// unsizedInfo computes the metadata of an unsizing coercion from source
// to target pointee types (rustc unsized_info).
func (fx *fnCx) unsizedInfo(source, target *ty.Ty, old backend.Value) backend.Value {
	src, dst := fx.tcx.StructLockstepTailsForCodegen(source, target, codegenEnv)
	switch {
	case src.Kind() == ty.Array && dst.Kind() == ty.Slice:
		n, ok := src.ArrayLen().TryToTargetUsize()
		if !ok {
			base.Bugf("codegen: unsizing array of unknown length %v", src)
		}
		return fx.usizeConst(int64(n))
	case src.Kind() == ty.Dynamic && dst.Kind() == ty.Dynamic:
		if !old.IsValid() {
			base.Bugf("codegen: dyn upcast without old vtable")
		}
		sp, hasSP := src.Preds().Principal()
		dp, hasDP := dst.Preds().Principal()
		if !hasDP || (hasSP && sp.Def == dp.Def && sp.Args == dp.Args) {
			return old
		}
		if slot, ok := fx.tcx.SupertraitVtableSlot(src, dst); ok {
			return fx.fb.Load(backend.Ptr, old, int64(slot)*8)
		}
		return old
	case dst.Kind() == ty.Dynamic:
		p, has := dst.Preds().Principal()
		return fx.vtableAddr(src, p, has)
	}
	base.Bugf("codegen: unsized_info(%v, %v)", source, target)
	return backend.Value{}
}

// vtableAddr returns the address of the vtable of t for a trait object
// with the given principal (rustc meth::get_vtable).
func (fx *fnCx) vtableAddr(t *ty.Ty, p ty.ExistentialTraitRef, has bool) backend.Value {
	id := fx.tcx.VtableAllocation(t, p, has)
	return fx.fb.SymbolAddr(fx.cx.allocSymbol(fx.tcx, fx.tcx.GlobalAlloc(id).Memory), 0)
}

// unsizePtr coerces a (thin) pointer value from src to dst type, returning
// the data pointer and the new metadata (rustc unsize_ptr).
func (fx *fnCx) unsizePtr(data backend.Value, src, dst *ty.Ty, old backend.Value) (backend.Value, backend.Value) {
	switch {
	case src.Kind() == ty.Pat && dst.Kind() == ty.Pat:
		return fx.unsizePtr(data, src.Elem(), dst.Elem(), old)
	case (src.Kind() == ty.Ref || src.Kind() == ty.RawPtr) && (dst.Kind() == ty.Ref || dst.Kind() == ty.RawPtr):
		return data, fx.unsizedInfo(src.Elem(), dst.Elem(), old)
	case src.Kind() == ty.Adt && dst.Kind() == ty.Adt:
		if src == dst {
			return data, old
		}
		sl, dl := fx.layoutOf(src), fx.layoutOf(dst)
		for i := range sl.Fields.FieldCount() {
			sf := fx.lcx.FieldOf(sl, i)
			if sf.Is1ZST() {
				continue
			}
			df := fx.lcx.FieldOf(dl, i)
			return fx.unsizePtr(data, sf.Ty, df.Ty, old)
		}
	}
	base.Bugf("codegen: unsize_ptr(%v, %v)", src, dst)
	return backend.Value{}, backend.Value{}
}

// coerceUnsizedInto stores the unsizing coercion of src into dst (rustc
// coerce_unsized_into), walking CoerceUnsized structs field by field.
func (fx *fnCx) coerceUnsizedInto(src operandRef, dst placeRef) {
	st, dt := src.layout.Ty, dst.layout.Ty
	isPtr := func(t *ty.Ty) bool { return t.Kind() == ty.Ref || t.Kind() == ty.RawPtr }
	if st.Kind() == ty.Pat && dt.Kind() == ty.Pat {
		fx.coerceUnsizedInto(retype(src, fx.layoutOf(st.Elem())), placeRef{dst.placeValue, fx.layoutOf(dt.Elem())})
		return
	}
	if isPtr(st) && isPtr(dt) {
		src = fx.loadIfRef(src)
		var info backend.Value
		if src.kind == opPair {
			info = src.b.lo
		}
		d, m := fx.unsizePtr(src.a.lo, st, dt, info)
		fx.storeOperand(pairOperand(single(d), single(m), dst.layout), dst)
		return
	}
	if st.Kind() != ty.Adt || dt.Kind() != ty.Adt {
		base.Bugf("codegen: coerce_unsized_into(%v, %v)", st, dt)
	}
	sp := fx.spill(src)
	for i := range sp.layout.Fields.FieldCount() {
		sf := fx.projectField(sp, i)
		df := fx.projectField(dst, i)
		if df.layout.IsZST() {
			continue
		}
		if sf.layout.Ty == df.layout.Ty {
			fx.fb.Memcpy(df.ptr, sf.ptr, int64(df.layout.Size))
		} else {
			fx.coerceUnsizedInto(fx.loadOperand(sf), df)
		}
	}
}
