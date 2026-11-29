package infer

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// TypeErrorKind is the variant of a [TypeError] (rustc TypeError minus the
// region variants).
type TypeErrorKind uint8

const (
	ErrMismatch TypeErrorKind = iota
	// ErrPolarityMismatch: trait predicates of different polarity
	// (ExpectedN/FoundN hold the ty.ClausePolarity values).
	ErrPolarityMismatch
	// ErrSafetyMismatch: fn pointers of different safety (ExpectedN/FoundN
	// hold ty.Safety).
	ErrSafetyMismatch
	// ErrAbiMismatch: fn pointers of different ABI (ExpectedN/FoundN hold
	// ty.Abi).
	ErrAbiMismatch
	// ErrMutability: `&T` vs `&mut T` or `*const` vs `*mut`.
	ErrMutability
	// ErrArgumentMutability: like ErrMutability in fn argument Index.
	ErrArgumentMutability
	// ErrTupleSize: tuples of different arity (ExpectedN/FoundN).
	ErrTupleSize
	// ErrArraySize: arrays of different length (Expected/Found consts).
	ErrArraySize
	// ErrArgCount: fn pointers with different numbers of arguments.
	ErrArgCount
	// ErrSorts: two types that cannot be related (Expected/Found).
	ErrSorts
	// ErrArgumentSorts: like ErrSorts in fn argument Index.
	ErrArgumentSorts
	// ErrTraits: different traits (ExpectedDef/FoundDef).
	ErrTraits
	// ErrVariadicMismatch: C-variadic vs not (ExpectedN/FoundN as 0/1).
	ErrVariadicMismatch
	// ErrSplatMismatch: different `#[rustc_splat]` arguments.
	ErrSplatMismatch
	// ErrCyclicTy: the occurs check failed for type Expected.
	ErrCyclicTy
	// ErrCyclicConst: the occurs check failed for const Expected.
	ErrCyclicConst
	// ErrProjectionMismatched: aliases of different kind or def.
	ErrProjectionMismatched
	// ErrExistentialMismatch: trait objects with different bounds
	// (Expected/Found are the two types).
	ErrExistentialMismatch
	// ErrConstMismatch: two consts that cannot be related.
	ErrConstMismatch
	// ErrIntrinsicCast: casting an intrinsic to a fn pointer.
	ErrIntrinsicCast
	// ErrForceInlineCast: casting a `#[rustc_force_inline]` fn.
	ErrForceInlineCast
	// ErrTargetFeatureCast: casting a `#[target_feature]` fn (ExpectedDef).
	ErrTargetFeatureCast
)

var typeErrorNames = [...]string{
	"mismatch", "polarity mismatch", "safety mismatch", "ABI mismatch", "mutability mismatch",
	"argument mutability mismatch", "tuple size mismatch", "array size mismatch",
	"argument count mismatch", "type mismatch", "argument type mismatch", "trait mismatch",
	"variadic mismatch", "splat mismatch", "cyclic type", "cyclic const",
	"projection mismatch", "trait object mismatch", "const mismatch", "intrinsic cast",
	"force-inline cast", "target-feature cast",
}

func (k TypeErrorKind) String() string { return typeErrorNames[k] }

// TypeError is the reason two values could not be related (rustc
// TypeError). It is a plain value; the *TypeError is what relating
// functions return as their error.
type TypeError struct {
	Kind TypeErrorKind
	// Expected and Found are the types or consts involved, if any.
	Expected, Found ty.GenericArg
	// ExpectedDef and FoundDef are the traits of ErrTraits.
	ExpectedDef, FoundDef base.DefId
	// ExpectedN and FoundN carry small scalar payloads (see the kinds).
	ExpectedN, FoundN int
	// Index is the argument index of the Argument* kinds.
	Index int
}

func (e *TypeError) Error() string {
	switch {
	case !e.Expected.IsZero() && !e.Found.IsZero():
		return fmt.Sprintf("%v: expected `%v`, found `%v`", e.Kind, e.Expected, e.Found)
	case !e.Expected.IsZero():
		return fmt.Sprintf("%v: `%v`", e.Kind, e.Expected)
	}
	return e.Kind.String()
}

func errSorts(a, b *ty.Ty) error {
	return &TypeError{Kind: ErrSorts, Expected: ty.TypeArg(a), Found: ty.TypeArg(b)}
}

func errConstMismatch(a, b *ty.Const) error {
	return &TypeError{Kind: ErrConstMismatch, Expected: ty.ConstArg(a), Found: ty.ConstArg(b)}
}

func errKind(k TypeErrorKind) error { return &TypeError{Kind: k} }

func errN(k TypeErrorKind, a, b int) error { return &TypeError{Kind: k, ExpectedN: a, FoundN: b} }

func asTypeError(err error) (*TypeError, bool) {
	te, ok := err.(*TypeError)
	return te, ok
}
