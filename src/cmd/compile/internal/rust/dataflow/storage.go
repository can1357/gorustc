package dataflow

import "cmd/compile/internal/rust/mir"

// AlwaysStorageLiveLocals returns the locals of body without
// StorageLive/StorageDead statements, whose storage lives for the whole
// body (rustc always_storage_live_locals).
func AlwaysStorageLiveLocals(body *mir.Body) *DenseBitSet[mir.Local] {
	s := NewFilledDenseBitSet[mir.Local](len(body.LocalDecls))
	for _, bd := range body.BasicBlocks.All() {
		for i := range bd.Statements {
			if k := bd.Statements[i].Kind; k == mir.StmtStorageLive || k == mir.StmtStorageDead {
				s.Remove(bd.Statements[i].Local)
			}
		}
	}
	return s
}

// MaybeStorageLive is the forward analysis of the locals whose storage
// may be live (rustc MaybeStorageLive).
type MaybeStorageLive struct {
	AnalysisDefaults[*DenseBitSet[mir.Local]]
	alwaysLiveLocals *DenseBitSet[mir.Local]
}

// NewMaybeStorageLive returns the analysis; alwaysLiveLocals is usually
// AlwaysStorageLiveLocals(body).
func NewMaybeStorageLive(alwaysLiveLocals *DenseBitSet[mir.Local]) *MaybeStorageLive {
	return &MaybeStorageLive{alwaysLiveLocals: alwaysLiveLocals}
}

// IterateToFixpoint runs the analysis on body.
func (a *MaybeStorageLive) IterateToFixpoint(body *mir.Body) *Results[*DenseBitSet[mir.Local]] {
	return IterateToFixpoint(a, body)
}

// BottomValue is the empty set (all dead).
func (*MaybeStorageLive) BottomValue(body *mir.Body) *DenseBitSet[mir.Local] {
	return NewDenseBitSet[mir.Local](len(body.LocalDecls))
}

// InitializeStartBlock marks the always-live locals and the arguments
// live.
func (a *MaybeStorageLive) InitializeStartBlock(body *mir.Body, state *DenseBitSet[mir.Local]) {
	state.Union(a.alwaysLiveLocals)
	for arg := mir.Local(1); int(arg) <= body.ArgCount; arg++ {
		state.Insert(arg)
	}
}

// ApplyPrimaryStatementEffect applies StorageLive and StorageDead.
func (*MaybeStorageLive) ApplyPrimaryStatementEffect(state *DenseBitSet[mir.Local], stmt *mir.Statement, _ mir.Location) {
	switch stmt.Kind {
	case mir.StmtStorageLive:
		state.Gen(stmt.Local)
	case mir.StmtStorageDead:
		state.Kill(stmt.Local)
	}
}

// MaybeStorageDead is the forward analysis of the locals whose storage
// may be dead (rustc MaybeStorageDead).
type MaybeStorageDead struct {
	AnalysisDefaults[*DenseBitSet[mir.Local]]
	alwaysLiveLocals *DenseBitSet[mir.Local]
}

// NewMaybeStorageDead returns the analysis; alwaysLiveLocals is usually
// AlwaysStorageLiveLocals(body).
func NewMaybeStorageDead(alwaysLiveLocals *DenseBitSet[mir.Local]) *MaybeStorageDead {
	return &MaybeStorageDead{alwaysLiveLocals: alwaysLiveLocals}
}

// IterateToFixpoint runs the analysis on body.
func (a *MaybeStorageDead) IterateToFixpoint(body *mir.Body) *Results[*DenseBitSet[mir.Local]] {
	return IterateToFixpoint(a, body)
}

// BottomValue is the empty set (all live).
func (*MaybeStorageDead) BottomValue(body *mir.Body) *DenseBitSet[mir.Local] {
	return NewDenseBitSet[mir.Local](len(body.LocalDecls))
}

// InitializeStartBlock marks the variables and temporaries that are not
// always live dead (the return place and arguments are always live).
func (a *MaybeStorageDead) InitializeStartBlock(body *mir.Body, state *DenseBitSet[mir.Local]) {
	if a.alwaysLiveLocals.DomainSize() != len(body.LocalDecls) {
		bugf("dataflow: always-live locals domain %d for %d locals", a.alwaysLiveLocals.DomainSize(), len(body.LocalDecls))
	}
	lo, hi := body.VarsAndTemps()
	for l := lo; l < hi; l++ {
		if !a.alwaysLiveLocals.Contains(l) {
			state.Insert(l)
		}
	}
}

// ApplyPrimaryStatementEffect applies StorageLive and StorageDead.
func (*MaybeStorageDead) ApplyPrimaryStatementEffect(state *DenseBitSet[mir.Local], stmt *mir.Statement, _ mir.Location) {
	switch stmt.Kind {
	case mir.StmtStorageLive:
		state.Kill(stmt.Local)
	case mir.StmtStorageDead:
		state.Gen(stmt.Local)
	}
}

// MaybeRequiresStorage is the forward analysis of the locals whose storage
// cannot go away unobserved at each point (rustc MaybeRequiresStorage),
// used by the coroutine transform.
type MaybeRequiresStorage struct {
	AnalysisDefaults[*DenseBitSet[mir.Local]]
	// killableLocals: the locals fully moved and not borrowed at each
	// location.
	killableLocals LocationMap[[]mir.Local]
}

// NewMaybeRequiresStorage computes the killable locals of body from the
// results of MaybeBorrowedLocals.
func NewMaybeRequiresStorage(body *mir.Body, borrowedLocals *Results[*DenseBitSet[mir.Local]]) *MaybeRequiresStorage {
	v := &killableLocalsVisitor{cursor: borrowedLocals.Cursor(body), killable: NewLocationMap[[]mir.Local](body)}
	for _, bb := range mir.Preorder(&body.BasicBlocks) {
		mir.WalkBasicBlock(v, body, bb)
	}
	return &MaybeRequiresStorage{killableLocals: v.killable}
}

type killableLocalsVisitor struct {
	mir.VisitorBase
	cursor   *ResultsCursor[*DenseBitSet[mir.Local]]
	killable LocationMap[[]mir.Local]
}

func (v *killableLocalsVisitor) VisitLocal(l mir.Local, ctx mir.PlaceContext, loc mir.Location) {
	if ctx != mir.CtxMove {
		return
	}
	v.cursor.SeekBeforePrimaryEffect(loc)
	if !v.cursor.Get().Contains(l) {
		at := v.killable.At(loc)
		*at = append(*at, l)
	}
}

// IterateToFixpoint runs the analysis on body.
func (a *MaybeRequiresStorage) IterateToFixpoint(body *mir.Body) *Results[*DenseBitSet[mir.Local]] {
	return IterateToFixpoint(a, body)
}

// BottomValue is the empty set (all dead).
func (*MaybeRequiresStorage) BottomValue(body *mir.Body) *DenseBitSet[mir.Local] {
	return NewDenseBitSet[mir.Local](len(body.LocalDecls))
}

// InitializeStartBlock marks the arguments after the first (the
// coroutine's resume argument) live.
func (*MaybeRequiresStorage) InitializeStartBlock(body *mir.Body, state *DenseBitSet[mir.Local]) {
	for arg := mir.Local(2); int(arg) <= body.ArgCount; arg++ {
		state.Insert(arg)
	}
}

// ApplyEarlyStatementEffect: a place borrowed or assigned by a statement
// needs storage during it; StorageDead ends it.
func (*MaybeRequiresStorage) ApplyEarlyStatementEffect(state *DenseBitSet[mir.Local], stmt *mir.Statement, _ mir.Location) {
	borrowedLocalsGenStatement(state, stmt)
	switch stmt.Kind {
	case mir.StmtStorageDead:
		state.Kill(stmt.Local)
	case mir.StmtAssign, mir.StmtSetDiscriminant:
		state.Gen(stmt.Place.Local)
	}
}

// ApplyPrimaryStatementEffect: a moved local stops needing storage after
// the statement; an assigned place needs it after the statement, even if
// it was moved from in the rvalue.
func (a *MaybeRequiresStorage) ApplyPrimaryStatementEffect(state *DenseBitSet[mir.Local], stmt *mir.Statement, loc mir.Location) {
	a.checkForMove(state, loc)
	switch stmt.Kind {
	case mir.StmtAssign, mir.StmtSetDiscriminant:
		state.Gen(stmt.Place.Local)
	}
}

// ApplyEarlyTerminatorEffect: places borrowed by the terminator, call
// destinations and asm outputs need storage during it. A Yield's resume
// argument does not: it is written only on resume.
func (*MaybeRequiresStorage) ApplyEarlyTerminatorEffect(state *DenseBitSet[mir.Local], term *mir.Terminator, _ mir.Location) {
	borrowedLocalsGenTerminator(state, term)
	switch k := term.Kind.(type) {
	case *mir.Call:
		state.Gen(k.Destination.Local)
	case *mir.InlineAsm:
		for i := range k.Operands {
			op := &k.Operands[i]
			if (op.Kind == mir.AsmOpOut || op.Kind == mir.AsmOpInOut) && op.HasPlace {
				state.Gen(op.Place.Local)
			}
		}
	}
}

// ApplyPrimaryTerminatorEffect kills call destinations and asm outputs
// (regenerated by ApplyCallReturnEffect on the return edge only) and
// moved locals.
func (a *MaybeRequiresStorage) ApplyPrimaryTerminatorEffect(state *DenseBitSet[mir.Local], term *mir.Terminator, loc mir.Location) {
	switch k := term.Kind.(type) {
	case *mir.Call:
		state.Kill(k.Destination.Local)
	case *mir.InlineAsm:
		CallReturnPlaces{Kind: ReturnInlineAsm, Operands: k.Operands}.ForEach(func(p mir.Place) { state.Kill(p.Local) })
	}
	a.checkForMove(state, loc)
}

// ApplyCallReturnEffect marks the written places' locals live.
func (*MaybeRequiresStorage) ApplyCallReturnEffect(state *DenseBitSet[mir.Local], _ mir.BasicBlock, places CallReturnPlaces) {
	places.ForEach(func(p mir.Place) { state.Gen(p.Local) })
}

// checkForMove kills the locals fully moved and not borrowed at loc.
func (a *MaybeRequiresStorage) checkForMove(state *DenseBitSet[mir.Local], loc mir.Location) {
	for _, l := range a.killableLocals.Get(loc) {
		state.Kill(l)
	}
}
