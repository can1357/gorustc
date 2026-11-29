package layout

import (
	"fmt"

	"cmd/compile/internal/rust/ty"
)

// TyAndLayout is a type together with its layout (rustc TyAndLayout). The
// layout fields are promoted from the embedded *LayoutData.
type TyAndLayout struct {
	Ty *ty.Ty
	*LayoutData
}

// Cx gives the layout algorithms that walk fields (ABI classification,
// sanity checks) access to field and variant layouts; middle.LayoutCx
// implements it (rustc TyAbiInterface).
type Cx interface {
	// FieldOf returns the layout of field i of l (rustc
	// ty_and_layout_field).
	FieldOf(l TyAndLayout, i int) TyAndLayout
	// ForVariantOf returns the layout of variant v of l (rustc
	// ty_and_layout_for_variant).
	ForVariantOf(l TyAndLayout, v int) TyAndLayout
}

// Field returns the layout of field i.
func (l TyAndLayout) Field(cx Cx, i int) TyAndLayout { return cx.FieldOf(l, i) }

// ForVariant returns the layout of variant v.
func (l TyAndLayout) ForVariant(cx Cx, v int) TyAndLayout { return cx.ForVariantOf(l, v) }

// IsTransparent reports a repr(transparent) ADT.
func (l TyAndLayout) IsTransparent() bool {
	return l.Ty.Kind() == ty.Adt && l.Ty.AdtDef().Repr.Transparent()
}

// IsPassIndirectlyFlagSet reports `#[rustc_pass_indirectly_in_non_rustic_abis]`
// on the type itself.
func (l TyAndLayout) IsPassIndirectlyFlagSet() bool {
	return l.Ty.Kind() == ty.Adt && l.Ty.AdtDef().Repr.Flags&ty.ReprPassIndirectlyInNonRusticAbis != 0
}

// NonOneZSTField returns the only field that is not a 1-ZST, if exactly one
// exists.
func (l TyAndLayout) NonOneZSTField(cx Cx) (int, TyAndLayout, bool) {
	found := -1
	var fl TyAndLayout
	for i := 0; i < l.Fields.FieldCount(); i++ {
		f := l.Field(cx, i)
		if f.Is1ZST() {
			continue
		}
		if found >= 0 {
			return 0, TyAndLayout{}, false
		}
		found, fl = i, f
	}
	return found, fl, found >= 0
}

// NonZSTFieldIgnoreAlignment returns the only field that is not a ZST.
func (l TyAndLayout) NonZSTFieldIgnoreAlignment(cx Cx) (int, TyAndLayout, bool) {
	found := -1
	var fl TyAndLayout
	for i := 0; i < l.Fields.FieldCount(); i++ {
		f := l.Field(cx, i)
		if f.IsZST() {
			continue
		}
		if found >= 0 {
			return 0, TyAndLayout{}, false
		}
		found, fl = i, f
	}
	return found, fl, found >= 0
}

// PeelTransparentWrappersFromNon1ZST strips repr(transparent) wrappers.
func (l TyAndLayout) PeelTransparentWrappersFromNon1ZST(cx Cx) TyAndLayout {
	for l.IsTransparent() {
		_, f, ok := l.NonOneZSTField(cx)
		if !ok {
			break
		}
		l = f
	}
	return l
}

// PassIndirectlyInNonRusticAbis reports whether the type (seen through
// transparent wrappers) must be passed indirectly in non-Rust ABIs.
func (l TyAndLayout) PassIndirectlyInNonRusticAbis(cx Cx) bool {
	if l.Is1ZST() {
		return false
	}
	return l.PeelTransparentWrappersFromNon1ZST(cx).IsPassIndirectlyFlagSet()
}

func (l TyAndLayout) String() string {
	return fmt.Sprintf("TyAndLayout{%v, size %d, align %d, %v}", l.Ty, l.Size, l.Align.Bytes(), l.BackendRepr)
}

// LayoutErrorKind is the variant of a [LayoutError].
type LayoutErrorKind uint8

// The layout errors.
const (
	// LayoutUnknown: the layout cannot be computed (e.g. unsatisfiable
	// bounds or an unexpectedly unsized field).
	LayoutUnknown LayoutErrorKind = iota
	// LayoutTooGeneric: the type depends on generic parameters.
	LayoutTooGeneric
	// LayoutSizeOverflow: the type is too large for the target.
	LayoutSizeOverflow
	// LayoutNormalizationFailure: an alias in the type cannot be
	// normalized.
	LayoutNormalizationFailure
	// LayoutReferencesError: the type is invalid (empty union, packed
	// enum, invalid SIMD, error type).
	LayoutReferencesError
	// LayoutInvalidSimd: a SIMD type of zero or too many lanes.
	LayoutInvalidSimd
)

// LayoutError is why the layout of a type is not available (rustc
// LayoutError); const evaluation probes generic types and receives these
// as values.
type LayoutError struct {
	Kind LayoutErrorKind
	Ty   *ty.Ty
}

func (e *LayoutError) Error() string {
	switch e.Kind {
	case LayoutTooGeneric:
		return fmt.Sprintf("the type `%v` does not have a fixed layout", e.Ty)
	case LayoutSizeOverflow:
		return fmt.Sprintf("values of the type `%v` are too big for the target architecture", e.Ty)
	case LayoutNormalizationFailure:
		return fmt.Sprintf("unable to determine layout for `%v` because it cannot be normalized", e.Ty)
	case LayoutReferencesError:
		return fmt.Sprintf("the type `%v` has an invalid layout", e.Ty)
	case LayoutInvalidSimd:
		return fmt.Sprintf("the SIMD type `%v` has an invalid length", e.Ty)
	}
	return fmt.Sprintf("the type `%v` has an unknown layout", e.Ty)
}
