package consteval

import (
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Interning of final values (rustc interpret/intern.rs): every local
// allocation reachable from the result moves to the global allocation
// table under its id. Valid programs never produce the pointers rustc's
// interner rejects, so mutability follows the intern kind alone: consts
// and promoteds are entirely immutable; an immutable static's root is
// mutable iff its type is not Freeze and its inner allocations are
// immutable; everything of a `static mut` is mutable. Mutable inner
// allocations of a `static mut` become mutable global memory (rustc's
// nested statics).

type internKind uint8

const (
	internConst internKind = iota
	internPromoted
	internStatic
	internStaticMut
)

// internRecursive interns the allocation of root and everything it
// points to. For statics the root allocation is converted and returned
// instead of being registered (its id names the static).
func (ecx *interp) internRecursive(kind internKind, root mir.AllocId, rootTy *ty.Ty) *mir.Allocation {
	baseMut, innerMut := ty.Immut, ty.Immut
	switch kind {
	case internStatic:
		if !ecx.tcx.IsFreeze(ecx.env, rootTy) {
			baseMut = ty.Mut
		}
	case internStaticMut:
		baseMut, innerMut = ty.Mut, ty.Mut
	}
	isStatic := kind == internStatic || kind == internStaticMut
	var todo []mir.AllocId
	var rootAlloc *mir.Allocation
	ra := ecx.internTake(root, baseMut, !isStatic, &todo)
	if isStatic {
		rootAlloc = ra
	}
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if id == root {
			continue
		}
		if _, ok := ecx.mem.allocs[id]; !ok {
			// Already global (or dangling, which is allowed in final
			// values as long as it is never dereferenced).
			continue
		}
		ecx.internTake(id, innerMut, true, &todo)
	}
	return rootAlloc
}

// internTake removes local allocation id, converts it with mutability mut,
// registers it globally if register, and queues the allocations it points
// to.
func (ecx *interp) internTake(id mir.AllocId, mut ty.Mutability, register bool, todo *[]mir.AllocId) *mir.Allocation {
	a := ecx.mem.allocs[id]
	if a == nil {
		ecx.throwf("encountered dangling pointer in final value")
	}
	if a.kind == memHeap {
		ecx.throwf("encountered `const_allocate` pointer in final value that was not made global")
	}
	if !a.mergeFrags() {
		ecx.throwf("encountered partial pointer in final value")
	}
	delete(ecx.mem.allocs, id)
	if ecx.mem.lastID == id {
		ecx.mem.lastID, ecx.mem.lastAlloc = 0, nil
	}
	ma := a.toMirAllocation(mut)
	if register {
		ecx.tcx.AllocMap().SetMemory(id, ma)
	}
	for _, p := range ma.Provenance.Ptrs {
		*todo = append(*todo, p.Prov.AllocId())
	}
	return ma
}
