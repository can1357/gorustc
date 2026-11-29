package mono

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// crossCrateInlineThreshold is rustc's default
// -Zcross-crate-inline-threshold (InliningThreshold::Sometimes(100)).
const crossCrateInlineThreshold = 100

// crossCrateInlinable reports whether def is instantiated in the crates
// that use it rather than in its own crate (a port of
// rustc_mir_transform/src/cross_crate_inline.rs). The crate's own
// optimization level decides, as rustc computes this while compiling the
// defining crate. gorustc compiles without incremental compilation and
// without the reliable-f16/f128 cfgs.
func crossCrateInlinable(tcx *middle.Ctxt, def base.DefId) bool {
	kind := tcx.DefKind(def)
	switch kind {
	case base.DefCtor, base.DefClosure, base.DefSyntheticCoroutineBody:
	case base.DefFn, base.DefAssocFn:
	default:
		return false
	}
	a := tcx.CodegenFnAttrs(def)
	// Globally shared items never get local copies.
	if a.ContainsExternIndicator() {
		return false
	}
	if kind != base.DefFn && kind != base.DefAssocFn {
		return true
	}
	// Intrinsic fallback bodies are always cross-crate inlinable.
	if tcx.Intrinsic(def) != nil {
		return true
	}
	// Comptime functions never reach codegen.
	if tcx.IsComptime(def) {
		return false
	}
	switch a.Inline {
	case middle.InlineNever:
		return false
	case middle.InlineHint, middle.InlineAlways, middle.InlineForce:
		return true
	}
	// Without target_has_reliable_f16/f128, functions taking or returning
	// those types are inlined so that unused ones are never generated.
	sig := tcx.FnSig(def)
	for _, t := range sig.InputsAndOutput().Slice() {
		if t == ty.Types.F16 || t == ty.Types.F128 {
			return true
		}
	}
	// The MIR inliner runs at -Copt-level >= 2 (rustc Inline pass policy
	// at mir-opt-level 2), unless `#[optimize(none)]` lowers the body's
	// level.
	if tcx.Crate(def.Krate).OptLevel < 2 || a.Optimize == middle.OptimizeDoNotOptimize {
		return false
	}
	if !tcx.IsMirAvailable(def) {
		return false
	}
	body := tcx.OptimizedMir(def)
	cc := &costChecker{tcx: tcx, body: body}
	mir.WalkBody(cc, body)
	return cc.calls == 0 && cc.resumes == 0 && cc.landingPads == 0 && cc.statements <= crossCrateInlineThreshold
}

// costChecker counts the statements and calls of a body (rustc
// cross_crate_inline CostChecker).
type costChecker struct {
	mir.VisitorBase
	tcx                                     *middle.Ctxt
	body                                    *mir.Body
	calls, statements, landingPads, resumes int
}

func (c *costChecker) VisitStatement(s *mir.Statement, _ mir.Location) {
	switch s.Kind {
	case mir.StmtStorageLive, mir.StmtStorageDead, mir.StmtNop:
	default:
		c.statements++
	}
}

func (c *costChecker) VisitTerminator(t *mir.Terminator, _ mir.Location) {
	c.statements++
	cleanup := func(u mir.UnwindAction) {
		if u.Kind == mir.UnwindCleanup {
			c.landingPads++
		}
	}
	switch k := t.Kind.(type) {
	case *mir.Drop:
		pt := mirutil.PlaceTyOf(c.tcx, c.body.LocalDecls, k.Place).Ty
		if !isTriviallyPureCloneCopy(pt) {
			c.calls++
			cleanup(k.Unwind)
		}
	case *mir.Call:
		// Intrinsic calls do not make a function a non-leaf.
		if def, _, ok := k.Func.ConstFnDef(); ok && c.tcx.Intrinsic(def) != nil {
			return
		}
		c.calls++
		cleanup(k.Unwind)
	case *mir.TailCall:
		c.calls++
	case *mir.Assert:
		cleanup(k.Unwind)
	case *mir.UnwindResume:
		c.resumes++
	case *mir.InlineAsm:
		cleanup(k.Unwind)
	case *mir.Return, *mir.Goto, *mir.SwitchInt, *mir.Unreachable, *mir.UnwindTerminate:
	default:
		base.Bugf("mono: %s terminator in runtime MIR", t.Kind.Name())
	}
}

// isTriviallyPureCloneCopy is rustc Ty::is_trivially_pure_clone_copy.
func isTriviallyPureCloneCopy(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Bool, ty.Char, ty.Never, ty.Int, ty.Uint, ty.Float, ty.FnDef:
		return true
	case ty.Array, ty.Pat:
		return isTriviallyPureCloneCopy(t.Elem())
	case ty.Tuple:
		fs := t.TupleFields().Slice()
		if len(fs) > 3 {
			return false
		}
		for _, f := range fs {
			if !isTriviallyPureCloneCopy(f) {
				return false
			}
		}
		return true
	case ty.Ref:
		return t.Mutbl() == ty.Immut
	case ty.RawPtr:
		return true
	case ty.Infer:
		k := t.InferTy().Kind
		return k == ty.IntVar || k == ty.FloatVar
	}
	return false
}
