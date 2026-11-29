package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/consteval"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passDataflowConstProp is constant propagation by dataflow analysis
// (rustc DataflowConstProp): the scalar places of the body (not borrowed,
// see dataflow.ExcludedLocals) are tracked through a FlatSet lattice;
// operands and assignments whose value is known are replaced by
// constants.
var passDataflowConstProp = &pass{
	name:   "DataflowConstProp",
	run:    runDataflowConstProp,
	policy: mirOptLevelAtLeast(3),
}

// The limits on blocks and tracked values below mir-opt-level 4 (rustc
// BLOCK_LIMIT, PLACE_LIMIT) keep the analysis about linear in the body
// size.
const (
	dcpBlockLimit = 100
	dcpPlaceLimit = 100
)

func runDataflowConstProp(tcx *middle.Ctxt, body *mir.Body) {
	// Avoid query cycles from coroutines.
	if body.Coroutine != nil {
		return
	}
	level := sessionMirOptLevel(tcx, body.Source.DefId())
	if level < 4 && body.BasicBlocks.Len() > dcpBlockLimit {
		return
	}
	// Dataflow costs O(tracked places * n) transfer functions, each of
	// which may walk the map: bound the tracked places.
	mode := dataflow.PlaceCollectionMode{}
	if level < 4 {
		mode.HasValueLimit, mode.ValueLimit = true, dcpPlaceLimit
	}
	env := bodyTypingEnv(tcx, body)
	m := dataflow.NewMap(tcx, env, body, mode)

	a := &constAnalysis{m: m, tcx: tcx, decls: body.LocalDecls, ecx: consteval.NewEcx(tcx, env), env: env}
	results := dataflow.IterateToFixpoint[*constState](a, body)

	c := &constCollector{
		patch: constPatch{beforeEffect: map[locPlace]mir.Const{}, assignments: map[mir.Location]mir.Const{}},
		tcx:   tcx, decls: body.LocalDecls, ecx: consteval.NewEcx(tcx, env), m: m,
	}
	dataflow.VisitReachableResults[*constState](body, results, c)
	mir.WalkBodyMutPreservesCfg(&c.patch, body)
}

// flatScalar is the value lattice of a tracked place.
type flatScalar = dataflow.FlatSet[mir.Scalar]

// constState is the analysis state: unreachable, or a flatScalar per
// tracked place.
type constState = dataflow.State[flatScalar]

var (
	flatTop    = flatScalar{Kind: dataflow.FlatTop}
	flatBottom = flatScalar{}
)

func flatElem(s mir.Scalar) flatScalar { return dataflow.FlatSetOf(s) }

// constAnalysis is rustc ConstAnalysis. Places whose reference is taken
// are not tracked, so a tracked place only changes by direct assignment.
type constAnalysis struct {
	dataflow.AnalysisDefaults[*constState]
	m     *dataflow.Map
	tcx   *middle.Ctxt
	decls []mir.LocalDecl
	ecx   *consteval.Ecx
	env   ty.TypingEnv
}

// BottomValue is the unreachable state: uninitialized memory, also used
// for places whose access would be UB.
func (*constAnalysis) BottomValue(*mir.Body) *constState {
	return dataflow.NewUnreachableState[flatScalar]()
}

// InitializeStartBlock maps the tracked places of the arguments to ⊤ and
// the rest to ⊥.
func (a *constAnalysis) InitializeStartBlock(body *mir.Body, state *constState) {
	if state.IsReachable() {
		base.Bugf("mirxform: DataflowConstProp: start block state already reachable")
	}
	state.MakeReachable()
	for _, arg := range body.Args() {
		state.Flood(mir.PlaceFromLocal(arg), a.m)
	}
}

func (a *constAnalysis) ApplyPrimaryStatementEffect(state *constState, stmt *mir.Statement, _ mir.Location) {
	if !state.IsReachable() {
		return
	}
	switch stmt.Kind {
	case mir.StmtAssign:
		a.handleAssign(stmt.Place, stmt.Rvalue, state)
	case mir.StmtSetDiscriminant:
		state.FloodDiscr(stmt.Place, a.m)
		if target := a.m.FindDiscr(stmt.Place); target != dataflow.NoPlaceIndex {
			enumTy := mirutil.PlaceTyOf(a.tcx, a.decls, stmt.Place).Ty
			if d, ok := a.evalDiscriminant(enumTy, stmt.VariantIndex); ok {
				state.InsertValueIdx(target, flatElem(d), a.m)
			}
		}
	case mir.StmtStorageLive, mir.StmtStorageDead:
		// StorageLive leaves the local uninitialized; StorageDead makes
		// accessing it UB.
		state.FloodWith(mir.PlaceFromLocal(stmt.Local), a.m, flatBottom)
	}
	// Assume could be used but ignoring it is sound; copy_nonoverlapping
	// writes through pointers, which are not tracked.
}

func (a *constAnalysis) GetTerminatorEdges(state *constState, term *mir.Terminator, _ mir.Location) dataflow.TerminatorEdges {
	if !state.IsReachable() {
		return dataflow.TerminatorEdges{Kind: dataflow.EdgesNone}
	}
	if s, ok := term.Kind.(*mir.SwitchInt); ok {
		return a.getSwitchIntEdges(&s.Discr, &s.Targets, state)
	}
	return dataflow.EdgesOf(term)
}

func (a *constAnalysis) ApplyPrimaryTerminatorEffect(state *constState, term *mir.Terminator, _ mir.Location) {
	if !state.IsReachable() {
		return
	}
	switch k := term.Kind.(type) {
	case *mir.Drop:
		state.FloodWith(k.Place, a.m, flatBottom)
	case *mir.Yield:
		base.Bugf("mirxform: DataflowConstProp: %T is not allowed in this phase", k)
	}
	// Calls and inline asm: ApplyCallReturnEffect; the other terminators
	// have no effect.
}

func (a *constAnalysis) ApplyCallReturnEffect(state *constState, _ mir.BasicBlock, places dataflow.CallReturnPlaces) {
	if state.IsReachable() {
		places.ForEach(func(p mir.Place) { state.Flood(p, a.m) })
	}
}

func (a *constAnalysis) handleOperand(op *mir.Operand) dataflow.ValueOrPlace[flatScalar] {
	switch op.Kind {
	case mir.OpConstant:
		if s, ok := mirutil.TryEvalScalar(a.tcx, op.Const.Const, a.env); ok {
			return dataflow.ValueOf(flatElem(s))
		}
		return dataflow.ValueOf(flatTop)
	case mir.OpCopy, mir.OpMove:
		// A move would ideally flood the place with ⊥, which the
		// framework cannot express.
		if p := a.m.Find(op.Place); p != dataflow.NoPlaceIndex {
			return dataflow.PlaceOf[flatScalar](p)
		}
	}
	return dataflow.ValueOf(flatTop)
}

func (a *constAnalysis) operandValue(op *mir.Operand, state *constState) flatScalar {
	r := a.handleOperand(op)
	if r.IsPlace {
		return state.GetIdx(r.Place, a.m)
	}
	return r.Value
}

func (a *constAnalysis) handleAssign(target mir.Place, rv mir.Rvalue, state *constState) {
	var result dataflow.ValueOrPlace[flatScalar]
	switch rv := rv.(type) {
	case *mir.Use:
		state.Flood(target, a.m)
		if t := a.m.Find(target); t != dataflow.NoPlaceIndex {
			a.assignOperand(state, t, &rv.Operand)
		}
		return
	case *mir.CopyForDeref:
		base.Bugf("mirxform: DataflowConstProp: CopyForDeref in runtime MIR")
	case *mir.Aggregate:
		// Assigning `Enum::Variant#0(..)` must make every other variant
		// ⊤.
		state.Flood(target, a.m)
		t := a.m.Find(target)
		if t == dataflow.NoPlaceIndex {
			return
		}
		variantTarget := dataflow.NoPlaceIndex
		hasVariant := false
		var variant mir.VariantIdx
		switch rv.Kind.Kind {
		case mir.AggTuple, mir.AggClosure:
			variantTarget = t
		case mir.AggAdt:
			switch a.tcx.DefKind(rv.Kind.Def) {
			case base.DefStruct:
				variantTarget = t
			case base.DefEnum:
				variantTarget = a.m.Apply(t, dataflow.TrackVariantElem(rv.Kind.Variant))
				hasVariant, variant = true, rv.Kind.Variant
			default:
				return
			}
		default:
			return
		}
		if variantTarget != dataflow.NoPlaceIndex {
			for i := range rv.Operands {
				if f := a.m.Apply(variantTarget, dataflow.TrackFieldElem(mir.FieldIdx(i))); f != dataflow.NoPlaceIndex {
					a.assignOperand(state, f, &rv.Operands[i])
				}
			}
		}
		if hasVariant {
			if d := a.m.Apply(t, dataflow.TrackDiscriminantElem); d != dataflow.NoPlaceIndex {
				// The discriminant can only alias a variant field if the
				// operand had an invalid value, which is UB: no flooding
				// is needed.
				enumTy := mirutil.PlaceTyOf(a.tcx, a.decls, target).Ty
				if v, ok := a.evalDiscriminant(enumTy, variant); ok {
					state.InsertValueIdx(d, flatElem(v), a.m)
				}
			}
		}
		return
	case *mir.BinaryOp:
		if rv.Op.IsOverflowing() {
			// Flood first so insertValueIdx can be used below.
			state.Flood(target, a.m)
			t := a.m.Find(target)
			if t == dataflow.NoPlaceIndex {
				return
			}
			valueTarget := a.m.Apply(t, dataflow.TrackFieldElem(0))
			overflowTarget := a.m.Apply(t, dataflow.TrackFieldElem(1))
			if valueTarget != dataflow.NoPlaceIndex || overflowTarget != dataflow.NoPlaceIndex {
				val, overflow := a.binaryOp(state, rv.Op, &rv.Lhs, &rv.Rhs)
				if valueTarget != dataflow.NoPlaceIndex {
					state.InsertValueIdx(valueTarget, val, a.m)
				}
				if overflowTarget != dataflow.NoPlaceIndex {
					state.InsertValueIdx(overflowTarget, overflow, a.m)
				}
			}
			return
		}
		// Overflows are ignored here.
		val, _ := a.binaryOp(state, rv.Op, &rv.Lhs, &rv.Rhs)
		result = dataflow.ValueOf(val)
	case *mir.Cast:
		switch rv.Kind.Kind {
		case mir.CastPointerCoercion:
			if rv.Kind.Coercion.Kind != ty.Unsize {
				result = dataflow.TopOf[flatScalar]()
				break
			}
			state.Assign(target, a.handleOperand(&rv.Operand), a.m)
			if tl := a.m.FindLen(target); tl != dataflow.NoPlaceIndex {
				opTy := mirutil.OperandTy(a.tcx, a.decls, &rv.Operand)
				if pointee, ok := opTy.BuiltinDeref(true); ok && pointee.Kind() == ty.Array {
					if n, ok := mirutil.TryEvalScalarInt(a.tcx, mir.TyConstOf(ty.Types.Usize, pointee.ArrayLen()), a.env); ok {
						state.InsertValueIdx(tl, flatElem(mir.ScalarFromInt(n)), a.m)
					}
				}
			}
			return
		case mir.CastIntToInt, mir.CastIntToFloat:
			result = dataflow.ValueOf(a.castValue(state, &rv.Operand, rv.Ty, a.ecx.IntToIntOrFloat))
		case mir.CastFloatToInt, mir.CastFloatToFloat:
			result = dataflow.ValueOf(a.castValue(state, &rv.Operand, rv.Ty, a.ecx.FloatToFloatOrInt))
		case mir.CastTransmute, mir.CastSubtype:
			op, k := a.evalOperand(&rv.Operand, state)
			if k != dataflow.FlatElem {
				result = dataflow.ValueOf(flatScalar{Kind: k})
				break
			}
			imm, _ := op.AsImmediate()
			result = dataflow.ValueOf(wrapImmediate(imm))
		default:
			// No modification is possible through these casts.
			result = dataflow.TopOf[flatScalar]()
		}
	case *mir.UnaryOp:
		if rv.Op == mir.UnPtrMetadata && rv.Operand.IsPlace() {
			if l := a.m.FindLen(rv.Operand.Place); l != dataflow.NoPlaceIndex {
				result = dataflow.PlaceOf[flatScalar](l)
				break
			}
		}
		op, k := a.evalOperand(&rv.Operand, state)
		if k != dataflow.FlatElem {
			result = dataflow.ValueOf(flatScalar{Kind: k})
			break
		}
		if r, ok := a.ecx.UnaryOp(rv.Op, op); ok {
			imm, _ := r.AsImmediate()
			result = dataflow.ValueOf(wrapImmediate(imm))
		} else {
			result = dataflow.ValueOf(flatTop)
		}
	case *mir.Discriminant:
		result = dataflow.ValueOf(state.GetDiscr(rv.Place, a.m))
	default:
		// References are not tracked; Repeat, ThreadLocalRef and
		// WrapUnsafeBinder produce untracked values.
		result = dataflow.TopOf[flatScalar]()
	}
	state.Assign(target, result, a.m)
}

// castValue evaluates a numeric cast of op to t with cast.
func (a *constAnalysis) castValue(state *constState, op *mir.Operand, t *ty.Ty, cast func(consteval.OpTy, layout.TyAndLayout) (consteval.OpTy, bool)) flatScalar {
	l, ok := a.ecx.LayoutOf(t)
	if !ok {
		return flatTop
	}
	v, k := a.evalOperand(op, state)
	if k != dataflow.FlatElem {
		return flatScalar{Kind: k}
	}
	r, ok := cast(v, l)
	if !ok {
		return flatTop
	}
	imm, _ := r.AsImmediate()
	return wrapImmediate(imm)
}

func (a *constAnalysis) getSwitchIntEdges(discr *mir.Operand, targets *mir.SwitchTargets, state *constState) dataflow.TerminatorEdges {
	v := a.operandValue(discr, state)
	switch v.Kind {
	case dataflow.FlatBottom:
		// Branching on uninitialized data is UB: treat it as
		// unreachable, so the set of visited edges grows monotonically
		// with the lattice.
		return dataflow.TerminatorEdges{Kind: dataflow.EdgesNone}
	case dataflow.FlatElem:
		if !v.Elem.IsPtr {
			return dataflow.SingleEdge(targets.TargetForValue(v.Elem.Int.Data()))
		}
	}
	return dataflow.TerminatorEdges{Kind: dataflow.EdgesSwitchInt, Targets: targets, Discr: discr}
}

// assignOperand assigns operand to the flooded place.
func (a *constAnalysis) assignOperand(state *constState, place dataflow.PlaceIndex, operand *mir.Operand) {
	switch operand.Kind {
	case mir.OpCopy, mir.OpMove:
		rhs := operand.Place
		if r := a.m.Find(rhs); r != dataflow.NoPlaceIndex {
			state.InsertPlaceIdx(place, r, a.m)
			return
		}
		proj := rhs.Projection.Slice()
		if len(proj) == 0 || proj[0].Kind != mir.ProjDeref {
			return
		}
		ptr := state.Get(mir.PlaceFromLocal(rhs.Local), a.m)
		if ptr.Kind != dataflow.FlatElem {
			return
		}
		l, ok := a.ecx.LayoutOf(a.decls[rhs.Local].Ty)
		if !ok {
			return
		}
		a.assignConstant(state, place, consteval.ImmTyFromScalar(ptr.Elem, l), proj)
	case mir.OpConstant:
		if c, ok := a.ecx.EvalMirConstant(operand.Const.Const); ok {
			a.assignConstant(state, place, c, nil)
		}
	}
}

// scalarToTargetUsize is rustc Scalar::to_target_usize.
func scalarToTargetUsize(s mir.Scalar) (uint64, bool) {
	if s.IsPtr || s.Int.Size() != mir.PointerSize || s.Int.Data().Hi != 0 {
		return 0, false
	}
	return s.Int.Data().Lo, true
}

// assignConstant performs `place = operand.projection` on the flooded
// place.
func (a *constAnalysis) assignConstant(state *constState, place dataflow.PlaceIndex, operand consteval.OpTy, projection []mir.PlaceElem) {
	for _, elem := range projection {
		if elem.Kind == mir.ProjIndex {
			idx := state.Get(mir.PlaceFromLocal(elem.Local), a.m)
			if idx.Kind != dataflow.FlatElem {
				return
			}
			off, ok := scalarToTargetUsize(idx.Elem)
			if !ok || off == ^uint64(0) {
				return
			}
			elem = mir.ConstantIndexElem(off, off+1, false)
		}
		var ok bool
		if operand, ok = a.ecx.Project(operand, elem); !ok {
			return
		}
	}
	dataflow.ForEachProjectionValue(a.m, place, operand,
		func(elem dataflow.TrackElem, op consteval.OpTy) (consteval.OpTy, bool) {
			return projectConstant(a.tcx, a.ecx, elem, op)
		},
		func(p dataflow.PlaceIndex, op consteval.OpTy) {
			if imm, ok := a.ecx.ReadImmediateRaw(op); ok {
				state.InsertValueIdx(p, wrapImmediate(imm), a.m)
			}
		})
}

// binaryOp evaluates op; the second result is the overflow flag of an
// overflowing op, ⊥ when the result is not a pair.
func (a *constAnalysis) binaryOp(state *constState, op mir.BinOp, lhs, rhs *mir.Operand) (flatScalar, flatScalar) {
	l, lk := a.evalOperand(lhs, state)
	r, rk := a.evalOperand(rhs, state)
	switch {
	case lk == dataflow.FlatBottom || rk == dataflow.FlatBottom:
		return flatBottom, flatBottom
	case lk == dataflow.FlatElem && rk == dataflow.FlatElem:
		// Both sides are known: compute.
		v, ok := a.ecx.BinaryOp(op, l, r)
		if !ok {
			return flatTop, flatTop
		}
		imm, _ := v.AsImmediate()
		if v.Layout().BackendRepr.Kind == layout.ReprScalarPair {
			return flatElem(imm.A), flatElem(imm.B)
		}
		return flatElem(imm.A), flatBottom
	case lk == dataflow.FlatElem || rk == dataflow.FlatElem:
		// One side is known: try algebraic simplifications.
		arg := l
		if lk != dataflow.FlatElem {
			arg = r
		}
		al := arg.Layout()
		if !al.BackendRepr.IsScalar() {
			return flatTop, flatTop
		}
		imm, _ := arg.AsImmediate()
		s := imm.A
		if s.IsPtr || uint64(s.Int.Size()) != al.Size.Bytes() {
			return flatTop, flatTop
		}
		v := s.Int.Data()
		zero := v == base.Uint128{}
		switch {
		case op == mir.BinBitAnd && zero:
			return flatElem(s), flatBottom
		case op == mir.BinBitOr && (v == (base.Uint128{Hi: ^uint64(0), Lo: ^uint64(0)}).Truncate(uint(al.Size.Bytes())*8) ||
			(al.Ty.IsBool() && v == base.U128From64(1))):
			return flatElem(s), flatBottom
		case op == mir.BinMul && al.Ty.IsIntegral() && zero:
			return flatElem(s), flatElem(mir.ScalarFromBool(false))
		}
	}
	return flatTop, flatTop
}

// evalOperand returns op's value as an immediate of op's type when it is
// a known scalar, else its lattice kind (rustc eval_operand).
func (a *constAnalysis) evalOperand(op *mir.Operand, state *constState) (consteval.OpTy, dataflow.FlatSetKind) {
	v := a.operandValue(op, state)
	if v.Kind != dataflow.FlatElem {
		return consteval.OpTy{}, v.Kind
	}
	l, ok := a.ecx.LayoutOf(mirutil.OperandTy(a.tcx, a.decls, op))
	if !ok {
		return consteval.OpTy{}, dataflow.FlatTop
	}
	return consteval.ImmTyFromScalar(v.Elem, l), dataflow.FlatElem
}

// evalDiscriminant returns the discriminant value of variant v of the
// enum enumTy.
func (a *constAnalysis) evalDiscriminant(enumTy *ty.Ty, v mir.VariantIdx) (mir.Scalar, bool) {
	if !enumTy.IsEnum() {
		return mir.Scalar{}, false
	}
	l, ok := a.ecx.LayoutOf(enumTy)
	if !ok {
		return mir.Scalar{}, false
	}
	d, ok := a.ecx.DiscriminantForVariant(l.Ty, v)
	if !ok {
		return mir.Scalar{}, false
	}
	imm, _ := d.AsImmediate()
	return imm.A, true
}

// wrapImmediate is the lattice value of an immediate: a scalar is known,
// uninit is ⊥, a pair is ⊤.
func wrapImmediate(imm consteval.Immediate) flatScalar {
	switch imm.Kind {
	case consteval.ImmScalar:
		return flatElem(imm.A)
	case consteval.ImmUninit:
		return flatBottom
	}
	return flatTop
}

// locPlace keys the operand values captured before a location's effect.
type locPlace struct {
	loc   mir.Location
	place mir.Place
}

// constPatch rewrites the body with the collected constants (rustc
// Patch).
type constPatch struct {
	mir.MutVisitorBase
	// beforeEffect holds the values of the operands used at a location,
	// before its effect, so `_1 = _1 + _2` sees the old _1.
	beforeEffect map[locPlace]mir.Const
	// assignments holds the constant values of assignments.
	assignments map[mir.Location]mir.Const
}

func makeConstOperand(c mir.Const) mir.Operand {
	return mir.Operand{Kind: mir.OpConstant, Const: &mir.ConstOperand{Const: c}}
}

func (p *constPatch) VisitStatement(s *mir.Statement, loc mir.Location) {
	c, ok := p.assignments[loc]
	if !ok {
		mir.SuperStatementMut(p, s, loc)
		return
	}
	if s.Kind != mir.StmtAssign {
		base.Bugf("mirxform: DataflowConstProp: assignment info for a non-assign statement at %v", loc)
	}
	noRetag := false
	if u, ok := s.Rvalue.(*mir.Use); ok {
		noRetag = u.NoRetag
	}
	s.Rvalue = &mir.Use{Operand: makeConstOperand(c), NoRetag: noRetag}
}

func (p *constPatch) VisitOperand(op *mir.Operand, loc mir.Location) {
	if !op.IsPlace() {
		return
	}
	if c, ok := p.beforeEffect[locPlace{loc, op.Place}]; ok {
		*op = makeConstOperand(c)
	} else if !op.Place.Projection.IsEmpty() {
		mir.SuperOperandMut(p, op, loc)
	}
}

func (p *constPatch) ProcessProjectionElem(e mir.PlaceElem, loc mir.Location) (mir.PlaceElem, bool) {
	if e.Kind != mir.ProjIndex {
		return e, false
	}
	c, ok := p.beforeEffect[locPlace{loc, mir.PlaceFromLocal(e.Local)}]
	if !ok {
		return e, false
	}
	s, ok := c.TryToScalar()
	if !ok {
		return e, false
	}
	off, ok := scalarToTargetUsize(s)
	if !ok || off == ^uint64(0) {
		return e, false
	}
	return mir.ConstantIndexElem(off, off+1, false), true
}

// constCollector collects the constants of the analysis results (rustc
// Collector).
type constCollector struct {
	dataflow.ResultsVisitorDefaults[*constState]
	patch constPatch
	tcx   *middle.Ctxt
	decls []mir.LocalDecl
	ecx   *consteval.Ecx
	m     *dataflow.Map
}

// tryMakeConstant returns the value of place in state as a constant.
func (c *constCollector) tryMakeConstant(place mir.Place, state *constState) (mir.Const, bool) {
	t := mirutil.PlaceTyOf(c.tcx, c.decls, place).Ty
	l, ok := c.ecx.LayoutOf(t)
	if !ok {
		return mir.Const{}, false
	}
	if l.IsZST() {
		return mir.ZeroSizedConst(t), true
	}
	if l.IsUnsized() {
		return mir.Const{}, false
	}
	p := c.m.Find(place)
	if p == dataflow.NoPlaceIndex {
		return mir.Const{}, false
	}
	if l.BackendRepr.IsScalar() {
		if v, ok := propagatableScalar(p, state, c.m); ok {
			return mir.ScalarConst(v, t), true
		}
	}
	if k := l.BackendRepr.Kind; k == layout.ReprScalar || k == layout.ReprScalarPair {
		id, ok := c.ecx.InternWithTempAlloc(l, func(dst consteval.MPlaceTy) bool {
			return tryWriteConstant(c.tcx, c.ecx, dst, p, t, state, c.m)
		})
		if !ok {
			return mir.Const{}, false
		}
		return mir.ValConst(mir.IndirectValue(id, 0), t), true
	}
	return mir.Const{}, false
}

// propagatableScalar returns the known integer value of place; pointers
// are not propagated, as their identity may not be preserved.
func propagatableScalar(place dataflow.PlaceIndex, state *constState, m *dataflow.Map) (mir.Scalar, bool) {
	v := state.GetIdx(place, m)
	if v.Kind == dataflow.FlatElem && !v.Elem.IsPtr {
		return v.Elem, true
	}
	return mir.Scalar{}, false
}

// tryWriteConstant writes the known value of place, of type t, to dst.
func tryWriteConstant(tcx *middle.Ctxt, ecx *consteval.Ecx, dst consteval.MPlaceTy, place dataflow.PlaceIndex, t *ty.Ty, state *constState, m *dataflow.Map) bool {
	l, ok := ecx.LayoutOf(t)
	if !ok {
		return false
	}
	if l.IsZST() {
		return true
	}
	if l.BackendRepr.IsScalar() {
		if v, ok := propagatableScalar(place, state, m); ok {
			return ecx.WriteImmediate(consteval.Immediate{Kind: consteval.ImmScalar, A: v}, dst)
		}
	}
	switch t.Kind() {
	case ty.FnDef:
		// Zero-sized: nothing to do.
	case ty.Tuple:
		for i, et := range t.TupleFields().Slice() {
			f := m.Apply(place, dataflow.TrackFieldElem(mir.FieldIdx(i)))
			if f == dataflow.NoPlaceIndex {
				return false
			}
			fd, ok := ecx.ProjectFieldPlace(dst, mir.FieldIdx(i))
			if !ok || !tryWriteConstant(tcx, ecx, fd, f, et, state, m) {
				return false
			}
		}
	case ty.Adt:
		def := t.AdtDef()
		if def.IsUnion() {
			return false
		}
		var variant mir.VariantIdx
		variantPlace, variantDst := place, dst
		if def.IsEnum() {
			d := m.Apply(place, dataflow.TrackDiscriminantElem)
			if d == dataflow.NoPlaceIndex {
				return false
			}
			dv := state.GetIdx(d, m)
			if dv.Kind != dataflow.FlatElem || dv.Elem.IsPtr {
				return false
			}
			found := false
			for i, ds := range mirutil.EnumDiscriminants(tcx, def) {
				if ds.Val == dv.Elem.Int.Data() {
					variant, found = mir.VariantIdx(i), true
					break
				}
			}
			if !found {
				return false
			}
			if variantPlace = m.Apply(place, dataflow.TrackVariantElem(variant)); variantPlace == dataflow.NoPlaceIndex {
				return false
			}
			if variantDst, ok = ecx.ProjectDowncastPlace(dst, variant); !ok {
				return false
			}
		}
		for i, fd := range def.Variants[variant].Fields {
			ft := tcx.TypeOfInstantiated(fd.Did, t.Args())
			f := m.Apply(variantPlace, dataflow.TrackFieldElem(mir.FieldIdx(i)))
			if f == dataflow.NoPlaceIndex {
				return false
			}
			fdst, ok := ecx.ProjectFieldPlace(variantDst, mir.FieldIdx(i))
			if !ok || !tryWriteConstant(tcx, ecx, fdst, f, ft, state, m) {
				return false
			}
		}
		if !ecx.WriteDiscriminant(variant, dst) {
			return false
		}
	case ty.Infer, ty.Error, ty.CoroutineWitness:
		base.Bugf("mirxform: DataflowConstProp: writing a constant of type %v", t)
	default:
		// Scalars with provenance, arrays, indirection, closures and the
		// like are not supported.
		return false
	}
	return true
}

func (c *constCollector) VisitAfterEarlyStatementEffect(state *constState, stmt *mir.Statement, loc mir.Location) {
	if stmt.Kind == mir.StmtAssign {
		mir.WalkRvalue(&operandCollector{state: state, c: c}, stmt.Rvalue, loc)
	}
}

func (c *constCollector) VisitAfterPrimaryStatementEffect(state *constState, stmt *mir.Statement, loc mir.Location) {
	if stmt.Kind != mir.StmtAssign {
		return
	}
	if u, ok := stmt.Rvalue.(*mir.Use); ok && u.Operand.Kind == mir.OpConstant {
		// Keep assignments of constants (and their spans).
		return
	}
	if v, ok := c.tryMakeConstant(stmt.Place, state); ok {
		c.patch.assignments[loc] = v
	}
}

func (c *constCollector) VisitAfterEarlyTerminatorEffect(state *constState, term *mir.Terminator, loc mir.Location) {
	mir.WalkTerminator(&operandCollector{state: state, c: c}, term, loc)
}

// operandCollector records the constant values of the operands and
// index locals of a statement or terminator (rustc OperandCollector).
type operandCollector struct {
	mir.VisitorBase
	state *constState
	c     *constCollector
}

func (o *operandCollector) VisitProjectionElem(_ mir.PlaceRef, elem mir.PlaceElem, _ mir.PlaceContext, loc mir.Location) {
	if elem.Kind != mir.ProjIndex {
		return
	}
	p := mir.PlaceFromLocal(elem.Local)
	if v, ok := o.c.tryMakeConstant(p, o.state); ok {
		o.c.patch.beforeEffect[locPlace{loc, p}] = v
	}
}

func (o *operandCollector) VisitOperand(op *mir.Operand, loc mir.Location) {
	if !op.IsPlace() {
		return
	}
	if v, ok := o.c.tryMakeConstant(op.Place, o.state); ok {
		o.c.patch.beforeEffect[locPlace{loc, op.Place}] = v
	} else if !op.Place.Projection.IsEmpty() {
		// Try to propagate into Index projections.
		mir.SuperOperand(o, op, loc)
	}
}
