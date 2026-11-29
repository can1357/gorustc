package dataflow

// FlatSetKind is the variant of a FlatSet.
type FlatSetKind uint8

const (
	// FlatBottom is ⊥ (the zero value).
	FlatBottom FlatSetKind = iota
	// FlatElem is a single known element.
	FlatElem
	// FlatTop is ⊤: any value.
	FlatTop
)

// FlatSet is the flat lattice over T (rustc lattice::FlatSet): ⊥ below
// every element, ⊤ above every element, distinct elements incomparable.
// The zero value is ⊥.
type FlatSet[T comparable] struct {
	Kind FlatSetKind
	Elem T
}

// FlatSetOf returns the element v.
func FlatSetOf[T comparable](v T) FlatSet[T] { return FlatSet[T]{Kind: FlatElem, Elem: v} }

// FlatSetTop returns ⊤.
func FlatSetTop[T comparable]() FlatSet[T] { return FlatSet[T]{Kind: FlatTop} }

// FlatAndThen applies f to an element; ⊥ and ⊤ are kept (rustc
// FlatSet::and_then).
func FlatAndThen[T, U comparable](s FlatSet[T], f func(T) FlatSet[U]) FlatSet[U] {
	switch s.Kind {
	case FlatElem:
		return f(s.Elem)
	case FlatTop:
		return FlatSet[U]{Kind: FlatTop}
	}
	return FlatSet[U]{}
}

// Join returns the least upper bound of s and o and whether it differs
// from s.
func (s FlatSet[T]) Join(o FlatSet[T]) (FlatSet[T], bool) {
	switch {
	case s.Kind == FlatTop || o.Kind == FlatBottom:
		return s, false
	case s.Kind == FlatElem && o.Kind == FlatElem && s.Elem == o.Elem:
		return s, false
	case s.Kind == FlatBottom && o.Kind == FlatElem:
		return o, true
	}
	return FlatSet[T]{Kind: FlatTop}, true
}

// IsBottom reports ⊥.
func (s FlatSet[T]) IsBottom() bool { return s.Kind == FlatBottom }

// Top returns ⊤ (rustc HasTop::TOP); the receiver is ignored.
func (FlatSet[T]) Top() FlatSet[T] { return FlatSet[T]{Kind: FlatTop} }
