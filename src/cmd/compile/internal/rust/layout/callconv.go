package layout

import (
	"fmt"

	"cmd/compile/internal/rust/base"
)

// RegKind is the kind of a backend register type (rustc RegKind).
type RegKind uint8

// The register kinds.
const (
	RegInteger RegKind = iota
	RegFloat
	RegVector
)

// RegKindFromPrimitive returns Integer for ints/pointers, Float for floats.
func RegKindFromPrimitive(p Primitive) RegKind {
	if p.Kind == PrimFloat {
		return RegFloat
	}
	return RegInteger
}

// Reg is a register-sized backend type: a kind and a size (rustc Reg).
// Vector registers carry an element hint that is irrelevant for ABI.
type Reg struct {
	Kind RegKind
	Size Size
}

// Common registers.
var (
	RegI8   = Reg{RegInteger, 1}
	RegI16  = Reg{RegInteger, 2}
	RegI32  = Reg{RegInteger, 4}
	RegI64  = Reg{RegInteger, 8}
	RegI128 = Reg{RegInteger, 16}
	RegF16  = Reg{RegFloat, 2}
	RegF32  = Reg{RegFloat, 4}
	RegF64  = Reg{RegFloat, 8}
	RegF128 = Reg{RegFloat, 16}
)

// OpaqueVector returns a vector register of the size.
func OpaqueVector(s Size) Reg { return Reg{RegVector, s} }

// Align returns the alignment of the register type.
func (r Reg) Align() Align {
	switch r.Kind {
	case RegInteger:
		b := r.Size.Bits()
		switch {
		case b == 1:
			return DL.I1Align
		case b <= 8:
			return DL.I8Align
		case b <= 16:
			return DL.I16Align
		case b <= 32:
			return DL.I32Align
		case b <= 64:
			return DL.I64Align
		case b <= 128:
			return DL.I128Align
		}
	case RegFloat:
		switch r.Size.Bits() {
		case 16:
			return DL.F16Align
		case 32:
			return DL.F32Align
		case 64:
			return DL.F64Align
		case 128:
			return DL.F128Align
		}
	case RegVector:
		return DL.RustVectorAlign(r.Size)
	}
	base.Bugf("layout: unsupported register %v", r)
	return 0
}

func (r Reg) String() string {
	k := [...]string{"i", "f", "v"}[r.Kind]
	return fmt.Sprintf("%s%d", k, r.Size.Bits())
}

// Uniform is a run of registers of one kind covering Total bytes (the last
// integer register may be shorter) (rustc Uniform).
type Uniform struct {
	Unit          Reg
	Total         Size
	IsConsecutive bool
}

// UniformOf returns the uniform of one register.
func UniformOf(r Reg) Uniform { return Uniform{Unit: r, Total: r.Size} }

// CastTarget is the backend type an argument is transmuted to for
// PassMode::Cast: the Prefix registers laid out C-style, then Rest
// (rustc CastTarget).
type CastTarget struct {
	Prefix []Reg
	// RestOffset is the offset of Rest when set (offset_pair).
	RestOffset    Size
	HasRestOffset bool
	Rest          Uniform
	Attrs         ArgAttributes
}

// CastFromReg returns a cast to one register.
func CastFromReg(r Reg) *CastTarget { return &CastTarget{Rest: UniformOf(r)} }

// CastPair returns a cast to two registers.
func CastPair(a, b Reg) *CastTarget { return &CastTarget{Prefix: []Reg{a}, Rest: UniformOf(b)} }

// UnalignedSize returns the size covered by the cast registers.
func (c *CastTarget) UnalignedSize() Size {
	var prefix Size
	if c.HasRestOffset {
		prefix = c.RestOffset
	} else {
		for _, r := range c.Prefix {
			prefix += r.Size
		}
	}
	u := c.Rest.Unit.Size
	rest := u * Size((c.Rest.Total.Bytes()+u.Bytes()-1)/u.Bytes())
	return prefix + rest
}

// Size returns the aligned size of the cast type.
func (c *CastTarget) Size() Size { return c.UnalignedSize().AlignTo(c.Align()) }

// Align returns the alignment of the cast type.
func (c *CastTarget) Align() Align {
	a := max(DL.AggregateAlign, c.Rest.Unit.Align())
	for _, r := range c.Prefix {
		a = max(a, r.Align())
	}
	return a
}

func (c *CastTarget) String() string {
	s := "{"
	for _, r := range c.Prefix {
		s += r.String() + ", "
	}
	return s + fmt.Sprintf("%v x %d}", c.Rest.Unit, c.Rest.Total)
}

// ArgExtension is the integer extension an ABI requires.
type ArgExtension uint8

// The extensions.
const (
	ExtNone ArgExtension = iota
	ExtZext
	ExtSext
)

// ArgAttribute is the subset of LLVM argument attributes the ABI computes
// (rustc ArgAttribute). Only InReg and the extension affect the call ABI;
// the rest are optimization hints.
type ArgAttribute uint16

// The attributes.
const (
	AttrNoAlias         ArgAttribute = 1 << 3
	AttrNonNull         ArgAttribute = 1 << 4
	AttrReadOnly        ArgAttribute = 1 << 5
	AttrInReg           ArgAttribute = 1 << 6
	AttrNoUndef         ArgAttribute = 1 << 7
	AttrNoFree          ArgAttribute = 1 << 9
	AttrCapturesAddress ArgAttribute = 0b110
)

// ArgAttributes are the attributes of one argument (rustc ArgAttributes).
type ArgAttributes struct {
	Regular ArgAttribute
	ArgExt  ArgExtension
	// PointeeSize/PointeeAlign describe the pointee of an indirect
	// argument (HasPointeeAlign false when unknown).
	PointeeSize     Size
	PointeeAlign    Align
	HasPointeeAlign bool
}

// SetExt sets the extension mode.
func (a *ArgAttributes) SetExt(e ArgExtension) {
	if a.ArgExt != ExtNone && a.ArgExt != e {
		base.Bugf("layout: cannot set extension %d when %d is already set", e, a.ArgExt)
	}
	a.ArgExt = e
}

// EqAbi compares the ABI-relevant parts.
func (a ArgAttributes) EqAbi(o ArgAttributes) bool {
	return a.Regular&AttrInReg == o.Regular&AttrInReg && a.ArgExt == o.ArgExt
}

// PassModeKind is the variant of a [PassMode].
type PassModeKind uint8

// The pass modes.
const (
	// PassIgnore: the argument is a ZST and not passed.
	PassIgnore PassModeKind = iota
	// PassDirect: passed as one immediate (Scalar or SimdVector).
	PassDirect
	// PassPair: a ScalarPair passed as two immediates.
	PassPair
	// PassCast: transmuted to Cast (after PadI32Count dummy i32s).
	PassCast
	// PassIndirect: passed by hidden pointer; OnStack is LLVM byval.
	PassIndirect
	// PassIndirectUnsized: an unsized argument passed as a wide pointer;
	// MetaAttrs are those of the metadata.
	PassIndirectUnsized
)

// PassMode is how one argument or return value is passed (rustc PassMode).
type PassMode struct {
	Kind PassModeKind
	// Attrs: Direct, Indirect, IndirectUnsized, first of Pair.
	Attrs ArgAttributes
	// Attrs2: second of Pair; MetaAttrs of IndirectUnsized.
	Attrs2      ArgAttributes
	Cast        *CastTarget
	PadI32Count uint8
	// OnStack: Indirect passed at a fixed stack offset (byval).
	OnStack bool
}

func (m PassMode) String() string {
	switch m.Kind {
	case PassIgnore:
		return "Ignore"
	case PassDirect:
		return fmt.Sprintf("Direct(ext=%d)", m.Attrs.ArgExt)
	case PassPair:
		return fmt.Sprintf("Pair(ext=%d, ext=%d)", m.Attrs.ArgExt, m.Attrs2.ArgExt)
	case PassCast:
		return fmt.Sprintf("Cast(%v)", m.Cast)
	case PassIndirect:
		if m.OnStack {
			return "Indirect(byval)"
		}
		return "Indirect"
	}
	return "IndirectUnsized"
}

// EqAbi reports whether two pass modes are the same for call ABIs.
func (m PassMode) EqAbi(o PassMode) bool {
	if m.Kind != o.Kind {
		return false
	}
	switch m.Kind {
	case PassIgnore:
		return true
	case PassDirect:
		return m.Attrs.EqAbi(o.Attrs)
	case PassPair, PassIndirectUnsized:
		return m.Attrs.EqAbi(o.Attrs) && m.Attrs2.EqAbi(o.Attrs2)
	case PassCast:
		a, b := m.Cast, o.Cast
		if len(a.Prefix) != len(b.Prefix) || a.HasRestOffset != b.HasRestOffset || a.RestOffset != b.RestOffset || a.Rest != b.Rest || m.PadI32Count != o.PadI32Count {
			return false
		}
		for i := range a.Prefix {
			if a.Prefix[i] != b.Prefix[i] {
				return false
			}
		}
		return a.Attrs.EqAbi(b.Attrs)
	}
	return m.Attrs.EqAbi(o.Attrs) && m.OnStack == o.OnStack
}

// ArgAbi is a layout with its pass mode (rustc ArgAbi).
type ArgAbi struct {
	Layout TyAndLayout
	Mode   PassMode
}

// NewArgAbi returns the default ABI of a layout before ABI adjustment
// (rustc ArgAbi::new); scalarAttrs computes the attributes of a scalar at
// an offset.
func NewArgAbi(l TyAndLayout, scalarAttrs func(Scalar, Size) ArgAttributes) ArgAbi {
	var m PassMode
	switch {
	case l.IsZST():
		m = PassMode{Kind: PassIgnore}
	case l.BackendRepr.Kind == ReprScalar:
		m = PassMode{Kind: PassDirect, Attrs: scalarAttrs(l.BackendRepr.A, 0)}
	case l.BackendRepr.Kind == ReprScalarPair:
		m = PassMode{Kind: PassPair, Attrs: scalarAttrs(l.BackendRepr.A, 0), Attrs2: scalarAttrs(l.BackendRepr.B, l.BackendRepr.BOffset)}
	case l.BackendRepr.Kind == ReprSimdVector:
		m = PassMode{Kind: PassDirect}
	default:
		m = indirectPassMode(l)
	}
	return ArgAbi{Layout: l, Mode: m}
}

func indirectPassMode(l TyAndLayout) PassMode {
	a := ArgAttributes{Regular: AttrNoAlias | AttrCapturesAddress | AttrNonNull | AttrNoUndef | AttrNoFree,
		PointeeSize: l.Size, PointeeAlign: l.Align, HasPointeeAlign: true}
	if l.IsUnsized() {
		return PassMode{Kind: PassIndirectUnsized, Attrs: a}
	}
	return PassMode{Kind: PassIndirect, Attrs: a}
}

// MakeIndirect passes the argument by (thin or wide) pointer.
func (a *ArgAbi) MakeIndirect() {
	switch a.Mode.Kind {
	case PassDirect, PassPair:
		a.Mode = indirectPassMode(a.Layout)
	case PassIndirect:
		if a.Mode.OnStack {
			base.Bugf("layout: tried to make %v indirect", a.Mode)
		}
	case PassIndirectUnsized:
	default:
		base.Bugf("layout: tried to make %v indirect", a.Mode)
	}
}

// MakeIndirectFromIgnore passes an ignored argument indirectly.
func (a *ArgAbi) MakeIndirectFromIgnore() {
	switch a.Mode.Kind {
	case PassIgnore:
		a.Mode = indirectPassMode(a.Layout)
	case PassIndirect, PassIndirectUnsized:
	default:
		base.Bugf("layout: tried to make %v indirect (expected Ignore)", a.Mode)
	}
}

// PassByStackOffset passes a sized argument byval; byvalAlign overrides
// the slot alignment when HasAlign.
func (a *ArgAbi) PassByStackOffset(byvalAlign Align, hasAlign bool) {
	if a.Layout.IsUnsized() {
		base.Bugf("layout: byval for unsized layout")
	}
	a.MakeIndirect()
	a.Mode.OnStack = true
	if hasAlign {
		a.Mode.Attrs.PointeeAlign, a.Mode.Attrs.HasPointeeAlign = byvalAlign, true
	}
}

// ExtendIntegerWidthTo requests sign/zero extension of narrow integers
// (and bools) passed directly.
func (a *ArgAbi) ExtendIntegerWidthTo(bits uint64) {
	r := a.Layout.BackendRepr
	if r.Kind != ReprScalar || r.A.Value.Kind != PrimInt || a.Mode.Kind != PassDirect {
		return
	}
	if r.A.Value.Int.Size().Bits() < bits || r.IsBool() {
		if r.A.Value.Signed {
			a.Mode.Attrs.SetExt(ExtSext)
		} else {
			a.Mode.Attrs.SetExt(ExtZext)
		}
	}
}

// CastTo passes the argument as the cast target.
func (a *ArgAbi) CastTo(c *CastTarget) { a.Mode = PassMode{Kind: PassCast, Cast: c} }

// IsIndirect reports Indirect or IndirectUnsized.
func (a *ArgAbi) IsIndirect() bool {
	return a.Mode.Kind == PassIndirect || a.Mode.Kind == PassIndirectUnsized
}

// IsSizedIndirect reports Indirect.
func (a *ArgAbi) IsSizedIndirect() bool { return a.Mode.Kind == PassIndirect }

// IsUnsizedIndirect reports IndirectUnsized.
func (a *ArgAbi) IsUnsizedIndirect() bool { return a.Mode.Kind == PassIndirectUnsized }

// IsIgnore reports Ignore.
func (a *ArgAbi) IsIgnore() bool { return a.Mode.Kind == PassIgnore }

// EqAbi compares two argument ABIs.
func (a *ArgAbi) EqAbi(o *ArgAbi) bool {
	return a.Layout.EqAbi(o.Layout.LayoutData) && a.Mode.EqAbi(o.Mode)
}

// CanonAbi is the canonical calling convention after target mapping
// (rustc CanonAbi), restricted to what x86_64-linux supports.
type CanonAbi uint8

// The calling conventions.
const (
	CanonC CanonAbi = iota
	CanonRust
	CanonRustCold
	CanonRustPreserveNone
	CanonRustTail
	CanonX86SysV64
)

func (c CanonAbi) String() string {
	return [...]string{"C", "Rust", "RustCold", "RustPreserveNone", "RustTail", "X86(SysV64)"}[c]
}

// FnAbi describes how a function receives its arguments and returns its
// result (rustc FnAbi). Args may contain more entries than the signature
// (untupled rust-call arguments, C-variadic extra args, the
// #[track_caller] location).
type FnAbi struct {
	Args      []ArgAbi
	Ret       ArgAbi
	CVariadic bool
	// FixedCount is the number of non-variadic arguments.
	FixedCount uint32
	Conv       CanonAbi
	CanUnwind  bool
}
