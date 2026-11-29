package consteval

import (
	"bytes"
	"encoding/binary"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Intrinsics (rustc interpret/intrinsics.rs, intrinsics/atomic.rs and the
// CTFE machine's call_intrinsic). callIntrinsic either executes the
// intrinsic and jumps to target (ok) or returns the fallback body to call
// instead.

func (ecx *interp) callIntrinsic(inst ty.Instance, args []opTy, dest placeTy, target mir.BasicBlock) (ty.Instance, bool) {
	def := inst.DefId()
	idef := ecx.tcx.Intrinsic(def)
	if idef == nil {
		base.Bugf("consteval: %v is not an intrinsic", def)
	}
	name := idef.Name
	if ecx.evalIntrinsic(name, inst, args, dest) {
		ecx.returnToBlock(target)
		return ty.Instance{}, true
	}
	if idef.MustBeOverridden {
		if strings.HasPrefix(name, "simd_") {
			base.Unsupportedf(ecx.curSpan(), "consteval: SIMD intrinsic `%s` in const evaluation", name)
		}
		ecx.throwf("intrinsic `%s` is not supported at compile-time", name)
	}
	return ty.Instance{Def: ty.Item(def), Args: inst.Args}, false
}

// floatSuffix splits a float intrinsic name like `minimumf32` into its
// base name and float type.
func floatSuffix(name string) (string, ty.FloatTy, bool) {
	for _, s := range [...]struct {
		suf string
		f   ty.FloatTy
	}{{"f16", ty.F16}, {"f32", ty.F32}, {"f64", ty.F64}, {"f128", ty.F128}} {
		if strings.HasSuffix(name, s.suf) {
			b := strings.TrimSuffix(name, s.suf)
			b = strings.TrimSuffix(b, "_")
			return b, s.f, true
		}
	}
	return name, 0, false
}

// evalIntrinsic runs an intrinsic with a native implementation; it
// reports false for intrinsics that must use their fallback body.
func (ecx *interp) evalIntrinsic(name string, inst ty.Instance, args []opTy, dest placeTy) bool {
	targs := inst.Args
	if strings.HasPrefix(name, "atomic_") {
		return ecx.evalAtomicIntrinsic(name, targs, args, dest)
	}
	if strings.HasPrefix(name, "simd_") {
		if !ecx.evalSimdIntrinsic(name, targs, args, dest) {
			base.Unsupportedf(ecx.curSpan(), "consteval: SIMD intrinsic `%s` in const evaluation", name)
		}
		return true
	}
	tcx := ecx.tcx
	switch name {
	case "type_name":
		t := ecx.monoCheck(targs.TypeAt(0))
		s := tcx.TypeName(t)
		id := ecx.allocateBytesGlobal([]byte(s))
		ecx.writeImm(immFromPair(ptrScalar(mir.Pointer{Prov: mir.ProvenanceOf(id)}), scalarFromUsize(uint64(len(s)))), dest)
	case "needs_drop":
		t := ecx.monoCheck(targs.TypeAt(0))
		ecx.writeScalarTo(mir.ScalarFromBool(tcx.NeedsDrop(ecx.env, t)), dest)
	case "type_id":
		ecx.writeTypeId(ecx.monoCheck(targs.TypeAt(0)), dest)
	case "type_id_eq":
		a, b := ecx.readTypeId(args[0]), ecx.readTypeId(args[1])
		ecx.writeScalarTo(mir.ScalarFromBool(a == b), dest)
	case "type_id_is_signed", "type_id_points_mutably", "type_id_size_of", "type_id_element_ty",
		"type_id_array_len", "type_id_fields", "type_id_points_to", "type_id_variants",
		"type_id_variant_name", "type_id_variant_non_exhaustive":
		ecx.reflectionIntrinsic(name, args, dest)
	case "size_of", "align_of":
		l := ecx.layoutOf(targs.TypeAt(0))
		if l.IsUnsized() {
			base.Bugf("consteval: unsized type for `%s`", name)
		}
		v := uint64(l.Size)
		if name == "align_of" {
			v = l.Align.Bytes()
		}
		ecx.writeScalarTo(scalarFromUsize(v), dest)
	case "offset_of":
		l := ecx.layoutOf(targs.TypeAt(0))
		variant := ecx.readIntOp(args[0]).Data().Lo
		field := ecx.readIntOp(args[1]).Data().Lo
		vl := ecx.variantLayout(l, int(variant))
		ecx.writeScalarTo(scalarFromUsize(uint64(vl.Fields.Offset(int(field)))), dest)
	case "variant_count":
		t := targs.TypeAt(0)
		if t.Kind() == ty.Pat {
			t = t.Elem()
		}
		var n uint64
		switch t.Kind() {
		case ty.Adt:
			n = uint64(len(t.AdtDef().Variants))
		case ty.Alias, ty.Param, ty.Infer:
			ecx.throwTooGeneric()
		}
		ecx.writeScalarTo(scalarFromUsize(n), dest)
	case "caller_location":
		sp, def := ecx.callerLocationAndOwner()
		file, line, col := ecx.locationTriple(sp, def)
		v := tcx.ConstCallerLocation(file, line, col)
		ecx.copyOp(ecx.constValToOp(v, dest.lay.Ty), dest)
	case "align_of_val", "size_of_val":
		pointee, _ := args[0].lay.Ty.BuiltinDeref(true)
		mp, lay := ecx.immPtrToMplace(ecx.readImmediate(args[0]), pointee)
		size, align, ok := ecx.sizeAndAlignFromMeta(mp.meta, lay)
		if !ok {
			ecx.throwf("`extern type` does not have known layout")
		}
		v := size
		if name == "align_of_val" {
			v = align
		}
		ecx.writeScalarTo(scalarFromUsize(v), dest)
	case "fadd_algebraic", "fsub_algebraic", "fmul_algebraic", "fdiv_algebraic", "frem_algebraic":
		op := map[string]mir.BinOp{"fadd_algebraic": mir.BinAdd, "fsub_algebraic": mir.BinSub,
			"fmul_algebraic": mir.BinMul, "fdiv_algebraic": mir.BinDiv, "frem_algebraic": mir.BinRem}[name]
		ecx.writeImm(ecx.binaryOp(op, args[0], args[1]), dest)
	case "ctpop", "cttz", "cttz_nonzero", "ctlz", "ctlz_nonzero", "bswap", "bitreverse":
		v := ecx.readIntOp(args[0])
		if (name == "cttz_nonzero" || name == "ctlz_nonzero") && v.Data().IsZero() {
			ecx.throwf("`%s` called on 0", name)
		}
		ecx.writeScalarTo(scalarFromInt(numericIntrinsic(name, v, args[0].lay.Ty.Kind() == ty.Int)), dest)
	case "saturating_add", "saturating_sub":
		op := mir.BinAdd
		if name == "saturating_sub" {
			op = mir.BinSub
		}
		ecx.writeScalarTo(scalarFromInt(saturatingArith(op, ecx.readIntOp(args[0]), ecx.readIntOp(args[1]), args[0].lay.Ty.Kind() == ty.Int)), dest)
	case "discriminant_value":
		mp, lay := ecx.deref(args[0])
		v := ecx.readDiscriminant(memOp(mp, lay))
		ecx.writeScalarTo(ecx.discriminantForVariant(lay.Ty, v), dest)
	case "exact_div":
		r, ub := exactDiv(ecx.readIntOp(args[0]), ecx.readIntOp(args[1]), args[0].lay.Ty.Kind() == ty.Int)
		if ub != "" {
			ecx.throwf("%s", ub)
		}
		ecx.writeScalarTo(scalarFromInt(r), dest)
	case "unchecked_funnel_shl", "unchecked_funnel_shr":
		shift := ecx.readIntOp(args[2]).Data()
		if shift.Hi != 0 || shift.Lo > 1<<31 {
			ecx.throwf("overflowing shift by %v in funnel shift", shift)
		}
		r, ub := funnelShift(name == "unchecked_funnel_shl", ecx.readIntOp(args[0]), ecx.readIntOp(args[1]), uint32(shift.Lo))
		if ub != "" {
			ecx.throwf("%s", ub)
		}
		ecx.writeScalarTo(scalarFromInt(r), dest)
	case "rotate_left", "rotate_right":
		shift := ecx.readIntOp(args[1]).Data()
		ecx.writeScalarTo(scalarFromInt(rotateIntrinsic(name == "rotate_left", ecx.readIntOp(args[0]), uint32(shift.Lo))), dest)
	case "copy":
		ecx.copyIntrinsic(args[0], args[1], args[2], false)
	case "write_bytes", "volatile_set_memory":
		ecx.writeBytesIntrinsic(args[0], args[1], args[2])
	case "compare_bytes":
		n := ecx.readUsize(args[2])
		a := ecx.readBytes(ecx.readPointer(args[0]), n)
		b := ecx.readBytes(ecx.readPointer(args[1]), n)
		ecx.writeScalarTo(scalarFromUint(base.U128FromI64(int64(bytes.Compare(a, b))), 4), dest)
	case "arith_offset":
		p := ecx.readPointer(args[0])
		n := int64(ecx.readIntOp(args[1]).Signed().Lo)
		size := int64(ecx.layoutOf(targs.TypeAt(0)).Size)
		ecx.writeScalarTo(ptrScalar(wrappingOffset(p, uint64(n*size))), dest)
	case "ptr_offset_from", "ptr_offset_from_unsigned":
		ecx.ptrOffsetFrom(name, targs.TypeAt(0), args, dest)
	case "black_box":
		ecx.copyOp(args[0], dest)
	case "raw_eq":
		pointee, _ := args[0].lay.Ty.BuiltinDeref(true)
		size := uint64(ecx.layoutOf(pointee).Size)
		a := ecx.readBytes(ecx.readPointer(args[0]), size)
		b := ecx.readBytes(ecx.readPointer(args[1]), size)
		ecx.writeScalarTo(mir.ScalarFromBool(bytes.Equal(a, b)), dest)
	case "typed_swap_nonoverlapping":
		lmp, lay := ecx.deref(args[0])
		rmp, _ := ecx.deref(args[1])
		tmp := mplace{ptr: ecx.allocate(uint64(lay.Size), lay.Align.Bytes(), memStack)}
		size := uint64(lay.Size)
		ecx.memCopy(lmp.ptr, tmp.ptr, size, 1, true)
		ecx.memCopy(rmp.ptr, lmp.ptr, size, 1, true)
		ecx.memCopy(tmp.ptr, rmp.ptr, size, 1, true)
		ecx.deallocate(tmp.ptr, memStack)
	case "volatile_load":
		mp, lay := ecx.deref(args[0])
		ecx.copyOp(memOp(mp, lay), dest)
	case "volatile_store":
		mp, lay := ecx.deref(args[0])
		ecx.copyOp(args[1], memPlace(mp, lay))
	case "vtable_size", "vtable_align":
		t, _ := ecx.ptrVtable(ecx.readPointer(args[0]))
		l := ecx.layoutOf(t)
		v := uint64(l.Size)
		if name == "vtable_align" {
			v = l.Align.Bytes()
		}
		ecx.writeScalarTo(scalarFromUsize(v), dest)
	case "fabs", "floor", "ceil", "trunc", "round", "round_ties_even", "fma", "fmuladd":
		ft := args[0].lay.Ty.FloatTy()
		vals := make([]ty.ScalarInt, len(args))
		for i := range args {
			vals[i] = ecx.readIntOp(args[i])
		}
		r, _ := floatIntrinsic(name, ft, vals...)
		ecx.writeScalarTo(scalarFromInt(r), dest)
	case "abort_immediate":
		ecx.throwf("the program aborted execution")
	case "ptr_guaranteed_cmp":
		a, b := ecx.readScalarOp(args[0]), ecx.readScalarOp(args[1])
		ecx.writeScalarTo(scalarFromUint(base.U128From64(uint64(ecx.guaranteedCmp(a, b))), 1), dest)
	case "const_allocate":
		size := ecx.readUsize(args[0])
		align := ecx.readUsize(args[1])
		if align == 0 {
			align = 1 // rustc Align::from_bytes(0) is Align::ONE
		}
		if align&(align-1) != 0 {
			ecx.throwf("invalid align passed to `const_allocate`: %d is not a power of 2", align)
		}
		ecx.writeScalarTo(ptrScalar(ecx.allocate(size, align, memHeap)), dest)
	case "const_deallocate":
		p := ecx.readPointer(args[0])
		if p.Prov != 0 {
			if _, local := ecx.mem.allocs[p.Prov.AllocId()]; local {
				ecx.deallocate(p, memHeap)
			}
		}
	case "const_make_global":
		p := ecx.readPointer(args[0])
		if p.Prov == 0 || p.Offset != 0 {
			ecx.throwf("pointer passed to `const_make_global` does not point to the beginning of an allocation")
		}
		a, ok := ecx.mem.allocs[p.Prov.AllocId()]
		if !ok || a.kind != memHeap {
			ecx.throwf("pointer passed to `const_make_global` does not point to a heap allocation")
		}
		a.kind = memHeapGlobal
		a.mut = ty.Immut
		ecx.writeScalarTo(ptrScalar(p), dest)
	case "is_val_statically_known":
		ecx.writeScalarTo(mir.ScalarFromBool(false), dest)
	case "assert_inhabited", "assert_zero_valid", "assert_mem_uninitialized_valid":
		ecx.assertValidity(name, targs.TypeAt(0))
	default:
		if bname, ft, ok := floatSuffix(name); ok {
			switch bname {
			case "minimum", "maximum", "minimum_number_nsz", "maximum_number_nsz", "copysign":
				r, _ := floatIntrinsic(bname, ft, ecx.readIntOp(args[0]), ecx.readIntOp(args[1]))
				ecx.writeScalarTo(scalarFromInt(r), dest)
				return true
			}
		}
		if strings.HasPrefix(name, "type_id_") || strings.HasPrefix(name, "field_representing_type_") || name == "field_offset" {
			base.Unsupportedf(ecx.curSpan(), "consteval: reflection intrinsic `%s`", name)
		}
		if strings.HasPrefix(name, "va_") {
			base.Unsupportedf(ecx.curSpan(), "consteval: C-variadic intrinsic `%s` in const evaluation", name)
		}
		return false
	}
	return true
}

// monoCheck aborts with TooGeneric if t still has parameters (rustc
// ensure_monomorphic_enough).
func (ecx *interp) monoCheck(t *ty.Ty) *ty.Ty {
	if t.HasParam() {
		ecx.throwTooGeneric()
	}
	return t
}

func (ecx *interp) copyIntrinsic(src, dst, count opTy, nonoverlapping bool) {
	n := ecx.readUsize(count)
	pointee, _ := src.lay.Ty.BuiltinDeref(true)
	size := uint64(ecx.layoutOf(pointee).Size)
	hi, total := mulU64(size, n)
	if hi != 0 || total > maxObjectSize {
		ecx.throwf("overflow computing total size of `copy`")
	}
	ecx.memCopy(ecx.readPointer(src), ecx.readPointer(dst), total, 1, nonoverlapping)
}

func (ecx *interp) writeBytesIntrinsic(dst, val, count opTy) {
	pointee, _ := dst.lay.Ty.BuiltinDeref(true)
	size := uint64(ecx.layoutOf(pointee).Size)
	b := byte(ecx.readIntOp(val).Data().Lo)
	n := ecx.readUsize(count)
	hi, total := mulU64(size, n)
	if hi != 0 || total > maxObjectSize {
		ecx.throwf("overflow computing total size of `write_bytes`")
	}
	ecx.writeBytes(ecx.readPointer(dst), bytes.Repeat([]byte{b}, int(total)))
}

// ptrOffsetFrom implements ptr_offset_from(_unsigned).
func (ecx *interp) ptrOffsetFrom(name string, pointee *ty.Ty, args []opTy, dest placeTy) {
	a, b := ecx.readPointer(args[0]), ecx.readPointer(args[1])
	if (a.Prov == 0) != (b.Prov == 0) || (a.Prov != 0 && a.Prov.AllocId() != b.Prov.AllocId()) {
		ecx.throwf("`%s` called on two different pointers that are not both derived from the same allocation", name)
	}
	dist := int64(a.Offset - b.Offset)
	if name == "ptr_offset_from_unsigned" && a.Offset < b.Offset {
		ecx.throwf("`ptr_offset_from_unsigned` called when first pointer has smaller offset than second: %d < %d", a.Offset, b.Offset)
	}
	if a.Prov != 0 {
		size, _ := ecx.allocInfo(a.Prov.AllocId())
		if a.Offset > size || b.Offset > size {
			ecx.throwf("`%s` called on two different pointers where the memory range between them is not in-bounds of an allocation", name)
		}
	}
	esize := int64(ecx.layoutOf(pointee).Size)
	if esize == 0 {
		base.Bugf("consteval: %s on a zero-sized type", name)
	}
	if dist%esize != 0 {
		ecx.throwf("exact_div: %d cannot be divided by %d without remainder", dist, esize)
	}
	ecx.writeScalarTo(scalarFromUsize(uint64(dist/esize)), dest)
}

// guaranteedCmp implements ptr_guaranteed_cmp: 1 if equal, 0 if unequal,
// 2 if unknown (rustc CompileTimeInterpCx::guaranteed_cmp).
func (ecx *interp) guaranteedCmp(a, b mir.Scalar) uint8 {
	switch {
	case !a.IsPtr && !b.IsPtr:
		if a.Int.Data() == b.Int.Data() {
			return 1
		}
		return 0
	case a.IsPtr != b.IsPtr:
		p, i := a, b
		if b.IsPtr {
			p, i = b, a
		}
		q := wrappingOffset(p.Ptr, -i.Int.Data().Lo)
		if !ecx.scalarMayBeNull(ptrScalar(q)) {
			return 0
		}
		return 2
	}
	ai, bi := a.Ptr.Prov.AllocId(), b.Ptr.Prov.AllocId()
	asz, aal := ecx.allocInfo(ai)
	bsz, bal := ecx.allocInfo(bi)
	if aal > 1 && bal > 1 {
		m := min(aal, bal)
		if a.Ptr.Offset%m != b.Ptr.Offset%m {
			return 0
		}
	}
	ga, okA := ecx.tcx.AllocMap().TryGet(ai)
	gb, okB := ecx.tcx.AllocMap().TryGet(bi)
	if okA && okB && ga.Kind == mir.GlobalStatic && gb.Kind == mir.GlobalStatic {
		if ai == bi {
			if a.Ptr.Offset == b.Ptr.Offset {
				return 1
			}
			return 0
		}
		if a.Ptr.Offset < asz && b.Ptr.Offset < bsz {
			return 0
		}
	}
	return 2
}

// assertValidity implements the assert_* intrinsics.
func (ecx *interp) assertValidity(name string, t *ty.Ty) {
	t = ecx.monoCheck(t)
	kind := map[string]middle.ValidityRequirement{"assert_inhabited": middle.ValidityInhabited,
		"assert_zero_valid": middle.ValidityZero, "assert_mem_uninitialized_valid": middle.ValidityUninitMitigated0x01Fill}[name]
	ok, err := ecx.tcx.CheckValidityRequirement(kind, ecx.env, t)
	if err != nil {
		ecx.throwTooGeneric()
	}
	if ok {
		return
	}
	l := ecx.layoutOf(t)
	ts := ecx.tcx.TyString(t)
	var msg string
	switch {
	case l.Uninhabited:
		msg = "aborted execution: attempted to instantiate uninhabited type `" + ts + "`"
	case kind == middle.ValidityZero:
		msg = "aborted execution: attempted to zero-initialize type `" + ts + "`, which is invalid"
	default:
		msg = "aborted execution: attempted to leave type `" + ts + "` uninitialized, which is invalid"
	}
	panic(&interpError{msg: "evaluation panicked: " + msg, span: ecx.closestUntrackedCallerLocation()})
}

// checkValidityRequirement is the provider of check_validity_requirement
// (rustc check_validity_requirement, lax mode).
func checkValidityRequirement(tcx *middle.Ctxt, key middle.ValidityRequirementKey) middle.ValidityRequirementResult {
	l, err := tcx.LayoutOf(key.Env, key.Ty)
	if err != nil {
		return middle.ValidityRequirementResult{Err: err}
	}
	switch key.Kind {
	case middle.ValidityInhabited:
		return middle.ValidityRequirementResult{OK: !l.Uninhabited}
	case middle.ValidityUninit:
		base.Unsupportedf(base.Span{}, "consteval: strict uninit validity check of `%s`", tcx.TyString(key.Ty))
	}
	ok, err := validityLax(middle.LayoutCx{Tcx: tcx, Env: key.Env}, l, key.Kind)
	return middle.ValidityRequirementResult{OK: ok, Err: err}
}

func validityLax(cx middle.LayoutCx, l layout.TyAndLayout, kind middle.ValidityRequirement) (bool, *layout.LayoutError) {
	scalarOK := func(s layout.Scalar) bool {
		if kind == middle.ValidityZero {
			return s.Range().Contains(base.Uint128{})
		}
		v := base.U128From64(1)
		for i := uint64(1); i < uint64(s.Size()); i++ {
			v = v.Shl(8).Or(base.U128From64(1))
		}
		return s.Range().Contains(v)
	}
	if l.Uninhabited {
		return false, nil
	}
	switch r := l.BackendRepr; r.Kind {
	case layout.ReprScalar, layout.ReprSimdVector:
		if !scalarOK(r.A) {
			return false, nil
		}
	case layout.ReprScalarPair:
		if !scalarOK(r.A) || !scalarOK(r.B) {
			return false, nil
		}
	}
	if pointee, ok := l.Ty.BuiltinDeref(false); ok {
		pl, err := cx.LayoutOf(pointee)
		if err != nil {
			return false, err
		}
		if pl.Align.Bytes() > 1 || pl.Size > 0 {
			return false, nil
		}
	}
	if l.Fields.Kind == layout.FieldsArbitrary {
		for i := range l.Fields.Offsets {
			ok, err := validityLax(cx, cx.FieldOf(l, i), kind)
			if err != nil || !ok {
				return ok, err
			}
		}
	}
	return l.Variants.Kind != layout.VariantsEmpty, nil
}

// evalAtomicIntrinsic runs the atomic intrinsics as plain memory accesses
// (rustc eval_atomic_intrinsic with the default Machine atomics). The
// ordering const generics must be values.
func (ecx *interp) evalAtomicIntrinsic(name string, targs ty.GenericArgs, args []opTy, dest placeTy) bool {
	ord := func(i int) {
		if c := targs.ConstAt(i); c.Kind() != ty.ConstValue {
			ecx.throwTooGeneric()
		}
	}
	switch name {
	case "atomic_load":
		ord(1)
		mp, lay := ecx.deref(args[0])
		ecx.copyOp(memOp(mp, lay), dest)
	case "atomic_store":
		ord(1)
		mp, lay := ecx.deref(args[0])
		ecx.copyOp(args[1], memPlace(mp, lay))
	case "atomic_or", "atomic_xor", "atomic_and", "atomic_nand", "atomic_xadd", "atomic_xsub",
		"atomic_min", "atomic_umin", "atomic_max", "atomic_umax", "atomic_xchg":
		switch name {
		case "atomic_min", "atomic_umin", "atomic_max", "atomic_umax", "atomic_xchg":
			ord(1)
		default:
			ord(2)
		}
		mp, lay := ecx.deref(args[0])
		old := memOp(mp, lay)
		oldImm := ecx.readImmediate(old)
		oldOp := immOp(oldImm, lay)
		var res immediate
		switch name {
		case "atomic_xchg":
			res = ecx.readImmediate(args[1])
		case "atomic_min", "atomic_umin", "atomic_max", "atomic_umax":
			lt := ecx.toBool(ecx.binaryOp(mir.BinLt, oldOp, args[1]).a)
			if lt == (name == "atomic_min" || name == "atomic_umin") {
				res = oldImm
			} else {
				res = ecx.readImmediate(args[1])
			}
		default:
			op := map[string]mir.BinOp{"atomic_or": mir.BinBitOr, "atomic_xor": mir.BinBitXor, "atomic_and": mir.BinBitAnd,
				"atomic_nand": mir.BinBitAnd, "atomic_xadd": mir.BinAdd, "atomic_xsub": mir.BinSub}[name]
			res = ecx.atomicArith(op, oldOp, args[1])
			if name == "atomic_nand" {
				res = ecx.unaryOp(mir.UnNot, immOp(res, lay))
			}
		}
		ecx.writeImmToMem(res, mp, lay)
		ecx.writeImm(oldImm, dest)
	case "atomic_cxchg", "atomic_cxchgweak":
		ord(1)
		ord(2)
		mp, lay := ecx.deref(args[0])
		old := ecx.readImmediate(memOp(mp, lay))
		eq := ecx.toBool(ecx.binaryOp(mir.BinEq, immOp(old, lay), args[1]).a)
		if eq {
			ecx.writeImmToMem(ecx.readImmediate(args[2]), mp, lay)
		}
		ecx.writeImm(immFromPair(old.a, mir.ScalarFromBool(eq)), dest)
	case "atomic_fence", "atomic_singlethreadfence":
		ord(0)
	default:
		return false
	}
	return true
}

// atomicArith applies an arithmetic op for atomic RMW; pointer-typed
// operands (AtomicPtr arithmetic) use the integer operand as a byte
// offset.
func (ecx *interp) atomicArith(op mir.BinOp, l, r opTy) immediate {
	if l.lay.Ty.IsAnyPtr() {
		p := ecx.readPointer(l)
		d := ecx.readIntOp(r).Data().Lo
		switch op {
		case mir.BinAdd:
			return immFromScalar(ptrScalar(wrappingOffset(p, d)))
		case mir.BinSub:
			return immFromScalar(ptrScalar(wrappingOffset(p, -d)))
		}
		if p.Prov != 0 {
			ecx.throwf("unable to turn pointer into integer")
		}
		res, _, _ := binaryIntOp(op, ty.NewScalarInt(base.U128From64(p.Offset), 8), false, ecx.readIntOp(r), false)
		return immFromScalar(scalarFromInt(res))
	}
	return ecx.binaryOp(op, l, r)
}

// writeTypeId writes the TypeId of t: the 128-bit hash split into
// pointer-sized chunks, each carrying the provenance of t's TypeId
// allocation (rustc write_type_id).
func (ecx *interp) writeTypeId(t *ty.Ty, dest placeTy) {
	h := ecx.tcx.TypeIdHash(t)
	id := ecx.tcx.AllocMap().ReserveAndSetTypeIdAlloc(t)
	prov := mir.ProvenanceOf(id)
	mp := ecx.forceAllocation(dest)
	a, off := ecx.ptrAlloc(mp.ptr, 16, true)
	ecx.writeScalar(a, off, 8, ptrScalar(mir.Pointer{Prov: prov, Offset: h.Lo}))
	ecx.writeScalar(a, off+8, 8, ptrScalar(mir.Pointer{Prov: prov, Offset: h.Hi}))
}

// readTypeId returns the type a TypeId value stands for (rustc
// read_type_id).
func (ecx *interp) readTypeId(op opTy) *ty.Ty {
	var mp mplace
	if op.isImm {
		mp = mplace{ptr: ecx.allocate(uint64(op.lay.Size), op.lay.Align.Bytes(), memStack)}
		ecx.writeImmToMem(op.imm, mp, op.lay)
	} else {
		mp = op.mp
	}
	a, off := ecx.ptrAlloc(mp.ptr, 16, false)
	var t *ty.Ty
	var hash [16]byte
	for i := uint64(0); i < 2; i++ {
		s := ecx.readScalar(a, off+8*i, 8, true)
		if !s.IsPtr {
			ecx.throwf("invalid `TypeId` value: not all bytes carry type id metadata")
		}
		ga, ok := ecx.tcx.AllocMap().TryGet(s.Ptr.Prov.AllocId())
		if !ok || ga.Kind != mir.GlobalTypeId {
			ecx.throwf("invalid `TypeId` value: not all bytes carry type id metadata")
		}
		if t == nil {
			t = ga.Ty
			h := ecx.tcx.TypeIdHash(t)
			binary.LittleEndian.PutUint64(hash[:8], h.Lo)
			binary.LittleEndian.PutUint64(hash[8:], h.Hi)
		} else if t != ga.Ty {
			ecx.throwf("invalid `TypeId` value: not all bytes carry the same type id metadata")
		}
		if binary.LittleEndian.Uint64(hash[8*i:]) != s.Ptr.Offset {
			ecx.throwf("invalid `TypeId` value: the hash does not match the type id metadata")
		}
	}
	return t
}

// reflectionIntrinsic implements the TypeId queries of core::mem::type_info
// (rustc CompileTimeMachine::call_intrinsic, const_eval/machine.rs).
func (ecx *interp) reflectionIntrinsic(name string, args []opTy, dest placeTy) {
	t := ecx.readTypeId(args[0])
	switch name {
	case "type_id_is_signed":
		ecx.writeScalarTo(mir.ScalarFromBool(t.IsSigned()), dest)
	case "type_id_points_mutably":
		k := t.Kind()
		ecx.writeScalarTo(mir.ScalarFromBool((k == ty.RawPtr || k == ty.Ref) && t.Mutbl() == ty.Mut), dest)
	case "type_id_size_of":
		l := ecx.layoutOf(t)
		if l.IsSized() {
			ecx.writeOptionSome(dest, func(f placeTy) { ecx.writeScalarTo(scalarFromUsize(uint64(l.Size)), f) })
		} else {
			ecx.writeOptionNone(dest)
		}
	case "type_id_element_ty", "type_id_points_to":
		var inner *ty.Ty
		switch k := t.Kind(); {
		case name == "type_id_element_ty" && (k == ty.Array || k == ty.Slice):
			inner = t.Elem()
		case name == "type_id_points_to" && (k == ty.RawPtr || k == ty.Ref):
			inner = t.Elem()
		}
		if inner != nil {
			ecx.writeOptionSome(dest, func(f placeTy) { ecx.writeTypeId(inner, f) })
		} else {
			ecx.writeOptionNone(dest)
		}
	case "type_id_array_len":
		var n uint64
		if t.Kind() == ty.Array {
			v, ok := t.ArrayLen().TryToTargetUsize()
			if !ok {
				ecx.throwTooGeneric()
			}
			n = v
		}
		ecx.writeScalarTo(scalarFromUsize(n), dest)
	case "type_id_variants":
		n := 1
		if t.Kind() == ty.Adt {
			n = len(t.AdtDef().Variants)
		}
		ecx.writeScalarTo(scalarFromUsize(uint64(n)), dest)
	case "type_id_fields":
		vi := ecx.readUsize(args[1])
		nv := uint64(1)
		if t.Kind() == ty.Adt {
			nv = uint64(len(t.AdtDef().Variants))
		}
		if vi >= nv {
			ecx.throwf("indexing out of bounds: the len is %d but the index is %d", nv, vi)
		}
		var n int
		switch t.Kind() {
		case ty.Adt:
			n = len(t.AdtDef().Variant(int(vi)).Fields)
		case ty.Tuple:
			n = len(t.TupleFieldsOrNil())
		}
		ecx.writeScalarTo(scalarFromUsize(uint64(n)), dest)
	case "type_id_variant_name", "type_id_variant_non_exhaustive":
		if t.Kind() != ty.Adt {
			base.Bugf("consteval: `%s` of non-ADT %v", name, t)
		}
		def := t.AdtDef()
		vi := ecx.readUsize(args[1])
		if vi >= uint64(len(def.Variants)) {
			ecx.throwf("indexing out of bounds: the len is %d but the index is %d", len(def.Variants), vi)
		}
		v := def.Variant(int(vi))
		if name == "type_id_variant_non_exhaustive" {
			ecx.writeScalarTo(mir.ScalarFromBool(v.IsFieldListNonExhaustive()), dest)
			return
		}
		id := ecx.allocateBytesGlobal([]byte(v.Name))
		ecx.writeImm(immFromPair(ptrScalar(mir.Pointer{Prov: mir.ProvenanceOf(id)}), scalarFromUsize(uint64(len(v.Name)))), dest)
	}
}

// optionVariant returns the index of the variant called name of the
// Option-like enum dest (rustc project_downcast_named).
func (ecx *interp) optionVariant(dest placeTy, name string) mir.VariantIdx {
	if dest.lay.Ty.Kind() == ty.Adt {
		for i, v := range dest.lay.Ty.AdtDef().Variants {
			if v.Name == name {
				return mir.VariantIdx(i)
			}
		}
	}
	base.Bugf("consteval: %v has no variant `%s`", dest.lay.Ty, name)
	return 0
}

// writeOptionSome writes `Some(..)` into dest, the payload by write.
func (ecx *interp) writeOptionSome(dest placeTy, write func(f placeTy)) {
	v := ecx.optionVariant(dest, "Some")
	mp := ecx.forceAllocation(dest)
	vl := ecx.variantLayout(dest.lay, int(v))
	fmp, fl := ecx.projectFieldMem(mp, vl, 0)
	write(memPlace(fmp, fl))
	ecx.writeDiscriminant(v, memPlace(mp, dest.lay))
}

// writeOptionNone writes `None` into dest.
func (ecx *interp) writeOptionNone(dest placeTy) {
	ecx.writeDiscriminant(ecx.optionVariant(dest, "None"), dest)
}
