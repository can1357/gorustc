package ty

import (
	"cmd/compile/internal/rust/base"
)

// AdtKind is struct, union or enum.
type AdtKind uint8

const (
	AdtStruct AdtKind = iota
	AdtUnion
	AdtEnum
)

func (k AdtKind) String() string { return [...]string{"struct", "union", "enum"}[k] }

// AdtFlags are properties of an ADT (rustc AdtFlags).
type AdtFlags uint16

const (
	AdtIsEnum AdtFlags = 1 << iota
	AdtIsUnion
	AdtIsStruct
	// AdtHasCtor: the (struct) ADT has a constructor (tuple or unit
	// struct).
	AdtHasCtor
	AdtIsPhantomData
	// AdtIsFundamental: `#[fundamental]`.
	AdtIsFundamental
	AdtIsBox
	AdtIsManuallyDrop
	// AdtIsVariantListNonExhaustive: `#[non_exhaustive]` on an enum.
	AdtIsVariantListNonExhaustive
	AdtIsUnsafeCell
	AdtIsUnsafePinned
	AdtIsPin
	// AdtIsPinProject: `#[pin_v2]`.
	AdtIsPinProject
	AdtIsFieldRepresentingType
	AdtIsMaybeDangling
)

// Integer is an integer size used by discriminants and repr(int).
type Integer uint8

const (
	IntegerI8 Integer = iota
	IntegerI16
	IntegerI32
	IntegerI64
	IntegerI128
)

// Size returns the size in bytes.
func (i Integer) Size() uint8 { return [...]uint8{1, 2, 4, 8, 16}[i] }

// IntegerType is the discriminant type of an enum: `repr(isize/usize)` is a
// pointer-sized integer, `repr(i8)` etc. a fixed one.
type IntegerType struct {
	Pointer bool
	Fixed   Integer // when !Pointer
	Signed  bool
}

// ToTy returns the Rust integer type.
func (t IntegerType) ToTy() *Ty {
	if t.Pointer {
		if t.Signed {
			return Types.Isize
		}
		return Types.Usize
	}
	if t.Signed {
		return NewInt(IntTy(t.Fixed + 1))
	}
	return NewUint(UintTy(t.Fixed + 1))
}

// IntegerTypeOf returns the IntegerType of an integer type.
func IntegerTypeOf(t *Ty) IntegerType {
	switch t.kind {
	case Int:
		if t.IntTy() == Isize {
			return IntegerType{Pointer: true, Signed: true}
		}
		return IntegerType{Fixed: Integer(t.IntTy() - 1), Signed: true}
	case Uint:
		if t.UintTy() == Usize {
			return IntegerType{Pointer: true}
		}
		return IntegerType{Fixed: Integer(t.UintTy() - 1)}
	}
	base.Bugf("ty: IntegerTypeOf non-integer %v", t)
	return IntegerType{}
}

// ReprFlags are the flag-like `#[repr]` options.
type ReprFlags uint8

const (
	ReprC ReprFlags = 1 << iota
	ReprSimd
	ReprTransparent
	// ReprLinear: internal flag set on Box (still repr(Rust)).
	ReprLinear
	// ReprRandomizeLayout: -Zrandomize-layout.
	ReprRandomizeLayout
	ReprPassIndirectlyInNonRusticAbis
	ReprScalable
)

// ReprOptions are the `#[repr]` options of an ADT (rustc_abi::ReprOptions).
type ReprOptions struct {
	// Int is the explicit discriminant type, if HasInt.
	Int    IntegerType
	HasInt bool
	// Align is `repr(align(N))` in bytes, 0 if absent.
	Align uint64
	// Pack is `repr(packed(N))` in bytes, 0 if absent (`repr(packed)` is
	// 1).
	Pack  uint64
	Flags ReprFlags
	// FieldShuffleSeed seeds -Zrandomize-layout.
	FieldShuffleSeed uint64
}

// C reports `repr(C)`.
func (r *ReprOptions) C() bool { return r.Flags&ReprC != 0 }

// Simd reports `repr(simd)`.
func (r *ReprOptions) Simd() bool { return r.Flags&ReprSimd != 0 }

// Transparent reports `repr(transparent)`.
func (r *ReprOptions) Transparent() bool { return r.Flags&ReprTransparent != 0 }

// Linear reports the internal linear flag.
func (r *ReprOptions) Linear() bool { return r.Flags&ReprLinear != 0 }

// Packed reports `repr(packed)`.
func (r *ReprOptions) Packed() bool { return r.Pack != 0 }

// Rust reports default (Rust) representation.
func (r *ReprOptions) Rust() bool { return r.Flags&(ReprC|ReprSimd|ReprScalable|ReprTransparent) == 0 }

// DiscrType returns the discriminant integer type (isize by default).
func (r *ReprOptions) DiscrType() IntegerType {
	if r.HasInt {
		return r.Int
	}
	return IntegerType{Pointer: true, Signed: true}
}

// InhibitEnumLayoutOpt reports whether niche/enum layout optimizations are
// disabled.
func (r *ReprOptions) InhibitEnumLayoutOpt() bool { return r.C() || r.HasInt }

// InhibitNewtypeAbiOptimization reports whether newtype ABI
// optimizations are disabled.
func (r *ReprOptions) InhibitNewtypeAbiOptimization() bool { return r.Flags&(ReprC|ReprSimd) != 0 }

// InhibitStructFieldReordering reports whether fields keep source order.
func (r *ReprOptions) InhibitStructFieldReordering() bool {
	return r.Flags&(ReprC|ReprSimd|ReprScalable|ReprLinear) != 0 || r.HasInt
}

// CanRandomizeTypeLayout reports whether -Zrandomize-layout applies.
func (r *ReprOptions) CanRandomizeTypeLayout() bool {
	return !r.InhibitStructFieldReordering() && r.Flags&ReprRandomizeLayout != 0
}

// InhibitsUnionAbiOpt reports whether union ABI optimizations are
// disabled.
func (r *ReprOptions) InhibitsUnionAbiOpt() bool { return r.C() }

// VariantDiscrKind distinguishes explicit and relative discriminants.
type VariantDiscrKind uint8

const (
	// DiscrExplicit: `X = expr`; Def is the anonymous const.
	DiscrExplicit VariantDiscrKind = iota
	// DiscrRelative: previous explicit discriminant (or the initial
	// value) plus Offset.
	DiscrRelative
)

// VariantDiscr describes how a variant's discriminant is obtained.
type VariantDiscr struct {
	Kind   VariantDiscrKind
	Def    base.DefId // DiscrExplicit
	Offset uint32     // DiscrRelative
}

// FieldDef is a field of a variant.
type FieldDef struct {
	Did  base.DefId
	Name string
	Vis  Visibility
	// Safety is Unsafe for `unsafe` fields.
	Safety Safety
	// Value is the default field value const (`field: T = expr`), or
	// base.NoDef.
	Value base.DefId
}

// VariantDef is a variant of an enum, or the single variant of a struct or
// union.
type VariantDef struct {
	Def base.DefId
	// HasCtor: the variant has a constructor (CtorKind, CtorDef).
	HasCtor  bool
	CtorKind base.CtorKind
	CtorDef  base.DefId
	Name     string
	Discr    VariantDiscr
	Fields   []FieldDef
	// FieldListNonExhaustive: `#[non_exhaustive]` on the variant/struct.
	FieldListNonExhaustive bool
}

// CtorDefId returns the constructor def, if any.
func (v *VariantDef) CtorDefId() (base.DefId, bool) { return v.CtorDef, v.HasCtor }

// IsFieldListNonExhaustive reports `#[non_exhaustive]`.
func (v *VariantDef) IsFieldListNonExhaustive() bool { return v.FieldListNonExhaustive }

// FieldIndex returns the index of the named field.
func (v *VariantDef) FieldIndex(name string) (int, bool) {
	for i := range v.Fields {
		if v.Fields[i].Name == name {
			return i, true
		}
	}
	return 0, false
}

// SingleField returns the only field of a variant with exactly one field.
func (v *VariantDef) SingleField() *FieldDef {
	if len(v.Fields) != 1 {
		base.Bugf("ty: SingleField of variant %s with %d fields", v.Name, len(v.Fields))
	}
	return &v.Fields[0]
}

// Destructor describes a user `Drop` impl of an ADT.
type Destructor struct {
	// Did is the `drop` method of the impl.
	Did base.DefId
}

// AdtDef is the definition of a struct, enum or union (rustc AdtDef). There
// is one AdtDef per definition; it is produced by the adt_def query and
// immutable.
type AdtDef struct {
	Did      base.DefId
	Variants []VariantDef
	Flags    AdtFlags
	Repr     ReprOptions
}

// NewAdtDef builds an ADT definition. extra holds flags other than the kind
// and AdtHasCtor, which are derived.
func NewAdtDef(did base.DefId, kind AdtKind, variants []VariantDef, repr ReprOptions, extra AdtFlags) *AdtDef {
	f := extra &^ (AdtIsEnum | AdtIsUnion | AdtIsStruct | AdtHasCtor)
	switch kind {
	case AdtEnum:
		f |= AdtIsEnum
	case AdtUnion:
		f |= AdtIsUnion
	case AdtStruct:
		f |= AdtIsStruct
		if len(variants) != 1 {
			base.Bugf("ty: struct with %d variants", len(variants))
		}
		if variants[0].HasCtor {
			f |= AdtHasCtor
		}
	}
	return &AdtDef{Did: did, Variants: variants, Flags: f, Repr: repr}
}

// Kind returns struct, union or enum.
func (a *AdtDef) Kind() AdtKind {
	switch {
	case a.Flags&AdtIsEnum != 0:
		return AdtEnum
	case a.Flags&AdtIsUnion != 0:
		return AdtUnion
	}
	return AdtStruct
}

// IsStruct reports a struct.
func (a *AdtDef) IsStruct() bool { return a.Flags&AdtIsStruct != 0 }

// IsUnion reports a union.
func (a *AdtDef) IsUnion() bool { return a.Flags&AdtIsUnion != 0 }

// IsEnum reports an enum.
func (a *AdtDef) IsEnum() bool { return a.Flags&AdtIsEnum != 0 }

// HasCtor reports a tuple or unit struct (with a constructor).
func (a *AdtDef) HasCtor() bool { return a.Flags&AdtHasCtor != 0 }

// IsFundamental reports `#[fundamental]`.
func (a *AdtDef) IsFundamental() bool { return a.Flags&AdtIsFundamental != 0 }

// IsPhantomData reports `PhantomData`.
func (a *AdtDef) IsPhantomData() bool { return a.Flags&AdtIsPhantomData != 0 }

// IsBox reports `Box`.
func (a *AdtDef) IsBox() bool { return a.Flags&AdtIsBox != 0 }

// IsManuallyDrop reports `ManuallyDrop`.
func (a *AdtDef) IsManuallyDrop() bool { return a.Flags&AdtIsManuallyDrop != 0 }

// IsUnsafeCell reports `UnsafeCell`.
func (a *AdtDef) IsUnsafeCell() bool { return a.Flags&AdtIsUnsafeCell != 0 }

// IsUnsafePinned reports `UnsafePinned`.
func (a *AdtDef) IsUnsafePinned() bool { return a.Flags&AdtIsUnsafePinned != 0 }

// IsPin reports `Pin`.
func (a *AdtDef) IsPin() bool { return a.Flags&AdtIsPin != 0 }

// IsPinProject reports `#[pin_v2]`.
func (a *AdtDef) IsPinProject() bool { return a.Flags&AdtIsPinProject != 0 }

// IsMaybeDangling reports `MaybeDangling`.
func (a *AdtDef) IsMaybeDangling() bool { return a.Flags&AdtIsMaybeDangling != 0 }

// IsVariantListNonExhaustive reports `#[non_exhaustive]` on an enum.
func (a *AdtDef) IsVariantListNonExhaustive() bool {
	return a.Flags&AdtIsVariantListNonExhaustive != 0
}

// IsPayloadfree reports whether the ADT is an enum whose variants all have
// no fields (rustc is_payloadfree).
func (a *AdtDef) IsPayloadfree() bool {
	if !a.IsEnum() || len(a.Variants) == 0 {
		return false
	}
	for i := range a.Variants {
		if len(a.Variants[i].Fields) > 0 {
			return false
		}
	}
	return true
}

// NonEnumVariant returns the single variant of a struct or union.
func (a *AdtDef) NonEnumVariant() *VariantDef {
	if a.IsEnum() {
		base.Bugf("ty: NonEnumVariant of enum %v", a.Did)
	}
	return &a.Variants[0]
}

// Variant returns variant i.
func (a *AdtDef) Variant(i int) *VariantDef { return &a.Variants[i] }

// VariantIndexWithId returns the index of the variant with def vid.
func (a *AdtDef) VariantIndexWithId(vid base.DefId) int {
	for i := range a.Variants {
		if a.Variants[i].Def == vid {
			return i
		}
	}
	base.Bugf("ty: variant %v not found in %v", vid, a.Did)
	return 0
}

// VariantIndexWithCtorId returns the index of the variant whose
// constructor is cid.
func (a *AdtDef) VariantIndexWithCtorId(cid base.DefId) int {
	for i := range a.Variants {
		if a.Variants[i].HasCtor && a.Variants[i].CtorDef == cid {
			return i
		}
	}
	base.Bugf("ty: constructor %v not found in %v", cid, a.Did)
	return 0
}

// VariantWithId returns the variant with def vid.
func (a *AdtDef) VariantWithId(vid base.DefId) *VariantDef {
	return &a.Variants[a.VariantIndexWithId(vid)]
}

// AllFields returns every field of every variant, in order.
func (a *AdtDef) AllFields() []*FieldDef {
	var out []*FieldDef
	for i := range a.Variants {
		for j := range a.Variants[i].Fields {
			out = append(out, &a.Variants[i].Fields[j])
		}
	}
	return out
}

// IsEmptyEnum reports an enum without variants.
func (a *AdtDef) IsEmptyEnum() bool { return a.IsEnum() && len(a.Variants) == 0 }

// Discr is a discriminant value with its integer type (rustc util::Discr).
// Val holds the bits zero-extended from the type's width.
type Discr struct {
	Val base.Uint128
	Ty  *Ty
}

func intBits(t *Ty) (bits uint, signed bool) {
	switch t.kind {
	case Int:
		return t.IntTy().BitWidth(), true
	case Uint:
		return t.UintTy().BitWidth(), false
	}
	base.Bugf("ty: discriminant of non-integer type %v", t)
	return
}

// InitialDiscr returns the discriminant of the first variant when it is not
// explicit (zero of type t).
func InitialDiscr(t *Ty) Discr { return Discr{Ty: t} }

// CheckedAdd returns d+n in d's type, and whether it overflowed (rustc
// Discr::checked_add, returning the wrapped value on overflow).
func (d Discr) CheckedAdd(n uint64) (Discr, bool) {
	bits, signed := intBits(d.Ty)
	add := base.U128From64(n)
	sum := d.Val.Add(add).Truncate(bits)
	var over bool
	if signed {
		max := base.Uint128{}.Not().Shr(129 - bits) // 2^(bits-1)-1
		over = d.Val.SignExtend(bits).CmpSigned(max.Sub(add)) > 0
	} else {
		max := base.Uint128{}.Not().Shr(128 - bits)
		over = add.Cmp(max) > 0 || d.Val.Cmp(max.Sub(add)) > 0
	}
	return Discr{Val: sum, Ty: d.Ty}, over
}

// Wrap returns d.Val truncated to d's type, sign-extended to 128 bits for
// signed types (the canonical base.Uint128 form).
func (d Discr) Wrap() base.Uint128 {
	bits, signed := intBits(d.Ty)
	if signed {
		return d.Val.SignExtend(bits)
	}
	return d.Val.Truncate(bits)
}

// Discriminants returns the discriminant of every variant of an enum (rustc
// AdtDef::discriminants). explicit evaluates an explicit discriminant
// constant, returning its bits.
func (a *AdtDef) Discriminants(explicit func(def base.DefId) base.Uint128) []Discr {
	if !a.IsEnum() {
		base.Bugf("ty: Discriminants of non-enum %v", a.Did)
	}
	t := a.Repr.DiscrType().ToTy()
	bits, _ := intBits(t)
	out := make([]Discr, len(a.Variants))
	initial := InitialDiscr(t)
	var prev Discr
	hasPrev := false
	for i := range a.Variants {
		var d Discr
		if hasPrev {
			d, _ = prev.CheckedAdd(1)
		} else {
			d = initial
		}
		if a.Variants[i].Discr.Kind == DiscrExplicit {
			d = Discr{Val: explicit(a.Variants[i].Discr.Def).Truncate(bits), Ty: t}
		}
		out[i] = d
		prev, hasPrev = d, true
	}
	return out
}
