package mirxform

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
)

// The SimplifyConstCondition variants replace branches whose condition is
// a known constant with gotos, and `assume`s of known values with nops or
// `unreachable` (rustc simplify_branches.rs SimplifyConstCondition).
var (
	passSimplifyConstConditionAfterInstSimplify = &pass{name: "SimplifyConstCondition-after-inst-simplify", run: simplifyConstCondition, policy: optionalTrue}
	passSimplifyConstConditionAfterConstProp    = &pass{name: "SimplifyConstCondition-after-const-prop", run: simplifyConstCondition, policy: optionalTrue}
	passSimplifyConstConditionFinal             = &pass{name: "SimplifyConstCondition-final", run: simplifyConstCondition, policy: optionalTrue}
)

// placeConst is a place known to hold a constant: the destination of the
// previous statement `place = const c`.
type placeConst struct {
	place mir.Place
	c     *mir.ConstOperand
}

// tryGetConst returns the constant op is: a constant operand, or a read of
// the place the previous statement assigned a constant to (nothing can
// modify it in between).
func tryGetConst(op *mir.Operand, prev *placeConst) *mir.ConstOperand {
	switch op.Kind {
	case mir.OpConstant:
		return op.Const
	case mir.OpCopy, mir.OpMove:
		if prev != nil && prev.place == op.Place {
			return prev.c
		}
	}
	return nil
}

func simplifyConstCondition(tcx *middle.Ctxt, body *mir.Body) {
	env := bodyTypingEnv(tcx, body)
	patch := mir.NewMirPatch(body)
	blocks := body.BasicBlocks.All()
blocks:
	for i := range blocks {
		bb := mir.BasicBlock(i)
		block := &blocks[i]
		var pre placeConst
		hasPre := false
		for si := range block.Statements {
			s := &block.Statements[si]
			var has *placeConst
			if hasPre {
				has = &placeConst{pre.place, pre.c}
			}
			hasPre = false
			// Simplify an `assume` of a known value: a nop or unreachable.
			if s.Kind == mir.StmtIntrinsic && s.Intrinsic.Kind == mir.IntrinsicAssume {
				if c := tryGetConst(&s.Intrinsic.Src, has); c != nil {
					if v, ok := mirutil.TryEvalBool(tcx, c.Const, env); ok {
						if v {
							patch.NopStatement(mir.Location{Block: bb, StatementIndex: si})
						} else {
							patch.PatchTerminator(bb, &mir.Unreachable{})
							continue blocks
						}
						continue
					}
				}
			}
			if s.Kind == mir.StmtAssign {
				if u, ok := s.Rvalue.(*mir.Use); ok && u.Operand.Kind == mir.OpConstant {
					pre, hasPre = placeConst{s.Place, u.Operand.Const}, true
				}
			}
		}
		var last *placeConst
		if hasPre {
			last = &pre
		}
		var k mir.TerminatorKind
		switch t := block.Term().Kind.(type) {
		case *mir.SwitchInt:
			c := tryGetConst(&t.Discr, last)
			if c == nil {
				continue
			}
			v, ok := mirutil.TryEvalBits(tcx, c.Const, env)
			if !ok {
				continue
			}
			k = &mir.Goto{Target: t.Targets.TargetForValue(v)}
		case *mir.Assert:
			c := tryGetConst(&t.Cond, last)
			if c == nil {
				continue
			}
			v, ok := mirutil.TryEvalBool(tcx, c.Const, env)
			if !ok || v != t.Expected {
				continue
			}
			k = &mir.Goto{Target: t.Target}
		default:
			continue
		}
		patch.PatchTerminator(bb, k)
	}
	patch.Apply(body)
}
