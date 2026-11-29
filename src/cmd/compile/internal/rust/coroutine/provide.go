package coroutine

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mirxform"
)

// Register installs the providers of package coroutine
// (mir_coroutine_witnesses, coroutine_by_move_body_def_id) and its
// mirxform hooks (the StateTransform pass and the
// ConstructCoroutineInClosureShim shim). Call it once at startup.
func Register() {
	middle.MirCoroutineWitnessesQuery.Provide(mirCoroutineWitnesses)
	middle.CoroutineByMoveBodyDefIdQuery.Provide(coroutineByMoveBodyDefId)
	mirxform.SetCoroutineHooks(mirxform.CoroutineHooks{
		StateTransform:                  StateTransform,
		ConstructCoroutineInClosureShim: ConstructCoroutineInClosureShim,
	})
}
