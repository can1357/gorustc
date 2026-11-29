package consteval

import (
	"math/bits"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Places and projections (rustc interpret/place.rs and projection.rs).

// evalPlace evaluates p in the current frame (rustc eval_place). An
// unprojected local stays a local place; projections other than Deref
// force the local into memory.
func (ecx *interp) evalPlace(p mir.Place) placeTy {
	fi := len(ecx.stack) - 1
	if !ecx.local(fi, p.Local).live {
		ecx.throwf("accessing a dead local variable")
	}
	pl := placeTy{lay: ecx.localLayout(fi, p.Local), isLocal: true, frame: fi, local: p.Local}
	for _, e := range p.Projection.Slice() {
		if e.Kind == mir.ProjDeref {
			mp, lay := ecx.deref(ecx.placeToOp(pl))
			pl = memPlace(mp, lay)
			continue
		}
		mp := ecx.forceAllocation(pl)
		mp, lay := ecx.projectMem(mp, pl.lay, e)
		pl = memPlace(mp, lay)
	}
	return pl
}

// deref turns a pointer operand into the place it points to (rustc
// deref_pointer / imm_ptr_to_mplace).
func (ecx *interp) deref(op opTy) (mplace, layout.TyAndLayout) {
	pointee, ok := op.lay.Ty.BuiltinDeref(true)
	if !ok {
		base.Bugf("consteval: deref of non-pointer type %v", op.lay.Ty)
	}
	return ecx.immPtrToMplace(ecx.readImmediate(op), pointee)
}

// immPtrToMplace returns the place a (possibly wide) pointer value to
// pointee refers to.
func (ecx *interp) immPtrToMplace(imm immediate, pointee *ty.Ty) (mplace, layout.TyAndLayout) {
	lay := ecx.layoutOf(pointee)
	if imm.kind == immUninit {
		ecx.throwf("using uninitialized data, but this operation requires initialized memory")
	}
	mp := mplace{ptr: imm.a.ToPointer()}
	if lay.IsUnsized() {
		if imm.kind != immPair {
			base.Bugf("consteval: thin pointer to unsized %v", pointee)
		}
		mp.meta, mp.hasMeta = imm.b, true
	}
	return mp, lay
}

// projectOp applies one projection to an operand (rustc project for
// OpTy): immediates are projected without touching memory.
func (ecx *interp) projectOp(op opTy, e mir.PlaceElem) opTy {
	if e.Kind == mir.ProjDeref {
		mp, lay := ecx.deref(op)
		return memOp(mp, lay)
	}
	if !op.isImm {
		mp, lay := ecx.projectMem(op.mp, op.lay, e)
		return memOp(mp, lay)
	}
	switch e.Kind {
	case mir.ProjField:
		i := int(e.Index)
		fl := ecx.fieldLayout(op.lay, i)
		return immOp(immOffset(op.imm, op.lay, uint64(op.lay.Fields.Offset(i)), fl), fl)
	case mir.ProjDowncast:
		vl := ecx.variantLayout(op.lay, int(e.Index))
		return immOp(immOffset(op.imm, op.lay, 0, vl), vl)
	case mir.ProjOpaqueCast, mir.ProjUnwrapUnsafeBinder:
		op.lay = ecx.layoutOf(ecx.monoTy(ecx.curInfo(), e.Ty))
		return op
	case mir.ProjIndex, mir.ProjConstantIndex:
		n := op.lay.Fields.Count
		var idx uint64
		if e.Kind == mir.ProjIndex {
			idx = ecx.indexValue(e.Local)
		} else {
			idx = constantIndex(e, n)
		}
		if idx >= n {
			ecx.throwf("index out of bounds: the length is %d but the index is %d", n, idx)
		}
		el := ecx.elemLayout(op.lay)
		return immOp(immOffset(op.imm, op.lay, uint64(op.lay.Fields.Stride)*idx, el), el)
	}
	// Subslices of immediate arrays: go through memory.
	p := ecx.allocate(uint64(op.lay.Size), op.lay.Align.Bytes(), memStack)
	ecx.writeImmToMem(op.imm, mplace{ptr: p}, op.lay)
	mp, lay := ecx.projectMem(mplace{ptr: p}, op.lay, e)
	return memOp(mp, lay)
}

// indexValue reads the usize index local l of the current frame.
func (ecx *interp) indexValue(l mir.Local) uint64 {
	ls := ecx.local(len(ecx.stack)-1, l)
	if ls.live && !ls.inMem && ls.imm.kind == immScalar && !ls.imm.a.IsPtr {
		return ls.imm.a.Int.Data().Lo
	}
	return ecx.readUsize(ecx.localToOp(len(ecx.stack)-1, l))
}

func constantIndex(e mir.PlaceElem, n uint64) uint64 {
	if e.FromEnd {
		return n - e.Offset
	}
	return e.Offset
}

// immOffset extracts the part of an immediate at offset off with layout
// fl (rustc ImmTy::offset_).
func immOffset(imm immediate, l layout.TyAndLayout, off uint64, fl layout.TyAndLayout) immediate {
	switch {
	case imm.kind == immUninit, fl.Uninhabited, fl.IsZST():
		return immediate{}
	case fl.BackendRepr.Kind == layout.ReprMemory && fl.Variants.Kind == layout.VariantsSingle &&
		fl.Fields.Kind == layout.FieldsArbitrary && len(fl.Fields.Offsets) == 0:
		return immediate{}
	case fl.Size == l.Size:
		return imm
	case imm.kind == immPair && l.BackendRepr.Kind == layout.ReprScalarPair:
		if off == 0 {
			return immFromScalar(imm.a)
		}
		if off != uint64(l.BackendRepr.BOffset) {
			base.Bugf("consteval: field at offset %d of scalar pair %v", off, l)
		}
		return immFromScalar(imm.b)
	}
	base.Bugf("consteval: invalid field access on immediate at offset %d of %v", off, l)
	return immediate{}
}

// elemLayout returns the element layout of an array, slice or str.
func (ecx *interp) elemLayout(l layout.TyAndLayout) layout.TyAndLayout {
	switch l.Ty.Kind() {
	case ty.Array, ty.Slice:
		return ecx.layoutOf(l.Ty.Elem())
	case ty.Str:
		return ecx.layoutOf(ty.Types.U8)
	}
	base.Bugf("consteval: indexing into %v", l.Ty)
	return layout.TyAndLayout{}
}

// lenOf returns the length of an array, slice or str place.
func (ecx *interp) lenOf(mp mplace, l layout.TyAndLayout) uint64 {
	if l.IsUnsized() {
		switch l.Ty.Kind() {
		case ty.Slice, ty.Str:
			return ecx.scalarInt(mp.meta).Data().Lo
		}
		base.Bugf("consteval: len of %v", l.Ty)
	}
	if l.Fields.Kind != layout.FieldsArray {
		base.Bugf("consteval: len of non-array %v", l.Ty)
	}
	return l.Fields.Count
}

// projectMem applies a non-Deref projection to a place in memory.
func (ecx *interp) projectMem(mp mplace, l layout.TyAndLayout, e mir.PlaceElem) (mplace, layout.TyAndLayout) {
	switch e.Kind {
	case mir.ProjField:
		return ecx.projectFieldMem(mp, l, int(e.Index))
	case mir.ProjDowncast:
		return mplace{ptr: mp.ptr}, ecx.variantLayout(l, int(e.Index))
	case mir.ProjOpaqueCast, mir.ProjUnwrapUnsafeBinder:
		return mp, ecx.layoutOf(ecx.monoTy(ecx.curInfo(), e.Ty))
	case mir.ProjIndex:
		return ecx.projectIndexMem(mp, l, ecx.indexValue(e.Local))
	case mir.ProjConstantIndex:
		return ecx.projectIndexMem(mp, l, constantIndex(e, ecx.lenOf(mp, l)))
	case mir.ProjSubslice:
		return ecx.projectSubslice(mp, l, e.Offset, e.MinLength, e.FromEnd)
	}
	base.Unsupportedf(ecx.curSpan(), "consteval: projection %d in const evaluation", e.Kind)
	return mplace{}, layout.TyAndLayout{}
}

// projectFieldMem projects to field i (rustc project_field), computing
// the dynamic offset of an unsized last field from the metadata.
func (ecx *interp) projectFieldMem(mp mplace, l layout.TyAndLayout, i int) (mplace, layout.TyAndLayout) {
	fl := ecx.fieldLayout(l, i)
	off := uint64(l.Fields.Offset(i))
	if !fl.IsUnsized() {
		return mplace{ptr: wrappingOffset(mp.ptr, off)}, fl
	}
	if _, align, ok := ecx.sizeAndAlignFromMeta(mp.meta, fl); ok {
		if l.Ty.Kind() == ty.Adt {
			if pack := l.Ty.AdtDef().Repr.Pack; pack != 0 {
				align = min(align, uint64(pack))
			}
		}
		off = alignTo(off, align)
	} else if off != 0 {
		ecx.throwf("`extern type` field does not have a known offset")
	}
	return mplace{ptr: wrappingOffset(mp.ptr, off), meta: mp.meta, hasMeta: mp.hasMeta}, fl
}

func alignTo(v, a uint64) uint64 { return (v + a - 1) &^ (a - 1) }

// projectIndexMem projects to element idx of an array or slice.
func (ecx *interp) projectIndexMem(mp mplace, l layout.TyAndLayout, idx uint64) (mplace, layout.TyAndLayout) {
	n := ecx.lenOf(mp, l)
	if idx >= n {
		ecx.throwf("index out of bounds: the length is %d but the index is %d", n, idx)
	}
	el := ecx.elemLayout(l)
	return mplace{ptr: wrappingOffset(mp.ptr, uint64(el.Size)*idx)}, el
}

// projectSubslice projects to `[from..to]` (rustc project_subslice).
func (ecx *interp) projectSubslice(mp mplace, l layout.TyAndLayout, from, to uint64, fromEnd bool) (mplace, layout.TyAndLayout) {
	n := ecx.lenOf(mp, l)
	actualTo := to
	if fromEnd {
		if from+to > n {
			base.Bugf("consteval: subslice %d..-%d of length %d", from, to, n)
		}
		actualTo = n - to
	}
	el := ecx.elemLayout(l)
	ptr := wrappingOffset(mp.ptr, uint64(el.Size)*from)
	inner := actualTo - from
	switch l.Ty.Kind() {
	case ty.Array:
		return mplace{ptr: ptr}, ecx.layoutOf(ty.NewArrayUsize(l.Ty.Elem(), inner))
	case ty.Slice:
		return mplace{ptr: ptr, meta: scalarFromUsize(inner), hasMeta: true}, l
	}
	base.Bugf("consteval: subslice of %v", l.Ty)
	return mplace{}, layout.TyAndLayout{}
}

// sizeAndAlignFromMeta returns size and alignment of a value of layout l
// with metadata meta; ok is false for extern types (rustc
// size_and_align_from_meta).
func (ecx *interp) sizeAndAlignFromMeta(meta mir.Scalar, l layout.TyAndLayout) (size, align uint64, ok bool) {
	if l.IsSized() {
		return uint64(l.Size), l.Align.Bytes(), true
	}
	switch l.Ty.Kind() {
	case ty.Adt, ty.Tuple, ty.Closure:
		n := l.Fields.FieldCount()
		off := uint64(l.Fields.Offset(n - 1))
		sizedAlign := l.Align.Bytes()
		fl := ecx.fieldLayout(l, n-1)
		usize, ualign, ok := ecx.sizeAndAlignFromMeta(meta, fl)
		if !ok {
			return 0, 0, false
		}
		if l.Ty.Kind() == ty.Adt {
			if pack := l.Ty.AdtDef().Repr.Pack; pack != 0 {
				ualign = min(ualign, uint64(pack))
			}
		}
		full := max(sizedAlign, ualign)
		size := alignTo(alignTo(off, ualign)+usize, full)
		if size > maxObjectSize {
			ecx.throwf("invalid metadata in wide pointer: total size is bigger than largest supported object")
		}
		return size, full, true
	case ty.Dynamic:
		t, _ := ecx.ptrVtable(meta.ToPointer())
		tl := ecx.layoutOf(t)
		return uint64(tl.Size), tl.Align.Bytes(), true
	case ty.Slice, ty.Str:
		n := ecx.scalarInt(meta).Data().Lo
		el := ecx.elemLayout(l)
		hi, lo := mulU64(uint64(el.Size), n)
		if hi != 0 || lo > maxObjectSize {
			ecx.throwf("invalid metadata in wide pointer: slice is bigger than largest supported object")
		}
		return lo, el.Align.Bytes(), true
	case ty.Foreign:
		return 0, 0, false
	}
	base.Bugf("consteval: size_and_align_from_meta of %v", l.Ty)
	return 0, 0, false
}

// sizeOfPlace returns the dynamic size of a place.
func (ecx *interp) sizeOfPlace(mp mplace, l layout.TyAndLayout) uint64 {
	if l.IsSized() {
		return uint64(l.Size)
	}
	s, _, ok := ecx.sizeAndAlignFromMeta(mp.meta, l)
	if !ok {
		ecx.throwf("`extern type` does not have known layout")
	}
	return s
}

// forceAllocation returns the place in memory of pl, moving a local into
// memory first (rustc force_allocation).
func (ecx *interp) forceAllocation(pl placeTy) mplace {
	if !pl.isLocal {
		return pl.mp
	}
	ls := ecx.local(pl.frame, pl.local)
	if !ls.live {
		ecx.throwf("accessing a dead local variable")
	}
	if ls.inMem {
		return ls.mp
	}
	lay := ecx.localLayout(pl.frame, pl.local)
	if lay.IsUnsized() {
		base.Unsupportedf(ecx.curSpan(), "consteval: unsized local `%v`", lay.Ty)
	}
	imm := ls.imm
	mp := mplace{ptr: ecx.allocate(uint64(lay.Size), lay.Align.Bytes(), memStack)}
	if imm.kind != immUninit {
		ecx.writeImmToMem(imm, mp, lay)
	}
	ls = ecx.local(pl.frame, pl.local)
	ls.inMem, ls.mp = true, mp
	return mp
}

// writeImmToMem stores imm, laid out as l, at mp (rustc
// write_immediate_to_mplace_no_validate).
func (ecx *interp) writeImmToMem(imm immediate, mp mplace, l layout.TyAndLayout) {
	size := uint64(l.Size)
	switch imm.kind {
	case immUninit:
		if a, off := ecx.ptrAlloc(mp.ptr, size, true); a != nil {
			a.writeUninit(off, size)
		}
	case immScalar:
		if l.BackendRepr.Kind != layout.ReprScalar {
			base.Bugf("consteval: scalar written with non-scalar layout %v", l)
		}
		s := uint64(l.BackendRepr.A.Size())
		a, off := ecx.ptrAlloc(mp.ptr, s, true)
		ecx.writeScalar(a, off, s, imm.a)
	case immPair:
		r := l.BackendRepr
		if r.Kind != layout.ReprScalarPair {
			base.Bugf("consteval: scalar pair written with layout %v", l)
		}
		a, off := ecx.ptrAlloc(mp.ptr, size, true)
		as, bs := uint64(r.A.Size()), uint64(r.B.Size())
		if as+bs != size {
			a.writeUninit(off, size)
		}
		ecx.writeScalar(a, off, as, imm.a)
		ecx.writeScalar(a, off+uint64(r.BOffset), bs, imm.b)
	}
}

// writeImm writes imm, laid out as dest's layout, to dest (rustc
// write_immediate).
func (ecx *interp) writeImm(imm immediate, dest placeTy) {
	if dest.isLocal {
		ls := ecx.local(dest.frame, dest.local)
		if !ls.live {
			ecx.throwf("accessing a dead local variable")
		}
		if !ls.inMem && isImmLayout(dest.lay) {
			ls.imm = imm
			return
		}
	}
	ecx.writeImmToMem(imm, ecx.forceAllocation(dest), dest.lay)
}

func (ecx *interp) writeScalarTo(s mir.Scalar, dest placeTy) { ecx.writeImm(immFromScalar(s), dest) }

// reprCompatible reports whether an immediate laid out as src can be
// stored unchanged as a value of layout dst.
func reprCompatible(src, dst layout.TyAndLayout) bool {
	a, b := src.BackendRepr, dst.BackendRepr
	if src.Size != dst.Size {
		return false
	}
	if src.Size == 0 {
		return true
	}
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case layout.ReprScalar:
		return a.A.Size() == b.A.Size()
	case layout.ReprScalarPair:
		return a.A.Size() == b.A.Size() && a.B.Size() == b.B.Size() && a.BOffset == b.BOffset
	}
	return false
}

// copyOp copies src to dest, reinterpreting the bytes if the layouts
// differ (rustc copy_op / copy_op_allow_transmute).
func (ecx *interp) copyOp(src opTy, dest placeTy) {
	if src.lay.IsSized() && dest.lay.IsSized() && src.lay.Size != dest.lay.Size {
		base.Bugf("consteval: copying %v into %v of a different size", src.lay.Ty, dest.lay.Ty)
	}
	if src.isImm {
		if dest.isLocal {
			ls := ecx.local(dest.frame, dest.local)
			if ls.live && !ls.inMem && isImmLayout(dest.lay) && reprCompatible(src.lay, dest.lay) {
				ls.imm = src.imm
				return
			}
		}
		ecx.writeImmToMem(src.imm, ecx.forceAllocation(dest), src.lay)
		return
	}
	if dest.isLocal {
		ls := ecx.local(dest.frame, dest.local)
		if ls.live && !ls.inMem && isImmLayout(dest.lay) {
			imm := ecx.readImmFromMem(src.mp, dest.lay)
			ecx.local(dest.frame, dest.local).imm = imm
			return
		}
	}
	dmp := ecx.forceAllocation(dest)
	ecx.memCopy(src.mp.ptr, dmp.ptr, ecx.sizeOfPlace(src.mp, src.lay), 1, false)
}

// placeAs returns pl viewed with layout l (a transmute of the place).
func (ecx *interp) placeAs(pl placeTy, l layout.TyAndLayout) placeTy {
	if pl.lay == l {
		return pl
	}
	return memPlace(ecx.forceAllocation(pl), l)
}

func mulU64(a, b uint64) (hi, lo uint64) { return bits.Mul64(a, b) }
