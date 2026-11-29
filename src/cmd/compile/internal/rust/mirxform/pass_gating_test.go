package mirxform

import (
	"testing"

	"cmd/compile/internal/rust/session"
)

// TestDefaultMirOptLevel checks that -C opt-level does not raise the
// mir-opt-level: the level-2 optimizations run only when requested.
func TestDefaultMirOptLevel(t *testing.T) {
	w := newWorld(t, session.PanicUnwind)
	f := w.fn("f", nil, "()")
	for _, opt := range []int{0, 1, 2, 3} {
		w.tcx.Crate(w.krate).OptLevel = opt
		c := newPassCtx(w.tcx, f)
		if c.mirOptLevel != 1 {
			t.Errorf("opt-level %d: mir-opt-level %d, want 1", opt, c.mirOptLevel)
		}
		for _, p := range []*pass{passInline, passGVN, passScalarReplacementOfAggregates, passDataflowConstProp, passJumpThreading, passDestinationPropagation} {
			if c.shouldRun(p) {
				t.Errorf("opt-level %d: %s runs by default", opt, p.name)
			}
		}
		if !c.shouldRun(passForceInline) {
			t.Errorf("opt-level %d: ForceInline does not run", opt)
		}
	}
	w.tcx.Sess().Opts.MirOptions.MirOptLevel = 2
	if c := newPassCtx(w.tcx, f); c.mirOptLevel != 2 || !c.shouldRun(passGVN) || !c.shouldRun(passInline) {
		t.Errorf("-Zmir-opt-level=2 at opt-level 3: level %d, GVN/Inline not run", c.mirOptLevel)
	}
	w.tcx.Sess().Opts.MirOptions.MirOptLevel = -1
	w.tcx.Sess().Opts.MirOptions.MirEnablePasses = []session.PassToggle{{Name: "GVN", On: true}}
	if c := newPassCtx(w.tcx, f); !c.shouldRun(passGVN) {
		t.Errorf("-Zmir-enable-passes=+GVN: GVN not run")
	}
}
