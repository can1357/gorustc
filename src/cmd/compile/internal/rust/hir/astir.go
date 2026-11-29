package hir

import (
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
)

// IntTy is a signed integer type (rustc_ast_ir::IntTy, same order).
type IntTy uint8

const (
	Isize IntTy = iota
	I8
	I16
	I32
	I64
	I128
)

var intTyNames = [...]string{"isize", "i8", "i16", "i32", "i64", "i128"}

// NameStr returns the type's name.
func (t IntTy) NameStr() string { return intTyNames[t] }
func (t IntTy) String() string  { return intTyNames[t] }

// BitWidth returns the width in bits, or 0 for isize.
func (t IntTy) BitWidth() uint {
	switch t {
	case I8:
		return 8
	case I16:
		return 16
	case I32:
		return 32
	case I64:
		return 64
	case I128:
		return 128
	}
	return 0
}

// ToUnsigned returns the unsigned type of the same width.
func (t IntTy) ToUnsigned() UintTy { return UintTy(t) }

// UintTy is an unsigned integer type (rustc_ast_ir::UintTy, same order).
type UintTy uint8

const (
	Usize UintTy = iota
	U8
	U16
	U32
	U64
	U128
)

var uintTyNames = [...]string{"usize", "u8", "u16", "u32", "u64", "u128"}

// NameStr returns the type's name.
func (t UintTy) NameStr() string { return uintTyNames[t] }
func (t UintTy) String() string  { return uintTyNames[t] }

// BitWidth returns the width in bits, or 0 for usize.
func (t UintTy) BitWidth() uint { return IntTy(t).BitWidth() }

// ToSigned returns the signed type of the same width.
func (t UintTy) ToSigned() IntTy { return IntTy(t) }

// FloatTy is a floating-point type.
type FloatTy uint8

const (
	F16 FloatTy = iota
	F32
	F64
	F128
)

var floatTyNames = [...]string{"f16", "f32", "f64", "f128"}

// NameStr returns the type's name.
func (t FloatTy) NameStr() string { return floatTyNames[t] }
func (t FloatTy) String() string  { return floatTyNames[t] }

// BitWidth returns the width in bits.
func (t FloatTy) BitWidth() uint { return [...]uint{16, 32, 64, 128}[t] }

// Movability says whether a coroutine may be moved after first resumption.
type Movability uint8

const (
	Static Movability = iota
	Movable
)

// Mutability is `mut` or not.
type Mutability uint8

const (
	Not Mutability = iota
	Mut
)

// IsMut reports whether m is Mut.
func (m Mutability) IsMut() bool { return m == Mut }

// Invert swaps Mut and Not.
func (m Mutability) Invert() Mutability { return 1 - m }

// PrefixStr returns "mut " or "".
func (m Mutability) PrefixStr() string {
	if m == Mut {
		return "mut "
	}
	return ""
}

// PtrStr returns "mut" or "const".
func (m Mutability) PtrStr() string {
	if m == Mut {
		return "mut"
	}
	return "const"
}

// Pinnedness says whether a reference is pinned (`&pin mut T`).
type Pinnedness uint8

const (
	NotPinned Pinnedness = iota
	Pinned
)

// ByRef is the by-reference part of a binding mode: by value (Yes false)
// or `ref`/`ref mut` with optional pinning.
type ByRef struct {
	Yes        bool
	Pinned     Pinnedness
	Mutability Mutability
}

// ByRefNo is a by-value binding.
var ByRefNo = ByRef{}

// CapRefMutability lowers the ref mutability to at most m.
func (b ByRef) CapRefMutability(m Mutability) ByRef {
	if b.Yes && m < b.Mutability {
		b.Mutability = m
	}
	return b
}

// BindingMode is the mode of a binding as written: by-ref kind plus the
// mutability of the binding itself (rustc's BindingMode(ByRef, Mutability)).
type BindingMode struct {
	ByRef ByRef
	Mut   Mutability
}

// The binding modes with names in rustc.
var (
	BindingNone      = BindingMode{}
	BindingRef       = BindingMode{ByRef: ByRef{Yes: true}}
	BindingMut       = BindingMode{Mut: Mut}
	BindingRefMut    = BindingMode{ByRef: ByRef{Yes: true, Mutability: Mut}}
	BindingMutRef    = BindingMode{ByRef: ByRef{Yes: true}, Mut: Mut}
	BindingMutRefMut = BindingMode{ByRef: ByRef{Yes: true, Mutability: Mut}, Mut: Mut}
)

// PrefixStr renders the mode as written before the identifier.
func (b BindingMode) PrefixStr() string {
	s := ""
	if b.Mut == Mut {
		s = "mut "
	}
	if b.ByRef.Yes {
		s += "ref "
		if b.ByRef.Pinned == Pinned {
			s += "pin "
			if b.ByRef.Mutability == Not {
				s += "const "
			}
		}
		if b.ByRef.Mutability == Mut {
			s += "mut "
		}
	}
	return s
}

// BorrowKind is the kind of an `&` expression.
type BorrowKind uint8

const (
	// BorrowRef is `&e` / `&mut e`.
	BorrowRef BorrowKind = iota
	// BorrowRaw is `&raw const e` / `&raw mut e`.
	BorrowRaw
	// BorrowPin is `&pin const e` / `&pin mut e`.
	BorrowPin
)

// CaptureBy is a closure's capture clause (the keyword spans of rustc are
// dropped).
type CaptureBy uint8

const (
	// CaptureByRef: no `move` or `use`.
	CaptureByRef CaptureBy = iota
	// CaptureByValue: `move`.
	CaptureByValue
	// CaptureByUse: `use` (ergonomic clones).
	CaptureByUse
)

// ImplPolarity is `impl Trait` or `impl !Trait`.
type ImplPolarity uint8

const (
	ImplPositive ImplPolarity = iota
	ImplNegative
)

// BoundPolarity is `Trait`, `!Trait` or `?Trait`.
type BoundPolarity uint8

const (
	BoundPositive BoundPolarity = iota
	BoundNegative
	BoundMaybe
)

// BoundConstness is `Trait`, `const Trait` or `[const] Trait`.
type BoundConstness uint8

const (
	BoundConstNever BoundConstness = iota
	BoundConstAlways
	BoundConstMaybe
)

// TraitBoundModifiers are the modifiers of a trait bound.
type TraitBoundModifiers struct {
	Constness BoundConstness
	Polarity  BoundPolarity
}

// IsAuto says whether a trait is an auto trait.
type IsAuto uint8

const (
	IsAutoNo IsAuto = iota
	IsAutoYes
)

// Safety is the safety of an item or function as treated by the type
// system.
type Safety uint8

const (
	Safe Safety = iota
	Unsafe
)

// IsUnsafe reports whether s is Unsafe.
func (s Safety) IsUnsafe() bool { return s == Unsafe }

// IsSafe reports whether s is Safe.
func (s Safety) IsSafe() bool { return s == Safe }

func (s Safety) String() string {
	if s == Unsafe {
		return "unsafe"
	}
	return "safe"
}

// HeaderSafety is the safety written on a fn header; SafeTargetFeatures is a
// safe `#[target_feature]` function, which the type system treats as unsafe.
type HeaderSafety struct {
	SafeTargetFeatures bool
	Safety             Safety
}

// Constness is the constness of an item or function.
type Constness uint8

const (
	// ConstnessNot is a non-const item.
	ConstnessNot Constness = iota
	// ConstnessConst is `const`.
	ConstnessConst
	// ConstnessAlways is `comptime` (Const{always: true}).
	ConstnessAlways
)

// IsConst reports whether c is const or comptime.
func (c Constness) IsConst() bool { return c != ConstnessNot }

func (c Constness) String() string {
	return [...]string{"non-const", "const", "comptime"}[c]
}

// Defaultness is the `default` marker of trait/impl items and impls.
type Defaultness uint8

const (
	// DefaultnessFinal is Defaultness::Final (the Go zero value).
	DefaultnessFinal Defaultness = iota
	// DefaultnessDefault is Defaultness::Default{has_value: false}.
	DefaultnessDefault
	// DefaultnessDefaultWithValue is Defaultness::Default{has_value: true}.
	DefaultnessDefaultWithValue
)

// HasValue reports whether the item provides a value.
func (d Defaultness) HasValue() bool { return d != DefaultnessDefault }

// IsFinal reports whether d is Final.
func (d Defaultness) IsFinal() bool { return d == DefaultnessFinal }

// IsDefault reports whether d is Default{..}.
func (d Defaultness) IsDefault() bool { return d != DefaultnessFinal }

// IsAsync records whether a function is `async`, with the keyword span.
type IsAsync struct {
	Async bool
	Span  base.Span
}

// UnsafeBinderCastKind says whether an unsafe binder cast wraps or unwraps.
type UnsafeBinderCastKind uint8

const (
	UnsafeBinderWrap UnsafeBinderCastKind = iota
	UnsafeBinderUnwrap
)

// TraitObjectSyntax distinguishes `dyn Trait` from a bare trait object.
type TraitObjectSyntax uint8

const (
	TraitObjectDyn TraitObjectSyntax = iota
	TraitObjectNone
)

// Label is a loop or block label.
type Label struct {
	Ident base.Ident
}

// ExternAbi is a calling convention (rustc_abi::ExternAbi); `-unwind`
// variants are separate values.
type ExternAbi uint8

const (
	AbiRust ExternAbi = iota
	AbiC
	AbiCUnwind
	AbiSwift
	AbiAapcs
	AbiAapcsUnwind
	AbiAvrInterrupt
	AbiAvrNonBlockingInterrupt
	AbiCdecl
	AbiCdeclUnwind
	AbiCmseNonSecureCall
	AbiCmseNonSecureEntry
	AbiCustom
	AbiEfiApi
	AbiFastcall
	AbiFastcallUnwind
	AbiGpuKernel
	AbiLlvmIntrinsic
	AbiMsp430Interrupt
	AbiPtxKernel
	AbiRiscvInterruptM
	AbiRiscvInterruptS
	AbiRustCall
	AbiRustCold
	AbiRustInvalid
	AbiRustPreserveNone
	AbiStdcall
	AbiStdcallUnwind
	AbiSystem
	AbiSystemUnwind
	AbiSysV64
	AbiSysV64Unwind
	AbiRustTail
	AbiThiscall
	AbiThiscallUnwind
	AbiVectorcall
	AbiVectorcallUnwind
	AbiWin64
	AbiWin64Unwind
	AbiX86Interrupt
	numAbis
)

var abiNames = [numAbis]string{
	"Rust", "C", "C-unwind", "Swift", "aapcs", "aapcs-unwind", "avr-interrupt",
	"avr-non-blocking-interrupt", "cdecl", "cdecl-unwind", "cmse-nonsecure-call",
	"cmse-nonsecure-entry", "custom", "efiapi", "fastcall", "fastcall-unwind", "gpu-kernel",
	"llvm-intrinsic", "msp430-interrupt", "ptx-kernel", "riscv-interrupt-m", "riscv-interrupt-s",
	"rust-call", "rust-cold", "rust-invalid", "rust-preserve-none", "stdcall", "stdcall-unwind",
	"system", "system-unwind", "sysv64", "sysv64-unwind", "tail", "thiscall", "thiscall-unwind",
	"vectorcall", "vectorcall-unwind", "win64", "win64-unwind", "x86-interrupt",
}

// String returns the ABI as written in `extern "..."`.
func (a ExternAbi) String() string { return abiNames[a] }

// ParseExternAbi parses the string of `extern "..."`.
func ParseExternAbi(s string) (ExternAbi, bool) {
	for i, n := range abiNames {
		if n == s {
			return ExternAbi(i), true
		}
	}
	return 0, false
}

// StrStyle is cooked (`"..."`) or raw with a number of hashes.
type StrStyle struct {
	Raw    bool
	Hashes uint8
}

// LitIntKind is the suffix class of an integer literal.
type LitIntKind uint8

const (
	LitIntUnsuffixed LitIntKind = iota
	LitIntSigned
	LitIntUnsigned
)

// LitIntType is the suffix of an integer literal: unsuffixed, a signed type
// or an unsigned type.
type LitIntType struct {
	Kind LitIntKind
	Int  IntTy  // for LitIntSigned
	Uint UintTy // for LitIntUnsigned
}

// LitFloatType is the suffix of a float literal.
type LitFloatType struct {
	Suffixed bool
	Ty       FloatTy
}

// LitKind is the variant of a [Lit].
type LitKind uint8

const (
	LitStr LitKind = iota
	LitByteStr
	LitCStr
	LitByte
	LitChar
	LitInt
	LitFloat
	LitBool
	LitErr
)

// Lit is a literal (rustc's hir::Lit = Spanned<LitKind>), flattened into one
// comparable struct. Which fields are meaningful depends on Kind:
//
//	LitStr:     Str (unescaped), Style
//	LitByteStr: Str (the unescaped bytes), Style
//	LitCStr:    Str (unescaped bytes, ending in exactly one NUL), Style
//	LitByte:    Byte
//	LitChar:    Char
//	LitInt:     Int, IntType
//	LitFloat:   Str (the text before the suffix), FloatType
//	LitBool:    Bool
type Lit struct {
	Kind      LitKind
	Str       string
	Style     StrStyle
	Byte      byte
	Char      rune
	Bool      bool
	Int       base.Uint128
	IntType   LitIntType
	FloatType LitFloatType
	Span      base.Span
}

// IsSuffixed reports whether the literal carries a type suffix.
func (l *Lit) IsSuffixed() bool {
	switch l.Kind {
	case LitInt:
		return l.IntType.Kind != LitIntUnsuffixed
	case LitFloat:
		return l.FloatType.Suffixed
	}
	return false
}

// IsNumeric reports whether l is an integer or float literal.
func (l *Lit) IsNumeric() bool { return l.Kind == LitInt || l.Kind == LitFloat }

// SameValue reports whether two literals are equal ignoring spans (rustc
// compares `lit.node`).
func (l *Lit) SameValue(o *Lit) bool {
	a, b := *l, *o
	a.Span, b.Span = base.Span{}, base.Span{}
	return a == b
}

// String renders the literal in Rust syntax (with suffix).
func (l *Lit) String() string {
	switch l.Kind {
	case LitStr:
		return strconv.Quote(l.Str)
	case LitByteStr:
		return "b" + strconv.Quote(l.Str)
	case LitCStr:
		return "c" + strconv.Quote(strings.TrimSuffix(l.Str, "\x00"))
	case LitByte:
		return "b" + strconv.QuoteRune(rune(l.Byte))
	case LitChar:
		return strconv.QuoteRune(l.Char)
	case LitInt:
		s := l.Int.String()
		switch l.IntType.Kind {
		case LitIntSigned:
			s += l.IntType.Int.NameStr()
		case LitIntUnsigned:
			s += l.IntType.Uint.NameStr()
		}
		return s
	case LitFloat:
		if l.FloatType.Suffixed {
			return l.Str + l.FloatType.Ty.NameStr()
		}
		return l.Str
	case LitBool:
		return strconv.FormatBool(l.Bool)
	}
	return "<lit-err>"
}

// InlineAsmOptions are the options of an asm! block (bitflags).
type InlineAsmOptions uint16

const (
	AsmPure           InlineAsmOptions = 1 << 0
	AsmNomem          InlineAsmOptions = 1 << 1
	AsmReadonly       InlineAsmOptions = 1 << 2
	AsmPreservesFlags InlineAsmOptions = 1 << 3
	AsmNoreturn       InlineAsmOptions = 1 << 4
	AsmNostack        InlineAsmOptions = 1 << 5
	AsmAttSyntax      InlineAsmOptions = 1 << 6
	AsmRaw            InlineAsmOptions = 1 << 7
	AsmMayUnwind      InlineAsmOptions = 1 << 8
)

// AsmMacro is the macro an inline assembly block came from.
type AsmMacro uint8

const (
	AsmMacroAsm AsmMacro = iota
	AsmMacroGlobalAsm
	AsmMacroNakedAsm
)

// InlineAsmTemplatePiece is a literal string piece (IsPlaceholder false) or
// an operand placeholder `{idx:modifier}`.
type InlineAsmTemplatePiece struct {
	IsPlaceholder bool
	String        string
	OperandIdx    int
	Modifier      rune // 0 if none
	Span          base.Span
}
