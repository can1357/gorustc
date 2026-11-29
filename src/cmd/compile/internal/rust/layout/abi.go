// Package layout holds the data model of type layouts and call ABIs (a port
// of rustc_abi plus the ABI data types of rustc_target::callconv) together
// with the target-independent layout algorithms (rustc_abi::layout's
// LayoutCalculator) and the x86-64 argument classifiers. It does not import
// middle: the query providers that compute the layout of a ty.Ty live in
// package layout/compute, and the query declarations in middle/q_layout.go.
//
// The only target is x86_64-unknown-linux-gnu; its data layout is the
// constant [DL].
package layout

import (
	"fmt"
	"math/bits"

	"cmd/compile/internal/rust/base"
)

// Size is a size or offset in bytes (rustc_abi::Size).
type Size uint64

// SizeFromBits returns the size of bits rounded up to whole bytes.
func SizeFromBits(b uint64) Size { return Size((b + 7) / 8) }

// Bytes returns the size in bytes.
func (s Size) Bytes() uint64 { return uint64(s) }

// Bits returns the size in bits.
func (s Size) Bits() uint64 { return uint64(s) * 8 }

// AlignTo rounds s up to a multiple of a.
func (s Size) AlignTo(a Align) Size {
	m := a.Bytes() - 1
	return Size((uint64(s) + m) &^ m)
}

// IsAligned reports whether s is a multiple of a.
func (s Size) IsAligned(a Align) bool { return uint64(s)&(a.Bytes()-1) == 0 }

// CheckedAdd returns s+o, failing when the result reaches the object size
// bound.
func (s Size) CheckedAdd(o Size) (Size, bool) {
	r := uint64(s) + uint64(o)
	if r < uint64(s) || r >= DL.ObjSizeBound {
		return 0, false
	}
	return Size(r), true
}

// CheckedMul returns s*n, failing when the result reaches the object size
// bound.
func (s Size) CheckedMul(n uint64) (Size, bool) {
	hi, lo := bits.Mul64(uint64(s), n)
	if hi != 0 || lo >= DL.ObjSizeBound {
		return 0, false
	}
	return Size(lo), true
}

// UnsignedIntMax returns the largest unsigned value of this width.
func (s Size) UnsignedIntMax() base.Uint128 {
	return base.Uint128{}.Not().Shr(uint(128 - s.Bits()))
}

// SignedIntMin returns the smallest signed value of this width,
// sign-extended to 128 bits.
func (s Size) SignedIntMin() base.Uint128 {
	return base.Uint128{Lo: 1}.Shl(uint(s.Bits() - 1)).SignExtend(uint(s.Bits()))
}

// SignedIntMax returns the largest signed value of this width.
func (s Size) SignedIntMax() base.Uint128 {
	return base.Uint128{}.Not().Shr(uint(129 - s.Bits()))
}

// Truncate keeps the low s.Bits() bits of v.
func (s Size) Truncate(v base.Uint128) base.Uint128 {
	if s == 0 {
		return base.Uint128{}
	}
	return v.Truncate(uint(s.Bits()))
}

// SignExtend sign-extends the low s.Bits() bits of v to 128 bits.
func (s Size) SignExtend(v base.Uint128) base.Uint128 {
	if s == 0 {
		return base.Uint128{}
	}
	return v.SignExtend(uint(s.Bits()))
}

func (s Size) String() string { return fmt.Sprintf("Size(%d bytes)", uint64(s)) }

// Align is a power-of-two alignment, stored as its log2 (rustc_abi::Align).
type Align uint8

// Common alignments.
const (
	Align1  Align = 0
	Align2  Align = 1
	Align4  Align = 2
	Align8  Align = 3
	Align16 Align = 4
	// AlignMax is LLVM's (and therefore rustc's) maximal alignment 2^29.
	AlignMax Align = 29
)

// AlignFromBytes returns the alignment of n bytes (0 counts as 1); n must
// be a power of two not above AlignMax.
func AlignFromBytes(n uint64) (Align, bool) {
	if n == 0 {
		return Align1, true
	}
	tz := bits.TrailingZeros64(n)
	if n != 1<<tz || tz > int(AlignMax) {
		return 0, false
	}
	return Align(tz), true
}

// MustAlign is AlignFromBytes for values known to be valid.
func MustAlign(n uint64) Align {
	a, ok := AlignFromBytes(n)
	if !ok {
		base.Bugf("layout: invalid alignment %d", n)
	}
	return a
}

// Bytes returns the alignment in bytes.
func (a Align) Bytes() uint64 { return 1 << a }

// Bits returns the alignment in bits.
func (a Align) Bits() uint64 { return a.Bytes() * 8 }

// MaxAlignedFactor returns the largest power of two dividing s (rustc
// Align::max_aligned_factor).
func MaxAlignedFactor(s Size) Align { return Align(bits.TrailingZeros64(uint64(s))) }

// RestrictForOffset reduces a to a factor of the offset s.
func (a Align) RestrictForOffset(s Size) Align { return min(a, MaxAlignedFactor(s)) }

func (a Align) String() string { return fmt.Sprintf("Align(%d bytes)", a.Bytes()) }

// TargetDataLayout is the data layout of the target (the parts of rustc's
// TargetDataLayout the frontend uses).
type TargetDataLayout struct {
	I1Align, I8Align, I16Align, I32Align, I64Align, I128Align Align
	F16Align, F32Align, F64Align, F128Align                   Align
	AggregateAlign                                            Align
	PointerSize                                               Size
	PointerAlign                                              Align
	// CEnumMinSize is the minimum tag integer of a repr(C) enum.
	CEnumMinSize Integer
	// ObjSizeBound is the exclusive upper bound on object sizes.
	ObjSizeBound uint64
}

// DL is the data layout of x86_64-unknown-linux-gnu
// ("e-m:e-p270:32:32-p271:32:32-p272:64:64-i64:64-i128:128-f80:128-n8:16:32:64-S128").
var DL = TargetDataLayout{
	I1Align: Align1, I8Align: Align1, I16Align: Align2, I32Align: Align4, I64Align: Align8, I128Align: Align16,
	F16Align: Align2, F32Align: Align4, F64Align: Align8, F128Align: Align16,
	AggregateAlign: Align1,
	PointerSize:    8,
	PointerAlign:   Align8,
	CEnumMinSize:   I32,
	ObjSizeBound:   1 << 61,
}

// PtrSizedInteger returns the pointer-sized integer.
func (dl *TargetDataLayout) PtrSizedInteger() Integer { return I64 }

// RustVectorAlign returns the alignment of a vector of the given size
// (rustc rust_vector_align; the default vector alignments 64:64 and
// 128:128 apply, others round up to a power of two).
func (dl *TargetDataLayout) RustVectorAlign(s Size) Align {
	switch s {
	case 8:
		return Align8
	case 16:
		return Align16
	}
	n := uint64(1)
	for n < uint64(s) {
		n <<= 1
	}
	return MustAlign(n)
}

// Integer is an integer size (rustc_abi::Integer).
type Integer uint8

// The integer sizes.
const (
	I8 Integer = iota
	I16
	I32
	I64
	I128
)

// Size returns the size of the integer.
func (i Integer) Size() Size { return Size(1) << i }

// Align returns the ABI alignment of the integer.
func (i Integer) Align() Align {
	return [...]Align{DL.I8Align, DL.I16Align, DL.I32Align, DL.I64Align, DL.I128Align}[i]
}

// IntTyStr returns "i8" etc.
func (i Integer) IntTyStr() string { return [...]string{"i8", "i16", "i32", "i64", "i128"}[i] }

// UintTyStr returns "u8" etc.
func (i Integer) UintTyStr() string { return [...]string{"u8", "u16", "u32", "u64", "u128"}[i] }

// FitSigned returns the smallest integer holding the signed value x
// (sign-extended 128-bit).
func FitSigned(x base.Uint128) Integer {
	for i := I8; i < I128; i++ {
		s := i.Size()
		if x.CmpSigned(s.SignedIntMin()) >= 0 && x.CmpSigned(s.SignedIntMax()) <= 0 {
			return i
		}
	}
	return I128
}

// FitUnsigned returns the smallest integer holding the unsigned value x.
func FitUnsigned(x base.Uint128) Integer {
	for i := I8; i < I128; i++ {
		if x.Cmp(i.Size().UnsignedIntMax()) <= 0 {
			return i
		}
	}
	return I128
}

// IntegerForAlign returns the smallest integer with exactly the wanted
// alignment and that size (rustc Integer::for_align).
func IntegerForAlign(wanted Align) (Integer, bool) {
	for i := I8; i <= I128; i++ {
		if wanted == i.Align() && wanted.Bytes() == i.Size().Bytes() {
			return i, true
		}
	}
	return 0, false
}

// ApproximateAlign returns the largest integer (up to I64) with the
// alignment or less (rustc Integer::approximate_align).
func ApproximateAlign(wanted Align) Integer {
	for _, c := range []Integer{I64, I32, I16} {
		if wanted >= c.Align() && wanted.Bytes() >= c.Size().Bytes() {
			return c
		}
	}
	return I8
}

// IntegerFromSize returns the integer of the given size.
func IntegerFromSize(s Size) (Integer, bool) {
	switch s {
	case 1:
		return I8, true
	case 2:
		return I16, true
	case 4:
		return I32, true
	case 8:
		return I64, true
	case 16:
		return I128, true
	}
	return 0, false
}

// Float is a floating-point format (rustc_abi::Float).
type Float uint8

// The float formats.
const (
	F16 Float = iota
	F32
	F64
	F128
)

// Size returns the size of the float.
func (f Float) Size() Size { return [...]Size{2, 4, 8, 16}[f] }

// Align returns the ABI alignment of the float.
func (f Float) Align() Align {
	return [...]Align{DL.F16Align, DL.F32Align, DL.F64Align, DL.F128Align}[f]
}

// TyStr returns "f32" etc.
func (f Float) TyStr() string { return [...]string{"f16", "f32", "f64", "f128"}[f] }

// PrimKind is the variant of a [Primitive].
type PrimKind uint8

// The primitive kinds.
const (
	PrimInt PrimKind = iota
	PrimFloat
	PrimPointer
)

// Primitive is a scalar machine type (rustc_abi::Primitive). Pointers are
// all in address space 0. It is comparable.
type Primitive struct {
	Kind   PrimKind
	Int    Integer // PrimInt
	Signed bool    // PrimInt
	Float  Float   // PrimFloat
}

// IntPrim returns the integer primitive.
func IntPrim(i Integer, signed bool) Primitive {
	return Primitive{Kind: PrimInt, Int: i, Signed: signed}
}

// FloatPrim returns the float primitive.
func FloatPrim(f Float) Primitive { return Primitive{Kind: PrimFloat, Float: f} }

// PointerPrim is the pointer primitive.
var PointerPrim = Primitive{Kind: PrimPointer}

// Size returns the size of the primitive.
func (p Primitive) Size() Size {
	switch p.Kind {
	case PrimInt:
		return p.Int.Size()
	case PrimFloat:
		return p.Float.Size()
	}
	return DL.PointerSize
}

// DefaultAlign returns the platform ABI alignment of the primitive.
func (p Primitive) DefaultAlign() Align {
	switch p.Kind {
	case PrimInt:
		return p.Int.Align()
	case PrimFloat:
		return p.Float.Align()
	}
	return DL.PointerAlign
}

func (p Primitive) String() string {
	switch p.Kind {
	case PrimInt:
		if p.Signed {
			return p.Int.IntTyStr()
		}
		return p.Int.UintTyStr()
	case PrimFloat:
		return p.Float.TyStr()
	}
	return "pointer"
}

// WrappingRange is an inclusive wrap-around range of valid values: if
// Start > End it is Start..=MAX followed by 0..=End (rustc WrappingRange).
type WrappingRange struct {
	Start, End base.Uint128
}

// FullRange returns 0..=max for the size.
func FullRange(s Size) WrappingRange { return WrappingRange{End: s.UnsignedIntMax()} }

// Contains reports whether v is in the range.
func (r WrappingRange) Contains(v base.Uint128) bool {
	if r.Start.Cmp(r.End) <= 0 {
		return r.Start.Cmp(v) <= 0 && v.Cmp(r.End) <= 0
	}
	return r.Start.Cmp(v) <= 0 || v.Cmp(r.End) <= 0
}

// ContainsRange reports whether every value of o is in r, values being
// s wide.
func (r WrappingRange) ContainsRange(o WrappingRange, s Size) bool {
	if r.IsFullFor(s) {
		return true
	}
	delta := r.Start
	max := s.Truncate(r.End.Sub(delta))
	os := s.Truncate(o.Start.Sub(delta))
	oe := s.Truncate(o.End.Sub(delta))
	return os.Cmp(oe) <= 0 && oe.Cmp(max) <= 0
}

func (r WrappingRange) width(s Size) base.Uint128 { return s.Truncate(r.End.Sub(r.Start)) }

// IsFullFor reports whether the range covers every value of the size.
func (r WrappingRange) IsFullFor(s Size) bool {
	return r.Start == r.End.Add(base.Uint128{Lo: 1}).And(s.UnsignedIntMax())
}

// NoUnsignedWraparound reports (no wraparound, ok); ok is false for a full
// range.
func (r WrappingRange) NoUnsignedWraparound(s Size) (bool, bool) {
	if r.IsFullFor(s) {
		return false, false
	}
	return r.Start.Cmp(r.End) <= 0, true
}

// NoSignedWraparound reports (no wraparound as signed values, ok); ok is
// false for a full range.
func (r WrappingRange) NoSignedWraparound(s Size) (bool, bool) {
	if r.IsFullFor(s) {
		return false, false
	}
	return s.SignExtend(r.Start).CmpSigned(s.SignExtend(r.End)) <= 0, true
}

// SmallestRangeContaining returns the smallest wrapping range containing
// all values (rustc smallest_range_containing); ok is false when values is
// empty.
func SmallestRangeContaining(values []base.Uint128, s Size) (WrappingRange, bool) {
	if len(values) == 0 {
		return WrappingRange{}, false
	}
	mn, mx := values[0], values[0]
	for _, v := range values[1:] {
		if v.Cmp(mn) < 0 {
			mn = v
		}
		if v.Cmp(mx) > 0 {
			mx = v
		}
	}
	obvious := WrappingRange{Start: mn, End: mx}
	half := base.Uint128{Lo: 1}.Shl(uint(s.Bits() - 1))
	if mx.Sub(mn).Cmp(half) <= 0 {
		return obvious, true
	}
	sorted := append([]base.Uint128(nil), values...)
	sortU128(sorted)
	best, bw := obvious, obvious.width(s)
	for i := 0; i+1 < len(sorted); i++ {
		end, start := sorted[i], sorted[i+1]
		if start == end {
			continue
		}
		r := WrappingRange{Start: start, End: end}
		if w := r.width(s); w.Cmp(bw) < 0 {
			best, bw = r, w
		}
	}
	return best, true
}

func sortU128(v []base.Uint128) {
	// insertion sort is fine for discriminant lists of realistic size;
	// use a simple merge-free heap sort for large inputs.
	for i := 1; i < len(v); i++ {
		x := v[i]
		j := i - 1
		for j >= 0 && v[j].Cmp(x) > 0 {
			v[j+1] = v[j]
			j--
		}
		v[j+1] = x
	}
}

func (r WrappingRange) String() string {
	if r.Start.Cmp(r.End) > 0 {
		return fmt.Sprintf("(..=%s) | (%s..)", r.End, r.Start)
	}
	return fmt.Sprintf("%s..=%s", r.Start, r.End)
}

// Scalar is one scalar component of a type: a primitive with a valid
// range, or (Union) a primitive that may be uninitialized and has no niche
// (rustc_abi::Scalar).
type Scalar struct {
	Value Primitive
	// Union: the scalar may be uninit and ValidRange is meaningless.
	Union      bool
	ValidRange WrappingRange
}

// InitScalar returns an initialized scalar.
func InitScalar(p Primitive, r WrappingRange) Scalar { return Scalar{Value: p, ValidRange: r} }

// UnitScalar returns an initialized scalar with the full valid range.
func UnitScalar(p Primitive) Scalar { return Scalar{Value: p, ValidRange: FullRange(p.Size())} }

// IsBool reports a u8 with valid range 0..=1.
func (s Scalar) IsBool() bool {
	return !s.Union && s.Value == IntPrim(I8, false) && s.ValidRange == WrappingRange{End: base.Uint128{Lo: 1}}
}

// Primitive returns the primitive of the scalar.
func (s Scalar) Primitive() Primitive { return s.Value }

// Size returns the size of the scalar.
func (s Scalar) Size() Size { return s.Value.Size() }

// DefaultAlign returns the platform alignment of the primitive.
func (s Scalar) DefaultAlign() Align { return s.Value.DefaultAlign() }

// ToUnion returns the union form of s.
func (s Scalar) ToUnion() Scalar { return Scalar{Value: s.Value, Union: true} }

// Range returns the valid range (full for unions).
func (s Scalar) Range() WrappingRange {
	if s.Union {
		return FullRange(s.Value.Size())
	}
	return s.ValidRange
}

// IsAlwaysValid reports whether every bit pattern is valid.
func (s Scalar) IsAlwaysValid() bool { return s.Union || s.ValidRange.IsFullFor(s.Size()) }

// IsUninitValid reports whether the scalar may be uninit.
func (s Scalar) IsUninitValid() bool { return s.Union }

// IsSigned reports a signed integer scalar.
func (s Scalar) IsSigned() bool { return s.Value.Kind == PrimInt && s.Value.Signed }

func (s Scalar) String() string {
	if s.Union {
		return "union " + s.Value.String()
	}
	if s.ValidRange == FullRange(s.Size()) {
		return s.Value.String() + " is .."
	}
	if s.IsSigned() {
		sz := s.Size()
		st, en := sz.SignExtend(s.ValidRange.Start), sz.SignExtend(s.ValidRange.End)
		if st.CmpSigned(en) > 0 {
			return fmt.Sprintf("%s is (..=%s) | (%s..)", s.Value, signedStr(en), signedStr(st))
		}
		return fmt.Sprintf("%s is %s..=%s", s.Value, signedStr(st), signedStr(en))
	}
	return fmt.Sprintf("%s is %s", s.Value, s.ValidRange)
}

func signedStr(v base.Uint128) string { return v.BigSigned().String() }

// Niche is a range of invalid values of a scalar at an offset.
type Niche struct {
	Offset     Size
	Value      Primitive
	ValidRange WrappingRange
}

// NicheFromScalar returns the niche of an initialized scalar with invalid
// values.
func NicheFromScalar(offset Size, s Scalar) (Niche, bool) {
	if s.Union {
		return Niche{}, false
	}
	n := Niche{Offset: offset, Value: s.Value, ValidRange: s.ValidRange}
	if n.Available().IsZero() {
		return Niche{}, false
	}
	return n, true
}

// Available returns the number of invalid values.
func (n Niche) Available() base.Uint128 {
	max := n.Value.Size().UnsignedIntMax()
	v := n.ValidRange
	return v.Start.Sub(v.End.Add(base.Uint128{Lo: 1})).And(max)
}

// Reserve reserves count invalid values, returning the first reserved
// value and the scalar with the extended valid range (rustc
// Niche::reserve).
func (n Niche) Reserve(count base.Uint128) (base.Uint128, Scalar, bool) {
	if count.IsZero() {
		base.Bugf("layout: Niche.Reserve(0)")
	}
	size := n.Value.Size()
	max := size.UnsignedIntMax()
	v := n.ValidRange
	one := base.Uint128{Lo: 1}
	available := v.Start.Sub(v.End).Sub(one).And(max)
	if count.Cmp(available) > 0 {
		return base.Uint128{}, Scalar{}, false
	}
	moveStart := func() (base.Uint128, Scalar, bool) {
		start := v.Start.Sub(count).And(max)
		return start, InitScalar(n.Value, WrappingRange{Start: start, End: v.End}), true
	}
	moveEnd := func() (base.Uint128, Scalar, bool) {
		start := v.End.Add(one).And(max)
		end := v.End.Add(count).And(max)
		return start, InitScalar(n.Value, WrappingRange{Start: v.Start, End: end}), true
	}
	distanceEndZero := max.Sub(v.End)
	if count == one && v != (WrappingRange{End: one}) {
		up := absSigned(size.SignExtend(v.End.Add(one)))
		down := absSigned(size.SignExtend(v.Start.Sub(one)))
		if down.Cmp(up) <= 0 {
			return moveStart()
		}
		return moveEnd()
	}
	if v.Start.Cmp(v.End) > 0 {
		return moveEnd()
	}
	if v.Start.Cmp(distanceEndZero) <= 0 {
		if count.Cmp(v.Start) <= 0 {
			return moveStart()
		}
		return moveEnd()
	}
	end := v.End.Add(count).And(max)
	overshotZero := !end.IsZero() && end.Cmp(v.End) <= 0
	if overshotZero {
		return moveStart()
	}
	return moveEnd()
}

// absSigned returns |v| for a sign-extended 128-bit value, as unsigned.
func absSigned(v base.Uint128) base.Uint128 {
	if v.Hi>>63 != 0 {
		return v.Neg()
	}
	return v
}

// ReprKind is the variant of a [BackendRepr].
type ReprKind uint8

// The backend representations.
const (
	ReprScalar ReprKind = iota
	ReprScalarPair
	ReprSimdVector
	ReprMemory
)

// BackendRepr is how values of a type are represented to the backend
// (rustc_abi::BackendRepr). It is comparable.
type BackendRepr struct {
	Kind ReprKind
	// A is the scalar (Scalar), the first scalar (ScalarPair) or the
	// element (SimdVector).
	A Scalar
	// B is the second scalar of a ScalarPair, at BOffset.
	B       Scalar
	BOffset Size
	// Count is the lane count of a SimdVector.
	Count uint64
	// Sized: for Memory, whether the size is exact.
	Sized bool
}

// ScalarRepr returns BackendRepr::Scalar.
func ScalarRepr(s Scalar) BackendRepr { return BackendRepr{Kind: ReprScalar, A: s} }

// PairRepr returns BackendRepr::ScalarPair.
func PairRepr(a, b Scalar, bOff Size) BackendRepr {
	return BackendRepr{Kind: ReprScalarPair, A: a, B: b, BOffset: bOff}
}

// MemoryRepr returns BackendRepr::Memory.
func MemoryRepr(sized bool) BackendRepr { return BackendRepr{Kind: ReprMemory, Sized: sized} }

// IsUnsized reports Memory{sized: false}.
func (r BackendRepr) IsUnsized() bool { return r.Kind == ReprMemory && !r.Sized }

// IsSized reports !IsUnsized.
func (r BackendRepr) IsSized() bool { return !r.IsUnsized() }

// IsScalar reports Scalar.
func (r BackendRepr) IsScalar() bool { return r.Kind == ReprScalar }

// IsScalarOrSimd reports Scalar or SimdVector.
func (r BackendRepr) IsScalarOrSimd() bool { return r.Kind == ReprScalar || r.Kind == ReprSimdVector }

// IsBool reports a bool scalar.
func (r BackendRepr) IsBool() bool { return r.Kind == ReprScalar && r.A.IsBool() }

// IsSigned reports whether a Scalar repr is a signed integer.
func (r BackendRepr) IsSigned() bool {
	if r.Kind != ReprScalar {
		base.Bugf("layout: IsSigned on non-scalar repr %v", r)
	}
	return r.A.IsSigned()
}

// ScalarPlatformAlign returns the psABI alignment of a Scalar or
// ScalarPair.
func (r BackendRepr) ScalarPlatformAlign() (Align, bool) {
	switch r.Kind {
	case ReprScalar:
		return r.A.DefaultAlign(), true
	case ReprScalarPair:
		return max(r.A.DefaultAlign(), r.B.DefaultAlign()), true
	}
	return 0, false
}

// ScalarSize returns the psABI size of a Scalar or ScalarPair.
func (r BackendRepr) ScalarSize() (Size, bool) {
	switch r.Kind {
	case ReprScalar:
		return r.A.Size(), true
	case ReprScalarPair:
		a, _ := r.ScalarPlatformAlign()
		return (r.BOffset + r.B.Size()).AlignTo(a), true
	}
	return 0, false
}

// ToUnion discards validity information.
func (r BackendRepr) ToUnion() BackendRepr {
	switch r.Kind {
	case ReprScalar, ReprSimdVector:
		r.A = r.A.ToUnion()
	case ReprScalarPair:
		r.A, r.B = r.A.ToUnion(), r.B.ToUnion()
	case ReprMemory:
		return MemoryRepr(true)
	}
	return r
}

// EqUpToValidity compares two reprs ignoring valid ranges.
func (r BackendRepr) EqUpToValidity(o BackendRepr) bool {
	if r.Kind != o.Kind {
		return false
	}
	switch r.Kind {
	case ReprScalar:
		return r.A.Value == o.A.Value
	case ReprSimdVector:
		return r.A.Value == o.A.Value && r.Count == o.Count
	case ReprScalarPair:
		return r.A.Value == o.A.Value && r.B.Value == o.B.Value && r.BOffset == o.BOffset
	}
	return r == o
}

func (r BackendRepr) String() string {
	switch r.Kind {
	case ReprScalar:
		return fmt.Sprintf("Scalar(%v)", r.A)
	case ReprScalarPair:
		return fmt.Sprintf("ScalarPair(%v, %v)", r.A, r.B)
	case ReprSimdVector:
		return fmt.Sprintf("SimdVector { element: %v, count: %d }", r.A, r.Count)
	}
	return fmt.Sprintf("Memory { sized: %v }", r.Sized)
}

// FieldsKind is the variant of a [FieldsShape].
type FieldsKind uint8

// The field shapes.
const (
	FieldsPrimitive FieldsKind = iota
	FieldsUnion
	FieldsArray
	FieldsArbitrary
)

// FieldsShape describes where the fields of a layout are (rustc
// FieldsShape).
type FieldsShape struct {
	Kind FieldsKind
	// Count is the field count of a Union or Array.
	Count uint64
	// Stride is the element stride of an Array.
	Stride Size
	// Offsets are the field offsets of an Arbitrary shape in source
	// order; InMemoryOrder maps memory order to source index.
	Offsets       []Size
	InMemoryOrder []uint32
}

// FieldCount returns the number of fields.
func (f *FieldsShape) FieldCount() int {
	switch f.Kind {
	case FieldsPrimitive:
		return 0
	case FieldsUnion, FieldsArray:
		return int(f.Count)
	}
	return len(f.Offsets)
}

// Offset returns the offset of field i.
func (f *FieldsShape) Offset(i int) Size {
	switch f.Kind {
	case FieldsPrimitive:
		base.Bugf("layout: FieldsShape.Offset of a primitive")
	case FieldsUnion:
		if uint64(i) >= f.Count {
			base.Bugf("layout: field %d of union with %d fields", i, f.Count)
		}
		return 0
	case FieldsArray:
		if uint64(i) >= f.Count {
			base.Bugf("layout: field %d of array with %d fields", i, f.Count)
		}
		return f.Stride * Size(i)
	}
	return f.Offsets[i]
}

// IndexByIncreasingOffset returns the source indices of the fields by
// increasing offset; a primitive yields one pseudo-field.
func (f *FieldsShape) IndexByIncreasingOffset() []int {
	n := f.FieldCount()
	if f.Kind == FieldsPrimitive {
		n = 1
	}
	out := make([]int, n)
	for i := range out {
		if f.Kind == FieldsArbitrary {
			out[i] = int(f.InMemoryOrder[i])
		} else {
			out[i] = i
		}
	}
	return out
}

// VariantsKind is the variant of [Variants].
type VariantsKind uint8

// The variant shapes.
const (
	// VariantsEmpty: no valid variants (uninhabited).
	VariantsEmpty VariantsKind = iota
	// VariantsSingle: one valid variant, Index.
	VariantsSingle
	// VariantsMultiple: several variants with a tag.
	VariantsMultiple
)

// TagEncodingKind distinguishes direct and niche tags.
type TagEncodingKind uint8

// The tag encodings.
const (
	// TagDirect: the tag stores the discriminant (possibly narrower).
	TagDirect TagEncodingKind = iota
	// TagNiche: invalid values of a field encode the variants other
	// than UntaggedVariant: variant i in NicheVariants has tag
	// (i - NicheVariantsStart).wrapping_add(NicheStart).
	TagNiche
)

// TagEncoding is how a multi-variant layout encodes its discriminant.
type TagEncoding struct {
	Kind            TagEncodingKind
	UntaggedVariant int
	// NicheVariantsStart..=NicheVariantsEnd.
	NicheVariantsStart, NicheVariantsEnd int
	// NicheStart is in bounds of the tag's type, zero-extended.
	NicheStart base.Uint128
}

// VariantLayout is the per-variant part of a multi-variant layout (rustc
// VariantLayout).
type VariantLayout struct {
	Size          Size
	BackendRepr   BackendRepr
	FieldOffsets  []Size
	InMemoryOrder []uint32
	LargestNiche  *Niche
	Uninhabited   bool
}

// HasFields reports whether the variant has fields.
func (v *VariantLayout) HasFields() bool { return len(v.FieldOffsets) > 0 }

// Variants describes the variants of a layout.
type Variants struct {
	Kind VariantsKind
	// Index is the valid variant of a Single layout.
	Index int
	// Tag, TagEncoding, TagField and List describe a Multiple layout.
	Tag         Scalar
	TagEncoding TagEncoding
	TagField    int
	List        []VariantLayout
}

// LayoutData is the layout of a type (rustc LayoutData). Values are
// immutable once returned by a query.
type LayoutData struct {
	Fields      FieldsShape
	Variants    Variants
	BackendRepr BackendRepr
	// LargestNiche is the leaf scalar with the most invalid values, or
	// nil.
	LargestNiche *Niche
	Uninhabited  bool
	Align        Align
	Size         Size
	// MaxReprAlign is the largest repr(align) on the type or a field
	// (HasMaxReprAlign false when none).
	MaxReprAlign    Align
	HasMaxReprAlign bool
	// UnadjustedAbiAlign is the alignment ignoring repr(align).
	UnadjustedAbiAlign Align
	// ReprC: repr(C), or a transparent wrapper of / array of such.
	ReprC bool
}

// IsAggregate reports ScalarPair or Memory.
func (l *LayoutData) IsAggregate() bool {
	return l.BackendRepr.Kind == ReprScalarPair || l.BackendRepr.Kind == ReprMemory
}

// IsUninhabited reports whether the type is uninhabited.
func (l *LayoutData) IsUninhabited() bool { return l.Uninhabited }

// IsVariantUninhabited reports whether variant v is uninhabited.
func (l *LayoutData) IsVariantUninhabited(v int) bool {
	switch l.Variants.Kind {
	case VariantsEmpty:
		return true
	case VariantsSingle:
		return v != l.Variants.Index || l.Uninhabited
	}
	if v < 0 || v >= len(l.Variants.List) {
		return true
	}
	return l.Variants.List[v].Uninhabited
}

// IsUnsized reports an unsized layout.
func (l *LayoutData) IsUnsized() bool { return l.BackendRepr.IsUnsized() }

// IsSized reports a sized layout.
func (l *LayoutData) IsSized() bool { return l.BackendRepr.IsSized() }

// Is1ZST reports a sized layout of size 0 and alignment 1.
func (l *LayoutData) Is1ZST() bool { return l.IsSized() && l.Size == 0 && l.Align == Align1 }

// IsZST reports a sized Memory layout of size 0.
func (l *LayoutData) IsZST() bool {
	return l.BackendRepr.Kind == ReprMemory && l.BackendRepr.Sized && l.Size == 0
}

// IsSSAStandalone reports whether values are fully represented by SSA
// values.
func (l *LayoutData) IsSSAStandalone() bool {
	if l.BackendRepr.Kind == ReprMemory {
		return l.IsZST()
	}
	return true
}

// EqAbi reports whether two layouts are the same for call ABIs.
func (l *LayoutData) EqAbi(o *LayoutData) bool {
	return l.Size == o.Size && l.Align == o.Align && l.BackendRepr.EqUpToValidity(o.BackendRepr) &&
		l.BackendRepr.IsBool() == o.BackendRepr.IsBool()
}

func maxReprAlign(a Align, ha bool, b Align, hb bool) (Align, bool) {
	switch {
	case ha && hb:
		return max(a, b), true
	case ha:
		return a, true
	case hb:
		return b, true
	}
	return 0, false
}
