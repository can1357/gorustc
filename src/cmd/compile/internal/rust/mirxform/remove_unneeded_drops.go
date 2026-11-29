package mirxform

// Port of rustc_mir_transform/src/remove_unneeded_drops.rs.

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
)

// passRemoveUnneededDrops replaces drops of types that do not need
// dropping (with the body's typing env, e.g. post-analysis) by gotos.
var passRemoveUnneededDrops = &pass{name: "RemoveUnneededDrops", run: removeUnneededDrops, policy: optionalTrue}

func removeUnneededDrops(tcx *middle.Ctxt, body *mir.Body) {
	env := bodyTypingEnv(tcx, body)
	shouldSimplify := false
	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		t := blocks[i].Term()
		k, ok := t.Kind.(*mir.Drop)
		if !ok {
			continue
		}
		if tcx.NeedsDrop(env, mirutil.PlaceTyOf(tcx, body.LocalDecls, k.Place).Ty) {
			continue
		}
		t.Kind = &mir.Goto{Target: k.Target}
		shouldSimplify = true
	}
	if shouldSimplify {
		simplifyCfg(tcx, body)
	}
}
