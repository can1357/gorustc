package consteval

import (
	"encoding/binary"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// vtableAllocation builds the memory of a vtable (rustc
// vtable_allocation_provider): drop glue pointer (null if the type needs
// no drop), size, align, then one slot per vtable entry; vacant slots
// stay uninitialized.
func vtableAllocation(tcx *middle.Ctxt, key middle.VtableAllocationKey) mir.AllocId {
	t := key.Ty
	entries := middle.CommonVtableEntries()
	if key.HasPrincipal {
		entries = tcx.VtableEntries(key.Principal.WithSelfTy(t))
	}
	l, err := tcx.LayoutOf(ty.FullyMonomorphized, t)
	if err != nil {
		base.Bugf("consteval: vtable for %v: %v", t, err)
	}
	if l.IsUnsized() {
		base.Bugf("consteval: can't create a vtable for unsized type %v", t)
	}
	n := uint64(len(entries))
	a := mir.NewAllocation(n*mir.PointerSize, mir.PointerSize, false, ty.Immut)
	amap := tcx.AllocMap()
	put := func(i int, v uint64, prov mir.CtfeProvenance) {
		off := uint64(i) * mir.PointerSize
		binary.LittleEndian.PutUint64(a.Bytes[off:], v)
		a.Init.SetRange(off, off+mir.PointerSize, true)
		if prov != 0 {
			a.Provenance.InsertPtr(off, prov)
		}
	}
	for i, e := range entries {
		switch e.Kind {
		case middle.VtblMetadataDropInPlace:
			if tcx.NeedsDrop(ty.FullyMonomorphized, t) {
				id := amap.ReserveAndSetFnAlloc(tcx.ResolveDropGlue(t), 0)
				put(i, 0, mir.ProvenanceOf(id))
			} else {
				put(i, 0, 0)
			}
		case middle.VtblMetadataSize:
			put(i, uint64(l.Size), 0)
		case middle.VtblMetadataAlign:
			put(i, l.Align.Bytes(), 0)
		case middle.VtblVacant:
		case middle.VtblMethod:
			put(i, 0, mir.ProvenanceOf(amap.ReserveAndSetFnAlloc(e.Instance, 0)))
		case middle.VtblTraitVPtr:
			sup := ty.ErasingSelf(e.TraitRef)
			put(i, 0, mir.ProvenanceOf(tcx.VtableAllocation(t, sup, true)))
		}
	}
	return amap.ReserveAndSetMemoryAlloc(a)
}
