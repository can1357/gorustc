package dataflow

import "cmd/compile/internal/rust/mir"

// unDerefer reverts the effect of deref temporaries (`_t = CopyForDeref(p)`
// followed by `(*_t)...`) for move-path lookup (rustc UnDerefer): every
// deref temp records the chain of places it stands for.
type unDerefer struct {
	derefChains [][]mir.PlaceRef // indexed by local; allocated on first insert
}

// insert records that local is a deref temp for reffed, moving reffed's
// own chain (if reffed is based on another deref temp) into local's.
func (u *unDerefer) insert(nlocals int, local mir.Local, reffed mir.PlaceRef) {
	if u.derefChains == nil {
		u.derefChains = make([][]mir.PlaceRef, nlocals)
	}
	chain := u.derefChains[reffed.Local]
	u.derefChains[reffed.Local] = nil
	u.derefChains[local] = append(chain, reffed)
}

// derefChain returns the places behind deref temp local.
func (u *unDerefer) derefChain(local mir.Local) []mir.PlaceRef {
	if u.derefChains == nil {
		return nil
	}
	return u.derefChains[local]
}

// iterProjections returns an iterator over the projections of place and
// of the deref chain of its local, each with the place it applies to
// (rustc UnDerefer::iter_projections).
func (u *unDerefer) iterProjections(place mir.PlaceRef) projectionIter {
	it := projectionIter{}
	if len(place.Projection) != 0 {
		it.chain = u.derefChain(place.Local)
		it.last, it.hasLast = place, true
	}
	return it
}

// projectionIter walks the projections of a deref chain followed by a
// final place.
type projectionIter struct {
	chain   []mir.PlaceRef
	last    mir.PlaceRef
	hasLast bool
	projIdx int
}

// next returns the next (base, elem) pair.
func (it *projectionIter) next() (mir.PlaceRef, mir.PlaceElem, bool) {
	var place mir.PlaceRef
	switch {
	case len(it.chain) > 0:
		place = it.chain[0]
	case it.hasLast:
		place = it.last
	default:
		return mir.PlaceRef{}, mir.PlaceElem{}, false
	}
	partial := mir.PlaceRef{Local: place.Local, Projection: place.Projection[:it.projIdx:it.projIdx]}
	elem := place.Projection[it.projIdx]
	if it.projIdx == len(place.Projection)-1 {
		it.projIdx = 0
		if len(it.chain) > 0 {
			it.chain = it.chain[1:]
		} else {
			it.hasLast = false
		}
	} else {
		it.projIdx++
	}
	return partial, elem, true
}
