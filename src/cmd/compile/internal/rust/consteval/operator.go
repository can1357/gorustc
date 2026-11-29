package consteval

import (
	"strconv"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Operator dispatch (rustc interpret/operator.rs); the numeric semantics
// live in numeric.go.

// binaryOp applies op to two read immediates of layouts l and r and
// returns the result (a pair for the *WithOverflow ops).
func (ecx *interp) binaryOp(op mir.BinOp, l, r opTy) immediate {
	lt := l.lay.Ty
	switch lt.Kind() {
	case ty.Char, ty.Bool, ty.Float, ty.Int, ty.Uint:
		return ecx.binaryScalarOp(op, ecx.readScalarOp(l), lt, ecx.readScalarOp(r), r.lay.Ty)
	case ty.RawPtr, ty.Ref, ty.FnPtr:
		if op == mir.BinOffset {
			return immFromScalar(ptrScalar(ecx.ptrOffset(l, r)))
		}
		return immFromScalar(mir.ScalarFromBool(ecx.ptrCompare(op, ecx.readImmediate(l), ecx.readImmediate(r))))
	}
	base.Bugf("consteval: binary op %s on %v", op.Name(), lt)
	return immediate{}
}

// binaryScalarOp applies op to integer, bool, char or float scalars of
// types lt and rt.
func (ecx *interp) binaryScalarOp(op mir.BinOp, l mir.Scalar, lt *ty.Ty, r mir.Scalar, rt *ty.Ty) immediate {
	a, b := ecx.scalarInt(l), ecx.scalarInt(r)
	switch lt.Kind() {
	case ty.Char:
		return immFromScalar(scalarFromInt(binaryCharOp(op, uint32(a.Data().Lo), uint32(b.Data().Lo))))
	case ty.Bool:
		return immFromScalar(mir.ScalarFromBool(binaryBoolOp(op, ecx.toBool(l), ecx.toBool(r))))
	case ty.Float:
		return immFromScalar(scalarFromInt(binaryFloatOp(op, lt.FloatTy(), a, b)))
	}
	res, overflow, ub := binaryIntOp(op, a, lt.Kind() == ty.Int, b, rt.Kind() == ty.Int)
	if ub != "" {
		ecx.throwf("%s", ub)
	}
	if op.IsOverflowing() {
		return immFromPair(scalarFromInt(res), mir.ScalarFromBool(overflow))
	}
	return immFromScalar(scalarFromInt(res))
}

// ptrOffset implements BinOp::Offset: ptr + count * size_of::<pointee>().
func (ecx *interp) ptrOffset(l, r opTy) mir.Pointer {
	p := ecx.readPointer(l)
	pointee, _ := l.lay.Ty.BuiltinDeref(true)
	size := uint64(ecx.layoutOf(pointee).Size)
	n := ecx.readIntOp(r)
	var count int64
	if r.lay.Ty.Kind() == ty.Int {
		count = int64(n.Signed().Lo)
	} else {
		if n.Data().Lo > 1<<63-1 {
			ecx.throwf("overflowing pointer arithmetic: the total offset in bytes does not fit in an `isize`")
		}
		count = int64(n.Data().Lo)
	}
	bytes := count * int64(size)
	if size != 0 && bytes/int64(size) != count {
		ecx.throwf("overflowing pointer arithmetic: the total offset in bytes does not fit in an `isize`")
	}
	return ecx.ptrOffsetInbounds(p, bytes)
}

// ptrOffsetInbounds offsets p by delta bytes, checking that the result
// stays within p's allocation (rustc ptr_offset_inbounds).
func (ecx *interp) ptrOffsetInbounds(p mir.Pointer, delta int64) mir.Pointer {
	if delta == 0 {
		return p
	}
	q := wrappingOffset(p, uint64(delta))
	if p.Prov == 0 {
		ecx.throwf("in-bounds pointer arithmetic failed: pointer has no provenance")
	}
	size, _ := ecx.allocInfo(p.Prov.AllocId())
	if q.Offset > size || (delta < 0 && q.Offset > p.Offset) || (delta > 0 && q.Offset < p.Offset) {
		ecx.throwf("in-bounds pointer arithmetic failed: attempting to offset pointer by %d bytes, but got %v+0x%x which is only %d bytes from the end of the allocation",
			delta, p.Prov.AllocId(), p.Offset, int64(size)-int64(p.Offset))
	}
	return q
}

// ptrCompare compares pointers. The CTFE machine only supports comparing
// integer addresses; comparing pointers into allocations is rejected as
// rustc does (only ptr_guaranteed_cmp may compare them).
func (ecx *interp) ptrCompare(op mir.BinOp, a, b immediate) bool {
	if a.a.IsPtr || b.a.IsPtr || a.kind != b.kind || (a.kind == immPair && (a.b.IsPtr || b.b.IsPtr)) {
		ecx.throwf("pointer arithmetic or comparison is not supported at compile-time")
	}
	x, y := a.a.Int.Data(), b.a.Int.Data()
	c := x.Cmp(y)
	if c == 0 && a.kind == immPair {
		c = a.b.Int.Data().Cmp(b.b.Int.Data())
	}
	switch op {
	case mir.BinEq:
		return c == 0
	case mir.BinNe:
		return c != 0
	case mir.BinLt:
		return c < 0
	case mir.BinLe:
		return c <= 0
	case mir.BinGt:
		return c > 0
	case mir.BinGe:
		return c >= 0
	}
	ecx.throwf("pointer arithmetic or comparison is not supported at compile-time")
	return false
}

// unaryOp applies op to an operand.
func (ecx *interp) unaryOp(op mir.UnOp, v opTy) immediate {
	t := v.lay.Ty
	switch t.Kind() {
	case ty.Bool:
		return immFromScalar(mir.ScalarFromBool(!ecx.readBool(v)))
	case ty.Float:
		return immFromScalar(scalarFromInt(negFloat(t.FloatTy(), ecx.readIntOp(v))))
	case ty.Int, ty.Uint:
		return immFromScalar(scalarFromInt(unaryIntOp(op, ecx.readIntOp(v), t.Kind() == ty.Int)))
	case ty.RawPtr, ty.Ref:
		if op != mir.UnPtrMetadata {
			base.Bugf("consteval: %s on pointer", op.Name())
		}
		imm := ecx.readImmediate(v)
		if imm.kind == immPair {
			return immFromScalar(imm.b)
		}
		return immediate{}
	}
	base.Bugf("consteval: unary op %s on %v", op.Name(), t)
	return immediate{}
}

// constIntString formats an integer as rustc's `{:#?}` of ConstInt does
// (`i32::MAX`, `1_u8`) for assertion messages.
func constIntString(s ty.ScalarInt, t *ty.Ty) string {
	var name string
	signed := false
	switch t.Kind() {
	case ty.Int:
		name, signed = t.IntTy().Name(), true
	case ty.Uint:
		name = t.UintTy().Name()
	default:
		return s.Data().String()
	}
	bits := uint(s.Size()) * 8
	v := s.Data()
	if signed {
		min := base.Uint128{Lo: 1}.Shl(bits - 1)
		switch v {
		case min:
			return name + "::MIN"
		case min.Sub(base.Uint128{Lo: 1}):
			return name + "::MAX"
		}
		return s.Signed().BigSigned().String() + "_" + name
	}
	if v == (base.Uint128{}).Not().Shr(128-bits) {
		return name + "::MAX"
	}
	if v.FitsU64() {
		return strconv.FormatUint(v.Lo, 10) + "_" + name
	}
	return v.String() + "_" + name
}
