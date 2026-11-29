package mir

import (
	"encoding/binary"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// PointerSize is the size of a pointer in bytes on the only target.
const PointerSize = 8

// AllocId names a global allocation (rustc AllocId). Ids start at 1; 0 is
// "no allocation". Ids are allocated concurrently, so their numeric values
// differ from run to run: nothing observable may depend on them (symbol
// names of anonymous allocations must come from content or from the
// requesting item, not from the id).
type AllocId uint64

// String formats the id as rustc does: `allocN`.
func (a AllocId) String() string { return "alloc" + strconv.FormatUint(uint64(a), 10) }

const (
	provImmutableMask = 1 << 63
	provSharedRefMask = 1 << 62
	provAllocIdMask   = ^uint64(provImmutableMask | provSharedRefMask)
)

// CtfeProvenance is the provenance of a pointer produced by const eval: an
// AllocId plus the "immutable" and "shared reference" flags packed in the
// high bits (rustc CtfeProvenance). The zero value means "no provenance".
type CtfeProvenance uint64

// ProvenanceOf returns the provenance for id without flags.
func ProvenanceOf(id AllocId) CtfeProvenance {
	if uint64(id)&^provAllocIdMask != 0 || id == 0 {
		base.Bugf("mir: AllocId %d cannot be used as provenance", id)
	}
	return CtfeProvenance(id)
}

// AllocId returns the allocation the provenance points into.
func (p CtfeProvenance) AllocId() AllocId { return AllocId(uint64(p) & provAllocIdMask) }

// Immutable reports whether the pointer is known to point to immutable
// memory.
func (p CtfeProvenance) Immutable() bool { return uint64(p)&provImmutableMask != 0 }

// SharedRef reports whether the pointer was derived from a shared
// reference.
func (p CtfeProvenance) SharedRef() bool { return uint64(p)&provSharedRefMask != 0 }

// AsImmutable returns p marked immutable (which implies shared-ref).
func (p CtfeProvenance) AsImmutable() CtfeProvenance {
	return p | provImmutableMask | provSharedRefMask
}

// AsSharedRef returns p marked as derived from a shared reference.
func (p CtfeProvenance) AsSharedRef() CtfeProvenance { return p | provSharedRefMask }

// Pointer is a pointer in const-eval memory: a provenance and an offset
// into its allocation (rustc Pointer<CtfeProvenance>). With zero
// provenance, Offset is an absolute address.
type Pointer struct {
	Prov   CtfeProvenance
	Offset uint64
}

// Scalar is a primitive value: an integer of up to 16 bytes, or a pointer
// of PtrSize bytes (rustc Scalar). It is comparable.
type Scalar struct {
	IsPtr   bool
	PtrSize uint8
	Int     ty.ScalarInt
	Ptr     Pointer
}

// ScalarFromInt returns Scalar::Int(s).
func ScalarFromInt(s ty.ScalarInt) Scalar { return Scalar{Int: s} }

// ScalarFromPointer returns a pointer scalar.
func ScalarFromPointer(p Pointer) Scalar {
	if p.Prov == 0 {
		return Scalar{Int: ty.NewScalarInt(base.U128From64(p.Offset), PointerSize)}
	}
	return Scalar{IsPtr: true, PtrSize: PointerSize, Ptr: p}
}

// ScalarFromUint returns the size-byte integer scalar v.
func ScalarFromUint(v base.Uint128, size uint8) Scalar {
	if v.Truncate(uint(size)*8) != v {
		base.Bugf("mir: unsigned value %v does not fit in %d bytes", v, size)
	}
	return Scalar{Int: ty.NewScalarInt(v, size)}
}

// ScalarFromInt128 returns the size-byte scalar of the signed value v
// (sign-extended to 128 bits).
func ScalarFromInt128(v base.Uint128, size uint8) Scalar {
	if v.Truncate(uint(size)*8).SignExtend(uint(size)*8) != v {
		base.Bugf("mir: signed value %v does not fit in %d bytes", v, size)
	}
	return Scalar{Int: ty.NewScalarInt(v, size)}
}

// ScalarFromBool returns the bool scalar.
func ScalarFromBool(b bool) Scalar { return Scalar{Int: ty.ScalarIntFromBool(b)} }

// ScalarFromChar returns the char scalar.
func ScalarFromChar(c rune) Scalar { return Scalar{Int: ty.ScalarIntFromChar(c)} }

// ScalarFromU64 returns the u64 scalar.
func ScalarFromU64(v uint64) Scalar { return Scalar{Int: ty.NewScalarInt(base.U128From64(v), 8)} }

// ScalarFromTargetUsize returns the usize scalar.
func ScalarFromTargetUsize(v uint64) Scalar {
	return Scalar{Int: ty.NewScalarInt(base.U128From64(v), PointerSize)}
}

// NullPtr is the null pointer scalar.
var NullPtr = ScalarFromTargetUsize(0)

// Size returns the size of the scalar in bytes.
func (s Scalar) Size() uint8 {
	if s.IsPtr {
		return s.PtrSize
	}
	return s.Int.Size()
}

// TryToScalarInt returns the integer of an Int scalar.
func (s Scalar) TryToScalarInt() (ty.ScalarInt, bool) { return s.Int, !s.IsPtr }

// TryToBits returns the bits of an Int scalar of exactly size bytes.
func (s Scalar) TryToBits(size uint64) (base.Uint128, bool) {
	if s.IsPtr || uint64(s.Int.Size()) != size {
		return base.Uint128{}, false
	}
	return s.Int.Data(), true
}

// TryToBool returns the value of a bool scalar.
func (s Scalar) TryToBool() (bool, bool) {
	b, ok := s.TryToBits(1)
	if !ok || b.Hi != 0 || b.Lo > 1 {
		return false, false
	}
	return b.Lo == 1, true
}

// TryToTargetUsize returns the value of a usize-sized Int scalar.
func (s Scalar) TryToTargetUsize() (uint64, bool) {
	b, ok := s.TryToBits(PointerSize)
	return b.Lo, ok
}

// ToPointer returns the scalar as a pointer (integers become absolute
// addresses with no provenance).
func (s Scalar) ToPointer() Pointer {
	if s.IsPtr {
		return s.Ptr
	}
	return Pointer{Offset: s.Int.Data().Lo}
}

// ---------------------------------------------------------------------------
// Constant values

// ConstValueKind is the variant of a [ConstValue].
type ConstValueKind uint8

const (
	// ConstValScalar: Scalar.
	ConstValScalar ConstValueKind = iota
	// ConstValZeroSized: a value of a zero-sized type.
	ConstValZeroSized
	// ConstValSlice: a wide reference to the start of memory allocation
	// AllocId with metadata Meta (`&str`/`&[T]` literals).
	ConstValSlice
	// ConstValIndirect: the value is stored in allocation AllocId at
	// Offset.
	ConstValIndirect
)

// ConstValue is an evaluated constant (rustc mir::ConstValue). It is
// comparable.
type ConstValue struct {
	Kind    ConstValueKind
	Scalar  Scalar
	AllocId AllocId
	// Meta: the metadata of a Slice; Offset: the offset of an Indirect.
	Meta   uint64
	Offset uint64
}

// ZeroSizedValue is ConstValue::ZeroSized.
var ZeroSizedValue = ConstValue{Kind: ConstValZeroSized}

// ScalarValue returns ConstValue::Scalar(s).
func ScalarValue(s Scalar) ConstValue { return ConstValue{Kind: ConstValScalar, Scalar: s} }

// SliceValue returns ConstValue::Slice.
func SliceValue(id AllocId, meta uint64) ConstValue {
	return ConstValue{Kind: ConstValSlice, AllocId: id, Meta: meta}
}

// IndirectValue returns ConstValue::Indirect.
func IndirectValue(id AllocId, offset uint64) ConstValue {
	return ConstValue{Kind: ConstValIndirect, AllocId: id, Offset: offset}
}

// ConstValueFromBool returns the bool value.
func ConstValueFromBool(b bool) ConstValue { return ScalarValue(ScalarFromBool(b)) }

// ConstValueFromU64 returns the u64 value.
func ConstValueFromU64(v uint64) ConstValue { return ScalarValue(ScalarFromU64(v)) }

// ConstValueFromTargetUsize returns the usize value.
func ConstValueFromTargetUsize(v uint64) ConstValue {
	return ScalarValue(ScalarFromTargetUsize(v))
}

// TryToScalar returns the scalar of a Scalar value.
func (v ConstValue) TryToScalar() (Scalar, bool) { return v.Scalar, v.Kind == ConstValScalar }

// TryToScalarInt returns the integer of an integer Scalar value.
func (v ConstValue) TryToScalarInt() (ty.ScalarInt, bool) {
	if v.Kind != ConstValScalar {
		return ty.ScalarInt{}, false
	}
	return v.Scalar.TryToScalarInt()
}

// TryToBits returns the bits of an integer value of size bytes.
func (v ConstValue) TryToBits(size uint64) (base.Uint128, bool) {
	if v.Kind != ConstValScalar {
		return base.Uint128{}, false
	}
	return v.Scalar.TryToBits(size)
}

// TryToBool returns the value of a bool constant.
func (v ConstValue) TryToBool() (bool, bool) {
	if v.Kind != ConstValScalar {
		return false, false
	}
	return v.Scalar.TryToBool()
}

// TryToTargetUsize returns the value of a usize constant.
func (v ConstValue) TryToTargetUsize() (uint64, bool) {
	if v.Kind != ConstValScalar {
		return 0, false
	}
	return v.Scalar.TryToTargetUsize()
}

// ConstAlloc is the result of evaluating a constant to memory: the
// allocation holding the value and its type (rustc ConstAlloc).
type ConstAlloc struct {
	AllocId AllocId
	Ty      *ty.Ty
}

// GlobalId identifies a constant to evaluate: an instance of a const,
// static or const fn body and optionally one of its promoteds (rustc
// GlobalId). It is comparable.
type GlobalId struct {
	Instance ty.Instance
	Promoted OptPromoted
}

// GlobalIdInEnv is a [GlobalId] evaluated in a typing env (rustc
// PseudoCanonicalInput<GlobalId>), the key of the const-eval queries.
type GlobalIdInEnv struct {
	Env ty.TypingEnv
	Id  GlobalId
}

// ErrorHandledKind distinguishes const-eval failures.
type ErrorHandledKind uint8

const (
	// TooGeneric: the constant depends on generic parameters that are
	// not known yet; evaluation must be retried after
	// monomorphization.
	TooGeneric ErrorHandledKind = iota + 1
	// Reported: evaluation failed and an error was reported.
	Reported
)

// ErrorHandled is a failed const evaluation (rustc ErrorHandled). Results
// return a nil *ErrorHandled on success.
type ErrorHandled struct {
	Kind ErrorHandledKind
	Span base.Span
	// Msg describes a Reported error.
	Msg string
}

func (e *ErrorHandled) Error() string {
	if e.Kind == TooGeneric {
		return "constant is too generic to evaluate"
	}
	if e.Msg != "" {
		return "evaluation of constant failed: " + e.Msg
	}
	return "evaluation of constant failed"
}

// WithSpan returns e with its span replaced if s is not dummy.
func (e *ErrorHandled) WithSpan(s base.Span) *ErrorHandled {
	if e == nil || s.IsDummy() {
		return e
	}
	c := *e
	c.Span = s
	return &c
}

// ---------------------------------------------------------------------------
// Allocations

// InitMask records which bytes of an allocation are initialized (rustc
// InitMask). Uniform masks need no storage.
type InitMask struct {
	size    uint64
	uniform bool     // state when blocks == nil
	blocks  []uint64 // bit i: byte i initialized
}

// NewInitMask returns a mask of size bytes, all initialized or not.
func NewInitMask(size uint64, init bool) InitMask { return InitMask{size: size, uniform: init} }

// Size returns the number of bytes covered.
func (m *InitMask) Size() uint64 { return m.size }

// Get reports whether byte i is initialized.
func (m *InitMask) Get(i uint64) bool {
	if m.blocks == nil {
		return m.uniform
	}
	return m.blocks[i/64]&(1<<(i%64)) != 0
}

func (m *InitMask) materialize() {
	if m.blocks != nil {
		return
	}
	m.blocks = make([]uint64, (m.size+63)/64)
	if m.uniform {
		for i := range m.blocks {
			m.blocks[i] = ^uint64(0)
		}
	}
}

// SetRange marks bytes [start, end) initialized or not.
func (m *InitMask) SetRange(start, end uint64, init bool) {
	if end > m.size {
		base.Bugf("mir: InitMask.SetRange %d..%d beyond size %d", start, end, m.size)
	}
	if start >= end {
		return
	}
	if m.blocks == nil {
		if m.uniform == init {
			return
		}
		if start == 0 && end == m.size {
			m.uniform = init
			return
		}
	}
	m.materialize()
	for i := start; i < end; i++ {
		if init {
			m.blocks[i/64] |= 1 << (i % 64)
		} else {
			m.blocks[i/64] &^= 1 << (i % 64)
		}
	}
}

// IsRangeInit reports whether [start, end) is fully initialized; if not it
// returns the first uninitialized run.
func (m *InitMask) IsRangeInit(start, end uint64) (ok bool, uninitStart, uninitEnd uint64) {
	ok = true
	m.Runs(start, end, func(s, e uint64, init bool) bool {
		if !init {
			ok, uninitStart, uninitEnd = false, s, e
			return false
		}
		return true
	})
	return
}

// Runs calls f with maximal runs [s, e) of equal initialization state
// within [start, end), in order, until f returns false. Code generation
// uses it to emit initialized bytes and undef/zero gaps.
func (m *InitMask) Runs(start, end uint64, f func(s, e uint64, init bool) bool) {
	if start >= end {
		return
	}
	if m.blocks == nil {
		f(start, end, m.uniform)
		return
	}
	s := start
	cur := m.Get(s)
	for i := start + 1; i < end; i++ {
		if b := m.Get(i); b != cur {
			if !f(s, i, cur) {
				return
			}
			s, cur = i, b
		}
	}
	f(s, end, cur)
}

// Clone returns an independent copy.
func (m InitMask) Clone() InitMask {
	m.blocks = slices.Clone(m.blocks)
	return m
}

// ProvEntry is pointer-sized provenance stored at Offset.
type ProvEntry struct {
	Offset uint64
	Prov   CtfeProvenance
}

// PointerFrag is one byte of a pointer stored at Offset: byte Idx of a
// pointer with Prov whose raw bytes are Bytes (rustc PointerFrag).
type PointerFrag struct {
	Offset uint64
	Idx    uint8
	Prov   CtfeProvenance
	Bytes  [8]byte
}

// ProvenanceMap records which bytes of an allocation hold pointers (rustc
// ProvenanceMap). Ptrs is sorted by offset; entries are at least a pointer
// size apart. Bytes holds byte-wise fragments of pointers, sorted by
// offset, and is usually empty.
type ProvenanceMap struct {
	Ptrs  []ProvEntry
	Bytes []PointerFrag
}

// GetPtr returns the pointer-sized provenance starting exactly at offset.
func (p *ProvenanceMap) GetPtr(offset uint64) (CtfeProvenance, bool) {
	i, ok := slices.BinarySearchFunc(p.Ptrs, offset, func(e ProvEntry, o uint64) int {
		switch {
		case e.Offset < o:
			return -1
		case e.Offset > o:
			return 1
		}
		return 0
	})
	if !ok {
		return 0, false
	}
	return p.Ptrs[i].Prov, true
}

// RangePtrs returns the pointer entries whose pointer overlaps [start,
// end).
func (p *ProvenanceMap) RangePtrs(start, end uint64) []ProvEntry {
	lo := uint64(0)
	if start >= PointerSize-1 {
		lo = start - (PointerSize - 1)
	}
	i, _ := slices.BinarySearchFunc(p.Ptrs, lo, func(e ProvEntry, o uint64) int {
		if e.Offset < o {
			return -1
		}
		if e.Offset > o {
			return 1
		}
		return 0
	})
	j := i
	for j < len(p.Ptrs) && p.Ptrs[j].Offset < end {
		j++
	}
	return p.Ptrs[i:j]
}

// InsertPtr records pointer provenance at offset, keeping Ptrs sorted.
func (p *ProvenanceMap) InsertPtr(offset uint64, prov CtfeProvenance) {
	i, ok := slices.BinarySearchFunc(p.Ptrs, offset, func(e ProvEntry, o uint64) int {
		if e.Offset < o {
			return -1
		}
		if e.Offset > o {
			return 1
		}
		return 0
	})
	if ok {
		p.Ptrs[i].Prov = prov
		return
	}
	p.Ptrs = slices.Insert(p.Ptrs, i, ProvEntry{offset, prov})
}

// IsEmpty reports whether no byte holds provenance.
func (p *ProvenanceMap) IsEmpty() bool { return len(p.Ptrs) == 0 && len(p.Bytes) == 0 }

// Clone returns an independent copy.
func (p ProvenanceMap) Clone() ProvenanceMap {
	return ProvenanceMap{Ptrs: slices.Clone(p.Ptrs), Bytes: slices.Clone(p.Bytes)}
}

// Allocation is a block of const-eval memory (rustc Allocation): raw
// bytes, which bytes are initialized, which hold pointers, alignment and
// mutability. Allocations reachable from a [GlobalAlloc] are immutable;
// the interpreter mutates only its own local allocations.
type Allocation struct {
	Bytes      []byte
	Init       InitMask
	Provenance ProvenanceMap
	Align      uint64
	Mutability ty.Mutability
}

// NewAllocation returns a zero-filled allocation of size bytes,
// uninitialized unless init.
func NewAllocation(size, align uint64, init bool, mut ty.Mutability) *Allocation {
	return &Allocation{Bytes: make([]byte, size), Init: NewInitMask(size, init), Align: align, Mutability: mut}
}

// AllocationFromBytes returns an initialized allocation holding a copy of
// b (rustc Allocation::from_bytes).
func AllocationFromBytes(b []byte, align uint64, mut ty.Mutability) *Allocation {
	return &Allocation{Bytes: slices.Clone(b), Init: NewInitMask(uint64(len(b)), true), Align: align, Mutability: mut}
}

// Size returns the size in bytes.
func (a *Allocation) Size() uint64 { return uint64(len(a.Bytes)) }

// RelocationIter calls f for every pointer-sized provenance entry in
// offset order, with the target-endian address bytes stored there
// interpreted as the offset into the target allocation (what code
// generation emits as a relocation with addend).
func (a *Allocation) RelocationIter(f func(offset uint64, prov CtfeProvenance, addend uint64)) {
	for _, e := range a.Provenance.Ptrs {
		f(e.Offset, e.Prov, binary.LittleEndian.Uint64(a.Bytes[e.Offset:e.Offset+PointerSize]))
	}
}

// Clone returns a deep copy (for the interpreter to mutate).
func (a *Allocation) Clone() *Allocation {
	return &Allocation{Bytes: slices.Clone(a.Bytes), Init: a.Init.Clone(), Provenance: a.Provenance.Clone(), Align: a.Align, Mutability: a.Mutability}
}

// contentKey encodes everything that makes two allocations equal.
func (a *Allocation) contentKey() string {
	b := make([]byte, 0, len(a.Bytes)+64)
	b = binary.LittleEndian.AppendUint64(b, a.Align)
	b = append(b, byte(a.Mutability))
	b = binary.LittleEndian.AppendUint64(b, uint64(len(a.Bytes)))
	b = append(b, a.Bytes...)
	a.Init.Runs(0, a.Size(), func(s, e uint64, init bool) bool {
		if !init {
			b = binary.LittleEndian.AppendUint64(b, s)
			b = binary.LittleEndian.AppendUint64(b, e)
		}
		return true
	})
	b = append(b, 0xff)
	for _, p := range a.Provenance.Ptrs {
		b = binary.LittleEndian.AppendUint64(b, p.Offset)
		b = binary.LittleEndian.AppendUint64(b, uint64(p.Prov))
	}
	b = append(b, 0xfe)
	for _, p := range a.Provenance.Bytes {
		b = binary.LittleEndian.AppendUint64(b, p.Offset)
		b = append(b, p.Idx)
		b = binary.LittleEndian.AppendUint64(b, uint64(p.Prov))
		b = append(b, p.Bytes[:]...)
	}
	return string(b)
}

// ---------------------------------------------------------------------------
// Global allocations

// GlobalAllocKind is the variant of a [GlobalAlloc].
type GlobalAllocKind uint8

const (
	// GlobalFunction: the address of function Instance.
	GlobalFunction GlobalAllocKind = iota
	// GlobalVTable: the vtable of Ty for the trait object type with
	// predicates Preds.
	GlobalVTable
	// GlobalStatic: the static Def (its memory is computed lazily).
	GlobalStatic
	// GlobalMemory: the interned allocation Memory.
	GlobalMemory
	// GlobalTypeId: the fake allocation of a TypeId of Ty.
	GlobalTypeId
)

// GlobalAlloc is what an AllocId refers to (rustc GlobalAlloc). It is
// comparable; Memory allocations are interned, so pointer equality is
// content equality.
type GlobalAlloc struct {
	Kind     GlobalAllocKind
	Instance ty.Instance
	Ty       *ty.Ty
	Preds    ty.ExistentialPredicates
	Def      base.DefId
	Memory   *Allocation
}

// AllocMap is the global allocation table of one compilation (rustc
// AllocMap plus the reserve_and_set_* family). It is safe for concurrent
// use. Obtain the compilation's map from middle (tcx.AllocMap()).
type AllocMap struct {
	next  atomic.Uint64
	mu    sync.RWMutex
	alloc map[AllocId]GlobalAlloc
	dedup map[dedupKey]AllocId

	internMu sync.Mutex
	interned map[string]*Allocation
}

type dedupKey struct {
	a    GlobalAlloc
	salt int
}

// NewAllocMap returns an empty table.
func NewAllocMap() *AllocMap {
	m := &AllocMap{alloc: make(map[AllocId]GlobalAlloc), dedup: make(map[dedupKey]AllocId), interned: make(map[string]*Allocation)}
	m.next.Store(1)
	return m
}

// Reserve returns a fresh id with no allocation yet (rustc
// reserve_alloc_id); call SetMemory or SetNestedStatic before it escapes
// a query.
func (m *AllocMap) Reserve() AllocId { return AllocId(m.next.Add(1) - 1) }

// ReserveAndSetDedup returns the id of a; equal allocations with equal
// salt share one id (rustc reserve_and_set_dedup). Mutable memory cannot
// be deduplicated.
func (m *AllocMap) ReserveAndSetDedup(a GlobalAlloc, salt int) AllocId {
	if a.Kind == GlobalMemory && a.Memory.Mutability == ty.Mut {
		base.Bugf("mir: trying to dedup-reserve mutable memory")
	}
	k := dedupKey{a, salt}
	m.mu.RLock()
	id, ok := m.dedup[k]
	m.mu.RUnlock()
	if ok {
		return id
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if id, ok := m.dedup[k]; ok {
		return id
	}
	id = m.Reserve()
	m.alloc[id] = a
	m.dedup[k] = id
	return id
}

// ReserveAndSetMemoryDedup returns the id for mem, shared with identical
// immutable memory (rustc reserve_and_set_memory_dedup).
func (m *AllocMap) ReserveAndSetMemoryDedup(mem *Allocation, salt int) AllocId {
	return m.ReserveAndSetDedup(GlobalAlloc{Kind: GlobalMemory, Memory: m.Intern(mem)}, salt)
}

// ReserveAndSetStaticAlloc returns the id of static def.
func (m *AllocMap) ReserveAndSetStaticAlloc(def base.DefId) AllocId {
	return m.ReserveAndSetDedup(GlobalAlloc{Kind: GlobalStatic, Def: def}, 0)
}

// ReserveAndSetFnAlloc returns the id of function instance i.
func (m *AllocMap) ReserveAndSetFnAlloc(i ty.Instance, salt int) AllocId {
	return m.ReserveAndSetDedup(GlobalAlloc{Kind: GlobalFunction, Instance: i}, salt)
}

// ReserveAndSetVTableAlloc returns the id of the vtable of t for dyn type
// preds.
func (m *AllocMap) ReserveAndSetVTableAlloc(t *ty.Ty, preds ty.ExistentialPredicates, salt int) AllocId {
	return m.ReserveAndSetDedup(GlobalAlloc{Kind: GlobalVTable, Ty: t, Preds: preds}, salt)
}

// ReserveAndSetTypeIdAlloc returns the id of the TypeId of t.
func (m *AllocMap) ReserveAndSetTypeIdAlloc(t *ty.Ty) AllocId {
	return m.ReserveAndSetDedup(GlobalAlloc{Kind: GlobalTypeId, Ty: t}, 0)
}

// ReserveAndSetMemoryAlloc returns a fresh id for mem even if identical
// memory already has one (statics with equal content are distinct).
func (m *AllocMap) ReserveAndSetMemoryAlloc(mem *Allocation) AllocId {
	id := m.Reserve()
	m.SetMemory(id, mem)
	return id
}

// SetMemory points a reserved id at mem.
func (m *AllocMap) SetMemory(id AllocId, mem *Allocation) {
	m.set(id, GlobalAlloc{Kind: GlobalMemory, Memory: m.Intern(mem)})
}

// SetNestedStatic points a reserved id at the nested static def.
func (m *AllocMap) SetNestedStatic(id AllocId, def base.DefId) {
	m.set(id, GlobalAlloc{Kind: GlobalStatic, Def: def})
}

func (m *AllocMap) set(id AllocId, a GlobalAlloc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.alloc[id]; ok {
		base.Bugf("mir: %v set twice", id)
	}
	m.alloc[id] = a
}

// TryGet returns the allocation of id, false if id is dangling.
func (m *AllocMap) TryGet(id AllocId) (GlobalAlloc, bool) {
	m.mu.RLock()
	a, ok := m.alloc[id]
	m.mu.RUnlock()
	return a, ok
}

// Get returns the allocation of id.
func (m *AllocMap) Get(id AllocId) GlobalAlloc {
	a, ok := m.TryGet(id)
	if !ok {
		base.Bugf("mir: could not find allocation for %v", id)
	}
	return a
}

// Intern returns the canonical allocation equal to a (rustc
// ConstAllocation interning). The result must not be modified.
func (m *AllocMap) Intern(a *Allocation) *Allocation {
	k := a.contentKey()
	m.internMu.Lock()
	defer m.internMu.Unlock()
	if c, ok := m.interned[k]; ok {
		return c
	}
	m.interned[k] = a
	return a
}

// EvalToAllocationResult is the result of eval_to_allocation_raw: the
// allocation holding the value, or an error.
type EvalToAllocationResult struct {
	Alloc ConstAlloc
	Err   *ErrorHandled
}

// EvalToConstValueResult is the result of eval_to_const_value_raw.
type EvalToConstValueResult struct {
	Value ConstValue
	Err   *ErrorHandled
}

// EvalStaticInitializerResult is the result of eval_static_initializer:
// the interned memory of the static's initial value, or an error.
type EvalStaticInitializerResult struct {
	Alloc *Allocation
	Err   *ErrorHandled
}

// EvalToValTreeResult is the result of eval_to_valtree. On success
// NonSupportedTy is nil and ValTree holds the value; if the value has no
// value-tree representation, NonSupportedTy is the offending type (rustc
// ValTreeCreationError::NonSupportedType). The other valtree creation
// failures (too many nodes, invalid or cyclic constants) are reported
// errors.
type EvalToValTreeResult struct {
	ValTree        ty.ValTree
	NonSupportedTy *ty.Ty
	Err            *ErrorHandled
}
