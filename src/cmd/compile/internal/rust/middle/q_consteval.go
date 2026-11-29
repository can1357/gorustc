package middle

import (
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Const-eval helper queries shared by the interpreter and code generation
// (rustc vtable_allocation and const_caller_location). Providers are
// registered by package consteval.

// VtableAllocationKey asks for the vtable of Ty for the trait object whose
// principal is Principal (HasPrincipal false for auto-trait-only objects).
type VtableAllocationKey struct {
	Ty           *ty.Ty
	Principal    ty.ExistentialTraitRef
	HasPrincipal bool
}

// CallerLocationKey names a source location (rustc (Symbol, u32, u32)).
type CallerLocationKey struct {
	File      string
	Line, Col uint32
}

// ValidityRequirement is what a value must satisfy for the
// assert_inhabited / assert_zero_valid / assert_mem_uninitialized_valid
// intrinsics (rustc ValidityRequirement).
type ValidityRequirement uint8

const (
	// ValidityInhabited: the type is inhabited (assert_inhabited).
	ValidityInhabited ValidityRequirement = iota
	// ValidityZero: all-zero bytes are valid (assert_zero_valid).
	ValidityZero
	// ValidityUninitMitigated0x01Fill: 0x01-filled bytes are valid
	// (assert_mem_uninitialized_valid).
	ValidityUninitMitigated0x01Fill
	// ValidityUninit: uninitialized memory is valid.
	ValidityUninit
)

// ValidityRequirementKey asks whether Ty satisfies Kind in Env.
type ValidityRequirementKey struct {
	Kind ValidityRequirement
	Env  ty.TypingEnv
	Ty   *ty.Ty
}

// ValidityRequirementResult is the answer or the layout error that
// prevented it.
type ValidityRequirementResult struct {
	OK  bool
	Err *layout.LayoutError
}

var (
	// CheckValidityRequirementQuery: whether a type permits the raw
	// initialization an assert_* intrinsic checks (rustc
	// check_validity_requirement).
	CheckValidityRequirementQuery = NewQuery[ValidityRequirementKey, ValidityRequirementResult]("check_validity_requirement")
	// VtableAllocationQuery: the interned allocation of a vtable: drop
	// glue fn pointer (null if the type needs no drop), size, align, then
	// the vtable_entries slots (rustc vtable_allocation).
	VtableAllocationQuery = NewQuery[VtableAllocationKey, mir.AllocId]("vtable_allocation")
	// ConstCallerLocationQuery: a `&'static core::panic::Location<'static>`
	// for a source location (rustc const_caller_location).
	ConstCallerLocationQuery = NewQuery[CallerLocationKey, mir.ConstValue]("const_caller_location")
)

// VtableAllocation returns the id of the memory of the vtable of t for a
// trait object with the given principal (hasPrincipal false: none).
func (tcx *Ctxt) VtableAllocation(t *ty.Ty, principal ty.ExistentialTraitRef, hasPrincipal bool) mir.AllocId {
	return VtableAllocationQuery.Get(tcx, VtableAllocationKey{t, principal, hasPrincipal})
}

// CheckValidityRequirement reports whether t satisfies kind in env.
func (tcx *Ctxt) CheckValidityRequirement(kind ValidityRequirement, env ty.TypingEnv, t *ty.Ty) (bool, *layout.LayoutError) {
	r := CheckValidityRequirementQuery.Get(tcx, ValidityRequirementKey{kind, env, t})
	return r.OK, r.Err
}

// ConstCallerLocation returns the `&Location` constant for file:line:col
// (col 1-based, as rustc).
func (tcx *Ctxt) ConstCallerLocation(file string, line, col uint32) mir.ConstValue {
	return ConstCallerLocationQuery.Get(tcx, CallerLocationKey{file, line, col})
}
