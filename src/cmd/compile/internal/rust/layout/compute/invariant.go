package compute

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
)

// layoutSanityCheck enforces the cheap invariants of rustc's
// layout_sanity_check: size a multiple of align, below the object size
// bound, scalar reprs consistent with size and align, empty variants
// uninhabited, niche-encoded variants indexed consistently.
func layoutSanityCheck(cx middle.LayoutCx, l layout.TyAndLayout) {
	if l.Size.Bytes()%l.Align.Bytes() != 0 {
		base.Bugf("layout: size is not a multiple of align in %v", l)
	}
	if l.Size.Bytes() >= layout.DL.ObjSizeBound {
		base.Bugf("layout: size is too large in %v", l)
	}
	r := l.BackendRepr
	if a, ok := r.ScalarPlatformAlign(); ok && a != l.Align {
		base.Bugf("layout: alignment mismatch between ABI and layout in %v", l)
	}
	if s, ok := r.ScalarSize(); ok && s != l.Size {
		base.Bugf("layout: size mismatch between ABI and layout in %v", l)
	}
	switch r.Kind {
	case layout.ReprScalarPair:
		if r.BOffset < r.A.Size() {
			base.Bugf("layout: ScalarPair scalars are overlapping in %v", l)
		}
	case layout.ReprSimdVector:
		if l.Align < r.A.DefaultAlign() || l.Size != (r.A.Size()*layout.Size(r.Count)).AlignTo(l.Align) {
			base.Bugf("layout: inconsistent SIMD layout %v", l)
		}
	}
	switch l.Variants.Kind {
	case layout.VariantsEmpty:
		if !l.Uninhabited {
			base.Bugf("layout: empty variants but inhabited: %v", l)
		}
	case layout.VariantsMultiple:
		te := l.Variants.TagEncoding
		if te.Kind == layout.TagNiche {
			if te.NicheVariantsStart > te.NicheVariantsEnd || te.NicheVariantsEnd >= len(l.Variants.List) {
				base.Bugf("layout: invalid niche variant range in %v", l)
			}
		}
		for i := range l.Variants.List {
			v := &l.Variants.List[i]
			if v.Size > l.Size {
				base.Bugf("layout: variant %d larger than the enum in %v", i, l)
			}
		}
	}
	_ = cx
}
