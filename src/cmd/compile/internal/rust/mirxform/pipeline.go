package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Dumper receives MIR at the points rustc's `-Zdump-mir` writes it: before
// and after every pass (disambiguator "before"/"after", pass named as in
// rustc's dump file names) and after every phase change (pass = the new
// phase's name, disambiguator "after"). Bodies passed to it must not be
// retained or modified.
type Dumper func(pass, disambiguator string, body *mir.Body)

// pipeline runs pass lists on bodies (rustc pass_manager::run_passes). It
// is a plain value: providers use one without a dumper; DumpPipeline uses
// one with.
type pipeline struct {
	tcx  *middle.Ctxt
	dump Dumper
}

// noPhaseChange is the phase argument of runPasses that keeps the phase.
const noPhaseChange = mir.MirPhase(0xff)

// runPasses runs the passes that should run for body (rustc
// run_passes: required passes, and optional ones per their policy and
// -Zmir-enable-passes), then moves it to phase (unless noPhaseChange).
func (p *pipeline) runPasses(body *mir.Body, passes []*pass, phase mir.MirPhase) {
	ctx := newPassCtx(p.tcx, body.Source.DefId())
	for _, ps := range passes {
		if !ctx.shouldRun(ps) {
			continue
		}
		if p.dump != nil {
			p.dump(ps.name, "before", body)
		}
		ps.run(p.tcx, body)
		if p.dump != nil {
			p.dump(ps.name, "after", body)
		}
		if validateMIR {
			validateBody(p.tcx, body, "after pass "+ps.name)
		}
	}
	if phase == noPhaseChange {
		return
	}
	if body.Phase >= phase {
		base.Bugf("mirxform: invalid MIR phase transition from %s to %s", body.Phase.Name(), phase.Name())
	}
	body.Phase = phase
	p.dumpPhase(body)
	if validateMIR {
		validateBody(p.tcx, body, "after phase change to "+phase.Name())
	}
}

func (p *pipeline) dumpPhase(body *mir.Body) {
	if p.dump != nil {
		p.dump(body.Phase.Name(), "after", body)
	}
}

// passStateTransform is where rustc's coroutine state machine transform
// (coroutine.rs StateTransform) runs: it calls the hook registered by
// package coroutine, and rejects coroutine bodies when none is registered.
var passStateTransform = &pass{name: "StateTransform", run: func(tcx *middle.Ctxt, body *mir.Body) {
	if body.Coroutine == nil {
		return
	}
	h := coroutineHooks.Load()
	if h == nil || h.StateTransform == nil {
		base.Unsupportedf(body.Span, "coroutine transform (StateTransform) of %s %s is not available", body.Coroutine.CoroutineKind, tcx.DefPathStr(body.Source.DefId()))
	}
	h.StateTransform(tcx, body)
}}

// mirBuiltPasses are rustc's mir_built pass list (minus lints); gorustc's
// mir_built provider returns the bare built body, so they run first in
// mir_promoted.
var mirBuiltPasses = []*pass{passLintAndRemoveUninhabited, passSimplifyCfgInitial}

// analysisCleanupPasses are rustc's run_analysis_cleanup_passes.
var analysisCleanupPasses = []*pass{
	passImpossibleClauses,
	passCleanupPostBorrowck,
	passRemoveNoopLandingPads,
	passSimplifyCfgPostAnalysis,
	passDerefer,
}

// runtimeLoweringPasses are rustc's run_runtime_lowering_passes. Subtyper
// is omitted: with erased lifetimes subtyping is type equality, so it never
// inserts a projection.
var runtimeLoweringPasses = []*pass{
	passCriticalCallEdges,
	passPostAnalysisNormalize,
	passElaborateDrops,
	passAbortUnwindingCalls,
	passAddMovesForPackedDrops,
	passEraseDerefTemps,
	passElaborateBoxDerefs,
	passStateTransform,
}

// runtimeCleanupPasses are rustc's run_runtime_cleanup_passes
// (RemovePlaceMention has nothing to remove in this MIR).
var runtimeCleanupPasses = []*pass{
	passLowerIntrinsics,
	passSimplifyCfgPreOptimizations,
}

// optimizationPasses are rustc's run_optimization_passes, each with its
// rustc policy; `withMinOptLevel(1, ..)` is rustc's `o1(..)`.
var optimizationPasses = []*pass{
	// Add some UB checks before any UB gets optimized away.
	passCheckAlignment,
	passCheckNull,
	passCheckEnums,
	// Before inlining: trim down MIR with passes to reduce inlining work.
	passLowerSliceLenCalls,
	passInstSimplifyBeforeInline,
	passForceInline,
	passInline,
	// Inlining may have introduced a lot of redundant code and a large
	// move pattern: shrink the generated MIR.
	passRemoveStorageMarkers,
	passRemoveZsts,
	passRemoveUnneededDrops,
	// Type instantiation may create uninhabited enums.
	passUnreachableEnumBranching,
	passUnreachablePropagation,
	withMinOptLevel(1, passSimplifyCfgAfterUnreachableEnumBranching),
	passMultipleReturnTerminators,
	passInstSimplifyAfterSimplifyCfg,
	withMinOptLevel(1, passSimplifyConstConditionAfterInstSimplify),
	passReferencePropagation,
	passScalarReplacementOfAggregates,
	passSimplifyLocalsBeforeConstProp,
	passDeadStoreEliminationInitial,
	passGVN,
	passSimplifyLocalsAfterValueNumbering,
	passSsaRangePropagation,
	passMatchBranchSimplification,
	passDataflowConstProp,
	passSingleUseConsts,
	withMinOptLevel(1, passSimplifyConstConditionAfterConstProp),
	passJumpThreading,
	passEarlyOtherwiseBranch,
	passSimplifyComparisonIntegral,
	withMinOptLevel(1, passSimplifyConstConditionFinal),
	withMinOptLevel(1, passRemoveNoopLandingPads),
	withMinOptLevel(1, passSimplifyCfgFinal),
	// After the last SimplifyCfg: it wants one-block functions.
	passStripDebugInfo,
	passCopyProp,
	passDeadStoreEliminationFinal,
	passDestinationPropagation,
	passTailCopyToMove,
	passMoveElimination,
	passSimplifyLocalsFinal,
	passMultipleReturnTerminators,
	passCriticalCallEdges,
	// Cleanup for human readability, off by default.
	passReorderBasicBlocks,
	passReorderLocals,
}

// runAnalysisToRuntimePasses takes a body (or promoted) in phase
// AnalysisInitial to RuntimePostCleanup (rustc
// run_analysis_to_runtime_passes). rustc's early RemoveUninitDrops run for
// `const_precise_live_drops` only feeds a const-checking lint and is
// skipped.
func (p *pipeline) runAnalysisToRuntimePasses(body *mir.Body) {
	if body.Phase != mir.PhaseAnalysisInitial {
		base.Bugf("mirxform: run_analysis_to_runtime_passes on a body in phase %s", body.Phase.Name())
	}
	p.runPasses(body, analysisCleanupPasses, mir.PhaseAnalysisPostCleanup)
	p.runPasses(body, runtimeLoweringPasses, mir.PhaseRuntimeInitial)
	p.runPasses(body, runtimeCleanupPasses, mir.PhaseRuntimePostCleanup)
	for i := range body.LocalDecls {
		body.LocalDecls[i].Info = mir.LocalInfo{}
	}
}

// runOptimizationPasses takes a body from RuntimePostCleanup to
// RuntimeOptimized (rustc run_optimization_passes).
func (p *pipeline) runOptimizationPasses(body *mir.Body) {
	p.runPasses(body, optimizationPasses, mir.PhaseRuntimeOptimized)
}

// mirPromoted computes rustc's mir_promoted from the built body of def:
// the mir_built passes, required consts, promotion and SimplifyCfg, ending
// in AnalysisInitial.
func (p *pipeline) mirPromoted(def base.DefId) *mir.WithPromoted {
	tcx := p.tcx
	body := tcx.MirBuilt(def).Borrow().Clone()
	p.dumpPhase(body)
	if validateMIR {
		validateBody(tcx, body, "after MIR building")
	}
	p.runPasses(body, mirBuiltPasses, noPhaseChange)
	computeRequiredConsts(body)
	var promoted []*mir.Body
	promote := &pass{name: "PromoteTemps", run: func(tcx *middle.Ctxt, b *mir.Body) { promoted = promoteTemps(tcx, b) }}
	p.runPasses(body, []*pass{promote, passSimplifyCfgPromoteConsts}, mir.PhaseAnalysisInitial)
	return &mir.WithPromoted{Body: mir.NewSteal(body), Promoted: mir.NewSteal(&promoted)}
}

// mirDropsElaborated computes rustc's
// mir_drops_elaborated_and_const_checked.
func (p *pipeline) mirDropsElaborated(def base.DefId) *mir.Body {
	body := p.tcx.MirPromoted(def).Body.Borrow().Clone()
	p.runAnalysisToRuntimePasses(body)
	return body
}

// mirForCtfe computes rustc's mir_for_ctfe (inner_mir_for_ctfe).
func (p *pipeline) mirForCtfe(def base.DefId) *mir.Body {
	if p.tcx.IsCtor(def) {
		return p.adtCtor(def)
	}
	body := p.tcx.MirDropsElaboratedAndConstChecked(def).Borrow().Clone()
	p.ctfeFromElaborated(def, body)
	return body
}

// ctfeFromElaborated turns def's drop-elaborated body into its const-eval
// body in place.
func (p *pipeline) ctfeFromElaborated(def base.DefId, body *mir.Body) {
	tcx := p.tcx
	remapMirForConstEvalSelect(tcx, body, true)
	passes := []*pass{passCtfeLimit}
	switch tcx.DefKind(def) {
	case base.DefFn, base.DefAssocFn:
		if tcx.IsComptime(def) {
			// Comptime fns have no optimized MIR, which is where mentioned
			// items are normally recorded.
			passes = append(passes, passMentionedItems)
		}
	}
	p.runPasses(body, passes, noPhaseChange)
}

// optimizedMir computes rustc's optimized_mir.
func (p *pipeline) optimizedMir(def base.DefId) *mir.Body {
	tcx := p.tcx
	if tcx.IsCtor(def) {
		return tcx.MirForCtfe(def)
	}
	if cc, ok := tcx.HirBodyConstContext(def); ok && cc != hir.ConstContextConstFn {
		base.Bugf("mirxform: optimized_mir of constant %v", def)
	}
	body := tcx.MirDropsElaboratedAndConstChecked(def).Borrow().Clone()
	p.optimizeElaborated(body)
	return body
}

// optimizeElaborated turns a drop-elaborated runtime body into its
// optimized MIR in place (rustc inner_optimized_mir).
func (p *pipeline) optimizeElaborated(body *mir.Body) {
	tcx := p.tcx
	remapMirForConstEvalSelect(tcx, body, false)
	// Record mentioned items before anything is optimized away, so the set
	// of collected items does not depend on optimizations.
	passMentionedItems.run(tcx, body)
	start := body.Block(mir.StartBlock)
	if _, ok := start.Term().Kind.(*mir.Unreachable); ok && len(start.Statements) == 0 {
		return
	}
	p.runOptimizationPasses(body)
}

// promotedMir computes rustc's promoted_mir.
func (p *pipeline) promotedMir(def base.DefId) []*mir.Body {
	tcx := p.tcx
	if tcx.IsCtor(def) {
		return nil
	}
	src := *tcx.MirPromoted(def).Promoted.Borrow()
	out := make([]*mir.Body, len(src))
	for i, b := range src {
		b = b.Clone()
		p.runAnalysisToRuntimePasses(b)
		out[i] = b
	}
	return out
}

// adtCtor builds a tuple constructor's body (rustc build_adt_ctor, which
// already produces RuntimeOptimized MIR).
func (p *pipeline) adtCtor(def base.DefId) *mir.Body {
	body := buildAdtCtor(p.tcx, def)
	p.dumpPhase(body)
	return body
}

// makeShimPasses is the pass list rustc's make_shim runs on shim bodies.
var makeShimPasses = []*pass{
	passMentionedItems,
	passAddMovesForPackedDrops,
	passRemoveNoopLandingPads,
	passSimplifyCfgMakeShim,
	passInstSimplifyBeforeInline,
	passForceInline,
	passAbortUnwindingCalls,
	passCriticalCallEdges,
}

// mirShims computes rustc's mir_shims (make_shim).
func (p *pipeline) mirShims(k ty.InstanceKind) *mir.Body {
	tcx := p.tcx
	if body, ok := coroutineDropShim(tcx, k); ok {
		p.dumpPhase(body)
		p.runPasses(body, coroutineDropShimPasses, mir.PhaseRuntimeOptimized)
		return body
	}
	var body *mir.Body
	if k.Tag == ty.InstConstructCoroutineInClosureShim {
		h := coroutineHooks.Load()
		if h == nil || h.ConstructCoroutineInClosureShim == nil {
			base.Unsupportedf(tcx.DefSpan(k.Def), "async closure shim (ConstructCoroutineInClosure) of %s is not available", tcx.DefPathStr(k.Def))
		}
		body = h.ConstructCoroutineInClosureShim(tcx, k)
	} else {
		body = makeShim(tcx, k)
	}
	p.dumpPhase(body)
	derefFinder(tcx, body, false)
	p.runPasses(body, makeShimPasses, mir.PhaseRuntimeOptimized)
	return body
}

// coroutineDropShimPasses are the passes rustc's make_shim runs on a
// coroutine's drop shim.
var coroutineDropShimPasses = []*pass{passMentionedItems, passAbortUnwindingCalls, passCriticalCallEdges}
