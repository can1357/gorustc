package mirxform

// The flow-sensitive qualif analysis (port of
// rustc_const_eval::check_consts::resolver) and the part of check.rs that
// mir_const_qualif needs: the qualifs of the return place at the return
// terminator.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// qualifState is the state of the flow-sensitive analysis (rustc
// resolver::State): which locals have the qualif and which had their
// address taken (and may become qualified through indirect mutation).
type qualifState struct {
	qualif *dataflow.MixedBitSet[mir.Local]
	borrow *dataflow.MixedBitSet[mir.Local]
}

// Join joins other into s. Like rustc, the borrow sets are only joined
// when the qualif sets did not change (`a.join() || b.join()`); the
// fixpoint iteration revisits the block in that case.
func (s *qualifState) Join(other *qualifState) bool {
	return s.qualif.Join(other.qualif) || s.borrow.Join(other.borrow)
}

// Clone returns a copy of s.
func (s *qualifState) Clone() *qualifState {
	return &qualifState{qualif: s.qualif.Clone(), borrow: s.borrow.Clone()}
}

// CloneFrom overwrites s with other.
func (s *qualifState) CloneFrom(other *qualifState) {
	s.qualif.CloneFrom(other.qualif)
	s.borrow.CloneFrom(other.borrow)
}

// Equal reports whether s and other are the same state.
func (s *qualifState) Equal(other *qualifState) bool {
	return s.qualif.Equal(other.qualif) && s.borrow.Equal(other.borrow)
}

// flowSensitiveAnalysis propagates qualif q between locals (rustc
// FlowSensitiveAnalysis). It owns one transfer function visitor, rebound
// to the state of each call; analyses run on one goroutine.
type flowSensitiveAnalysis struct {
	dataflow.AnalysisDefaults[*qualifState]
	tf transferFunction
}

func newFlowSensitiveAnalysis(cx *constCx, q qualif) *flowSensitiveAnalysis {
	return &flowSensitiveAnalysis{tf: transferFunction{cx: cx, q: q}}
}

// BottomValue returns empty sets.
func (a *flowSensitiveAnalysis) BottomValue(body *mir.Body) *qualifState {
	n := len(body.LocalDecls)
	return &qualifState{qualif: dataflow.NewMixedBitSet[mir.Local](n), borrow: dataflow.NewMixedBitSet[mir.Local](n)}
}

// InitializeStartBlock qualifies the arguments by type.
func (a *flowSensitiveAnalysis) InitializeStartBlock(body *mir.Body, state *qualifState) {
	tf := a.bind(state)
	state.qualif.Clear()
	state.borrow.Clear()
	for _, arg := range body.Args() {
		if tf.q.inAnyValueOfTy(tf.cx, body.LocalDecls[arg].Ty) {
			state.qualif.Insert(arg)
		}
	}
}

// ApplyPrimaryStatementEffect runs the transfer function on stmt.
func (a *flowSensitiveAnalysis) ApplyPrimaryStatementEffect(state *qualifState, stmt *mir.Statement, loc mir.Location) {
	mir.WalkStatement(a.bind(state), stmt, loc)
}

// ApplyPrimaryTerminatorEffect runs the transfer function on term (the
// call destination is handled by ApplyCallReturnEffect).
func (a *flowSensitiveAnalysis) ApplyPrimaryTerminatorEffect(state *qualifState, term *mir.Terminator, loc mir.Location) {
	mir.WalkTerminator(a.bind(state), term, loc)
}

// ApplyCallReturnEffect qualifies call results by type: another
// function's internals are not analyzed.
func (a *flowSensitiveAnalysis) ApplyCallReturnEffect(state *qualifState, _ mir.BasicBlock, places dataflow.CallReturnPlaces) {
	tf := a.bind(state)
	places.ForEach(func(p mir.Place) {
		v := tf.q.inAnyValueOfTy(tf.cx, tf.cx.placeTy(p.AsRef()).Ty)
		if !p.IsIndirect() {
			tf.assignQualifDirect(p, v)
		}
	})
}

func (a *flowSensitiveAnalysis) bind(state *qualifState) *transferFunction {
	a.tf.state = state
	return &a.tf
}

// transferFunction is the visitor applying the effect of statements and
// terminators to a qualifState (rustc resolver::TransferFunction).
// Indirect assignments are accounted for by qualifying a local as soon as
// a borrow that allows mutation of a place of a qualified type is taken.
type transferFunction struct {
	mir.VisitorBase
	cx    *constCx
	q     qualif
	state *qualifState
}

func (tf *transferFunction) assignQualifDirect(place mir.Place, value bool) {
	if !value {
		place.IterProjections(func(b mir.Place, _ mir.PlaceElem) bool {
			bt := tf.cx.placeTy(b.AsRef()).Ty
			if bt.IsUnion() && tf.q.inAnyValueOfTy(tf.cx, bt) {
				value = true
				return false
			}
			return true
		})
	}
	// Like rustc, an unqualified full overwrite does not clear the qualif.
	if value {
		tf.state.qualif.Insert(place.Local)
	}
}

func (tf *transferFunction) VisitOperand(op *mir.Operand, loc mir.Location) {
	mir.SuperOperand(tf, op, loc)
	if !tf.q.isClearedOnMove() {
		return
	}
	if op.Kind == mir.OpMove {
		if l, ok := op.Place.AsLocal(); ok && !tf.state.borrow.Contains(l) {
			tf.state.qualif.Remove(l)
		}
	}
}

func (tf *transferFunction) VisitAssign(place *mir.Place, rv mir.Rvalue, loc mir.Location) {
	v := inRvalue(tf.cx, tf.q, tf.state.qualif.Contains, rv)
	if !place.IsIndirect() {
		tf.assignQualifDirect(*place, v)
	}
	// The left-hand side is qualified before visiting rv, since moves in
	// rv may clear qualifs.
	mir.SuperAssign(tf, place, rv, loc)
}

func (tf *transferFunction) VisitRvalue(rv mir.Rvalue, loc mir.Location) {
	mir.SuperRvalue(tf, rv, loc)
	switch rv := rv.(type) {
	case *mir.RawPtr:
		// Raw pointers conservatively allow mutation.
		if !rv.Place.IsIndirect() {
			tf.qualifyBorrowed(rv.Place.Local, tf.cx.placeTy(rv.Place.AsRef()).Ty)
		}
	case *mir.Ref:
		if !rv.Place.IsIndirect() && tf.refAllowsMutation(rv.Kind, rv.Place) {
			tf.qualifyBorrowed(rv.Place.Local, tf.cx.placeTy(rv.Place.AsRef()).Ty)
		}
	case *mir.Reborrow:
		if !rv.Place.IsIndirect() && (rv.Mutability == ty.Mut || !tf.cx.tcx.IsFreeze(tf.cx.typingEnv, rv.Ty)) {
			tf.qualifyBorrowed(rv.Place.Local, rv.Ty)
		}
	}
}

func (tf *transferFunction) qualifyBorrowed(l mir.Local, t *ty.Ty) {
	if tf.q.inAnyValueOfTy(tf.cx, t) {
		tf.state.qualif.Insert(l)
		tf.state.borrow.Insert(l)
	}
}

// refAllowsMutation: mutable borrows always, shared borrows of !Freeze
// places.
func (tf *transferFunction) refAllowsMutation(k mir.BorrowKind, place mir.Place) bool {
	if k == mir.BorrowMut {
		return true
	}
	return !tf.cx.tcx.IsFreeze(tf.cx.typingEnv, tf.cx.placeTy(place.AsRef()).Ty)
}

func (tf *transferFunction) VisitStatement(s *mir.Statement, loc mir.Location) {
	if s.Kind == mir.StmtStorageDead {
		tf.state.qualif.Remove(s.Local)
		tf.state.borrow.Remove(s.Local)
		return
	}
	mir.SuperStatement(tf, s, loc)
}

// returnPlaceQualifs computes the qualifs of the return place at the first
// Return terminator (rustc Qualifs::in_return_place); bodies without one
// diverge and get the qualifs of any value of the return type.
func returnPlaceQualifs(cx *constCx) mir.ConstQualifs {
	body := cx.body
	for bb := range body.BasicBlocks.Len() {
		if _, ok := body.Block(mir.BasicBlock(bb)).Term().Kind.(*mir.Return); !ok {
			continue
		}
		loc := body.TerminatorLoc(mir.BasicBlock(bb))
		return mir.ConstQualifs{
			NeedsDrop:         returnPlaceHas(cx, qualifNeedsDrop, loc),
			NeedsNonConstDrop: returnPlaceHas(cx, qualifNeedsNonConstDrop, loc),
			HasMutInterior:    returnPlaceHas(cx, qualifHasMutInterior, loc),
		}
	}
	return qualifsOfAnyValue(cx, body.ReturnTy())
}

// returnPlaceHas reports whether the return place has q before the primary
// effect at loc (rustc Qualifs::in_local), running the dataflow analysis
// only when the type alone does not decide.
func returnPlaceHas(cx *constCx, q qualif, loc mir.Location) bool {
	t := cx.body.LocalDecls[mir.ReturnPlace].Ty
	if !t.HasOpaque() && !q.inAnyValueOfTy(cx, t) {
		return false
	}
	cur := dataflow.IterateToFixpoint[*qualifState](newFlowSensitiveAnalysis(cx, q), cx.body).Cursor(cx.body)
	cur.SeekBeforePrimaryEffect(loc)
	return cur.Get().qualif.Contains(mir.ReturnPlace)
}

// constQualifsOfBody computes rustc's mir_const_qualif on body, the built
// MIR of a const, static or const fn after rustc's mir_built passes.
func constQualifsOfBody(tcx *middle.Ctxt, body *mir.Body) mir.ConstQualifs {
	cx := newConstCx(tcx, body)
	if !cx.hasConstKind {
		base.Bugf("mirxform: mir_const_qualif should only be called on const fns and const items, not %s", tcx.DefPathStr(body.Source.DefId()))
	}
	if body.ReturnTy().HasError() {
		return mir.ConstQualifs{}
	}
	return returnPlaceQualifs(cx)
}
