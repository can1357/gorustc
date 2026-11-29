package mirxform

// Port of rustc_mir_transform/src/lint_and_remove_uninhabited.rs without
// the unreachable_code lint.

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
)

// passLintAndRemoveUninhabited removes the return edge of calls whose
// result type is uninhabited as seen from the calling module.
var passLintAndRemoveUninhabited = &pass{name: "LintAndRemoveUninhabited", run: lintAndRemoveUninhabited}

func lintAndRemoveUninhabited(tcx *middle.Ctxt, body *mir.Body) {
	module := tcx.ParentModuleFromDefId(body.Source.DefId())
	env := bodyTypingEnv(tcx, body)
	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		k, ok := blocks[i].Term().Kind.(*mir.Call)
		if !ok || k.Target == mir.NoBlock {
			continue
		}
		t := mirutil.PlaceTyOf(tcx, body.LocalDecls, k.Destination).Ty
		if !tcx.IsInhabitedFrom(t, module, env) {
			k.Target = mir.NoBlock
		}
	}
}
