package coroutine

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// selfArg is the coroutine argument and ctxArg the resume argument of a
// coroutine body.
const (
	selfArg mir.Local = 1
	ctxArg  mir.Local = 2
)

type localSet = dataflow.DenseBitSet[mir.Local]

// livenessInfo is the result of locals_live_across_suspend_points (rustc
// LivenessInfo).
type livenessInfo struct {
	// savedLocals are the locals live across any suspension point.
	savedLocals savedLocals
	// liveLocalsAtSuspensionPoints are, per Yield in block order, the
	// saved locals live across it.
	liveLocalsAtSuspensionPoints []*dataflow.DenseBitSet[mir.CoroutineSavedLocal]
	// sourceInfoAtSuspensionPoints parallels liveLocalsAtSuspensionPoints.
	sourceInfoAtSuspensionPoints []mir.SourceInfo
	// storageConflicts says, for each saved local, which other saved
	// locals are storage-live at the same time.
	storageConflicts *mir.BitMatrix
	// storageLiveness holds, for each block ending in a Yield, the locals
	// whose storage is live across it; nil for other blocks.
	storageLiveness []*localSet
}

// locals_live_across_suspend_points computes which locals must be stored in
// the coroutine state: a local is saved if it is live across a suspension
// point (used afterwards, or for immovable coroutines borrowed before) and
// its storage is required there.
func localsLiveAcrossSuspendPoints(body *mir.Body, alwaysLive *localSet, movable bool) *livenessInfo {
	storageLive := dataflow.NewMaybeStorageLive(alwaysLive).IterateToFixpoint(body).Cursor(body)
	borrowed := (&dataflow.MaybeBorrowedLocals{}).IterateToFixpoint(body)
	requiresStorage := dataflow.NewMaybeRequiresStorage(body, borrowed).IterateToFixpoint(body)
	requiresStorageCursor := requiresStorage.Cursor(body)
	liveness := (&dataflow.MaybeLiveLocals{}).IterateToFixpoint(body).Cursor(body)
	borrowedCursor := borrowed.Cursor(body)

	nLocals := len(body.LocalDecls)
	info := &livenessInfo{storageLiveness: make([]*localSet, body.BasicBlocks.Len())}
	var liveAtSuspension []*localSet
	liveAtAny := dataflow.NewDenseBitSet[mir.Local](nLocals)
	for i, bd := range body.BasicBlocks.All() {
		if _, ok := bd.Term().Kind.(*mir.Yield); !ok {
			continue
		}
		block := mir.BasicBlock(i)
		loc := mir.Location{Block: block, StatementIndex: len(bd.Statements)}

		liveness.SeekToBlockEnd(block)
		live := liveness.Get().Clone()
		if !movable {
			// Borrows of immovable coroutines may live across suspension
			// points: every local borrowed before this point is live until
			// its StorageDead.
			borrowedCursor.SeekBeforePrimaryEffect(loc)
			live.Union(borrowedCursor.Get())
		}

		storageLive.SeekBeforePrimaryEffect(loc)
		info.storageLiveness[block] = storageLive.Get().Clone()

		requiresStorageCursor.SeekBeforePrimaryEffect(loc)
		live.Intersect(requiresStorageCursor.Get())

		// The coroutine argument is never saved.
		live.Remove(selfArg)

		liveAtAny.Union(live)
		liveAtSuspension = append(liveAtSuspension, live)
		info.sourceInfoAtSuspensionPoints = append(info.sourceInfoAtSuspensionPoints, bd.Term().SourceInfo)
	}
	info.savedLocals = newSavedLocals(liveAtAny)
	for _, live := range liveAtSuspension {
		info.liveLocalsAtSuspensionPoints = append(info.liveLocalsAtSuspensionPoints, info.savedLocals.renumberBitset(live))
	}
	info.storageConflicts = computeStorageConflicts(body, &info.savedLocals, alwaysLive.Clone(), requiresStorage)
	return info
}

// savedLocals is the set of locals saved across suspension points (rustc
// CoroutineSavedLocals); CoroutineSavedLocal i is the i-th local of the
// set.
type savedLocals struct {
	set *localSet
	// locals lists the set in increasing order (saved local -> local).
	locals []mir.Local
	// index maps a local to its saved local, or -1.
	index []int32
}

func newSavedLocals(set *localSet) savedLocals {
	s := savedLocals{set: set, index: make([]int32, set.DomainSize())}
	for i := range s.index {
		s.index[i] = -1
	}
	for l := range set.All() {
		s.index[l] = int32(len(s.locals))
		s.locals = append(s.locals, l)
	}
	return s
}

// count returns the number of saved locals.
func (s *savedLocals) count() int { return len(s.locals) }

// get returns the saved local of l, if l is saved.
func (s *savedLocals) get(l mir.Local) (mir.CoroutineSavedLocal, bool) {
	if int(l) >= len(s.index) || s.index[l] < 0 {
		return 0, false
	}
	return mir.CoroutineSavedLocal(s.index[l]), true
}

// renumberBitset maps a set of saved locals (as Locals) to the equivalent
// set of CoroutineSavedLocals.
func (s *savedLocals) renumberBitset(in *localSet) *dataflow.DenseBitSet[mir.CoroutineSavedLocal] {
	if !s.set.Superset(in) {
		base.Bugf("coroutine: saved locals are not a superset of a suspension point's live locals")
	}
	out := dataflow.NewDenseBitSet[mir.CoroutineSavedLocal](s.count())
	for i, l := range s.locals {
		if in.Contains(l) {
			out.Insert(mir.CoroutineSavedLocal(i))
		}
	}
	return out
}

// computeStorageConflicts finds, for every saved local, the saved locals
// that may be storage-live at the same time; the layout must not overlap
// them (rustc compute_storage_conflicts).
func computeStorageConflicts(body *mir.Body, saved *savedLocals, alwaysLive *localSet, requiresStorage *dataflow.Results[*localSet]) *mir.BitMatrix {
	n := len(body.LocalDecls)
	if saved.set.DomainSize() != n {
		base.Bugf("coroutine: saved locals domain %d != %d locals", saved.set.DomainSize(), n)
	}
	// Locals that are always live and saved are not eligible for overlap.
	ineligible := alwaysLive
	ineligible.Intersect(saved.set)

	v := &storageConflictVisitor{
		saved:          saved.set,
		localConflicts: make([]*localSet, n),
		eligible:       dataflow.NewDenseBitSet[mir.Local](n),
		lastRecorded:   dataflow.NewDenseBitSet[mir.Local](n),
	}
	for i := range v.localConflicts {
		v.localConflicts[i] = ineligible.Clone()
	}
	// Unreachable blocks and blocks ending in Unreachable never complete:
	// conflicts within them are spurious.
	var blocks []mir.BasicBlock
	for _, bb := range mir.Preorder(&body.BasicBlocks) {
		if _, ok := body.Block(bb).Term().Kind.(*mir.Unreachable); !ok {
			blocks = append(blocks, bb)
		}
	}
	dataflow.VisitResults(body, blocks, requiresStorage, v)

	// Compress the matrix to the saved locals.
	m := saved.count()
	conflicts := mir.NewBitMatrix(m, m)
	for a, la := range saved.locals {
		if ineligible.Contains(la) {
			for b := range m {
				conflicts.Insert(a, b)
			}
			continue
		}
		row := v.localConflicts[la]
		for b, lb := range saved.locals {
			if row.Contains(lb) {
				conflicts.Insert(a, b)
			}
		}
	}
	return conflicts
}

// storageConflictVisitor records the saved locals that are storage-live
// together after the early effect of every statement and terminator
// (rustc StorageConflictVisitor).
type storageConflictVisitor struct {
	dataflow.ResultsVisitorDefaults[*localSet]
	saved          *localSet
	localConflicts []*localSet
	eligible       *localSet
	// lastRecorded is the last live set whose conflicts were recorded: a
	// subset of it adds nothing.
	lastRecorded *localSet
}

func (v *storageConflictVisitor) VisitAfterEarlyStatementEffect(state *localSet, _ *mir.Statement, _ mir.Location) {
	v.applyState(state)
}

func (v *storageConflictVisitor) VisitAfterEarlyTerminatorEffect(state *localSet, _ *mir.Terminator, _ mir.Location) {
	v.applyState(state)
}

func (v *storageConflictVisitor) applyState(state *localSet) {
	v.eligible.CloneFrom(state)
	v.eligible.Intersect(v.saved)
	if v.lastRecorded.Superset(v.eligible) {
		return
	}
	for l := range v.eligible.All() {
		v.localConflicts[l].Union(v.eligible)
	}
	v.lastRecorded, v.eligible = v.eligible, v.lastRecorded
}

// remapEntry is where a saved local lives in the coroutine state: field
// Field of variant Variant, of type Ty.
type remapEntry struct {
	ok      bool
	ty      *ty.Ty
	variant mir.VariantIdx
	field   mir.FieldIdx
}

// computeLayout builds the coroutine layout from the liveness info and
// maps every saved local to its field (rustc compute_layout). It also
// returns the storage liveness at each suspension point.
func computeLayout(info *livenessInfo, body *mir.Body) ([]remapEntry, *mir.CoroutineLayout, []*localSet) {
	saved := &info.savedLocals
	tys := make([]mir.CoroutineSavedTy, saved.count())
	for i, l := range saved.locals {
		d := &body.LocalDecls[l]
		// References to non-thread-local statics can be recreated by
		// another access to the static: they do not count for auto
		// traits.
		ignore := d.Info.Kind == mir.LocalStaticRef && !d.Info.IsThreadLocal
		tys[i] = mir.CoroutineSavedTy{Ty: d.Ty, SourceInfo: d.SourceInfo, IgnoreForTraits: ignore}
	}

	// The reserved variants are empty; their source infos are the start
	// (Unresumed) and end (Returned, Poisoned) of the body.
	bodySpan := body.SourceScopes[mir.OutermostSourceScope].Span
	lo := base.Span{Lo: bodySpan.Lo, Hi: bodySpan.Lo, Ctxt: bodySpan.Ctxt}
	hi := base.Span{Lo: bodySpan.Hi, Hi: bodySpan.Hi, Ctxt: bodySpan.Ctxt}
	nPoints := len(info.liveLocalsAtSuspensionPoints)
	variantSourceInfo := make([]mir.SourceInfo, 0, mir.CoroutineReservedVariants+nPoints)
	variantSourceInfo = append(variantSourceInfo, mir.OutermostSourceInfo(lo), mir.OutermostSourceInfo(hi), mir.OutermostSourceInfo(hi))

	variantFields := make([][]mir.CoroutineSavedLocal, mir.CoroutineReservedVariants+nPoints)
	remap := make([]remapEntry, saved.set.DomainSize())
	for p, live := range info.liveLocalsAtSuspensionPoints {
		variant := mir.VariantIdx(mir.CoroutineReservedVariants + p)
		var fields []mir.CoroutineSavedLocal
		for s := range live.All() {
			fields = append(fields, s)
		}
		variantFields[variant] = fields
		for idx, s := range fields {
			// A local in several variants is accessed through the first:
			// fields do not move inside coroutines.
			remap[saved.locals[s]] = remapEntry{ok: true, ty: tys[s].Ty, variant: variant, field: mir.FieldIdx(idx)}
		}
		variantSourceInfo = append(variantSourceInfo, info.sourceInfoAtSuspensionPoints[p])
	}

	for i := range body.VarDebugInfo {
		v := &body.VarDebugInfo[i]
		if v.Const != nil {
			continue
		}
		l, ok := v.Place.AsLocal()
		if !ok || int(l) >= len(remap) || !remap[l].ok {
			continue
		}
		s := variantFields[remap[l].variant][remap[l].field]
		if tys[s].DebuginfoName == "" {
			tys[s].DebuginfoName = v.Name
		}
	}

	layout := &mir.CoroutineLayout{
		FieldTys:          tys,
		VariantFields:     variantFields,
		VariantSourceInfo: variantSourceInfo,
		StorageConflicts:  info.storageConflicts,
	}
	return remap, layout, info.storageLiveness
}

// mirCoroutineWitnesses is rustc's mir_coroutine_witnesses: the layout of
// the locals a coroutine keeps across suspension points, computed on the
// promoted (pre-drop-elaboration) body; nil for non-coroutines.
func mirCoroutineWitnesses(tcx *middle.Ctxt, def base.DefId) *mir.CoroutineLayout {
	if !tcx.IsCoroutine(def) {
		return nil
	}
	body := tcx.MirPromoted(def).Body.Borrow()
	coroutineTy := body.LocalDecls[selfArg].Ty
	var movable bool
	switch coroutineTy.Kind() {
	case ty.Coroutine:
		movable = tcx.CoroutineMovability(coroutineTy.DefId()) == ty.Movable
	case ty.Error:
		return nil
	default:
		base.Bugf("coroutine: unexpected coroutine type %v", coroutineTy)
	}
	info := localsLiveAcrossSuspendPoints(body, dataflow.AlwaysStorageLiveLocals(body), movable)
	_, layout, _ := computeLayout(info, body)
	return layout
}
