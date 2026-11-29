package codegen

import (
	"math/bits"
	"strings"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// This file is a port of rustc_codegen_ssa/src/mir/intrinsic.rs
// (codegen_intrinsic_call), the panic-intrinsic part of
// rustc_codegen_ssa/src/mir/block.rs (codegen_panic_intrinsic) and the
// intrinsic half of rustc_codegen_llvm/src/intrinsic.rs
// (codegen_intrinsic_call, catch_unwind_intrinsic / codegen_gnu_try,
// codegen_llvm_intrinsic_call). Intrinsics rustc lowers in MIR
// (lower_intrinsics.rs) are implemented here as well in case a call
// reaches codegen.

// replacedIntrinsics are the intrinsics with a fallback body that codegen
// always implements natively (rustc Session::replaced_intrinsics): mono
// item collection does not need their fallback bodies. The f16/f128
// instances of the float intrinsics are rejected (the backend has no
// such types), which is no less than their fallback bodies would get.
var replacedIntrinsics = map[string]bool{
	"assume": true, "cold_path": true, "codeview_annotation": true,
	"prefetch_read_data": true, "prefetch_write_data": true,
	"prefetch_read_instruction": true, "prefetch_write_instruction": true,
	"resumable_breakpoint": true, "is_val_statically_known": true,
	"select_unpredictable": true, "typed_swap_nonoverlapping": true,
	"ub_checks": true, "overflow_checks": true,
	"integer_min": true, "integer_max": true, "disjoint_bitor": true,
	"carrying_mul_add": true, "rotate_left": true, "rotate_right": true,
	"unchecked_funnel_shl": true, "unchecked_funnel_shr": true,
	"sqrt": true, "powi": true, "sin": true, "cos": true, "powf": true,
	"exp": true, "exp2": true, "log": true, "log10": true, "log2": true,
	"fma": true, "fmuladd": true, "floor": true, "ceil": true, "trunc": true,
	"round": true, "round_ties_even": true, "fabs": true,
	"copysignf16": true, "copysignf32": true, "copysignf64": true, "copysignf128": true,
	"minimumf16": true, "minimumf32": true, "minimumf64": true, "minimumf128": true,
	"maximumf16": true, "maximumf32": true, "maximumf64": true, "maximumf128": true,
	"minimum_number_nsz_f16": true, "minimum_number_nsz_f32": true,
	"minimum_number_nsz_f64": true, "minimum_number_nsz_f128": true,
	"maximum_number_nsz_f16": true, "maximum_number_nsz_f32": true,
	"maximum_number_nsz_f64": true, "maximum_number_nsz_f128": true,
}

// intrOutcome is how an intrinsic call was generated (rustc
// IntrinsicResult).
type intrOutcome uint8

const (
	// intrValue: the result operand must be stored to the destination,
	// then the call continues at its target.
	intrValue intrOutcome = iota
	// intrDiverged: the current block has been terminated.
	intrDiverged
	// intrFallback: the intrinsic's fallback body must be called; no code
	// has been emitted.
	intrFallback
)

// intrCall is one intrinsic call being generated. Arguments are evaluated
// on first use, so that the decision to call the fallback body is taken
// before any code is emitted.
type intrCall struct {
	fx    *fnCx
	name  string
	targs ty.GenericArgs
	args  []mir.Spanned[mir.Operand]
	ops   []operandRef
	done  []bool
	dest  layout.TyAndLayout
	k     *mir.Call
	si    mir.SourceInfo
}

// tryIntrinsicCall generates a call of an intrinsic natively, reporting
// false when the intrinsic's fallback body must be called instead (the
// intrinsic arm of rustc codegen_call_terminator).
func (fx *fnCx) tryIntrinsicCall(k *mir.Call, si mir.SourceInfo) bool {
	fnTy := fx.operandTy(&k.Func)
	def := fnTy.DefId()
	idef := fx.tcx.Intrinsic(def)
	if idef == nil {
		base.Bugf("codegen: %s is not an intrinsic", fx.tcx.DefPathStr(def))
	}
	if req, ok := validityRequirementOf(idef.Name); ok {
		fx.codegenPanicIntrinsic(req, fnTy.Args().TypeAt(0), k, si)
		return true
	}
	ic := &intrCall{
		fx: fx, name: idef.Name, targs: fnTy.Args(), args: k.Args,
		ops: make([]operandRef, len(k.Args)), done: make([]bool, len(k.Args)),
		dest: fx.layoutOf(fx.placeTy(k.Destination)),
		k:    k, si: si,
	}
	res, out := ic.codegen()
	switch out {
	case intrFallback:
		if idef.MustBeOverridden {
			base.Bugf("codegen: intrinsic %s must be overridden by codegen, but is not", idef.Name)
		}
		return false
	case intrDiverged:
		return true
	}
	if !ic.dest.IsZST() {
		fx.storeToPlace(k.Destination, res)
	}
	if k.Target == mir.NoBlock {
		fx.fb.Unreachable()
	} else {
		fx.fb.Jump(fx.llbb(k.Target))
	}
	return true
}

// op returns argument i, evaluating it on first use.
func (ic *intrCall) op(i int) operandRef {
	if !ic.done[i] {
		ic.ops[i] = ic.fx.codegenOperand(&ic.args[i].Node)
		ic.done[i] = true
	}
	return ic.ops[i]
}

// imm returns the immediate value of argument i.
func (ic *intrCall) imm(i int) val { return ic.fx.immOf(ic.op(i)) }

// v returns the (non-128-bit) immediate value of argument i.
func (ic *intrCall) v(i int) backend.Value {
	x := ic.imm(i)
	if x.wide() {
		base.Bugf("codegen: intrinsic %s: unexpected 128-bit argument %d", ic.name, i)
	}
	return x.lo
}

// constUsize returns the value of argument i when it is a constant.
func (ic *intrCall) constUsize(i int) (int64, bool) {
	c := ic.args[i].Node.Constant()
	if c == nil {
		return 0, false
	}
	n, ok := mirutil.TryEvalTargetUsize(ic.fx.tcx, ic.fx.monoConst(c.Const), codegenEnv)
	return int64(n), ok
}

// ptrParts returns the data pointer and metadata (invalid for thin
// pointers) of pointer argument i (rustc OperandValue::pointer_parts).
func (ic *intrCall) ptrParts(i int) (backend.Value, backend.Value) {
	op := ic.fx.loadIfRef(ic.op(i))
	if op.kind == opPair {
		return op.a.lo, op.b.lo
	}
	return op.immediate().lo, backend.Value{}
}

// ptrArg returns the thin pointer argument i as a Ptr.
func (ic *intrCall) ptrArg(i int) backend.Value {
	p, _ := ic.ptrParts(i)
	return ic.fx.toPtr(p)
}

// result wraps a result value with the destination layout.
func (ic *intrCall) result(v val) (operandRef, intrOutcome) {
	return immOperand(v, ic.dest), intrValue
}

func (ic *intrCall) zst() (operandRef, intrOutcome) { return zstOperand(ic.dest), intrValue }

// sizeOfArg returns the size of generic type argument i.
func (ic *intrCall) sizeOfArg(i int) int64 { return int64(ic.fx.layoutOf(ic.targs.TypeAt(i)).Size) }

// codegen dispatches on the intrinsic's name.
func (ic *intrCall) codegen() (operandRef, intrOutcome) {
	fx, fb, name := ic.fx, ic.fx.fb, ic.name
	if strings.HasPrefix(name, "simd_") {
		return fx.codegenSimdIntrinsic(ic)
	}
	if strings.HasPrefix(name, "atomic_") {
		return ic.atomic(strings.TrimPrefix(name, "atomic_"))
	}
	switch name {
	case "abort_immediate":
		fx.abort()
		return operandRef{}, intrDiverged
	case "unreachable":
		fb.Unreachable()
		return operandRef{}, intrDiverged
	case "breakpoint", "resumable_breakpoint":
		// llvm.debugtrap: a SIGTRAP the debugger stops at (raise instead
		// of int3: the backend has no trap-and-continue instruction).
		fx.callBuiltin("raise", []backend.Param{backend.Scalar(backend.I32)}, []backend.Type{backend.I32}, fb.Iconst(backend.I32, 5))
		return ic.zst()
	case "cold_path", "assume", "codeview_annotation", "forget",
		"prefetch_read_data", "prefetch_write_data", "prefetch_read_instruction", "prefetch_write_instruction":
		// Optimizer hints, PDB-only annotations and prefetches (an
		// optional hint) generate no code.
		return ic.zst()
	case "is_val_statically_known":
		return ic.result(fx.boolConst(false))
	case "ub_checks":
		return ic.result(fx.boolConst(mirutil.RuntimeChecksValue(fx.tcx, fx.crate, mir.UbChecks)))
	case "overflow_checks":
		return ic.result(fx.boolConst(mirutil.RuntimeChecksValue(fx.tcx, fx.crate, mir.OverflowChecks)))
	case "caller_location":
		return ic.result(single(fx.callerLocation(ic.si)))
	case "size_of_val", "align_of_val":
		_, meta := ic.ptrParts(0)
		size, align := fx.sizeAndAlignOfDst(ic.targs.TypeAt(0), meta)
		if name == "size_of_val" {
			return ic.result(single(size))
		}
		return ic.result(single(align))
	case "vtable_size", "vtable_align":
		idx := vtableSize
		if name == "vtable_align" {
			idx = vtableAlign
		}
		return ic.result(single(fx.vtableUsize(ic.v(0), idx)))
	case "arith_offset":
		off := fb.Imul(fx.toUsize(ic.v(1)), fx.usizeConst(ic.sizeOfArg(0)))
		return ic.result(single(fb.IntToPtr(fb.Iadd(fx.asInt(ic.ptrArg(0)), off))))
	case "offset":
		a := fx.loadIfRef(ic.op(0))
		if a.kind != opImm {
			base.Unsupportedf(fx.span, "codegen: offset intrinsic on wide pointer %v", a.layout.Ty)
		}
		return ic.result(fx.scalarBinop(mir.BinOffset, a.a, ic.imm(1), ic.targs.TypeAt(0), ic.targs.TypeAt(1)))
	case "ptr_mask":
		return ic.result(single(fb.IntToPtr(fb.Band(fx.asInt(ic.ptrArg(0)), fx.toUsize(ic.v(1))))))
	case "ptr_offset_from", "ptr_offset_from_unsigned":
		return ic.result(single(ic.ptrOffsetFrom(name == "ptr_offset_from")))
	case "copy", "copy_nonoverlapping":
		ic.copyIntrinsic(name == "copy", false, ic.ptrArg(1), ic.ptrArg(0))
		return ic.zst()
	case "volatile_copy_memory", "volatile_copy_nonoverlapping_memory":
		ic.copyIntrinsic(name == "volatile_copy_memory", true, ic.ptrArg(0), ic.ptrArg(1))
		return ic.zst()
	case "write_bytes", "volatile_set_memory":
		ic.memsetIntrinsic(name == "volatile_set_memory")
		return ic.zst()
	case "volatile_load", "unaligned_volatile_load":
		return fx.volatileLoad(ic.ptrArg(0), ic.dest), intrValue
	case "volatile_store", "unaligned_volatile_store":
		fx.volatileStore(ic.op(1), ic.ptrArg(0))
		return ic.zst()
	case "nontemporal_store":
		// A plain store: MOVNT* is only a cache hint.
		val := ic.op(1)
		fx.storeOperand(val, placeRef{placeValue{ptr: ic.ptrArg(0), align: val.layout.Align}, val.layout})
		return ic.zst()
	case "read_via_copy":
		return fx.loadOperand(placeRef{placeValue{ptr: ic.ptrArg(0), align: ic.dest.Align}, ic.dest}), intrValue
	case "write_via_move":
		val := ic.op(1)
		fx.storeOperand(val, placeRef{placeValue{ptr: ic.ptrArg(0), align: val.layout.Align}, val.layout})
		return ic.zst()
	case "compare_bytes":
		r := fx.callBuiltin("memcmp", []backend.Param{backend.Scalar(backend.Ptr), backend.Scalar(backend.Ptr), backend.Scalar(backend.I64)},
			[]backend.Type{backend.I32}, ic.ptrArg(0), ic.ptrArg(1), fx.toUsize(ic.v(2)))
		return ic.result(single(r[0]))
	case "raw_eq":
		return ic.result(single(ic.rawEq()))
	case "typed_swap_nonoverlapping":
		ic.typedSwap()
		return ic.zst()
	case "black_box":
		return ic.blackBox(), intrValue
	case "select_unpredictable":
		return ic.selectUnpredictable(), intrValue
	case "transmute", "transmute_unchecked":
		return fx.transmuteOperand(ic.op(0), ic.dest), intrValue
	case "discriminant_value":
		p, _ := ic.ptrParts(0)
		pl := fx.layoutOf(ic.targs.TypeAt(0))
		e := fx.loadOperand(placeRef{placeValue{ptr: fx.toPtr(p), align: pl.Align}, pl})
		return ic.result(fx.codegenGetDiscr(e, ic.dest))
	case "ptr_metadata":
		if ic.dest.IsZST() {
			return ic.zst()
		}
		_, meta := ic.ptrParts(0)
		if !meta.IsValid() {
			base.Bugf("codegen: ptr_metadata of a thin pointer with metadata type %v", ic.dest.Ty)
		}
		return ic.result(single(meta))
	case "aggregate_raw_ptr":
		data := single(fx.toPtr(ic.v(0)))
		if ic.dest.BackendRepr.Kind == layout.ReprScalarPair {
			return pairOperand(data, ic.imm(1), ic.dest), intrValue
		}
		return ic.result(data)
	case "three_way_compare":
		return ic.result(fx.threeWayCmp(ic.imm(0), ic.imm(1), ic.op(0).layout.Ty))
	case "exact_div", "unchecked_div":
		return ic.binop(mir.BinDiv)
	case "unchecked_rem":
		return ic.binop(mir.BinRem)
	case "unchecked_add":
		return ic.binop(mir.BinAddUnchecked)
	case "unchecked_sub":
		return ic.binop(mir.BinSubUnchecked)
	case "unchecked_mul":
		return ic.binop(mir.BinMulUnchecked)
	case "unchecked_shl":
		return ic.binop(mir.BinShlUnchecked)
	case "unchecked_shr":
		return ic.binop(mir.BinShrUnchecked)
	case "wrapping_add":
		return ic.binop(mir.BinAdd)
	case "wrapping_sub":
		return ic.binop(mir.BinSub)
	case "wrapping_mul":
		return ic.binop(mir.BinMul)
	case "add_with_overflow":
		return ic.checkedBinop(mir.BinAddWithOverflow)
	case "sub_with_overflow":
		return ic.checkedBinop(mir.BinSubWithOverflow)
	case "mul_with_overflow":
		return ic.checkedBinop(mir.BinMulWithOverflow)
	case "ctlz", "ctlz_nonzero", "cttz", "cttz_nonzero", "ctpop", "bswap", "bitreverse",
		"saturating_add", "saturating_sub", "integer_min", "integer_max", "disjoint_bitor",
		"rotate_left", "rotate_right", "unchecked_funnel_shl", "unchecked_funnel_shr":
		return ic.intOp()
	case "carrying_mul_add":
		return ic.carryingMulAdd(), intrValue
	case "float_to_int_unchecked":
		f := ic.v(0)
		signed := ic.dest.Ty.IsSigned()
		t, wide := scalarType(ic.dest.BackendRepr.A, fx.span)
		switch {
		case wide:
			return ic.result(fx.wfromFloat(f, signed))
		case signed:
			return ic.result(single(fb.FcvtToSint(t, f)))
		}
		return ic.result(single(fb.FcvtToUint(t, f)))
	case "fadd_fast", "fadd_algebraic":
		return ic.result(single(fb.Fadd(ic.v(0), ic.v(1))))
	case "fsub_fast", "fsub_algebraic":
		return ic.result(single(fb.Fsub(ic.v(0), ic.v(1))))
	case "fmul_fast", "fmul_algebraic":
		return ic.result(single(fb.Fmul(ic.v(0), ic.v(1))))
	case "fdiv_fast", "fdiv_algebraic":
		return ic.result(single(fb.Fdiv(ic.v(0), ic.v(1))))
	case "frem_fast", "frem_algebraic":
		return ic.result(single(fx.frem(ic.v(0), ic.v(1))))
	case "sqrt", "fabs", "floor", "ceil", "trunc", "round", "round_ties_even", "fma", "fmuladd", "powi", "powf",
		"exp", "exp2", "log", "log10", "log2", "sin", "cos":
		return ic.result(single(ic.floatMath()))
	case "copysignf16", "copysignf32", "copysignf64", "copysignf128":
		return ic.result(single(fb.Copysign(ic.v(0), ic.v(1))))
	case "minimumf16", "minimumf32", "minimumf64", "minimumf128":
		return ic.result(single(fx.floatMinMaximum(ic.v(0), ic.v(1), false)))
	case "maximumf16", "maximumf32", "maximumf64", "maximumf128":
		return ic.result(single(fx.floatMinMaximum(ic.v(0), ic.v(1), true)))
	case "minimum_number_nsz_f16", "minimum_number_nsz_f32", "minimum_number_nsz_f64", "minimum_number_nsz_f128":
		return ic.result(single(fx.floatMinMaxNum(ic.v(0), ic.v(1), false)))
	case "maximum_number_nsz_f16", "maximum_number_nsz_f32", "maximum_number_nsz_f64", "maximum_number_nsz_f128":
		return ic.result(single(fx.floatMinMaxNum(ic.v(0), ic.v(1), true)))
	case "catch_unwind":
		return ic.result(ic.catchUnwind())
	case "va_arg":
		return retype(fx.vaArg(ic.ptrArg(0), ic.dest), ic.dest), intrValue
	case "va_copy", "va_end":
		// On x86-64 va_copy is a memcpy and va_end a no-op: the fallback
		// bodies (VaList::duplicate, nothing) are exactly that.
		return operandRef{}, intrFallback
	case "autodiff", "offload", "offload_get_num_devices", "gpu_launch_sized_workgroup_mem", "amdgpu_dispatch_ptr":
		base.Unsupportedf(fx.span, "codegen: intrinsic %s is not supported on x86_64", name)
	case "const_eval_select", "slice_get_unchecked", "write_box_via_move":
		base.Bugf("codegen: intrinsic %s must have been lowered in MIR", name)
	case "rustc_peek":
		base.Bugf("codegen: rustc_peek reached codegen")
	case "size_of", "align_of", "needs_drop", "type_name", "type_id", "variant_count", "offset_of", "field_offset":
		base.Bugf("codegen: nullary intrinsic %s must be called in a const block", name)
	}
	return operandRef{}, intrFallback
}

// binop applies a MIR binary operation to the two arguments.
func (ic *intrCall) binop(op mir.BinOp) (operandRef, intrOutcome) {
	return ic.result(ic.fx.scalarBinop(op, ic.imm(0), ic.imm(1), ic.op(0).layout.Ty, ic.op(1).layout.Ty))
}

// checkedBinop returns the (result, overflowed) tuple of a MIR
// overflow-checked binary operation.
func (ic *intrCall) checkedBinop(op mir.BinOp) (operandRef, intrOutcome) {
	r, o := ic.fx.checkedBinop(op, ic.imm(0), ic.imm(1), ic.op(0).layout.Ty)
	return ic.fx.intrAggregate(ic.dest, r, single(o)), intrValue
}

// intrAggregate builds a two-field tuple (T, U) of layout l from field
// values (rustc OperandRefBuilder).
func (fx *fnCx) intrAggregate(l layout.TyAndLayout, f0, f1 val) operandRef {
	if l.BackendRepr.Kind == layout.ReprScalarPair {
		o0, o1 := l.Fields.Offset(0), l.Fields.Offset(1)
		switch {
		case o0 == 0 && o1 == l.BackendRepr.BOffset:
			return pairOperand(f0, f1, l)
		case o1 == 0 && o0 == l.BackendRepr.BOffset:
			return pairOperand(f1, f0, l)
		}
	}
	slot := fx.newSlot(l)
	fx.storeScalar(f0, slot.ptr, int64(l.Fields.Offset(0)))
	fx.storeScalar(f1, slot.ptr, int64(l.Fields.Offset(1)))
	return fx.loadOperand(slot)
}

// ptrOffsetFrom computes (a - b) / size_of::<T>() (exact division).
func (ic *intrCall) ptrOffsetFrom(signed bool) backend.Value {
	fx, fb := ic.fx, ic.fx.fb
	size := ic.sizeOfArg(0)
	d := fb.Isub(fx.asInt(ic.ptrArg(0)), fx.asInt(ic.ptrArg(1)))
	switch {
	case size == 1:
		return d
	case size > 0 && size&(size-1) == 0:
		// The division is exact: a shift computes it.
		sh := fx.usizeConst(int64(bits.TrailingZeros64(uint64(size))))
		if signed {
			return fb.Sshr(d, sh)
		}
		return fb.Ushr(d, sh)
	case size == 0:
		base.Bugf("codegen: ptr_offset_from on zero-sized %v", ic.targs.TypeAt(0))
	}
	if signed {
		return fb.Sdiv(d, fx.usizeConst(size))
	}
	return fb.Udiv(d, fx.usizeConst(size))
}

// copyIntrinsic copies count elements of T (argument 2) from src to dst
// (rustc copy_intrinsic). Volatile copies always call the C library,
// which the backend never removes or merges.
func (ic *intrCall) copyIntrinsic(overlap, volatile bool, dst, src backend.Value) {
	fx, fb := ic.fx, ic.fx.fb
	size := ic.sizeOfArg(0)
	if size == 0 {
		return
	}
	if n, ok := ic.constUsize(2); ok && !volatile {
		if overlap {
			fb.Memmove(dst, src, n*size)
		} else {
			fb.Memcpy(dst, src, n*size)
		}
		return
	}
	nbytes := fb.Imul(fx.toUsize(ic.v(2)), fx.usizeConst(size))
	if overlap {
		fb.MemmoveDyn(dst, src, nbytes)
	} else {
		fb.MemcpyDyn(dst, src, nbytes)
	}
}

// memsetIntrinsic sets count elements of T at dst to the byte val (rustc
// memset_intrinsic).
func (ic *intrCall) memsetIntrinsic(volatile bool) {
	fx, fb := ic.fx, ic.fx.fb
	size := ic.sizeOfArg(0)
	if size == 0 {
		return
	}
	dst, b := ic.ptrArg(0), ic.v(1)
	if n, ok := ic.constUsize(2); ok && !volatile {
		fb.Memset(dst, b, n*size)
		return
	}
	fb.MemsetDyn(dst, b, fb.Imul(fx.toUsize(ic.v(2)), fx.usizeConst(size)))
}

// volatileLoad reads a value of layout l at ptr with volatile accesses:
// scalar by scalar, or through the C library for memory layouts.
func (fx *fnCx) volatileLoad(ptr backend.Value, l layout.TyAndLayout) operandRef {
	scalar := func(s layout.Scalar, off int64) val {
		t, wide := scalarType(s, fx.span)
		if wide {
			return val{fx.fb.VolatileLoad(backend.I64, fx.ptrAdd(ptr, off)), fx.fb.VolatileLoad(backend.I64, fx.ptrAdd(ptr, off+8))}
		}
		return single(fx.fb.VolatileLoad(t, fx.ptrAdd(ptr, off)))
	}
	switch {
	case l.IsZST():
		return zstOperand(l)
	case l.BackendRepr.Kind == layout.ReprScalar:
		return immOperand(scalar(l.BackendRepr.A, 0), l)
	case l.BackendRepr.Kind == layout.ReprScalarPair:
		return pairOperand(scalar(l.BackendRepr.A, 0), scalar(l.BackendRepr.B, int64(l.BackendRepr.BOffset)), l)
	}
	slot := fx.newSlot(l)
	fx.fb.MemcpyDyn(slot.ptr, ptr, fx.usizeConst(int64(l.Size)))
	return fx.loadOperand(slot)
}

// volatileStore writes op at ptr with volatile accesses.
func (fx *fnCx) volatileStore(op operandRef, ptr backend.Value) {
	scalar := func(v val, off int64) {
		fx.fb.VolatileStore(v.lo, fx.ptrAdd(ptr, off))
		if v.wide() {
			fx.fb.VolatileStore(v.hi, fx.ptrAdd(ptr, off+8))
		}
	}
	l := op.layout
	switch {
	case l.IsZST():
	case l.BackendRepr.Kind == layout.ReprScalar:
		scalar(fx.immOf(op), 0)
	case l.BackendRepr.Kind == layout.ReprScalarPair:
		a, b := fx.loadIfRef(op).pair()
		scalar(a, 0)
		scalar(b, int64(l.BackendRepr.BOffset))
	default:
		fx.fb.MemcpyDyn(ptr, fx.spill(op).ptr, fx.usizeConst(int64(l.Size)))
	}
}

// rawEq compares the bytes of two values of type T (cg_llvm raw_eq):
// small values word by word, others with memcmp.
func (ic *intrCall) rawEq() backend.Value {
	fx, fb := ic.fx, ic.fx.fb
	size := ic.sizeOfArg(0)
	if size == 0 {
		return fx.boolConst(true).lo
	}
	a, b := ic.ptrArg(0), ic.ptrArg(1)
	if size > 16 {
		r := fx.callBuiltin("memcmp", []backend.Param{backend.Scalar(backend.Ptr), backend.Scalar(backend.Ptr), backend.Scalar(backend.I64)},
			[]backend.Type{backend.I32}, a, b, fx.usizeConst(size))
		return fb.Icmp(backend.IntEq, r[0], fb.Iconst(backend.I32, 0))
	}
	acc := fx.i64c(0)
	for off := int64(0); off < size; {
		t := backend.I64
		switch rem := size - off; {
		case rem < 2:
			t = backend.I8
		case rem < 4:
			t = backend.I16
		case rem < 8:
			t = backend.I32
		}
		x := fb.Bxor(fb.Load(t, a, off), fb.Load(t, b, off))
		if t != backend.I64 {
			x = fb.Uextend(backend.I64, x)
		}
		acc = fb.Bor(acc, x)
		off += t.Size()
	}
	return fb.Icmp(backend.IntEq, acc, fx.i64c(0))
}

// typedSwap swaps the values of type T behind the two pointers (rustc
// typed_place_swap).
func (ic *intrCall) typedSwap() {
	fx := ic.fx
	l := fx.layoutOf(ic.targs.TypeAt(0))
	if l.IsZST() {
		return
	}
	px := placeRef{placeValue{ptr: ic.ptrArg(0), align: l.Align}, l}
	py := placeRef{placeValue{ptr: ic.ptrArg(1), align: l.Align}, l}
	x := fx.loadOperand(px)
	if x.kind == opRef {
		tmp := fx.newSlot(l)
		fx.storeOperand(x, tmp)
		x = fx.loadOperand(tmp)
	}
	fx.storeOperand(fx.loadOperand(py), px)
	fx.storeOperand(x, py)
}

// blackBox returns its argument through memory and a compiler barrier,
// so that the backend can neither see the value nor drop its computation
// (cg_llvm black_box: an empty asm block clobbering memory).
func (ic *intrCall) blackBox() operandRef {
	fx := ic.fx
	op := ic.op(0)
	if ic.dest.IsZST() {
		fx.fb.Fence(backend.AcqRel)
		return zstOperand(ic.dest)
	}
	slot := fx.newSlot(ic.dest)
	fx.storeOperand(op, slot)
	fx.fb.Fence(backend.AcqRel)
	return fx.loadOperand(slot)
}

// selectUnpredictable selects between two values without a branch.
func (ic *intrCall) selectUnpredictable() operandRef {
	fx := ic.fx
	l := ic.dest
	c := ic.v(0)
	t, f := fx.loadIfRef(ic.op(1)), fx.loadIfRef(ic.op(2))
	switch {
	case l.IsZST():
		return zstOperand(l)
	case t.kind == opImm:
		return immOperand(fx.selectVal(c, t.a, f.immediate()), l)
	case t.kind == opPair:
		fa, fb2 := f.pair()
		return pairOperand(fx.selectVal(c, t.a, fa), fx.selectVal(c, t.b, fb2), l)
	}
	tp, fp := fx.spill(t), fx.spill(f)
	p := fx.fb.Select(c, tp.ptr, fp.ptr)
	return operandRef{kind: opRef, ref: placeValue{ptr: p, align: l.Align}, layout: l}
}

// intBits returns the width and signedness of an integer type.
func (ic *intrCall) intBits(t *ty.Ty) (uint, bool) {
	switch t.Kind() {
	case ty.Int:
		return t.IntTy().BitWidth(), true
	case ty.Uint:
		return t.UintTy().BitWidth(), false
	}
	base.Bugf("codegen: intrinsic %s on non-integer type %v", ic.name, t)
	return 0, false
}

// toU32 converts a bit count to the u32 result of ctlz & co.
func (fx *fnCx) toU32(v backend.Value) backend.Value {
	switch s := v.Type().Size(); {
	case s < 4:
		return fx.fb.Uextend(backend.I32, v)
	case s > 4:
		return fx.fb.Ireduce(backend.I32, v)
	}
	return v
}

// intOp generates the integer intrinsics of cg_llvm on all widths,
// 128-bit ones on (lo, hi) halves.
func (ic *intrCall) intOp() (operandRef, intrOutcome) {
	fx, fb := ic.fx, ic.fx.fb
	if ic.name == "disjoint_bitor" && ic.op(0).layout.Ty.IsBool() {
		// `impl DisjointBitOr for bool`: an or of the 0/1 bytes.
		return ic.result(single(fb.Bor(ic.v(0), ic.v(1))))
	}
	width, signed := ic.intBits(ic.op(0).layout.Ty)
	x := ic.imm(0)
	w := x.wide()
	switch ic.name {
	case "ctlz", "ctlz_nonzero":
		if w {
			return ic.result(single(fx.toU32(fx.wctlz(x))))
		}
		return ic.result(single(fx.toU32(fb.Clz(x.lo))))
	case "cttz", "cttz_nonzero":
		if w {
			return ic.result(single(fx.toU32(fx.wcttz(x))))
		}
		return ic.result(single(fx.toU32(fb.Ctz(x.lo))))
	case "ctpop":
		if w {
			return ic.result(single(fx.toU32(fx.wctpop(x))))
		}
		return ic.result(single(fx.toU32(fb.Popcnt(x.lo))))
	case "bswap":
		if w {
			return ic.result(fx.wbswap(x))
		}
		return ic.result(single(fb.Bswap(x.lo)))
	case "bitreverse":
		if w {
			return ic.result(fx.wbitrev(x))
		}
		return ic.result(single(fb.Bitrev(x.lo)))
	case "rotate_left":
		if w {
			return ic.result(fx.wrotl(x, ic.imm(1)))
		}
		return ic.result(single(fb.Rotl(x.lo, ic.v(1))))
	case "rotate_right":
		if w {
			return ic.result(fx.wrotr(x, ic.imm(1)))
		}
		return ic.result(single(fb.Rotr(x.lo, ic.v(1))))
	}
	y := ic.imm(1)
	switch ic.name {
	case "disjoint_bitor":
		if w {
			return ic.result(fx.wor(x, y))
		}
		return ic.result(single(fb.Bor(x.lo, y.lo)))
	case "integer_min", "integer_max":
		cc := backend.IntULt
		if signed {
			cc = backend.IntSLt
		}
		lt := fx.cmpInt(cc, x, y)
		if ic.name == "integer_min" {
			return ic.result(fx.selectVal(lt, x, y))
		}
		return ic.result(fx.selectVal(lt, y, x))
	case "saturating_add", "saturating_sub":
		return ic.result(ic.saturating(x, y, width, signed))
	case "unchecked_funnel_shl", "unchecked_funnel_shr":
		return ic.result(ic.funnelShift(x, y, ic.imm(2), width, ic.name == "unchecked_funnel_shl"))
	}
	base.Bugf("codegen: integer intrinsic %s", ic.name)
	return operandRef{}, intrFallback
}

// saturating computes saturating_add/saturating_sub (llvm.[su]{add,sub}.sat).
func (ic *intrCall) saturating(x, y val, width uint, signed bool) val {
	fx, fb := ic.fx, ic.fx.fb
	add := ic.name == "saturating_add"
	if x.wide() {
		var r val
		var o backend.Value
		if add {
			r, o = fx.waddOverflow(x, y, signed)
		} else {
			r, o = fx.wsubOverflow(x, y, signed)
		}
		var sat val
		switch {
		case !signed && add:
			sat = fx.wconst(^uint64(0), ^uint64(0))
		case !signed:
			sat = fx.wconst(0, 0)
		default:
			// Overflow saturates toward the sign of y (add) or of -y (sub).
			yNeg := fb.Icmp(backend.IntSLt, y.hi, fx.i64c(0))
			minV, maxV := fx.wconst(0, 1<<63), fx.wconst(^uint64(0), 1<<63-1)
			if add {
				sat = fx.wsel(yNeg, minV, maxV)
			} else {
				sat = fx.wsel(yNeg, maxV, minV)
			}
		}
		return fx.wsel(o, sat, r)
	}
	a, b := x.lo, y.lo
	t := a.Type()
	var r, o backend.Value
	switch {
	case add && signed:
		r, o = fb.SaddOverflow(a, b)
	case add:
		r, o = fb.UaddOverflow(a, b)
	case signed:
		r, o = fb.SsubOverflow(a, b)
	default:
		r, o = fb.UsubOverflow(a, b)
	}
	var sat backend.Value
	switch {
	case !signed && add:
		sat = fb.Iconst(t, -1)
	case !signed:
		sat = fb.Iconst(t, 0)
	default:
		minC := int64(-1) << (width - 1)
		minV, maxV := fb.Iconst(t, minC), fb.Iconst(t, ^minC)
		yNeg := fb.Icmp(backend.IntSLt, b, fb.Iconst(t, 0))
		if add {
			sat = fb.Select(yNeg, minV, maxV)
		} else {
			sat = fb.Select(yNeg, maxV, minV)
		}
	}
	return single(fb.Select(o, sat, r))
}

// funnelShift computes llvm.fshl/fshr with a shift below the width:
// fshl(a, b, s) = a << s | b >> (w - s), fshr(a, b, s) = a << (w - s) | b >> s.
func (ic *intrCall) funnelShift(a, b, s val, width uint, left bool) val {
	fx, fb := ic.fx, ic.fx.fb
	if a.wide() {
		sh := fx.shiftAmount(s)
		inv := single(fb.Isub(fx.i64c(127), sh))
		one := single(fx.i64c(1))
		if left {
			return fx.wor(fx.wshl(a, single(sh)), fx.wshr(fx.wshr(b, one, false), inv, false))
		}
		return fx.wor(fx.wshl(fx.wshl(a, one), inv), fx.wshr(b, single(sh), false))
	}
	t := a.lo.Type()
	sh := fx.shiftAmt(s, t)
	inv := fb.Isub(fb.Iconst(t, int64(width-1)), sh)
	one := fb.Iconst(t, 1)
	if left {
		return single(fb.Bor(fb.Ishl(a.lo, sh), fb.Ushr(fb.Ushr(b.lo, one), inv)))
	}
	return single(fb.Bor(fb.Ishl(fb.Ishl(a.lo, one), inv), fb.Ushr(b.lo, sh)))
}

// carryingMulAdd computes a * b + c + d in double width and returns the
// (low as unsigned, high) pair (cg_llvm carrying_mul_add).
func (ic *intrCall) carryingMulAdd() operandRef {
	fx, fb := ic.fx, ic.fx.fb
	width, signed := ic.intBits(ic.targs.TypeAt(0))
	a, b, c, d := ic.imm(0), ic.imm(1), ic.imm(2), ic.imm(3)
	zero := fx.i64c(0)
	sign := func(v backend.Value) backend.Value {
		if signed {
			return fb.Sshr(v, fx.i64c(63))
		}
		return zero
	}
	switch {
	case width <= 32:
		t := a.lo.Type()
		ext := func(v backend.Value) backend.Value {
			if signed {
				return fb.Sextend(backend.I64, v)
			}
			return fb.Uextend(backend.I64, v)
		}
		wv := fb.Iadd(fb.Iadd(fb.Imul(ext(a.lo), ext(b.lo)), ext(c.lo)), ext(d.lo))
		lo := fb.Ireduce(t, wv)
		hi := fb.Ireduce(t, fb.Ushr(wv, fx.i64c(int64(width))))
		return fx.intrAggregate(ic.dest, single(lo), single(hi))
	case width == 64:
		var hi, lo backend.Value
		if signed {
			hi, lo = fb.SmulWide(a.lo, b.lo)
		} else {
			hi, lo = fb.UmulWide(a.lo, b.lo)
		}
		r := []backend.Value{lo, hi}
		r = fx.limbsAdd(r, []backend.Value{c.lo, sign(c.lo)})
		r = fx.limbsAdd(r, []backend.Value{d.lo, sign(d.lo)})
		return fx.intrAggregate(ic.dest, single(r[0]), single(r[1]))
	}
	// 128 bits: the 256-bit product from four 64x64 products, corrected
	// for negative signed operands (a*b - 2^128 * (a<0 ? b : 0) - ...).
	h00, l00 := fb.UmulWide(a.lo, b.lo)
	h01, l01 := fb.UmulWide(a.lo, b.hi)
	h10, l10 := fb.UmulWide(a.hi, b.lo)
	h11, l11 := fb.UmulWide(a.hi, b.hi)
	r := []backend.Value{l00, h00, l11, h11}
	r = fx.limbsAdd(r, []backend.Value{zero, l01, h01, zero})
	r = fx.limbsAdd(r, []backend.Value{zero, l10, h10, zero})
	if signed {
		an, bn := sign(a.hi), sign(b.hi)
		r = fx.limbsSub(r, []backend.Value{zero, zero, fb.Band(b.lo, an), fb.Band(b.hi, an)})
		r = fx.limbsSub(r, []backend.Value{zero, zero, fb.Band(a.lo, bn), fb.Band(a.hi, bn)})
	}
	r = fx.limbsAdd(r, []backend.Value{c.lo, c.hi, sign(c.hi), sign(c.hi)})
	r = fx.limbsAdd(r, []backend.Value{d.lo, d.hi, sign(d.hi), sign(d.hi)})
	return fx.intrAggregate(ic.dest, val{r[0], r[1]}, val{r[2], r[3]})
}

// limbsAdd adds two little-endian multi-word integers of I64 limbs.
func (fx *fnCx) limbsAdd(x, y []backend.Value) []backend.Value {
	out := make([]backend.Value, len(x))
	c := fx.i64c(0)
	for i := range x {
		out[i], c = fx.fb.AddCarry(x[i], y[i], c)
	}
	return out
}

// limbsSub subtracts two little-endian multi-word integers of I64 limbs.
func (fx *fnCx) limbsSub(x, y []backend.Value) []backend.Value {
	out := make([]backend.Value, len(x))
	c := fx.i64c(0)
	for i := range x {
		out[i], c = fx.fb.SubBorrow(x[i], y[i], c)
	}
	return out
}

// libmNames maps the transcendental intrinsics to their C library
// functions for f64 and f32 (what LLVM lowers llvm.sin & co. to).
var libmNames = map[string][2]string{
	"sin": {"sin", "sinf"}, "cos": {"cos", "cosf"}, "powf": {"pow", "powf"},
	"exp": {"exp", "expf"}, "exp2": {"exp2", "exp2f"}, "log": {"log", "logf"},
	"log10": {"log10", "log10f"}, "log2": {"log2", "log2f"},
}

// floatMath generates the float intrinsics generic over the float type.
func (ic *intrCall) floatMath() backend.Value {
	fx, fb := ic.fx, ic.fx.fb
	x := ic.v(0)
	t := x.Type()
	if !t.IsFloat() {
		base.Bugf("codegen: intrinsic %s on %v", ic.name, ic.op(0).layout.Ty)
	}
	switch ic.name {
	case "sqrt":
		return fb.Sqrt(x)
	case "fabs":
		return fb.Fabs(x)
	case "floor":
		return fx.libmCall("floor", "floorf", x)
	case "ceil":
		return fx.libmCall("ceil", "ceilf", x)
	case "trunc":
		return fx.libmCall("trunc", "truncf", x)
	case "round":
		return fx.libmCall("round", "roundf", x)
	case "round_ties_even":
		return fx.libmCall("roundeven", "roundevenf", x)
	case "fma":
		return fx.libmCall("fma", "fmaf", x, ic.v(1), ic.v(2))
	case "fmuladd":
		// Without FMA instructions LLVM lowers fmuladd to a multiply and
		// an add.
		return fb.Fadd(fb.Fmul(x, ic.v(1)), ic.v(2))
	case "powi":
		name := "__powidf2"
		if t == backend.F32 {
			name = "__powisf2"
		}
		return fx.callBuiltin(name, []backend.Param{backend.Scalar(t), backend.Scalar(backend.I32)}, []backend.Type{t}, x, ic.v(1))[0]
	}
	names := libmNames[ic.name]
	name := names[0]
	if t == backend.F32 {
		name = names[1]
	}
	if ic.name == "powf" {
		return fx.callBuiltin(name, []backend.Param{backend.Scalar(t), backend.Scalar(t)}, []backend.Type{t}, x, ic.v(1))[0]
	}
	return fx.callBuiltin(name, []backend.Param{backend.Scalar(t)}, []backend.Type{t}, x)[0]
}

// floatMinMaximum computes the IEEE 754-2019 minimum/maximum
// (llvm.minimum/maximum): NaN if either operand is NaN, -0 < +0.
func (fx *fnCx) floatMinMaximum(a, b backend.Value, isMax bool) backend.Value {
	fb := fx.fb
	t := a.Type()
	it := backend.I64
	if t == backend.F32 {
		it = backend.I32
	}
	lt := fb.Fcmp(backend.FloatLt, a, b)
	gt := fb.Fcmp(backend.FloatGt, a, b)
	// Equal operands differ at most in the sign of zero: or-ing the bits
	// picks -0 for minimum, and-ing them +0 for maximum.
	ai, bi := fb.Bitcast(it, a), fb.Bitcast(it, b)
	var eq backend.Value
	if isMax {
		eq = fb.Bitcast(t, fb.Band(ai, bi))
		lt, gt = gt, lt
	} else {
		eq = fb.Bitcast(t, fb.Bor(ai, bi))
	}
	r := fb.Select(lt, a, fb.Select(gt, b, eq))
	return fb.Select(fb.Fcmp(backend.FloatUno, a, b), fb.Fadd(a, b), r)
}

// floatMinMaxNum computes IEEE minimumNumber/maximumNumber with
// unspecified signed-zero order (llvm.minimumnum/maximumnum nsz): a NaN
// operand is ignored unless both are NaN.
func (fx *fnCx) floatMinMaxNum(a, b backend.Value, isMax bool) backend.Value {
	fb := fx.fb
	cc := backend.FloatLt
	if isMax {
		cc = backend.FloatGt
	}
	r := fb.Select(fb.Fcmp(cc, a, b), a, b)
	return fb.Select(fb.Fcmp(backend.FloatUno, b, b), a, r)
}

// atomicOrdering decodes an `AtomicOrdering` const generic argument (an
// enum valtree whose first child is the variant index; rustc
// ScalarInt::to_atomic_ordering).
func atomicOrdering(c *ty.Const) backend.Ordering {
	if c.Kind() != ty.ConstValue {
		base.Bugf("codegen: atomic ordering %v is not a value", c)
	}
	vt := c.ValTree()
	if !vt.IsLeaf() {
		vt = vt.Branch()[0].ValTree()
	}
	switch vt.Leaf().Data().Lo {
	case 0:
		return backend.Relaxed
	case 1:
		return backend.Release
	case 2:
		return backend.Acquire
	case 3:
		return backend.AcqRel
	case 4:
		return backend.SeqCst
	}
	base.Bugf("codegen: invalid atomic ordering %v", c)
	return 0
}

// atomicRMWOps maps the read-modify-write intrinsics to backend
// operations.
var atomicRMWOps = map[string]backend.AtomicRMWOp{
	"xchg": backend.AtomicXchg, "xadd": backend.AtomicAdd, "xsub": backend.AtomicSub,
	"and": backend.AtomicAnd, "nand": backend.AtomicNand, "or": backend.AtomicOr, "xor": backend.AtomicXor,
	"max": backend.AtomicSMax, "min": backend.AtomicSMin, "umax": backend.AtomicUMax, "umin": backend.AtomicUMin,
}

// atomic generates the atomic_* intrinsics; op is the name without the
// prefix. The orderings are const generic arguments.
func (ic *intrCall) atomic(op string) (operandRef, intrOutcome) {
	fx, fb := ic.fx, ic.fx.fb
	ord := func(i int) backend.Ordering { return atomicOrdering(ic.targs.ConstAt(i)) }
	switch op {
	case "fence":
		fb.Fence(ord(0))
		return ic.zst()
	case "singlethreadfence":
		// A signal fence orders only the compiler on x86-64 (TSO).
		fb.Fence(backend.AcqRel)
		return ic.zst()
	}
	t := ic.targs.TypeAt(0)
	tl := fx.layoutOf(t)
	if !t.IsIntegral() && !t.IsUnsafePtr() || tl.BackendRepr.Kind != layout.ReprScalar {
		base.Bugf("codegen: atomic_%s on %v", op, t)
	}
	bt, wide := scalarType(tl.BackendRepr.A, fx.span)
	if wide {
		base.Unsupportedf(fx.span, "codegen: 128-bit atomic_%s on %v", op, t)
	}
	ptr := ic.ptrArg(0)
	switch op {
	case "load":
		return ic.result(fx.bitcastScalar(single(fb.AtomicLoad(bt, ptr, ord(1))), ic.dest.BackendRepr.A))
	case "store":
		fb.AtomicStore(ic.v(1), ptr, ord(1))
		return ic.zst()
	case "cxchg", "cxchgweak":
		old, ok := fb.AtomicCmpXchg(ptr, ic.v(1), ic.v(2), ord(1), ord(2))
		return fx.intrAggregate(ic.dest, single(old), single(ok)), intrValue
	}
	rop, known := atomicRMWOps[op]
	if !known {
		base.Bugf("codegen: unknown atomic intrinsic atomic_%s", op)
	}
	ordIdx := 1
	switch op {
	case "xadd", "xsub", "and", "nand", "or", "xor":
		// atomic_xadd<T, U, ORD>: U is T or, for pointers, usize.
		ordIdx = 2
	}
	r := fb.AtomicRMW(rop, ptr, ic.v(1), ord(ordIdx))
	return ic.result(fx.bitcastScalar(single(r), ic.dest.BackendRepr.A))
}

// catchUnwind calls try_fn(data) and reports whether it unwound, after
// calling catch_fn(data, exception) (rustc catch_unwind_intrinsic and
// codegen_gnu_try, inlined into the caller instead of a `__rust_try`
// helper function).
func (ic *intrCall) catchUnwind() val {
	fx, fb := ic.fx, ic.fx.fb
	tryOp, dataOp, catchOp := ic.op(0), ic.op(1), ic.op(2)
	trySig, tryFa := fx.fnPtrSignature(tryOp.layout.Ty)
	tryFn := fx.toPtr(fx.immOf(tryOp).lo)
	tryArgs := fx.lowerArg(nil, &tryFa.Args[0], dataOp, false, cconv(tryFa))
	if !fx.cx.unwind {
		fb.CallIndirect(trySig, tryFn, tryArgs...)
		return fx.boolConst(false)
	}
	catchSig, catchFa := fx.fnPtrSignature(catchOp.layout.Ty)
	catchFn := fx.toPtr(fx.immOf(catchOp).lo)
	normal, catch, join := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
	res := fb.DeclareVar(backend.I8)
	fb.InvokeIndirect(trySig, tryFn, tryArgs, normal, catch)
	fb.SetCatchAll(catch)

	fb.SwitchToBlock(normal)
	fb.Def(res, fb.Iconst(backend.I8, 0))
	fb.Jump(join)

	fb.SwitchToBlock(catch)
	exc := immOperand(single(fb.ExceptionPointer()), catchFa.Args[1].Layout)
	catchArgs := fx.lowerArg(nil, &catchFa.Args[0], dataOp, false, cconv(catchFa))
	catchArgs = fx.lowerArg(catchArgs, &catchFa.Args[1], exc, false, cconv(catchFa))
	fb.CallIndirect(catchSig, catchFn, catchArgs...)
	fb.Def(res, fb.Iconst(backend.I8, 1))
	fb.Jump(join)

	fb.SwitchToBlock(join)
	return single(fb.Use(res))
}

// fnPtrSignature returns the backend signature and ABI of calls through a
// function pointer of type t.
func (fx *fnCx) fnPtrSignature(t *ty.Ty) (*backend.Signature, *layout.FnAbi) {
	if t.Kind() != ty.FnPtr {
		base.Bugf("codegen: catch_unwind callback of type %v", t)
	}
	fa, err := fx.tcx.FnAbiOfFnPtr(codegenEnv, t.FnSig())
	if err != nil {
		base.Unsupportedf(fx.span, "codegen: ABI of %v: %v", t, err)
	}
	return fx.cx.signature(fa, fx.span), fa
}

// validityRequirementOf maps the assert_* intrinsics to the requirement
// they check (rustc ValidityRequirement::from_intrinsic).
func validityRequirementOf(name string) (middle.ValidityRequirement, bool) {
	switch name {
	case "assert_inhabited":
		return middle.ValidityInhabited, true
	case "assert_zero_valid":
		return middle.ValidityZero, true
	case "assert_mem_uninitialized_valid":
		return middle.ValidityUninitMitigated0x01Fill, true
	}
	return 0, false
}

// codegenPanicIntrinsic generates an assert_* intrinsic: nothing when t
// satisfies the requirement (the check_validity_requirement query, lax
// mode as rustc without -Zstrict-init-checks), else a call of the
// panic_nounwind lang item with rustc's message (rustc
// codegen_panic_intrinsic).
func (fx *fnCx) codegenPanicIntrinsic(req middle.ValidityRequirement, t *ty.Ty, k *mir.Call, si mir.SourceInfo) {
	ok, err := fx.tcx.CheckValidityRequirement(req, codegenEnv, t)
	if err != nil {
		base.Bugf("codegen: validity of %v: %v", t, err)
	}
	if ok {
		if k.Target == mir.NoBlock {
			fx.fb.Unreachable()
		} else {
			fx.fb.Jump(fx.llbb(k.Target))
		}
		return
	}
	// rustc formats under with_no_visible_paths! and with_no_trimmed_paths!.
	ts := ty.PrintStyle{NoVisiblePaths: true}.Ty(fx.tcx, t)
	var msg string
	switch {
	case fx.layoutOf(t).IsUninhabited():
		msg = "attempted to instantiate uninhabited type `" + ts + "`"
	case req == middle.ValidityZero:
		msg = "attempted to zero-initialize type `" + ts + "`, which is invalid"
	default:
		msg = "attempted to leave type `" + ts + "` uninitialized, which is invalid"
	}
	fx.callLangItem(middle.LangItemPanicNounwind, []operandRef{fx.strOperand(msg)}, si, k.Unwind)
}

// strOperand returns a `&'static str` operand for s.
func (fx *fnCx) strOperand(s string) operandRef {
	id := fx.tcx.AllocMap().ReserveAndSetMemoryDedup(mir.AllocationFromBytes([]byte(s), 1, ty.Immut), 0)
	return fx.constValueOperand(mir.SliceValue(id, uint64(len(s))), fx.layoutOf(ty.NewImmRef(ty.Types.Str)))
}
