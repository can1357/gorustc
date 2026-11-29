package mirxform

// The symbolic values of GVN (rustc gvn.rs Value, ValueSet).

import (
	"hash/maphash"
	"slices"

	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// vnIndex numbers a symbolic value (rustc VnIndex).
type vnIndex uint32

// noVn is the absent value (rustc Option<VnIndex>::None).
const noVn vnIndex = ^vnIndex(0)

// vnKind is the variant of a vnValue (rustc gvn::Value).
type vnKind uint8

const (
	// vnOpaque: a value about which nothing is known (unique).
	vnOpaque vnKind = iota
	// vnArgument: the value of an argument (unique).
	vnArgument
	// vnConstant: konst; unique if its evaluation is not deterministic.
	vnConstant
	// vnAggregate: fields list of variant idx (tuples, closures,
	// structs, enums; not unions).
	vnAggregate
	// vnUnion: field a of union field idx.
	vnUnion
	// vnRawPtr: a raw pointer built from thin pointer a and metadata b.
	vnRawPtr
	// vnRepeat: `[a; count]`.
	vnRepeat
	// vnAddress: the address of a place (unique provenance): a local
	// (idx) or the deref of pointer a (addrDeref), then proj (no
	// Deref); op is the address kind.
	vnAddress
	// vnProjection: the value of projecting a by elem.
	vnProjection
	// vnDiscriminant: the discriminant of a.
	vnDiscriminant
	// vnRuntimeChecks: the runtime checks flag op.
	vnRuntimeChecks
	// vnUnaryOp: op applied to a.
	vnUnaryOp
	// vnBinaryOp: op applied to a and b.
	vnBinaryOp
	// vnCast: a cast by cast.
	vnCast
)

// addressKind is rustc gvn::AddressKind packed in vnValue.op: a reference
// with a borrow kind, or a raw pointer with a raw pointer kind.
const (
	addrRefShared uint8 = iota
	addrRefMut
	addrRawMut
	addrRawConst
	addrRawFake
)

// vnElem is a projection of a symbolic value (rustc ProjectionElem<VnIndex,
// T>): Index holds a value, and ty is the field/cast type in address
// projections and nil in value projections.
type vnElem struct {
	kind      mir.ProjectionKind
	fromEnd   bool
	index     uint32
	vn        vnIndex
	offset    uint64
	minLength uint64
	name      string
	ty        *ty.Ty
}

// isStableOffset is rustc ProjectionElem::is_stable_offset.
func (e vnElem) isStableOffset() bool { return e.kind != mir.ProjDeref && e.kind != mir.ProjIndex }

// placeElem converts e back to a place projection with index local l.
func (e vnElem) placeElem(l mir.Local) mir.PlaceElem {
	return mir.PlaceElem{Kind: e.kind, FromEnd: e.fromEnd, Index: e.index, Local: l, Offset: e.offset, MinLength: e.minLength, Name: e.name, Ty: e.ty}
}

// vnElemOf converts a place projection whose Index local has value vn.
func vnElemOf(p mir.PlaceElem, vn vnIndex, keepTy bool) vnElem {
	e := vnElem{kind: p.Kind, fromEnd: p.FromEnd, index: p.Index, offset: p.Offset, minLength: p.MinLength, name: p.Name}
	if p.Kind == mir.ProjIndex {
		e.vn = vn
	}
	if keepTy {
		e.ty = p.Ty
	}
	return e
}

// vnKey is the comparable part of a symbolic value.
type vnKey struct {
	kind      vnKind
	op        uint8
	addrDeref bool
	a, b      vnIndex
	idx       uint32
	elem      vnElem
	cast      mir.CastKind
	konst     mir.Const
	count     *ty.Const
}

// vnValue is a symbolic value (rustc gvn::Value). list holds the fields of
// an Aggregate, proj the projection of an Address.
type vnValue struct {
	vnKey
	list []vnIndex
	proj []vnElem
}

func (v *vnValue) equal(o *vnValue) bool {
	return v.vnKey == o.vnKey && slices.Equal(v.list, o.list)
}

var gvnSeed = maphash.MakeSeed()

// valueSet interns (value, type) pairs as vnIndex numbers (rustc
// ValueSet). Opaque values, addresses and non-deterministic constants are
// unique and never hashed.
type valueSet struct {
	// table is an open-addressing hash table of indices+1 (0 = empty).
	table  []uint32
	used   int
	hashes []uint64
	values []vnValue
	types  []*ty.Ty
}

func newValueSet(n int) *valueSet {
	return &valueSet{hashes: make([]uint64, 0, n), values: make([]vnValue, 0, n), types: make([]*ty.Ty, 0, n)}
}

// insertUnique adds a value without deduplication.
func (s *valueSet) insertUnique(t *ty.Ty, v vnValue) vnIndex {
	s.hashes = append(s.hashes, 0)
	s.values = append(s.values, v)
	s.types = append(s.types, t)
	return vnIndex(len(s.values) - 1)
}

func hashValue(t *ty.Ty, v *vnValue) uint64 {
	var h maphash.Hash
	h.SetSeed(gvnSeed)
	maphash.WriteComparable(&h, v.vnKey)
	maphash.WriteComparable(&h, t)
	for _, f := range v.list {
		maphash.WriteComparable(&h, f)
	}
	return h.Sum64()
}

// insert interns (t, v) and reports whether it is new.
func (s *valueSet) insert(t *ty.Ty, v vnValue) (vnIndex, bool) {
	hash := hashValue(t, &v)
	if 2*(s.used+1) > len(s.table) {
		s.grow()
	}
	mask := uint64(len(s.table) - 1)
	for i := hash & mask; ; i = (i + 1) & mask {
		e := s.table[i]
		if e == 0 {
			idx := s.insertUnique(t, v)
			s.hashes[idx] = hash
			s.table[i] = uint32(idx) + 1
			s.used++
			return idx, true
		}
		idx := vnIndex(e - 1)
		if s.hashes[idx] == hash && s.types[idx] == t && s.values[idx].equal(&v) {
			return idx, false
		}
	}
}

func (s *valueSet) grow() {
	n := max(16, 2*len(s.table))
	old := s.table
	s.table = make([]uint32, n)
	mask := uint64(n - 1)
	for _, e := range old {
		if e == 0 {
			continue
		}
		i := s.hashes[e-1] & mask
		for s.table[i] != 0 {
			i = (i + 1) & mask
		}
		s.table[i] = e
	}
}
