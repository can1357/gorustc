package dataflow

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// preciseEnumDropElaboration is rustc's -Zprecise-enum-drop-elaboration,
// which defaults to true and has no gorustc flag.
const preciseEnumDropElaboration = true

// maybePlacesSwitchIntData is the SwitchInt data of MaybeInitializedPlaces
// and MaybeUninitializedPlaces (rustc MaybePlacesSwitchIntData): the enum
// whose discriminant is switched on and the variant of each switch value.
type maybePlacesSwitchIntData struct {
	enumPlace mir.Place
	variants  []mir.VariantIdx
}

// newMaybePlacesSwitchIntData recognizes `_d = discriminant(e);
// switchInt(_d)` at the end of block.
func newMaybePlacesSwitchIntData(tcx *middle.Ctxt, body *mir.Body, block mir.BasicBlock, targets *mir.SwitchTargets, discr *mir.Operand) *maybePlacesSwitchIntData {
	discrPlace, ok := discr.GetPlace()
	if !ok {
		return nil
	}
	stmts := body.Block(block).Statements
	if len(stmts) == 0 {
		return nil
	}
	lhs, rv, ok := stmts[len(stmts)-1].AsAssign()
	if !ok {
		return nil
	}
	d, ok := rv.(*mir.Discriminant)
	if !ok || lhs != discrPlace {
		return nil
	}
	t := mirutil.PlaceTyOf(tcx, body.LocalDecls, d.Place).Ty
	switch t.Kind() {
	case ty.Adt:
		discrs := EnumDiscriminants(tcx, t.AdtDef())
		variants := make([]mir.VariantIdx, len(targets.Values))
		j := 0
		for i, v := range targets.Values {
			for j < len(discrs) && discrs[j].Val != v {
				j++
			}
			if j == len(discrs) {
				base.Bugf("dataflow: SwitchInt value %v does not match a variant of %v", v, t)
			}
			variants[i] = mir.VariantIdx(j)
			j++
		}
		return &maybePlacesSwitchIntData{enumPlace: d.Place, variants: variants}
	case ty.Coroutine:
		// Discriminant also reads the state of a coroutine; no edge
		// effects for that.
		return nil
	}
	base.Bugf("dataflow: discriminant of unexpected type %v", t)
	return nil
}

// EnumDiscriminants returns the discriminant of every variant of enum adt
// in variant order (rustc AdtDef::discriminants), evaluating explicit
// discriminants.
func EnumDiscriminants(tcx *middle.Ctxt, adt *ty.AdtDef) []ty.Discr {
	it := adt.Repr.DiscrType()
	size := uint64(8)
	if !it.Pointer {
		size = uint64(it.Fixed.Size())
	}
	return adt.Discriminants(func(def base.DefId) base.Uint128 {
		v, err := tcx.ConstEvalPoly(def)
		if err != nil {
			base.Bugf("dataflow: explicit discriminant %v of %v failed to evaluate", def, adt.Did)
		}
		bits, ok := v.TryToBits(size)
		if !ok {
			base.Bugf("dataflow: explicit discriminant %v of %v is not a scalar", def, adt.Did)
		}
		return bits
	})
}

// MaybeInitializedPlacesDomain is the state of MaybeInitializedPlaces.
type MaybeInitializedPlacesDomain = MaybeReachable[MovePathIndex, *MixedBitSet[MovePathIndex]]

// MaybeInitializedPlaces is the forward analysis of the move paths that
// may be initialized at each point (rustc MaybeInitializedPlaces). Its
// complement is "definitely uninitialized"; intersected with
// MaybeUninitializedPlaces at a drop it gives the places that need a
// dynamic drop flag.
type MaybeInitializedPlaces struct {
	AnalysisDefaults[*MaybeInitializedPlacesDomain]
	tcx                        *middle.Ctxt
	body                       *mir.Body
	moveData                   *MoveData
	excludeInactiveInOtherwise bool
	skipUnreachableUnwind      bool
}

// NewMaybeInitializedPlaces returns the analysis for body with move data
// md.
func NewMaybeInitializedPlaces(tcx *middle.Ctxt, body *mir.Body, md *MoveData) *MaybeInitializedPlaces {
	return &MaybeInitializedPlaces{tcx: tcx, body: body, moveData: md}
}

// ExcludeInactiveInOtherwise makes the otherwise edge of an enum switch
// kill the variants that the other edges name.
func (a *MaybeInitializedPlaces) ExcludeInactiveInOtherwise() *MaybeInitializedPlaces {
	a.excludeInactiveInOtherwise = true
	return a
}

// SkippingUnreachableUnwind makes the unwind edge of a Drop of a place
// that is entirely uninitialized not be taken.
func (a *MaybeInitializedPlaces) SkippingUnreachableUnwind() *MaybeInitializedPlaces {
	a.skipUnreachableUnwind = true
	return a
}

// MoveData returns the move data the analysis tracks.
func (a *MaybeInitializedPlaces) MoveData() *MoveData { return a.moveData }

// IterateToFixpoint runs the analysis.
func (a *MaybeInitializedPlaces) IterateToFixpoint() *Results[*MaybeInitializedPlacesDomain] {
	return IterateToFixpoint(a, a.body)
}

// IsUnwindDead reports whether place has a move path of which no part may
// be initialized in state.
func (a *MaybeInitializedPlaces) IsUnwindDead(place mir.Place, state *MaybeInitializedPlacesDomain) bool {
	lr := a.moveData.RevLookup.Find(place.AsRef())
	if !lr.Exact {
		return false
	}
	maybeLive := false
	OnAllChildrenBits(a.moveData, lr.Path, func(c MovePathIndex) { maybeLive = maybeLive || state.Contains(c) })
	return !maybeLive
}

// BottomValue is unreachable.
func (a *MaybeInitializedPlaces) BottomValue(*mir.Body) *MaybeInitializedPlacesDomain {
	return NewUnreachable[MovePathIndex, *MixedBitSet[MovePathIndex]]()
}

// InitializeStartBlock marks the arguments initialized.
func (a *MaybeInitializedPlaces) InitializeStartBlock(_ *mir.Body, state *MaybeInitializedPlacesDomain) {
	state.SetReachable(NewMixedBitSet[MovePathIndex](len(a.moveData.MovePaths)))
	DropFlagEffectsForFunctionEntry(a.body, a.moveData, func(path MovePathIndex, _ DropFlagState) { state.Gen(path) })
}

// ApplyPrimaryStatementEffect applies moves and inits, and marks mutably
// borrowed places maybe-initialized (rust-lang/rust#90752).
func (a *MaybeInitializedPlaces) ApplyPrimaryStatementEffect(state *MaybeInitializedPlacesDomain, stmt *mir.Statement, loc mir.Location) {
	DropFlagEffectsForLocation(a.body, a.moveData, loc, func(path MovePathIndex, s DropFlagState) {
		if s == Absent {
			state.Kill(path)
		} else {
			state.Gen(path)
		}
	})
	if !preciseEnumDropElaboration || stmt.Kind != mir.StmtAssign {
		return
	}
	var place mir.Place
	switch rv := stmt.Rvalue.(type) {
	case *mir.Ref:
		if rv.Kind != mir.BorrowMut {
			return
		}
		place = rv.Place
	case *mir.RawPtr:
		place = rv.Place
	default:
		return
	}
	if lr := a.moveData.RevLookup.Find(place.AsRef()); lr.Exact {
		OnAllChildrenBits(a.moveData, lr.Path, func(c MovePathIndex) { state.Gen(c) })
	}
}

// GetTerminatorEdges drops the unwind edge of a Drop of a dead place when
// skipping unreachable unwinds. It sees the state before the drop's own
// effect.
func (a *MaybeInitializedPlaces) GetTerminatorEdges(state *MaybeInitializedPlacesDomain, term *mir.Terminator, _ mir.Location) TerminatorEdges {
	edges := EdgesOf(term)
	if a.skipUnreachableUnwind {
		if d, ok := term.Kind.(*mir.Drop); ok && d.Unwind.Kind == mir.UnwindCleanup && a.IsUnwindDead(d.Place, state) {
			edges = SingleEdge(d.Target)
		}
	}
	return edges
}

// ApplyPrimaryTerminatorEffect applies moves, drops and inits.
func (a *MaybeInitializedPlaces) ApplyPrimaryTerminatorEffect(state *MaybeInitializedPlacesDomain, _ *mir.Terminator, loc mir.Location) {
	DropFlagEffectsForLocation(a.body, a.moveData, loc, func(path MovePathIndex, s DropFlagState) {
		if s == Absent {
			state.Kill(path)
		} else {
			state.Gen(path)
		}
	})
}

// ApplyCallReturnEffect marks the written places initialized.
func (a *MaybeInitializedPlaces) ApplyCallReturnEffect(state *MaybeInitializedPlacesDomain, _ mir.BasicBlock, places CallReturnPlaces) {
	places.ForEach(func(p mir.Place) {
		OnLookupResultBits(a.moveData, a.moveData.RevLookup.Find(p.AsRef()), func(mpi MovePathIndex) { state.Gen(mpi) })
	})
}

// GetSwitchIntData recognizes switches on enum discriminants.
func (a *MaybeInitializedPlaces) GetSwitchIntData(block mir.BasicBlock, targets *mir.SwitchTargets, discr *mir.Operand) any {
	if !preciseEnumDropElaboration {
		return nil
	}
	if d := newMaybePlacesSwitchIntData(a.tcx, a.body, block, targets, discr); d != nil {
		return d
	}
	return nil
}

// ApplySwitchIntEdgeEffect kills the paths of variants that are inactive
// on the edge.
func (a *MaybeInitializedPlaces) ApplySwitchIntEdgeEffect(state *MaybeInitializedPlacesDomain, data any, target SwitchTargetIndex) {
	d := data.(*maybePlacesSwitchIntData)
	var iv inactiveVariants
	switch {
	case !target.Otherwise:
		iv = inactiveVariants{hasActive: true, active: d.variants[target.Index]}
	case a.excludeInactiveInOtherwise:
		iv = inactiveVariants{inactives: d.variants}
	default:
		return
	}
	onAllInactiveVariants(a.moveData, d.enumPlace, &iv, func(mpi MovePathIndex) { state.Kill(mpi) })
}

// MaybeUninitializedPlacesDomain is the state of
// MaybeUninitializedPlaces.
type MaybeUninitializedPlacesDomain = MixedBitSet[MovePathIndex]

// MaybeUninitializedPlaces is the forward analysis of the move paths that
// may be uninitialized at each point (rustc MaybeUninitializedPlaces).
type MaybeUninitializedPlaces struct {
	AnalysisDefaults[*MaybeUninitializedPlacesDomain]
	tcx                          *middle.Ctxt
	body                         *mir.Body
	moveData                     *MoveData
	markInactiveVariantsAsUninit bool
	skipUnreachableUnwind        *DenseBitSet[mir.BasicBlock]
}

// NewMaybeUninitializedPlaces returns the analysis for body with move
// data md.
func NewMaybeUninitializedPlaces(tcx *middle.Ctxt, body *mir.Body, md *MoveData) *MaybeUninitializedPlaces {
	return &MaybeUninitializedPlaces{tcx: tcx, body: body, moveData: md,
		skipUnreachableUnwind: NewDenseBitSet[mir.BasicBlock](body.BasicBlocks.Len())}
}

// MarkInactiveVariantsAsUninit makes the edges of an enum switch mark the
// paths of inactive variants maybe-uninitialized.
func (a *MaybeUninitializedPlaces) MarkInactiveVariantsAsUninit() *MaybeUninitializedPlaces {
	a.markInactiveVariantsAsUninit = true
	return a
}

// SkippingUnreachableUnwind makes the blocks in unreachableUnwind, which
// must end in a Drop with a cleanup unwind, not take their unwind edge.
func (a *MaybeUninitializedPlaces) SkippingUnreachableUnwind(unreachableUnwind *DenseBitSet[mir.BasicBlock]) *MaybeUninitializedPlaces {
	a.skipUnreachableUnwind = unreachableUnwind
	return a
}

// MoveData returns the move data the analysis tracks.
func (a *MaybeUninitializedPlaces) MoveData() *MoveData { return a.moveData }

// IterateToFixpoint runs the analysis.
func (a *MaybeUninitializedPlaces) IterateToFixpoint() *Results[*MaybeUninitializedPlacesDomain] {
	return IterateToFixpoint(a, a.body)
}

// BottomValue is the empty set (all initialized).
func (a *MaybeUninitializedPlaces) BottomValue(*mir.Body) *MaybeUninitializedPlacesDomain {
	return NewMixedBitSet[MovePathIndex](len(a.moveData.MovePaths))
}

// InitializeStartBlock marks everything uninitialized but the arguments.
func (a *MaybeUninitializedPlaces) InitializeStartBlock(_ *mir.Body, state *MaybeUninitializedPlacesDomain) {
	state.InsertAll()
	DropFlagEffectsForFunctionEntry(a.body, a.moveData, func(path MovePathIndex, _ DropFlagState) { state.Remove(path) })
}

// ApplyPrimaryStatementEffect applies moves and inits.
func (a *MaybeUninitializedPlaces) ApplyPrimaryStatementEffect(state *MaybeUninitializedPlacesDomain, _ *mir.Statement, loc mir.Location) {
	DropFlagEffectsForLocation(a.body, a.moveData, loc, func(path MovePathIndex, s DropFlagState) {
		if s == Absent {
			state.Gen(path)
		} else {
			state.Kill(path)
		}
	})
}

// GetTerminatorEdges drops the unwind edge of the blocks given to
// SkippingUnreachableUnwind.
func (a *MaybeUninitializedPlaces) GetTerminatorEdges(_ *MaybeUninitializedPlacesDomain, term *mir.Terminator, loc mir.Location) TerminatorEdges {
	if !a.skipUnreachableUnwind.Contains(loc.Block) {
		return EdgesOf(term)
	}
	d, ok := term.Kind.(*mir.Drop)
	if !ok || d.Unwind.Kind != mir.UnwindCleanup {
		base.Bugf("dataflow: unreachable unwind of %v is not a Drop with cleanup", loc.Block)
	}
	return SingleEdge(d.Target)
}

// ApplyPrimaryTerminatorEffect applies moves, drops and inits.
func (a *MaybeUninitializedPlaces) ApplyPrimaryTerminatorEffect(state *MaybeUninitializedPlacesDomain, _ *mir.Terminator, loc mir.Location) {
	DropFlagEffectsForLocation(a.body, a.moveData, loc, func(path MovePathIndex, s DropFlagState) {
		if s == Absent {
			state.Gen(path)
		} else {
			state.Kill(path)
		}
	})
}

// ApplyCallReturnEffect marks the written places initialized.
func (a *MaybeUninitializedPlaces) ApplyCallReturnEffect(state *MaybeUninitializedPlacesDomain, _ mir.BasicBlock, places CallReturnPlaces) {
	places.ForEach(func(p mir.Place) {
		OnLookupResultBits(a.moveData, a.moveData.RevLookup.Find(p.AsRef()), func(mpi MovePathIndex) { state.Kill(mpi) })
	})
}

// GetSwitchIntData recognizes switches on enum discriminants when marking
// inactive variants.
func (a *MaybeUninitializedPlaces) GetSwitchIntData(block mir.BasicBlock, targets *mir.SwitchTargets, discr *mir.Operand) any {
	if !preciseEnumDropElaboration || !a.markInactiveVariantsAsUninit {
		return nil
	}
	if d := newMaybePlacesSwitchIntData(a.tcx, a.body, block, targets, discr); d != nil {
		return d
	}
	return nil
}

// ApplySwitchIntEdgeEffect marks the paths of inactive variants
// uninitialized.
func (a *MaybeUninitializedPlaces) ApplySwitchIntEdgeEffect(state *MaybeUninitializedPlacesDomain, data any, target SwitchTargetIndex) {
	d := data.(*maybePlacesSwitchIntData)
	iv := inactiveVariants{inactives: d.variants}
	if !target.Otherwise {
		iv = inactiveVariants{hasActive: true, active: d.variants[target.Index]}
	}
	onAllInactiveVariants(a.moveData, d.enumPlace, &iv, func(mpi MovePathIndex) { state.Gen(mpi) })
}

// EverInitializedPlacesDomain is the state of EverInitializedPlaces.
type EverInitializedPlacesDomain = DenseBitSet[mir.Local]

// EverInitializedPlaces is the forward analysis of the locals that may
// have been initialized without an intervening StorageDead (rustc
// EverInitializedPlaces).
type EverInitializedPlaces struct {
	AnalysisDefaults[*EverInitializedPlacesDomain]
	body     *mir.Body
	moveData *MoveData
}

// NewEverInitializedPlaces returns the analysis for body with move data
// md.
func NewEverInitializedPlaces(body *mir.Body, md *MoveData) *EverInitializedPlaces {
	return &EverInitializedPlaces{body: body, moveData: md}
}

// MoveData returns the move data the analysis tracks.
func (a *EverInitializedPlaces) MoveData() *MoveData { return a.moveData }

// IterateToFixpoint runs the analysis.
func (a *EverInitializedPlaces) IterateToFixpoint() *Results[*EverInitializedPlacesDomain] {
	return IterateToFixpoint(a, a.body)
}

// InitReachesLocation reports whether init of local can reach target
// along a path without StorageDead(local), mirroring the transfer
// functions of EverInitializedPlaces.
func InitReachesLocation(body *mir.Body, local mir.Local, init Init, target mir.Location) bool {
	if init.Location.IsArgument {
		return true
	}
	initLoc := init.Location.Location
	var queue []mir.Location
	bd := body.Block(initLoc.Block)
	switch {
	case initLoc.StatementIndex < len(bd.Statements):
		queue = append(queue, initLoc.Successor())
	case init.Kind == InitNonPanicPathOnly:
		edges := EdgesOf(bd.Term())
		if edges.Kind != EdgesAssignOnReturn {
			base.Bugf("dataflow: NonPanicPathOnly init on a terminator without return edges")
		}
		for _, t := range edges.ReturnTargets() {
			queue = append(queue, mir.Location{Block: t})
		}
	default:
		for _, s := range mir.Successors(bd.Term()) {
			queue = append(queue, mir.Location{Block: s})
		}
	}
	visited := NewLocationMap[bool](body)
outer:
	for len(queue) > 0 {
		loc := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if v := visited.At(loc); *v {
			continue
		} else {
			*v = true
		}
		bd := body.Block(loc.Block)
		for i := loc.StatementIndex; i <= len(bd.Statements); i++ {
			if target == (mir.Location{Block: loc.Block, StatementIndex: i}) {
				return true
			}
			if i < len(bd.Statements) && bd.Statements[i].Kind == mir.StmtStorageDead && bd.Statements[i].Local == local {
				continue outer
			}
		}
		for _, s := range mir.Successors(bd.Term()) {
			queue = append(queue, mir.Location{Block: s})
		}
	}
	return false
}

// BottomValue is the empty set.
func (a *EverInitializedPlaces) BottomValue(body *mir.Body) *EverInitializedPlacesDomain {
	return NewDenseBitSet[mir.Local](len(body.LocalDecls))
}

// InitializeStartBlock marks the arguments initialized.
func (a *EverInitializedPlaces) InitializeStartBlock(body *mir.Body, state *EverInitializedPlacesDomain) {
	for arg := mir.Local(1); int(arg) <= body.ArgCount; arg++ {
		state.Insert(arg)
	}
}

// genInitsAt gens the locals initialized at loc (projections ignored)
// whose init kind passes keep.
func (a *EverInitializedPlaces) genInitsAt(state *EverInitializedPlacesDomain, loc mir.Location, keep func(InitKind) bool) {
	md := a.moveData
	for _, ii := range md.InitLocMap.Get(loc) {
		init := &md.Inits[ii]
		if !keep(init.Kind) {
			continue
		}
		if l, ok := md.MovePaths[init.Path].Place.AsLocal(); ok {
			state.Gen(l)
		}
	}
}

func anyInit(InitKind) bool                { return true }
func panicPathInit(k InitKind) bool        { return k != InitNonPanicPathOnly }
func nonPanicPathOnlyInit(k InitKind) bool { return k == InitNonPanicPathOnly }

// ApplyPrimaryStatementEffect gens inits of locals and kills on
// StorageDead, so an immutable variable can be reinitialized in a loop.
func (a *EverInitializedPlaces) ApplyPrimaryStatementEffect(state *EverInitializedPlacesDomain, stmt *mir.Statement, loc mir.Location) {
	a.genInitsAt(state, loc, anyInit)
	if stmt.Kind == mir.StmtStorageDead {
		state.Kill(stmt.Local)
	}
}

// ApplyPrimaryTerminatorEffect gens inits of locals except call
// destinations.
func (a *EverInitializedPlaces) ApplyPrimaryTerminatorEffect(state *EverInitializedPlacesDomain, _ *mir.Terminator, loc mir.Location) {
	a.genInitsAt(state, loc, panicPathInit)
}

// ApplyCallReturnEffect gens call destinations.
func (a *EverInitializedPlaces) ApplyCallReturnEffect(state *EverInitializedPlacesDomain, block mir.BasicBlock, _ CallReturnPlaces) {
	a.genInitsAt(state, a.body.TerminatorLoc(block), nonPanicPathOnlyInit)
}
