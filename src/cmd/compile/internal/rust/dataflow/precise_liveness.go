package dataflow

// Port of rustc_mir_dataflow/src/impls/precise_liveness.rs, and of
// rustc_middle's VisitPlacesWith.
//
// LivenessMatrix computes the points where each local must have a
// distinct allocation: one row per local, and two locals may share an
// address only if their rows are disjoint. Each statement and terminator
// is split into an early point, where operands are read, and a late point,
// where destinations are written.
//
// A live range starts at the late point of a statement or terminator that
// writes the local without a Deref. It ends at StorageLive or StorageDead,
// at the early point of a whole-local move operand, or at the last use of
// the local on a path (for locals whose address is never observed). Move
// arguments of a Call stay live through the late point of the call, so they
// conflict with each other and with the destination: the callee owns those
// places during the call.
//
// Three passes: a backward liveness analysis finds the last use of every
// unborrowed local on each path (kill points); a forward analysis combines
// them with writes, moves and storage markers into the allocations live on
// entry to each block; a final walk builds the matrix with early/late
// precision.
//
// rustc's dump_liveness_matrix (the -Zdump-mir extra-data dump) is not
// ported: gorustc's dumper has no per-location extra data.

import "cmd/compile/internal/rust/mir"

// VisitPlacesWith calls F for every place and every bare local a walked
// statement or terminator mentions, with its context; Index locals of
// projections are reported as places too (rustc VisitPlacesWith).
type VisitPlacesWith struct {
	mir.VisitorBase
	F func(place mir.Place, ctx mir.PlaceContext)
}

// VisitLocal reports a bare local as a place.
func (v *VisitPlacesWith) VisitLocal(l mir.Local, ctx mir.PlaceContext, _ mir.Location) {
	v.F(mir.PlaceFromLocal(l), ctx)
}

// VisitPlace reports the place, then the locals of its projections.
func (v *VisitPlacesWith) VisitPlace(place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	v.F(*place, ctx)
	visitProjection(v, place, ctx, loc)
}

// VisitAllocatedLocalsWith calls F for the locals a walked statement or
// terminator allocates by writing them (whole or partially, not through a
// Deref) as part of evaluating a destination place (rustc
// VisitAllocatedLocalsWith).
type VisitAllocatedLocalsWith struct {
	mir.VisitorBase
	F func(l mir.Local, ctx mir.PlaceContext)
}

// VisitPlace reports place's local if place is written.
func (v *VisitAllocatedLocalsWith) VisitPlace(place *mir.Place, ctx mir.PlaceContext, _ mir.Location) {
	switch DefUseForPlace(*place, ctx) {
	case DefUseDef, DefUsePartialWrite:
		v.F(place.Local, ctx)
	}
}

// VisitDeallocatedLocalsWith calls F for the locals a walked statement or
// terminator frees: storage markers and bare-local move operands (rustc
// VisitDeallocatedLocalsWith).
type VisitDeallocatedLocalsWith struct {
	mir.VisitorBase
	F func(l mir.Local, ctx mir.PlaceContext)
}

// VisitStatement reports storage markers (StorageLive resets a local to
// live-but-unallocated, freeing its allocation) and walks other statements.
func (v *VisitDeallocatedLocalsWith) VisitStatement(s *mir.Statement, loc mir.Location) {
	switch s.Kind {
	case mir.StmtStorageLive:
		v.F(s.Local, mir.CtxStorageLive)
	case mir.StmtStorageDead:
		v.F(s.Local, mir.CtxStorageDead)
	default:
		mir.SuperStatement(v, s, loc)
	}
}

// VisitOperand reports the local of a bare-local move.
func (v *VisitDeallocatedLocalsWith) VisitOperand(op *mir.Operand, _ mir.Location) {
	if op.Kind == mir.OpMove {
		if l, ok := op.Place.AsLocal(); ok {
			v.F(l, mir.CtxMove)
		}
	}
}

// killPoint is a local whose last use on some path is at point.
type killPoint struct {
	local mir.Local
	point PointIndex
}

// killPoints are the last-use points of unborrowed locals and, per block,
// the locals live on entry (borrowed locals always are); a local missing
// from liveOnEntry is implicitly killed at the block's start.
type killPoints struct {
	liveOnEntry []*DenseBitSet[mir.Local]
	kills       []killPoint
	// byPoint is, per point, the range of kills at that point.
	byPoint []struct{ lo, hi int32 }
}

// at returns the kills at point p.
func (k *killPoints) at(p PointIndex) []killPoint {
	r := k.byPoint[p]
	return k.kills[r.lo:r.hi]
}

func computeKillPoints(body *mir.Body, points *DenseLocationMap) *killPoints {
	maybeLive := (&MaybeLiveLocals{}).IterateToFixpoint(body)
	borrowed := BorrowedLocals(body)

	// Borrowed locals start live on entry; they are never killed.
	k := &killPoints{liveOnEntry: make([]*DenseBitSet[mir.Local], body.BasicBlocks.Len())}
	for i := range k.liveOnEntry {
		k.liveOnEntry[i] = borrowed.Clone()
	}
	vis := &killPointsVisitor{k: k, borrowed: borrowed, points: points}
	vis.stmtPlaces.F = func(place mir.Place, ctx mir.PlaceContext) {
		if !ctx.IsUse() {
			return
		}
		vis.use(place.Local)
	}
	vis.termPlaces.F = func(place mir.Place, ctx mir.PlaceContext) {
		// Edge uses are implicitly killed through liveOnEntry at the start
		// of the successor.
		switch ctx {
		case mir.CtxAsmOutput, mir.CtxCall, mir.CtxYield:
			return
		}
		if !ctx.IsUse() {
			return
		}
		vis.use(place.Local)
	}
	VisitReachableResults(body, maybeLive, vis)

	// Every location is visited once, so its kills are contiguous.
	k.byPoint = make([]struct{ lo, hi int32 }, points.NumPoints())
	for i := 0; i < len(k.kills); {
		j := i + 1
		for j < len(k.kills) && k.kills[j].point == k.kills[i].point {
			j++
		}
		k.byPoint[k.kills[i].point] = struct{ lo, hi int32 }{int32(i), int32(j)}
		i = j
	}
	return k
}

// killPointsVisitor collects kill points from the MaybeLiveLocals results.
type killPointsVisitor struct {
	ResultsVisitorDefaults[*DenseBitSet[mir.Local]]
	k          *killPoints
	borrowed   *DenseBitSet[mir.Local]
	points     *DenseLocationMap
	stmtPlaces VisitPlacesWith
	termPlaces VisitPlacesWith
	// state and point are the live-out state and point being visited.
	state *DenseBitSet[mir.Local]
	point PointIndex
}

// use records a kill point if l is used at the current point but dead
// after it.
func (v *killPointsVisitor) use(l mir.Local) {
	if !v.state.Contains(l) && !v.borrowed.Contains(l) {
		v.k.kills = append(v.k.kills, killPoint{l, v.point})
	}
}

// VisitBlockExit adds the unborrowed locals live at the start of block.
func (v *killPointsVisitor) VisitBlockExit(state *DenseBitSet[mir.Local], block mir.BasicBlock) {
	v.k.liveOnEntry[block].Union(state)
}

// VisitAfterEarlyStatementEffect sees the state live after stmt.
func (v *killPointsVisitor) VisitAfterEarlyStatementEffect(state *DenseBitSet[mir.Local], stmt *mir.Statement, loc mir.Location) {
	v.state, v.point = state, v.points.PointFromLocation(loc)
	mir.WalkStatement(&v.stmtPlaces, stmt, loc)
}

// VisitAfterEarlyTerminatorEffect sees the state live after term.
func (v *killPointsVisitor) VisitAfterEarlyTerminatorEffect(state *DenseBitSet[mir.Local], term *mir.Terminator, loc mir.Location) {
	v.state, v.point = state, v.points.PointFromLocation(loc)
	mir.WalkTerminator(&v.termPlaces, term, loc)
}

// preciseLiveness is the forward allocation-liveness analysis: which
// allocations may be live on entry to each block. Unlike the matrix walk it
// does not separate early and late effects, but it keeps their order:
// moved operands die before destinations are allocated.
type preciseLiveness struct {
	AnalysisDefaults[*DenseBitSet[mir.Local]]
	kp      *killPoints
	points  *DenseLocationMap
	state   *DenseBitSet[mir.Local]
	dealloc VisitDeallocatedLocalsWith
	alloc   VisitAllocatedLocalsWith
}

func newPreciseLiveness(kp *killPoints, points *DenseLocationMap) *preciseLiveness {
	a := &preciseLiveness{kp: kp, points: points}
	a.dealloc.F = func(l mir.Local, _ mir.PlaceContext) { a.state.Kill(l) }
	a.alloc.F = func(l mir.Local, ctx mir.PlaceContext) {
		// The resume place of a Yield is evaluated only after the
		// coroutine resumes, unlike call destinations and asm outputs,
		// which stay allocated on both edges.
		if ctx != mir.CtxYield {
			a.state.Gen(l)
		}
	}
	return a
}

// BottomValue is the empty set.
func (*preciseLiveness) BottomValue(body *mir.Body) *DenseBitSet[mir.Local] {
	return NewDenseBitSet[mir.Local](len(body.LocalDecls))
}

// InitializeStartBlock makes the arguments live.
func (*preciseLiveness) InitializeStartBlock(body *mir.Body, state *DenseBitSet[mir.Local]) {
	for i := 1; i <= body.ArgCount; i++ {
		state.Gen(mir.Local(i))
	}
}

// applyBlockStartEffect kills the unborrowed locals dead at the start of
// block, notably dead results of a predecessor's terminator.
func (a *preciseLiveness) applyBlockStartEffect(state *DenseBitSet[mir.Local], block mir.BasicBlock) {
	state.Intersect(a.kp.liveOnEntry[block])
}

// ApplyPrimaryStatementEffect frees, allocates, then applies kill points.
func (a *preciseLiveness) ApplyPrimaryStatementEffect(state *DenseBitSet[mir.Local], stmt *mir.Statement, loc mir.Location) {
	if loc.StatementIndex == 0 {
		a.applyBlockStartEffect(state, loc.Block)
	}
	a.state = state
	mir.WalkStatement(&a.dealloc, stmt, loc)
	mir.WalkStatement(&a.alloc, stmt, loc)
	for _, kp := range a.kp.at(a.points.PointFromLocation(loc)) {
		state.Kill(kp.local)
	}
}

// ApplyPrimaryTerminatorEffect frees moved operands and allocates
// destinations.
func (a *preciseLiveness) ApplyPrimaryTerminatorEffect(state *DenseBitSet[mir.Local], term *mir.Terminator, loc mir.Location) {
	if loc.StatementIndex == 0 {
		a.applyBlockStartEffect(state, loc.Block)
	}
	a.state = state
	mir.WalkTerminator(&a.dealloc, term, loc)
	mir.WalkTerminator(&a.alloc, term, loc)
}

// ApplyCallReturnEffect allocates the resume place of a Yield.
func (*preciseLiveness) ApplyCallReturnEffect(state *DenseBitSet[mir.Local], _ mir.BasicBlock, places CallReturnPlaces) {
	if places.Kind == ReturnYield && !places.Place.IsIndirect() {
		state.Gen(places.Place.Local)
	}
}

// SplitPointEffect is the half of a statement or terminator an effect
// happens in: operands are read Early, destinations written Late.
type SplitPointEffect uint8

const (
	SplitEarly SplitPointEffect = 0
	SplitLate  SplitPointEffect = 1
)

// SplitPointIndex is a PointIndex with the low bit naming the early or late
// half (rustc SplitPointIndex). A source and a destination that may overlap
// are read Early and written Late.
type SplitPointIndex uint32

// NewSplitPointIndex returns the effect half of point.
func NewSplitPointIndex(point PointIndex, effect SplitPointEffect) SplitPointIndex {
	return SplitPointIndex(uint32(point)<<1 | uint32(effect))
}

// Point returns the point of i.
func (i SplitPointIndex) Point() PointIndex { return PointIndex(i >> 1) }

// Effect returns the half of i.
func (i SplitPointIndex) Effect() SplitPointEffect { return SplitPointEffect(i & 1) }

// noSplitPoint marks a dead local in matrixBuilder.rangeStart.
const noSplitPoint = ^SplitPointIndex(0)

// matrixBuilder builds the liveness matrix block by block.
type matrixBuilder struct {
	matrix     *SparseIntervalMatrix[mir.Local, SplitPointIndex]
	rangeStart []SplitPointIndex
	// maybeLive are the locals made live in the current block, so the end
	// of a block need not scan every local.
	maybeLive []mir.Local
}

func (b *matrixBuilder) gen(l mir.Local, point PointIndex, effect SplitPointEffect) {
	if b.rangeStart[l] == noSplitPoint {
		b.rangeStart[l] = NewSplitPointIndex(point, effect)
		b.maybeLive = append(b.maybeLive, l)
	}
}

func (b *matrixBuilder) kill(l mir.Local, point PointIndex, effect SplitPointEffect) {
	if start := b.rangeStart[l]; start != noSplitPoint {
		b.rangeStart[l] = noSplitPoint
		b.matrix.AppendRange(l, start, NewSplitPointIndex(point, effect))
	}
}

func (b *matrixBuilder) killAll(point PointIndex, effect SplitPointEffect) {
	for len(b.maybeLive) > 0 {
		l := b.maybeLive[len(b.maybeLive)-1]
		b.maybeLive = b.maybeLive[:len(b.maybeLive)-1]
		b.kill(l, point, effect)
	}
}

func (b *matrixBuilder) killAllExcept(except mir.Local, point PointIndex, effect SplitPointEffect) {
	for len(b.maybeLive) > 0 {
		l := b.maybeLive[len(b.maybeLive)-1]
		b.maybeLive = b.maybeLive[:len(b.maybeLive)-1]
		if l != except {
			b.kill(l, point, effect)
		}
	}
	b.maybeLive = append(b.maybeLive, except)
}

// LivenessMatrix returns, per local, the split points where it must have
// its own allocation (rustc liveness_matrix). Columns are SplitPointIndexes
// of points.
func LivenessMatrix(body *mir.Body, points *DenseLocationMap) *SparseIntervalMatrix[mir.Local, SplitPointIndex] {
	kp := computeKillPoints(body, points)
	results := IterateToFixpoint[*DenseBitSet[mir.Local]](newPreciseLiveness(kp, points), body)

	b := &matrixBuilder{
		matrix:     NewSparseIntervalMatrix[mir.Local, SplitPointIndex](points.NumPoints() * 2),
		rangeStart: make([]SplitPointIndex, len(body.LocalDecls)),
	}
	for i := range b.rangeStart {
		b.rangeStart[i] = noSplitPoint
	}
	var point PointIndex
	dealloc := &VisitDeallocatedLocalsWith{F: func(l mir.Local, _ mir.PlaceContext) { b.kill(l, point, SplitEarly) }}
	alloc := &VisitAllocatedLocalsWith{F: func(l mir.Local, _ mir.PlaceContext) { b.gen(l, point, SplitLate) }}

	for i, bd := range body.BasicBlocks.All() {
		block := mir.BasicBlock(i)
		// The entry state is not used after this, so mutate it in place.
		// Intersecting kills dead results of a predecessor's terminator.
		state := results.EntryStates[block]
		state.Intersect(kp.liveOnEntry[block])

		// A block holding only a return gens just the return place, so
		// StorageDeads of everything else go before the return.
		_, isReturn := bd.Term().Kind.(*mir.Return)
		entry := points.EntryPoint(block)
		if isReturn && len(bd.Statements) == 0 {
			if state.Contains(mir.ReturnPlace) {
				b.gen(mir.ReturnPlace, entry, SplitEarly)
			}
		} else {
			for l := range state.All() {
				b.gen(l, entry, SplitEarly)
			}
		}

		for si := range bd.Statements {
			stmt := &bd.Statements[si]
			loc := mir.Location{Block: block, StatementIndex: si}
			point = points.PointFromLocation(loc)
			// Moved locals die early, as do locals unused afterwards.
			mir.WalkStatement(dealloc, stmt, loc)
			for _, k := range kp.at(point) {
				b.kill(k.local, point, SplitEarly)
			}
			// Destinations are allocated late; dead ones live only in the
			// late half, which suffices to detect overlap.
			mir.WalkStatement(alloc, stmt, loc)
			for _, k := range kp.at(point) {
				b.kill(k.local, point, SplitLate)
			}
		}

		// End every range before a return terminator so StorageDeads go
		// before it (after inlining, callee locals then end at the call).
		if isReturn && len(bd.Statements) != 0 {
			last := points.PointFromLocation(mir.Location{Block: block, StatementIndex: len(bd.Statements) - 1})
			b.killAllExcept(mir.ReturnPlace, last, SplitLate)
		}

		loc := mir.Location{Block: block, StatementIndex: len(bd.Statements)}
		point = points.PointFromLocation(loc)
		term := bd.Term()
		mir.WalkTerminator(dealloc, term, loc)
		for _, k := range kp.at(point) {
			b.kill(k.local, point, SplitEarly)
		}
		mir.WalkTerminator(alloc, term, loc)

		// Move arguments of a Call are handed to the callee: they must not
		// alias each other or the destination, so they stay live through
		// the late half. This does not apply to TailCall.
		if call, ok := term.Kind.(*mir.Call); ok {
			for _, arg := range call.Args {
				if arg.Node.Kind == mir.OpMove && !arg.Node.Place.IsIndirect() {
					b.gen(arg.Node.Place.Local, point, SplitLate)
				}
			}
		}

		// Successors (not necessarily contiguous) restart their ranges
		// from their entry states.
		b.killAll(point, SplitLate)
	}
	return b.matrix
}
