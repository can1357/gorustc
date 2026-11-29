package mirxform

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/consteval"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passJumpThreading replaces join-then-switch control flow by direct
// jumps (rustc JumpThreading, inspired by libfirm's jump threading).
//
// Phase 1 walks the CFG backwards building, per block, a set of
// conditions `place ?= value` whose fulfilment at the block entry has a
// known effect: Goto(target) turns the switch terminating the block into
// a goto, Chain(succ, c) fulfils condition c in successor succ. Phase 2
// propagates fulfilled conditions forward, duplicating blocks so that
// each copy can jump straight to its target. Loop headers are never
// threaded through, and the duplicated code is bounded by maxJumpThreadCost.
var passJumpThreading = &pass{
	name: "JumpThreading",
	run:  runJumpThreading,
	// rustc also excludes GPU targets (convergent operations must not be
	// duplicated); x86_64 is not one.
	policy: mirOptLevelAtLeast(2),
}

// maxJumpThreadCost bounds the cost of the blocks duplicated for one
// condition (rustc MAX_COST).
const maxJumpThreadCost uint8 = 100

func runJumpThreading(tcx *middle.Ctxt, body *mir.Body) {
	def := body.Source.DefId()
	// Optimizing coroutines creates query cycles.
	if tcx.IsCoroutine(def) {
		return
	}
	env := bodyTypingEnv(tcx, body)
	n := body.BasicBlocks.Len()
	f := &toFinder{
		tcx:              tcx,
		env:              env,
		ecx:              consteval.NewEcx(tcx, env),
		body:             body,
		m:                dataflow.NewMap(tcx, env, body, dataflow.PlaceCollectionMode{OnDemand: true}),
		maybeLoopHeaders: maybeLoopHeaders(body),
		entryStates:      make([]conditionSet, n),
	}

	rpo := body.BasicBlocks.ReversePostorder()
	for i := len(rpo) - 1; i >= 0; i-- {
		bb := rpo[i]
		bd := body.Block(bb)
		if bd.IsCleanup {
			continue
		}
		state := f.populateFromOutgoingEdges(bb)
		f.processTerminator(bb, &state)
		for si := len(bd.Statements) - 1; si >= 0; si-- {
			if state.isEmpty() {
				break
			}
			stmt := &bd.Statements[si]
			f.processStatement(stmt, &state)
			// When a statement mutates a place, assignments to that
			// place above the mutation cannot fulfil a condition.
			if lhs, tail, ok := mutatedStatement(stmt); ok {
				f.floodState(lhs, tail, &state)
			}
		}
		f.entryStates[bb] = state
	}

	entryStates := f.entryStates
	simplifyConditions(body, entryStates)
	removeCostlyConditions(tcx, env, body, entryStates)
	if o := newOpportunitySet(body, entryStates); o != nil {
		o.apply()
	}
}

// toFinder finds threading opportunities (rustc TOFinder).
type toFinder struct {
	tcx              *middle.Ctxt
	env              ty.TypingEnv
	ecx              *consteval.Ecx
	body             *mir.Body
	m                *dataflow.Map
	maybeLoopHeaders []bool
	// entryStates is the condition set of each visited block on entry.
	// Every condition in entryStates[bb] has a chain starting at bb.
	entryStates []conditionSet
	// exclude and renames are scratch space of floodState and
	// processCopy.
	exclude []dataflow.ValueIndex
	renames map[dataflow.ValueIndex]dataflow.ValueIndex
}

// conditionIndex names a condition (and its targets) of one block's
// conditionSet.
type conditionIndex uint32

// polarity says whether a condition requires equality or inequality.
type polarity uint8

const (
	polarityNe polarity = iota
	polarityEq
)

// condition is `place == value` (polarityEq) or `place != value`.
type condition struct {
	place    dataflow.ValueIndex
	value    ty.ScalarInt
	polarity polarity
}

// matches reports whether knowing place == value fulfils c.
func (c condition) matches(place dataflow.ValueIndex, value ty.ScalarInt) bool {
	return c.place == place && (c.value == value) == (c.polarity == polarityEq)
}

// edgeEffectKind orders Goto before Chain, as rustc's derived Ord does.
type edgeEffectKind uint8

const (
	// edgeGoto: replace the block's terminator by `goto block`.
	edgeGoto edgeEffectKind = iota
	// edgeChain: fulfil condition succCondition in successor block.
	edgeChain
)

// edgeEffect is the effect of fulfilling a condition (rustc EdgeEffect).
type edgeEffect struct {
	kind          edgeEffectKind
	block         mir.BasicBlock
	succCondition conditionIndex
}

func compareEdgeEffect(a, b edgeEffect) int {
	switch {
	case a.kind != b.kind:
		return int(a.kind) - int(b.kind)
	case a.block != b.block:
		if a.block < b.block {
			return -1
		}
		return 1
	case a.succCondition != b.succCondition:
		if a.succCondition < b.succCondition {
			return -1
		}
		return 1
	}
	return 0
}

func (e *edgeEffect) replaceBlock(target, newTarget mir.BasicBlock) {
	if e.block == target {
		e.block = newTarget
	}
}

type activeCondition struct {
	index conditionIndex
	c     condition
}

// conditionSet is the set of conditions of a block (rustc ConditionSet):
// the active ones still being tracked backwards, the fulfilled ones, and
// the targets of every condition index.
type conditionSet struct {
	active    []activeCondition
	fulfilled []conditionIndex
	targets   [][]edgeEffect
}

func (s *conditionSet) isEmpty() bool { return len(s.active) == 0 }

func (s *conditionSet) pushTargets(t []edgeEffect) conditionIndex {
	s.targets = append(s.targets, t)
	return conditionIndex(len(s.targets) - 1)
}

func (s *conditionSet) pushCondition(c condition, target mir.BasicBlock) {
	idx := s.pushTargets([]edgeEffect{{kind: edgeGoto, block: target}})
	s.active = append(s.active, activeCondition{idx, c})
}

// fulfillMatches records the conditions fulfilled by place == value and
// removes them from the active set.
func (s *conditionSet) fulfillMatches(place dataflow.ValueIndex, value ty.ScalarInt) {
	s.active = slices.DeleteFunc(s.active, func(a activeCondition) bool {
		if a.c.matches(place, value) {
			s.fulfilled = append(s.fulfilled, a.index)
			return true
		}
		return false
	})
}

func (f *toFinder) place(place mir.Place, tail dataflow.TrackElem) dataflow.PlaceIndex {
	return f.m.RegisterPlace(f.tcx, f.body, place, tail)
}

func (f *toFinder) value(place dataflow.PlaceIndex) dataflow.ValueIndex {
	return f.m.RegisterValue(f.tcx, f.env, place)
}

func (f *toFinder) placeValue(place mir.Place, tail dataflow.TrackElem) dataflow.ValueIndex {
	p := f.place(place, tail)
	if p == dataflow.NoPlaceIndex {
		return dataflow.NoValueIndex
	}
	return f.value(p)
}

// populateFromOutgoingEdges builds the condition set at the exit of bb
// from the entry sets of its successors, without the terminator's effect.
func (f *toFinder) populateFromOutgoingEdges(bb mir.BasicBlock) conditionSet {
	succs := mir.Successors(f.body.Block(bb).Term())
	stateLen := 0
	for _, s := range succs {
		stateLen += len(f.entryStates[s].active)
	}
	state := conditionSet{
		active:  make([]activeCondition, 0, stateLen),
		targets: make([][]edgeEffect, 0, stateLen),
	}
	// Deduplicate the conditions coming from different successors.
	known := make(map[condition]conditionIndex, stateLen)
	insert := func(c condition, succ mir.BasicBlock, succIndex conditionIndex) {
		idx, ok := known[c]
		if !ok {
			idx = conditionIndex(len(known))
			known[c] = idx
			state.active = append(state.active, activeCondition{idx, c})
			state.targets = append(state.targets, nil)
		}
		target := edgeEffect{kind: edgeChain, block: succ, succCondition: succIndex}
		if slices.Contains(state.targets[idx], target) {
			base.Bugf("mirxform: JumpThreading: duplicate target %v for condition %d", target, idx)
		}
		state.targets[idx] = append(state.targets[idx], target)
	}
	for i, succ := range succs {
		// A block may have the same successor several times.
		if slices.Contains(succs[:i], succ) {
			continue
		}
		// Do not thread through loop headers.
		if f.maybeLoopHeaders[succ] {
			continue
		}
		for _, a := range f.entryStates[succ].active {
			insert(a.c, succ, a.index)
		}
	}
	state.fulfilled = make([]conditionIndex, 0, len(known))
	return state
}

// floodState removes the conditions on places that may alias place
// (extended by extra).
func (f *toFinder) floodState(place mir.Place, extra dataflow.TrackElem, state *conditionSet) {
	if state.isEmpty() {
		return
	}
	exclude := f.exclude[:0]
	f.m.ForEachAliasingPlace(place, extra, func(vi dataflow.ValueIndex) { exclude = append(exclude, vi) })
	f.exclude = exclude
	if len(exclude) == 0 {
		return
	}
	slices.Sort(exclude)
	state.active = slices.DeleteFunc(state.active, func(a activeCondition) bool {
		_, found := slices.BinarySearch(exclude, a.c.place)
		return found
	})
}

// mutatedStatement returns the place stmt writes, with Discriminant as
// tail for SetDiscriminant so the variant fields are preserved.
func mutatedStatement(stmt *mir.Statement) (mir.Place, dataflow.TrackElem, bool) {
	switch stmt.Kind {
	case mir.StmtAssign:
		return stmt.Place, dataflow.TrackElem{}, true
	case mir.StmtSetDiscriminant:
		return stmt.Place, dataflow.TrackDiscriminantElem, true
	case mir.StmtStorageLive, mir.StmtStorageDead:
		return mir.PlaceFromLocal(stmt.Local), dataflow.TrackElem{}, true
	}
	// Assume, copy_nonoverlapping (which writes through a pointer),
	// counters and nops mutate no tracked place.
	return mir.Place{}, dataflow.TrackElem{}, false
}

// processImmediate fulfils the conditions on lhs matched by the integer
// rhs.
func (f *toFinder) processImmediate(lhs dataflow.PlaceIndex, rhs consteval.OpTy, state *conditionSet) {
	v := f.value(lhs)
	if v == dataflow.NoValueIndex {
		return
	}
	if imm, ok := rhs.AsImmediate(); ok && imm.Kind == consteval.ImmScalar && !imm.A.IsPtr {
		state.fulfillMatches(v, imm.A.Int)
	}
}

// projectConstant is the projection of a constant operand along a
// tracked place (the `project` closure of rustc's
// process_constant/assign_constant).
func projectConstant(tcx *middle.Ctxt, ecx *consteval.Ecx, elem dataflow.TrackElem, op consteval.OpTy) (consteval.OpTy, bool) {
	switch elem.Kind {
	case dataflow.TrackField:
		return ecx.ProjectField(op, mir.FieldIdx(elem.Index))
	case dataflow.TrackVariant:
		return ecx.ProjectDowncast(op, mir.VariantIdx(elem.Index))
	case dataflow.TrackDiscriminant:
		v, ok := ecx.ReadDiscriminant(op)
		if !ok {
			return consteval.OpTy{}, false
		}
		return ecx.DiscriminantForVariant(op.Layout().Ty, v)
	case dataflow.TrackDerefLen:
		mp, ok := ecx.DerefPointer(op)
		if !ok {
			return consteval.OpTy{}, false
		}
		n, ok := ecx.Len(mp.ToOp())
		if !ok {
			return consteval.OpTy{}, false
		}
		l, ok := ecx.LayoutOf(ty.Types.Usize)
		if !ok {
			base.Bugf("mirxform: no layout for usize")
		}
		return consteval.ImmTyFromUint(base.U128From64(n), l), true
	}
	base.Bugf("mirxform: projecting a constant along %v", elem)
	return consteval.OpTy{}, false
}

// processConstant fulfils the conditions on the tracked places inside
// lhs matched by the corresponding parts of constant.
func (f *toFinder) processConstant(lhs dataflow.PlaceIndex, constant consteval.OpTy, state *conditionSet) {
	dataflow.ForEachProjectionValue(f.m, lhs, constant,
		func(elem dataflow.TrackElem, op consteval.OpTy) (consteval.OpTy, bool) {
			return projectConstant(f.tcx, f.ecx, elem, op)
		},
		func(place dataflow.PlaceIndex, op consteval.OpTy) {
			v := f.m.Value(place)
			if v == dataflow.NoValueIndex {
				return
			}
			if imm, ok := f.ecx.ReadImmediateRaw(op); ok && imm.Kind == consteval.ImmScalar && !imm.A.IsPtr {
				state.fulfillMatches(v, imm.A.Int)
			}
		})
}

// processCopy renames the conditions on lhs to the matching places of
// rhs.
func (f *toFinder) processCopy(lhs, rhs dataflow.PlaceIndex, state *conditionSet) {
	if f.renames == nil {
		f.renames = map[dataflow.ValueIndex]dataflow.ValueIndex{}
	}
	renames := f.renames
	clear(renames)
	f.m.RegisterCopyTree(lhs, rhs, func(l, r dataflow.ValueIndex) { renames[l] = r })
	for i := range state.active {
		if r, ok := renames[state.active[i].c.place]; ok {
			state.active[i].c.place = r
		}
	}
}

func (f *toFinder) processOperand(lhs dataflow.PlaceIndex, rhs *mir.Operand, state *conditionSet) {
	switch rhs.Kind {
	case mir.OpConstant:
		c, ok := f.ecx.EvalMirConstant(rhs.Const.Const)
		if !ok {
			return
		}
		f.processConstant(lhs, c, state)
	case mir.OpCopy, mir.OpMove:
		r := f.place(rhs.Place, dataflow.TrackElem{})
		if r == dataflow.NoPlaceIndex {
			return
		}
		f.processCopy(lhs, r, state)
	}
}

func (f *toFinder) processAssign(lhsPlace mir.Place, rv mir.Rvalue, state *conditionSet) {
	lhs := f.place(lhsPlace, dataflow.TrackElem{})
	if lhs == dataflow.NoPlaceIndex {
		return
	}
	switch rv := rv.(type) {
	case *mir.Use:
		f.processOperand(lhs, &rv.Operand, state)
	case *mir.Discriminant:
		r := f.place(rv.Place, dataflow.TrackDiscriminantElem)
		if r == dataflow.NoPlaceIndex {
			return
		}
		f.processCopy(lhs, r, state)
	case *mir.Aggregate:
		aggTy := mirutil.PlaceTyOf(f.tcx, f.body.LocalDecls, lhsPlace).Ty
		if rv.Kind.Kind == mir.AggAdt {
			if rv.Kind.ActiveField != mir.NoField {
				// Unions are not supported.
				return
			}
			if aggTy.IsEnum() {
				discrTarget := f.m.RegisterPlaceIndex(f.tcx.DiscriminantTy(aggTy), lhs, dataflow.TrackDiscriminantElem)
				if d, ok := f.ecx.DiscriminantForVariant(aggTy, rv.Kind.Variant); ok {
					f.processImmediate(discrTarget, d, state)
				}
				lhs = f.m.RegisterPlaceIndex(aggTy, lhs, dataflow.TrackVariantElem(rv.Kind.Variant))
			}
		}
		for i := range rv.Operands {
			op := &rv.Operands[i]
			opTy := mirutil.OperandTy(f.tcx, f.body.LocalDecls, op)
			field := f.m.RegisterPlaceIndex(opTy, lhs, dataflow.TrackFieldElem(mir.FieldIdx(i)))
			f.processOperand(field, op, state)
		}
	case *mir.UnaryOp:
		// Transfer the conditions to the operand, inverting their value.
		if rv.Op != mir.UnNot || !rv.Operand.IsPlace() {
			return
		}
		l, ok := f.ecx.LayoutOf(mirutil.OperandTy(f.tcx, f.body.LocalDecls, &rv.Operand))
		if !ok {
			base.Bugf("mirxform: JumpThreading: no layout for the operand of %v", lhsPlace)
		}
		lv := f.value(lhs)
		if lv == dataflow.NoValueIndex {
			return
		}
		opv := f.placeValue(rv.Operand.Place, dataflow.TrackElem{})
		if opv == dataflow.NoValueIndex {
			return
		}
		kept := state.active[:0]
		for _, a := range state.active {
			if a.c.place == lv {
				r, ok := f.ecx.UnaryOp(mir.UnNot, consteval.ImmTyFromScalarInt(a.c.value, l))
				if !ok {
					continue
				}
				imm, ok := r.AsImmediate()
				if !ok || imm.Kind != consteval.ImmScalar || imm.A.IsPtr {
					continue
				}
				a.c.place, a.c.value = opv, imm.A.Int
			}
			kept = append(kept, a)
		}
		state.active = kept
	case *mir.BinaryOp:
		// lhs = Eq(operand, B) or Ne(operand, B): turn the conditions on
		// lhs into conditions on operand ?= B.
		var operand *mir.Operand
		var value *mir.ConstOperand
		switch {
		case rv.Lhs.IsPlace() && rv.Rhs.Kind == mir.OpConstant:
			operand, value = &rv.Lhs, rv.Rhs.Const
		case rv.Lhs.Kind == mir.OpConstant && rv.Rhs.IsPlace():
			operand, value = &rv.Rhs, rv.Lhs.Const
		default:
			return
		}
		var equals ty.ScalarInt
		switch rv.Op {
		case mir.BinEq:
			equals = ty.ScalarIntFromBool(true)
		case mir.BinNe:
			equals = ty.ScalarIntFromBool(false)
		default:
			return
		}
		if value.Const.Type().IsFloatingPoint() {
			// Float equality does not follow bit patterns (-0.0, NaN).
			return
		}
		lv := f.value(lhs)
		if lv == dataflow.NoValueIndex {
			return
		}
		opv := f.placeValue(operand.Place, dataflow.TrackElem{})
		if opv == dataflow.NoValueIndex {
			return
		}
		v, ok := mirutil.TryEvalScalarInt(f.tcx, value.Const, f.env)
		if !ok {
			return
		}
		for i := range state.active {
			a := &state.active[i]
			if a.c.place != lv {
				continue
			}
			p := polarityNe
			if a.c.matches(lv, equals) {
				p = polarityEq
			}
			a.c = condition{place: opv, value: v, polarity: p}
		}
	}
}

func (f *toFinder) processStatement(stmt *mir.Statement, state *conditionSet) {
	switch stmt.Kind {
	case mir.StmtSetDiscriminant:
		// SetDiscriminant guarantees the discriminant is now the
		// variant's, even if the write is a no-op due to niches.
		target := f.place(stmt.Place, dataflow.TrackDiscriminantElem)
		if target == dataflow.NoPlaceIndex {
			return
		}
		enumTy := mirutil.PlaceTyOf(f.tcx, f.body.LocalDecls, stmt.Place).Ty
		d, ok := f.ecx.DiscriminantForVariant(enumTy, stmt.VariantIndex)
		if !ok {
			return
		}
		f.processImmediate(target, d, state)
	case mir.StmtIntrinsic:
		in := stmt.Intrinsic
		if in.Kind != mir.IntrinsicAssume || !in.Src.IsPlace() {
			return
		}
		v := f.placeValue(in.Src.Place, dataflow.TrackElem{})
		if v == dataflow.NoValueIndex {
			return
		}
		state.fulfillMatches(v, ty.ScalarIntFromBool(true))
	case mir.StmtAssign:
		f.processAssign(stmt.Place, stmt.Rvalue, state)
	}
}

// processTerminator applies the effect of bb's terminator to state.
func (f *toFinder) processTerminator(bb mir.BasicBlock, state *conditionSet) {
	term := f.body.Block(bb).Term()
	var flood mir.Place
	switch k := term.Kind.(type) {
	case *mir.Yield:
		base.Bugf("mirxform: JumpThreading: %T is invalid after drop elaboration", k)
	case *mir.InlineAsm:
		// Cannot reason about inline asm.
		state.active = state.active[:0]
		return
	case *mir.SwitchInt:
		f.processSwitchInt(&k.Discr, &k.Targets, state)
		return
	case *mir.UnwindResume, *mir.UnwindTerminate, *mir.Return, *mir.Unreachable, *mir.CoroutineDrop, *mir.Assert, *mir.Goto:
		// These do not modify memory; assertions can be no-ops at
		// codegen time.
		return
	case *mir.Drop:
		flood = k.Place
	case *mir.Call:
		flood = k.Destination
	case *mir.TailCall:
		flood = mir.PlaceFromLocal(mir.ReturnPlace)
	default:
		base.Bugf("mirxform: JumpThreading: unexpected terminator %T", k)
	}
	f.floodState(flood, dataflow.TrackElem{}, state)
}

// scalarIntTryFromUint returns v as a ScalarInt of size bytes if it fits
// (rustc ScalarInt::try_from_uint).
func scalarIntTryFromUint(v base.Uint128, size uint64) (ty.ScalarInt, bool) {
	s := ty.NewScalarInt(v, uint8(size))
	return s, s.Data() == v
}

func (f *toFinder) processSwitchInt(discr *mir.Operand, targets *mir.SwitchTargets, state *conditionSet) {
	if !discr.IsPlace() {
		return
	}
	discrIdx := f.placeValue(discr.Place, dataflow.TrackElem{})
	if discrIdx == dataflow.NoValueIndex {
		return
	}
	discrTy := mirutil.PlaceTyOf(f.tcx, f.body.LocalDecls, discr.Place).Ty
	dl, ok := f.ecx.LayoutOf(discrTy)
	if !ok {
		return
	}
	size := dl.Size.Bytes()

	// Fulfil conditions using an outgoing branch's condition; only when
	// no two edges share a target.
	if targets.IsDistinct() {
		var fulfilling []mir.BasicBlock
		for _, a := range state.active {
			if a.c.place != discrIdx {
				continue
			}
			// The blocks t such that the edge bb -> t fulfils c.
			fulfilling = fulfilling[:0]
			for i, v := range targets.Values {
				if b, ok := scalarIntTryFromUint(v, size); ok && a.c.matches(discrIdx, b) {
					fulfilling = append(fulfilling, targets.Targets[i])
				}
			}
			// On the otherwise edge we only know that discr differs from
			// all the values, which fulfils `discr != value` and nothing
			// else.
			if a.c.polarity == polarityNe && slices.Contains(targets.Values, a.c.value.Data()) {
				fulfilling = append(fulfilling, targets.Otherwise())
			}
			// Jumping to such a block fulfils c there; it does not mean c
			// is fulfilled in this block.
			condTargets := state.targets[a.index]
			var newEdges []edgeEffect
			for _, t := range condTargets {
				if t.kind == edgeChain && slices.Contains(fulfilling, t.block) {
					newEdges = append(newEdges, t)
				}
			}
			if len(newEdges) == len(condTargets) {
				state.fulfilled = append(state.fulfilled, a.index)
			} else {
				// Fulfilling a.index may thread unwanted conditions:
				// create a fresh index that is fulfilled right away.
				state.fulfilled = append(state.fulfilled, state.pushTargets(newEdges))
			}
		}
	}

	// Add conditions `discr ?= value` for the values of the switch.
	mk := func(v ty.ScalarInt, p polarity, target mir.BasicBlock) {
		state.pushCondition(condition{place: discrIdx, value: v, polarity: p}, target)
	}
	if v, then, els, ok := targets.AsStaticIf(); ok {
		// An `if`: generate both `discr == value` and `discr != value`.
		s, ok := scalarIntTryFromUint(v, size)
		if !ok {
			return
		}
		mk(s, polarityEq, then)
		mk(s, polarityNe, els)
		return
	}
	// A general switch cannot express `discr != v0 && discr != v1`: only
	// equalities.
	for i, v := range targets.Values {
		if s, ok := scalarIntTryFromUint(v, size); ok {
			mk(s, polarityEq, targets.Targets[i])
		}
	}
}

// simplifyConditions propagates fulfilled conditions forward in the CFG
// to reduce the amount of duplication: a condition fulfilled on every
// incoming edge of a block is fulfilled in the block.
func simplifyConditions(body *mir.Body, entryStates []conditionSet) {
	rpo := body.BasicBlocks.ReversePostorder()

	// The number of incoming edges of each reachable block (the cached
	// predecessors would count unreachable ones).
	preds := make([]int, len(entryStates))
	preds[mir.StartBlock] = 1 // the implicit entry edge
	var succBuf []mir.BasicBlock
	for _, bb := range rpo {
		succBuf = mir.AppendSuccessors(succBuf[:0], body.Block(bb).Term())
		for _, s := range succBuf {
			preds[s]++
		}
	}

	// The number of incoming edges carrying each condition.
	fulfillInPredCount := make([][]int, len(entryStates))
	for bb := range entryStates {
		fulfillInPredCount[bb] = make([]int, len(entryStates[bb].targets))
	}

	var targets []edgeEffect
	var succs []mir.BasicBlock
	for _, bb := range rpo {
		p := preds[bb]
		if p == 0 {
			// All incoming edges were removed.
			continue
		}
		state := &entryStates[bb]
		for c, n := range fulfillInPredCount[bb] {
			if n == p {
				state.fulfilled = append(state.fulfilled, conditionIndex(c))
			}
		}

		// Count each edge once.
		targets = targets[:0]
		for _, idx := range state.fulfilled {
			targets = append(targets, state.targets[idx]...)
		}
		slices.SortFunc(targets, compareEdgeEffect)
		targets = slices.CompactFunc(targets, func(a, b edgeEffect) bool { return a == b })

		// Applying edges may change the successors.
		succs = mir.AppendSuccessors(succs[:0], body.Block(bb).Term())

		slices.Reverse(targets)
		for len(targets) > 0 {
			t := targets[len(targets)-1]
			targets = targets[:len(targets)-1]
			switch t.kind {
			case edgeGoto:
				preds[t.block]++
				for _, s := range succs {
					preds[s]--
				}
				// Only process edges that still exist.
				targets = slices.DeleteFunc(targets, func(e edgeEffect) bool { return e.block != t.block })
				succs = append(succs[:0], t.block)
			case edgeChain:
				count := 0
				for _, s := range succs {
					if s == t.block {
						count++
					}
				}
				fulfillInPredCount[t.block][t.succCondition] += count
			}
		}
	}
}

// removeCostlyConditions drops the targets of conditions whose threading
// would duplicate blocks costing maxJumpThreadCost or more.
func removeCostlyConditions(tcx *middle.Ctxt, env ty.TypingEnv, body *mir.Body, entryStates []conditionSet) {
	n := body.BasicBlocks.Len()
	costs := make([]int16, n) // -1: not computed
	for i := range costs {
		costs[i] = -1
	}
	cost := func(bb mir.BasicBlock) uint8 {
		if costs[bb] < 0 {
			cc := newCostChecker(tcx, env, nil, body, body.Source.DefId().Krate)
			cc.visitBlock(bb)
			c := cc.cost()
			if c > 255 {
				c = int(maxJumpThreadCost)
			}
			costs[bb] = int16(c)
		}
		return uint8(costs[bb])
	}

	// Cyclic blocks have infinite cost: start at maxJumpThreadCost.
	conditionCost := make([][]uint8, len(entryStates))
	for bb := range entryStates {
		cc := make([]uint8, len(entryStates[bb].targets))
		for i := range cc {
			cc[i] = maxJumpThreadCost
		}
		conditionCost[bb] = cc
	}

	rpo := body.BasicBlocks.ReversePostorder()
	for i := len(rpo) - 1; i >= 0; i-- {
		bb := rpo[i]
		state := &entryStates[bb]
		current := make([]uint8, len(state.targets))
		for c, ts := range state.targets {
			for _, t := range ts {
				if t.kind == edgeGoto {
					// A Goto costs nothing.
					continue
				}
				if slices.Contains(entryStates[t.block].fulfilled, t.succCondition) {
					// Chaining into a fulfilled condition is a no-op.
					continue
				}
				dup := cost(t.block)
				rest := maxJumpThreadCost
				if int(t.succCondition) < len(conditionCost[t.block]) {
					rest = conditionCost[t.block][t.succCondition]
				}
				current[c] = satAddU8(satAddU8(current[c], dup), rest)
			}
		}
		conditionCost[bb] = current
	}

	for _, bb := range rpo {
		for idx := range entryStates[bb].targets {
			if conditionCost[bb][idx] >= maxJumpThreadCost {
				entryStates[bb].targets[idx] = entryStates[bb].targets[idx][:0]
			}
		}
	}
}

func satAddU8(a, b uint8) uint8 {
	if s := int(a) + int(b); s <= 255 {
		return uint8(s)
	}
	return 255
}

// opportunitySet applies the fulfilled conditions by duplicating blocks
// (rustc OpportunitySet).
type opportunitySet struct {
	body        *mir.Body
	entryStates []conditionSet
	// duplicates caches the clone of a block that fulfils one more
	// condition.
	duplicates map[dupKey]mir.BasicBlock
}

type dupKey struct {
	block mir.BasicBlock
	cond  conditionIndex
}

func newOpportunitySet(body *mir.Body, entryStates []conditionSet) *opportunitySet {
	found := false
	for i := range entryStates {
		if len(entryStates[i].fulfilled) != 0 {
			found = true
			break
		}
	}
	if !found {
		return nil
	}
	// Free some memory: condition sets are cloned below.
	for i := range entryStates {
		entryStates[i].active = nil
	}
	return &opportunitySet{body: body, entryStates: entryStates, duplicates: map[dupKey]mir.BasicBlock{}}
}

// apply applies the opportunities to the graph, from the start block.
func (o *opportunitySet) apply() {
	worklist := []mir.BasicBlock{mir.StartBlock}
	visited := dataflow.NewGrowableBitSet[mir.BasicBlock](o.body.BasicBlocks.Len())
	for len(worklist) > 0 {
		bb := worklist[len(worklist)-1]
		worklist = worklist[:len(worklist)-1]
		if !visited.Insert(bb) {
			continue
		}
		o.applyOnce(bb)
		// applyOnce may have changed the terminator of bb.
		worklist = mir.AppendSuccessors(worklist, o.body.Block(bb).Term())
	}
	o.body.BasicBlocks.Invalidate()
}

// applyOnce applies the opportunities of bb in place.
func (o *opportunitySet) applyOnce(bb mir.BasicBlock) {
	state := &o.entryStates[bb]
	// Once applied, an edge effect need not be applied again.
	var targets []edgeEffect
	for _, idx := range state.fulfilled {
		targets = append(targets, state.targets[idx]...)
		state.targets[idx] = nil
	}
	slices.SortFunc(targets, compareEdgeEffect)
	targets = slices.CompactFunc(targets, func(a, b edgeEffect) bool { return a == b })

	slices.Reverse(targets)
	for len(targets) > 0 {
		t := targets[len(targets)-1]
		targets = targets[:len(targets)-1]
		switch t.kind {
		case edgeGoto:
			o.body.Block(bb).Term().Kind = &mir.Goto{Target: t.block}
			// t.block is now the only successor: drop the other targets,
			// here and for duplicates of bb.
			keep := func(e edgeEffect) bool { return e.block != t.block }
			targets = slices.DeleteFunc(targets, keep)
			for i := range o.entryStates[bb].targets {
				o.entryStates[bb].targets[i] = slices.DeleteFunc(o.entryStates[bb].targets[i], keep)
			}
		case edgeChain:
			nb, ok := o.applyChain(bb, t.block, t.succCondition)
			if !ok {
				continue
			}
			// t.block has a new name: apply it to the remaining targets,
			// here and for duplicates of bb.
			for i := range targets {
				targets[i].replaceBlock(t.block, nb)
			}
			for i := range o.entryStates[bb].targets {
				ts := o.entryStates[bb].targets[i]
				for j := range ts {
					ts[j].replaceBlock(t.block, nb)
				}
			}
		}
	}
}

// applyChain redirects the edges bb -> target to a duplicate of target
// that also fulfils cond, returning the duplicate; nothing happens if
// target already fulfils cond.
func (o *opportunitySet) applyChain(bb, target mir.BasicBlock, cond conditionIndex) (mir.BasicBlock, bool) {
	if slices.Contains(o.entryStates[target].fulfilled, cond) {
		return 0, false
	}
	// target must not be changed in place: other blocks may still get
	// edges to it.
	key := dupKey{target, cond}
	nt, ok := o.duplicates[key]
	if !ok {
		nt = o.body.BasicBlocks.Push(o.body.Block(target).Clone())
		src := &o.entryStates[target]
		cs := conditionSet{
			fulfilled: append(slices.Clone(src.fulfilled), cond),
			targets:   make([][]edgeEffect, len(src.targets)),
		}
		for i, t := range src.targets {
			cs.targets[i] = slices.Clone(t)
		}
		o.entryStates = append(o.entryStates, cs)
		if int(nt) != len(o.entryStates)-1 {
			base.Bugf("mirxform: JumpThreading: duplicate %v out of sync with entry states", nt)
		}
		o.duplicates[key] = nt
	}
	mir.SuccessorsMut(o.body.Block(bb).Term(), func(s *mir.BasicBlock) {
		if *s == target {
			*s = nt
		}
	})
	return nt, true
}

// maybeLoopHeaders approximates the loop headers of body: blocks visited
// after one of their predecessors in postorder (a dominator-free
// heuristic; exact for reducible CFGs only up to this approximation).
func maybeLoopHeaders(body *mir.Body) []bool {
	n := body.BasicBlocks.Len()
	headers := make([]bool, n)
	visited := make([]bool, n)
	rpo := body.BasicBlocks.ReversePostorder()
	var succs []mir.BasicBlock
	for i := len(rpo) - 1; i >= 0; i-- {
		bb := rpo[i]
		succs = mir.AppendSuccessors(succs[:0], body.Block(bb).Term())
		for _, s := range succs {
			if !visited[s] {
				headers[s] = true
			}
		}
		// Mark bb only after its successors, for self-loops.
		visited[bb] = true
	}
	return headers
}
