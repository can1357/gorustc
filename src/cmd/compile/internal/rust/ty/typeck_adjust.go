package ty

import (
	"fmt"

	"cmd/compile/internal/rust/base"
)

// Adjustments recorded by type checking (port of
// rustc_middle/src/ty/adjustment.rs). Diagnostics-only data (spans of
// overloaded derefs) is kept where MIR building uses it for source info.

// PointerCoercionKind is the variant of a [PointerCoercion].
type PointerCoercionKind uint8

const (
	// ReifyFnPointer goes from a fn-item type to a fn pointer (Safety is
	// the safety of the target pointer).
	ReifyFnPointer PointerCoercionKind = iota
	// UnsafeFnPointer goes from a safe fn pointer to an unsafe one.
	UnsafeFnPointer
	// ClosureFnPointer goes from a non-capturing closure to a fn pointer
	// (Safety is the safety of the target pointer).
	ClosureFnPointer
	// MutToConstPointer goes from `*mut T` to `*const T`.
	MutToConstPointer
	// ArrayToPointer goes from `*const [T; N]` to `*const T`.
	ArrayToPointer
	// Unsize unsizes a pointer/reference value (`&[T; n]` to `&[T]`,
	// `Box<T>` to `Box<dyn Trait>`, ...); only the target type is known.
	Unsize
)

var pointerCoercionNames = [...]string{"ReifyFnPointer", "UnsafeFnPointer", "ClosureFnPointer",
	"MutToConstPointer", "ArrayToPointer", "Unsize"}

func (k PointerCoercionKind) String() string { return pointerCoercionNames[k] }

// PointerCoercion is rustc's ty::adjustment::PointerCoercion: a coercion
// between pointer-like types. Safety is meaningful only for ReifyFnPointer
// and ClosureFnPointer and is Safe otherwise, so the struct is comparable
// with ==.
type PointerCoercion struct {
	Kind   PointerCoercionKind
	Safety Safety
}

// String renders the coercion like rustc's Debug output, e.g.
// "ReifyFnPointer(Safe)" or "Unsize".
func (c PointerCoercion) String() string {
	switch c.Kind {
	case ReifyFnPointer, ClosureFnPointer:
		s := "Safe"
		if c.Safety == Unsafe {
			s = "Unsafe"
		}
		return fmt.Sprintf("%s(%s)", c.Kind, s)
	}
	return c.Kind.String()
}

// AutoBorrowMutability is the mutability of an auto-borrow `&` adjustment:
// Not, or Mut with or without two-phase borrows allowed (rustc
// AutoBorrowMutability with AllowTwoPhase folded in).
type AutoBorrowMutability uint8

const (
	// AutoBorrowNot is `&`.
	AutoBorrowNot AutoBorrowMutability = iota
	// AutoBorrowMut is `&mut` without two-phase borrows.
	AutoBorrowMut
	// AutoBorrowMutTwoPhase is `&mut` allowing a two-phase borrow
	// (method receivers, compound assignment operands).
	AutoBorrowMutTwoPhase
)

// NewAutoBorrowMutability returns the auto-borrow mutability for m;
// allowTwoPhase is ignored for Immut.
func NewAutoBorrowMutability(m Mutability, allowTwoPhase bool) AutoBorrowMutability {
	switch {
	case m == Immut:
		return AutoBorrowNot
	case allowTwoPhase:
		return AutoBorrowMutTwoPhase
	}
	return AutoBorrowMut
}

// Mutability returns the plain mutability (rustc From<AutoBorrowMutability>).
func (m AutoBorrowMutability) Mutability() Mutability {
	if m == AutoBorrowNot {
		return Immut
	}
	return Mut
}

// AllowTwoPhase reports whether a mutable auto-borrow may be two-phase.
func (m AutoBorrowMutability) AllowTwoPhase() bool { return m == AutoBorrowMutTwoPhase }

func (m AutoBorrowMutability) String() string {
	return [...]string{"Not", "Mut { allow_two_phase_borrow: No }", "Mut { allow_two_phase_borrow: Yes }"}[m]
}

// AutoBorrowKind is the variant of an [AutoBorrow].
type AutoBorrowKind uint8

const (
	// AutoBorrowRef converts T to &T / &mut T.
	AutoBorrowRef AutoBorrowKind = iota
	// AutoBorrowRawPtr converts T to *const T / *mut T.
	AutoBorrowRawPtr
	// AutoBorrowPin converts T to Pin<&T> / Pin<&mut T> (pin_ergonomics).
	AutoBorrowPin
)

// AutoBorrow is rustc's AutoBorrow. For AutoBorrowRef the mutability is
// RefMutbl; for RawPtr and Pin it is RefMutbl.Mutability() (two-phase is
// never set for them).
type AutoBorrow struct {
	Kind     AutoBorrowKind
	RefMutbl AutoBorrowMutability
}

// Mutability returns the mutability of the produced pointer.
func (b AutoBorrow) Mutability() Mutability { return b.RefMutbl.Mutability() }

func (b AutoBorrow) String() string {
	switch b.Kind {
	case AutoBorrowRef:
		return "Ref(" + b.RefMutbl.String() + ")"
	case AutoBorrowRawPtr:
		return "RawPtr(" + mutDebug(b.Mutability()) + ")"
	}
	return "Pin(" + mutDebug(b.Mutability()) + ")"
}

func mutDebug(m Mutability) string {
	if m == Mut {
		return "Mut"
	}
	return "Not"
}

// AdjustKind is the variant of an [Adjust].
type AdjustKind uint8

const (
	// AdjustNeverToAny goes from `!` to any type.
	AdjustNeverToAny AdjustKind = iota
	// AdjustDeref dereferences once, producing a place; see DerefKind.
	AdjustDeref
	// AdjustBorrow takes the address; see Borrow.
	AdjustBorrow
	// AdjustPointer is a pointer coercion; see Pointer.
	AdjustPointer
	// AdjustGenericReborrow reborrows a user type implementing Reborrow
	// (Mutbl Mut) or CoerceShared (Mutbl Immut).
	AdjustGenericReborrow
)

// DerefAdjustKind says how an AdjustDeref step dereferences (rustc
// DerefAdjustKind).
type DerefAdjustKind uint8

const (
	// DerefBuiltin is a builtin deref of a reference, raw pointer or Box.
	DerefBuiltin DerefAdjustKind = iota
	// DerefOverloaded calls `Deref::deref` / `DerefMut::deref_mut`
	// (OverloadedMutbl says which; OverloadedSpan is the span of the
	// field access or method call that triggered it).
	DerefOverloaded
	// DerefPin dereferences a `Pin<&T>` through its pointer field.
	DerefPin
)

// Adjust is one adjustment step (rustc Adjust), a flat comparable struct;
// which fields are meaningful depends on Kind.
type Adjust struct {
	Kind AdjustKind
	// DerefKind, OverloadedMutbl and OverloadedSpan describe AdjustDeref.
	DerefKind       DerefAdjustKind
	OverloadedMutbl Mutability
	OverloadedSpan  base.Span
	// Borrow describes AdjustBorrow.
	Borrow AutoBorrow
	// Pointer describes AdjustPointer.
	Pointer PointerCoercion
	// Mutbl is the mutability of AdjustGenericReborrow.
	Mutbl Mutability
}

// AdjustNeverToAnyKind is Adjust::NeverToAny.
var AdjustNeverToAnyKind = Adjust{Kind: AdjustNeverToAny}

// AdjustBuiltinDeref is Adjust::Deref(DerefAdjustKind::Builtin).
var AdjustBuiltinDeref = Adjust{Kind: AdjustDeref}

// AdjustPinDeref is Adjust::Deref(DerefAdjustKind::Pin).
var AdjustPinDeref = Adjust{Kind: AdjustDeref, DerefKind: DerefPin}

// AdjustOverloadedDeref returns Adjust::Deref(Overloaded(OverloadedDeref{mutbl, span})).
func AdjustOverloadedDeref(mutbl Mutability, span base.Span) Adjust {
	return Adjust{Kind: AdjustDeref, DerefKind: DerefOverloaded, OverloadedMutbl: mutbl, OverloadedSpan: span}
}

// AdjustBorrowOf returns Adjust::Borrow(b).
func AdjustBorrowOf(b AutoBorrow) Adjust { return Adjust{Kind: AdjustBorrow, Borrow: b} }

// AdjustPointerOf returns Adjust::Pointer(c).
func AdjustPointerOf(c PointerCoercion) Adjust { return Adjust{Kind: AdjustPointer, Pointer: c} }

// AdjustGenericReborrowOf returns Adjust::GenericReborrow(m).
func AdjustGenericReborrowOf(m Mutability) Adjust {
	return Adjust{Kind: AdjustGenericReborrow, Mutbl: m}
}

// IsOverloadedDeref reports whether a is an overloaded deref step.
func (a Adjust) IsOverloadedDeref() bool {
	return a.Kind == AdjustDeref && a.DerefKind == DerefOverloaded
}

func (a Adjust) String() string {
	switch a.Kind {
	case AdjustNeverToAny:
		return "NeverToAny"
	case AdjustDeref:
		switch a.DerefKind {
		case DerefBuiltin:
			return "Deref(Builtin)"
		case DerefPin:
			return "Deref(Pin)"
		}
		return "Deref(Overloaded(" + mutDebug(a.OverloadedMutbl) + "))"
	case AdjustBorrow:
		return "Borrow(" + a.Borrow.String() + ")"
	case AdjustPointer:
		return "Pointer(" + a.Pointer.String() + ")"
	}
	return "GenericReborrow(" + mutDebug(a.Mutbl) + ")"
}

// Adjustment is one step of the coercion of an expression's value: the
// step and the type it produces (rustc Adjustment).
type Adjustment struct {
	Kind   Adjust
	Target *Ty
}

// IsRegionBorrow reports whether the step is an `&`/`&mut` auto-borrow.
func (a Adjustment) IsRegionBorrow() bool {
	return a.Kind.Kind == AdjustBorrow && a.Kind.Borrow.Kind == AutoBorrowRef
}

func (a Adjustment) String() string { return fmt.Sprintf("%v -> %v", a.Kind, a.Target) }

// CustomCoerceUnsized is the field index of the field being coerced by a
// struct `CoerceUnsized` impl (rustc CustomCoerceUnsized::Struct); the
// result of the coerce_unsized_info query.
type CustomCoerceUnsized struct {
	Field int
}

// PatAdjust is an implicit coercion applied to a pattern's scrutinee
// before testing the pattern (rustc PatAdjust).
type PatAdjust uint8

const (
	// PatBuiltinDeref is an implicit builtin deref of `&T` / `&mut T`.
	PatBuiltinDeref PatAdjust = iota
	// PatOverloadedDeref is an implicit `Deref(Mut)::deref(_mut)` call
	// (deref patterns).
	PatOverloadedDeref
	// PatPinDeref is an implicit deref of a `&pin` reference, lowered as a
	// builtin deref of `Pin`'s pointer field.
	PatPinDeref
)

func (k PatAdjust) String() string {
	return [...]string{"BuiltinDeref", "OverloadedDeref", "PinDeref"}[k]
}

// PatAdjustment is one implicit adjustment of a pattern: its kind and the
// type of the scrutinee before it is applied (rustc PatAdjustment).
type PatAdjustment struct {
	Kind   PatAdjust
	Source *Ty
}
