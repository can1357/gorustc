package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/ty"
)

// codegenEnv is the typing env of all code generation (rustc
// TypingEnv::fully_monomorphized in codegen mode: coroutine layouts are
// available).
var codegenEnv = ty.TypingEnv{Mode: ty.Codegen}

// val is an immediate scalar value: one backend value, or for 128-bit
// integers its two 64-bit halves (lo, hi). backend has no 128-bit type;
// every i128/u128 scalar is a pair of I64 values everywhere (SSA values,
// variables, call arguments), and 16 little-endian bytes in memory.
type val struct{ lo, hi backend.Value }

// single wraps a non-wide backend value.
func single(v backend.Value) val { return val{lo: v} }

// wide reports whether v is a 128-bit value.
func (v val) wide() bool { return v.hi.IsValid() }

// scalarType returns the backend type of a layout scalar and whether it is
// a 128-bit integer represented as two I64 halves.
func scalarType(s layout.Scalar, span base.Span) (backend.Type, bool) {
	return primType(s.Value, span)
}

// primType maps a layout primitive to its backend type.
func primType(p layout.Primitive, span base.Span) (backend.Type, bool) {
	switch p.Kind {
	case layout.PrimInt:
		switch p.Int {
		case layout.I8:
			return backend.I8, false
		case layout.I16:
			return backend.I16, false
		case layout.I32:
			return backend.I32, false
		case layout.I64:
			return backend.I64, false
		}
		return backend.I64, true
	case layout.PrimFloat:
		switch p.Float {
		case layout.F32:
			return backend.F32, false
		case layout.F64:
			return backend.F64, false
		}
		base.Unsupportedf(span, "codegen: %s values are not supported by the backend", p.Float.TyStr())
	}
	return backend.Ptr, false
}

// regType maps an ABI cast register to the backend type that carries it.
// Integer registers of odd sizes (Rust-ABI casts of small aggregates, SysV
// eightbyte remainders) use the next wider integer type.
func regType(r layout.Reg, span base.Span) backend.Type {
	switch r.Kind {
	case layout.RegInteger:
		switch {
		case r.Size <= 1:
			return backend.I8
		case r.Size <= 2:
			return backend.I16
		case r.Size <= 4:
			return backend.I32
		case r.Size <= 8:
			return backend.I64
		}
	case layout.RegFloat:
		switch r.Size {
		case 4:
			return backend.F32
		case 8:
			return backend.F64
		}
	}
	base.Unsupportedf(span, "codegen: ABI register %v is not supported by the backend", r)
	return backend.InvalidType
}

// opKind is the variant of an operandRef (rustc OperandValue).
type opKind uint8

const (
	// opZST: a zero-sized value; no data.
	opZST opKind = iota
	// opImm: a Scalar-layout value in a.
	opImm
	// opPair: a ScalarPair-layout value in a and b.
	opPair
	// opRef: a value in memory at ref.
	opRef
)

// placeValue is an address with optional metadata (for unsized places) and
// the known alignment of the address (rustc PlaceValue). Loads and stores
// of the backend never require alignment, so align only matters for
// propagation into unsized-field projections and copies.
type placeValue struct {
	ptr   backend.Value
	meta  backend.Value // invalid for thin places
	align layout.Align
}

// placeRef is a place of a known layout (rustc PlaceRef).
type placeRef struct {
	placeValue
	layout layout.TyAndLayout
}

// operandRef is a value of a known layout (rustc OperandRef).
type operandRef struct {
	kind   opKind
	a, b   val
	ref    placeValue
	layout layout.TyAndLayout
}

// zstOperand returns the zero-sized operand of l.
func zstOperand(l layout.TyAndLayout) operandRef { return operandRef{kind: opZST, layout: l} }

// immOperand returns an immediate operand.
func immOperand(v val, l layout.TyAndLayout) operandRef {
	return operandRef{kind: opImm, a: v, layout: l}
}

// pairOperand returns a pair operand.
func pairOperand(a, b val, l layout.TyAndLayout) operandRef {
	return operandRef{kind: opPair, a: a, b: b, layout: l}
}

// immediate returns the value of an immediate operand.
func (o operandRef) immediate() val {
	if o.kind != opImm {
		base.Bugf("codegen: not an immediate operand: %v (%d)", o.layout.Ty, o.kind)
	}
	return o.a
}

// pair returns the two values of a pair operand.
func (o operandRef) pair() (val, val) {
	if o.kind != opPair {
		base.Bugf("codegen: not a pair operand: %v (%d)", o.layout.Ty, o.kind)
	}
	return o.a, o.b
}
