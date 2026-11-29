package mirxform

// Port of rustc_mir_transform/src/cost_checker.rs: the MIR inliner's
// estimate of how much code a callee body expands to.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

const (
	instrCost          = 5
	callPenalty        = 25
	landingpadPenalty  = 50
	resumePenalty      = 45
	largeSwitchPenalty = 20
	constSwitchBonus   = 10
)

// costChecker sums the penalties and bonuses of a callee body's
// statements and terminators (rustc CostChecker).
type costChecker struct {
	mir.VisitorBase
	tcx        *middle.Ctxt
	env        ty.TypingEnv
	penalty    int
	bonusN     int
	calleeBody *mir.Body
	// instance, if non-nil, instantiates the callee body's types.
	instance *ty.Instance
	// preserveDebug is -Zinline-mir-preserve-debug (-1 unset).
	preserveDebug int
	// ubChecks and overflowChecks are the session's flags (of the crate
	// whose body is being optimized).
	ubChecks, overflowChecks bool
}

// newCostChecker returns a checker for calleeBody; instance (nil = None)
// is the callee instance whose args instantiate the body. krate is the
// crate being optimized (rustc's session), whose options and UB and
// overflow check flags apply.
func newCostChecker(tcx *middle.Ctxt, env ty.TypingEnv, instance *ty.Instance, calleeBody *mir.Body, krate base.CrateNum) *costChecker {
	c := tcx.Crate(krate)
	return &costChecker{
		tcx: tcx, env: env, calleeBody: calleeBody, instance: instance,
		preserveDebug: int(crateMirOptions(tcx, krate).InlineMirPreserveDebug),
		ubChecks:      c.UbChecks, overflowChecks: c.OverflowChecks,
	}
}

// bonus returns the accumulated bonus.
func (c *costChecker) bonus() int { return c.bonusN }

// addFunctionLevelCosts adds the costs not represented by the blocks: a
// body with a single call-like terminator does not increase the number
// of calls when inlined, so it gets a bonus.
func (c *costChecker) addFunctionLevelCosts() {
	n := 0
	for i := range c.calleeBody.BasicBlocks.All() {
		if isCallLike(c.calleeBody.Block(mir.BasicBlock(i)).Term()) {
			n++
		}
	}
	if n == 1 {
		c.bonusN += callPenalty
	}
}

// cost returns the penalty minus the bonus, saturating at zero.
func (c *costChecker) cost() int { return max(c.penalty-c.bonusN, 0) }

func (c *costChecker) instantiateTy(t *ty.Ty) *ty.Ty {
	if c.instance != nil {
		return middle.InstantiateMir(*c.instance, t)
	}
	return t
}

// visitBlock visits block bb of the callee body.
func (c *costChecker) visitBlock(bb mir.BasicBlock) {
	mir.WalkBasicBlock(c, c.calleeBody, bb)
}

// preserveDebugOr is `inline_mir_preserve_debug.unwrap_or(dflt)`.
func (c *costChecker) preserveDebugOr(dflt bool) bool {
	if c.preserveDebug >= 0 {
		return c.preserveDebug != 0
	}
	return dflt
}

func (c *costChecker) VisitOperand(op *mir.Operand, loc mir.Location) {
	if op.Kind == mir.OpRuntimeChecks && op.Checks == mir.UbChecks && !c.preserveDebugOr(c.ubChecks) {
		// If this is in optimized MIR it's because it's used later, so
		// if UB checks are off this session, offset the later call cost.
		c.bonusN += callPenalty
	}
}

func (c *costChecker) VisitStatement(s *mir.Statement, loc mir.Location) {
	switch s.Kind {
	case mir.StmtIntrinsic:
		if s.Intrinsic.Kind == mir.IntrinsicAssume {
			c.penalty += instrCost
		} else {
			c.penalty += callPenalty
		}
	case mir.StmtAssign:
		if u, ok := s.Rvalue.(*mir.Use); ok && u.Operand.Kind == mir.OpConstant &&
			u.Operand.Const.Const.Kind == mir.ConstVal && u.Operand.Const.Const.Val.Kind == mir.ConstValZeroSized {
			// Assigning a ZST constant emits no code.
			break
		}
		c.penalty += instrCost
	}
	mir.SuperStatement(c, s, loc)
}

func (c *costChecker) VisitTerminator(t *mir.Terminator, loc mir.Location) {
	switch k := t.Kind.(type) {
	case *mir.Drop:
		// If the place doesn't actually need dropping, treat it like a
		// regular goto.
		pt := c.instantiateTy(mirutil.PlaceTyOf(c.tcx, c.calleeBody.LocalDecls, k.Place).Ty)
		if c.tcx.NeedsDrop(c.env, pt) {
			c.penalty += callPenalty
			if k.Unwind.Kind == mir.UnwindCleanup {
				c.penalty += landingpadPenalty
			}
		}
	case *mir.Call:
		if def, _, ok := k.Func.ConstFnDef(); ok && c.tcx.Intrinsic(def) != nil {
			// Don't give intrinsics the extra penalty for calls.
			c.penalty += instrCost
		} else {
			c.penalty += callPenalty
		}
		if k.Unwind.Kind == mir.UnwindCleanup {
			c.penalty += landingpadPenalty
		}
	case *mir.TailCall:
		c.penalty += callPenalty
	case *mir.SwitchInt:
		switch {
		case k.Discr.Kind == mir.OpConstant || k.Discr.Kind == mir.OpRuntimeChecks:
			// Not only will this become a Goto, but likely other things
			// will be removable as unreachable.
			c.bonusN += constSwitchBonus
		case len(k.Targets.Targets) > 3:
			// More than false/true/unreachable gets extra cost.
			c.penalty += largeSwitchPenalty
		default:
			c.penalty += instrCost
		}
	case *mir.Assert:
		if k.Msg.IsOptionalOverflowCheck() && !c.preserveDebugOr(c.overflowChecks) {
			c.penalty += instrCost
		} else {
			c.penalty += callPenalty
		}
		if k.Unwind.Kind == mir.UnwindCleanup {
			c.penalty += landingpadPenalty
		}
	case *mir.UnwindResume:
		c.penalty += resumePenalty
	case *mir.InlineAsm:
		c.penalty += instrCost
		if k.Unwind.Kind == mir.UnwindCleanup {
			c.penalty += landingpadPenalty
		}
	case *mir.Unreachable:
		c.bonusN += instrCost
	case *mir.Goto, *mir.Return, *mir.UnwindTerminate:
	default:
		base.Bugf("mirxform: %s should not be in runtime MIR", t.Kind.Name())
	}
	mir.SuperTerminator(c, t, loc)
}

// isCallLike reports whether a terminator is more call-like (might do a
// bunch of work, might panic) than goto-/return-like (rustc is_call_like).
func isCallLike(t *mir.Terminator) bool {
	switch t.Kind.(type) {
	case *mir.Call, *mir.TailCall, *mir.Drop, *mir.Assert, *mir.InlineAsm:
		return true
	case *mir.Goto, *mir.SwitchInt, *mir.UnwindResume, *mir.UnwindTerminate, *mir.Return, *mir.Unreachable:
		return false
	}
	base.Bugf("mirxform: is_call_like of %s", t.Kind.Name())
	return false
}
