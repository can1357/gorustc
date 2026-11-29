package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// pass is one MIR pass (rustc MirPass): a named transformation of a body
// it owns, with rustc's policy saying when it runs.
type pass struct {
	// name is rustc's pass name (as in `-Zdump-mir=<name>` file names and
	// `-Zmir-enable-passes`).
	name string
	run  func(tcx *middle.Ctxt, body *mir.Body)
	// policy is rustc's PassPolicy: nil for Required passes (always run,
	// not affected by -Zmir-enable-passes), else whether the Optional pass
	// is enabled by default in ctx.
	policy func(ctx *passCtx) bool
}

// withMinOptLevel returns p gated additionally on the body's mir-opt-level
// being at least level (rustc WithMinOptLevel, `o1(..)` in the pass
// lists). p must be optional.
func withMinOptLevel(level int, p *pass) *pass {
	if p.policy == nil {
		base.Bugf("mirxform: required pass %s cannot be gated by an opt level", p.name)
	}
	q := *p
	q.policy = func(ctx *passCtx) bool { return p.policy(ctx) && ctx.mirOptLevel >= level }
	return &q
}

// passCtx is what pass policies look at (rustc PassCtx): the session's MIR
// options and the body's effective mir-opt-level and its crate's codegen
// settings.
type passCtx struct {
	tcx   *middle.Ctxt
	opts  *session.MirOptions
	crate *session.Crate
	// mirOptLevel is the body's mir-opt-level: -Zmir-opt-level, else 1,
	// overridden by `#[optimize(..)]` on the body's item (rustc
	// PassCtx::for_body; see sessionMirOptLevel).
	mirOptLevel int
}

// newPassCtx returns the pass context for the body of def.
func newPassCtx(tcx *middle.Ctxt, def base.DefId) *passCtx {
	c := &passCtx{tcx: tcx, opts: crateMirOptions(tcx, def.Krate), crate: tcx.Crate(def.Krate)}
	c.mirOptLevel = sessionMirOptLevel(tcx, def)
	if hasCodegenAttrs(tcx.DefKind(def)) {
		switch tcx.CodegenFnAttrs(def).Optimize {
		case middle.OptimizeDoNotOptimize:
			c.mirOptLevel = 1
		case middle.OptimizeSpeed, middle.OptimizeSize:
			// rustc raises these bodies to level 2; gorustc only does so
			// under an explicit -Zmir-opt-level (see sessionMirOptLevel).
			if c.opts.MirOptLevel >= 0 {
				c.mirOptLevel = 2
			}
		}
	}
	return c
}

// hasCodegenAttrs reports whether items of kind k have codegen attributes
// (rustc DefKind::has_codegen_attrs).
func hasCodegenAttrs(k base.DefKind) bool {
	switch k {
	case base.DefFn, base.DefAssocFn, base.DefCtor, base.DefClosure, base.DefStatic, base.DefSyntheticCoroutineBody:
		return true
	}
	return false
}

// optimizeMore reports whether the body's crate is compiled with
// -Copt-level=2 or 3 (rustc `optimize == OptLevel::More | Aggressive`).
func (c *passCtx) optimizeMore() bool { return c.crate.OptLevel >= 2 && c.crate.OptSize == 0 }

// ubChecks reports whether UB checks are enabled for the body's crate
// (rustc Session::ub_checks: -Zub-checks, else debug assertions).
func (c *passCtx) ubChecks() bool { return c.crate.UbChecks }

// panicUnwinds reports whether the panic strategy unwinds.
func (c *passCtx) panicUnwinds() bool { return c.tcx.Sess().Opts.Panic == session.PanicUnwind }

// emitLifetimeMarkers reports whether code generation emits storage
// lifetimes (rustc Session::emit_lifetime_markers: optimizing builds).
func (c *passCtx) emitLifetimeMarkers() bool { return emitLifetimeMarkers(c.crate) }

// shouldRun is rustc's should_run_pass: required passes always run;
// optional ones follow the last -Zmir-enable-passes toggle naming them,
// else their policy.
func (c *passCtx) shouldRun(p *pass) bool {
	if p.policy == nil {
		return true
	}
	if on, ok := passToggle(c.opts, p.name); ok {
		return on
	}
	return p.policy(c)
}

// bodyTypingEnv returns the typing env passes use for body: the
// non-body-analysis env before drop elaboration, the post-analysis env in
// runtime phases (rustc Body::typing_env).
func bodyTypingEnv(tcx *middle.Ctxt, body *mir.Body) ty.TypingEnv {
	def := body.Source.DefId()
	if body.Phase.IsRuntime() {
		return tcx.TypingEnvPostAnalysis(def)
	}
	return tcx.TypingEnvNonBodyAnalysis(def)
}

// optionalTrue is the policy of optional passes enabled by default
// (rustc `PassPolicy::optional(true)`).
func optionalTrue(*passCtx) bool { return true }

// mirOptLevelAtLeast returns the policy enabling a pass from mir-opt-level
// n on (rustc `PassPolicy::optional(ctx.mir_opt_level() >= n)`).
func mirOptLevelAtLeast(n int) func(*passCtx) bool {
	return func(c *passCtx) bool { return c.mirOptLevel >= n }
}
