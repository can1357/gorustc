package mirxform

// Port of rustc_mir_transform/src/ssa_range_prop.rs.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passSsaRangePropagation propagates the ranges SSA places are known to
// have where an assume, an assert or a switch dominates their use, and
// replaces uses of places whose range is a single value by that constant
// (rustc SsaRangePropagation).
var passSsaRangePropagation = &pass{name: "SsaRangePropagation", run: ssaRangePropagation, policy: mirOptLevelAtLeast(2)}

func ssaRangePropagation(tcx *middle.Ctxt, body *mir.Body) {
	env := bodyTypingEnv(tcx, body)
	s := &rangeSet{
		tcx:    tcx,
		env:    env,
		ssa:    newSsaLocals(tcx, body, env),
		decls:  body.LocalDecls,
		doms:   body.BasicBlocks.Dominators(),
		preds:  body.BasicBlocks.Predecessors(),
		ranges: map[mir.Place][]rangeAt{},
	}
	for _, bb := range body.BasicBlocks.ReversePostorder() {
		mir.WalkBasicBlockMut(s, body, bb)
	}
}

// rangeAt is a range known to hold from loc on.
type rangeAt struct {
	loc mir.Location
	r   layout.WrappingRange
}

// rangeSet holds the known ranges of SSA places (rustc RangeSet).
type rangeSet struct {
	mir.MutVisitorBase
	tcx    *middle.Ctxt
	env    ty.TypingEnv
	ssa    *ssaLocals
	decls  []mir.LocalDecl
	doms   *mir.Dominators
	preds  [][]mir.BasicBlock
	ranges map[mir.Place][]rangeAt
}

func (s *rangeSet) hasUniquePredecessor(bb mir.BasicBlock) bool { return len(s.preds[bb]) == 1 }

func (s *rangeSet) isSsa(p mir.Place) bool { return s.ssa.isSsa(p.Local) && p.IsStableOffset() }

// insertRange records that p is in r from loc on.
func (s *rangeSet) insertRange(p mir.Place, loc mir.Location, r layout.WrappingRange) {
	if !s.isSsa(p) {
		base.Bugf("mirxform: SsaRangePropagation: range of non-SSA place")
	}
	s.ranges[p] = append(s.ranges[p], rangeAt{loc, r})
}

// getRange returns the first recorded range of p whose location
// dominates loc.
func (s *rangeSet) getRange(p mir.Place, loc mir.Location) (layout.WrappingRange, bool) {
	for _, ra := range s.ranges[p] {
		if locationDominates(ra.loc, loc, s.doms) {
			return ra.r, true
		}
	}
	return layout.WrappingRange{}, false
}

func (s *rangeSet) tryAsConstant(p mir.Place, loc mir.Location) (*mir.ConstOperand, bool) {
	r, ok := s.getRange(p, loc)
	if !ok || r.Start != r.End {
		return nil, false
	}
	t := mirutil.PlaceTyOf(s.tcx, s.decls, p).Ty
	l, err := s.tcx.LayoutOf(s.env, t)
	if err != nil {
		return nil, false
	}
	v := mir.ScalarValue(mir.ScalarFromUint(r.Start, uint8(l.Size)))
	return &mir.ConstOperand{Const: mir.ValConst(v, t)}, true
}

func (s *rangeSet) VisitOperand(op *mir.Operand, loc mir.Location) {
	if !op.IsPlace() {
		return
	}
	if c, ok := s.tryAsConstant(op.Place, loc); ok {
		*op = mir.ConstantOf(c)
	}
}

func (s *rangeSet) VisitStatement(st *mir.Statement, loc mir.Location) {
	mir.SuperStatementMut(s, st, loc)
	if st.Kind == mir.StmtIntrinsic && st.Intrinsic.Kind == mir.IntrinsicAssume {
		if op := st.Intrinsic.Src; op.IsPlace() && s.isSsa(op.Place) {
			s.insertRange(op.Place, loc.Successor(), layout.WrappingRange{Start: base.U128From64(1), End: base.U128From64(1)})
		}
	}
}

func (s *rangeSet) VisitTerminator(t *mir.Terminator, loc mir.Location) {
	mir.SuperTerminatorMut(s, t, loc)
	switch k := t.Kind.(type) {
	case *mir.Assert:
		if !k.Cond.IsPlace() || !s.isSsa(k.Cond.Place) {
			return
		}
		succ := mir.Location{Block: k.Target}
		// Built-in overflow checks may be lowered without them: do not
		// learn from them.
		if locationStrictlyDominates(loc, succ, s.doms) && !k.Msg.IsOptionalOverflowCheck() {
			v := base.U128From64(0)
			if k.Expected {
				v = base.U128From64(1)
			}
			s.insertRange(k.Cond.Place, succ, layout.WrappingRange{Start: v, End: v})
		}
	case *mir.SwitchInt:
		if !k.Discr.IsPlace() || !s.isSsa(k.Discr.Place) || len(k.Targets.Targets) >= 16 {
			return
		}
		place := k.Discr.Place
		nvals := len(k.Targets.Values)
		for i, v := range k.Targets.Values {
			target := k.Targets.Targets[i]
			distinct := true
			for j := range nvals {
				if j != i && k.Targets.Targets[j] == target {
					distinct = false
					break
				}
			}
			if !distinct {
				continue
			}
			if s.hasUniquePredecessor(target) {
				if target == loc.Block {
					base.Bugf("mirxform: SsaRangePropagation: switch to its own block")
				}
				s.insertRange(place, mir.Location{Block: target}, layout.WrappingRange{Start: v, End: v})
			}
		}
		otherwise := k.Targets.Otherwise()
		if mirutil.PlaceTyOf(s.tcx, s.decls, place).Ty.IsBool() && nvals == 1 && s.hasUniquePredecessor(otherwise) {
			if otherwise == loc.Block {
				base.Bugf("mirxform: SsaRangePropagation: switch to its own block")
			}
			r := layout.WrappingRange{}
			if k.Targets.Values[0].IsZero() {
				r = layout.WrappingRange{Start: base.U128From64(1), End: base.U128From64(1)}
			}
			s.insertRange(place, mir.Location{Block: otherwise}, r)
		}
	}
}
