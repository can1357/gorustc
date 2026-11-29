package mirxform

// Port of rustc_mir_transform/src/strip_debuginfo.rs. Statement debuginfos
// are not modelled (see simplify.go), so drop_invalid_debuginfos has
// nothing to filter.

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passStripDebugInfo removes the non-parameter var debuginfo of every body
// (-Zmir-strip-debuginfo=all-locals) or of bodies whose start block returns
// (locals-in-tiny-functions) (rustc StripDebugInfo).
var passStripDebugInfo = &pass{name: "StripDebugInfo", run: stripDebugInfo, policy: func(c *passCtx) bool { return c.opts.MirStripDebuginfo != "" }}

func stripDebugInfo(tcx *middle.Ctxt, body *mir.Body) {
	switch tcx.Sess().Opts.MirOptions.MirStripDebuginfo {
	case "":
		return
	case "locals-in-tiny-functions":
		if _, ok := body.Block(mir.StartBlock).Term().Kind.(*mir.Return); !ok {
			return
		}
	}
	kept := body.VarDebugInfo[:0]
	for _, d := range body.VarDebugInfo {
		if d.Const == nil && int(d.Place.Local) <= body.ArgCount && d.Place.Local != mir.ReturnPlace {
			kept = append(kept, d)
		}
	}
	clear(body.VarDebugInfo[len(kept):])
	body.VarDebugInfo = kept
}
