package layout

import "cmd/compile/internal/rust/base"

// Discriminant encoding as data, so codegen and the const interpreter read
// and write enum tags identically (rustc InterpCx::tag_for_variant /
// read_discriminant and codegen_ssa's codegen_get_discr / codegen_set_discr).
//
// For a Variants.Multiple layout the tag is the scalar Variants.Tag stored
// at Fields.Offset(Variants.TagField):
//
//   - TagDirect: the tag holds the variant's discriminant truncated to the
//     tag width; reading sign- or zero-extends it per the tag's primitive.
//   - TagNiche: variant v != UntaggedVariant (which must lie in
//     NicheVariantsStart..=NicheVariantsEnd unless uninhabited) is
//     encoded as (v - NicheVariantsStart) + NicheStart, wrapping in the
//     tag width; reading computes rel = tag - NicheStart (wrapping) and
//     yields NicheVariantsStart + rel when rel <= End - Start, else
//     UntaggedVariant, which leaves the tag field untouched on writes.

// TagForVariant returns the tag value (zero-extended from the tag width)
// to store for variant v whose discriminant is discr, and false when the
// variant needs no tag write (single-variant layouts and the untagged
// variant of a niche layout).
func (l *LayoutData) TagForVariant(v int, discr base.Uint128) (base.Uint128, bool) {
	vs := &l.Variants
	switch vs.Kind {
	case VariantsEmpty:
		base.Bugf("layout: TagForVariant on an uninhabited layout")
	case VariantsSingle:
		if v != vs.Index {
			base.Bugf("layout: TagForVariant(%d) on single-variant layout of variant %d", v, vs.Index)
		}
		return base.Uint128{}, false
	}
	size := vs.Tag.Size()
	te := &vs.TagEncoding
	if te.Kind == TagDirect {
		return size.Truncate(discr), true
	}
	if v == te.UntaggedVariant {
		return base.Uint128{}, false
	}
	if v < te.NicheVariantsStart || v > te.NicheVariantsEnd {
		base.Bugf("layout: variant %d outside the niche variants of a niche layout", v)
	}
	rel := base.U128From64(uint64(v - te.NicheVariantsStart))
	return size.Truncate(rel.Add(te.NicheStart)), true
}

// VariantForNicheTag decodes the tag of a niche-encoded layout to a
// variant index.
func (l *LayoutData) VariantForNicheTag(tag base.Uint128) int {
	te := &l.Variants.TagEncoding
	if l.Variants.Kind != VariantsMultiple || te.Kind != TagNiche {
		base.Bugf("layout: VariantForNicheTag on a layout without niche encoding")
	}
	size := l.Variants.Tag.Size()
	rel := size.Truncate(tag.Sub(te.NicheStart))
	span := base.U128From64(uint64(te.NicheVariantsEnd - te.NicheVariantsStart))
	if rel.Cmp(span) <= 0 {
		return te.NicheVariantsStart + int(rel.Lo)
	}
	return te.UntaggedVariant
}

// DirectTagToDiscr converts a direct tag value (zero-extended) to the
// discriminant bits: sign-extended when the tag primitive is signed.
func (l *LayoutData) DirectTagToDiscr(tag base.Uint128) base.Uint128 {
	t := l.Variants.Tag
	if t.IsSigned() {
		return t.Size().SignExtend(tag)
	}
	return t.Size().Truncate(tag)
}
