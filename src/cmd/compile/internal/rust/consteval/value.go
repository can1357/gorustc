package consteval

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Interpreter values (rustc interpret/operand.rs and place.rs data types).
// All of them are plain values: the interpreter's hot paths never allocate
// to represent an operand or a place.

// immKind is the variant of an [immediate].
type immKind uint8

const (
	// immUninit: an uninitialized value (also the value of every ZST).
	immUninit immKind = iota
	// immScalar: one scalar.
	immScalar
	// immPair: two scalars (wide pointers, (T, bool) results, ...).
	immPair
)

// immediate is a value held outside of memory (rustc Immediate).
type immediate struct {
	kind immKind
	a, b mir.Scalar
}

func immFromScalar(s mir.Scalar) immediate { return immediate{kind: immScalar, a: s} }

func immFromPair(a, b mir.Scalar) immediate { return immediate{kind: immPair, a: a, b: b} }

// mplace is a place in memory: a pointer and, for unsized places, the
// metadata of the wide pointer to it (rustc MemPlace).
type mplace struct {
	ptr     mir.Pointer
	meta    mir.Scalar
	hasMeta bool
}

// opTy is an operand: an immediate or a place in memory, with its layout
// (rustc OpTy).
type opTy struct {
	lay   layout.TyAndLayout
	isImm bool
	imm   immediate
	mp    mplace
}

func immOp(imm immediate, l layout.TyAndLayout) opTy { return opTy{lay: l, isImm: true, imm: imm} }

func scalarOp(s mir.Scalar, l layout.TyAndLayout) opTy { return immOp(immFromScalar(s), l) }

func memOp(mp mplace, l layout.TyAndLayout) opTy { return opTy{lay: l, mp: mp} }

// placeTy is a place: a local of a frame that is not (yet) in memory, or a
// place in memory (rustc PlaceTy, without rustc's projected-local offsets:
// projecting into a local forces it into memory, as rustc does for every
// write through such a projection).
type placeTy struct {
	lay     layout.TyAndLayout
	isLocal bool
	frame   int
	local   mir.Local
	mp      mplace
}

func memPlace(mp mplace, l layout.TyAndLayout) placeTy { return placeTy{lay: l, mp: mp} }

// isImmLayout reports whether values of l are represented as immediates
// (rustc read_immediate_raw succeeding): initialized Scalar / ScalarPair
// reprs and sized ZSTs.
func isImmLayout(l layout.TyAndLayout) bool {
	switch l.BackendRepr.Kind {
	case layout.ReprScalar:
		return !l.BackendRepr.A.Union
	case layout.ReprScalarPair:
		return !l.BackendRepr.A.Union && !l.BackendRepr.B.Union
	}
	return l.IsSized() && l.Size == 0
}

// scalarFromU64 returns the size-byte integer scalar v (truncated).
func scalarFromUint(v base.Uint128, size uint64) mir.Scalar {
	return mir.Scalar{Int: ty.NewScalarInt(v, uint8(size))}
}

func scalarFromInt(s ty.ScalarInt) mir.Scalar { return mir.Scalar{Int: s} }

func scalarFromUsize(v uint64) mir.Scalar { return mir.ScalarFromTargetUsize(v) }

// ptrScalar returns the scalar of pointer p (an integer address when p has
// no provenance).
func ptrScalar(p mir.Pointer) mir.Scalar { return mir.ScalarFromPointer(p) }

// wrappingOffset returns p moved by delta bytes, wrapping around.
func wrappingOffset(p mir.Pointer, delta uint64) mir.Pointer {
	p.Offset += delta
	return p
}

// toRef turns a place in memory into the (possibly wide) pointer value
// referring to it (rustc MPlaceTy::to_ref).
func (mp mplace) toRef() immediate {
	if mp.hasMeta {
		return immFromPair(ptrScalar(mp.ptr), mp.meta)
	}
	return immFromScalar(ptrScalar(mp.ptr))
}
