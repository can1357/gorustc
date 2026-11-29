package consteval

import (
	"fmt"
	"math"
	"math/big"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// SIMD intrinsics (rustc interpret/intrinsics/simd.rs). repr(simd) values
// always live in memory; their lanes are the elements of the single array
// field (rustc project_to_simd).

// simdVec is a SIMD vector place viewed as its lanes.
type simdVec struct {
	mp   mplace
	elem layout.TyAndLayout
	n    uint64
}

// lane returns the place of lane i.
func (v simdVec) lane(i uint64) mplace {
	return mplace{ptr: wrappingOffset(v.mp.ptr, uint64(v.elem.Size)*i)}
}

// opToMplace returns the memory of an operand, spilling an immediate.
func (ecx *interp) opToMplace(op opTy) mplace {
	if !op.isImm {
		return op.mp
	}
	mp := mplace{ptr: ecx.allocate(uint64(op.lay.Size), op.lay.Align.Bytes(), memStack)}
	ecx.writeImmToMem(op.imm, mp, op.lay)
	return mp
}

// projectToSimd views a repr(simd) value of layout l at mp as lanes.
func (ecx *interp) projectToSimd(mp mplace, l layout.TyAndLayout) simdVec {
	if l.Ty.Kind() != ty.Adt || !l.Ty.AdtDef().Repr.Simd() {
		base.Bugf("consteval: SIMD intrinsic on non-SIMD type %v", l.Ty)
	}
	arr := ecx.fieldLayout(l, 0)
	return simdVec{mp: mp, elem: ecx.elemLayout(arr), n: arr.Fields.Count}
}

func (ecx *interp) simdOp(op opTy) simdVec { return ecx.projectToSimd(ecx.opToMplace(op), op.lay) }

func (ecx *interp) simdDest(dest placeTy) simdVec {
	return ecx.projectToSimd(ecx.forceAllocation(dest), dest.lay)
}

func (ecx *interp) readLane(v simdVec, i uint64) immediate {
	return ecx.readImmFromMem(v.lane(i), v.elem)
}

func (ecx *interp) readLaneScalar(v simdVec, i uint64) mir.Scalar { return ecx.readLane(v, i).a }

func (ecx *interp) writeLane(v simdVec, i uint64, imm immediate) {
	ecx.writeImmToMem(imm, v.lane(i), v.elem)
}

func (ecx *interp) writeLaneScalar(v simdVec, i uint64, s mir.Scalar) {
	ecx.writeLane(v, i, immFromScalar(s))
}

// laneToBool reads a mask lane: 0 is false, -1 is true (rustc
// simd_element_to_bool).
func (ecx *interp) laneToBool(v simdVec, i uint64) bool {
	s := ecx.scalarInt(ecx.readLaneScalar(v, i))
	switch {
	case s.Data().IsZero():
		return false
	case s.Signed() == (base.Uint128{}).Not():
		return true
	}
	ecx.throwf("each element of a SIMD mask must be all-0-bits or all-1-bits")
	return false
}

// boolLane returns the all-0 / all-1 mask element of size bytes (rustc
// bool_to_simd_element).
func boolLane(b bool, size uint64) mir.Scalar {
	if b {
		return scalarFromUint((base.Uint128{}).Not(), size)
	}
	return scalarFromUint(base.Uint128{}, size)
}

func (ecx *interp) checkLen(name string, a, b uint64) {
	if a != b {
		base.Bugf("consteval: `%s` with vectors of length %d and %d", name, a, b)
	}
}

// floatLaneTy returns the float type of a lane layout.
func floatLaneTy(l layout.TyAndLayout) (ty.FloatTy, bool) {
	if l.Ty.Kind() == ty.Float {
		return l.Ty.FloatTy(), true
	}
	return 0, false
}

// evalSimdIntrinsic runs a simd_* intrinsic; it reports false for names
// it does not know.
func (ecx *interp) evalSimdIntrinsic(name string, targs ty.GenericArgs, args []opTy, dest placeTy) bool {
	switch name {
	case "simd_insert", "simd_insert_dyn":
		in := ecx.simdOp(args[0])
		idx := ecx.readIntOp(args[1]).Data().Lo
		elem := ecx.readImmediate(args[2])
		out := ecx.simdDest(dest)
		ecx.checkLen(name, in.n, out.n)
		if idx >= in.n {
			ecx.throwf("`%s` index %d is out-of-bounds of vector with length %d", name, idx, in.n)
		}
		lanes := ecx.readLanes(in)
		lanes[idx] = elem
		ecx.writeLanes(out, lanes)
	case "simd_extract", "simd_extract_dyn":
		in := ecx.simdOp(args[0])
		idx := ecx.readIntOp(args[1]).Data().Lo
		if idx >= in.n {
			ecx.throwf("`%s` index %d is out-of-bounds of vector with length %d", name, idx, in.n)
		}
		ecx.copyOp(memOp(in.lane(idx), in.elem), dest)
	case "simd_splat":
		e := ecx.readImmediate(args[0])
		out := ecx.simdDest(dest)
		for i := range out.n {
			ecx.writeLane(out, i, e)
		}
	case "simd_neg", "simd_fabs", "simd_ceil", "simd_floor", "simd_round", "simd_round_ties_even", "simd_trunc",
		"simd_ctlz", "simd_ctpop", "simd_cttz", "simd_bswap", "simd_bitreverse":
		in := ecx.simdOp(args[0])
		lanes := ecx.readLanes(in)
		out := ecx.simdDest(dest)
		ecx.checkLen(name, in.n, out.n)
		base := name[len("simd_"):]
		for i := range out.n {
			s := ecx.scalarInt(lanes[i].a)
			var r ty.ScalarInt
			if ft, isFloat := floatLaneTy(in.elem); isFloat {
				switch base {
				case "neg":
					r = negFloat(ft, s)
				default:
					r, _ = floatIntrinsic(base, ft, s)
				}
			} else {
				signed := in.elem.Ty.Kind() == ty.Int
				switch base {
				case "neg":
					r = unaryIntOp(mir.UnNeg, s, signed)
				case "ctlz", "ctpop", "cttz":
					r = castIntToInt(numericIntrinsic(base, s, signed), false, s.Size())
				default:
					r = numericIntrinsic(base, s, signed)
				}
			}
			ecx.writeLaneScalar(out, i, scalarFromInt(r))
		}
	case "simd_add", "simd_sub", "simd_mul", "simd_div", "simd_rem", "simd_shl", "simd_shr", "simd_and", "simd_or", "simd_xor",
		"simd_eq", "simd_ne", "simd_lt", "simd_le", "simd_gt", "simd_ge",
		"simd_maximum_number_nsz", "simd_minimum_number_nsz", "simd_saturating_add", "simd_saturating_sub", "simd_arith_offset":
		ecx.simdBinary(name, args, dest)
	case "simd_reduce_and", "simd_reduce_or", "simd_reduce_xor", "simd_reduce_any", "simd_reduce_all", "simd_reduce_max", "simd_reduce_min":
		ecx.simdReduce(name, args, dest)
	case "simd_reduce_add_ordered", "simd_reduce_mul_ordered":
		in := ecx.simdOp(args[0])
		op := mir.BinAdd
		if name == "simd_reduce_mul_ordered" {
			op = mir.BinMul
		}
		res := ecx.readImmediate(args[1])
		for i := range in.n {
			res = ecx.binaryOp(op, immOp(res, in.elem), immOp(ecx.readLane(in, i), in.elem))
		}
		ecx.writeImm(res, dest)
	case "simd_select":
		mask, yes, no := ecx.simdOp(args[0]), ecx.simdOp(args[1]), ecx.simdOp(args[2])
		out := ecx.simdDest(dest)
		ecx.checkLen(name, mask.n, out.n)
		lanes := make([]immediate, out.n)
		for i := range out.n {
			if ecx.laneToBool(mask, i) {
				lanes[i] = ecx.readLane(yes, i)
			} else {
				lanes[i] = ecx.readLane(no, i)
			}
		}
		ecx.writeLanes(out, lanes)
	case "simd_select_bitmask":
		yes, no := ecx.simdOp(args[1]), ecx.simdOp(args[2])
		out := ecx.simdDest(dest)
		if (out.n+7)/8*8 > 64 {
			ecx.throwf("simd_select_bitmask: vectors larger than 64 elements are currently not supported")
		}
		mask := ecx.readBitmask(args[0])
		lanes := make([]immediate, out.n)
		for i := range out.n {
			if mask&(1<<i) != 0 {
				lanes[i] = ecx.readLane(yes, i)
			} else {
				lanes[i] = ecx.readLane(no, i)
			}
		}
		ecx.writeLanes(out, lanes)
	case "simd_bitmask":
		in := ecx.simdOp(args[0])
		if (in.n+7)/8*8 > 64 {
			ecx.throwf("simd_bitmask: vectors larger than 64 elements are currently not supported")
		}
		var res uint64
		for i := range in.n {
			if ecx.laneToBool(in, i) {
				res |= 1 << i
			}
		}
		switch dest.lay.Ty.Kind() {
		case ty.Uint:
			ecx.writeScalarTo(scalarFromUint(base.U128From64(res), uint64(dest.lay.Size)), dest)
		case ty.Array:
			b := make([]byte, dest.lay.Size)
			for i := range b {
				b[i] = byte(res >> (8 * i))
			}
			ecx.writeBytes(ecx.forceAllocation(dest).ptr, b)
		default:
			base.Bugf("consteval: simd_bitmask: invalid return type %v", dest.lay.Ty)
		}
	case "simd_cast", "simd_as", "simd_cast_ptr", "simd_with_exposed_provenance":
		ecx.simdCast(name, args, dest)
	case "simd_shuffle", "simd_shuffle_const_generic":
		l, r := ecx.simdOp(args[0]), ecx.simdOp(args[1])
		out := ecx.simdDest(dest)
		var idxs []uint64
		if name == "simd_shuffle" {
			iv := ecx.simdOp(args[2])
			for i := range iv.n {
				idxs = append(idxs, ecx.scalarInt(ecx.readLaneScalar(iv, i)).Data().Lo)
			}
		} else {
			c := targs.ConstAt(2)
			if c.Kind() != ty.ConstValue {
				ecx.throwTooGeneric()
			}
			for _, x := range c.ValTree().Branch() {
				idxs = append(idxs, x.ValTree().Leaf().Data().Lo)
			}
		}
		ecx.checkLen(name, uint64(len(idxs)), out.n)
		lanes := make([]immediate, out.n)
		for i, src := range idxs {
			switch {
			case src < l.n:
				lanes[i] = ecx.readLane(l, src)
			case src < l.n+r.n:
				lanes[i] = ecx.readLane(r, src-l.n)
			default:
				ecx.throwf("`%s` index %d is out-of-bounds for 2 vectors with length %d", name, src, out.n)
			}
		}
		ecx.writeLanes(out, lanes)
	case "simd_gather":
		pass, ptrs, mask := ecx.simdOp(args[0]), ecx.simdOp(args[1]), ecx.simdOp(args[2])
		out := ecx.simdDest(dest)
		lanes := make([]immediate, out.n)
		for i := range out.n {
			if ecx.laneToBool(mask, i) {
				mp, l := ecx.immPtrToMplace(ecx.readLane(ptrs, i), out.elem.Ty)
				lanes[i] = ecx.readImmFromMem(mp, l)
			} else {
				lanes[i] = ecx.readLane(pass, i)
			}
		}
		ecx.writeLanes(out, lanes)
	case "simd_scatter":
		vals, ptrs, mask := ecx.simdOp(args[0]), ecx.simdOp(args[1]), ecx.simdOp(args[2])
		for i := range vals.n {
			if ecx.laneToBool(mask, i) {
				mp, l := ecx.immPtrToMplace(ecx.readLane(ptrs, i), vals.elem.Ty)
				ecx.writeImmToMem(ecx.readLane(vals, i), mp, l)
			}
		}
	case "simd_masked_load":
		mask := ecx.simdOp(args[0])
		p := ecx.readPointer(args[1])
		def := ecx.simdOp(args[2])
		out := ecx.simdDest(dest)
		lanes := make([]immediate, out.n)
		for i := range out.n {
			if ecx.laneToBool(mask, i) {
				lanes[i] = ecx.readImmFromMem(mplace{ptr: wrappingOffset(p, uint64(out.elem.Size)*i)}, out.elem)
			} else {
				lanes[i] = ecx.readLane(def, i)
			}
		}
		ecx.writeLanes(out, lanes)
	case "simd_masked_store":
		mask := ecx.simdOp(args[0])
		p := ecx.readPointer(args[1])
		vals := ecx.simdOp(args[2])
		for i := range vals.n {
			if ecx.laneToBool(mask, i) {
				ecx.writeImmToMem(ecx.readLane(vals, i), mplace{ptr: wrappingOffset(p, uint64(vals.elem.Size)*i)}, vals.elem)
			}
		}
	case "simd_fma", "simd_relaxed_fma":
		a, b, c := ecx.simdOp(args[0]), ecx.simdOp(args[1]), ecx.simdOp(args[2])
		out := ecx.simdDest(dest)
		ft, _ := floatLaneTy(out.elem)
		lanes := make([]immediate, out.n)
		for i := range out.n {
			r, _ := floatIntrinsic("fma", ft, ecx.scalarInt(ecx.readLaneScalar(a, i)), ecx.scalarInt(ecx.readLaneScalar(b, i)), ecx.scalarInt(ecx.readLaneScalar(c, i)))
			lanes[i] = immFromScalar(scalarFromInt(r))
		}
		ecx.writeLanes(out, lanes)
	case "simd_funnel_shl", "simd_funnel_shr":
		l, r, sh := ecx.simdOp(args[0]), ecx.simdOp(args[1]), ecx.simdOp(args[2])
		out := ecx.simdDest(dest)
		bits := uint64(out.elem.Size) * 8
		lanes := make([]immediate, out.n)
		for i := range out.n {
			s := ecx.scalarInt(ecx.readLaneScalar(sh, i)).Data()
			if s.Hi != 0 || s.Lo >= bits {
				ecx.throwf("overflowing shift by %v in `%s` in lane %d", s, name, i)
			}
			res, ub := funnelShift(name == "simd_funnel_shl", ecx.scalarInt(ecx.readLaneScalar(l, i)), ecx.scalarInt(ecx.readLaneScalar(r, i)), uint32(s.Lo))
			if ub != "" {
				ecx.throwf("%s", ub)
			}
			lanes[i] = immFromScalar(scalarFromInt(res))
		}
		ecx.writeLanes(out, lanes)
	default:
		return false
	}
	return true
}

// readLanes reads every lane of v (inputs are read before the output is
// written, as the output may alias an input).
func (ecx *interp) readLanes(v simdVec) []immediate {
	out := make([]immediate, v.n)
	for i := range v.n {
		out[i] = ecx.readLane(v, i)
	}
	return out
}

func (ecx *interp) writeLanes(v simdVec, lanes []immediate) {
	for i, l := range lanes {
		ecx.writeLane(v, uint64(i), l)
	}
}

// readBitmask reads the mask of simd_select_bitmask: an unsigned integer
// or a little-endian byte array.
func (ecx *interp) readBitmask(op opTy) uint64 {
	switch op.lay.Ty.Kind() {
	case ty.Uint:
		return ecx.readIntOp(op).Data().Lo
	case ty.Array:
		b := ecx.readBytes(ecx.opToMplace(op).ptr, uint64(op.lay.Size))
		var m uint64
		for i, x := range b {
			m |= uint64(x) << (8 * i)
		}
		return m
	}
	base.Bugf("consteval: simd_select_bitmask: invalid mask type %v", op.lay.Ty)
	return 0
}

func (ecx *interp) simdBinary(name string, args []opTy, dest placeTy) {
	l, r := ecx.simdOp(args[0]), ecx.simdOp(args[1])
	out := ecx.simdDest(dest)
	ecx.checkLen(name, l.n, out.n)
	ecx.checkLen(name, r.n, out.n)
	op := map[string]mir.BinOp{"simd_add": mir.BinAdd, "simd_sub": mir.BinSub, "simd_mul": mir.BinMul, "simd_div": mir.BinDiv,
		"simd_rem": mir.BinRem, "simd_shl": mir.BinShlUnchecked, "simd_shr": mir.BinShrUnchecked, "simd_and": mir.BinBitAnd,
		"simd_or": mir.BinBitOr, "simd_xor": mir.BinBitXor, "simd_eq": mir.BinEq, "simd_ne": mir.BinNe, "simd_lt": mir.BinLt,
		"simd_le": mir.BinLe, "simd_gt": mir.BinGt, "simd_ge": mir.BinGe}[name]
	lanes := make([]immediate, out.n)
	for i := range out.n {
		a, b := ecx.readLane(l, i), ecx.readLane(r, i)
		switch name {
		case "simd_saturating_add", "simd_saturating_sub":
			sop := mir.BinAdd
			if name == "simd_saturating_sub" {
				sop = mir.BinSub
			}
			lanes[i] = immFromScalar(scalarFromInt(saturatingArith(sop, ecx.scalarInt(a.a), ecx.scalarInt(b.a), l.elem.Ty.Kind() == ty.Int)))
		case "simd_maximum_number_nsz", "simd_minimum_number_nsz":
			ft, _ := floatLaneTy(l.elem)
			res, _ := floatIntrinsic(name[len("simd_"):], ft, ecx.scalarInt(a.a), ecx.scalarInt(b.a))
			lanes[i] = immFromScalar(scalarFromInt(res))
		case "simd_arith_offset":
			pointee, _ := l.elem.Ty.BuiltinDeref(true)
			size := int64(ecx.layoutOf(pointee).Size)
			n := int64(ecx.scalarInt(b.a).Signed().Lo)
			lanes[i] = immFromScalar(ptrScalar(wrappingOffset(a.a.ToPointer(), uint64(n*size))))
		case "simd_shl", "simd_shr":
			res, _, ub := binaryIntOp(op, ecx.scalarInt(a.a), l.elem.Ty.Kind() == ty.Int, ecx.scalarInt(b.a), r.elem.Ty.Kind() == ty.Int)
			if ub != "" {
				amount := ecx.scalarInt(b.a).Data().String()
				if r.elem.Ty.Kind() == ty.Int {
					amount = ecx.scalarInt(b.a).Signed().BigSigned().String()
				}
				ecx.throwf("overflowing shift by %s in `%s` in lane %d", amount, name, i)
			}
			lanes[i] = immFromScalar(scalarFromInt(res))
		default:
			res := ecx.binaryOp(op, immOp(a, l.elem), immOp(b, r.elem))
			if op.IsComparison() {
				lanes[i] = immFromScalar(boolLane(ecx.toBool(res.a), uint64(out.elem.Size)))
			} else {
				lanes[i] = res
			}
		}
	}
	ecx.writeLanes(out, lanes)
}

func (ecx *interp) simdReduce(name string, args []opTy, dest placeTy) {
	in := ecx.simdOp(args[0])
	boolOp := name == "simd_reduce_any" || name == "simd_reduce_all"
	boolL := ecx.boolLayout()
	resLay := in.elem
	res := ecx.readLane(in, 0)
	if boolOp {
		res, resLay = immFromScalar(mir.ScalarFromBool(ecx.laneToBool(in, 0))), boolL
	}
	for i := uint64(1); i < in.n; i++ {
		x := ecx.readLane(in, i)
		switch name {
		case "simd_reduce_and", "simd_reduce_or", "simd_reduce_xor":
			op := map[string]mir.BinOp{"simd_reduce_and": mir.BinBitAnd, "simd_reduce_or": mir.BinBitOr, "simd_reduce_xor": mir.BinBitXor}[name]
			res = ecx.binaryOp(op, immOp(res, resLay), immOp(x, in.elem))
		case "simd_reduce_any", "simd_reduce_all":
			op := mir.BinBitOr
			if name == "simd_reduce_all" {
				op = mir.BinBitAnd
			}
			res = ecx.binaryOp(op, immOp(res, boolL), immOp(immFromScalar(mir.ScalarFromBool(ecx.laneToBool(in, i))), boolL))
		default:
			if ft, isFloat := floatLaneTy(in.elem); isFloat {
				fn := "maximum_number_nsz"
				if name == "simd_reduce_min" {
					fn = "minimum_number_nsz"
				}
				r, _ := floatIntrinsic(fn, ft, ecx.scalarInt(res.a), ecx.scalarInt(x.a))
				res = immFromScalar(scalarFromInt(r))
				continue
			}
			cmp := mir.BinGe
			if name == "simd_reduce_min" {
				cmp = mir.BinLe
			}
			if !ecx.toBool(ecx.binaryOp(cmp, immOp(res, in.elem), immOp(x, in.elem)).a) {
				res = x
			}
		}
	}
	ecx.writeImm(res, dest)
}

func (ecx *interp) simdCast(name string, args []opTy, dest placeTy) {
	in := ecx.simdOp(args[0])
	out := ecx.simdDest(dest)
	ecx.checkLen(name, in.n, out.n)
	from, to := in.elem.Ty, out.elem.Ty
	lanes := make([]immediate, out.n)
	for i := range out.n {
		s := ecx.readLaneScalar(in, i)
		var r mir.Scalar
		switch {
		case (from.IsIntegral()) && (to.IsIntegral() || to.IsFloatingPoint()) && (name == "simd_cast" || name == "simd_as"):
			r = ecx.castFromIntLike(s, in.elem, to)
		case from.IsFloatingPoint() && to.IsFloatingPoint() && (name == "simd_cast" || name == "simd_as"):
			r = ecx.castFromFloat(ecx.scalarInt(s), from.FloatTy(), to)
		case from.IsFloatingPoint() && to.IsIntegral() && name == "simd_as":
			r = ecx.castFromFloat(ecx.scalarInt(s), from.FloatTy(), to)
		case from.IsFloatingPoint() && to.IsIntegral() && name == "simd_cast":
			r = ecx.floatToIntChecked(ecx.scalarInt(s), from.FloatTy(), to)
		case from.Kind() == ty.RawPtr && to.Kind() == ty.RawPtr && name == "simd_cast_ptr":
			r = s
		case from.IsIntegral() && to.Kind() == ty.RawPtr && name == "simd_with_exposed_provenance":
			r = ecx.castFromIntLike(s, in.elem, ty.Types.Usize)
		default:
			ecx.throwf("Unsupported SIMD cast from element type %s to %s", ecx.tcx.TyString(from), ecx.tcx.TyString(to))
		}
		lanes[i] = immFromScalar(r)
	}
	ecx.writeLanes(out, lanes)
}

// floatToIntChecked converts a float to an integer rounding toward zero,
// with UB if the value is not representable (rustc float_to_int_checked
// as used by simd_cast).
func (ecx *interp) floatToIntChecked(v ty.ScalarInt, from ty.FloatTy, to *ty.Ty) mir.Scalar {
	x, want := floatTrunc(from, v)
	r := ecx.castFromFloat(v, from, to)
	got := r.Int.Data().Big()
	if to.Kind() == ty.Int {
		got = r.Int.Signed().BigSigned()
	}
	if x.kind == sfNaN || x.kind == sfInf || got.Cmp(want) != 0 {
		ecx.throwf("`simd_cast` intrinsic called on %s which cannot be represented in target type `%s`",
			floatString(from, v), ecx.tcx.TyString(to))
	}
	return r
}

// floatString formats a float value for messages.
func floatString(fty ty.FloatTy, v ty.ScalarInt) string {
	switch fty {
	case ty.F32:
		return fmt.Sprint(math.Float32frombits(uint32(v.Data().Lo)))
	case ty.F64:
		return fmt.Sprint(math.Float64frombits(v.Data().Lo))
	}
	x := decodeFloat(fty, v)
	switch x.kind {
	case sfNaN:
		return "NaN"
	case sfInf:
		if x.neg {
			return "-inf"
		}
		return "inf"
	case sfZero:
		if x.neg {
			return "-0"
		}
		return "0"
	}
	f := new(big.Float).SetPrec(uint(fmtOf(fty).prec)).SetInt(x.m)
	f.SetMantExp(f, x.e)
	if x.neg {
		f.Neg(f)
	}
	return f.Text('g', -1)
}
