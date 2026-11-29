package mir

import (
	"hash/maphash"
	"sync"
)

// Projection is an interned, immutable list of place projections (rustc
// &'tcx List<PlaceElem>). Equal lists are the same value, so Projection and
// [Place] are comparable with == and usable as map keys. The zero value is
// the empty list.
type Projection struct{ n *projNode }

// projNode is a node of the projection trie: the list parent ++ [elem].
type projNode struct {
	parent *projNode
	elems  []PlaceElem // the whole list, owned by the node
}

type projKey struct {
	parent *projNode
	elem   PlaceElem
}

const projShards = 64

var projTable [projShards]struct {
	mu sync.Mutex
	m  map[projKey]*projNode
}

var projSeed = maphash.MakeSeed()

func internProj(parent *projNode, e PlaceElem) *projNode {
	k := projKey{parent, e}
	sh := &projTable[maphash.Comparable(projSeed, k)%projShards]
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if n := sh.m[k]; n != nil {
		return n
	}
	if sh.m == nil {
		sh.m = make(map[projKey]*projNode)
	}
	var elems []PlaceElem
	if parent == nil {
		elems = []PlaceElem{e}
	} else {
		elems = make([]PlaceElem, len(parent.elems)+1)
		copy(elems, parent.elems)
		elems[len(parent.elems)] = e
	}
	n := &projNode{parent: parent, elems: elems}
	sh.m[k] = n
	return n
}

// NewProjection interns elems.
func NewProjection(elems ...PlaceElem) Projection {
	var n *projNode
	for _, e := range elems {
		n = internProj(n, e)
	}
	return Projection{n}
}

// Slice returns the projections in order. The slice must not be modified.
func (p Projection) Slice() []PlaceElem {
	if p.n == nil {
		return nil
	}
	return p.n.elems
}

// Len returns the number of projections.
func (p Projection) Len() int { return len(p.Slice()) }

// IsEmpty reports whether there are no projections.
func (p Projection) IsEmpty() bool { return p.n == nil }

// At returns projection i.
func (p Projection) At(i int) PlaceElem { return p.n.elems[i] }

// Append returns p ++ more.
func (p Projection) Append(more ...PlaceElem) Projection {
	n := p.n
	for _, e := range more {
		n = internProj(n, e)
	}
	return Projection{n}
}

// Prefix returns the first k projections.
func (p Projection) Prefix(k int) Projection {
	n := p.n
	for i := p.Len(); i > k; i-- {
		n = n.parent
	}
	return Projection{n}
}

// Last returns the last projection and the list without it.
func (p Projection) Last() (Projection, PlaceElem, bool) {
	if p.n == nil {
		return Projection{}, PlaceElem{}, false
	}
	return Projection{p.n.parent}, p.n.elems[len(p.n.elems)-1], true
}

// Place is a memory location: a local and a projection path (rustc Place).
// It is comparable.
type Place struct {
	Local      Local
	Projection Projection
}

// PlaceFromLocal returns the place of local l without projections.
func PlaceFromLocal(l Local) Place { return Place{Local: l} }

// ReturnPlaceP is the place of the return local (rustc
// Place::return_place).
var ReturnPlaceP = Place{Local: ReturnPlace}

// NewPlace returns the place of l projected by elems.
func NewPlace(l Local, elems ...PlaceElem) Place {
	return Place{Local: l, Projection: NewProjection(elems...)}
}

// AsLocal returns the local if p has no projections.
func (p Place) AsLocal() (Local, bool) { return p.Local, p.Projection.IsEmpty() }

// IsIndirect reports whether p contains a Deref (or PhantomDeref).
func (p Place) IsIndirect() bool {
	for _, e := range p.Projection.Slice() {
		if e.IsIndirect() {
			return true
		}
	}
	return false
}

// IsStableOffset reports whether p always refers to the same memory.
func (p Place) IsStableOffset() bool {
	for _, e := range p.Projection.Slice() {
		if !e.IsStableOffset() {
			return false
		}
	}
	return true
}

// IsIndirectFirstProjection reports whether the first projection is a
// Deref (equivalent to IsIndirect from AnalysisPostCleanup on, where derefs
// only appear first).
func (p Place) IsIndirectFirstProjection() bool {
	s := p.Projection.Slice()
	return len(s) > 0 && s[0].Kind == ProjDeref
}

// LocalOrDerefLocal returns the local if p is `_l` or `*_l`.
func (p Place) LocalOrDerefLocal() (Local, bool) {
	s := p.Projection.Slice()
	switch {
	case len(s) == 0:
		return p.Local, true
	case len(s) == 1 && (s[0].Kind == ProjDeref || s[0].Kind == ProjPhantomDeref):
		return p.Local, true
	}
	return NoLocal, false
}

// ProjectDeeper returns p with more projections appended.
func (p Place) ProjectDeeper(more ...PlaceElem) Place {
	return Place{Local: p.Local, Projection: p.Projection.Append(more...)}
}

// Deref returns `*p`.
func (p Place) Deref() Place { return p.ProjectDeeper(DerefElem) }

// LastProjection returns the base place and the last projection.
func (p Place) LastProjection() (Place, PlaceElem, bool) {
	base, e, ok := p.Projection.Last()
	return Place{Local: p.Local, Projection: base}, e, ok
}

// IterProjections calls f for each projection in evaluation order with the
// place it applies to: for `a.b.c`, (a, .b) then (a.b, .c). Iteration
// stops when f returns false.
func (p Place) IterProjections(f func(base Place, elem PlaceElem) bool) {
	s := p.Projection.Slice()
	if len(s) == 0 {
		return
	}
	bases := make([]*projNode, len(s))
	n := p.Projection.n
	for i := len(s) - 1; i >= 0; i-- {
		n = n.parent
		bases[i] = n
	}
	for i, e := range s {
		if !f(Place{Local: p.Local, Projection: Projection{bases[i]}}, e) {
			return
		}
	}
}

// IsPrefixOf reports whether p is a prefix of other.
func (p Place) IsPrefixOf(other Place) bool {
	if p.Local != other.Local {
		return false
	}
	k := p.Projection.Len()
	if k > other.Projection.Len() {
		return false
	}
	return other.Projection.Prefix(k) == p.Projection
}

// AccessedLocals returns the base local and every Index local of p.
func (p Place) AccessedLocals() []Local {
	ls := []Local{p.Local}
	for _, e := range p.Projection.Slice() {
		if e.Kind == ProjIndex {
			ls = append(ls, e.Local)
		}
	}
	return ls
}

// PlaceRef is a borrowed view of a place: a local and a projection slice
// (rustc PlaceRef). Use it to walk prefixes without interning.
type PlaceRef struct {
	Local      Local
	Projection []PlaceElem
}

// AsRef returns the PlaceRef view of p.
func (p Place) AsRef() PlaceRef { return PlaceRef{p.Local, p.Projection.Slice()} }

// ToPlace interns r.
func (r PlaceRef) ToPlace() Place { return NewPlace(r.Local, r.Projection...) }

// AsLocal returns the local if r has no projections.
func (r PlaceRef) AsLocal() (Local, bool) { return r.Local, len(r.Projection) == 0 }

// IsIndirect reports whether r contains a Deref.
func (r PlaceRef) IsIndirect() bool {
	for _, e := range r.Projection {
		if e.IsIndirect() {
			return true
		}
	}
	return false
}

// LastProjection returns the base and the last projection.
func (r PlaceRef) LastProjection() (PlaceRef, PlaceElem, bool) {
	if len(r.Projection) == 0 {
		return r, PlaceElem{}, false
	}
	n := len(r.Projection) - 1
	return PlaceRef{r.Local, r.Projection[:n]}, r.Projection[n], true
}

// IsPrefixOf reports whether r is a prefix of other.
func (r PlaceRef) IsPrefixOf(other PlaceRef) bool {
	if r.Local != other.Local || len(r.Projection) > len(other.Projection) {
		return false
	}
	for i, e := range r.Projection {
		if other.Projection[i] != e {
			return false
		}
	}
	return true
}
