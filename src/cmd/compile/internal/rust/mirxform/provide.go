package mirxform

import (
	"os"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// validateMIR runs validateBody after every pass and phase change when the
// environment variable GORUSTC_VALIDATE_MIR is set (rustc
// -Zvalidate-mir). It is read once at startup and never written.
var validateMIR = os.Getenv("GORUSTC_VALIDATE_MIR") != ""

// Provide registers the providers of package mirxform: the MIR pipeline
// after building (mir_promoted, mir_const_qualif,
// mir_drops_elaborated_and_const_checked, mir_for_ctfe, optimized_mir,
// promoted_mir), mir_shims and the
// is_mir_available / is_ctfe_mir_available predicates.
func Provide() {
	middle.MirPromotedQuery.Provide(mirPromotedProvider)
	middle.MirConstQualifQuery.Provide(mirConstQualifProvider)
	middle.MirDropsElaboratedAndConstCheckedQuery.Provide(mirDropsElaboratedProvider)
	middle.MirForCtfeQuery.Provide(mirForCtfeProvider)
	middle.OptimizedMirQuery.Provide(optimizedMirProvider)
	middle.PromotedMirQuery.Provide(promotedMirProvider)
	middle.MirShimsQuery.Provide(mirShimsProvider)
	middle.IsMirAvailableQuery.Provide(isMirAvailable)
	middle.IsCtfeMirAvailableQuery.Provide(isCtfeMirAvailable)
	middle.MirInlinerCalleesQuery.Provide(mirInlinerCalleesProvider)
	middle.MirCallgraphCyclicQuery.Provide(mirCallgraphCyclicProvider)
}

func mirPromotedProvider(tcx *middle.Ctxt, def base.DefId) *mir.WithPromoted {
	return newPipeline(tcx).mirPromoted(def)
}

func mirDropsElaboratedProvider(tcx *middle.Ctxt, def base.DefId) *mir.Steal[mir.Body] {
	return mir.NewSteal(newPipeline(tcx).mirDropsElaborated(def))
}

func mirForCtfeProvider(tcx *middle.Ctxt, def base.DefId) *mir.Body {
	return newPipeline(tcx).mirForCtfe(def)
}

func optimizedMirProvider(tcx *middle.Ctxt, def base.DefId) *mir.Body {
	return newPipeline(tcx).optimizedMir(def)
}

func promotedMirProvider(tcx *middle.Ctxt, def base.DefId) []*mir.Body {
	return newPipeline(tcx).promotedMir(def)
}

func mirShimsProvider(tcx *middle.Ctxt, k ty.InstanceKind) *mir.Body {
	return newPipeline(tcx).mirShims(k)
}

// mirConstQualifProvider computes rustc's mir_const_qualif on the body
// rustc's mir_built returns: the built body after the mir_built passes.
func mirConstQualifProvider(tcx *middle.Ctxt, def base.DefId) mir.ConstQualifs {
	body := tcx.MirBuilt(def).Borrow().Clone()
	newPipeline(tcx).runPasses(body, mirBuiltPasses, noPhaseChange)
	return constQualifsOfBody(tcx, body)
}

// isMirAvailable is rustc's is_mir_available: def is in mir_keys (a body
// owner other than global_asm, a coroutine-closure's by-move body, or a
// fn-like tuple constructor).
func isMirAvailable(tcx *middle.Ctxt, def base.DefId) bool {
	switch tcx.DefKind(def) {
	case base.DefCtor:
		return tcx.DefData(def).CtorKind == base.CtorFn
	case base.DefSyntheticCoroutineBody:
		return true
	case base.DefFn, base.DefAssocFn, base.DefClosure, base.DefConst, base.DefAssocConst,
		base.DefStatic, base.DefAnonConst, base.DefInlineConst:
		if tcx.IsForeignItem(def) {
			return false
		}
		return tcx.HirMaybeBodyOwnedBy(def) != nil
	}
	return false
}

// isCtfeMirAvailable reports whether mir_for_ctfe may be asked for def:
// constants, statics, fn-like constructors and const fns with bodies.
func isCtfeMirAvailable(tcx *middle.Ctxt, def base.DefId) bool {
	if !isMirAvailable(tcx, def) {
		return false
	}
	switch tcx.DefKind(def) {
	case base.DefCtor, base.DefConst, base.DefAssocConst, base.DefStatic, base.DefAnonConst, base.DefInlineConst:
		return true
	}
	_, ok := tcx.HirBodyConstContext(def)
	return ok
}

// DumpPipeline recomputes the MIR pipeline of def from its built body and
// calls dump at every point rustc's `-Zdump-mir` writes a file (for
// differential testing against rustc dumps). Promoted bodies are reported
// with Source.Promoted set. Results are not memoized; the providers'
// memoized results are unaffected.
func DumpPipeline(tcx *middle.Ctxt, def base.DefId, dump Dumper) {
	p := &pipeline{tcx: tcx, dump: dump}
	if tcx.IsCtor(def) {
		p.adtCtor(def)
		return
	}
	wp := p.mirPromoted(def)
	for _, b := range *wp.Promoted.Steal() {
		p.runAnalysisToRuntimePasses(b)
	}
	body := wp.Body.Steal()
	p.runAnalysisToRuntimePasses(body)
	cc, isConst := tcx.HirBodyConstContext(def)
	if isConst {
		p.ctfeFromElaborated(def, body.Clone())
		if cc != hir.ConstContextConstFn {
			return
		}
	}
	p.optimizeElaborated(body)
}

// DumpShim builds the shim of kind k like mir_shims, calling dump at every
// dump point.
func DumpShim(tcx *middle.Ctxt, k ty.InstanceKind, dump Dumper) {
	(&pipeline{tcx: tcx, dump: dump}).mirShims(k)
}
