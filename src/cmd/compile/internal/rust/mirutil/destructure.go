package mirutil

import (
	"encoding/binary"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// DestructureConst splits a constant value of an array, tuple or ADT type
// into its variant and field values (rustc
// try_destructure_mir_constant_for_user_output): the variant is read from
// the value's tag (direct or niche encoded) and every field is read from
// memory with the variant's layout. Scalar fields become Scalar values,
// zero-sized fields ZeroSized, other fields Indirect values into the same
// allocation. It returns false for unions, generic or unsized types and
// values that cannot be read (uninitialized tags, dangling memory).
func DestructureConst(tcx *middle.Ctxt, v mir.ConstValue, t *ty.Ty) (variant mir.VariantIdx, fields []mir.ConstValue, fieldTys []*ty.Ty, ok bool) {
	switch t.Kind() {
	case ty.Array, ty.Tuple, ty.Adt:
	default:
		return 0, nil, nil, false
	}
	if t.Flags()&ty.HasParam != 0 || (t.Kind() == ty.Adt && t.AdtDef().IsUnion()) {
		return 0, nil, nil, false
	}
	cx := middle.LayoutCx{Tcx: tcx, Env: ty.FullyMonomorphized}
	if v.Kind == mir.ConstValZeroSized && !t.IsEnum() {
		// Every field of a zero-sized struct, tuple or array is
		// zero-sized; no layout is needed.
		switch t.Kind() {
		case ty.Tuple:
			fieldTys = t.TupleFields().Slice()
		case ty.Array:
			n, known := t.ArrayLen().TryToTargetUsize()
			if !known {
				return 0, nil, nil, false
			}
			fieldTys = make([]*ty.Ty, n)
			for i := range fieldTys {
				fieldTys[i] = t.Elem()
			}
		default:
			for _, f := range t.AdtDef().NonEnumVariant().Fields {
				fieldTys = append(fieldTys, tcx.NormalizeErasingRegions(cx.Env, tcx.TypeOfInstantiated(f.Did, t.Args())))
			}
		}
		fields = make([]mir.ConstValue, len(fieldTys))
		for i := range fields {
			fields[i] = mir.ZeroSizedValue
		}
		return 0, fields, fieldTys, true
	}
	l, err := cx.LayoutOf(t)
	if err != nil || l.BackendRepr.IsUnsized() {
		return 0, nil, nil, false
	}

	// The memory holding the value: its allocation (nil for a ZST) and
	// the offset of the value in it.
	var a *mir.Allocation
	var id mir.AllocId
	var off uint64
	switch v.Kind {
	case mir.ConstValZeroSized:
	case mir.ConstValIndirect:
		ga, found := tcx.AllocMap().TryGet(v.AllocId)
		if !found || ga.Kind != mir.GlobalMemory || v.Offset+l.Size.Bytes() > ga.Memory.Size() {
			return 0, nil, nil, false
		}
		a, id, off = ga.Memory, v.AllocId, v.Offset
	case mir.ConstValScalar:
		a = scalarAllocation(v.Scalar)
		if a.Size() != l.Size.Bytes() {
			return 0, nil, nil, false
		}
	default:
		return 0, nil, nil, false
	}
	if a == nil && l.Size != 0 {
		return 0, nil, nil, false
	}

	vl := l
	switch t.Kind() {
	case ty.Tuple:
		fieldTys = t.TupleFields().Slice()
	case ty.Array:
		n, known := t.ArrayLen().TryToTargetUsize()
		if !known {
			return 0, nil, nil, false
		}
		fieldTys = make([]*ty.Ty, n)
		for i := range fieldTys {
			fieldTys[i] = t.Elem()
		}
	case ty.Adt:
		adt := t.AdtDef()
		if len(adt.Variants) == 0 {
			return 0, nil, nil, true
		}
		switch l.Variants.Kind {
		case layout.VariantsEmpty:
			return 0, nil, nil, false
		case layout.VariantsSingle:
			variant = mir.VariantIdx(l.Variants.Index)
		case layout.VariantsMultiple:
			vi, read := readVariant(tcx, adt, l, a, off)
			if !read {
				return 0, nil, nil, false
			}
			variant = vi
			vl = cx.ForVariantOf(l, int(variant))
		}
		for _, f := range adt.Variant(int(variant)).Fields {
			fieldTys = append(fieldTys, tcx.NormalizeErasingRegions(cx.Env, tcx.TypeOfInstantiated(f.Did, t.Args())))
		}
	}

	fields = make([]mir.ConstValue, len(fieldTys))
	for i, ft := range fieldTys {
		fl, err := cx.LayoutOf(ft)
		if err != nil {
			return 0, nil, nil, false
		}
		if fl.Size == 0 {
			fields[i] = mir.ZeroSizedValue
			continue
		}
		fo := off + vl.Fields.Offset(i).Bytes()
		size := fl.Size.Bytes()
		if fl.BackendRepr.IsScalar() {
			s, read := readScalar(a, fo, size)
			if read {
				fields[i] = mir.ScalarValue(s)
				continue
			}
		}
		if id == 0 {
			// A field of a scalar-valued constant that is not itself a
			// scalar has no allocation to point into.
			return 0, nil, nil, false
		}
		fields[i] = mir.IndirectValue(id, fo)
	}
	return variant, fields, fieldTys, true
}

// scalarAllocation lays out a scalar constant as memory.
func scalarAllocation(s mir.Scalar) *mir.Allocation {
	a := mir.NewAllocation(uint64(s.Size()), 1, true, ty.Immut)
	if s.IsPtr {
		binary.LittleEndian.PutUint64(a.Bytes, s.Ptr.Offset)
		a.Provenance.InsertPtr(0, s.Ptr.Prov)
		return a
	}
	d := s.Int.Data()
	var buf [16]byte
	binary.LittleEndian.PutUint64(buf[:8], d.Lo)
	binary.LittleEndian.PutUint64(buf[8:], d.Hi)
	copy(a.Bytes, buf[:a.Size()])
	return a
}

// readScalar reads an initialized scalar of size bytes at off: a pointer
// if pointer provenance starts there, else an integer. Values with partial
// provenance or uninitialized bytes cannot be read.
func readScalar(a *mir.Allocation, off, size uint64) (mir.Scalar, bool) {
	if off+size > a.Size() {
		return mir.Scalar{}, false
	}
	if ok, _, _ := a.Init.IsRangeInit(off, off+size); !ok {
		return mir.Scalar{}, false
	}
	if prov, isPtr := a.Provenance.GetPtr(off); isPtr && size == mir.PointerSize {
		return mir.ScalarFromPointer(mir.Pointer{Prov: prov, Offset: binary.LittleEndian.Uint64(a.Bytes[off:])}), true
	}
	if len(a.Provenance.RangePtrs(off, off+size)) != 0 {
		return mir.Scalar{}, false
	}
	var buf [16]byte
	copy(buf[:], a.Bytes[off:off+size])
	v := base.Uint128{Lo: binary.LittleEndian.Uint64(buf[:8]), Hi: binary.LittleEndian.Uint64(buf[8:])}
	return mir.ScalarFromUint(v, uint8(size)), true
}

// readVariant decodes the variant of an enum value from its tag (rustc
// InterpCx::read_discriminant).
func readVariant(tcx *middle.Ctxt, adt *ty.AdtDef, l layout.TyAndLayout, a *mir.Allocation, off uint64) (mir.VariantIdx, bool) {
	tagOff := off + l.Fields.Offset(l.Variants.TagField).Bytes()
	tagSize := l.Variants.Tag.Size().Bytes()
	tag, ok := readScalar(a, tagOff, tagSize)
	if !ok {
		return 0, false
	}
	enc := l.Variants.TagEncoding
	bits := uint(tagSize * 8)
	if tag.IsPtr {
		// A pointer is never in a niche range (niches of pointers are
		// small integers such as null).
		if enc.Kind == layout.TagNiche {
			return mir.VariantIdx(enc.UntaggedVariant), true
		}
		return 0, false
	}
	val := tag.Int.Data()
	switch enc.Kind {
	case layout.TagDirect:
		for i, d := range EnumDiscriminants(tcx, adt) {
			if d.Wrap().Truncate(bits) == val {
				return mir.VariantIdx(i), true
			}
		}
		return 0, false
	}
	rel := val.Sub(enc.NicheStart).Truncate(bits)
	n := enc.NicheVariantsEnd - enc.NicheVariantsStart
	if rel.Hi == 0 && rel.Lo <= uint64(n) {
		return mir.VariantIdx(enc.NicheVariantsStart + int(rel.Lo)), true
	}
	return mir.VariantIdx(enc.UntaggedVariant), true
}

// EnumDiscriminants returns the discriminants of the variants of an enum,
// evaluating explicit discriminant expressions (rustc
// AdtDef::discriminants).
func EnumDiscriminants(tcx *middle.Ctxt, adt *ty.AdtDef) []ty.Discr {
	it := adt.Repr.DiscrType()
	size := uint64(mir.PointerSize)
	if !it.Pointer {
		size = uint64(it.Fixed.Size())
	}
	return adt.Discriminants(func(def base.DefId) base.Uint128 {
		v, err := tcx.ConstEvalPoly(def)
		if err != nil {
			base.Bugf("mirutil: explicit discriminant %v of %v failed to evaluate: %v", def, adt.Did, err)
		}
		bits, ok := v.TryToBits(size)
		if !ok {
			base.Bugf("mirutil: explicit discriminant %v of %v is not an integer", def, adt.Did)
		}
		return bits
	})
}
