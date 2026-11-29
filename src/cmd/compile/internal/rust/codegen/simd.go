package codegen

// SIMD support without vector registers: a port of rustc_codegen_llvm's
// generic_simd_intrinsic (semantics) in the shape of
// rustc_codegen_cranelift/src/intrinsics/simd.rs (lane-by-lane lowering).
//
// Representation. A `repr(simd)` value (BackendRepr::SimdVector, or Memory
// for non-power-of-two `repr(simd, packed)`) is always a memory operand: an
// array of lanes at the layout's size and alignment, padding included.
// Loads, stores, moves and transmutes of vectors are memory copies; the
// local analysis never keeps them in variables (ssaLayout rejects
// SimdVector). Rust-ABI functions take and return vectors indirectly
// (layout.AdjustForRustAbi: the backend has no vector registers, so
// rustc's can_pass_simd_directly is always false here); a vector passed
// by value through the SysV C ABI is rejected by argParams/retTypes.
//
// Every intrinsic reads its vector arguments lane by lane from memory and
// writes a fresh result slot, reusing the scalar operator lowering of
// binop.go/cast.go/intrinsic.go so that wrapping, shift masking,
// saturating casts and libm calls match scalar code. Vectors of up to
// simdUnroll lanes are lowered to straight-line code, longer ones to a
// loop over the lane index. Masks are read through their most significant
// bit, as LLVM does (vector_mask_to_bitmask).
//
// Status of the intrinsics of core::intrinsics::simd (all lane types
// i8-i64, u8-u64, isize, usize, f32, f64 and thin pointers where the
// intrinsic accepts them; f16 and f128 lanes are rejected with
// Unsupportedf). i128/u128 lanes, held as (lo, hi) pairs and always
// unrolled, are supported by the arithmetic, bitwise, shift, comparison,
// neg, select(_bitmask), bitmask, shuffle, insert/extract, splat,
// cast/as and reduction intrinsics; the others reject them with
// Unsupportedf:
//
//	simd_add/sub/mul/div/rem                done (div/rem by 0 and MIN/-1 are UB as in rustc; floats: fmod for rem)
//	simd_shl/shr                            done (shift amount masked to the lane width; out of range is UB)
//	simd_and/or/xor, simd_neg               done
//	simd_funnel_shl/shr                     done (llvm.fshl/fshr semantics)
//	simd_carryless_mul                      done (bitwise long multiplication)
//	simd_saturating_add/sub                 done
//	simd_eq/ne/lt/le/gt/ge                  done (0 / !0 lanes; float ne is unordered-or-not-equal)
//	simd_select, simd_select_bitmask        done (integer or [u8; N] bitmask, lane 0 = LSB)
//	simd_bitmask                            done (u8..u128 or [u8; N] result)
//	simd_shuffle                            done (constant index vector or array of u32)
//	simd_insert/extract(+_dyn), simd_splat  done
//	simd_cast, simd_as                      done (float->int saturates for both; simd_cast's out-of-range case is UB)
//	simd_cast_ptr, simd_expose_provenance,
//	simd_with_exposed_provenance            done
//	simd_arith_offset                       done
//	simd_reduce_add/mul_ordered             done (lane order, starting from the accumulator)
//	simd_reduce_add/mul_unordered           done (integers: exact; floats: LLVM's halving tree for power-of-two lane counts, lane order otherwise)
//	simd_reduce_and/or/xor/min/max          done (integers; rustc rejects float min/max)
//	simd_reduce_all/any                     done
//	simd_bswap/bitreverse/ctlz/cttz/ctpop   done
//	simd_fabs, simd_fsqrt                   done
//	simd_ceil/floor/trunc/round             done (libm ceil/floor/trunc/round)
//	simd_round_ties_even                    done (libm rint, as LLVM lowers llvm.rint without SSE4.1)
//	simd_fma                                done (libm fma)
//	simd_relaxed_fma                        done (multiply then add: llvm.fmuladd without the FMA feature)
//	simd_minimum_number_nsz/maximum_number_nsz done (NaN operand ignored; signed-zero order unspecified)
//	simd_fsin/fcos/fexp/fexp2/flog/flog10/flog2 done (libm per lane)
//	simd_gather/scatter                     done (scatter stores in lane order)
//	simd_masked_load/store                  done (the alignment parameter only matters for UB)
//	sve_* (core::intrinsics::simd::scalable) unsupported (no scalable vectors on x86-64)

import (
	"strings"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// simdUnroll is the largest lane count lowered to straight-line code;
// longer vectors loop over the lane index.
const simdUnroll = 16

// simdVec describes the lanes of a SIMD type.
type simdVec struct {
	l      layout.TyAndLayout // the vector
	el     layout.TyAndLayout // one lane
	n      int64              // lane count
	t      backend.Type       // backend type of a lane (I64 for 128-bit lanes)
	stride int64              // lane size in bytes
	wide   bool               // 128-bit integer lanes: (lo, hi) I64 pairs
}

// signed reports signed integer lanes.
func (v simdVec) signed() bool { return v.el.Ty.Kind() == ty.Int }

// float reports float lanes.
func (v simdVec) float() bool { return v.t.IsFloat() }

// simdVecOf returns the lanes of the SIMD layout l: its single field is
// an array [T; N] of primitive lanes.
func (fx *fnCx) simdVecOf(l layout.TyAndLayout) simdVec {
	if !l.Ty.IsSimd() {
		base.Bugf("codegen: SIMD intrinsic on non-SIMD type %v", l.Ty)
	}
	al := fx.lcx.FieldOf(l, 0)
	if al.Fields.Kind != layout.FieldsArray {
		base.Bugf("codegen: SIMD type %v without an array field", l.Ty)
	}
	el := fx.lcx.FieldOf(al, 0)
	if el.BackendRepr.Kind != layout.ReprScalar {
		base.Bugf("codegen: SIMD type %v with non-scalar lanes", l.Ty)
	}
	t, wide := scalarType(el.BackendRepr.A, fx.span)
	return simdVec{l: l, el: el, n: int64(al.Fields.Count), t: t, stride: int64(el.Size), wide: wide}
}

// lane is a lane index: a constant c, or the dynamic value dyn (I64) in
// lane loops and the _dyn intrinsics.
type lane struct {
	c   int64
	dyn backend.Value
}

// laneIndex returns the lane index as an I64 value.
func (fx *fnCx) laneIndex(i lane) backend.Value {
	if i.dyn.IsValid() {
		return i.dyn
	}
	return fx.i64c(i.c)
}

// laneAddr returns the address of lane i of a vector at base as a
// pointer and a constant offset.
func (fx *fnCx) laneAddr(base backend.Value, stride int64, i lane) (backend.Value, int64) {
	if !i.dyn.IsValid() {
		return base, i.c * stride
	}
	fb := fx.fb
	return fb.IntToPtr(fb.Iadd(fb.PtrToInt(base), fb.Imul(i.dyn, fx.i64c(stride)))), 0
}

// loadLane loads lane i of the vector v at base (lanes of at most 64
// bits; see loadLaneV).
func (fx *fnCx) loadLane(v simdVec, base backend.Value, i lane) backend.Value {
	if v.wide {
		unsupportedWideLanes(fx, v)
	}
	p, off := fx.laneAddr(base, v.stride, i)
	return fx.fb.Load(v.t, p, off)
}

// unsupportedWideLanes rejects an operation that has no lowering for
// 128-bit lanes.
func unsupportedWideLanes(fx *fnCx, v simdVec) {
	base.Unsupportedf(fx.span, "codegen: this SIMD operation on %v (128-bit lanes)", v.l.Ty)
}

// loadLaneV loads lane i of the vector v at base as an immediate (two
// halves for 128-bit lanes).
func (fx *fnCx) loadLaneV(v simdVec, base backend.Value, i lane) val {
	if !v.wide {
		return single(fx.loadLane(v, base, i))
	}
	p, off := fx.laneAddr(base, v.stride, i)
	return val{fx.fb.Load(backend.I64, p, off), fx.fb.Load(backend.I64, p, off+8)}
}

// storeLaneV stores the immediate x into lane i of the vector v at base.
func (fx *fnCx) storeLaneV(v simdVec, base backend.Value, i lane, x val) {
	if !v.wide {
		fx.storeLane(v, base, i, x.lo)
		return
	}
	p, off := fx.laneAddr(base, v.stride, i)
	fx.fb.Store(x.lo, p, off)
	fx.fb.Store(x.hi, p, off+8)
}

// laneMSB returns the sign bit of the integer lane x (I8 0/1).
func (fx *fnCx) laneMSB(x val) backend.Value {
	if x.wide() {
		return fx.msb(x.hi)
	}
	return fx.msb(x.lo)
}

// forLanesV is forLanes, unrolled for vectors with 128-bit lanes (lane
// loops carry no 128-bit state).
func (fx *fnCx) forLanesV(v simdVec, body func(i lane)) {
	if !v.wide {
		fx.forLanes(v.n, body)
		return
	}
	for k := range v.n {
		body(lane{c: k})
	}
}

// storeLane stores x into lane i of the vector v at base.
func (fx *fnCx) storeLane(v simdVec, base backend.Value, i lane, x backend.Value) {
	if v.wide {
		unsupportedWideLanes(fx, v)
	}
	p, off := fx.laneAddr(base, v.stride, i)
	fx.fb.Store(fx.coerceLane(x, v.t), p, off)
}

// coerceLane converts between pointer and I64 lanes (the other lane
// values already have type t).
func (fx *fnCx) coerceLane(x backend.Value, t backend.Type) backend.Value {
	switch {
	case x.Type() == t:
		return x
	case t == backend.Ptr:
		return fx.fb.IntToPtr(fx.asInt(x))
	case x.Type() == backend.Ptr && t == backend.I64:
		return fx.fb.PtrToInt(x)
	}
	base.Bugf("codegen: SIMD lane of type %v where %v is expected", x.Type(), t)
	return x
}

// fitInt zero-extends or truncates the integer x to type t.
func (fx *fnCx) fitInt(x backend.Value, t backend.Type) backend.Value {
	x = fx.asInt(x)
	switch {
	case x.Type().Size() > t.Size():
		return fx.fb.Ireduce(t, x)
	case x.Type().Size() < t.Size():
		return fx.fb.Uextend(t, x)
	}
	return x
}

// forLanes calls body for each lane index below n: unrolled with
// constant indices up to simdUnroll lanes, else in a loop. body may
// create blocks; values it computes do not outlive one call (state
// carried across lanes goes through backend variables).
func (fx *fnCx) forLanes(n int64, body func(i lane)) {
	if n <= simdUnroll {
		for i := range n {
			body(lane{c: i})
		}
		return
	}
	fb := fx.fb
	iv := fb.DeclareVar(backend.I64)
	fb.Def(iv, fx.i64c(0))
	hdr, exit := fb.CreateBlock(), fb.CreateBlock()
	fb.Jump(hdr)
	fb.SwitchToBlock(hdr)
	i := fb.Use(iv)
	body(lane{dyn: i})
	ni := fb.Iadd(i, fx.i64c(1))
	fb.Def(iv, ni)
	fb.Brif(fb.Icmp(backend.IntULt, ni, fx.i64c(n)), hdr, exit)
	fb.SwitchToBlock(exit)
}

// msb returns whether the sign bit of the integer x is set (I8 0/1): how
// LLVM reads mask lanes.
func (fx *fnCx) msb(x backend.Value) backend.Value {
	x = fx.asInt(x)
	return fx.fb.Icmp(backend.IntSLt, x, fx.fb.Iconst(x.Type(), 0))
}

// allOnes returns the mask lane of type t for the I8 condition c (0 or
// !0).
func (fx *fnCx) allOnes(c backend.Value, t backend.Type) backend.Value {
	fb := fx.fb
	return fb.Select(c, fb.Iconst(t, -1), fb.Iconst(t, 0))
}

// vec returns the lanes and address of vector argument i.
func (ic *intrCall) vec(i int) (simdVec, backend.Value) {
	op := ic.op(i)
	v := ic.fx.simdVecOf(op.layout)
	return v, ic.fx.spill(op).ptr
}

// sameLanes checks that the vectors have the same lane count.
func (ic *intrCall) sameLanes(vs ...simdVec) {
	for _, v := range vs[1:] {
		if v.n != vs[0].n {
			base.Bugf("codegen: %s: lane counts %d and %d differ (%v, %v)", ic.name, vs[0].n, v.n, vs[0].l.Ty, v.l.Ty)
		}
	}
}

// resultSlot returns the memory the vector result is built in: the call's
// destination local itself when writing it lane by lane cannot clobber an
// input before it is read (then storing the result is a no-op), else a
// new stack slot. elementwise says lane i of the result depends only on
// lane i of the inputs, so the destination may be one of the inputs.
func (ic *intrCall) resultSlot(elementwise bool) placeRef {
	fx := ic.fx
	if ic.k == nil {
		return fx.newSlot(ic.dest)
	}
	d := ic.k.Destination
	if !d.Projection.IsEmpty() || fx.locals[d.Local].kind != localPlace {
		return fx.newSlot(ic.dest)
	}
	if !elementwise && int(d.Local) <= fx.mir.ArgCount {
		// The return place and indirect arguments are caller memory an
		// argument may also point to.
		return fx.newSlot(ic.dest)
	}
	for i := range ic.args {
		o := &ic.args[i].Node
		if !o.IsPlace() {
			continue
		}
		p := o.Place
		if p.Local == d.Local && (!elementwise || p != d) {
			return fx.newSlot(ic.dest)
		}
		for _, e := range p.Projection.Slice() {
			if e.Kind == mir.ProjDeref {
				return fx.newSlot(ic.dest)
			}
		}
	}
	pl := fx.locals[d.Local].place
	return placeRef{pl.placeValue, ic.dest}
}

// simdMap is simdMapV for operations without a 128-bit lane lowering.
func (ic *intrCall) simdMap(nargs int, f func(xs []backend.Value) backend.Value) (operandRef, intrOutcome) {
	fx := ic.fx
	for j := range nargs {
		if v, _ := ic.vec(j); v.wide {
			unsupportedWideLanes(fx, v)
		}
	}
	if ov := fx.simdVecOf(ic.dest); ov.wide {
		unsupportedWideLanes(fx, ov)
	}
	xs := make([]backend.Value, nargs)
	return ic.simdMapV(nargs, func(vs []val) val {
		for j, x := range vs {
			xs[j] = x.lo
		}
		return single(f(xs))
	})
}

// simdMapV computes the destination vector lane by lane: lane i is
// f(lane i of each of the first nargs arguments).
func (ic *intrCall) simdMapV(nargs int, f func(xs []val) val) (operandRef, intrOutcome) {
	fx := ic.fx
	vs := make([]simdVec, nargs+1)
	ps := make([]backend.Value, nargs)
	for j := range nargs {
		vs[j], ps[j] = ic.vec(j)
	}
	ov := fx.simdVecOf(ic.dest)
	vs[nargs] = ov
	ic.sameLanes(vs...)
	out := ic.resultSlot(true)
	xs := make([]val, nargs)
	wide := false
	for _, v := range vs {
		wide = wide || v.wide
	}
	body := func(i lane) {
		for j := range nargs {
			xs[j] = fx.loadLaneV(vs[j], ps[j], i)
		}
		fx.storeLaneV(ov, out.ptr, i, f(xs))
	}
	if wide {
		for k := range ov.n {
			body(lane{c: k})
		}
	} else {
		fx.forLanes(ov.n, body)
	}
	return fx.loadOperand(out), intrValue
}

// simdBinOps maps the elementwise arithmetic intrinsics to MIR operators
// (wrapping integer arithmetic, masked shifts).
var simdBinOps = map[string]mir.BinOp{
	"add": mir.BinAdd, "sub": mir.BinSub, "mul": mir.BinMul, "div": mir.BinDiv, "rem": mir.BinRem,
	"shl": mir.BinShl, "shr": mir.BinShr, "and": mir.BinBitAnd, "or": mir.BinBitOr, "xor": mir.BinBitXor,
	"eq": mir.BinEq, "ne": mir.BinNe, "lt": mir.BinLt, "le": mir.BinLe, "gt": mir.BinGt, "ge": mir.BinGe,
}

// simdLibm maps the transcendental and rounding intrinsics to their libm
// functions (f64, f32), as LLVM scalarizes them.
var simdLibm = map[string][2]string{
	"fsin": {"sin", "sinf"}, "fcos": {"cos", "cosf"}, "fexp": {"exp", "expf"}, "fexp2": {"exp2", "exp2f"},
	"flog": {"log", "logf"}, "flog10": {"log10", "log10f"}, "flog2": {"log2", "log2f"},
	"ceil": {"ceil", "ceilf"}, "floor": {"floor", "floorf"}, "trunc": {"trunc", "truncf"},
	"round": {"round", "roundf"}, "round_ties_even": {"rint", "rintf"},
}

// codegenSimdIntrinsic generates a simd_* intrinsic call (rustc
// generic_simd_intrinsic).
func (fx *fnCx) codegenSimdIntrinsic(ic *intrCall) (operandRef, intrOutcome) {
	fb := fx.fb
	name := strings.TrimPrefix(ic.name, "simd_")
	switch name {
	case "add", "sub", "mul", "div", "rem", "shl", "shr", "and", "or", "xor":
		op := simdBinOps[name]
		v, _ := ic.vec(0)
		return ic.simdMapV(2, func(xs []val) val {
			return fx.scalarBinop(op, xs[0], xs[1], v.el.Ty, v.el.Ty)
		})
	case "eq", "ne", "lt", "le", "gt", "ge":
		op := simdBinOps[name]
		v, _ := ic.vec(0)
		ov := fx.simdVecOf(ic.dest)
		return ic.simdMapV(2, func(xs []val) val {
			m := fx.allOnes(fx.scalarBinop(op, xs[0], xs[1], v.el.Ty, v.el.Ty).lo, ov.t)
			if ov.wide {
				return val{m, m}
			}
			return single(m)
		})
	case "neg":
		v, _ := ic.vec(0)
		return ic.simdMapV(1, func(xs []val) val {
			switch {
			case v.float():
				return single(fb.Fneg(xs[0].lo))
			case v.wide:
				return fx.wneg(xs[0])
			}
			return single(fb.Ineg(xs[0].lo))
		})
	case "saturating_add", "saturating_sub":
		v, _ := ic.vec(0)
		// The scalar intrinsic's lowering, selected by its name.
		sc := *ic
		sc.name = name
		return ic.simdMap(2, func(xs []backend.Value) backend.Value {
			return sc.saturating(single(xs[0]), single(xs[1]), uint(v.t.Bits()), v.signed()).lo
		})
	case "funnel_shl", "funnel_shr":
		v, _ := ic.vec(0)
		return ic.simdMap(3, func(xs []backend.Value) backend.Value {
			return ic.funnelShift(single(xs[0]), single(xs[1]), single(xs[2]), uint(v.t.Bits()), name == "funnel_shl").lo
		})
	case "carryless_mul":
		v, _ := ic.vec(0)
		return ic.simdMap(2, func(xs []backend.Value) backend.Value { return fx.clmul(xs[0], xs[1], v.t) })
	case "bswap", "bitreverse", "ctlz", "cttz", "ctpop":
		return ic.simdMap(1, func(xs []backend.Value) backend.Value {
			x := xs[0]
			switch name {
			case "bswap":
				if x.Type().Size() == 1 {
					return x
				}
				return fb.Bswap(x)
			case "bitreverse":
				return fb.Bitrev(x)
			case "ctlz":
				return fb.Clz(x)
			case "cttz":
				return fb.Ctz(x)
			}
			return fb.Popcnt(x)
		})
	case "fabs":
		return ic.simdMap(1, func(xs []backend.Value) backend.Value { return fb.Fabs(xs[0]) })
	case "fsqrt":
		return ic.simdMap(1, func(xs []backend.Value) backend.Value { return fb.Sqrt(xs[0]) })
	case "fsin", "fcos", "fexp", "fexp2", "flog", "flog10", "flog2", "ceil", "floor", "trunc", "round", "round_ties_even":
		names := simdLibm[name]
		return ic.simdMap(1, func(xs []backend.Value) backend.Value { return fx.libmCall(names[0], names[1], xs[0]) })
	case "fma":
		return ic.simdMap(3, func(xs []backend.Value) backend.Value { return fx.libmCall("fma", "fmaf", xs[0], xs[1], xs[2]) })
	case "relaxed_fma":
		return ic.simdMap(3, func(xs []backend.Value) backend.Value { return fb.Fadd(fb.Fmul(xs[0], xs[1]), xs[2]) })
	case "minimum_number_nsz", "maximum_number_nsz":
		return ic.simdMap(2, func(xs []backend.Value) backend.Value {
			return fx.floatMinMaxNum(xs[0], xs[1], name == "maximum_number_nsz")
		})
	case "select":
		return ic.simdMapV(3, func(xs []val) val { return fx.selectVal(fx.laneMSB(xs[0]), xs[1], xs[2]) })
	case "select_bitmask":
		return ic.selectBitmask()
	case "bitmask":
		return ic.bitmask()
	case "shuffle":
		return ic.shuffle()
	case "insert", "insert_dyn":
		return ic.insert()
	case "extract", "extract_dyn":
		v, p := ic.vec(0)
		return immOperand(fx.loadLaneV(v, p, ic.laneArg(1)), ic.dest), intrValue
	case "splat":
		ov := fx.simdVecOf(ic.dest)
		x := ic.imm(0)
		out := ic.resultSlot(true)
		fx.forLanesV(ov, func(i lane) { fx.storeLaneV(ov, out.ptr, i, x) })
		return fx.loadOperand(out), intrValue
	case "cast", "as":
		from, _ := ic.vec(0)
		to := fx.simdVecOf(ic.dest)
		return ic.simdMapV(1, func(xs []val) val { return fx.laneCast(xs[0], from, to) })
	case "cast_ptr", "expose_provenance", "with_exposed_provenance":
		to := fx.simdVecOf(ic.dest)
		return ic.simdMap(1, func(xs []backend.Value) backend.Value { return fx.coerceLane(xs[0], to.t) })
	case "arith_offset":
		v, _ := ic.vec(0)
		pointee, ok := v.el.Ty.BuiltinDeref(true)
		if !ok {
			base.Bugf("codegen: simd_arith_offset on %v", v.l.Ty)
		}
		size := int64(fx.layoutOf(pointee).Size)
		return ic.simdMap(2, func(xs []backend.Value) backend.Value {
			off := fb.Imul(fx.asInt(xs[1]), fx.i64c(size))
			return fb.IntToPtr(fb.Iadd(fx.asInt(xs[0]), off))
		})
	case "reduce_add_ordered", "reduce_mul_ordered", "reduce_add_unordered", "reduce_mul_unordered",
		"reduce_and", "reduce_or", "reduce_xor", "reduce_min", "reduce_max":
		return ic.reduce(strings.TrimPrefix(name, "reduce_"))
	case "reduce_all", "reduce_any":
		return ic.reduceBool(name == "reduce_all")
	case "gather":
		return ic.gather()
	case "scatter":
		ic.scatter()
		return ic.zst()
	case "masked_load":
		return ic.maskedLoad()
	case "masked_store":
		ic.maskedStore()
		return ic.zst()
	}
	base.Unsupportedf(fx.span, "codegen: SIMD intrinsic %s", ic.name)
	return operandRef{}, intrDiverged
}

// laneArg returns the lane index argument i: constant when the operand
// is a constant, else dynamic.
func (ic *intrCall) laneArg(i int) lane {
	if c := ic.args[i].Node.Constant(); c != nil {
		if b, ok := mirutil.TryEvalBits(ic.fx.tcx, ic.fx.monoConst(c.Const), codegenEnv); ok {
			return lane{c: int64(b.Lo)}
		}
	}
	return lane{dyn: ic.fx.fb.Uextend(backend.I64, ic.fx.asInt(ic.v(i)))}
}

// insert generates simd_insert(_dyn): the vector with one lane replaced.
func (ic *intrCall) insert() (operandRef, intrOutcome) {
	fx := ic.fx
	v, p := ic.vec(0)
	out := ic.resultSlot(false)
	fx.fb.Memcpy(out.ptr, p, int64(v.l.Size))
	fx.storeLaneV(v, out.ptr, ic.laneArg(1), ic.imm(2))
	return fx.loadOperand(out), intrValue
}

// laneCast converts one lane for simd_cast/simd_as: integers are
// truncated or extended by the source signedness, float to integer
// saturates like `as` (the out-of-range case of simd_cast is UB), and
// float to float rounds.
func (fx *fnCx) laneCast(xv val, from, to simdVec) val {
	fb := fx.fb
	x := xv.lo
	switch {
	case !from.float() && !to.float():
		return fx.intCast(xv, from.el.BackendRepr.A.Value, to.el.BackendRepr.A.Value, from.signed())
	case from.wide:
		return single(fx.wtoFloat(xv, from.signed(), to.t))
	case to.wide:
		return fx.wfromFloat(x, to.signed())
	case !from.float():
		if from.signed() {
			return single(fb.FcvtFromSint(to.t, fx.asInt(x)))
		}
		return single(fb.FcvtFromUint(to.t, fx.asInt(x)))
	case !to.float():
		if to.signed() {
			return single(fb.FcvtToSintSat(to.t, x))
		}
		return single(fb.FcvtToUintSat(to.t, x))
	case from.t == to.t:
		return xv
	case to.t == backend.F64:
		return single(fb.Fpromote(x))
	}
	return single(fb.Fdemote(x))
}

// clmul computes the carry-less product of two integers of type t.
func (fx *fnCx) clmul(a, b backend.Value, t backend.Type) backend.Value {
	fb := fx.fb
	zero, one := fb.Iconst(t, 0), fb.Iconst(t, 1)
	r := zero
	for j := range t.Bits() {
		sh := fb.Iconst(t, j)
		bit := fb.Band(fb.Ushr(b, sh), one)
		r = fb.Bxor(r, fb.Select(bit, fb.Ishl(a, sh), zero))
	}
	return r
}

// selectBitmask generates simd_select_bitmask(m, yes, no): lane i comes
// from yes when bit i of m (an unsigned integer or a byte array, lane 0
// at the least significant bit) is set.
func (ic *intrCall) selectBitmask() (operandRef, intrOutcome) {
	fx, fb := ic.fx, ic.fx.fb
	m := ic.op(0)
	a, pa := ic.vec(1)
	b, pb := ic.vec(2)
	ic.sameLanes(a, b)
	var bit func(i lane) backend.Value
	if r := m.layout.BackendRepr; r.Kind == layout.ReprScalar && r.A.Size() <= 8 {
		mv := fx.asInt(fx.immOf(m).lo)
		bit = func(i lane) backend.Value {
			x := fb.Ushr(mv, fx.fitInt(fx.laneIndex(i), mv.Type()))
			return fb.Band(x, fb.Iconst(mv.Type(), 1))
		}
	} else {
		mp := fx.spill(m).ptr
		bit = func(i lane) backend.Value {
			idx := fx.laneIndex(i)
			by := fb.Load(backend.I8, fb.IntToPtr(fb.Iadd(fb.PtrToInt(mp), fb.Ushr(idx, fx.i64c(3)))), 0)
			x := fb.Ushr(by, fb.Ireduce(backend.I8, fb.Band(idx, fx.i64c(7))))
			return fb.Band(x, fb.Iconst(backend.I8, 1))
		}
	}
	out := ic.resultSlot(true)
	fx.forLanesV(a, func(i lane) {
		c := bit(i)
		c = fb.Icmp(backend.IntNe, c, fb.Iconst(c.Type(), 0))
		fx.storeLaneV(a, out.ptr, i, fx.selectVal(c, fx.loadLaneV(a, pa, i), fx.loadLaneV(b, pb, i)))
	})
	return fx.loadOperand(out), intrValue
}

// bitmask generates simd_bitmask: the sign bit of lane i becomes bit i of
// the result (an unsigned integer of max(8, N) bits or a byte array).
func (ic *intrCall) bitmask() (operandRef, intrOutcome) {
	fx, fb := ic.fx, ic.fx.fb
	v, p := ic.vec(0)
	dl := ic.dest
	if r := dl.BackendRepr; r.Kind == layout.ReprScalar && r.A.Size() <= 8 && v.n <= 64 {
		dt, _ := scalarType(r.A, fx.span)
		acc := fb.DeclareVar(backend.I64)
		fb.Def(acc, fx.i64c(0))
		fx.forLanes(v.n, func(i lane) {
			bit := fb.Uextend(backend.I64, fx.laneMSB(fx.loadLaneV(v, p, i)))
			fb.Def(acc, fb.Bor(fb.Use(acc), fb.Ishl(bit, fx.laneIndex(i))))
		})
		return immOperand(single(fx.fitInt(fb.Use(acc), dt)), dl), intrValue
	}
	out := fx.newSlot(dl)
	fb.Memset(out.ptr, fb.Iconst(backend.I8, 0), int64(dl.Size))
	fx.forLanes(v.n, func(i lane) {
		idx := fx.laneIndex(i)
		addr := fb.IntToPtr(fb.Iadd(fb.PtrToInt(out.ptr), fb.Ushr(idx, fx.i64c(3))))
		bit := fb.Ishl(fx.laneMSB(fx.loadLaneV(v, p, i)), fb.Ireduce(backend.I8, fb.Band(idx, fx.i64c(7))))
		fb.Store(fb.Bor(fb.Load(backend.I8, addr, 0), bit), addr, 0)
	})
	return fx.loadOperand(out), intrValue
}

// shuffleIndices reads the constant u32 lane indices of argument i (a
// vector or array of n u32s).
func (ic *intrCall) shuffleIndices(i int, n int64) []int64 {
	fx := ic.fx
	c := ic.args[i].Node.Constant()
	if c == nil {
		base.Bugf("codegen: simd_shuffle index is not a constant")
	}
	cv, err := mirutil.ConstEval(fx.tcx, fx.monoConst(c.Const), codegenEnv, c.Span)
	if err != nil {
		base.Bugf("codegen: simd_shuffle index: %v", err)
	}
	var b []byte
	switch cv.Kind {
	case mir.ConstValIndirect:
		a := fx.tcx.GlobalAlloc(cv.AllocId)
		if a.Kind != mir.GlobalMemory || cv.Offset+uint64(4*n) > a.Memory.Size() {
			base.Bugf("codegen: simd_shuffle index allocation")
		}
		b = a.Memory.Bytes[cv.Offset : cv.Offset+uint64(4*n)]
	case mir.ConstValScalar:
		s, ok := cv.Scalar.TryToScalarInt()
		if !ok || int64(s.Size()) != 4*n {
			base.Bugf("codegen: simd_shuffle index scalar")
		}
		d := s.Data()
		for k := range 4 * n {
			w := d.Lo
			if k >= 8 {
				w = d.Hi
			}
			b = append(b, byte(w>>(8*(k%8))))
		}
	default:
		base.Bugf("codegen: simd_shuffle index of kind %d", cv.Kind)
	}
	out := make([]int64, n)
	for k := range out {
		out[k] = int64(uint32(b[4*k]) | uint32(b[4*k+1])<<8 | uint32(b[4*k+2])<<16 | uint32(b[4*k+3])<<24)
	}
	return out
}

// shuffle generates simd_shuffle(x, y, idx): lane i of the result is lane
// idx[i] of the concatenation of x and y.
func (ic *intrCall) shuffle() (operandRef, intrOutcome) {
	fx := ic.fx
	x, px := ic.vec(0)
	y, py := ic.vec(1)
	ic.sameLanes(x, y)
	ov := fx.simdVecOf(ic.dest)
	idx := ic.shuffleIndices(2, ov.n)
	out := ic.resultSlot(false)
	for i, k := range idx {
		src := px
		switch {
		case k >= 2*x.n:
			base.Bugf("codegen: simd_shuffle index %d out of range for 2 vectors of %d lanes", k, x.n)
		case k >= x.n:
			src, k = py, k-x.n
		}
		fx.storeLaneV(ov, out.ptr, lane{c: int64(i)}, fx.loadLaneV(x, src, lane{c: k}))
	}
	return fx.loadOperand(out), intrValue
}

// reduce generates the arithmetic and bitwise reductions; op is the
// intrinsic name without "simd_reduce_".
func (ic *intrCall) reduce(op string) (operandRef, intrOutcome) {
	fx, fb := ic.fx, ic.fx.fb
	v, p := ic.vec(0)
	lt := v.el.Ty
	var bin mir.BinOp
	switch op {
	case "add_ordered", "add_unordered":
		bin = mir.BinAdd
	case "mul_ordered", "mul_unordered":
		bin = mir.BinMul
	case "and":
		bin = mir.BinBitAnd
	case "or":
		bin = mir.BinBitOr
	case "xor":
		bin = mir.BinBitXor
	}
	combine := func(a, b backend.Value) backend.Value {
		switch op {
		case "min", "max":
			cc := intCC(mir.BinLt, v.signed())
			if op == "max" {
				cc = intCC(mir.BinGt, v.signed())
			}
			return fb.Select(fb.Icmp(cc, fx.asInt(a), fx.asInt(b)), a, b)
		}
		return fx.scalarBinop(bin, single(a), single(b), lt, lt).lo
	}
	if (op == "min" || op == "max") && v.float() {
		base.Unsupportedf(fx.span, "codegen: %s on float lanes", ic.name)
	}
	if v.wide {
		// 128-bit lanes: an unrolled fold on (lo, hi) immediates.
		var acc val
		start := int64(0)
		if strings.HasSuffix(op, "_ordered") {
			acc = ic.imm(1)
		} else {
			acc, start = fx.loadLaneV(v, p, lane{c: 0}), 1
		}
		for k := start; k < v.n; k++ {
			x := fx.loadLaneV(v, p, lane{c: k})
			switch op {
			case "min":
				acc = fx.selectVal(fx.cmpInt(intCC(mir.BinLt, v.signed()), acc, x), acc, x)
			case "max":
				acc = fx.selectVal(fx.cmpInt(intCC(mir.BinGt, v.signed()), acc, x), acc, x)
			default:
				acc = fx.scalarBinop(bin, acc, x, lt, lt)
			}
		}
		return immOperand(acc, ic.dest), intrValue
	}
	if v.float() && strings.HasSuffix(op, "_unordered") && v.n&(v.n-1) == 0 {
		// LLVM expands a reassociating float reduction to a halving tree.
		xs := make([]backend.Value, v.n)
		for i := range xs {
			xs[i] = fx.loadLane(v, p, lane{c: int64(i)})
		}
		for w := len(xs) / 2; w >= 1; w /= 2 {
			for i := range w {
				xs[i] = combine(xs[i], xs[i+w])
			}
		}
		return immOperand(single(xs[0]), ic.dest), intrValue
	}
	acc := fb.DeclareVar(v.t)
	start := int64(0)
	if strings.HasSuffix(op, "_ordered") {
		fb.Def(acc, fx.coerceLane(ic.v(1), v.t))
	} else {
		fb.Def(acc, fx.loadLane(v, p, lane{c: 0}))
		start = 1
	}
	if start < v.n {
		// Lanes start.. as a lane loop over n-start lanes.
		rest := p
		if start != 0 {
			rest = fx.ptrAdd(p, v.stride)
		}
		fx.forLanes(v.n-start, func(i lane) {
			fb.Def(acc, combine(fb.Use(acc), fx.loadLane(v, rest, i)))
		})
	}
	return immOperand(single(fb.Use(acc)), ic.dest), intrValue
}

// reduceBool generates simd_reduce_all/any over the lanes' sign bits.
func (ic *intrCall) reduceBool(all bool) (operandRef, intrOutcome) {
	fx, fb := ic.fx, ic.fx.fb
	v, p := ic.vec(0)
	acc := fb.DeclareVar(backend.I8)
	fb.Def(acc, fx.boolConst(all).lo)
	fx.forLanes(v.n, func(i lane) {
		b := fx.laneMSB(fx.loadLaneV(v, p, i))
		if all {
			fb.Def(acc, fb.Band(fb.Use(acc), b))
		} else {
			fb.Def(acc, fb.Bor(fb.Use(acc), b))
		}
	})
	return immOperand(single(fb.Use(acc)), ic.dest), intrValue
}

// maskedLane emits `if enabled { then }` (enabled is an I8 0/1) and
// returns then's value or els.
func (fx *fnCx) maskedLane(enabled backend.Value, t backend.Type, els backend.Value, then func() backend.Value) backend.Value {
	fb := fx.fb
	r := fb.DeclareVar(t)
	fb.Def(r, els)
	yes, join := fb.CreateBlock(), fb.CreateBlock()
	fb.Brif(enabled, yes, join)
	fb.SwitchToBlock(yes)
	fb.Def(r, fx.coerceLane(then(), t))
	fb.Jump(join)
	fb.SwitchToBlock(join)
	return fb.Use(r)
}

// gather generates simd_gather(val, ptrs, mask).
func (ic *intrCall) gather() (operandRef, intrOutcome) {
	fx := ic.fx
	v, pv := ic.vec(0)
	pp, ppv := ic.vec(1)
	m, pm := ic.vec(2)
	ic.sameLanes(v, pp, m)
	out := ic.resultSlot(true)
	fx.forLanes(v.n, func(i lane) {
		ptr := fx.loadLane(pp, ppv, i)
		x := fx.maskedLane(fx.laneMSB(fx.loadLaneV(m, pm, i)), v.t, fx.loadLane(v, pv, i), func() backend.Value {
			return fx.fb.Load(v.t, fx.toPtr(ptr), 0)
		})
		fx.storeLane(v, out.ptr, i, x)
	})
	return fx.loadOperand(out), intrValue
}

// scatter generates simd_scatter(val, ptrs, mask), storing in lane order.
func (ic *intrCall) scatter() {
	fx, fb := ic.fx, ic.fx.fb
	v, pv := ic.vec(0)
	pp, ppv := ic.vec(1)
	m, pm := ic.vec(2)
	ic.sameLanes(v, pp, m)
	fx.forLanes(v.n, func(i lane) {
		yes, join := fb.CreateBlock(), fb.CreateBlock()
		fb.Brif(fx.laneMSB(fx.loadLaneV(m, pm, i)), yes, join)
		fb.SwitchToBlock(yes)
		fb.Store(fx.loadLane(v, pv, i), fx.toPtr(fx.loadLane(pp, ppv, i)), 0)
		fb.Jump(join)
		fb.SwitchToBlock(join)
	})
}

// maskedLoad generates simd_masked_load(mask, ptr, val): enabled lanes
// are read from ptr + i, the others taken from val.
func (ic *intrCall) maskedLoad() (operandRef, intrOutcome) {
	fx := ic.fx
	m, pm := ic.vec(0)
	ptr := ic.ptrArg(1)
	v, pv := ic.vec(2)
	ic.sameLanes(m, v)
	out := ic.resultSlot(true)
	fx.forLanes(v.n, func(i lane) {
		x := fx.maskedLane(fx.laneMSB(fx.loadLaneV(m, pm, i)), v.t, fx.loadLane(v, pv, i), func() backend.Value {
			return fx.loadLane(v, ptr, i)
		})
		fx.storeLane(v, out.ptr, i, x)
	})
	return fx.loadOperand(out), intrValue
}

// maskedStore generates simd_masked_store(mask, ptr, val).
func (ic *intrCall) maskedStore() {
	fx, fb := ic.fx, ic.fx.fb
	m, pm := ic.vec(0)
	ptr := ic.ptrArg(1)
	v, pv := ic.vec(2)
	ic.sameLanes(m, v)
	fx.forLanes(v.n, func(i lane) {
		yes, join := fb.CreateBlock(), fb.CreateBlock()
		fb.Brif(fx.laneMSB(fx.loadLaneV(m, pm, i)), yes, join)
		fb.SwitchToBlock(yes)
		fx.storeLane(v, ptr, i, fx.loadLane(v, pv, i))
		fb.Jump(join)
		fb.SwitchToBlock(join)
	})
}
