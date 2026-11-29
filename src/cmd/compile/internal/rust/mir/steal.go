package mir

import (
	"sync/atomic"

	"cmd/compile/internal/rust/base"
)

// Steal holds a query result that the next stage of the MIR pipeline takes
// over and mutates in place (rustc Steal). The query memo keeps only the
// wrapper, so the value is freed once its consumer has stolen it and is
// done with it.
//
// The contract, as in rustc: a provider that steals a result first ensures
// every query that borrows it has run (mir_promoted ensures
// mir_const_qualif, coroutine_by_move_body_def_id and trivial_const before
// stealing mir_built; mir_drops_elaborated_and_const_checked ensures
// mir_coroutine_witnesses, mir_inliner_callees and, once borrow checking
// exists, mir_borrowck before stealing mir_promoted). Borrowing or
// stealing a stolen value is an ICE. Readers that need a stage's result
// after it may have been stolen (MIR dumps) recompute it instead.
type Steal[T any] struct {
	p atomic.Pointer[T]
}

// NewSteal wraps v.
func NewSteal[T any](v *T) *Steal[T] {
	s := &Steal[T]{}
	s.p.Store(v)
	return s
}

// Borrow returns the value without taking it. The result must not be
// mutated, and must not be used after the value's stealer may have run.
func (s *Steal[T]) Borrow() *T {
	v := s.p.Load()
	if v == nil {
		base.Bugf("mir: attempted to read from stolen value of type %T", v)
	}
	return v
}

// Steal takes the value; the caller owns it from now on.
func (s *Steal[T]) Steal() *T {
	v := s.p.Swap(nil)
	if v == nil {
		base.Bugf("mir: attempted to steal from stolen value of type %T", v)
	}
	return v
}

// IsStolen reports whether the value has been taken.
func (s *Steal[T]) IsStolen() bool { return s.p.Load() == nil }
