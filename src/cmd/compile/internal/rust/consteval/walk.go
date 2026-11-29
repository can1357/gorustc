package consteval

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// Reloc is one pointer stored in an interned allocation: at Offset the
// allocation holds a pointer to Target plus Addend bytes. Code generation
// emits it as a relocation; the mono collector walks Target to find the
// functions, statics and vtables a constant refers to. For a
// GlobalTypeId target the pointer is not an address: the bytes at Offset
// are the integer Addend (a chunk of the TypeId hash) and must be emitted
// as data without a relocation.
type Reloc struct {
	Offset uint64
	Addend uint64
	ID     mir.AllocId
	Target mir.GlobalAlloc
}

// Relocations calls f for every pointer stored in a, in offset order,
// resolving each to the global allocation it refers to.
func Relocations(tcx *middle.Ctxt, a *mir.Allocation, f func(Reloc)) {
	amap := tcx.AllocMap()
	a.RelocationIter(func(off uint64, prov mir.CtfeProvenance, addend uint64) {
		id := prov.AllocId()
		f(Reloc{Offset: off, Addend: addend, ID: id, Target: amap.Get(id)})
	})
}

// GlobalAllocMemory returns the bytes behind a global allocation that has
// memory: interned memory, a static's initial value, or a vtable (rustc
// GlobalAlloc::Memory / Static via eval_static_initializer / VTable via
// vtable_allocation). ok is false for functions and type ids.
func GlobalAllocMemory(tcx *middle.Ctxt, ga mir.GlobalAlloc) (a *mir.Allocation, err *mir.ErrorHandled, ok bool) {
	switch ga.Kind {
	case mir.GlobalMemory:
		return ga.Memory, nil, true
	case mir.GlobalStatic:
		a, err := tcx.EvalStaticInitializer(ga.Def)
		return a, err, true
	case mir.GlobalVTable:
		p, has := ga.Preds.Principal()
		return tcx.GlobalAlloc(tcx.VtableAllocation(ga.Ty, p, has)).Memory, nil, true
	}
	return nil, nil, false
}
