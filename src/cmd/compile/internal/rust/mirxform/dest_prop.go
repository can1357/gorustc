package mirxform

// Port of rustc_mir_transform/src/dest_prop.rs.
//
// Destination propagation removes `dest = {copy|move} src` assignments by
// merging the storage of the two locals: every mention of one is replaced
// by the other and the assignment becomes a self-assignment, then a nop.
// Merging is sound when both are whole locals (no projections) of the same
// type, neither has its address taken, and their live ranges are disjoint:
// whenever one is written the other's value is not needed. Live ranges have
// half-statement granularity so that every write is live for at least half
// a statement. Storage markers of merged locals are removed. rustc
// recommends SimplifyCfg and SimplifyLocals afterwards, which clean up the
// nops and unused locals left behind.
//
// rustc's DestinationPropagation-dataflow dump (per-location live sets
// under -Zdump-mir) is not ported: gorustc's dumper has no per-location
// extra data.

import (
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passDestinationPropagation merges locals connected by copies; it runs
// at mir-opt-level 2 unless -Zmir-move-elimination selects MoveElimination.
var passDestinationPropagation = &pass{name: "DestinationPropagation", run: destinationPropagation, policy: func(c *passCtx) bool {
	return c.mirOptLevel >= 2 && !c.opts.MirMoveElimination
}}

func destinationPropagation(_ *middle.Ctxt, body *mir.Body) {
	borrowed := dataflow.BorrowedLocals(body)
	candidates := findDestPropCandidates(body, borrowed)
	if len(candidates) == 0 {
		return
	}

	live := (&dataflow.MaybeLiveLocals{}).IterateToFixpoint(body)
	points := dataflow.NewDenseLocationMap(body)
	relevant := computeRelevantLocals(candidates, len(body.LocalDecls))
	matrix := saveAsIntervals(points, body, relevant, live.EntryStates)

	merged := dataflow.NewDenseBitSet[mir.Local](len(body.LocalDecls))
	for _, c := range candidates {
		src, ok := relevant.find(c.src)
		if !ok {
			continue
		}
		dst, ok := relevant.find(c.dst)
		if !ok || src == dst {
			continue
		}
		srcRanges, dstRanges := matrix.Row(src), matrix.Row(dst)
		if srcRanges == nil || dstRanges == nil || !srcRanges.Disjoint(dstRanges) {
			continue
		}
		// Replace src by dst. The return place and the arguments cannot
		// be renamed; this is checked here rather than when collecting
		// candidates, since one renamable local may be merged with several
		// required ones.
		origSrc, origDst := relevant.original[src], relevant.original[dst]
		switch srcReq, dstReq := isLocalRequired(origSrc, body), isLocalRequired(origDst, body); {
		case !srcReq:
		case !dstReq:
			src, dst = dst, src
			origSrc, origDst = origDst, origSrc
		default:
			continue
		}
		merged.Insert(origSrc)
		merged.Insert(origDst)

		head := relevant.union(src, dst)
		matrix.UnionRows(src, head)
		matrix.UnionRows(dst, head)
	}
	if merged.IsEmpty() {
		return
	}
	mir.WalkBodyMutPreservesCfg(&destPropMerger{relevant: relevant, merged: merged}, body)
}

// destPropMerger renames merged locals to their class's kept local,
// removes the storage markers of merged locals and the self-assignments
// the renaming creates (including the assignments that motivated the
// merges).
type destPropMerger struct {
	mir.MutVisitorBase
	relevant *relevantLocals
	merged   *dataflow.DenseBitSet[mir.Local]
}

func (m *destPropMerger) VisitLocal(l *mir.Local, _ mir.PlaceContext, _ mir.Location) {
	if r, ok := m.relevant.find(*l); ok {
		*l = m.relevant.original[r]
	}
}

func (m *destPropMerger) VisitStatement(s *mir.Statement, loc mir.Location) {
	if (s.Kind == mir.StmtStorageDead || s.Kind == mir.StmtStorageLive) && m.merged.Contains(s.Local) {
		s.MakeNop()
	}
	mir.SuperStatementMut(m, s, loc)
	if s.Kind == mir.StmtAssign {
		if u, ok := s.Rvalue.(*mir.Use); ok && u.Operand.IsPlace() && u.Operand.Place == s.Place {
			s.MakeNop()
		}
	}
}

// relevantLocal indexes the locals that appear in candidates, which keeps
// the conflict matrix small.
type relevantLocal uint32

const noRelevantLocal = ^relevantLocal(0)

// relevantLocals maps locals to relevant locals and tracks merges.
type relevantLocals struct {
	// original is, per relevant local that heads a merged class, the local
	// kept for the class.
	original []mir.Local
	// shrink is, per local, its relevant local or noRelevantLocal.
	shrink  []relevantLocal
	renames unionFind
}

func computeRelevantLocals(candidates []destPropCandidate, numLocals int) *relevantLocals {
	r := &relevantLocals{original: make([]mir.Local, 0, len(candidates)), shrink: make([]relevantLocal, numLocals)}
	for i := range r.shrink {
		r.shrink[i] = noRelevantLocal
	}
	declare := func(l mir.Local) {
		if r.shrink[l] == noRelevantLocal {
			r.shrink[l] = relevantLocal(len(r.original))
			r.original = append(r.original, l)
		}
	}
	for _, c := range candidates {
		declare(c.src)
		declare(c.dst)
	}
	r.renames = newUnionFind(len(r.original))
	return r
}

// find returns the head of l's merged class, if l is relevant.
func (r *relevantLocals) find(l mir.Local) (relevantLocal, bool) {
	s := r.shrink[l]
	if s == noRelevantLocal {
		return 0, false
	}
	return r.renames.find(s), true
}

// union merges the classes of lhs and rhs, keeping rhs's local (which may
// be required), and returns the new head.
func (r *relevantLocals) union(lhs, rhs relevantLocal) relevantLocal {
	head := r.renames.unify(lhs, rhs)
	r.original[head] = r.original[rhs]
	return head
}

// unionFind is a union-find over relevant locals with union by rank and
// path halving (rustc_data_structures UnionFind; the head chosen by unify
// follows rustc's so merges keep rustc's names).
type unionFind []struct {
	parent relevantLocal
	rank   uint32
}

func newUnionFind(n int) unionFind {
	u := make(unionFind, n)
	for i := range u {
		u[i].parent = relevantLocal(i)
	}
	return u
}

func (u unionFind) find(key relevantLocal) relevantLocal {
	curr := key
	for {
		parent := u[curr].parent
		if parent == curr {
			return curr
		}
		u[curr].parent = u[parent].parent
		curr = parent
	}
}

func (u unionFind) unify(a, b relevantLocal) relevantLocal {
	a, b = u.find(a), u.find(b)
	if a == b {
		return a
	}
	switch {
	case u[a].rank < u[b].rank:
		a, b = b, a
	case u[a].rank == u[b].rank:
		u[a].rank++
	}
	u[b].parent = a
	return a
}

// destPropCandidate is a pair of locals to merge, from an assignment
// `src = {copy|move} dst` (rustc's naming: which one is renamed is decided
// later).
type destPropCandidate struct{ src, dst mir.Local }

// findDestPropCandidates collects the whole-local copies between unborrowed
// locals of the same type, possibly with duplicates.
func findDestPropCandidates(body *mir.Body, borrowed *dataflow.DenseBitSet[mir.Local]) []destPropCandidate {
	var out []destPropCandidate
	for _, bd := range body.BasicBlocks.All() {
		for i := range bd.Statements {
			s := &bd.Statements[i]
			if s.Kind != mir.StmtAssign {
				continue
			}
			u, ok := s.Rvalue.(*mir.Use)
			if !ok || !u.Operand.IsPlace() {
				continue
			}
			src, ok := s.Place.AsLocal()
			if !ok {
				continue
			}
			dst, ok := u.Operand.Place.AsLocal()
			if !ok {
				continue
			}
			// Locals with their address taken are never touched, nor are
			// locals of different types.
			if borrowed.Contains(src) || borrowed.Contains(dst) {
				continue
			}
			if body.LocalDecls[src].Ty != body.LocalDecls[dst].Ty {
				continue
			}
			out = append(out, destPropCandidate{src, dst})
		}
	}
	return out
}

// isLocalRequired reports whether l is part of the function's interface
// (return place or argument) and cannot be removed; it can still absorb a
// non-required local.
func isLocalRequired(l mir.Local, body *mir.Body) bool {
	return body.LocalKind(l) != mir.LocalTemp
}

// twoStepIndex is a reversed PointIndex whose low bit names the half of the
// statement (rustc TwoStepIndex). Reversal lets the backward walk of
// saveAsIntervals append to interval sets in increasing order; the Before
// half of a point is odd, the After half even.
type twoStepIndex uint32

func newTwoStepIndex(points *dataflow.DenseLocationMap, loc mir.Location, after bool) twoStepIndex {
	maxIndex := 2*uint32(points.NumPoints()) - 1
	index := 2 * uint32(points.PointFromLocation(loc))
	if after {
		index++
	}
	return twoStepIndex(maxIndex - index)
}

const noTwoStepIndex = ^twoStepIndex(0)

// liveIntervals accumulates the live ranges of relevant locals while
// walking a block backward; it is the GenKill state of the liveness
// transfer function.
type liveIntervals struct {
	values   *dataflow.SparseIntervalMatrix[relevantLocal, twoStepIndex]
	relevant *relevantLocals
	// pending is, per relevant local, the start of its open live range,
	// or noTwoStepIndex if it is dead.
	pending []twoStepIndex
	current twoStepIndex
}

// Gen makes l live from the current position, if it was not already.
func (s *liveIntervals) Gen(l mir.Local) {
	r := s.relevant.shrink[l]
	if r != noRelevantLocal && s.pending[r] == noTwoStepIndex {
		s.pending[r] = s.current
	}
}

// Kill ends l's open live range just before the current position (kills
// only happen at Before halves).
func (s *liveIntervals) Kill(l mir.Local) {
	r := s.relevant.shrink[l]
	if r == noRelevantLocal {
		return
	}
	if start := s.pending[r]; start != noTwoStepIndex {
		s.pending[r] = noTwoStepIndex
		if start < s.current {
			s.values.AppendRange(r, start, s.current-1)
		}
	}
}

// insertSingle marks a dead relevant local live at the current position,
// so dead writes and partial writes still conflict.
func (s *liveIntervals) insertSingle(r relevantLocal) {
	if s.pending[r] == noTwoStepIndex {
		s.values.Append(r, s.current)
	}
}

func (s *liveIntervals) startBlock(entry *dataflow.DenseBitSet[mir.Local]) {
	for l := range entry.All() {
		if r := s.relevant.shrink[l]; r != noRelevantLocal {
			s.pending[r] = s.current
		}
	}
}

// endBlock closes every open range at the current position, which is
// still inside the block.
func (s *liveIntervals) endBlock() {
	for r, start := range s.pending {
		if start != noTwoStepIndex {
			s.pending[r] = noTwoStepIndex
			s.values.AppendRange(relevantLocal(r), start, s.current)
		}
	}
}

// saveAsIntervals turns the MaybeLiveLocals results (states at block ends)
// into live intervals of the relevant locals over two-step indices.
func saveAsIntervals(points *dataflow.DenseLocationMap, body *mir.Body, relevant *relevantLocals, exitStates []*dataflow.DenseBitSet[mir.Local]) *dataflow.SparseIntervalMatrix[relevantLocal, twoStepIndex] {
	state := &liveIntervals{
		values:   dataflow.NewSparseIntervalMatrix[relevantLocal, twoStepIndex](2 * points.NumPoints()),
		relevant: relevant,
		pending:  make([]twoStepIndex, len(relevant.original)),
	}
	for i := range state.pending {
		state.pending[i] = noTwoStepIndex
	}
	tf := &dataflow.LivenessTransferFunction{State: state}

	// Writes, and reads of terminators (a call may read its arguments
	// after writing its destination), are live in the After half.
	termPlaces := &dataflow.VisitPlacesWith{F: func(place mir.Place, ctx mir.PlaceContext) {
		if r := relevant.shrink[place.Local]; r != noRelevantLocal && dataflow.DefUseForPlace(place, ctx) != dataflow.DefUseNonUse {
			state.insertSingle(r)
		}
	}}
	// Statements are treated like terminators, since some rvalues (e.g.
	// Aggregate) interleave reads and writes, except that the source of a
	// simple `_a.p = {copy|move} _b.p` is not, so the two can be unified.
	simpleAssignment := false
	stmtPlaces := &dataflow.VisitPlacesWith{F: func(place mir.Place, ctx mir.PlaceContext) {
		r := relevant.shrink[place.Local]
		if r == noRelevantLocal {
			return
		}
		switch dataflow.DefUseForPlace(place, ctx) {
		case dataflow.DefUseDef, dataflow.DefUsePartialWrite:
			state.insertSingle(r)
		case dataflow.DefUseUse:
			if !simpleAssignment {
				state.insertSingle(r)
			}
		}
	}}

	reachable := mir.ReachableBlocks(&body.BasicBlocks)
	blocks := body.BasicBlocks.All()
	// Blocks in decreasing order visit locations in decreasing order, so
	// intervals are only ever appended.
	for i := len(blocks) - 1; i >= 0; i-- {
		block := mir.BasicBlock(i)
		if !reachable[block] {
			continue
		}
		bd := &blocks[i]
		loc := mir.Location{Block: block, StatementIndex: len(bd.Statements)}
		state.current = newTwoStepIndex(points, loc, true)
		state.startBlock(exitStates[block])

		term := bd.Term()
		mir.WalkTerminator(termPlaces, term, loc)
		state.current++
		mir.WalkTerminator(tf, term, loc)

		for si := len(bd.Statements) - 1; si >= 0; si-- {
			stmt := &bd.Statements[si]
			loc := mir.Location{Block: block, StatementIndex: si}
			state.current++
			simpleAssignment = isSimpleAssignment(stmt)
			mir.WalkStatement(stmtPlaces, stmt, loc)
			// Reads are live in the Before half, so they do not conflict
			// with the writes marked in the After half.
			state.current++
			mir.WalkStatement(tf, stmt, loc)
		}
		state.endBlock()
	}
	return state.values
}

// isSimpleAssignment reports whether stmt is `_a.p = {copy|move} _b.p` or
// `_a.p = CopyForDeref(_b.p)` with the same projections p.
func isSimpleAssignment(stmt *mir.Statement) bool {
	if stmt.Kind != mir.StmtAssign {
		return false
	}
	switch rv := stmt.Rvalue.(type) {
	case *mir.CopyForDeref:
		return stmt.Place.Projection == rv.Place.Projection
	case *mir.Use:
		return rv.Operand.IsPlace() && stmt.Place.Projection == rv.Operand.Place.Projection
	}
	return false
}
