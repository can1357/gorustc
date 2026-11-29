package mirxform

// Port of rustc_mir_transform/src/move_elimination.rs.
//
// Move elimination removes copies and moves by unifying places whose
// allocation ranges are disjoint (RFC 3943 local-lifetime semantics): if
// the source and destination of an assignment have the same address the
// assignment is a no-op, and an aggregate field operand already located at
// the destination's field need not be copied. Unlike DestinationPropagation
// it may map a local to a projected place (`_3` to `_1.0.1`, transitively)
// and works on address-observed locals too.
//
// Mappings are chosen by scanning assignments: a `Use` unifies source and
// destination, an aggregate maps each operand local to the destination's
// field. A mapping requires at least one bare local, stable projections
// (no Deref or Index) usable in debuginfo, disjoint allocation ranges
// (dataflow.LivenessMatrix), no packed projection, equal types, and keeps
// arguments and the return place in their roles; locals used where a
// projection cannot be added (Index operands, Deref bases) may only map to
// a bare local. Mappings are applied in one rewrite.
//
// Storage markers no longer describe the merged ranges, so all of them are
// removed and, when lifetime markers are emitted, rebuilt from the
// liveness matrix. Finally assignments whose source and destination now
// overlap are fixed up: self-assignments are deleted, overlapping uses go
// through a temporary, aggregates with aliasing operands are split into
// per-field writes (temporaries first, enum discriminants last), other
// non-scalar rvalues are hoisted into a temporary.
//
// rustc's MoveElimination.{pre,post}-liveness dumps (per-location live
// sets under -Zdump-mir) are not ported: gorustc's dumper has no
// per-location extra data.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passMoveElimination unifies places with disjoint allocation ranges; it
// runs at mir-opt-level 2 with -Zmir-move-elimination.
var passMoveElimination = &pass{name: "MoveElimination", run: moveElimination, policy: func(c *passCtx) bool {
	return c.mirOptLevel >= 2 && c.opts.MirMoveElimination
}}

// livenessMatrix is the allocation-range matrix of dataflow.LivenessMatrix.
type livenessMatrix = dataflow.SparseIntervalMatrix[mir.Local, dataflow.SplitPointIndex]

func moveElimination(tcx *middle.Ctxt, body *mir.Body) {
	points := dataflow.NewDenseLocationMap(body)
	matrix := dataflow.LivenessMatrix(body, points)
	u := &placeUnification{
		tcx:            tcx,
		body:           body,
		matrix:         matrix,
		unprojectable:  findUnprojectableLocals(body),
		rustCallTuples: findRustCallTuples(tcx, body),
		remapped:       make([]mir.Place, len(body.LocalDecls)),
	}
	remapped := u.run()
	mir.WalkBodyMutPreservesCfg(&placeUpdater{remapped: remapped}, body)
	if newPassCtx(tcx, body.Source.DefId()).emitLifetimeMarkers() {
		reconstructStorage(tcx, body, points, matrix)
	}
	applyAliasFixup(tcx, body)
}

// findUnprojectableLocals returns the locals that may only be replaced by
// another bare local: the arguments and return place (fixed roles), Deref
// bases (no projection can go before a leading Deref) and locals used
// outside places, such as Index operands.
func findUnprojectableLocals(body *mir.Body) *dataflow.DenseBitSet[mir.Local] {
	v := &unprojectableLocals{locals: dataflow.NewDenseBitSet[mir.Local](len(body.LocalDecls))}
	for l := 0; l <= body.ArgCount; l++ {
		v.locals.Insert(mir.Local(l))
	}
	mir.WalkBody(v, body)
	return v.locals
}

type unprojectableLocals struct {
	mir.VisitorBase
	locals *dataflow.DenseBitSet[mir.Local]
}

func (v *unprojectableLocals) VisitPlace(place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	if place.IsIndirect() {
		v.locals.Insert(place.Local)
	}
	// Only the locals of projections are visited, not the base.
	elems := place.Projection.Slice()
	for i := len(elems) - 1; i >= 0; i-- {
		v.VisitProjectionElem(mir.PlaceRef{Local: place.Local, Projection: elems[:i:i]}, elems[i], ctx, loc)
	}
}

func (v *unprojectableLocals) VisitLocal(l mir.Local, ctx mir.PlaceContext, _ mir.Location) {
	// Storage markers are removed by the pass.
	if ctx.IsStorageMarker() {
		return
	}
	// A bare local outside a place cannot become a projection.
	v.locals.Insert(l)
}

// findRustCallTuples returns the bare-local tuple operands passed to
// "rust-call" calls. Unifying other locals into fields of such a tuple
// would hide from LLVM that the logical arguments are independent.
func findRustCallTuples(tcx *middle.Ctxt, body *mir.Body) *dataflow.DenseBitSet[mir.Local] {
	tuples := dataflow.NewDenseBitSet[mir.Local](len(body.LocalDecls))
	for _, bd := range body.BasicBlocks.All() {
		var fn *mir.Operand
		var args []mir.Spanned[mir.Operand]
		switch k := bd.Term().Kind.(type) {
		case *mir.Call:
			fn, args = &k.Func, k.Args
		case *mir.TailCall:
			fn, args = &k.Func, k.Args
		default:
			continue
		}
		if calleeAbi(tcx, body, fn) != ty.AbiRustCall {
			continue
		}
		if len(args) == 0 {
			base.Bugf("mirxform: rust-call ABI requires a tuple argument")
		}
		tuple := &args[len(args)-1].Node
		if !tuple.IsPlace() {
			continue
		}
		if l, ok := tuple.Place.AsLocal(); ok {
			tuples.Insert(l)
		}
	}
	return tuples
}

// calleeAbi returns the ABI of the signature of the callee operand fn.
func calleeAbi(tcx *middle.Ctxt, body *mir.Body, fn *mir.Operand) ty.Abi {
	fty := mirutil.OperandTy(tcx, body.LocalDecls, fn)
	switch fty.Kind() {
	case ty.FnDef:
		return tcx.FnSig(fty.DefId()).Abi()
	case ty.FnPtr:
		return fty.FnSig().Abi()
	}
	base.Bugf("mirxform: callee of type %v is not a function", fty)
	return ty.AbiRust
}

// placeUnification chooses the local-to-place mappings.
type placeUnification struct {
	tcx            *middle.Ctxt
	body           *mir.Body
	matrix         *livenessMatrix
	unprojectable  *dataflow.DenseBitSet[mir.Local]
	rustCallTuples *dataflow.DenseBitSet[mir.Local]
	// remapped is, per local, the place replacing it, or a place with
	// Local == mir.NoLocal if none.
	remapped []mir.Place
}

// run scans the assignments and returns every local's final place.
func (u *placeUnification) run() []mir.Place {
	for i := range u.remapped {
		u.remapped[i].Local = mir.NoLocal
	}
	for bi, bd := range u.body.BasicBlocks.All() {
		for si := range bd.Statements {
			s := &bd.Statements[si]
			if s.Kind == mir.StmtAssign {
				u.visitAssign(s.Place, s.Rvalue, mir.Location{Block: mir.BasicBlock(bi), StatementIndex: si})
			}
		}
	}
	// Resolve every mapping transitively to its final place.
	for l := range u.remapped {
		if u.remapped[l].Local != mir.NoLocal {
			u.remapped[l] = u.resolvePlace(u.remapped[l])
		}
	}
	return u.remapped
}

// resolvePlace follows the mappings of place's base local.
func (u *placeUnification) resolvePlace(place mir.Place) mir.Place {
	for {
		np := u.remapped[place.Local]
		if np.Local == mir.NoLocal {
			return place
		}
		place = np.ProjectDeeper(place.Projection.Slice()...)
	}
}

// canUnifyPlaces returns the local to replace and the place to replace it
// with, if a and b can share an address.
func (u *placeUnification) canUnifyPlaces(a, b mir.Place) (mir.Local, mir.Place, bool) {
	a, b = u.resolvePlace(a), u.resolvePlace(b)
	if a.Local == b.Local {
		return 0, mir.Place{}, false
	}
	if u.rustCallTuples.Contains(a.Local) || u.rustCallTuples.Contains(b.Local) {
		return 0, mir.Place{}, false
	}
	al, aBare := a.AsLocal()
	bl, bBare := b.AsLocal()
	var local mir.Local
	var place mir.Place
	switch {
	case !aBare && !bBare:
		return 0, mir.Place{}, false
	case !aBare:
		if u.unprojectable.Contains(bl) {
			return 0, mir.Place{}, false
		}
		local, place = bl, a
	case !bBare:
		if u.unprojectable.Contains(al) {
			return 0, mir.Place{}, false
		}
		local, place = al, b
	default:
		aFixed := u.body.LocalKind(al) != mir.LocalTemp
		bFixed := u.body.LocalKind(bl) != mir.LocalTemp
		switch {
		case aFixed && bFixed:
			return 0, mir.Place{}, false
		case aFixed:
			local, place = bl, a
		default:
			local, place = al, b
		}
	}
	if _, _, packed := mostPackedProjection(u.tcx, u.body.LocalDecls, place); packed {
		return 0, mir.Place{}, false
	}
	if !u.matrix.DisjointRows(local, place.Local) {
		return 0, mir.Place{}, false
	}
	if u.body.LocalDecls[local].Ty != mirutil.PlaceTyOf(u.tcx, u.body.LocalDecls, place).Ty {
		return 0, mir.Place{}, false
	}
	return local, place, true
}

// remapLocal replaces local by place, which takes over its allocation
// range (and its unprojectability).
func (u *placeUnification) remapLocal(local mir.Local, place mir.Place) {
	u.remapped[local] = place
	u.matrix.UnionRows(local, place.Local)
	u.matrix.ClearRow(local)
	if u.unprojectable.Contains(local) {
		u.unprojectable.Insert(place.Local)
	}
}

// fieldProjector projects a place to field idx (of type fieldTy) of the
// aggregate it holds.
type fieldProjector func(place mir.Place, idx int, fieldTy *ty.Ty) mir.Place

// aggregateFieldProjector returns the projector for the fields of an
// aggregate of kind k, or nil if its fields cannot be projected to.
func aggregateFieldProjector(tcx *middle.Ctxt, k *mir.AggregateKind) fieldProjector {
	switch k.Kind {
	case mir.AggArray:
		return func(place mir.Place, idx int, _ *ty.Ty) mir.Place {
			return place.ProjectDeeper(mir.ConstantIndexElem(uint64(idx), uint64(idx)+1, false))
		}
	case mir.AggTuple:
		return func(place mir.Place, idx int, fieldTy *ty.Ty) mir.Place {
			return place.ProjectDeeper(mir.FieldElem(mir.FieldIdx(idx), fieldTy))
		}
	case mir.AggAdt:
		if k.ActiveField != mir.NoField {
			f := k.ActiveField
			return func(place mir.Place, _ int, fieldTy *ty.Ty) mir.Place {
				return place.ProjectDeeper(mir.FieldElem(f, fieldTy))
			}
		}
		def := tcx.AdtDef(k.Def)
		if !canProjectFields(tcx, def) {
			return nil
		}
		if def.IsEnum() {
			v := k.Variant
			return func(place mir.Place, idx int, fieldTy *ty.Ty) mir.Place {
				return place.ProjectDeeper(mir.DowncastElem("", v), mir.FieldElem(mir.FieldIdx(idx), fieldTy))
			}
		}
		return func(place mir.Place, idx int, fieldTy *ty.Ty) mir.Place {
			return place.ProjectDeeper(mir.FieldElem(mir.FieldIdx(idx), fieldTy))
		}
	}
	return nil
}

// canProjectFields reports whether MIR may project into the fields of def:
// not SIMD or scalable vectors, nor DynMetadata (rustc
// AdtDef::can_project_fields).
func canProjectFields(tcx *middle.Ctxt, def *ty.AdtDef) bool {
	return def.Repr.Flags&(ty.ReprSimd|ty.ReprScalable) == 0 && !tcx.IsLangItem(def.Did, middle.LangItemDynMetadata)
}

// checkProjections reports whether place's projections are stable
// wherever the mapped local is used and usable in debuginfo.
func checkProjections(place mir.Place) bool {
	for _, e := range place.Projection.Slice() {
		if !e.IsStableOffset() || !e.CanUseInDebuginfo() {
			return false
		}
	}
	return true
}

func (u *placeUnification) visitAssign(dest mir.Place, rv mir.Rvalue, _ mir.Location) {
	if !checkProjections(dest) {
		return
	}
	switch rv := rv.(type) {
	case *mir.Use:
		if !rv.Operand.IsPlace() || !checkProjections(rv.Operand.Place) {
			return
		}
		if local, place, ok := u.canUnifyPlaces(rv.Operand.Place, dest); ok {
			u.remapLocal(local, place)
		}
	case *mir.Aggregate:
		if project := aggregateFieldProjector(u.tcx, rv.Kind); project != nil {
			u.visitAggregateAssign(dest, project, rv.Operands)
		}
	}
}

// visitAggregateAssign maps each local operand to the destination's field.
// All candidates are checked before any is remapped: once one operand is
// unified with the destination, the others would conflict with the merged
// range, yet they all go to disjoint fields.
func (u *placeUnification) visitAggregateAssign(dest mir.Place, project fieldProjector, operands []mir.Operand) {
	type candidate struct {
		local mir.Local
		place mir.Place
	}
	var candidates []candidate
	for idx := range operands {
		op := &operands[idx]
		if !op.IsPlace() {
			continue
		}
		src, ok := op.Place.AsLocal()
		if !ok {
			continue
		}
		field := project(dest, idx, u.body.LocalDecls[src].Ty)
		if local, place, ok := u.canUnifyPlaces(field, mir.PlaceFromLocal(src)); ok {
			candidates = append(candidates, candidate{local, place})
		}
	}
	for _, c := range candidates {
		// A repeated operand yields several candidates for one local;
		// the first wins.
		if u.remapped[c.local].Local != mir.NoLocal {
			continue
		}
		u.remapLocal(c.local, c.place)
	}
}

// placeUpdater applies the final mappings and removes storage markers.
type placeUpdater struct {
	mir.MutVisitorBase
	remapped []mir.Place
}

func (p *placeUpdater) VisitLocal(l *mir.Local, _ mir.PlaceContext, _ mir.Location) {
	np := p.remapped[*l]
	if np.Local == mir.NoLocal {
		return
	}
	nl, ok := np.AsLocal()
	if !ok {
		base.Bugf("mirxform: MoveElimination mapped bare local %v to projected place", *l)
	}
	*l = nl
}

func (p *placeUpdater) VisitPlace(place *mir.Place, _ mir.PlaceContext, loc mir.Location) {
	if np := p.remapped[place.Local]; np.Local != mir.NoLocal {
		*place = np.ProjectDeeper(place.Projection.Slice()...)
	}
	// Only the locals of projections are visited, not the base.
	elems := place.Projection.Slice()
	var changed []mir.PlaceElem
	for i, e := range elems {
		if ne, ok := p.ProcessProjectionElem(e, loc); ok {
			if changed == nil {
				changed = append([]mir.PlaceElem(nil), elems...)
			}
			changed[i] = ne
		}
	}
	if changed != nil {
		place.Projection = mir.NewProjection(changed...)
	}
}

func (p *placeUpdater) VisitStatement(s *mir.Statement, loc mir.Location) {
	// Storage markers no longer describe merged locals; they are rebuilt
	// for all locals afterwards.
	if s.Kind == mir.StmtStorageLive || s.Kind == mir.StmtStorageDead {
		s.MakeNop()
		return
	}
	mir.SuperStatementMut(p, s, loc)
}

// initializedBeforeUse is the backward analysis answering: from this
// point, is there a path whose first access to a local is a write? A
// StorageLive is needed on an edge into a block where a local is
// maybe-live only if some continuation initializes it before reading it;
// otherwise every continuation reads it uninitialized (already UB) or
// never touches it. Reconstructed StorageDead boundaries are ignored,
// which may add a needless StorageLive but never omit a required one.
type initializedBeforeUse struct {
	dataflow.AnalysisDefaults[*dataflow.DenseBitSet[mir.Local]]
	state  *dataflow.DenseBitSet[mir.Local]
	alloc  dataflow.VisitAllocatedLocalsWith
	places dataflow.VisitPlacesWith
}

func newInitializedBeforeUse() *initializedBeforeUse {
	a := &initializedBeforeUse{}
	a.alloc.F = func(l mir.Local, _ mir.PlaceContext) { a.state.Gen(l) }
	a.places.F = func(place mir.Place, ctx mir.PlaceContext) {
		if dataflow.DefUseForPlace(place, ctx) == dataflow.DefUseUse {
			a.state.Kill(place.Local)
		}
	}
	return a
}

func (*initializedBeforeUse) Direction() dataflow.Direction { return dataflow.Backward }

func (*initializedBeforeUse) BottomValue(body *mir.Body) *dataflow.DenseBitSet[mir.Local] {
	return dataflow.NewDenseBitSet[mir.Local](len(body.LocalDecls))
}

func (*initializedBeforeUse) InitializeStartBlock(*mir.Body, *dataflow.DenseBitSet[mir.Local]) {}

// ApplyPrimaryStatementEffect processes writes before reads (backward).
func (a *initializedBeforeUse) ApplyPrimaryStatementEffect(state *dataflow.DenseBitSet[mir.Local], stmt *mir.Statement, loc mir.Location) {
	a.state = state
	mir.WalkStatement(&a.alloc, stmt, loc)
	mir.WalkStatement(&a.places, stmt, loc)
}

// ApplyPrimaryTerminatorEffect processes writes before reads (backward).
func (a *initializedBeforeUse) ApplyPrimaryTerminatorEffect(state *dataflow.DenseBitSet[mir.Local], term *mir.Terminator, loc mir.Location) {
	a.state = state
	mir.WalkTerminator(&a.alloc, term, loc)
	mir.WalkTerminator(&a.places, term, loc)
}

// blockStartVisitor records the analysis state at the start of each block.
type blockStartVisitor struct {
	dataflow.ResultsVisitorDefaults[*dataflow.DenseBitSet[mir.Local]]
	blockStart []*dataflow.DenseBitSet[mir.Local]
}

func (v *blockStartVisitor) VisitBlockExit(state *dataflow.DenseBitSet[mir.Local], block mir.BasicBlock) {
	v.blockStart[block].CloneFrom(state)
}

// computeInitializedBeforeUse returns the initializedBeforeUse state at
// the start of each block (empty for unreachable blocks).
func computeInitializedBeforeUse(body *mir.Body) []*dataflow.DenseBitSet[mir.Local] {
	results := dataflow.IterateToFixpoint[*dataflow.DenseBitSet[mir.Local]](newInitializedBeforeUse(), body)
	v := &blockStartVisitor{blockStart: make([]*dataflow.DenseBitSet[mir.Local], body.BasicBlocks.Len())}
	for i := range v.blockStart {
		v.blockStart[i] = dataflow.NewDenseBitSet[mir.Local](len(body.LocalDecls))
	}
	dataflow.VisitReachableResults(body, results, v)
	return v.blockStart
}

// edge is a CFG edge.
type edge struct{ pred, succ mir.BasicBlock }

// getOrSplitEdge returns a block on the edge pred -> succ, splitting it
// (once) with a new goto block.
func getOrSplitEdge(patch *mir.MirPatch, body *mir.Body, split map[edge]mir.BasicBlock, pred, succ mir.BasicBlock) mir.BasicBlock {
	if bb, ok := split[edge{pred, succ}]; ok {
		return bb
	}
	si := body.Block(pred).Term().SourceInfo
	bb := patch.NewBlock(mir.BasicBlockData{
		Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Goto{Target: succ}},
		IsCleanup:  body.Block(succ).IsCleanup,
	})
	patch.MutateTerminator(body, pred, func(k mir.TerminatorKind) {
		mir.SuccessorsMut(&mir.Terminator{Kind: k}, func(t *mir.BasicBlock) {
			if *t == succ {
				*t = bb
			}
		})
	})
	split[edge{pred, succ}] = bb
	return bb
}

// rangeBoundary is where a storage statement of a live range goes: at a
// location (before or after it), or on the edges of a block (in its
// predecessors or successors) when the range crosses them.
type rangeBoundary struct {
	edge  bool
	loc   mir.Location
	block mir.BasicBlock
}

// splitRangeByBlock calls f with the boundaries of each per-block piece
// of the live interval [start, last]: the matrix coalesces numerically
// adjacent ranges, which may span blocks.
func splitRangeByBlock(points *dataflow.DenseLocationMap, start, last dataflow.SplitPointIndex, f func(start, end rangeBoundary)) {
	startLoc := points.ToLocation(start.Point())
	endLoc := points.ToLocation(last.Point())
	for b := startLoc.Block; b <= endLoc.Block; b++ {
		// A range starting at the Early half of the first statement came
		// from a predecessor; a write by the first statement starts Late.
		s := rangeBoundary{loc: startLoc}
		if b != startLoc.Block || (startLoc.StatementIndex == 0 && start.Effect() == dataflow.SplitEarly) {
			s = rangeBoundary{edge: true, block: b}
		}
		// A range reaching the terminator ends in the successors where the
		// local is dead on entry.
		e := rangeBoundary{edge: true, block: b}
		if b == endLoc.Block && last.Point() != points.Terminator(b) {
			e = rangeBoundary{loc: endLoc}
		}
		f(s, e)
	}
}

// reconstructStorage rebuilds StorageLive/StorageDead for every temporary
// from its allocation ranges.
func reconstructStorage(_ *middle.Ctxt, body *mir.Body, points *dataflow.DenseLocationMap, matrix *livenessMatrix) {
	ibu := computeInitializedBeforeUse(body)
	patch := mir.NewMirPatch(body)
	split := map[edge]mir.BasicBlock{}
	preds := body.BasicBlocks.Predecessors()
	type storageLive struct {
		loc   mir.Location
		local mir.Local
	}
	var storageLives []storageLive
	var succBuf []mir.BasicBlock

	for li := range body.LocalDecls {
		local := mir.Local(li)
		// Arguments and the return place have no storage statements.
		if body.LocalKind(local) != mir.LocalTemp {
			continue
		}
		row := matrix.Row(local)
		if row == nil || row.IsEmpty() {
			continue
		}

		liveInPreds := func(block mir.BasicBlock) {
			if !ibu[block].Contains(local) {
				// No continuation initializes the local before reading
				// it, so allocating it cannot make such a read valid.
				return
			}
			for _, pred := range preds[block] {
				// Nothing to do in predecessors where the local is live at
				// the terminator.
				term := points.Terminator(pred)
				if row.IntersectsRange(dataflow.NewSplitPointIndex(term, dataflow.SplitEarly), dataflow.NewSplitPointIndex(term, dataflow.SplitLate)) {
					continue
				}
				// On a critical edge the StorageLive goes in a new block,
				// or the local would be live on paths where it is dead.
				var loc mir.Location
				succBuf = mir.AppendSuccessors(succBuf[:0], body.Block(pred).Term())
				if len(succBuf) > 1 {
					loc = mir.Location{Block: getOrSplitEdge(patch, body, split, pred, block)}
				} else {
					loc = body.TerminatorLoc(pred)
				}
				storageLives = append(storageLives, storageLive{loc, local})
			}
		}
		deadInSuccs := func(block mir.BasicBlock) {
			succBuf = mir.AppendSuccessors(succBuf[:0], body.Block(block).Term())
			for _, succ := range succBuf {
				// A redundant StorageDead on a critical edge is harmless:
				// the local is dead in the successor anyway.
				if !row.Contains(dataflow.NewSplitPointIndex(points.EntryPoint(succ), dataflow.SplitEarly)) {
					patch.AddStatement(mir.Location{Block: succ}, mir.Statement{Kind: mir.StmtStorageDead, Local: local})
				}
			}
		}

		row.Intervals(func(start, last dataflow.SplitPointIndex) bool {
			splitRangeByBlock(points, start, last, func(s, e rangeBoundary) {
				if s.edge {
					liveInPreds(s.block)
				} else {
					storageLives = append(storageLives, storageLive{s.loc, local})
				}
				if e.edge {
					deadInSuccs(e.block)
				} else {
					patch.AddStatement(e.loc.Successor(), mir.Statement{Kind: mir.StmtStorageDead, Local: local})
				}
			})
			return true
		})
	}

	// StorageLives are queued after StorageDeads so that, at one location,
	// a StorageDead comes first and causes no false overlap.
	for _, sl := range storageLives {
		patch.AddStatement(sl.loc, mir.Statement{Kind: mir.StmtStorageLive, Local: sl.local})
	}
	patch.Apply(body)
}

// applyAliasFixup rewrites the assignments whose source and destination
// overlap after unification (MIR forbids that for non-scalar types).
func applyAliasFixup(tcx *middle.Ctxt, body *mir.Body) {
	f := &aliasFixup{tcx: tcx, decls: body.LocalDecls, patch: mir.NewMirPatch(body)}
	for bi, bd := range body.BasicBlocks.All() {
		for si := range bd.Statements {
			f.visitStatement(&bd.Statements[si], mir.Location{Block: mir.BasicBlock(bi), StatementIndex: si})
		}
	}
	f.patch.Apply(body)
}

// placesDirectlyAlias reports whether a and b may overlap, ignoring
// aliasing through pointers.
func placesDirectlyAlias(tcx *middle.Ctxt, decls []mir.LocalDecl, a, b mir.Place) bool {
	if a.Local != b.Local || a.IsIndirectFirstProjection() || b.IsIndirectFirstProjection() {
		return false
	}
	ea, eb := a.Projection.Slice(), b.Projection.Slice()
	for i := 0; i < len(ea) && i < len(eb); i++ {
		x, y := ea[i], eb[i]
		if x == y {
			continue
		}
		switch {
		case x.Kind == mir.ProjField && y.Kind == mir.ProjField:
			// Distinct fields overlap only in unions.
			t := mirutil.PlaceRefTyOf(tcx, decls, mir.PlaceRef{Local: a.Local, Projection: ea[:i:i]}).Ty
			return t.Kind() == ty.Adt && t.AdtDef().IsUnion()
		case x.Kind == mir.ProjConstantIndex && y.Kind == mir.ProjConstantIndex && x.FromEnd == y.FromEnd && x.Offset != y.Offset:
			return false
		}
		return true
	}
	// Identical, or one is a prefix of the other.
	return true
}

// aliasFixup queues the fixups of aliasing assignments.
type aliasFixup struct {
	tcx   *middle.Ctxt
	decls []mir.LocalDecl
	patch *mir.MirPatch
}

// isolateRvalue evaluates rv into a new temporary before loc and returns
// the temporary.
func (f *aliasFixup) isolateRvalue(rv mir.Rvalue, si mir.SourceInfo, loc mir.Location) mir.Place {
	temp := f.patch.NewTemp(mirutil.RvalueTy(f.tcx, f.decls, rv), si.Span)
	f.patch.AddStatement(loc, mir.Statement{Kind: mir.StmtStorageLive, Local: temp})
	f.patch.AddAssign(loc, mir.PlaceFromLocal(temp), rv)
	f.patch.AddStatement(loc.Successor(), mir.Statement{Kind: mir.StmtStorageDead, Local: temp})
	return mir.PlaceFromLocal(temp)
}

func (f *aliasFixup) visitStatement(s *mir.Statement, loc mir.Location) {
	if s.Kind != mir.StmtAssign {
		return
	}
	dest := s.Place
	switch rv := s.Rvalue.(type) {
	case *mir.Use:
		if !rv.Operand.IsPlace() {
			return
		}
		src := rv.Operand.Place
		if !placesDirectlyAlias(f.tcx, f.decls, dest, src) {
			return
		}
		if src == dest {
			s.MakeNop()
			return
		}
		temp := f.isolateRvalue(rv, s.SourceInfo, loc)
		s.Rvalue = &mir.Use{Operand: mir.MoveOf(temp), NoRetag: rv.NoRetag}
		return
	case *mir.Aggregate:
		if project := aggregateFieldProjector(f.tcx, rv.Kind); project != nil {
			variant := mir.VariantIdx(0)
			isEnum := false
			if rv.Kind.Kind == mir.AggAdt && rv.Kind.ActiveField == mir.NoField && f.tcx.AdtDef(rv.Kind.Def).IsEnum() {
				variant, isEnum = rv.Kind.Variant, true
			}
			f.visitAggregateAssign(dest, isEnum, variant, project, rv.Operands, s.SourceInfo, loc)
			return
		}
	case *mir.Repeat, *mir.Cast, *mir.CopyForDeref, *mir.WrapUnsafeBinder:
	default:
		// The rest cannot alias, or operate on scalar backend types only.
		return
	}
	// Other rvalues are not split: they go through a temporary if any
	// place they access aliases the destination.
	overlaps := false
	mir.WalkRvalue(&dataflow.VisitPlacesWith{F: func(p mir.Place, _ mir.PlaceContext) {
		if placesDirectlyAlias(f.tcx, f.decls, dest, p) {
			overlaps = true
		}
	}}, s.Rvalue, loc)
	if overlaps {
		temp := f.isolateRvalue(s.Rvalue, s.SourceInfo, loc)
		s.Rvalue = &mir.Use{Operand: mir.MoveOf(temp), NoRetag: true}
	}
}

// visitAggregateAssign splits an aggregate assignment with an operand
// aliasing the destination into per-field assignments, reading aliasing
// sources into temporaries first.
func (f *aliasFixup) visitAggregateAssign(dest mir.Place, isEnum bool, variant mir.VariantIdx, project fieldProjector, operands []mir.Operand, si mir.SourceInfo, loc mir.Location) {
	// Only direct aliases are looked for: the input had no aliasing and
	// unification adds no indirect aliasing. An indirect destination
	// cannot start a lifetime (RFC 3943), so it was never unified with a
	// source. An indirect source may overlap the destination only if a
	// direct source also does, in which case indirect sources are treated
	// as aliasing below.
	hasDirectAlias := false
	for i := range operands {
		if operands[i].IsPlace() && placesDirectlyAlias(f.tcx, f.decls, dest, operands[i].Place) {
			hasDirectAlias = true
			break
		}
	}
	if !hasDirectAlias {
		return
	}

	type assignment struct {
		field mir.Place
		op    mir.Operand
	}
	assignments := make([]assignment, 0, len(operands))
	for idx := range operands {
		op := operands[idx]
		field := project(dest, idx, mirutil.OperandTy(f.tcx, f.decls, &op))
		if op.IsPlace() {
			src := op.Place
			if src == field {
				// Identity assignment.
				continue
			}
			if src.IsIndirectFirstProjection() || placesDirectlyAlias(f.tcx, f.decls, dest, src) {
				op = mir.MoveOf(f.isolateRvalue(&mir.Use{Operand: op, NoRetag: true}, si, loc))
			}
		}
		assignments = append(assignments, assignment{field, op})
	}
	// Fields are written after every aliasing field has been read.
	for _, a := range assignments {
		f.patch.AddAssign(loc, a.field, &mir.Use{Operand: a.op, NoRetag: true})
	}
	f.patch.NopStatement(loc)
	// An enum's discriminant is set after its fields.
	if isEnum {
		f.patch.AddStatement(loc, mir.NewSetDiscriminant(si, dest, variant))
	}
}
