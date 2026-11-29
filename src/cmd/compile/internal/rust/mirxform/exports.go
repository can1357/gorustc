package mirxform

import (
	"sync/atomic"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// CoroutineHooks are the entry points of the coroutine transform, which
// lives in package coroutine (it imports mirxform, so mirxform reaches it
// through these hooks).
type CoroutineHooks struct {
	// StateTransform is rustc's StateTransform pass; it is called on
	// coroutine bodies (body.Coroutine != nil), which it owns.
	StateTransform func(tcx *middle.Ctxt, body *mir.Body)
	// ConstructCoroutineInClosureShim builds the unoptimized body of an
	// InstConstructCoroutineInClosureShim (rustc
	// build_construct_coroutine_by_move_shim); mir_shims runs the shim
	// passes on it.
	ConstructCoroutineInClosureShim func(tcx *middle.Ctxt, k ty.InstanceKind) *mir.Body
}

// coroutineHooks holds the registered hooks; it is written once at
// startup by SetCoroutineHooks.
var coroutineHooks atomic.Pointer[CoroutineHooks]

// SetCoroutineHooks registers the coroutine transform's entry points.
func SetCoroutineHooks(h CoroutineHooks) { coroutineHooks.Store(&h) }

// RemoveDeadBlocks removes the blocks unreachable from the start block
// (rustc simplify::remove_dead_blocks).
func RemoveDeadBlocks(body *mir.Body) { removeDeadBlocks(body) }

// DerefFinder moves derefs that are not the first projection of a place
// into deref temporaries (rustc deref_separator::deref_finder).
func DerefFinder(tcx *middle.Ctxt, body *mir.Body, addDerefMetadata bool) {
	derefFinder(tcx, body, addDerefMetadata)
}

// AbortUnwindingCalls runs rustc's AbortUnwindingCalls pass on body.
func AbortUnwindingCalls(tcx *middle.Ctxt, body *mir.Body) { passAbortUnwindingCalls.run(tcx, body) }

// DropUnwind is where an elaborated drop unwinds to (rustc
// elaborate_drop::Unwind): the cleanup block To, or InCleanup when the
// drop itself is in a cleanup block.
type DropUnwind struct {
	InCleanup bool
	To        mir.BasicBlock
}

// ElaborateDropInShim elaborates the drop of place at block bb of a drop
// shim body into patch, continuing at target (rustc elaborate_drop with a
// DropShimElaborator that produces no async drops). The caller applies
// the patch.
func ElaborateDropInShim(tcx *middle.Ctxt, body *mir.Body, env ty.TypingEnv, patch *mir.MirPatch, si mir.SourceInfo, place mir.Place, target mir.BasicBlock, unw DropUnwind, bb mir.BasicBlock) {
	u := unwindInCleanup
	if !unw.InCleanup {
		u = unwindTo(unw.To)
	}
	e := &dropShimElaborator{b: body, p: patch, t: tcx, env: env}
	elaborateDrop[struct{}](e, si, place, struct{}{}, target, u, bb, mir.NoBlock)
}

// RunMirBuiltPasses runs rustc's mir_built pass list
// (LintAndRemoveUninhabited, SimplifyCfg-initial) on body in place:
// gorustc's mir_built query returns the bare built body, rustc's the body
// after these passes. Both passes are idempotent.
func RunMirBuiltPasses(tcx *middle.Ctxt, body *mir.Body) {
	newPipeline(tcx).runPasses(body, mirBuiltPasses, noPhaseChange)
}
