package dataflow

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
)

// DropFlagState is the value of a drop flag (rustc DropFlagState).
type DropFlagState uint8

const (
	// Present: the value is initialized and must be dropped.
	Present DropFlagState = iota
	// Absent: the value is uninitialized or moved out.
	Absent
)

// Value returns true for Present.
func (s DropFlagState) Value() bool { return s == Present }

// MovePathChildrenMatching returns the first child of path whose last
// projection satisfies cond.
func MovePathChildrenMatching(md *MoveData, path MovePathIndex, cond func(mir.PlaceElem) bool) (MovePathIndex, bool) {
	for c := md.MovePaths[path].FirstChild; c != NoMovePath; c = md.MovePaths[c].NextSibling {
		if _, e, ok := md.MovePaths[c].Place.Projection.Last(); ok && cond(e) {
			return c, true
		}
	}
	return NoMovePath, false
}

// OnLookupResultBits calls eachChild for the path of an exact lookup and
// all its descendants; an inexact lookup is an untracked access and does
// nothing.
func OnLookupResultBits(md *MoveData, lr LookupResult, eachChild func(MovePathIndex)) {
	if lr.Exact {
		OnAllChildrenBits(md, lr.Path, eachChild)
	}
}

// OnAllChildrenBits calls eachChild for mpi and all its descendants, in
// preorder.
func OnAllChildrenBits(md *MoveData, mpi MovePathIndex, eachChild func(MovePathIndex)) {
	eachChild(mpi)
	for c := md.MovePaths[mpi].FirstChild; c != NoMovePath; c = md.MovePaths[c].NextSibling {
		OnAllChildrenBits(md, c, eachChild)
	}
}

// DropFlagEffectsForFunctionEntry calls callback(mpi, Present) for every
// path of every argument and its descendants.
func DropFlagEffectsForFunctionEntry(body *mir.Body, md *MoveData, callback func(MovePathIndex, DropFlagState)) {
	for arg := mir.Local(1); int(arg) <= body.ArgCount; arg++ {
		lr := md.RevLookup.Find(mir.PlaceRef{Local: arg})
		OnLookupResultBits(md, lr, func(mpi MovePathIndex) { callback(mpi, Present) })
	}
}

// DropFlagEffectsForLocation calls callback with the drop flag changes at
// loc: Absent for every moved path (and descendants) and for a dropped
// place, then Present for deep and shallow inits.
func DropFlagEffectsForLocation(body *mir.Body, md *MoveData, loc mir.Location, callback func(MovePathIndex, DropFlagState)) {
	for _, mo := range md.LocMap.Get(loc) {
		OnAllChildrenBits(md, md.MoveOuts[mo].Path, func(mpi MovePathIndex) { callback(mpi, Absent) })
	}
	// A drop does not count as a move, but leaves the place uninitialized.
	bd := body.Block(loc.Block)
	if loc.StatementIndex == len(bd.Statements) {
		if d, ok := bd.Term().Kind.(*mir.Drop); ok {
			if lr := md.RevLookup.Find(d.Place.AsRef()); lr.Exact {
				OnAllChildrenBits(md, lr.Path, func(mpi MovePathIndex) { callback(mpi, Absent) })
			}
		}
	}
	for _, ii := range md.InitLocMap.Get(loc) {
		init := &md.Inits[ii]
		switch init.Kind {
		case InitDeep:
			OnAllChildrenBits(md, init.Path, func(mpi MovePathIndex) { callback(mpi, Present) })
		case InitShallow:
			callback(init.Path, Present)
		}
	}
}

// inactiveVariants lists the inactive variants at a SwitchInt edge: the
// complement of active if hasActive, else the variants in inactives
// (rustc InactiveVariants).
type inactiveVariants struct {
	hasActive bool
	active    mir.VariantIdx
	inactives []mir.VariantIdx
}

func (iv *inactiveVariants) contains(v mir.VariantIdx) bool {
	if iv.hasActive {
		return v != iv.active
	}
	for _, x := range iv.inactives {
		if x == v {
			return true
		}
	}
	return false
}

// onAllInactiveVariants calls handle for every path (and descendant) of a
// downcast of enumPlace to a variant that is inactive.
func onAllInactiveVariants(md *MoveData, enumPlace mir.Place, iv *inactiveVariants, handle func(MovePathIndex)) {
	lr := md.RevLookup.Find(enumPlace.AsRef())
	if !lr.Exact {
		return
	}
	for variantMpi := md.MovePaths[lr.Path].FirstChild; variantMpi != NoMovePath; variantMpi = md.MovePaths[variantMpi].NextSibling {
		variantPath := &md.MovePaths[variantMpi]
		baseProj, downcast, _ := variantPath.Place.Projection.Last()
		if baseProj.Len() != enumPlace.Projection.Len() || downcast.Kind != mir.ProjDowncast {
			base.Bugf("dataflow: child of enum path %v is not a downcast: %v", enumPlace, variantPath.Place)
		}
		if iv.contains(downcast.Variant()) {
			OnAllChildrenBits(md, variantMpi, handle)
		}
	}
}
