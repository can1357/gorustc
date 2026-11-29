package consteval

import (
	"encoding/binary"
	"math/bits"
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// The interpreter's memory (rustc interpret/memory.rs plus the parts of
// rustc_middle's Allocation it mutates): local allocations are mutable
// byte arrays with an init bitset and a provenance map sorted by offset;
// global allocations are read through cached read-only views sharing the
// interned bytes.

// memKind says where a local allocation comes from (rustc MemoryKind).
type memKind uint8

const (
	// memStack: a local variable or the return place of a const.
	memStack memKind = iota
	// memHeap: const_allocate memory not yet made global.
	memHeap
	// memHeapGlobal: const_allocate memory passed to const_make_global.
	memHeapGlobal
	// memCallerLocation: a core::panic::Location built by the interpreter.
	memCallerLocation
)

// allocation is a block of memory the interpreter can read and, unless
// readOnly, write.
type allocation struct {
	bytes []byte
	// init has bit i set if byte i is initialized; ignored when allInit.
	init    []uint64
	allInit bool
	prov    mir.ProvenanceMap
	align   uint64
	mut     ty.Mutability
	kind    memKind
	// readOnly marks views of global (interned) allocations.
	readOnly bool
}

func newAllocation(size, align uint64, kind memKind) *allocation {
	return &allocation{bytes: make([]byte, size), init: make([]uint64, (size+63)/64), align: align, mut: ty.Mut, kind: kind}
}

func (a *allocation) size() uint64 { return uint64(len(a.bytes)) }

// isInit reports whether [s, e) is initialized.
func (a *allocation) isInit(s, e uint64) bool {
	if a.allInit || s >= e {
		return true
	}
	for s < e {
		w, b := s/64, s%64
		n := min(64-b, e-s)
		mask := ^uint64(0)
		if n < 64 {
			mask = (uint64(1)<<n - 1)
		}
		mask <<= b
		if a.init[w]&mask != mask {
			return false
		}
		s += n
	}
	return true
}

// setInit marks [s, e) initialized or not.
func (a *allocation) setInit(s, e uint64, v bool) {
	if s >= e {
		return
	}
	if a.allInit {
		if v {
			return
		}
		a.init = make([]uint64, (a.size()+63)/64)
		for i := range a.init {
			a.init[i] = ^uint64(0)
		}
		a.allInit = false
	}
	for s < e {
		w, b := s/64, s%64
		n := min(64-b, e-s)
		mask := ^uint64(0)
		if n < 64 {
			mask = (uint64(1)<<n - 1)
		}
		mask <<= b
		if v {
			a.init[w] |= mask
		} else {
			a.init[w] &^= mask
		}
		s += n
	}
}

// initRuns calls f for maximal runs of equal init state in [s, e).
func (a *allocation) initRuns(s, e uint64, f func(s, e uint64, init bool)) {
	if s >= e {
		return
	}
	if a.allInit {
		f(s, e, true)
		return
	}
	get := func(i uint64) bool { return a.init[i/64]&(1<<(i%64)) != 0 }
	start, cur := s, get(s)
	for i := s + 1; i < e; i++ {
		if b := get(i); b != cur {
			f(start, i, cur)
			start, cur = i, b
		}
	}
	f(start, e, cur)
}

// ptrsIn returns the index range of pointer entries overlapping [s, e).
func (a *allocation) ptrsIn(s, e uint64) (int, int) {
	ps := a.prov.Ptrs
	lo := uint64(0)
	if s >= mir.PointerSize-1 {
		lo = s - (mir.PointerSize - 1)
	}
	i, _ := slices.BinarySearchFunc(ps, lo, func(p mir.ProvEntry, o uint64) int { return cmpU64(p.Offset, o) })
	j := i
	for j < len(ps) && ps[j].Offset < e {
		j++
	}
	return i, j
}

// fragsIn returns the index range of pointer fragments in [s, e).
func (a *allocation) fragsIn(s, e uint64) (int, int) {
	fs := a.prov.Bytes
	i, _ := slices.BinarySearchFunc(fs, s, func(f mir.PointerFrag, o uint64) int { return cmpU64(f.Offset, o) })
	j := i
	for j < len(fs) && fs[j].Offset < e {
		j++
	}
	return i, j
}

func cmpU64(a, b uint64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// hasProv reports whether any byte of [s, e) carries provenance.
func (a *allocation) hasProv(s, e uint64) bool {
	if a.prov.IsEmpty() {
		return false
	}
	i, j := a.ptrsIn(s, e)
	if i != j {
		return true
	}
	i, j = a.fragsIn(s, e)
	return i != j
}

// clearProv removes provenance from [s, e); pointers only partially
// overwritten keep their remaining bytes as per-byte fragments (rustc
// ProvenanceMap::clear).
func (a *allocation) clearProv(s, e uint64) {
	if a.prov.IsEmpty() || s >= e {
		return
	}
	i, j := a.ptrsIn(s, e)
	if i != j {
		var keep []mir.PointerFrag
		for _, p := range a.prov.Ptrs[i:j] {
			for k := uint64(0); k < mir.PointerSize; k++ {
				o := p.Offset + k
				if o < s || o >= e {
					f := mir.PointerFrag{Offset: o, Idx: uint8(k), Prov: p.Prov}
					copy(f.Bytes[:], a.bytes[p.Offset:p.Offset+mir.PointerSize])
					keep = append(keep, f)
				}
			}
		}
		a.prov.Ptrs = slices.Delete(a.prov.Ptrs, i, j)
		for _, f := range keep {
			a.insertFrag(f)
		}
	}
	if fi, fj := a.fragsIn(s, e); fi != fj {
		a.prov.Bytes = slices.Delete(a.prov.Bytes, fi, fj)
	}
}

func (a *allocation) insertFrag(f mir.PointerFrag) {
	i, ok := slices.BinarySearchFunc(a.prov.Bytes, f.Offset, func(x mir.PointerFrag, o uint64) int { return cmpU64(x.Offset, o) })
	if ok {
		a.prov.Bytes[i] = f
		return
	}
	a.prov.Bytes = slices.Insert(a.prov.Bytes, i, f)
}

// mergeFrags turns complete runs of fragments of one pointer back into a
// pointer entry (rustc provenance_merge_bytes). It reports whether no
// fragment is left.
func (a *allocation) mergeFrags() bool {
	fs := a.prov.Bytes
	if len(fs) == 0 {
		return true
	}
	var rest []mir.PointerFrag
	for i := 0; i < len(fs); {
		if i+mir.PointerSize <= len(fs) && fs[i].Idx == 0 {
			ok := true
			for k := 1; k < mir.PointerSize; k++ {
				f := fs[i+k]
				if f.Offset != fs[i].Offset+uint64(k) || f.Idx != uint8(k) || f.Prov != fs[i].Prov || f.Bytes != fs[i].Bytes {
					ok = false
					break
				}
			}
			if ok && slices.Equal(a.bytes[fs[i].Offset:fs[i].Offset+mir.PointerSize], fs[i].Bytes[:]) {
				a.prov.InsertPtr(fs[i].Offset, fs[i].Prov)
				i += mir.PointerSize
				continue
			}
		}
		rest = append(rest, fs[i])
		i++
	}
	a.prov.Bytes = rest
	return len(rest) == 0
}

// memory is the interpreter's address space.
type memory struct {
	allocs map[mir.AllocId]*allocation
	// globals caches read-only views of global allocations.
	globals map[mir.AllocId]*allocation
	// dead records size and alignment of deallocated local allocations.
	dead map[mir.AllocId][2]uint64
	// one-entry lookup cache
	lastID    mir.AllocId
	lastAlloc *allocation
}

func (m *memory) init() {
	m.allocs = make(map[mir.AllocId]*allocation)
	m.globals = make(map[mir.AllocId]*allocation)
}

// allocate creates a local allocation and returns a pointer to its start.
func (ecx *interp) allocate(size, align uint64, kind memKind) mir.Pointer {
	if size > maxObjectSize {
		ecx.throwf("exceeded interpreter memory: allocation of %d bytes", size)
	}
	id := ecx.tcx.AllocMap().Reserve()
	a := newAllocation(size, align, kind)
	ecx.mem.allocs[id] = a
	return mir.Pointer{Prov: mir.ProvenanceOf(id)}
}

// maxObjectSize is isize::MAX on the target.
const maxObjectSize = 1<<63 - 1

// allocateBytesGlobal returns the id of immutable global memory holding b,
// shared with identical byte strings (rustc allocate_bytes_dedup).
func (ecx *interp) allocateBytesGlobal(b []byte) mir.AllocId {
	return ecx.tcx.AllocMap().ReserveAndSetMemoryDedup(mir.AllocationFromBytes(b, 1, ty.Immut), 0)
}

// deallocate frees a local allocation.
func (ecx *interp) deallocate(p mir.Pointer, kind memKind) {
	if p.Prov == 0 || p.Offset != 0 {
		ecx.throwf("deallocating a pointer that does not point to the start of an allocation")
	}
	id := p.Prov.AllocId()
	a, ok := ecx.mem.allocs[id]
	if !ok {
		ecx.throwf("deallocating %v, which is not a live local allocation", id)
	}
	if a.kind != kind {
		ecx.throwf("deallocating %v with the wrong kind of deallocation", id)
	}
	delete(ecx.mem.allocs, id)
	if ecx.mem.dead == nil {
		ecx.mem.dead = make(map[mir.AllocId][2]uint64)
	}
	ecx.mem.dead[id] = [2]uint64{a.size(), a.align}
	if ecx.mem.lastID == id {
		ecx.mem.lastID, ecx.mem.lastAlloc = 0, nil
	}
}

// getAlloc returns the allocation id refers to, for reading or (write)
// writing.
func (ecx *interp) getAlloc(id mir.AllocId, write bool) *allocation {
	m := &ecx.mem
	var a *allocation
	if id == m.lastID {
		a = m.lastAlloc
	} else if a = m.allocs[id]; a == nil {
		a = ecx.globalView(id)
	}
	m.lastID, m.lastAlloc = id, a
	if write && a.readOnly {
		if a.mut == ty.Mut {
			ecx.throwf("writing to global memory %v during const evaluation", id)
		}
		ecx.throwf("writing to %v which is read-only", id)
	}
	return a
}

// globalView returns the cached read-only view of global allocation id.
func (ecx *interp) globalView(id mir.AllocId) *allocation {
	if a := ecx.mem.globals[id]; a != nil {
		return a
	}
	if _, dead := ecx.mem.dead[id]; dead {
		ecx.throwf("memory access failed: %v has been freed", id)
	}
	ga, ok := ecx.tcx.AllocMap().TryGet(id)
	if !ok {
		ecx.throwf("memory access failed: %v is dangling", id)
	}
	var g *mir.Allocation
	switch ga.Kind {
	case mir.GlobalMemory:
		g = ga.Memory
	case mir.GlobalStatic:
		if ecx.tcx.IsForeignItem(ga.Def) {
			ecx.throwf("cannot access extern static `%s`", ecx.tcx.DefPathStr(ga.Def))
		}
		if ecx.tcx.IsThreadLocalStatic(ga.Def) {
			ecx.throwf("cannot access thread local static `%s`", ecx.tcx.DefPathStr(ga.Def))
		}
		var err *mir.ErrorHandled
		g, err = ecx.tcx.EvalStaticInitializer(ga.Def)
		if err != nil {
			ecx.throwHandled(err)
		}
		if g.Mutability == ty.Mut && !ecx.canAccessMutGlobal {
			ecx.throwf("constant accesses mutable global memory")
		}
	case mir.GlobalVTable:
		p, has := ga.Preds.Principal()
		vid := ecx.tcx.VtableAllocation(ga.Ty, p, has)
		g = ecx.tcx.GlobalAlloc(vid).Memory
	case mir.GlobalFunction:
		ecx.throwf("accessing %v which contains a function", id)
	case mir.GlobalTypeId:
		ecx.throwf("accessing %v which contains a `TypeId`", id)
	}
	a := viewOf(g)
	ecx.mem.globals[id] = a
	return a
}

// viewOf returns a read-only view of an interned allocation sharing its
// bytes and provenance.
func viewOf(g *mir.Allocation) *allocation {
	a := &allocation{bytes: g.Bytes, prov: g.Provenance, align: g.Align, mut: g.Mutability, readOnly: true}
	if ok, _, _ := g.Init.IsRangeInit(0, g.Size()); ok {
		a.allInit = true
	} else {
		a.init = make([]uint64, (g.Size()+63)/64)
		g.Init.Runs(0, g.Size(), func(s, e uint64, init bool) bool {
			if init {
				a.setInit(s, e, true)
			}
			return true
		})
	}
	return a
}

// toMirAllocation converts a local allocation for interning.
func (a *allocation) toMirAllocation(mut ty.Mutability) *mir.Allocation {
	ma := &mir.Allocation{Bytes: a.bytes, Init: mir.NewInitMask(a.size(), true), Provenance: a.prov, Align: a.align, Mutability: mut}
	if !a.allInit {
		a.initRuns(0, a.size(), func(s, e uint64, init bool) {
			if !init {
				ma.Init.SetRange(s, e, false)
			}
		})
	}
	return ma
}

// allocInfo returns size and alignment of the allocation id refers to,
// live or dead, local or global (rustc get_alloc_info).
func (ecx *interp) allocInfo(id mir.AllocId) (size, align uint64) {
	if a := ecx.mem.allocs[id]; a != nil {
		return a.size(), a.align
	}
	if d, ok := ecx.mem.dead[id]; ok {
		return d[0], d[1]
	}
	ga, ok := ecx.tcx.AllocMap().TryGet(id)
	if !ok {
		ecx.throwf("dangling %v", id)
	}
	switch ga.Kind {
	case mir.GlobalMemory:
		return ga.Memory.Size(), ga.Memory.Align
	case mir.GlobalStatic:
		l := ecx.layoutOf(ecx.tcx.TypeOf(ga.Def))
		return uint64(l.Size), l.Align.Bytes()
	case mir.GlobalVTable:
		a := ecx.globalView(id)
		return a.size(), a.align
	case mir.GlobalTypeId:
		return mir.PointerSize, mir.PointerSize
	}
	return 0, 1
}

// ptrAlloc resolves a pointer for an access of size bytes: the allocation
// and the offset in it. Zero-sized accesses need no allocation (nil).
func (ecx *interp) ptrAlloc(p mir.Pointer, size uint64, write bool) (*allocation, uint64) {
	if size == 0 {
		return nil, 0
	}
	if p.Prov == 0 {
		if p.Offset == 0 {
			ecx.throwf("memory access failed: null pointer is a dangling pointer (it has no provenance)")
		}
		ecx.throwf("memory access failed: 0x%x[noalloc] is a dangling pointer (it has no provenance)", p.Offset)
	}
	a := ecx.getAlloc(p.Prov.AllocId(), write)
	if p.Offset > a.size() || size > a.size()-p.Offset {
		ecx.throwf("memory access failed: attempting to access %d bytes at offset %d of %v, but it has size %d",
			size, int64(p.Offset), p.Prov.AllocId(), a.size())
	}
	return a, p.Offset
}

// readScalar reads a size-byte scalar at off; isPtr says whether a pointer
// may be read (rustc Allocation::read_scalar with read_provenance).
func (ecx *interp) readScalar(a *allocation, off, size uint64, isPtr bool) mir.Scalar {
	if !a.isInit(off, off+size) {
		ecx.throwf("using uninitialized data, but this operation requires initialized memory")
	}
	var v base.Uint128
	b := a.bytes[off : off+size]
	switch size {
	case 1:
		v.Lo = uint64(b[0])
	case 2:
		v.Lo = uint64(binary.LittleEndian.Uint16(b))
	case 4:
		v.Lo = uint64(binary.LittleEndian.Uint32(b))
	case 8:
		v.Lo = binary.LittleEndian.Uint64(b)
	case 16:
		v.Lo = binary.LittleEndian.Uint64(b)
		v.Hi = binary.LittleEndian.Uint64(b[8:])
	default:
		base.Bugf("consteval: scalar read of %d bytes", size)
	}
	if !a.prov.IsEmpty() && a.hasProv(off, off+size) {
		if isPtr && size == mir.PointerSize {
			if p, ok := a.prov.GetPtr(off); ok {
				return mir.Scalar{IsPtr: true, PtrSize: mir.PointerSize, Ptr: mir.Pointer{Prov: p, Offset: v.Lo}}
			}
			if !a.readOnly {
				a.mergeFrags()
				if p, ok := a.prov.GetPtr(off); ok {
					return mir.Scalar{IsPtr: true, PtrSize: mir.PointerSize, Ptr: mir.Pointer{Prov: p, Offset: v.Lo}}
				}
			}
			ecx.throwf("unable to read parts of a pointer from memory")
		}
		ecx.throwf("unable to turn pointer into integer")
	}
	return mir.Scalar{Int: ty.NewScalarInt(v, uint8(size))}
}

// writeScalar writes s (of size bytes) at off.
func (ecx *interp) writeScalar(a *allocation, off, size uint64, s mir.Scalar) {
	end := off + size
	a.clearProv(off, end)
	b := a.bytes[off:end]
	var v base.Uint128
	if s.IsPtr {
		if size != mir.PointerSize {
			base.Bugf("consteval: writing a pointer into %d bytes", size)
		}
		v.Lo = s.Ptr.Offset
		a.prov.InsertPtr(off, s.Ptr.Prov)
	} else {
		if uint64(s.Int.Size()) != size {
			base.Bugf("consteval: writing a %d-byte scalar into %d bytes", s.Int.Size(), size)
		}
		v = s.Int.Data()
	}
	switch size {
	case 1:
		b[0] = byte(v.Lo)
	case 2:
		binary.LittleEndian.PutUint16(b, uint16(v.Lo))
	case 4:
		binary.LittleEndian.PutUint32(b, uint32(v.Lo))
	case 8:
		binary.LittleEndian.PutUint64(b, v.Lo)
	case 16:
		binary.LittleEndian.PutUint64(b, v.Lo)
		binary.LittleEndian.PutUint64(b[8:], v.Hi)
	default:
		base.Bugf("consteval: scalar write of %d bytes", size)
	}
	a.setInit(off, end, true)
}

// writeUninit marks [off, off+size) uninitialized.
func (a *allocation) writeUninit(off, size uint64) {
	a.clearProv(off, off+size)
	a.setInit(off, off+size, false)
}

// memCopy copies size bytes count times from src to consecutive
// size-byte slots at dst, with init state and provenance (rustc
// mem_copy_repeatedly). Overlapping ranges are an error when
// nonoverlapping is set.
func (ecx *interp) memCopy(src, dst mir.Pointer, size, count uint64, nonoverlapping bool) {
	if size == 0 || count == 0 {
		return
	}
	of, total := bits.Mul64(size, count)
	if of != 0 || total > maxObjectSize {
		ecx.throwf("overflow computing total size of copy")
	}
	sa, soff := ecx.ptrAlloc(src, size, false)
	da, doff := ecx.ptrAlloc(dst, total, true)
	if sa == da && nonoverlapping && soff < doff+total && doff < soff+size {
		ecx.throwf("`copy_nonoverlapping` called on overlapping ranges")
	}
	// Snapshot what the source contributes before writing anything.
	srcBytes := sa.bytes[soff : soff+size]
	if sa == da {
		srcBytes = slices.Clone(srcBytes)
	}
	srcInit := sa.isInit(soff, soff+size)
	type run struct {
		s, e uint64
		init bool
	}
	var runs []run
	if !srcInit {
		sa.initRuns(soff, soff+size, func(s, e uint64, init bool) { runs = append(runs, run{s - soff, e - soff, init}) })
	}
	var ptrs []mir.ProvEntry
	var frags []mir.PointerFrag
	if !sa.prov.IsEmpty() {
		i, j := sa.ptrsIn(soff, soff+size)
		for _, p := range sa.prov.Ptrs[i:j] {
			if p.Offset >= soff && p.Offset+mir.PointerSize <= soff+size {
				ptrs = append(ptrs, mir.ProvEntry{Offset: p.Offset - soff, Prov: p.Prov})
				continue
			}
			for k := uint64(0); k < mir.PointerSize; k++ {
				o := p.Offset + k
				if o >= soff && o < soff+size {
					f := mir.PointerFrag{Offset: o - soff, Idx: uint8(k), Prov: p.Prov}
					copy(f.Bytes[:], sa.bytes[p.Offset:p.Offset+mir.PointerSize])
					frags = append(frags, f)
				}
			}
		}
		fi, fj := sa.fragsIn(soff, soff+size)
		for _, f := range sa.prov.Bytes[fi:fj] {
			f.Offset -= soff
			frags = append(frags, f)
		}
		slices.SortFunc(frags, func(x, y mir.PointerFrag) int { return cmpU64(x.Offset, y.Offset) })
	}

	da.clearProv(doff, doff+total)
	for i := uint64(0); i < count; i++ {
		copy(da.bytes[doff+i*size:], srcBytes)
	}
	if srcInit {
		da.setInit(doff, doff+total, true)
	} else {
		for i := uint64(0); i < count; i++ {
			base := doff + i*size
			for _, r := range runs {
				da.setInit(base+r.s, base+r.e, r.init)
			}
		}
	}
	if len(ptrs) > 0 {
		// The destination range has no provenance left: splice the
		// repeated entries in at their sorted position.
		i, _ := slices.BinarySearchFunc(da.prov.Ptrs, doff, func(p mir.ProvEntry, o uint64) int { return cmpU64(p.Offset, o) })
		mid := make([]mir.ProvEntry, 0, uint64(len(ptrs))*count)
		for k := uint64(0); k < count; k++ {
			for _, p := range ptrs {
				mid = append(mid, mir.ProvEntry{Offset: doff + k*size + p.Offset, Prov: p.Prov})
			}
		}
		da.prov.Ptrs = slices.Insert(da.prov.Ptrs, i, mid...)
	}
	for k := uint64(0); k < count; k++ {
		for _, f := range frags {
			f.Offset += doff + k*size
			da.insertFrag(f)
		}
	}
}

// writeBytes writes b at p.
func (ecx *interp) writeBytes(p mir.Pointer, b []byte) {
	a, off := ecx.ptrAlloc(p, uint64(len(b)), true)
	if a == nil {
		return
	}
	a.clearProv(off, off+uint64(len(b)))
	copy(a.bytes[off:], b)
	a.setInit(off, off+uint64(len(b)), true)
}

// readBytes returns n initialized, provenance-free bytes at p.
func (ecx *interp) readBytes(p mir.Pointer, n uint64) []byte {
	a, off := ecx.ptrAlloc(p, n, false)
	if a == nil {
		return nil
	}
	if !a.isInit(off, off+n) {
		ecx.throwf("using uninitialized data, but this operation requires initialized memory")
	}
	if a.hasProv(off, off+n) {
		ecx.throwf("unable to turn pointer into integer")
	}
	return a.bytes[off : off+n]
}

// fnPtr returns a pointer to function instance i (rustc fn_ptr).
func (ecx *interp) fnPtr(i ty.Instance) mir.Pointer {
	id := ecx.tcx.AllocMap().ReserveAndSetFnAlloc(i, 0)
	return mir.Pointer{Prov: mir.ProvenanceOf(id)}
}

// ptrFn returns the function a function pointer points to (rustc
// get_ptr_fn).
func (ecx *interp) ptrFn(p mir.Pointer) ty.Instance {
	if p.Prov == 0 || p.Offset != 0 {
		ecx.throwf("using %#x as function pointer but it does not point to a function", p.Offset)
	}
	ga, ok := ecx.tcx.AllocMap().TryGet(p.Prov.AllocId())
	if !ok || ga.Kind != mir.GlobalFunction {
		ecx.throwf("using %v as function pointer but it does not point to a function", p.Prov.AllocId())
	}
	return ga.Instance
}

// vtablePtr returns a pointer to the vtable of t for the trait object
// type dyn (rustc get_vtable_ptr).
func (ecx *interp) vtablePtr(t *ty.Ty, preds ty.ExistentialPredicates) mir.Pointer {
	id := ecx.tcx.AllocMap().ReserveAndSetVTableAlloc(t, preds, 0)
	return mir.Pointer{Prov: mir.ProvenanceOf(id)}
}

// ptrVtable returns the concrete type and trait object predicates of a
// vtable pointer (rustc get_ptr_vtable_ty).
func (ecx *interp) ptrVtable(p mir.Pointer) (*ty.Ty, ty.ExistentialPredicates) {
	if p.Prov == 0 || p.Offset != 0 {
		ecx.throwf("using %#x as vtable pointer but it does not point to a vtable", p.Offset)
	}
	ga, ok := ecx.tcx.AllocMap().TryGet(p.Prov.AllocId())
	if !ok || ga.Kind != mir.GlobalVTable {
		ecx.throwf("using %v as vtable pointer but it does not point to a vtable", p.Prov.AllocId())
	}
	return ga.Ty, ga.Preds
}
