package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
)

// crateMirOptions returns the -Z options steering the MIR pipeline for
// crate krate (rustc UnstableOptions fields read by mir_transform): the
// crate's own (sysroot crates are built with std's bootstrap flags), else
// the session's.
func crateMirOptions(tcx *middle.Ctxt, krate base.CrateNum) *session.MirOptions {
	if o := tcx.Crate(krate).MirOptions; o != nil {
		return o
	}
	return &tcx.Sess().Opts.MirOptions
}

// passToggle returns the last -Zmir-enable-passes toggle of name.
func passToggle(o *session.MirOptions, name string) (on, ok bool) {
	for i := len(o.MirEnablePasses) - 1; i >= 0; i-- {
		if o.MirEnablePasses[i].Name == name {
			return o.MirEnablePasses[i].On, true
		}
	}
	return false, false
}

// sessionMirOptLevel is the mir-opt-level of the crate of def (rustc
// Session::mir_opt_level): -Zmir-opt-level, else 1 at every -C opt-level.
// rustc raises the default to 2 when optimizing; gorustc deliberately does
// not, since its goal is compile speed: the level-2 passes (Inline, GVN,
// SROA, JumpThreading, DestinationPropagation, ...) cost about a quarter of
// release-build wall time and only speed up the generated code.
func sessionMirOptLevel(tcx *middle.Ctxt, def base.DefId) int {
	if l := crateMirOptions(tcx, def.Krate).MirOptLevel; l >= 0 {
		return l
	}
	return 1
}

// emitLifetimeMarkers reports whether code generation of c's functions
// emits storage lifetimes (rustc Session::emit_lifetime_markers:
// optimizing builds).
func emitLifetimeMarkers(c *session.Crate) bool { return c.OptLevel > 0 }
