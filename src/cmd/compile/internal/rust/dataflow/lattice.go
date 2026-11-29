package dataflow

// Domain is the constraint of analysis states (rustc Analysis::Domain:
// Clone + JoinSemiLattice). States are pointer types mutated in place.
type Domain[D any] interface {
	// Join stores the least upper bound of the receiver and other in the
	// receiver and reports whether the receiver changed.
	Join(other D) bool
	// Clone returns an independent copy.
	Clone() D
	// CloneFrom overwrites the receiver with other, reusing storage.
	CloneFrom(other D)
	// Equal reports whether the receiver and other are the same state.
	Equal(other D) bool
}

// GenKill is the set of operations of a gen/kill transfer function (rustc
// GenKill).
type GenKill[T Idx] interface {
	Gen(elem T)
	Kill(elem T)
}

// BitSetDomain is a Domain that is a set of T: DenseBitSet, MixedBitSet.
type BitSetDomain[T Idx, S any] interface {
	Domain[S]
	GenKill[T]
	Contains(elem T) bool
}

// MaybeReachable extends a set lattice with a bottom value for unreachable
// code (rustc MaybeReachable). Gen and kill on an unreachable state do
// nothing; joining a reachable state into it makes it reachable.
type MaybeReachable[T Idx, S BitSetDomain[T, S]] struct {
	reachable bool
	hasSet    bool // set is allocated (it is kept for reuse when unreachable)
	set       S
}

// NewUnreachable returns the unreachable state.
func NewUnreachable[T Idx, S BitSetDomain[T, S]]() *MaybeReachable[T, S] {
	return &MaybeReachable[T, S]{}
}

// NewReachable returns the reachable state holding set.
func NewReachable[T Idx, S BitSetDomain[T, S]](set S) *MaybeReachable[T, S] {
	return &MaybeReachable[T, S]{reachable: true, hasSet: true, set: set}
}

// IsReachable reports whether the state is reachable.
func (m *MaybeReachable[T, S]) IsReachable() bool { return m.reachable }

// Set returns the set of a reachable state and whether the state is
// reachable (rustc `let MaybeReachable::Reachable(set) = state`).
func (m *MaybeReachable[T, S]) Set() (S, bool) {
	if !m.reachable {
		var zero S
		return zero, false
	}
	return m.set, true
}

// SetReachable makes the state reachable holding set.
func (m *MaybeReachable[T, S]) SetReachable(set S) {
	m.reachable, m.hasSet, m.set = true, true, set
}

// Contains reports whether the state contains elem; an unreachable state
// contains nothing.
func (m *MaybeReachable[T, S]) Contains(elem T) bool {
	return m.reachable && m.set.Contains(elem)
}

// Gen inserts elem into a reachable state.
func (m *MaybeReachable[T, S]) Gen(elem T) {
	if m.reachable {
		m.set.Gen(elem)
	}
}

// Kill removes elem from a reachable state.
func (m *MaybeReachable[T, S]) Kill(elem T) {
	if m.reachable {
		m.set.Kill(elem)
	}
}

// Join joins other into m; Unreachable is the bottom element.
func (m *MaybeReachable[T, S]) Join(other *MaybeReachable[T, S]) bool {
	switch {
	case !other.reachable:
		return false
	case !m.reachable:
		m.CloneFrom(other)
		return true
	}
	return m.set.Join(other.set)
}

// Clone returns an independent copy.
func (m *MaybeReachable[T, S]) Clone() *MaybeReachable[T, S] {
	if !m.reachable {
		return &MaybeReachable[T, S]{}
	}
	return &MaybeReachable[T, S]{reachable: true, hasSet: true, set: m.set.Clone()}
}

// CloneFrom overwrites m with other.
func (m *MaybeReachable[T, S]) CloneFrom(other *MaybeReachable[T, S]) {
	if !other.reachable {
		m.reachable = false
		return
	}
	if m.hasSet {
		m.set.CloneFrom(other.set)
	} else {
		m.set, m.hasSet = other.set.Clone(), true
	}
	m.reachable = true
}

// Equal reports whether m and other are the same state.
func (m *MaybeReachable[T, S]) Equal(other *MaybeReachable[T, S]) bool {
	if m.reachable != other.reachable {
		return false
	}
	return !m.reachable || m.set.Equal(other.set)
}
