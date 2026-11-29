package typeck

import (
	"slices"
	"sort"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/ty"
)

// Closure capture analysis: a port of rustc_hir_typeck/src/upvar.rs
// without the RFC 2229 migration lint, the capture-analysis debug output,
// closure_kind_origins (diagnostics), closure_fake_reads (borrowck) and
// closure-size profiling.
//
// Each closure's body is walked by the ExprUseVisitor with an
// inferBorrowKind delegate collecting how every upvar place is used; the
// places are then truncated by the safety/optimization rules, minimized
// per root variable, and written to the typeck results, after which the
// closure kind and upvar tuple inference variables are unified.

// placeAncestryRelation relates the paths of two places (rustc
// PlaceAncestryRelation).
type placeAncestryRelation uint8

const (
	placeAncestor placeAncestryRelation = iota
	placeDescendant
	placeSamePlace
	placeDivergent
)

// capturedInfo is one entry of rustc's InferredCaptureInformation: a
// captured place and how it is captured.
type capturedInfo struct {
	place ty.HirPlace
	info  ty.CaptureInfo
}

// closureAnalyze computes the captures and kinds of every closure in body
// and resolves the deferred closure calls (rustc closure_analyze).
func (fcx *FnCtxt) closureAnalyze(body *hir.Body) {
	v := &inferBorrowKindVisitor{fcx: fcx}
	v.Self = v
	v.VisitBody(body)
}

// inferBorrowKindVisitor finds the closures of a body and analyzes them
// innermost first (rustc InferBorrowKindVisitor). Nested bodies are only
// entered explicitly: closures and inline consts.
type inferBorrowKindVisitor struct {
	hir.VisitorBase
	fcx *FnCtxt
}

// VisitExpr analyzes a closure after the closures nested in its body.
func (v *inferBorrowKindVisitor) VisitExpr(e *hir.Expr) {
	if c, ok := e.Kind.(*hir.Closure); ok {
		body := v.fcx.tcx.HirBody(c.Body)
		v.VisitBody(body)
		v.fcx.analyzeClosure(e.HirId, e.Span, c, body)
	}
	hir.WalkExpr(v, e)
}

// VisitInlineConst walks the body of an inline const, which is checked
// with its typeck root.
func (v *inferBorrowKindVisitor) VisitInlineConst(c *hir.ConstBlock) {
	v.VisitBody(v.fcx.tcx.HirBody(c.Body))
}

// analyzeClosure infers the captures of one closure, coroutine or
// coroutine-closure and unifies its kind and upvar types (rustc
// analyze_closure).
func (fcx *FnCtxt) analyzeClosure(closureHirId hir.HirId, span base.Span, closure *hir.Closure, body *hir.Body) {
	tcx := fcx.tcx
	captureClause := closure.CaptureClause

	t := fcx.nodeTy(closureHirId)
	var inferKind bool
	switch t.Kind() {
	case ty.Closure, ty.CoroutineClosure:
		_, known := fcx.infcx.ClosureKind(t)
		inferKind = !known
	case ty.Coroutine:
	case ty.Error:
		return
	default:
		base.Bugf("typeck: type of closure expr %v is not a closure %v at %v", closureHirId, t, span)
	}
	t = fcx.deeplyResolveIgnoringRegions(t)
	closureDefId := t.DefId()
	args := ty.UpvarArgsOf(t)

	if owner := tcx.HirBodyOwnerDefId(body.Id()); owner != closureDefId {
		base.Bugf("typeck: closure body owner %v != %v", owner, closureDefId)
	}

	closureFcx := newFnCtxt(fcx.rootCtxt, tcx.ParamEnv(closureDefId), closureDefId)
	delegate := &inferBorrowKind{fcx: closureFcx, closureDefId: closureDefId}
	newExprUseVisitor(closureFcx, delegate).consumeBody(body)

	coroutineKind := tcx.CoroutineKind(closureDefId)

	// The coroutine of a `move` coroutine-closure must itself move when the
	// coroutine-closure is FnOnce, since AsyncFnOnce bodies cannot borrow
	// from their parent closure.
	if args.Kind == ty.UpvarArgsCoroutine && coroutineKind.Tag == ty.DesugaredCoroutine && coroutineKind.Source == ty.SourceClosure {
		parentDefId := tcx.Parent(closureDefId)
		parentTy := fcx.nodeTy(tcx.LocalDefIdToHirId(parentDefId))
		if _, parent := tcx.HirExpectClosure(parentDefId); parent.CaptureClause == hir.CaptureByValue {
			if k, ok := fcx.infcx.ClosureKind(parentTy); ok && k == ty.ClosureFnOnce {
				captureClause = hir.CaptureByValue
			} else if fcx.coroutineBodyConsumesUpvars(closureDefId, body) {
				captureClause = hir.CaptureByValue
			}
		}
	}

	// The parameters of async fns/closures are moved into the coroutine
	// regardless of how its body uses them.
	if coroutineKind.Tag == ty.DesugaredCoroutine && (coroutineKind.Source == ty.SourceFn || coroutineKind.Source == ty.SourceClosure) {
		block, ok := body.Value.Kind.(*hir.ExprBlock)
		if !ok {
			base.Bugf("typeck: async body of %v is not a block", closureDefId)
		}
		for _, stmt := range block.Block.Stmts {
			let, ok := stmt.Kind.(*hir.LetStmt)
			if !ok || let.Init == nil || let.Source != hir.LocalAsyncFn {
				base.Bugf("typeck: unexpected statement in async body of %v", closureDefId)
			}
			if b, ok := let.Pat.Kind.(*hir.PatBinding); !ok || b.Mode.ByRef.Yes {
				continue
			}
			path, ok := let.Init.Kind.(*hir.ExprPath)
			if !ok {
				base.Bugf("typeck: async fn argument initializer is not a path")
			}
			resolved, ok := path.QPath.(*hir.QPathResolved)
			if !ok || resolved.Path.Res.Kind != hir.ResLocal {
				base.Bugf("typeck: async fn argument initializer is not a local")
			}
			place := closureFcx.placeForRootVariable(closureDefId, resolved.Path.Res.LocalHirId())
			delegate.captureInformation = append(delegate.captureInformation, capturedInfo{place, ty.CaptureInfo{
				CaptureKindExprId: let.Init.HirId,
				PathExprId:        let.Init.HirId,
				CaptureKind:       ty.UpvarCapture{Kind: ty.CaptureByValue},
			}})
		}
	}

	captureInformation, closureKind := fcx.processCollectedCaptureInformation(captureClause, delegate.captureInformation)

	// `move(expr)` locals are captured by value after kind inference, so
	// that capturing them alone does not make the closure FnOnce.
	for _, c := range closure.ExplicitCaptures {
		place := closureFcx.placeForRootVariable(closureDefId, c.VarHirId)
		captureInformation = append(captureInformation, capturedInfo{place, ty.CaptureInfo{
			CaptureKindExprId: closureHirId,
			PathExprId:        closureHirId,
			CaptureKind:       ty.UpvarCapture{Kind: ty.CaptureByValue},
		}})
	}

	fcx.computeMinCaptures(closureDefId, captureInformation, span)

	// Before edition 2021, every mentioned variable is captured whole.
	if !enablePreciseCapture(fcx, span) {
		var infos []capturedInfo
		if upvars := tcx.UpvarsMentioned(closureDefId); upvars != nil {
			for _, varHirId := range upvars.Vars {
				place := closureFcx.placeForRootVariable(closureDefId, varHirId)
				infos = append(infos, capturedInfo{place, ty.CaptureInfo{
					CaptureKindExprId: hir.InvalidHirId,
					PathExprId:        hir.InvalidHirId,
					CaptureKind:       initCaptureKindForPlace(&place, captureClause),
				}})
			}
		}
		fcx.computeMinCaptures(closureDefId, infos, span)
	}

	if inferKind {
		var kindTy *ty.Ty
		switch args.Kind {
		case ty.UpvarArgsClosure:
			kindTy = t.ClosureArgs().KindTy()
		case ty.UpvarArgsCoroutineClosure:
			kindTy = t.CoroutineClosureArgs().KindTy()
		}
		fcx.demandEqtype(span, ty.FromClosureKind(closureKind), kindTy)
	}

	if args.Kind == ty.UpvarArgsCoroutineClosure {
		ccArgs := t.CoroutineClosureArgs()
		if t.HasError() {
			fcx.demandEqtype(span, ccArgs.CoroutineCapturesByRefTy(), ty.Types.Error)
		} else {
			numArgs := ccArgs.CoroutineClosureSig().TupledInputsTy.TupleFields().Len()
			parentCaptures := fcx.results.ClosureMinCapturesFlattened(closureDefId)
			childCaptures := fcx.results.ClosureMinCapturesFlattened(tcx.CoroutineForClosure(closureDefId))
			if len(childCaptures) < numArgs {
				base.Bugf("typeck: coroutine of %v captures fewer places than its arguments", closureDefId)
			}
			var tys []*ty.Ty
			// rustc picks the closure-env region or 'erased for each
			// capture; regions are erased here, so only the capture kind
			// matters.
			ty.AnalyzeCoroutineClosureCaptures(parentCaptures, childCaptures[numArgs:], func(_ int, _ *ty.CapturedPlace, _ int, child *ty.CapturedPlace) {
				tys = append(tys, applyCaptureKindOnCaptureTy(child.Place.Ty(), child.Info.CaptureKind))
			})
			byRef := ty.NewFnPtr(ty.NewFnSig(nil, ty.NewTup(tys...), false, ty.Safe, ty.AbiRust))
			fcx.demandEqtype(span, ccArgs.CoroutineCapturesByRefTy(), byRef)

			if inferKind {
				coroTy := fcx.results.ExprTy(body.Value)
				if coroTy.Kind() != ty.Coroutine {
					base.Bugf("typeck: body of coroutine-closure %v is not a coroutine: %v", closureDefId, coroTy)
				}
				fcx.demandEqtype(span, coroTy.CoroutineArgs().KindTy(), ty.FromCoroutineClosureKind(closureKind))
			}
		}
	}

	finalUpvarTys := fcx.finalUpvarTys(closureDefId)

	if tcx.FeatureEnabled(fcx.bodyDefId.Krate, "unsized_fn_params") {
		for _, c := range fcx.results.ClosureMinCapturesFlattened(closureDefId) {
			if c.Info.CaptureKind.Kind == ty.CaptureByValue {
				fcx.requireTypeIsSized(c.Place.Ty(), capturePathSpan(fcx, c), infer.CauseMisc)
			}
		}
	}

	fcx.demandSuptype(span, args.TupledUpvarsTy(), ty.NewTup(finalUpvarTys...))

	// The closure kind is known now: resolve the calls deferred on it.
	for _, d := range fcx.removeDeferredCallResolutions(closureDefId) {
		d.resolve(newFnCtxt(fcx.rootCtxt, fcx.paramEnv, closureDefId))
	}
}

// capturePathSpan is rustc's CapturedPlace::get_path_span: the span of
// the use that captured the place, else of the root variable.
func capturePathSpan(fcx *FnCtxt, c *ty.CapturedPlace) base.Span {
	if c.Info.PathExprId != hir.InvalidHirId {
		return fcx.tcx.HirSpan(c.Info.PathExprId)
	}
	if c.Info.CaptureKindExprId != hir.InvalidHirId {
		return fcx.tcx.HirSpan(c.Info.CaptureKindExprId)
	}
	return fcx.tcx.HirSpan(c.GetRootVariable())
}

// coroutineBodyConsumesUpvars reports whether the real body of the
// coroutine of a coroutine-closure moves one of its upvars, which forces
// the coroutine-closure to FnOnce (rustc coroutine_body_consumes_upvars).
func (fcx *FnCtxt) coroutineBodyConsumesUpvars(coroutineDefId base.DefId, body *hir.Body) bool {
	block, ok := body.Value.Kind.(*hir.ExprBlock)
	if !ok || block.Label != nil || block.Block.Expr == nil {
		base.Bugf("typeck: unexpected coroutine body shape for %v", coroutineDefId)
	}
	inner, ok := block.Block.Expr.Kind.(*hir.ExprDropTemps)
	if !ok {
		base.Bugf("typeck: coroutine body of %v is not a DropTemps", coroutineDefId)
	}
	coroutineFcx := newFnCtxt(fcx.rootCtxt, fcx.tcx.ParamEnv(coroutineDefId), coroutineDefId)
	delegate := &inferBorrowKind{fcx: coroutineFcx, closureDefId: coroutineDefId}
	newExprUseVisitor(coroutineFcx, delegate).consumeExpr(inner.Expr)
	_, kind := fcx.processCollectedCaptureInformation(hir.CaptureByRef, delegate.captureInformation)
	return kind == ty.ClosureFnOnce
}

// finalUpvarTys returns the type of each upvar field of closure: the
// captured place's type, behind a reference for by-ref captures.
func (fcx *FnCtxt) finalUpvarTys(closure base.DefId) []*ty.Ty {
	caps := fcx.results.ClosureMinCapturesFlattened(closure)
	out := make([]*ty.Ty, len(caps))
	for i, c := range caps {
		out[i] = applyCaptureKindOnCaptureTy(c.Place.Ty(), c.Info.CaptureKind)
	}
	return out
}

// processCollectedCaptureInformation applies the safety and capture-clause
// rules to the collected captures and infers the minimal closure kind
// from them (rustc process_collected_capture_information; the kind
// origin, a diagnostic, is dropped).
func (fcx *FnCtxt) processCollectedCaptureInformation(captureClause hir.CaptureBy, infos []capturedInfo) ([]capturedInfo, ty.ClosureKind) {
	closureKind := ty.ClosureFn
	processed := make([]capturedInfo, 0, len(infos))
	for _, ci := range infos {
		place := clonePlace(&ci.place)
		info := ci.info
		kind := restrictCapturePrecision(&place, info.CaptureKind)
		kind = truncateCaptureForOptimization(&place, kind)

		switch {
		case kind.Kind == ty.CaptureByValue:
			closureKind = ty.ClosureFnOnce
		case kind.Kind == ty.CaptureByRef && (kind.Borrow == ty.BorrowMutable || kind.Borrow == ty.BorrowUniqueImmutable):
			if closureKind == ty.ClosureFn {
				closureKind = ty.ClosureFnMut
			}
		}

		switch captureClause {
		case hir.CaptureByValue:
			kind = adjustForMoveClosure(&place, kind)
		case hir.CaptureByUse:
			kind = adjustForUseClosure(&place, kind)
		default:
			kind = adjustForNonMoveClosure(&place, kind)
		}

		kind = restrictPrecisionForDropTypes(fcx, &place, kind)
		info.CaptureKind = kind
		processed = append(processed, capturedInfo{place, info})
	}
	return processed, closureKind
}

// computeMinCaptures merges the captured places into the minimal set of
// places per root variable stored in the typeck results, updating an
// existing list (rustc compute_min_captures).
func (fcx *FnCtxt) computeMinCaptures(closureDefId base.DefId, infos []capturedInfo, closureSpan base.Span) {
	if len(infos) == 0 {
		return
	}
	results := fcx.results
	rootList := results.ClosureMinCaptures(closureDefId)
	if rootList == nil {
		rootList = &ty.RootVariableMinCaptureList{}
	}

	for _, ci := range infos {
		place := ci.place
		captureInfo := ci.info
		if place.Base.Kind != ty.PlaceUpvar {
			base.Bugf("typeck: expected upvar, found %v", place.Base)
		}
		varHirId := place.Base.Upvar.VarPath.HirId
		varIdent := fcx.tcx.HirIdent(varHirId)

		minCapList, ok := rootList.Get(varHirId)
		if !ok {
			rootList.Set(varHirId, []ty.CapturedPlace{{
				VarIdent: varIdent, Place: place, Info: captureInfo,
				Mutability: fcx.determineCaptureMutability(&place),
			}})
			continue
		}

		// Remove the descendants of place, folding their capture kinds
		// into place's.
		descendantFound := false
		updated := captureInfo
		kept := minCapList[:0]
		for _, possibleDescendant := range minCapList {
			if determinePlaceAncestryRelation(&place, &possibleDescendant.Place) != placeAncestor {
				kept = append(kept, possibleDescendant)
				continue
			}
			descendantFound = true
			desc := possibleDescendant
			desc.Place = clonePlace(&desc.Place)
			backupPathExprId := updated.PathExprId
			truncatePlaceToLenAndUpdateCaptureKind(&desc.Place, &desc.Info.CaptureKind, len(place.Projections))
			updated = determineCaptureInfo(updated, desc.Info)
			updated.PathExprId = backupPathExprId
		}
		minCapList = kept

		ancestorFound := false
		if !descendantFound {
			for i := range minCapList {
				possibleAncestor := &minCapList[i]
				switch determinePlaceAncestryRelation(&place, &possibleAncestor.Place) {
				case placeSamePlace:
					ancestorFound = true
					possibleAncestor.Info = determineCaptureInfo(possibleAncestor.Info, updated)
				case placeDescendant:
					ancestorFound = true
					backupPathExprId := possibleAncestor.Info.PathExprId
					place = clonePlace(&place)
					truncatePlaceToLenAndUpdateCaptureKind(&place, &updated.CaptureKind, len(possibleAncestor.Place.Projections))
					possibleAncestor.Info = determineCaptureInfo(possibleAncestor.Info, updated)
					possibleAncestor.Info.PathExprId = backupPathExprId
				default:
					continue
				}
				break
			}
		}

		if !ancestorFound {
			minCapList = append(minCapList, ty.CapturedPlace{
				VarIdent: varIdent, Place: place, Info: updated,
				Mutability: fcx.determineCaptureMutability(&place),
			})
		}
		rootList.Set(varHirId, minCapList)
	}

	// Sort each variable's captures by field indices so that captured
	// fields are in declaration (= drop) order.
	rootList.Entries(func(v hir.HirId, captures []ty.CapturedPlace) {
		sort.SliceStable(captures, func(a, b int) bool {
			return compareFieldProjections(&captures[a].Place, &captures[b].Place, closureSpan) < 0
		})
	})

	results.SetClosureMinCaptures(closureDefId, rootList)
}

// compareFieldProjections orders two captures of one variable by the
// field indices of their field projections.
func compareFieldProjections(p1, p2 *ty.HirPlace, closureSpan base.Span) int {
	f1 := fieldProjections(p1)
	f2 := fieldProjections(p2)
	for i := range min(len(f1), len(f2)) {
		if f1[i] != f2[i] {
			if f1[i] < f2[i] {
				return -1
			}
			return 1
		}
	}
	base.Bugf("typeck: two identical projections in closure captures at %v", closureSpan)
	return 0
}

// fieldProjections returns the field indices of the field projections of
// p; Index and Subslice projections never reach min captures.
func fieldProjections(p *ty.HirPlace) []int {
	var out []int
	for _, proj := range p.Projections {
		switch proj.Kind.Tag {
		case ty.ProjField:
			out = append(out, proj.Kind.Field)
		case ty.ProjDeref, ty.ProjOpaqueCast, ty.ProjUnwrapUnsafeBinder:
		default:
			base.Bugf("typeck: projection kind %v was unexpected", proj.Kind)
		}
	}
	return out
}

// initCaptureKindForPlace is the capture kind of a whole-variable capture
// before edition 2021: by value for move/use closures unless the place is
// reached through a reference, by immutable reference otherwise.
func initCaptureKindForPlace(place *ty.HirPlace, captureClause hir.CaptureBy) ty.UpvarCapture {
	throughRef := slices.ContainsFunc(place.DerefTys(), (*ty.Ty).IsRef)
	switch {
	case captureClause == hir.CaptureByValue && !throughRef:
		return ty.UpvarCapture{Kind: ty.CaptureByValue}
	case captureClause == hir.CaptureByUse && !throughRef:
		return ty.UpvarCapture{Kind: ty.CaptureByUse}
	}
	return ty.ByRefCapture(ty.BorrowImmutable)
}

// placeForRootVariable is the (normalized) place of upvar varHirId of
// closure.
func (fcx *FnCtxt) placeForRootVariable(closure base.DefId, varHirId hir.HirId) ty.HirPlace {
	place := ty.HirPlace{
		BaseTy: fcx.nodeTy(varHirId),
		Base:   ty.HirPlaceBase{Kind: ty.PlaceUpvar, Upvar: ty.NewUpvarId(varHirId, closure)},
	}
	return fcx.normalizePlace(fcx.tcx.HirSpan(varHirId), &place)
}

// normalizePlace normalizes the base and projection types of a place
// (rustc's normalize of a Place, which folds those types).
func (fcx *FnCtxt) normalizePlace(span base.Span, p *ty.HirPlace) ty.HirPlace {
	out := ty.HirPlace{BaseTy: fcx.normalizeTy(span, p.BaseTy), Base: p.Base}
	if len(p.Projections) > 0 {
		out.Projections = make([]ty.HirProjection, len(p.Projections))
		for i, proj := range p.Projections {
			out.Projections[i] = ty.HirProjection{Ty: fcx.normalizeTy(span, proj.Ty), Kind: proj.Kind}
		}
	}
	return out
}

// determineCaptureMutability says whether a captured place may be
// mutated: the root binding's mutability, overridden by the references
// dereferenced on the way.
func (fcx *FnCtxt) determineCaptureMutability(place *ty.HirPlace) ty.Mutability {
	if place.Base.Kind != ty.PlaceUpvar {
		base.Bugf("typeck: capture of non-upvar %v", place.Base)
	}
	varHirId := place.Base.Upvar.VarPath.HirId
	bm, ok := fcx.results.PatBindingModes().Get(varHirId)
	if !ok {
		base.Bugf("typeck: missing binding mode for %v", varHirId)
	}
	isMutbl := euvMutbl(bm.Mut)
	for _, pointerTy := range place.DerefTys() {
		t := fcx.structurallyResolveType(fcx.tcx.HirSpan(varHirId), pointerTy)
		switch {
		case t.Kind() == ty.Ref && t.Mutbl() == ty.Mut:
			isMutbl = ty.Mut
		case t.Kind() == ty.Ref:
			return ty.Immut
		case t.IsBox():
		default:
			base.Bugf("typeck: deref of unexpected pointer type %v", t)
		}
	}
	return isMutbl
}

// applyCaptureKindOnCaptureTy is the upvar field type of a capture of a
// place of type t (regions erased).
func applyCaptureKindOnCaptureTy(t *ty.Ty, kind ty.UpvarCapture) *ty.Ty {
	if kind.Kind == ty.CaptureByRef {
		return ty.NewRef(t, kind.Borrow.ToMutblLossy())
	}
	return t
}

// inferBorrowKind is the ExprUseVisitor delegate collecting the captures
// of one closure (rustc InferBorrowKind).
type inferBorrowKind struct {
	fcx                *FnCtxt
	closureDefId       base.DefId
	captureInformation []capturedInfo
}

// fakeRead ignores fake reads: rustc only records them for borrowck
// (closure_fake_reads), and they never change the captures.
func (d *inferBorrowKind) fakeRead(*ty.PlaceWithHirId, fakeReadCause, hir.HirId) {}

// upvarPlace returns the normalized place if p is an upvar of the closure.
func (d *inferBorrowKind) upvarPlace(p *ty.PlaceWithHirId, diag hir.HirId) (ty.HirPlace, bool) {
	if p.Place.Base.Kind != ty.PlaceUpvar {
		return ty.HirPlace{}, false
	}
	if p.Place.Base.Upvar.ClosureExprId != d.closureDefId {
		base.Bugf("typeck: upvar of %v reported while analyzing %v", p.Place.Base.Upvar.ClosureExprId, d.closureDefId)
	}
	return d.fcx.normalizePlace(d.fcx.tcx.HirSpan(diag), &p.Place), true
}

func (d *inferBorrowKind) push(place ty.HirPlace, diag hir.HirId, kind ty.UpvarCapture) {
	d.captureInformation = append(d.captureInformation, capturedInfo{place, ty.CaptureInfo{
		CaptureKindExprId: diag, PathExprId: diag, CaptureKind: kind,
	}})
}

// consume records a by-value capture.
func (d *inferBorrowKind) consume(p *ty.PlaceWithHirId, diag hir.HirId) {
	if place, ok := d.upvarPlace(p, diag); ok {
		d.push(place, diag, ty.UpvarCapture{Kind: ty.CaptureByValue})
	}
}

// useCloned records a by-use capture.
func (d *inferBorrowKind) useCloned(p *ty.PlaceWithHirId, diag hir.HirId) {
	if place, ok := d.upvarPlace(p, diag); ok {
		d.push(place, diag, ty.UpvarCapture{Kind: ty.CaptureByUse})
	}
}

// borrow records a by-ref capture, truncated at repr(packed) fields;
// borrows through raw pointers are immutable.
func (d *inferBorrowKind) borrow(p *ty.PlaceWithHirId, diag hir.HirId, bk ty.BorrowKind) {
	place, ok := d.upvarPlace(p, diag)
	if !ok {
		return
	}
	kind := restrictReprPackedFieldRefCapture(&place, ty.ByRefCapture(bk))
	if slices.ContainsFunc(place.DerefTys(), (*ty.Ty).IsUnsafePtr) {
		kind = ty.ByRefCapture(ty.BorrowImmutable)
	}
	d.push(place, diag, kind)
}

// copy is rustc's default: an immutable borrow.
func (d *inferBorrowKind) copy(p *ty.PlaceWithHirId, diag hir.HirId) {
	d.borrow(p, diag, ty.BorrowImmutable)
}

// mutate records a mutable borrow.
func (d *inferBorrowKind) mutate(p *ty.PlaceWithHirId, diag hir.HirId) {
	d.borrow(p, diag, ty.BorrowMutable)
}

// bind is rustc's default: a mutation.
func (d *inferBorrowKind) bind(p *ty.PlaceWithHirId, diag hir.HirId) { d.mutate(p, diag) }

// clonePlace returns a copy of p with its own projection slice, so that
// truncation never aliases another place.
func clonePlace(p *ty.HirPlace) ty.HirPlace {
	out := *p
	out.Projections = slices.Clone(p.Projections)
	return out
}

// restrictReprPackedFieldRefCapture truncates a borrowed place at the
// first field of a repr(packed) struct (RFC 1240).
func restrictReprPackedFieldRefCapture(place *ty.HirPlace, kind ty.UpvarCapture) ty.UpvarCapture {
	for i, p := range place.Projections {
		if p.Kind.Tag != ty.ProjField {
			continue
		}
		if t := place.TyBeforeProjection(i); t.Kind() == ty.Adt && t.AdtDef().Repr.Packed() {
			truncatePlaceToLenAndUpdateCaptureKind(place, &kind, i)
			break
		}
	}
	return kind
}

// restrictPrecisionForDropTypes truncates a by-value capture of a non-Copy
// place before the first projection out of a type implementing Drop.
func restrictPrecisionForDropTypes(fcx *FnCtxt, place *ty.HirPlace, kind ty.UpvarCapture) ty.UpvarCapture {
	if kind.Kind != ty.CaptureByValue || fcxTypeIsCopyModuloRegions(fcx, place.Ty()) {
		return kind
	}
	for i := range place.Projections {
		if t := place.TyBeforeProjection(i); t.Kind() == ty.Adt && fcx.tcx.AdtDestructor(t.AdtDef().Did) != nil {
			truncatePlaceToLenAndUpdateCaptureKind(place, &kind, i)
			break
		}
	}
	return kind
}

// restrictPrecisionForUnsafe truncates a place so that capturing it needs
// no unsafe block: nothing is projected out of raw pointers or unions.
func restrictPrecisionForUnsafe(place *ty.HirPlace, kind ty.UpvarCapture) ty.UpvarCapture {
	if place.BaseTy.IsUnsafePtr() {
		truncatePlaceToLenAndUpdateCaptureKind(place, &kind, 0)
	}
	if place.BaseTy.IsUnion() {
		truncatePlaceToLenAndUpdateCaptureKind(place, &kind, 0)
	}
	for i, proj := range place.Projections {
		if proj.Ty.IsUnsafePtr() || proj.Ty.IsUnion() {
			truncatePlaceToLenAndUpdateCaptureKind(place, &kind, i+1)
			break
		}
	}
	return kind
}

// restrictCapturePrecision applies restrictPrecisionForUnsafe and drops
// Index/Subslice projections (arrays are captured whole).
func restrictCapturePrecision(place *ty.HirPlace, kind ty.UpvarCapture) ty.UpvarCapture {
	kind = restrictPrecisionForUnsafe(place, kind)
	for i, proj := range place.Projections {
		if proj.Kind.Tag == ty.ProjIndex || proj.Kind.Tag == ty.ProjSubslice {
			truncatePlaceToLenAndUpdateCaptureKind(place, &kind, i)
			return kind
		}
	}
	return kind
}

// firstDeref returns the index of the first Deref projection, -1 if none.
func firstDeref(place *ty.HirPlace) int {
	return slices.IndexFunc(place.Projections, func(p ty.HirProjection) bool { return p.Kind.Tag == ty.ProjDeref })
}

// adjustForMoveClosure truncates at the first deref and captures by
// value.
func adjustForMoveClosure(place *ty.HirPlace, kind ty.UpvarCapture) ty.UpvarCapture {
	if idx := firstDeref(place); idx >= 0 {
		truncatePlaceToLenAndUpdateCaptureKind(place, &kind, idx)
	}
	return ty.UpvarCapture{Kind: ty.CaptureByValue}
}

// adjustForUseClosure truncates at the first deref and captures by use.
func adjustForUseClosure(place *ty.HirPlace, kind ty.UpvarCapture) ty.UpvarCapture {
	if idx := firstDeref(place); idx >= 0 {
		truncatePlaceToLenAndUpdateCaptureKind(place, &kind, idx)
	}
	return ty.UpvarCapture{Kind: ty.CaptureByUse}
}

// adjustForNonMoveClosure only moves data owned by the enclosing frame
// (truncating by-value captures at the first deref) and turns by-use
// captures into immutable borrows.
func adjustForNonMoveClosure(place *ty.HirPlace, kind ty.UpvarCapture) ty.UpvarCapture {
	switch kind.Kind {
	case ty.CaptureByValue:
		if idx := firstDeref(place); idx >= 0 {
			truncatePlaceToLenAndUpdateCaptureKind(place, &kind, idx)
		}
	case ty.CaptureByUse:
		kind = ty.ByRefCapture(ty.BorrowImmutable)
	}
	return kind
}

// determineCaptureInfo picks the stronger of two captures of the same
// place, preferring a's ids on ties unless only b has a capture
// expression.
func determineCaptureInfo(a, b ty.CaptureInfo) ty.CaptureInfo {
	cmp, ok := a.CaptureKind.PartialCmp(b.CaptureKind)
	if !ok {
		base.Bugf("typeck: same capture can't be ByUse and ByValue at the same time")
	}
	switch {
	case cmp == 0:
		if a.CaptureKindExprId == hir.InvalidHirId && b.CaptureKindExprId != hir.InvalidHirId {
			return b
		}
		return a
	case cmp > 0:
		return a
	}
	return b
}

// truncatePlaceToLenAndUpdateCaptureKind keeps the first n projections of
// place; a mutable borrow becomes unique-immutable if a deref of `&mut`
// was cut off.
func truncatePlaceToLenAndUpdateCaptureKind(place *ty.HirPlace, kind *ty.UpvarCapture, n int) {
	if kind.Kind == ty.CaptureByRef && kind.Borrow == ty.BorrowMutable {
		for i := n; i < len(place.Projections); i++ {
			if place.Projections[i].Kind.Tag != ty.ProjDeref {
				continue
			}
			if t := place.TyBeforeProjection(i); t.Kind() == ty.Ref && t.Mutbl() == ty.Mut {
				*kind = ty.ByRefCapture(ty.BorrowUniqueImmutable)
				break
			}
		}
	}
	place.Projections = place.Projections[:n:n]
}

// determinePlaceAncestryRelation relates place a to place b.
func determinePlaceAncestryRelation(a, b *ty.HirPlace) placeAncestryRelation {
	if a.Base != b.Base {
		return placeDivergent
	}
	n := min(len(a.Projections), len(b.Projections))
	for i := range n {
		if a.Projections[i].Kind != b.Projections[i].Kind {
			return placeDivergent
		}
	}
	switch {
	case len(b.Projections) > len(a.Projections):
		return placeAncestor
	case len(b.Projections) == len(a.Projections):
		return placeSamePlace
	}
	return placeDescendant
}

// truncateCaptureForOptimization drops the projections after the
// rightmost deref when it dereferences a shared reference: such data is
// only ever read, so capturing the reference is equivalent and smaller.
func truncateCaptureForOptimization(place *ty.HirPlace, kind ty.UpvarCapture) ty.UpvarCapture {
	idx := -1
	for i := len(place.Projections) - 1; i >= 0; i-- {
		if place.Projections[i].Kind.Tag == ty.ProjDeref {
			idx = i
			break
		}
	}
	if idx >= 0 {
		if t := place.TyBeforeProjection(idx); t.Kind() == ty.Ref && t.Mutbl() == ty.Immut {
			truncatePlaceToLenAndUpdateCaptureKind(place, &kind, idx+1)
		}
	}
	return kind
}

// enablePreciseCapture reports whether the closure at span uses RFC 2229
// disjoint captures (edition 2021+ of the closure's span).
func enablePreciseCapture(fcx *FnCtxt, span base.Span) bool {
	return fcx.spanEdition(span) >= base.Edition2021
}
