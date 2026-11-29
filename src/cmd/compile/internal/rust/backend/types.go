package backend

import (
	"fmt"
	"strings"
	"sync"
)

// Type is a scalar machine type. Aggregates never appear as values: they
// live in memory and are addressed through Ptr values.
type Type uint8

// The scalar types. Integer types carry no signedness; operations choose
// signed or unsigned interpretation. Ptr is a 64-bit address and may be used
// wherever I64 is accepted (and vice versa through PtrToInt / IntToPtr).
const (
	InvalidType Type = iota
	I8
	I16
	I32
	I64
	F32
	F64
	Ptr
	numTypes
)

// Size returns the size of t in bytes.
func (t Type) Size() int64 {
	switch t {
	case I8:
		return 1
	case I16:
		return 2
	case I32, F32:
		return 4
	case I64, F64, Ptr:
		return 8
	}
	panic(fmt.Sprintf("backend: Size of invalid type %d", t))
}

// Bits returns the width of t in bits.
func (t Type) Bits() int64 { return 8 * t.Size() }

// IsInt reports whether t is an integer type (Ptr counts as an integer).
func (t Type) IsInt() bool { return t >= I8 && t <= I64 || t == Ptr }

// IsFloat reports whether t is F32 or F64.
func (t Type) IsFloat() bool { return t == F32 || t == F64 }

// String returns the type name (i8, i16, i32, i64, f32, f64, ptr).
func (t Type) String() string {
	switch t {
	case I8:
		return "i8"
	case I16:
		return "i16"
	case I32:
		return "i32"
	case I64:
		return "i64"
	case F32:
		return "f32"
	case F64:
		return "f64"
	case Ptr:
		return "ptr"
	}
	return fmt.Sprintf("type(%d)", uint8(t))
}

// CallConv selects a calling convention.
type CallConv uint8

const (
	// RustCall is the fast internal convention used between functions
	// compiled by this backend: Go's ABIInternal register assignment
	// (integer arguments and results in RAX, RBX, RCX, RDI, RSI, R8-R11,
	// floats in X0-X14, the rest on the stack), no callee-saved
	// registers, any number of scalar results. Parameters must be Scalar.
	RustCall CallConv = iota
	// CCall is the SysV x86-64 C convention. Parameters are pre-classified
	// pieces (Scalar, Pair, Memory); results are void, one scalar, or a
	// pair returned in RAX/RDX/XMM0/XMM1 by class. Functions defined with
	// CCall preserve RBX, RBP, R12-R15 and may be called from C.
	CCall
)

// String returns the convention name.
func (c CallConv) String() string {
	switch c {
	case RustCall:
		return "rust"
	case CCall:
		return "C"
	}
	return fmt.Sprintf("callconv(%d)", uint8(c))
}

// ParamKind classifies a parameter piece of a signature.
type ParamKind uint8

const (
	// ParamScalar is one scalar value in one register or stack slot.
	ParamScalar ParamKind = iota
	// ParamPair is two scalars (two SysV eightbytes) that go entirely in
	// registers or entirely on the stack. CCall only.
	ParamPair
	// ParamMemory is a by-value memory blob of Size bytes with alignment
	// Align, copied to the outgoing stack area by the caller (SysV MEMORY
	// class). The call takes a pointer to the source bytes; inside a
	// function defined with this parameter the corresponding value is a
	// pointer to the incoming copy. CCall only.
	ParamMemory
)

// Param describes one parameter of a Signature.
type Param struct {
	Kind  ParamKind
	T     Type  // the scalar, or the first half of a pair
	T2    Type  // second half of a pair
	Size  int64 // ParamMemory: size in bytes
	Align int64 // ParamMemory: alignment; ParamPair: stack alignment (8 or 16; 0 means 8)
}

// Scalar returns a scalar parameter of type t.
func Scalar(t Type) Param { return Param{Kind: ParamScalar, T: t} }

// Pair returns a SysV two-eightbyte parameter (both halves in registers or
// both on the stack); align is its stack alignment (0 or 8, or 16 for
// 16-byte aligned types such as i128).
func Pair(a, b Type, align int64) Param { return Param{Kind: ParamPair, T: a, T2: b, Align: align} }

// Memory returns a by-value memory blob parameter.
func Memory(size, align int64) Param { return Param{Kind: ParamMemory, Size: size, Align: align} }

// NumValues returns how many Values the parameter occupies in a call's
// argument list or in a function's parameter list.
func (p Param) NumValues() int {
	if p.Kind == ParamPair {
		return 2
	}
	return 1
}

// Signature is a function type: calling convention, parameters and
// results. Signatures are immutable once created and may be shared.
type Signature struct {
	Conv     CallConv
	Params   []Param
	Results  []Type
	Variadic bool // CCall only: further scalar arguments may follow Params

	abiOnce sync.Once
	callABI *callABIInfo // non-variadic call info, computed lazily
}

// NewSignature returns a signature. It panics (base.Bugf) if the
// combination is invalid for the convention.
func NewSignature(conv CallConv, params []Param, results []Type, variadic bool) *Signature {
	s := &Signature{Conv: conv, Params: params, Results: results, Variadic: variadic}
	if err := s.validate(); err != nil {
		bugf("invalid signature %v: %v", s, err)
	}
	return s
}

func (s *Signature) validate() error {
	for i, p := range s.Params {
		switch p.Kind {
		case ParamScalar:
			if p.T == InvalidType || p.T >= numTypes {
				return fmt.Errorf("param %d: invalid type", i)
			}
		case ParamPair:
			if s.Conv != CCall {
				return fmt.Errorf("param %d: pairs are CCall only", i)
			}
			if p.T == InvalidType || p.T2 == InvalidType || p.T >= numTypes || p.T2 >= numTypes {
				return fmt.Errorf("param %d: invalid pair types", i)
			}
			if p.Align != 0 && p.Align != 8 && p.Align != 16 {
				return fmt.Errorf("param %d: pair alignment %d", i, p.Align)
			}
		case ParamMemory:
			if s.Conv != CCall {
				return fmt.Errorf("param %d: memory params are CCall only", i)
			}
			if p.Size <= 0 || p.Align <= 0 || p.Align&(p.Align-1) != 0 || p.Align > 128 {
				return fmt.Errorf("param %d: bad memory blob size %d align %d", i, p.Size, p.Align)
			}
		default:
			return fmt.Errorf("param %d: bad kind", i)
		}
	}
	for i, r := range s.Results {
		if r == InvalidType || r >= numTypes {
			return fmt.Errorf("result %d: invalid type", i)
		}
	}
	if s.Conv == CCall && len(s.Results) > 2 {
		return fmt.Errorf("C functions return at most a pair")
	}
	if s.Variadic && s.Conv != CCall {
		return fmt.Errorf("only CCall signatures can be variadic")
	}
	return nil
}

// String renders the signature for diagnostics.
func (s *Signature) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%v fn(", s.Conv)
	for i, p := range s.Params {
		if i > 0 {
			b.WriteString(", ")
		}
		switch p.Kind {
		case ParamScalar:
			b.WriteString(p.T.String())
		case ParamPair:
			fmt.Fprintf(&b, "pair(%v, %v)", p.T, p.T2)
		case ParamMemory:
			fmt.Fprintf(&b, "mem(%d, %d)", p.Size, p.Align)
		}
	}
	if s.Variadic {
		b.WriteString(", ...")
	}
	b.WriteString(")")
	if len(s.Results) > 0 {
		fmt.Fprintf(&b, " -> %v", s.Results)
	}
	return b.String()
}

// numParamValues returns the number of Values a function with signature s
// receives as parameters (pairs count twice).
func (s *Signature) numParamValues() int {
	n := 0
	for _, p := range s.Params {
		n += p.NumValues()
	}
	return n
}

// Linkage is the binding of a symbol.
type Linkage uint8

const (
	// Local symbols are private to the object file (STB_LOCAL).
	Local Linkage = iota
	// Global symbols are visible to the linker (STB_GLOBAL).
	Global
	// Weak symbols are global but may be overridden or absent (STB_WEAK).
	Weak
)

// Visibility is the ELF visibility of a global or weak symbol.
type Visibility uint8

const (
	// Default visibility: exported from shared objects, preemptible there.
	Default Visibility = iota
	// Hidden visibility: not exported from the linked module; always bound
	// locally.
	Hidden
	// Protected visibility: exported but bound locally.
	Protected
)

// IntCC is an integer comparison condition.
type IntCC uint8

const (
	IntEq IntCC = iota
	IntNe
	IntSLt
	IntSLe
	IntSGt
	IntSGe
	IntULt
	IntULe
	IntUGt
	IntUGe
)

// FloatCC is a floating-point comparison condition. Ordered conditions are
// false when either operand is NaN; unordered ones are true. Rust's ==, <,
// <=, >, >= are FloatEq, FloatLt, FloatLe, FloatGt, FloatGe; Rust's != is
// FloatUne.
type FloatCC uint8

const (
	FloatEq  FloatCC = iota // ordered and equal
	FloatNe                 // ordered and not equal
	FloatLt                 // ordered and less
	FloatLe                 // ordered and less or equal
	FloatGt                 // ordered and greater
	FloatGe                 // ordered and greater or equal
	FloatOrd                // neither operand is NaN
	FloatUno                // either operand is NaN
	FloatUeq                // unordered or equal
	FloatUne                // unordered or not equal
	FloatUlt                // unordered or less
	FloatUle                // unordered or less or equal
	FloatUgt                // unordered or greater
	FloatUge                // unordered or greater or equal
)

// Ordering is the memory ordering of an atomic operation (C++/Rust model).
type Ordering uint8

const (
	Relaxed Ordering = iota
	Acquire
	Release
	AcqRel
	SeqCst
)

// AtomicRMWOp selects the operation of an atomic read-modify-write.
type AtomicRMWOp uint8

const (
	AtomicXchg AtomicRMWOp = iota
	AtomicAdd
	AtomicSub
	AtomicAnd
	AtomicNand
	AtomicOr
	AtomicXor
	AtomicSMax
	AtomicSMin
	AtomicUMax
	AtomicUMin
)
