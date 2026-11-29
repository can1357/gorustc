package layout

import (
	"sort"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// CalcErrorKind is the variant of a [CalcError] (rustc
// LayoutCalculatorError).
type CalcErrorKind uint8

// The calculator errors.
const (
	// CalcUnexpectedUnsized: an unsized field where a sized one is
	// required.
	CalcUnexpectedUnsized CalcErrorKind = iota
	CalcSizeOverflow
	CalcEmptyUnion
	CalcReprConflict
	CalcZeroLengthSimdType
	CalcNonPrimitiveSimdType
)

// CalcError is an error of the layout algorithms.
type CalcError struct {
	Kind CalcErrorKind
	// Field is the offending field layout (UnexpectedUnsized,
	// NonPrimitiveSimdType).
	Field *LayoutData
}

func (e *CalcError) Error() string {
	return [...]string{"an unsized type was found where a sized type was expected", "size overflow",
		"type is a union with no fields", "type has an invalid repr", "invalid simd type definition",
		"invalid simd type definition"}[e.Kind]
}

// StructKindTag is the variant of a [StructKind].
type StructKindTag uint8

// The struct kinds.
const (
	// AlwaysSized: a tuple, closure or univariant that cannot be
	// unsized.
	AlwaysSized StructKindTag = iota
	// MaybeUnsized: the last field may be unsized.
	MaybeUnsized
	// Prefixed: a prefix of PrefixSize/PrefixAlign comes first (enum
	// tag).
	Prefixed
)

// StructKind selects how univariant layouts treat their last field and
// prefix (rustc StructKind).
type StructKind struct {
	Tag         StructKindTag
	PrefixSize  Size
	PrefixAlign Align
}

// Repr is the subset of ty.ReprOptions the calculator reads, with the
// alignment values converted (rustc ReprOptions).
type Repr struct {
	Int    ty.IntegerType
	HasInt bool
	// Align/Pack are present when HasAlign/HasPack.
	Align    Align
	HasAlign bool
	Pack     Align
	HasPack  bool
	Flags    ty.ReprFlags
}

// ReprFromOptions converts ADT repr options.
func ReprFromOptions(r *ty.ReprOptions) Repr {
	out := Repr{Int: r.Int, HasInt: r.HasInt, Flags: r.Flags}
	if r.Align != 0 {
		out.Align, out.HasAlign = MustAlign(r.Align), true
	}
	if r.Pack != 0 {
		out.Pack, out.HasPack = MustAlign(r.Pack), true
	}
	return out
}

func (r *Repr) c() bool                    { return r.Flags&ty.ReprC != 0 }
func (r *Repr) transparent() bool          { return r.Flags&ty.ReprTransparent != 0 }
func (r *Repr) inhibitEnumLayoutOpt() bool { return r.c() || r.HasInt }
func (r *Repr) inhibitNewtypeAbiOptimization() bool {
	return r.Flags&(ty.ReprC|ty.ReprSimd) != 0
}
func (r *Repr) inhibitStructFieldReordering() bool {
	return r.Flags&(ty.ReprC|ty.ReprSimd|ty.ReprScalable|ty.ReprLinear) != 0 || r.HasInt
}
func (r *Repr) inhibitsUnionAbiOpt() bool { return r.c() }

// DiscrType returns the discriminant integer type (isize by default).
func (r *Repr) DiscrType() ty.IntegerType {
	if r.HasInt {
		return r.Int
	}
	return ty.IntegerType{Pointer: true, Signed: true}
}

// IntegerFromAttr returns the Integer of an IntegerType.
func IntegerFromAttr(t ty.IntegerType) Integer {
	if t.Pointer {
		return DL.PtrSizedInteger()
	}
	return Integer(t.Fixed)
}

// ScalarLayout returns the layout of a scalar (rustc LayoutData::scalar).
func ScalarLayout(s Scalar) *LayoutData {
	l := &LayoutData{
		Variants:           Variants{Kind: VariantsSingle},
		Fields:             FieldsShape{Kind: FieldsPrimitive},
		BackendRepr:        ScalarRepr(s),
		Size:               s.Size(),
		Align:              s.DefaultAlign(),
		UnadjustedAbiAlign: s.DefaultAlign(),
	}
	if n, ok := NicheFromScalar(0, s); ok {
		l.LargestNiche = &n
	}
	return l
}

// ScalarPairLayout returns the layout of a pair of scalars (rustc
// LayoutData::scalar_pair).
func ScalarPairLayout(a, b Scalar) *LayoutData {
	bAlign := b.DefaultAlign()
	align := max(a.DefaultAlign(), bAlign, DL.AggregateAlign)
	bOff := a.Size().AlignTo(bAlign)
	size := (bOff + b.Size()).AlignTo(align)
	var niche *Niche
	nb, okb := NicheFromScalar(bOff, b)
	na, oka := NicheFromScalar(0, a)
	switch {
	case okb && oka:
		// max_by_key returns the last maximum of [b, a].
		if na.Available().Cmp(nb.Available()) >= 0 {
			niche = &na
		} else {
			niche = &nb
		}
	case okb:
		niche = &nb
	case oka:
		niche = &na
	}
	return &LayoutData{
		Variants:           Variants{Kind: VariantsSingle},
		Fields:             FieldsShape{Kind: FieldsArbitrary, Offsets: []Size{0, bOff}, InMemoryOrder: []uint32{0, 1}},
		BackendRepr:        PairRepr(a, b, bOff),
		LargestNiche:       niche,
		Align:              align,
		Size:               size,
		UnadjustedAbiAlign: align,
	}
}

// UnitLayout returns the layout of a field-less type (rustc
// LayoutData::unit).
func UnitLayout(sized bool) *LayoutData {
	return &LayoutData{
		Variants:           Variants{Kind: VariantsSingle},
		Fields:             FieldsShape{Kind: FieldsArbitrary},
		BackendRepr:        MemoryRepr(sized),
		Align:              DL.I8Align,
		UnadjustedAbiAlign: DL.I8Align,
	}
}

// NeverLayout returns the layout of `!` and uninhabited enums.
func NeverLayout() *LayoutData {
	return &LayoutData{
		Variants:           Variants{Kind: VariantsEmpty},
		Fields:             FieldsShape{Kind: FieldsPrimitive},
		BackendRepr:        MemoryRepr(true),
		Uninhabited:        true,
		Align:              DL.I8Align,
		UnadjustedAbiAlign: DL.I8Align,
	}
}

// UninhabitedVariantLayout returns a dummy layout for an absent variant
// with nfields fields.
func UninhabitedVariantLayout(index, nfields int) *LayoutData {
	l := &LayoutData{
		Variants:           Variants{Kind: VariantsSingle, Index: index},
		BackendRepr:        MemoryRepr(true),
		Uninhabited:        true,
		Align:              DL.I8Align,
		UnadjustedAbiAlign: DL.I8Align,
	}
	if nfields > 0 {
		l.Fields = FieldsShape{Kind: FieldsUnion, Count: uint64(nfields)}
	} else {
		l.Fields = FieldsShape{Kind: FieldsArbitrary}
	}
	return l
}

// VariantLayoutData returns the layout of variant index of a multi-variant
// layout (rustc LayoutData::for_variant).
func VariantLayoutData(parent *LayoutData, index int) *LayoutData {
	if parent.Variants.Kind != VariantsMultiple {
		base.Bugf("layout: VariantLayoutData of non-multi-variant layout")
	}
	v := &parent.Variants.List[index]
	return &LayoutData{
		Fields:             FieldsShape{Kind: FieldsArbitrary, Offsets: v.FieldOffsets, InMemoryOrder: v.InMemoryOrder},
		Variants:           Variants{Kind: VariantsSingle, Index: index},
		BackendRepr:        v.BackendRepr,
		LargestNiche:       v.LargestNiche,
		Uninhabited:        v.Uninhabited,
		Size:               v.Size,
		Align:              parent.Align,
		MaxReprAlign:       parent.MaxReprAlign,
		HasMaxReprAlign:    parent.HasMaxReprAlign,
		UnadjustedAbiAlign: parent.UnadjustedAbiAlign,
		ReprC:              parent.ReprC,
	}
}

func variantFromLayout(l *LayoutData) VariantLayout {
	if l.Fields.Kind != FieldsArbitrary {
		base.Bugf("layout: variant fields must be Arbitrary")
	}
	return VariantLayout{
		Size: l.Size, BackendRepr: l.BackendRepr,
		FieldOffsets:  l.Fields.Offsets,
		InMemoryOrder: l.Fields.InMemoryOrder,
		LargestNiche:  l.LargestNiche, Uninhabited: l.Uninhabited,
	}
}

// absent reports a variant that is uninhabited and has only 1-ZST fields.
func absent(fields []*LayoutData) bool {
	un, all1 := false, true
	for _, f := range fields {
		if f.Uninhabited {
			un = true
		}
		if !f.Is1ZST() {
			all1 = false
		}
	}
	return un && all1
}

// ArrayLikeLayout returns the layout of [elem; count], or of a slice when
// !sized (rustc layout_of_array_like).
func ArrayLikeLayout(elem *LayoutData, count uint64, sized bool) (*LayoutData, *CalcError) {
	if !sized {
		count = 0
	}
	size, ok := elem.Size.CheckedMul(count)
	if !ok {
		return nil, &CalcError{Kind: CalcSizeOverflow}
	}
	l := &LayoutData{
		Variants:           Variants{Kind: VariantsSingle},
		Fields:             FieldsShape{Kind: FieldsArray, Stride: elem.Size, Count: count},
		BackendRepr:        MemoryRepr(sized),
		Uninhabited:        elem.Uninhabited && count != 0,
		Align:              elem.Align,
		Size:               size,
		UnadjustedAbiAlign: elem.Align,
		ReprC:              elem.ReprC,
	}
	if count != 0 {
		l.LargestNiche = elem.LargestNiche
	}
	return l, nil
}

// SimdLayout returns the layout of a repr(simd) vector of count elements
// (rustc layout_of_simd_type).
func SimdLayout(elem *LayoutData, count uint64, packed bool) (*LayoutData, *CalcError) {
	if count == 0 {
		return nil, &CalcError{Kind: CalcZeroLengthSimdType}
	}
	if elem.BackendRepr.Kind != ReprScalar {
		return nil, &CalcError{Kind: CalcNonPrimitiveSimdType, Field: elem}
	}
	size, ok := elem.Size.CheckedMul(count)
	if !ok {
		return nil, &CalcError{Kind: CalcSizeOverflow}
	}
	var repr BackendRepr
	var align Align
	if packed && count&(count-1) != 0 {
		repr, align = MemoryRepr(true), MaxAlignedFactor(size)
	} else {
		repr = BackendRepr{Kind: ReprSimdVector, A: elem.BackendRepr.A, Count: count}
		align = DL.RustVectorAlign(size)
	}
	return &LayoutData{
		Variants:           Variants{Kind: VariantsSingle},
		Fields:             FieldsShape{Kind: FieldsArbitrary, Offsets: []Size{0}, InMemoryOrder: []uint32{0}},
		BackendRepr:        repr,
		LargestNiche:       elem.LargestNiche,
		Size:               size.AlignTo(align),
		Align:              align,
		UnadjustedAbiAlign: elem.Align,
	}, nil
}

type nicheBias uint8

const (
	biasStart nicheBias = iota
	biasEnd
)

// Univariant computes the layout of a struct-like sequence of fields
// (rustc layout_of_univariant), trying an end-biased niche placement when
// it moves the niche closer to an edge.
func Univariant(fields []*LayoutData, repr *Repr, kind StructKind) (*LayoutData, *CalcError) {
	l, err := univariantBiased(fields, repr, kind, biasStart)
	if err != nil || kind.Tag == MaybeUnsized || l.LargestNiche == nil {
		return l, err
	}
	n := l.LargestNiche
	head := n.Offset.Bytes()
	nlen := n.Value.Size().Bytes()
	tail := l.Size.Bytes() - head - nlen
	if !(len(fields) > 1 && head != 0 && tail > 0) {
		return l, nil
	}
	alt, err := univariantBiased(fields, repr, kind, biasEnd)
	if err != nil || alt.LargestNiche == nil {
		base.Bugf("layout: alt layout should always work and have a niche")
	}
	altHead := alt.LargestNiche.Offset.Bytes()
	if altHead > head && altHead > tail {
		return alt, nil
	}
	return l, nil
}

func nicheAvail(l *LayoutData) base.Uint128 {
	if l.LargestNiche == nil {
		return base.Uint128{}
	}
	return l.LargestNiche.Available()
}

func univariantBiased(fields []*LayoutData, repr *Repr, kind StructKind, bias nicheBias) (*LayoutData, *CalcError) {
	align := DL.AggregateAlign
	if repr.HasPack {
		align = DL.I8Align
	}
	maxAlign, hasMax := repr.Align, repr.HasAlign
	order := make([]uint32, len(fields))
	for i := range order {
		order[i] = uint32(i)
	}
	end := len(fields)
	if kind.Tag == MaybeUnsized {
		end--
	}
	if !repr.inhibitStructFieldReordering() && len(fields) > 1 {
		optimizing := order[:end]
		excl := fields[:end]
		maxFieldAlign := uint64(1)
		var largestNicheSize base.Uint128
		for _, f := range excl {
			maxFieldAlign = max(maxFieldAlign, f.Align.Bytes())
			if a := nicheAvail(f); a.Cmp(largestNicheSize) > 0 {
				largestNicheSize = a
			}
		}
		groupKey := func(f *LayoutData) uint64 {
			if repr.HasPack {
				return min(f.Align, repr.Pack).Bytes()
			}
			a := f.Align.Bytes()
			sz := f.Size.Bytes()
			sizeAsAlign := uint64(tz64(max(a, sz)))
			if !largestNicheSize.IsZero() {
				switch {
				case bias == biasStart:
					sizeAsAlign = min(uint64(tz64(maxFieldAlign)), sizeAsAlign)
				case nicheAvail(f) == largestNicheSize:
					sizeAsAlign = uint64(tz64(a))
				}
			}
			return sizeAsAlign
		}
		type key struct {
			group uint64
			niche base.Uint128
			off   uint64
		}
		keys := make([]key, len(fields))
		for i, f := range excl {
			ns := nicheAvail(f)
			switch kind.Tag {
			case AlwaysSized, MaybeUnsized:
				k := key{group: ^groupKey(f)} // Reverse
				var off uint64
				if bias == biasStart {
					k.niche = ns.Not()
					if f.LargestNiche != nil {
						off = f.LargestNiche.Offset.Bytes()
					}
				} else {
					k.niche = ns
					if n := f.LargestNiche; n != nil {
						off = ^(f.Size.Bytes() - n.Value.Size().Bytes() - n.Offset.Bytes())
					}
				}
				k.off = off
				keys[i] = k
			case Prefixed:
				keys[i] = key{group: groupKey(f), niche: ns}
			}
		}
		sort.SliceStable(optimizing, func(a, b int) bool {
			ka, kb := keys[optimizing[a]], keys[optimizing[b]]
			if ka.group != kb.group {
				return ka.group < kb.group
			}
			if c := ka.niche.Cmp(kb.niche); c != 0 {
				return c < 0
			}
			return ka.off < kb.off
		})
	}

	var unsizedField *LayoutData
	offsets := make([]Size, len(fields))
	var offset Size
	var largestNiche *Niche
	var largestAvail base.Uint128
	if kind.Tag == Prefixed {
		pa := kind.PrefixAlign
		if repr.HasPack {
			pa = min(pa, repr.Pack)
		}
		align = max(align, pa)
		offset = kind.PrefixSize.AlignTo(pa)
	}
	for _, i := range order {
		f := fields[i]
		if unsizedField != nil {
			return nil, &CalcError{Kind: CalcUnexpectedUnsized, Field: unsizedField}
		}
		if f.IsUnsized() {
			if kind.Tag == MaybeUnsized {
				unsizedField = f
			} else {
				return nil, &CalcError{Kind: CalcUnexpectedUnsized, Field: f}
			}
		}
		fa := f.Align
		if repr.HasPack {
			fa = min(fa, repr.Pack)
		}
		offset = offset.AlignTo(fa)
		align = max(align, fa)
		maxAlign, hasMax = maxReprAlign(maxAlign, hasMax, f.MaxReprAlign, f.HasMaxReprAlign)
		offsets[i] = offset
		if f.LargestNiche != nil {
			avail := f.LargestNiche.Available()
			prefer := avail.Cmp(largestAvail) > 0
			if bias == biasEnd {
				prefer = avail.Cmp(largestAvail) >= 0
			}
			if prefer {
				largestAvail = avail
				n := *f.LargestNiche
				n.Offset += offset
				largestNiche = &n
			}
		}
		var ok bool
		if offset, ok = offset.CheckedAdd(f.Size); !ok {
			return nil, &CalcError{Kind: CalcSizeOverflow}
		}
	}
	unadjusted := align
	if repr.HasAlign {
		align = max(align, repr.Align)
	}
	size := offset.AlignTo(align)
	if size.Bytes() >= DL.ObjSizeBound {
		return nil, &CalcError{Kind: CalcSizeOverflow}
	}
	sized := unsizedField == nil
	abi := MemoryRepr(sized)
	optimizeAbi := !repr.inhibitNewtypeAbiOptimization()
	var single *LayoutData
	if sized && size > 0 {
		var nz [3]int
		cnt := 0
		for i, f := range fields {
			if !f.IsZST() {
				if cnt < 3 {
					nz[cnt] = i
				}
				cnt++
			}
		}
		switch cnt {
		case 1:
			i := nz[0]
			f := fields[i]
			single = f
			if offsets[i] == 0 && align == f.Align && size == f.Size {
				switch f.BackendRepr.Kind {
				case ReprScalar, ReprSimdVector:
					if optimizeAbi {
						abi = f.BackendRepr
					}
				case ReprScalarPair:
					abi = f.BackendRepr
				}
			}
		case 2:
			i, j := nz[0], nz[1]
			a, b := fields[i], fields[j]
			if a.BackendRepr.Kind == ReprScalar && b.BackendRepr.Kind == ReprScalar {
				sa, sb := a.BackendRepr.A, b.BackendRepr.A
				if !(offsets[i] < offsets[j]) {
					i, j = j, i
					sa, sb = sb, sa
				}
				pair := ScalarPairLayout(sa, sb)
				if offsets[i] == pair.Fields.Offsets[0] && offsets[j] == pair.Fields.Offsets[1] &&
					align == pair.Align && size == pair.Size {
					abi = pair.BackendRepr
				}
			}
		}
	}
	uninhabited := false
	reprC := repr.c()
	for _, f := range fields {
		if f.Uninhabited {
			uninhabited = true
		}
		if repr.transparent() && f.ReprC {
			reprC = true
		}
	}
	if repr.transparent() {
		if single != nil {
			unadjusted = single.UnadjustedAbiAlign
		} else {
			unadjusted = align
		}
	}
	return &LayoutData{
		Variants:           Variants{Kind: VariantsSingle},
		Fields:             FieldsShape{Kind: FieldsArbitrary, Offsets: offsets, InMemoryOrder: order},
		BackendRepr:        abi,
		LargestNiche:       largestNiche,
		Uninhabited:        uninhabited,
		Align:              align,
		Size:               size,
		MaxReprAlign:       maxAlign,
		HasMaxReprAlign:    hasMax,
		UnadjustedAbiAlign: unadjusted,
		ReprC:              reprC,
	}, nil
}

func tz64(x uint64) int {
	n := 0
	for x&1 == 0 && n < 64 {
		x >>= 1
		n++
	}
	return n
}

// UnionLayout computes the layout of a union (rustc layout_of_union).
func UnionLayout(repr *Repr, fields []*LayoutData) (*LayoutData, *CalcError) {
	align := DL.AggregateAlign
	if repr.HasPack {
		align = DL.I8Align
	}
	maxAlign, hasMax := repr.Align, repr.HasAlign
	mismatch := repr.inhibitsUnionAbiOpt()
	var common BackendRepr
	var commonAlign Align
	haveCommon := false
	var size Size
	for _, f := range fields {
		if f.IsUnsized() {
			return nil, &CalcError{Kind: CalcUnexpectedUnsized, Field: f}
		}
		align = max(align, f.Align)
		maxAlign, hasMax = maxReprAlign(maxAlign, hasMax, f.MaxReprAlign, f.HasMaxReprAlign)
		size = max(size, f.Size)
		if f.IsZST() || mismatch {
			continue
		}
		fa := f.BackendRepr.ToUnion()
		if haveCommon {
			if common != fa {
				mismatch = true
			} else if common.Kind != ReprMemory && commonAlign != f.Align {
				base.Bugf("layout: non-Aggregate union field with matching ABI but differing alignment")
			}
		} else {
			common, commonAlign, haveCommon = fa, f.Align, true
		}
	}
	if repr.HasPack {
		align = min(align, repr.Pack)
	}
	unadjusted := align
	if repr.HasAlign {
		align = max(align, repr.Align)
	}
	abi := MemoryRepr(true)
	if !mismatch && haveCommon {
		abi = common
		switch common.Kind {
		case ReprScalar, ReprScalarPair:
			if pa, _ := common.ScalarPlatformAlign(); pa != align {
				abi = MemoryRepr(true)
			}
		case ReprSimdVector:
			if common.A.DefaultAlign() > align {
				abi = MemoryRepr(true)
			}
		}
	}
	if len(fields) == 0 {
		return nil, &CalcError{Kind: CalcEmptyUnion}
	}
	reprC := repr.c()
	if repr.transparent() {
		for _, f := range fields {
			if f.ReprC {
				reprC = true
			}
		}
	}
	return &LayoutData{
		Variants:           Variants{Kind: VariantsSingle},
		Fields:             FieldsShape{Kind: FieldsUnion, Count: uint64(len(fields))},
		BackendRepr:        abi,
		Align:              align,
		Size:               size.AlignTo(align),
		MaxReprAlign:       maxAlign,
		HasMaxReprAlign:    hasMax,
		UnadjustedAbiAlign: unadjusted,
		ReprC:              reprC,
	}, nil
}

// Discriminant is a variant's discriminant value (bits zero-extended from
// the discriminant type's width).
type Discriminant struct {
	Variant int
	Val     base.Uint128
}

// DiscrRangeOfRepr chooses the tag integer and signedness for the
// discriminant range (rustc Integer::discr_range_of_repr); minNegative is
// a sign-extended value <= 0.
func DiscrRangeOfRepr(repr *Repr, minNegative, maxPositive base.Uint128) (Integer, bool) {
	um := maxPositive
	if minNegative.Cmp(um) > 0 {
		um = minNegative
	}
	unsignedFit := FitUnsigned(um)
	signedFit := max(FitSigned(minNegative), FitSigned(maxPositive))
	if repr.HasInt {
		d := IntegerFromAttr(repr.Int)
		fit := unsignedFit
		if repr.Int.Signed {
			fit = signedFit
		}
		if d < fit {
			base.Bugf("layout: #[repr] hint too small for discriminant range")
		}
		return d, repr.Int.Signed
	}
	atLeast := I8
	if repr.c() {
		atLeast = DL.CEnumMinSize
	}
	if unsignedFit <= signedFit {
		return max(unsignedFit, atLeast), false
	}
	return max(signedFit, atLeast), true
}

// StructOrEnum computes the layout of a struct or enum given the field
// layouts of each variant (rustc layout_of_struct_or_enum). discriminants
// is nil for structs.
func StructOrEnum(repr *Repr, variants [][]*LayoutData, isEnum, nicheOpt bool, discriminants []Discriminant, alwaysSized bool) (*LayoutData, *CalcError) {
	first, second := -1, -1
	for i, v := range variants {
		if !repr.inhibitEnumLayoutOpt() && absent(v) {
			continue
		}
		if first < 0 {
			first = i
		} else {
			second = i
			break
		}
	}
	if first < 0 {
		if isEnum {
			return NeverLayout(), nil
		}
		first = 0
	}
	if !isEnum || (second < 0 && !repr.inhibitEnumLayoutOpt()) {
		return layoutOfStruct(repr, variants, first, isEnum, nicheOpt, alwaysSized)
	}
	return layoutOfEnum(repr, variants, discriminants)
}

func layoutOfStruct(repr *Repr, variants [][]*LayoutData, v int, isEnum, nicheOpt, alwaysSized bool) (*LayoutData, *CalcError) {
	kind := StructKind{Tag: MaybeUnsized}
	if isEnum || len(variants[v]) == 0 || alwaysSized {
		kind.Tag = AlwaysSized
	}
	st, err := Univariant(variants[v], repr, kind)
	if err != nil {
		return nil, err
	}
	st.Variants = Variants{Kind: VariantsSingle, Index: v}
	if !nicheOpt {
		hide := func(s *Scalar) {
			if !s.Union {
				s.ValidRange = FullRange(s.Size())
			}
		}
		switch st.BackendRepr.Kind {
		case ReprScalar, ReprSimdVector:
			hide(&st.BackendRepr.A)
		case ReprScalarPair:
			hide(&st.BackendRepr.A)
			hide(&st.BackendRepr.B)
		}
		st.LargestNiche = nil
	}
	return st, nil
}

func layoutOfEnum(repr *Repr, variants [][]*LayoutData, discriminants []Discriminant) (*LayoutData, *CalcError) {
	if repr.HasPack {
		return nil, &CalcError{Kind: CalcReprConflict}
	}
	niche := nicheFillingLayout(repr, variants)

	discrType := repr.DiscrType()
	discrSize := IntegerFromAttr(discrType).Size()
	var necessary []base.Uint128
	for _, d := range discriminants {
		ok := repr.c()
		if !ok {
			ok = true
			for _, f := range variants[d.Variant] {
				if f.Uninhabited {
					ok = false
					break
				}
			}
		}
		if ok {
			necessary = append(necessary, d.Val)
		}
	}
	var minNeg, maxPos base.Uint128
	if discrType.Signed {
		for _, v := range necessary {
			sv := discrSize.SignExtend(v)
			if sv.Hi>>63 == 0 {
				if sv.Cmp(maxPos) > 0 {
					maxPos = sv
				}
			} else if sv.CmpSigned(minNeg) < 0 {
				minNeg = sv
			}
		}
	} else {
		for _, v := range necessary {
			if v.Cmp(maxPos) > 0 {
				maxPos = v
			}
		}
	}
	minIty, signed := DiscrRangeOfRepr(repr, minNeg, maxPos)

	align := DL.AggregateAlign
	maxAlign, hasMax := repr.Align, repr.HasAlign
	unadjusted := align
	var size Size
	startAlign := MustAlign(256)
	prefixAlign := minIty.Align()
	if repr.c() {
		for _, fs := range variants {
			for _, f := range fs {
				prefixAlign = max(prefixAlign, f.Align)
			}
		}
	}
	lv := make([]VariantLayout, len(variants))
	for vi, fs := range variants {
		st, err := Univariant(fs, repr, StructKind{Tag: Prefixed, PrefixSize: minIty.Size(), PrefixAlign: prefixAlign})
		if err != nil {
			return nil, err
		}
		for _, fi := range st.Fields.IndexByIncreasingOffset() {
			if f := fs[fi]; !f.Is1ZST() {
				startAlign = min(startAlign, f.Align)
				break
			}
		}
		size = max(size, st.Size)
		align = max(align, st.Align)
		maxAlign, hasMax = maxReprAlign(maxAlign, hasMax, st.MaxReprAlign, st.HasMaxReprAlign)
		unadjusted = max(unadjusted, st.UnadjustedAbiAlign)
		lv[vi] = variantFromLayout(st)
	}
	size = size.AlignTo(align)
	if size.Bytes() >= DL.ObjSizeBound {
		return nil, &CalcError{Kind: CalcSizeOverflow}
	}
	if IntegerFromAttr(repr.DiscrType()) < minIty {
		base.Bugf("layout: layout decided on a larger discriminant type than typeck")
	}
	ity := minIty
	if !(repr.c() || repr.HasInt) {
		if i, ok := IntegerForAlign(startAlign); ok {
			ity = i
		}
	}
	if ity <= minIty {
		ity = minIty
	} else {
		oldSz, newSz := minIty.Size(), ity.Size()
		for vi := range lv {
			v := &lv[vi]
			offs := append([]Size(nil), v.FieldOffsets...)
			for k, o := range offs {
				if o <= oldSz {
					if o != oldSz {
						base.Bugf("layout: enum field before the tag end")
					}
					offs[k] = newSz
				}
			}
			v.FieldOffsets = offs
			if v.Size <= oldSz {
				v.Size = newSz
			}
		}
	}
	tagSize := ity.Size()
	tags := make([]base.Uint128, len(necessary))
	for i, d := range necessary {
		tags[i] = tagSize.Truncate(d)
	}
	tagRange, ok := SmallestRangeContaining(tags, tagSize)
	if !ok {
		tagRange = WrappingRange{}
	}
	tag := InitScalar(IntPrim(ity, signed), tagRange)
	abi := MemoryRepr(true)
	uninhabited := true
	for i := range lv {
		if !lv[i].Uninhabited {
			uninhabited = false
		}
	}
	if tag.Size() == size {
		abi = ScalarRepr(tag)
	} else {
		var commonPrim Primitive
		var commonOff Size
		have := false
		initAll := true
		failed := false
	loop:
		for vi, fs := range variants {
			var field *LayoutData
			var off Size
			n := 0
			for k, f := range fs {
				if f.IsZST() {
					continue
				}
				n++
				if n == 1 {
					field, off = f, lv[vi].FieldOffsets[k]
				}
			}
			switch {
			case n == 0:
				initAll = false
				continue
			case n > 1:
				failed = true
				break loop
			}
			if field.BackendRepr.Kind != ReprScalar {
				failed = true
				break loop
			}
			sc := field.BackendRepr.A
			if sc.Union {
				initAll = false
			}
			prim := sc.Value
			if have {
				if off != commonOff {
					failed = true
					break loop
				}
				np := commonPrim
				switch {
				case commonPrim == prim:
				case commonPrim.Kind == PrimInt && prim.Kind == PrimInt && commonPrim.Int == prim.Int:
				case commonPrim.Kind == PrimPointer && prim.Kind == PrimInt && commonPrim.Size() == prim.Size() && commonPrim.DefaultAlign() == prim.DefaultAlign():
				case commonPrim.Kind == PrimInt && prim.Kind == PrimPointer && commonPrim.Size() == prim.Size() && commonPrim.DefaultAlign() == prim.DefaultAlign():
					np = prim
				default:
					failed = true
					break loop
				}
				commonPrim = np
			} else {
				commonPrim, commonOff, have = prim, off, true
			}
		}
		if have && !failed {
			var ps Scalar
			if initAll {
				ps = UnitScalar(commonPrim)
			} else {
				ps = Scalar{Value: commonPrim, Union: true}
			}
			pair := ScalarPairLayout(tag, ps)
			if pair.Fields.Offsets[0] == 0 && pair.Fields.Offsets[1] == commonOff && align == pair.Align && size == pair.Size {
				abi = pair.BackendRepr
			}
		}
	}
	if abi.Kind == ReprScalar || abi.Kind == ReprScalarPair {
		for i := range lv {
			v := &lv[i]
			if v.BackendRepr.Kind == ReprMemory && v.HasFields() {
				v.BackendRepr = abi
				v.Size = max(v.Size, size)
			}
		}
	}
	tagged := &LayoutData{
		Variants:    Variants{Kind: VariantsMultiple, Tag: tag, TagEncoding: TagEncoding{Kind: TagDirect}, List: lv},
		Fields:      FieldsShape{Kind: FieldsArbitrary, Offsets: []Size{0}, InMemoryOrder: []uint32{0}},
		Uninhabited: uninhabited, BackendRepr: abi, Align: align, Size: size,
		MaxReprAlign: maxAlign, HasMaxReprAlign: hasMax, UnadjustedAbiAlign: unadjusted, ReprC: repr.c(),
	}
	if n, ok := NicheFromScalar(0, tag); ok {
		tagged.LargestNiche = &n
	}
	if niche == nil {
		return tagged, nil
	}
	switch {
	case tagged.Size > niche.Size:
		return niche, nil
	case tagged.Size == niche.Size && nicheAvail(tagged).Cmp(nicheAvail(niche)) < 0:
		return niche, nil
	}
	return tagged, nil
}

func nicheFillingLayout(repr *Repr, variants [][]*LayoutData) *LayoutData {
	if repr.inhibitEnumLayoutOpt() || len(variants) < 2 {
		return nil
	}
	align := DL.AggregateAlign
	maxAlign, hasMax := repr.Align, repr.HasAlign
	unadjusted := align
	vl := make([]VariantLayout, len(variants))
	vAlign := make([]Align, len(variants))
	for i, fs := range variants {
		st, err := Univariant(fs, repr, StructKind{Tag: AlwaysSized})
		if err != nil {
			return nil
		}
		vAlign[i] = st.Align
		align = max(align, st.Align)
		maxAlign, hasMax = maxReprAlign(maxAlign, hasMax, st.MaxReprAlign, st.HasMaxReprAlign)
		unadjusted = max(unadjusted, st.UnadjustedAbiAlign)
		vl[i] = variantFromLayout(st)
	}
	largest := 0
	for i := range vl {
		// max_by_key returns the last maximum.
		if vl[i].Size >= vl[largest].Size {
			largest = i
		}
	}
	needsDisc := func(i int) bool { return i != largest && !absent(variants[i]) }
	start, last := -1, -1
	for i := range variants {
		if needsDisc(i) {
			if start < 0 {
				start = i
			}
			last = i
		}
	}
	if start < 0 {
		base.Bugf("layout: niche filling with no variant needing a discriminant")
	}
	count := base.U128From64(uint64(last-start) + 1)
	nn := vl[largest].LargestNiche
	if nn == nil {
		return nil
	}
	nicheStart, nicheScalar, ok := nn.Reserve(count)
	if !ok {
		return nil
	}
	nicheOff := nn.Offset
	nicheSize := nn.Value.Size()
	size := vl[largest].Size.AlignTo(align)
	for i := range vl {
		if i == largest {
			continue
		}
		v := &vl[i]
		v.LargestNiche = nil
		if v.Size <= nicheOff {
			continue
		}
		thisOff := (nicheOff + nicheSize).AlignTo(vAlign[i])
		if thisOff+v.Size > size {
			return nil
		}
		offs := make([]Size, len(v.FieldOffsets))
		for k, o := range v.FieldOffsets {
			offs[k] = o + thisOff
		}
		v.FieldOffsets = offs
		if !v.Uninhabited {
			v.BackendRepr = MemoryRepr(true)
		}
		v.Size += thisOff
	}
	othersZST := true
	uninhabited := true
	for i := range vl {
		if i != largest && vl[i].Size != 0 {
			othersZST = false
		}
		if !vl[i].Uninhabited {
			uninhabited = false
		}
	}
	sameSize := size == vl[largest].Size
	sameAlign := align == vAlign[largest]
	abi := MemoryRepr(true)
	if sameSize && sameAlign && othersZST {
		switch r := vl[largest].BackendRepr; r.Kind {
		case ReprScalar:
			abi = ScalarRepr(nicheScalar)
		case ReprScalarPair:
			if nicheOff == 0 {
				abi = PairRepr(nicheScalar, r.B.ToUnion(), r.BOffset)
			} else {
				abi = PairRepr(r.A.ToUnion(), nicheScalar, r.BOffset)
			}
		}
	}
	l := &LayoutData{
		Variants: Variants{Kind: VariantsMultiple, Tag: nicheScalar, TagEncoding: TagEncoding{
			Kind: TagNiche, UntaggedVariant: largest, NicheVariantsStart: start, NicheVariantsEnd: last, NicheStart: nicheStart,
		}, List: vl},
		Fields:      FieldsShape{Kind: FieldsArbitrary, Offsets: []Size{nicheOff}, InMemoryOrder: []uint32{0}},
		BackendRepr: abi, Uninhabited: uninhabited, Size: size, Align: align,
		MaxReprAlign: maxAlign, HasMaxReprAlign: hasMax, UnadjustedAbiAlign: unadjusted, ReprC: repr.c(),
	}
	if n, ok := NicheFromScalar(nicheOff, nicheScalar); ok {
		l.LargestNiche = &n
	}
	return l
}
