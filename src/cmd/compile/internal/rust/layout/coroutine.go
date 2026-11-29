package layout

import "cmd/compile/internal/rust/base"

// StorageConflicts tells which saved locals of a coroutine are live at the
// same time (rustc BitMatrix of CoroutineLayout::storage_conflicts).
type StorageConflicts interface {
	Contains(row, col int) bool
}

const (
	eligUnassigned = -1
	eligIneligible = -2
)

// coroutineSavedLocalEligibility returns, per saved local, its assigned
// variant (>= 0) or that it is ineligible for overlap, with the prefix
// field index of each ineligible local (rustc
// coroutine_saved_local_eligibility).
func coroutineSavedLocalEligibility(nLocals int, variantFields [][]uint32, conflicts StorageConflicts) (assign []int, ineligible []bool, promotedIdx []int) {
	assign = make([]int, nLocals)
	for i := range assign {
		assign[i] = eligUnassigned
	}
	ineligible = make([]bool, nLocals)
	for vi, fields := range variantFields {
		for _, l := range fields {
			switch assign[l] {
			case eligUnassigned:
				assign[l] = vi
			case eligIneligible:
			default:
				ineligible[l] = true
				assign[l] = eligIneligible
			}
		}
	}
	count := func(r int) int {
		n := 0
		for c := range nLocals {
			if conflicts.Contains(r, c) {
				n++
			}
		}
		return n
	}
	for a := range nLocals {
		ca := count(a)
		if ineligible[a] {
			continue
		}
		for b := range nLocals {
			if !conflicts.Contains(a, b) {
				continue
			}
			if ineligible[b] || assign[a] == assign[b] {
				continue
			}
			cb := count(b)
			remove := b
			if ca > cb {
				remove = a
			}
			ineligible[remove] = true
			assign[remove] = eligIneligible
		}
	}
	used := map[int]bool{}
	for _, a := range assign {
		if a >= 0 {
			used[a] = true
		}
	}
	if len(used) < 2 {
		for i := range assign {
			assign[i] = eligIneligible
			ineligible[i] = true
		}
	}
	promotedIdx = make([]int, nLocals)
	k := 0
	for i := range nLocals {
		promotedIdx[i] = -1
		if ineligible[i] {
			promotedIdx[i] = k
			k++
		}
	}
	return
}

func invertBijective(order []uint32) []uint32 {
	inv := make([]uint32, len(order))
	for mem, src := range order {
		inv[src] = uint32(mem)
	}
	return inv
}

// CoroutineLayout computes the layout of a coroutine from the layouts of
// its saved locals (wrapped in MaybeUninit), its upvars (the prefix), the
// saved locals of each variant and their storage conflicts (rustc
// layout_of_coroutine). tagLayout returns the layout of the tag scalar.
func CoroutineLayout(localLayouts []*LayoutData, prefixLayouts []*LayoutData, variantFields [][]uint32, conflicts StorageConflicts, tagLayout func(Scalar) *LayoutData) (*LayoutData, *CalcError) {
	assign, ineligible, promotedIdx := coroutineSavedLocalEligibility(len(localLayouts), variantFields, conflicts)
	tagIndex := len(prefixLayouts)
	maxDiscr := base.U128From64(uint64(len(variantFields) - 1))
	tag := InitScalar(IntPrim(FitUnsigned(maxDiscr), false), WrappingRange{End: maxDiscr})
	prefixFields := append(append([]*LayoutData(nil), prefixLayouts...), tagLayout(tag))
	for i, l := range localLayouts {
		if ineligible[i] {
			prefixFields = append(prefixFields, l)
		}
	}
	var defRepr Repr
	prefix, err := Univariant(prefixFields, &defRepr, StructKind{Tag: AlwaysSized})
	if err != nil {
		return nil, err
	}
	bStart := tagIndex + 1
	offsetsA := append([]Size(nil), prefix.Fields.Offsets[:bStart]...)
	promotedOffsets := prefix.Fields.Offsets[bStart:]
	var orderA, orderB []uint32
	for _, i := range prefix.Fields.InMemoryOrder {
		if int(i) >= bStart {
			orderB = append(orderB, i-uint32(bStart))
		} else {
			orderA = append(orderA, i)
		}
	}
	promotedMemIdx := invertBijective(orderB)
	outer := FieldsShape{Kind: FieldsArbitrary, Offsets: offsetsA, InMemoryOrder: orderA}

	size, align := prefix.Size, prefix.Align
	variants := make([]VariantLayout, len(variantFields))
	for vi, fields := range variantFields {
		var only []*LayoutData
		for _, l := range fields {
			switch a := assign[l]; {
			case a == vi:
				only = append(only, localLayouts[l])
			case a == eligIneligible:
			default:
				base.Bugf("layout: coroutine local assignment does not match variant")
			}
		}
		v, err := Univariant(only, &defRepr, StructKind{Tag: Prefixed, PrefixSize: prefix.Size, PrefixAlign: prefix.Align})
		if err != nil {
			return nil, err
		}
		memIdx := invertBijective(v.Fields.InMemoryOrder)
		invalid := len(promotedMemIdx) + len(memIdx)
		combined := make([]int, invalid)
		for i := range combined {
			combined[i] = invalid
		}
		offs := make([]Size, len(fields))
		next := 0
		for fi, l := range fields {
			var off Size
			var mi uint32
			if assign[l] >= 0 {
				off, mi = v.Fields.Offsets[next], uint32(len(promotedMemIdx))+memIdx[next]
				next++
			} else {
				p := promotedIdx[l]
				off, mi = promotedOffsets[p], promotedMemIdx[p]
			}
			combined[mi] = fi
			offs[fi] = off
		}
		order := make([]uint32, 0, len(fields))
		for _, c := range combined {
			if c != invalid {
				order = append(order, uint32(c))
			}
		}
		v.Fields = FieldsShape{Kind: FieldsArbitrary, Offsets: offs, InMemoryOrder: order}
		size = max(size, v.Size)
		align = max(align, v.Align)
		variants[vi] = variantFromLayout(v)
	}
	size = size.AlignTo(align)
	uninhabited := prefix.Uninhabited
	if !uninhabited {
		uninhabited = true
		for i := range variants {
			if !variants[i].Uninhabited {
				uninhabited = false
			}
		}
	}
	return &LayoutData{
		Variants:           Variants{Kind: VariantsMultiple, Tag: tag, TagEncoding: TagEncoding{Kind: TagDirect}, TagField: tagIndex, List: variants},
		Fields:             outer,
		BackendRepr:        MemoryRepr(true),
		Uninhabited:        uninhabited,
		Size:               size,
		Align:              align,
		UnadjustedAbiAlign: align,
	}, nil
}
