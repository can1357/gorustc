package consteval

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Reading and writing discriminants of multi-variant layouts (rustc
// interpret/discriminant.rs) from layout data: Direct tags hold the
// (truncated) discriminant, Niche tags encode variant indices in invalid
// values of a field.

// writeDiscriminant writes the tag of variant v into dest.
func (ecx *interp) writeDiscriminant(v mir.VariantIdx, dest placeTy) {
	tag, field, ok := ecx.tagForVariant(dest.lay, v)
	if !ok {
		return
	}
	mp := ecx.forceAllocation(dest)
	fmp, fl := ecx.projectFieldMem(mp, dest.lay, field)
	a, off := ecx.ptrAlloc(fmp.ptr, uint64(fl.Size), true)
	ecx.writeScalar(a, off, uint64(tag.Size()), scalarFromInt(tag))
}

// tagForVariant returns the tag value and tag field to write for variant
// v; ok is false when the variant is encoded implicitly (rustc
// tag_for_variant).
func (ecx *interp) tagForVariant(l layout.TyAndLayout, v mir.VariantIdx) (ty.ScalarInt, int, bool) {
	if l.IsVariantUninhabited(int(v)) {
		ecx.throwf("writing discriminant of an uninhabited enum variant")
	}
	vs := &l.Variants
	if vs.Kind != layout.VariantsMultiple {
		return ty.ScalarInt{}, 0, false
	}
	tagSize := uint8(vs.Tag.Size())
	enc := vs.TagEncoding
	if enc.Kind == layout.TagDirect {
		d := ecx.discriminantForVariant(l.Ty, v)
		return ty.NewScalarInt(d.Int.Data(), tagSize), vs.TagField, true
	}
	if int(v) == enc.UntaggedVariant {
		return ty.ScalarInt{}, 0, false
	}
	if int(v) < enc.NicheVariantsStart || int(v) > enc.NicheVariantsEnd {
		base.Bugf("consteval: variant %d not in niche range of %v", v, l.Ty)
	}
	rel := base.U128From64(uint64(int(v) - enc.NicheVariantsStart))
	return ty.NewScalarInt(rel.Add(enc.NicheStart), tagSize), vs.TagField, true
}

// readDiscriminant returns the variant index of op (rustc
// read_discriminant). It also works on non-enums.
func (ecx *interp) readDiscriminant(op opTy) mir.VariantIdx {
	l := op.lay
	vs := &l.Variants
	switch vs.Kind {
	case layout.VariantsEmpty:
		ecx.throwf("enum value has invalid tag: reading the discriminant of an uninhabited type")
	case layout.VariantsSingle:
		if l.Uninhabited {
			ecx.throwf("reading the discriminant of an uninhabited enum variant")
		}
		return mir.VariantIdx(vs.Index)
	}
	tagLay := ecx.layoutOf(middle.PrimitiveToTy(intPrimitive(vs.Tag.Value)))
	tagOp := ecx.projectOp(op, mir.PlaceElem{Kind: mir.ProjField, Index: uint32(vs.TagField), Ty: tagLay.Ty})
	tagScalar := ecx.readScalarOp(tagOp)
	enc := vs.TagEncoding
	size := uint(tagLay.Size) * 8
	var index int
	if enc.Kind == layout.TagDirect {
		bits := ecx.scalarInt(tagScalar).Data()
		if !vs.Tag.Range().Contains(bits) {
			ecx.throwf("enum value has invalid tag: %#x", bits.Lo)
		}
		index = ecx.variantForTag(l.Ty, bits, size, vs.Tag.IsSigned())
	} else if tagScalar.IsPtr {
		// A pointer in the niche: only a non-null pointer with niche 0 and
		// one niche variant is known to be the untagged variant.
		if !enc.NicheStart.IsZero() || enc.NicheVariantsStart != enc.NicheVariantsEnd || ecx.scalarMayBeNull(tagScalar) {
			ecx.throwf("enum value has invalid tag: a pointer")
		}
		index = enc.UntaggedVariant
	} else {
		bits := tagScalar.Int.Data()
		rel := bits.Sub(enc.NicheStart).Truncate(size)
		if rel.Cmp(base.U128From64(uint64(enc.NicheVariantsEnd-enc.NicheVariantsStart))) <= 0 {
			index = enc.NicheVariantsStart + int(rel.Lo)
			if index == enc.UntaggedVariant {
				ecx.throwf("enum value has invalid tag: %#x", bits.Lo)
			}
		} else {
			if !vs.Tag.Range().Contains(bits) {
				ecx.throwf("enum value has invalid tag: %#x", bits.Lo)
			}
			index = enc.UntaggedVariant
		}
	}
	if l.IsVariantUninhabited(index) {
		ecx.throwf("reading the discriminant of an uninhabited enum variant")
	}
	return mir.VariantIdx(index)
}

// intPrimitive returns the integer primitive of a tag (pointers become
// usize; rustc Primitive::to_int_ty).
func intPrimitive(p layout.Primitive) layout.Primitive {
	if p.Kind == layout.PrimPointer {
		return layout.IntPrim(layout.I64, false)
	}
	return p
}

// variantForTag maps a Direct tag value to the variant with that
// discriminant.
func (ecx *interp) variantForTag(t *ty.Ty, tag base.Uint128, tagBits uint, tagSigned bool) int {
	switch t.Kind() {
	case ty.Adt:
		discrs := ecx.discriminants(t.AdtDef())
		dbits := uint(0)
		if len(discrs) > 0 {
			dbits, _ = intBitsOf(discrs[0].Ty)
			// Cast the tag to the discriminant type, extending by the
			// tag's signedness (rustc int_to_int_or_float(tag, discr)).
			if tagSigned {
				tag = tag.SignExtend(tagBits)
			}
			tag = tag.Truncate(dbits)
		}
		for i, d := range discrs {
			if d.Val.Truncate(dbits) == tag {
				return i
			}
		}
	case ty.Coroutine:
		return int(tag.Lo)
	}
	ecx.throwf("enum value has invalid tag: %#x", tag.Lo)
	return 0
}

func intBitsOf(t *ty.Ty) (uint, bool) {
	if t.Kind() == ty.Int {
		return t.IntTy().BitWidth(), true
	}
	return t.UintTy().BitWidth(), false
}

// discriminants returns (and caches) the discriminants of an enum.
func (ecx *interp) discriminants(a *ty.AdtDef) []ty.Discr {
	if d, ok := ecx.discrs[a]; ok {
		return d
	}
	d := a.Discriminants(func(def base.DefId) base.Uint128 {
		v, err := ecx.tcx.ConstEvalPoly(def)
		if err != nil {
			ecx.throwHandled(err)
		}
		s, ok := v.TryToScalarInt()
		if !ok {
			base.Bugf("consteval: explicit discriminant %v is not an integer", def)
		}
		return s.Data()
	})
	if ecx.discrs == nil {
		ecx.discrs = make(map[*ty.AdtDef][]ty.Discr)
	}
	ecx.discrs[a] = d
	return d
}

// discriminantForVariant returns the user-visible discriminant of variant
// v of t as a scalar of t's discriminant type (rustc
// discriminant_for_variant).
func (ecx *interp) discriminantForVariant(t *ty.Ty, v mir.VariantIdx) mir.Scalar {
	dt := ecx.tcx.DiscriminantTy(t)
	size := uint64(ecx.layoutOf(dt).Size)
	if t.Kind() == ty.Adt && t.AdtDef().IsEnum() {
		return scalarFromUint(ecx.discriminants(t.AdtDef())[v].Val, size)
	}
	return scalarFromUint(base.U128From64(uint64(v)), size)
}

// scalarMayBeNull reports whether a scalar might be the null pointer
// (rustc scalar_may_be_null): integers are compared with 0, pointers are
// non-null if their offset is within (or one past) their allocation.
func (ecx *interp) scalarMayBeNull(s mir.Scalar) bool {
	if !s.IsPtr {
		return s.Int.Data().IsZero()
	}
	size, _ := ecx.allocInfo(s.Ptr.Prov.AllocId())
	return s.Ptr.Offset > size
}
