package mirxform

// Port of rustc_mir_transform/src/ssa.rs: the analysis of the locals that
// are assigned once, by an assignment dominating all their uses (SsaLocals),
// their copy equivalence classes, and two helpers of the passes built on
// it (StorageLiveLocals, MaybeUninitializedLocals).

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// defLocationKind is the variant of a defLocation.
type defLocationKind uint8

const (
	defArgument defLocationKind = iota
	defAssignment
	defCallReturn
)

// defLocation is where a local is defined (rustc DefLocation): as an
// argument, by the assignment at loc, or on the edge from the call
// terminating block call to target (NoBlock if the call diverges).
type defLocation struct {
	kind   defLocationKind
	loc    mir.Location
	call   mir.BasicBlock
	target mir.BasicBlock
}

// dominates reports whether the definition dominates loc (rustc
// DefLocation::dominates).
func (d defLocation) dominates(loc mir.Location, doms *mir.Dominators) bool {
	switch d.kind {
	case defArgument:
		return true
	case defAssignment:
		return locationDominates(d.loc.Successor(), loc, doms)
	}
	if d.target == mir.NoBlock {
		return false
	}
	// The definition is on the call -> target edge, which is on all
	// paths to loc iff the call strictly dominates the target (a call has
	// one edge to its target) and the target dominates loc.
	return d.call != d.target && doms.Dominates(d.call, d.target) && doms.Dominates(d.target, loc.Block)
}

// locationDominates is rustc Location::dominates.
func locationDominates(a, b mir.Location, doms *mir.Dominators) bool {
	if a.Block == b.Block {
		return a.StatementIndex <= b.StatementIndex
	}
	return doms.Dominates(a.Block, b.Block)
}

// locationStrictlyDominates is rustc Location::strictly_dominates.
func locationStrictlyDominates(a, b mir.Location, doms *mir.Dominators) bool {
	return a.Block != b.Block && doms.StrictlyDominates(a.Block, b.Block)
}

// set1State is the state of a set1 (rustc Set1).
type set1State uint8

const (
	set1Empty set1State = iota
	set1One
	set1Many
)

// set1Def is rustc Set1<DefLocation>: no, one or several definitions.
type set1Def struct {
	state set1State
	def   defLocation
}

// insert adds d (rustc Set1::insert).
func (s *set1Def) insert(d defLocation) {
	switch {
	case s.state == set1Empty:
		*s = set1Def{state: set1One, def: d}
	case s.state == set1One && s.def == d:
	default:
		*s = set1Def{state: set1Many}
	}
}

// ssaLocals is rustc SsaLocals: which locals are SSA (assigned once, by an
// assignment or argument dominating all uses), with their copy classes.
// As indirect assignments are not tracked, a local whose address is taken
// is not SSA, except when only shared-borrowed and Freeze.
type ssaLocals struct {
	assignments []set1Def
	// assignmentOrder are the SSA locals in the order their assignment
	// was seen in reverse postorder.
	assignmentOrder []mir.Local
	// copyClasses maps each local to the head of its copy class (see
	// computeCopyClasses).
	copyClasses []mir.Local
	// directUses counts the uses of each local that are not derefs
	// (storage markers and debuginfo are not uses).
	directUses []uint32
	// borrowedLocals are the locals whose address may be observed.
	borrowedLocals *dataflow.DenseBitSet[mir.Local]
}

// newSsaLocals computes the SSA locals of body (rustc SsaLocals::new).
func newSsaLocals(tcx *middle.Ctxt, body *mir.Body, env ty.TypingEnv) *ssaLocals {
	n := len(body.LocalDecls)
	v := &ssaVisitor{
		body:            body,
		doms:            body.BasicBlocks.Dominators(),
		assignments:     make([]set1Def, n),
		assignmentOrder: make([]mir.Local, 0, n),
		directUses:      make([]uint32, n),
		borrowedLocals:  dataflow.NewDenseBitSet[mir.Local](n),
	}
	for i := 1; i <= body.ArgCount; i++ {
		v.assignments[i] = set1Def{state: set1One, def: defLocation{kind: defArgument}}
		v.assignmentOrder = append(v.assignmentOrder, mir.Local(i))
	}
	// In reverse postorder an SSA assignment is seen before its uses.
	// Unreachable blocks are not visited: dominance is undefined there.
	for _, bb := range body.BasicBlocks.ReversePostorder() {
		mir.WalkBasicBlock(v, body, bb)
	}
	for i := range body.VarDebugInfo {
		v.VisitVarDebugInfo(&body.VarDebugInfo[i])
	}
	// Immutability of shared borrows only holds for Freeze locals; raw
	// and mutable borrows already made their locals non-SSA.
	for l := range v.borrowedLocals.All() {
		if !tcx.IsFreeze(env, body.LocalDecls[l].Ty) {
			v.assignments[l] = set1Def{state: set1Many}
		}
	}
	order := v.assignmentOrder[:0]
	for _, l := range v.assignmentOrder {
		if v.assignments[l].state == set1One {
			order = append(order, l)
		}
	}
	s := &ssaLocals{
		assignments:     v.assignments,
		assignmentOrder: order,
		directUses:      v.directUses,
		borrowedLocals:  v.borrowedLocals,
	}
	s.computeCopyClasses(body)
	return s
}

func (s *ssaLocals) numLocals() int { return len(s.assignments) }

// isSsa reports whether l is SSA.
func (s *ssaLocals) isSsa(l mir.Local) bool { return s.assignments[l].state == set1One }

// numDirectUses returns the number of uses of l that are not derefs.
func (s *ssaLocals) numDirectUses(l mir.Local) uint32 { return s.directUses[l] }

// assignmentDominates reports whether l is SSA and its definition
// dominates loc.
func (s *ssaLocals) assignmentDominates(doms *mir.Dominators, l mir.Local, loc mir.Location) bool {
	a := s.assignments[l]
	return a.state == set1One && a.def.dominates(loc, doms)
}

// forEachAssignment calls f with every SSA local defined by an assignment
// statement, its rvalue and the location, in assignment order (rustc
// SsaLocals::assignments).
func (s *ssaLocals) forEachAssignment(body *mir.Body, f func(l mir.Local, rv mir.Rvalue, loc mir.Location)) {
	for _, l := range s.assignmentOrder {
		a := s.assignments[l]
		if a.state != set1One || a.def.kind != defAssignment {
			continue
		}
		stmt, _ := body.StmtAt(a.def.loc)
		if stmt == nil {
			continue
		}
		place, rv, ok := stmt.AsAssign()
		if !ok {
			base.Bugf("mirxform: SSA assignment of %v at %v is not an assignment", l, a.def.loc)
		}
		if pl, ok := place.AsLocal(); !ok || pl != l {
			base.Bugf("mirxform: SSA assignment at %v does not assign %v", a.def.loc, l)
		}
		f(l, rv, a.def.loc)
	}
}

// meetCopyEquivalence makes property uniform on copy classes by removing
// elements: a local keeps it iff all locals of its class have it.
func (s *ssaLocals) meetCopyEquivalence(property *dataflow.DenseBitSet[mir.Local]) {
	for l, head := range s.copyClasses {
		if !property.Contains(mir.Local(l)) {
			property.Remove(head)
		}
	}
	for l, head := range s.copyClasses {
		if !property.Contains(head) {
			property.Remove(mir.Local(l))
		}
	}
}

// computeCopyClasses computes the copy equivalence classes: each local is
// mapped to the local it (transitively) copies, e.g. for
//
//	_a = &mut _0; _b = move? _a; _c = move? _a; _d = move? _c
//
// _a, _b, _c and _d all map to _a. The return place cannot be renamed, so
// a class copied into _0 is renamed to _0 when its head is a temporary.
func (s *ssaLocals) computeCopyClasses(body *mir.Body) {
	directUses := s.directUses
	copies := make([]mir.Local, len(body.LocalDecls))
	for i := range copies {
		copies[i] = mir.Local(i)
	}
	s.forEachAssignment(body, func(l mir.Local, rv mir.Rvalue, _ mir.Location) {
		use, ok := rv.(*mir.Use)
		if !ok || !use.Operand.IsPlace() {
			return
		}
		rhs, ok := use.Operand.Place.AsLocal()
		if !ok {
			return
		}
		if body.LocalDecls[l].Ty != body.LocalDecls[rhs].Ty || !s.isSsa(rhs) {
			return
		}
		// rhs was assigned before l in assignment order, so its class
		// is final.
		head := copies[rhs]
		// At most one of the unified locals may be borrowed, and head's
		// definition must dominate all uses of l, including indirect
		// ones when l is borrowed.
		if s.borrowedLocals.Contains(l) {
			return
		}
		if l == mir.ReturnPlace {
			if body.LocalKind(head) != mir.LocalTemp {
				return
			}
			for i, h := range copies {
				if h == head {
					copies[i] = mir.ReturnPlace
				}
			}
		} else {
			copies[l] = head
		}
		directUses[rhs]--
	})
	s.copyClasses = copies
}

// ssaVisitor collects the assignments and direct uses of locals (rustc
// SsaVisitor).
type ssaVisitor struct {
	mir.VisitorBase
	body            *mir.Body
	doms            *mir.Dominators
	assignments     []set1Def
	assignmentOrder []mir.Local
	directUses      []uint32
	borrowedLocals  *dataflow.DenseBitSet[mir.Local]
}

// checkDominates makes l non-SSA if its assignment does not dominate the
// use at loc (a cycle or a read of an uninitialized local).
func (v *ssaVisitor) checkDominates(l mir.Local, loc mir.Location) {
	a := &v.assignments[l]
	if a.state != set1One || !a.def.dominates(loc, v.doms) {
		*a = set1Def{state: set1Many}
	}
}

func (v *ssaVisitor) VisitLocal(l mir.Local, ctx mir.PlaceContext, loc mir.Location) {
	if ctx.MayObserveAddress() {
		v.borrowedLocals.Insert(l)
	}
	switch {
	case ctx == mir.CtxProjection || ctx == mir.CtxMutProjection:
		base.Bugf("mirxform: SSA analysis visited %v in a projection context", l)
	case ctx == mir.CtxRawBorrow || ctx.IsMutatingUse():
		// Anything can happen through raw pointers and mutations.
		v.assignments[l] = set1Def{state: set1Many}
	case ctx.IsNonMutatingUse():
		v.checkDominates(l, loc)
		v.directUses[l]++
	}
}

func (v *ssaVisitor) VisitPlace(place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	var def defLocation
	isDef := false
	switch ctx {
	case mir.CtxStore:
		def, isDef = defLocation{kind: defAssignment, loc: loc}, true
	case mir.CtxCall:
		call, ok := v.body.Block(loc.Block).Term().Kind.(*mir.Call)
		if !ok {
			base.Bugf("mirxform: call context outside a call terminator at %v", loc)
		}
		def, isDef = defLocation{kind: defCallReturn, call: loc.Block, target: call.Target}, true
	}
	if l, ok := place.AsLocal(); isDef && ok {
		v.assignments[l].insert(def)
		if v.assignments[l].state == set1One {
			v.assignmentOrder = append(v.assignmentOrder, l)
		}
		return
	}
	if place.IsIndirectFirstProjection() {
		// A deref is a copy of the pointer; debuginfo is not a use.
		if ctx.IsUse() {
			visitPlaceProjection(v, place, mir.CtxCopy, loc)
			v.checkDominates(place.Local, loc)
		}
		return
	}
	visitPlaceProjection(v, place, ctx, loc)
	v.VisitLocal(place.Local, ctx, loc)
}

// visitPlaceProjection visits the projections of place from the
// outermost in (rustc Visitor::visit_projection).
func visitPlaceProjection(v mir.Visitor, place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	elems := place.Projection.Slice()
	for i := len(elems) - 1; i >= 0; i-- {
		v.VisitProjectionElem(mir.PlaceRef{Local: place.Local, Projection: elems[:i]}, elems[i], ctx, loc)
	}
}

// storageLiveLocals records the StorageLive statements of each local
// (rustc StorageLiveLocals); always-live locals count as having one.
type storageLiveLocals struct {
	storageLive []set1Def
}

func newStorageLiveLocals(body *mir.Body, alwaysLive *dataflow.DenseBitSet[mir.Local]) *storageLiveLocals {
	s := &storageLiveLocals{storageLive: make([]set1Def, len(body.LocalDecls))}
	for l := range alwaysLive.All() {
		s.storageLive[l] = set1Def{state: set1One, def: defLocation{kind: defArgument}}
	}
	for bb, d := range body.BasicBlocks.All() {
		for i := range d.Statements {
			if st := &d.Statements[i]; st.Kind == mir.StmtStorageLive {
				s.storageLive[st.Local].insert(defLocation{kind: defAssignment, loc: mir.Location{Block: mir.BasicBlock(bb), StatementIndex: i}})
			}
		}
	}
	return s
}

// hasSingleStorage reports whether l has exactly one StorageLive.
func (s *storageLiveLocals) hasSingleStorage(l mir.Local) bool {
	return s.storageLive[l].state == set1One
}

// maybeUninitializedLocals is the forward analysis of the locals that may
// be uninitialized (rustc MaybeUninitializedLocals): field-insensitive,
// assignments of whole locals initialize, storage markers uninitialize.
type maybeUninitializedLocals struct {
	dataflow.AnalysisDefaults[*dataflow.DenseBitSet[mir.Local]]
}

// BottomValue is the empty set (all initialized).
func (*maybeUninitializedLocals) BottomValue(body *mir.Body) *dataflow.DenseBitSet[mir.Local] {
	return dataflow.NewDenseBitSet[mir.Local](len(body.LocalDecls))
}

// InitializeStartBlock makes every local but the arguments uninitialized.
func (*maybeUninitializedLocals) InitializeStartBlock(body *mir.Body, state *dataflow.DenseBitSet[mir.Local]) {
	state.InsertAll()
	for i := 1; i <= body.ArgCount; i++ {
		state.Remove(mir.Local(i))
	}
}

func (*maybeUninitializedLocals) ApplyPrimaryStatementEffect(state *dataflow.DenseBitSet[mir.Local], stmt *mir.Statement, _ mir.Location) {
	switch stmt.Kind {
	case mir.StmtAssign:
		if l, ok := stmt.Place.AsLocal(); ok {
			state.Remove(l)
		}
	case mir.StmtStorageLive, mir.StmtStorageDead:
		state.Insert(stmt.Local)
	}
}

func (*maybeUninitializedLocals) ApplyCallReturnEffect(state *dataflow.DenseBitSet[mir.Local], _ mir.BasicBlock, places dataflow.CallReturnPlaces) {
	places.ForEach(func(p mir.Place) {
		if l, ok := p.AsLocal(); ok {
			state.Remove(l)
		}
	})
}

// maybeUninitCursor runs maybeUninitializedLocals on body.
func maybeUninitCursor(body *mir.Body) *dataflow.ResultsCursor[*dataflow.DenseBitSet[mir.Local]] {
	return dataflow.IterateToFixpoint[*dataflow.DenseBitSet[mir.Local]](&maybeUninitializedLocals{}, body).Cursor(body)
}
