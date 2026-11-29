package dataflow

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
)

// MaybeLiveLocals is the backward live-variable analysis (rustc
// MaybeLiveLocals). References count as uses only where they are
// created, and it is field-insensitive: assigning a projection of x does
// not define x. Combine it with MaybeBorrowedLocals.
type MaybeLiveLocals struct {
	AnalysisDefaults[*DenseBitSet[mir.Local]]
	tf LivenessTransferFunction // reused across effects
}

// Direction returns Backward.
func (*MaybeLiveLocals) Direction() Direction { return Backward }

// IterateToFixpoint runs the analysis on body.
func (a *MaybeLiveLocals) IterateToFixpoint(body *mir.Body) *Results[*DenseBitSet[mir.Local]] {
	return IterateToFixpoint(a, body)
}

// BottomValue is the empty set (nothing live).
func (*MaybeLiveLocals) BottomValue(body *mir.Body) *DenseBitSet[mir.Local] {
	return NewDenseBitSet[mir.Local](len(body.LocalDecls))
}

// InitializeStartBlock does nothing: no local is live before a use.
func (*MaybeLiveLocals) InitializeStartBlock(*mir.Body, *DenseBitSet[mir.Local]) {}

// ApplyPrimaryStatementEffect applies the defs and uses of stmt.
func (a *MaybeLiveLocals) ApplyPrimaryStatementEffect(state *DenseBitSet[mir.Local], stmt *mir.Statement, loc mir.Location) {
	a.tf.State = state
	mir.WalkStatement(&a.tf, stmt, loc)
}

// ApplyPrimaryTerminatorEffect applies the defs and uses of term.
func (a *MaybeLiveLocals) ApplyPrimaryTerminatorEffect(state *DenseBitSet[mir.Local], term *mir.Terminator, loc mir.Location) {
	a.tf.State = state
	mir.WalkTerminator(&a.tf, term, loc)
}

// ApplyCallReturnEffect defines the written places (the resume argument
// of a Yield is applied as a whole place visit).
func (*MaybeLiveLocals) ApplyCallReturnEffect(state *DenseBitSet[mir.Local], _ mir.BasicBlock, places CallReturnPlaces) {
	if places.Kind == ReturnYield {
		p := places.Place
		mir.WalkPlace(&yieldResumeEffect{state: state}, &p, mir.CtxYield, mir.StartLocation)
		return
	}
	places.ForEach(func(p mir.Place) {
		if l, ok := p.AsLocal(); ok {
			state.Kill(l)
		}
	})
}

// LivenessTransferFunction is the MIR visitor applying the liveness
// effect of a statement or terminator to State (rustc
// LivenessTransferFunction).
type LivenessTransferFunction struct {
	mir.VisitorBase
	State GenKill[mir.Local]
}

// VisitPlace applies the def/use of place.
func (v *LivenessTransferFunction) VisitPlace(place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	if ctx == mir.CtxYield {
		// The resume place is written only when the coroutine resumes;
		// see ApplyCallReturnEffect.
		return
	}
	switch DefUseForPlace(*place, ctx) {
	case DefUseDef:
		// A call or asm output defines its place only on successful
		// return, handled by ApplyCallReturnEffect.
		if ctx != mir.CtxCall && ctx != mir.CtxAsmOutput {
			v.State.Kill(place.Local)
		}
	case DefUseUse:
		v.State.Gen(place.Local)
	}
	visitProjection(v, place, ctx, loc)
}

// VisitLocal applies the def/use of a bare local.
func (v *LivenessTransferFunction) VisitLocal(l mir.Local, ctx mir.PlaceContext, _ mir.Location) {
	applyDefUse(v.State, mir.PlaceFromLocal(l), ctx)
}

// visitProjection visits the projections of place innermost-last (rustc
// visit_projection / super_projection).
func visitProjection(v mir.Visitor, place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	elems := place.Projection.Slice()
	for i := len(elems) - 1; i >= 0; i-- {
		v.VisitProjectionElem(mir.PlaceRef{Local: place.Local, Projection: elems[:i:i]}, elems[i], ctx, loc)
	}
}

type yieldResumeEffect struct {
	mir.VisitorBase
	state *DenseBitSet[mir.Local]
}

func (v *yieldResumeEffect) VisitPlace(place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	applyDefUse(v.state, *place, ctx)
	visitProjection(v, place, ctx, loc)
}

func (v *yieldResumeEffect) VisitLocal(l mir.Local, ctx mir.PlaceContext, _ mir.Location) {
	applyDefUse(v.state, mir.PlaceFromLocal(l), ctx)
}

// DefUse classifies an access for liveness (rustc DefUse).
type DefUse uint8

const (
	// DefUseDef is a full write of the local.
	DefUseDef DefUse = iota
	// DefUseUse is a read of any part of the local.
	DefUseUse
	// DefUsePartialWrite is a write of part of the local.
	DefUsePartialWrite
	// DefUseNonUse is a non-use such as a storage marker or debuginfo.
	DefUseNonUse
)

func applyDefUse(state GenKill[mir.Local], place mir.Place, ctx mir.PlaceContext) {
	switch DefUseForPlace(place, ctx) {
	case DefUseDef:
		state.Kill(place.Local)
	case DefUseUse:
		state.Gen(place.Local)
	}
}

// DefUseForPlace classifies an access of place in ctx (rustc
// DefUse::for_place).
func DefUseForPlace(place mir.Place, ctx mir.PlaceContext) DefUse {
	switch ctx {
	case mir.CtxStorageLive, mir.CtxStorageDead, mir.CtxVarDebugInfo:
		return DefUseNonUse
	case mir.CtxCall, mir.CtxYield, mir.CtxAsmOutput, mir.CtxStore:
		// `*p = 4` uses p.
		switch {
		case place.IsIndirect():
			return DefUseUse
		case place.Projection.IsEmpty():
			return DefUseDef
		}
		return DefUsePartialWrite
	case mir.CtxSetDiscriminant:
		if place.IsIndirect() {
			return DefUseUse
		}
		return DefUsePartialWrite
	case mir.CtxMutRawBorrow, mir.CtxBorrow, mir.CtxDrop, mir.CtxRawBorrow, mir.CtxCopy,
		mir.CtxInspect, mir.CtxMove, mir.CtxSharedBorrow:
		return DefUseUse
	}
	base.Bugf("dataflow: projection context %v must be handled by the caller", ctx)
	return DefUseNonUse
}

// MaybeTransitiveLiveLocals is MaybeLiveLocals that does not count uses
// in dead assignments, for dead store elimination (rustc
// MaybeTransitiveLiveLocals).
type MaybeTransitiveLiveLocals struct {
	AnalysisDefaults[*DenseBitSet[mir.Local]]
	live            MaybeLiveLocals
	alwaysLive      *DenseBitSet[mir.Local]
	debuginfoLocals *DenseBitSet[mir.Local]
}

// NewMaybeTransitiveLiveLocals returns the analysis; stores to locals in
// alwaysLive (at least every borrowed local) are always live.
func NewMaybeTransitiveLiveLocals(alwaysLive, debuginfoLocals *DenseBitSet[mir.Local]) *MaybeTransitiveLiveLocals {
	return &MaybeTransitiveLiveLocals{alwaysLive: alwaysLive, debuginfoLocals: debuginfoLocals}
}

// CanBeRemovedIfDead returns the place stmt stores to if the statement
// may be removed when that place is dead.
func CanBeRemovedIfDead(stmt *mir.Statement, alwaysLive, debuginfoLocals *DenseBitSet[mir.Local]) (mir.Place, bool) {
	var dest mir.Place
	switch stmt.Kind {
	case mir.StmtAssign:
		_, isLocal := stmt.Place.AsLocal()
		_, isRef := stmt.Rvalue.(*mir.Ref)
		asDebuginfo := isLocal && isRef
		if !mir.IsSafeToRemove(stmt.Rvalue) || (debuginfoLocals.Contains(stmt.Place.Local) && !asDebuginfo) {
			return mir.Place{}, false
		}
		dest = stmt.Place
	case mir.StmtSetDiscriminant:
		if debuginfoLocals.Contains(stmt.Place.Local) {
			return mir.Place{}, false
		}
		dest = stmt.Place
	default:
		return mir.Place{}, false
	}
	if !dest.IsIndirect() && !alwaysLive.Contains(dest.Local) {
		return dest, true
	}
	return mir.Place{}, false
}

// Direction returns Backward.
func (*MaybeTransitiveLiveLocals) Direction() Direction { return Backward }

// IterateToFixpoint runs the analysis on body.
func (a *MaybeTransitiveLiveLocals) IterateToFixpoint(body *mir.Body) *Results[*DenseBitSet[mir.Local]] {
	return IterateToFixpoint(a, body)
}

// BottomValue is the empty set.
func (*MaybeTransitiveLiveLocals) BottomValue(body *mir.Body) *DenseBitSet[mir.Local] {
	return NewDenseBitSet[mir.Local](len(body.LocalDecls))
}

// InitializeStartBlock does nothing.
func (*MaybeTransitiveLiveLocals) InitializeStartBlock(*mir.Body, *DenseBitSet[mir.Local]) {}

// ApplyPrimaryStatementEffect skips dead stores, else is MaybeLiveLocals.
func (a *MaybeTransitiveLiveLocals) ApplyPrimaryStatementEffect(state *DenseBitSet[mir.Local], stmt *mir.Statement, loc mir.Location) {
	if dest, ok := CanBeRemovedIfDead(stmt, a.alwaysLive, a.debuginfoLocals); ok && !state.Contains(dest.Local) {
		return
	}
	a.live.ApplyPrimaryStatementEffect(state, stmt, loc)
}

// ApplyPrimaryTerminatorEffect is MaybeLiveLocals'.
func (a *MaybeTransitiveLiveLocals) ApplyPrimaryTerminatorEffect(state *DenseBitSet[mir.Local], term *mir.Terminator, loc mir.Location) {
	a.live.ApplyPrimaryTerminatorEffect(state, term, loc)
}

// ApplyCallReturnEffect is MaybeLiveLocals'.
func (a *MaybeTransitiveLiveLocals) ApplyCallReturnEffect(state *DenseBitSet[mir.Local], block mir.BasicBlock, places CallReturnPlaces) {
	a.live.ApplyCallReturnEffect(state, block, places)
}
