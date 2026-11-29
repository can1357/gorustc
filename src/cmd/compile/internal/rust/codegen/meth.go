package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// This file ports rustc_codegen_ssa/src/meth.rs (vtable slot loads) and
// size_of_val.rs (size_and_align_of_dst).

// Vtable header slots (rustc COMMON_VTABLE_ENTRIES).
const (
	vtableDropInPlace = 0
	vtableSize        = 1
	vtableAlign       = 2
)

// vtableSlot loads pointer-sized slot idx of a vtable as a pointer.
func (fx *fnCx) vtableSlot(vtable backend.Value, idx int) backend.Value {
	return fx.fb.Load(backend.Ptr, fx.toPtr(vtable), int64(idx)*8)
}

// vtableUsize loads slot idx of a vtable as a usize.
func (fx *fnCx) vtableUsize(vtable backend.Value, idx int) backend.Value {
	return fx.fb.Load(backend.I64, fx.toPtr(vtable), int64(idx)*8)
}

// sizeAndAlignOfDst returns the dynamic size and alignment of a value of
// type t with metadata info (rustc size_and_align_of_dst), as usizes.
func (fx *fnCx) sizeAndAlignOfDst(t *ty.Ty, info backend.Value) (backend.Value, backend.Value) {
	l := fx.layoutOf(t)
	if l.IsSized() {
		return fx.usizeConst(int64(l.Size)), fx.usizeConst(int64(l.Align.Bytes()))
	}
	fb := fx.fb
	switch t.Kind() {
	case ty.Dynamic:
		return fx.vtableUsize(info, vtableSize), fx.vtableUsize(info, vtableAlign)
	case ty.Slice, ty.Str:
		unit := fx.lcx.FieldOf(l, 0)
		return fb.Imul(fx.asInt(info), fx.usizeConst(int64(unit.Size))), fx.usizeConst(int64(unit.Align.Bytes()))
	case ty.Foreign:
		base.Unsupportedf(fx.span, "codegen: size_of_val of extern type %v", t)
	}
	// A struct or tuple with an unsized tail.
	i := l.Fields.FieldCount() - 1
	offUnadj := int64(l.Fields.Offset(i))
	sizedAlign := fx.usizeConst(int64(l.Align.Bytes()))
	ft := fx.lcx.FieldOf(l, i).Ty
	usize, ualign := fx.sizeAndAlignOfDst(ft, info)
	if t.Kind() == ty.Adt {
		if pack := t.AdtDef().Repr.Pack; pack != 0 {
			pk := fx.usizeConst(int64(pack))
			ualign = fb.Select(fb.Icmp(backend.IntULt, ualign, pk), ualign, pk)
		}
	}
	fullAlign := fb.Select(fb.Icmp(backend.IntUGt, sizedAlign, ualign), sizedAlign, ualign)
	off := fx.usizeConst(offUnadj)
	off = fb.Iadd(off, fb.Band(fb.Ineg(off), fb.Isub(ualign, fx.usizeConst(1))))
	full := fb.Iadd(off, usize)
	am1 := fb.Isub(fullAlign, fx.usizeConst(1))
	size := fb.Band(fb.Iadd(full, am1), fb.Bnot(am1))
	return size, fullAlign
}
