package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// passSimplifyComparisonIntegral turns `if` conditions comparing an
// integer with a constant into switches on the integer (rustc
// simplify_comparison_integral.rs SimplifyComparisonIntegral):
//
//	_3 = Eq(move _4, const 43_i32);
//	switchInt(_3) -> [0: bb2, otherwise: bb3];
//
// becomes `switchInt(copy _4) -> [43: bb3, otherwise: bb2]`.
var passSimplifyComparisonIntegral = &pass{name: "SimplifyComparisonIntegral", run: simplifyComparisonIntegral, policy: mirOptLevelAtLeast(2)}

// comparisonOpt is one switch to rewrite (rustc OptimizationInfo).
type comparisonOpt struct {
	bb mir.BasicBlock
	// binOpStmt is the index of the Eq/Ne assignment.
	binOpStmt int
	// toSwitchOn is the integer place compared.
	toSwitchOn mir.Place
	// value / valueTy: the constant compared with.
	value   mir.Scalar
	valueTy *ty.Ty
	op      mir.BinOp
	targets mir.SwitchTargets
}

func simplifyComparisonIntegral(tcx *middle.Ctxt, body *mir.Body) {
	env := bodyTypingEnv(tcx, body)
	ssa := newSsaLocals(tcx, body, env)
	opts := findComparisonOpts(body, ssa)
	if len(opts) == 0 {
		return
	}
	blocks := body.BasicBlocks.Mut()
	for _, opt := range opts {
		d := &blocks[opt.bb]
		if opt.value.IsPtr {
			continue
		}
		l, err := tcx.LayoutOf(env, opt.valueTy)
		if err != nil {
			base.Bugf("SimplifyComparisonIntegral: no layout for evaluated constant of type %v", opt.valueTy)
		}
		if uint64(opt.value.Int.Size()) != uint64(l.Size) {
			base.Bugf("SimplifyComparisonIntegral: constant of size %d for type of size %d", opt.value.Int.Size(), l.Size)
		}
		newValue := opt.value.Int.Data()

		all := append([]mir.BasicBlock(nil), opt.targets.Targets...)
		firstIsFalse := opt.targets.Values[0].IsZero()
		switch opt.op {
		case mir.BinEq:
			// The true case comes first.
			if firstIsFalse {
				all[0], all[1] = all[1], all[0]
			}
		case mir.BinNe:
			// The false case comes first.
			if !firstIsFalse {
				all[0], all[1] = all[1], all[0]
			}
		default:
			base.Bugf("SimplifyComparisonIntegral: unexpected %s", opt.op.Name())
		}

		// A moved compared integer would be moved twice once the switch
		// reads it: make the comparison copy it.
		if b, ok := d.Statements[opt.binOpStmt].Rvalue.(*mir.BinaryOp); ok {
			switch {
			case b.Lhs.Kind == mir.OpMove && b.Rhs.Kind == mir.OpConstant:
				b.Lhs = mir.CopyOf(opt.toSwitchOn)
			case b.Lhs.Kind == mir.OpConstant && b.Rhs.Kind == mir.OpMove:
				b.Rhs = mir.CopyOf(opt.toSwitchOn)
			}
		}

		if len(all) != 2 {
			base.Bugf("SimplifyComparisonIntegral: expected 2 switch targets, got %d", len(all))
		}
		d.Term().Kind = &mir.SwitchInt{
			Discr:   mir.CopyOf(opt.toSwitchOn),
			Targets: mir.StaticIf(newValue, all[0], all[1]),
		}
	}
}

func findComparisonOpts(body *mir.Body, ssa *ssaLocals) []comparisonOpt {
	var opts []comparisonOpt
	blocks := body.BasicBlocks.All()
	for i := range blocks {
		d := &blocks[i]
		sw, ok := d.Term().Kind.(*mir.SwitchInt)
		if !ok {
			continue
		}
		switched, ok := sw.Discr.GetPlace()
		// The switched-on place must not be modified.
		if !ok || !ssa.isSsa(switched.Local) || !switched.IsStableOffset() {
			continue
		}
		// Find the last statement assigning it an Eq / Ne comparison.
		for si := len(d.Statements) - 1; si >= 0; si-- {
			s := &d.Statements[si]
			if s.Kind != mir.StmtAssign || s.Place != switched {
				continue
			}
			b, ok := s.Rvalue.(*mir.BinaryOp)
			if !ok || (b.Op != mir.BinEq && b.Op != mir.BinNe) {
				continue
			}
			value, valueTy, toSwitchOn, ok := branchValueInfo(&b.Lhs, &b.Rhs, ssa)
			if !ok {
				continue
			}
			// The switch adds a use of toSwitchOn at the terminator; a
			// storage marker after the comparison would invalidate it.
			marked := false
			for _, t := range d.Statements[si+1:] {
				if (t.Kind == mir.StmtStorageLive || t.Kind == mir.StmtStorageDead) && t.Local == toSwitchOn.Local {
					marked = true
					break
				}
			}
			if marked {
				continue
			}
			opts = append(opts, comparisonOpt{
				bb: mir.BasicBlock(i), binOpStmt: si, toSwitchOn: toSwitchOn,
				value: value, valueTy: valueTy, op: b.Op,
				targets: mir.SwitchTargets{Values: append([]base.Uint128(nil), sw.Targets.Values...), Targets: append([]mir.BasicBlock(nil), sw.Targets.Targets...)},
			})
			break
		}
	}
	return opts
}

// branchValueInfo returns the constant and the place of a comparison of
// an unmodified integer or char place with a constant (rustc
// find_branch_value_info).
func branchValueInfo(left, right *mir.Operand, ssa *ssaLocals) (mir.Scalar, *ty.Ty, mir.Place, bool) {
	var c *mir.ConstOperand
	var place mir.Place
	switch {
	case left.Kind == mir.OpConstant && right.IsPlace():
		c, place = left.Const, right.Place
	case left.IsPlace() && right.Kind == mir.OpConstant:
		c, place = right.Const, left.Place
	default:
		return mir.Scalar{}, nil, mir.Place{}, false
	}
	// The place must not be modified.
	if !ssa.isSsa(place.Local) || !place.IsStableOffset() {
		return mir.Scalar{}, nil, mir.Place{}, false
	}
	t := c.Ty()
	// Floats cannot be switched on.
	if !t.IsIntegral() && !t.IsChar() {
		return mir.Scalar{}, nil, mir.Place{}, false
	}
	s, ok := c.Const.TryToScalar()
	if !ok {
		return mir.Scalar{}, nil, mir.Place{}, false
	}
	return s, t, place, true
}
