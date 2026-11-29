package mir

import (
	"slices"
	"testing"

	"cmd/compile/internal/rust/base"
)

func blk(k TerminatorKind) BasicBlockData { return BasicBlockData{Terminator: &Terminator{Kind: k}} }

func cleanupBlk(k TerminatorKind) BasicBlockData {
	return BasicBlockData{Terminator: &Terminator{Kind: k}, IsCleanup: true}
}

func sw(values []uint64, targets []BasicBlock, otherwise BasicBlock) *SwitchInt {
	vs := make([]base.Uint128, len(values))
	for i, v := range values {
		vs[i] = base.U128From64(v)
	}
	return &SwitchInt{Discr: CopyOf(PlaceFromLocal(1)), Targets: NewSwitchTargets(vs, targets, otherwise)}
}

// loopBody: bb0 -> bb1; bb1 switch [0: bb3, otherwise: bb2]; bb2 -> bb1;
// bb3 return.
func loopBody() *Body {
	return NewCfgOnlyBody([]BasicBlockData{
		blk(&Goto{Target: 1}),
		blk(sw([]uint64{0}, []BasicBlock{3}, 2)),
		blk(&Goto{Target: 1}),
		blk(&Return{}),
	})
}

// cleanupBody: a switch to a call and a drop sharing return and cleanup
// edges, an unreachable arm, a cleanup chain, and an unreachable block.
func cleanupBody() *Body {
	return NewCfgOnlyBody([]BasicBlockData{
		blk(sw([]uint64{1, 2}, []BasicBlock{1, 2}, 3)),
		blk(&Call{Func: CopyOf(PlaceFromLocal(1)), Destination: ReturnPlaceP, Target: 4, Unwind: UnwindActionCleanup(5)}),
		blk(&Drop{Place: PlaceFromLocal(2), Target: 4, Unwind: UnwindActionCleanup(5), Drop: NoBlock}),
		blk(&Unreachable{}),
		blk(&Return{}),
		cleanupBlk(&Drop{Place: PlaceFromLocal(2), Target: 6, Unwind: UnwindActionTerminate(TerminateInCleanup), Drop: NoBlock}),
		cleanupBlk(&UnwindResume{}),
		blk(&Goto{Target: 4}),
	})
}

// coroutineBody: a state switch, a yield with a drop edge, an assert with
// a cleanup edge, a resumed-after-completion assert and coroutine_drop.
func coroutineBody() *Body {
	return NewCfgOnlyBody([]BasicBlockData{
		blk(sw([]uint64{0, 1}, []BasicBlock{1, 5}, 6)),
		blk(&Yield{Value: CopyOf(PlaceFromLocal(1)), Resume: 2, ResumeArg: PlaceFromLocal(2), Drop: 4}),
		blk(&Assert{Cond: CopyOf(PlaceFromLocal(3)), Expected: true, Msg: &AssertKind{Kind: AssertNullPointerDereference}, Target: 3, Unwind: UnwindActionCleanup(7)}),
		blk(&Return{}),
		blk(&CoroutineDrop{}),
		blk(&Assert{Cond: CopyOf(PlaceFromLocal(3)), Msg: &AssertKind{Kind: AssertResumedAfterReturn}, Target: 6, Unwind: UnwindActionContinue}),
		blk(&Unreachable{}),
		cleanupBlk(&UnwindResume{}),
	})
}

func bbs(xs ...BasicBlock) []BasicBlock { return xs }

func TestTraversalOrders(t *testing.T) {
	cases := []struct {
		name           string
		body           *Body
		pre, post, rpo []BasicBlock
		unreachable    []BasicBlock
		preds          [][]BasicBlock
		idom           []BasicBlock
		cyclic         bool
	}{
		{"loop", loopBody(), bbs(0, 1, 2, 3), bbs(2, 3, 1, 0), bbs(0, 1, 3, 2), nil,
			[][]BasicBlock{nil, {0, 2}, {1}, {1}}, bbs(NoBlock, 0, 1, 1), true},
		{"cleanup", cleanupBody(), bbs(0, 3, 2, 5, 6, 4, 1), bbs(3, 6, 5, 4, 2, 1, 0), bbs(0, 1, 2, 4, 5, 6, 3), bbs(7),
			[][]BasicBlock{nil, {0}, {0}, {0}, {1, 2, 7}, {1, 2}, {5}, nil}, bbs(NoBlock, 0, 0, 0, 0, 0, 5, NoBlock), false},
		{"coroutine", coroutineBody(), bbs(0, 6, 5, 1, 4, 2, 7, 3), bbs(6, 5, 4, 7, 3, 2, 1, 0), bbs(0, 1, 2, 3, 7, 4, 5, 6), nil,
			[][]BasicBlock{nil, {0}, {1}, {2}, {1}, {0}, {0, 5}, {2}}, bbs(NoBlock, 0, 1, 2, 1, 0, 0, 2), false},
	}
	for _, c := range cases {
		b := &c.body.BasicBlocks
		if got := Preorder(b); !slices.Equal(got, c.pre) {
			t.Errorf("%s: preorder %v, want %v", c.name, got, c.pre)
		}
		if got := Postorder(b); !slices.Equal(got, c.post) {
			t.Errorf("%s: postorder %v, want %v", c.name, got, c.post)
		}
		if got := b.ReversePostorder(); !slices.Equal(got, c.rpo) {
			t.Errorf("%s: rpo %v, want %v", c.name, got, c.rpo)
		}
		reach := ReachableBlocks(b)
		for i, r := range reach {
			if r == slices.Contains(c.unreachable, BasicBlock(i)) {
				t.Errorf("%s: bb%d reachable=%v", c.name, i, r)
			}
		}
		preds := b.Predecessors()
		for i := range preds {
			if !slices.Equal(preds[i], c.preds[i]) {
				t.Errorf("%s: preds(bb%d) = %v, want %v", c.name, i, preds[i], c.preds[i])
			}
		}
		d := b.Dominators()
		for i, want := range c.idom {
			bb := BasicBlock(i)
			if got := d.ImmediateDominator(bb); got != want {
				t.Errorf("%s: idom(bb%d) = %v, want %v", c.name, i, got, want)
			}
			if d.IsReachable(bb) == slices.Contains(c.unreachable, bb) {
				t.Errorf("%s: dominators reachability of bb%d", c.name, i)
			}
			if !d.IsReachable(bb) {
				continue
			}
			// a dominates b iff a is on b's idom chain.
			for j := range c.idom {
				a := BasicBlock(j)
				onChain := false
				for x := bb; x != NoBlock; x = d.ImmediateDominator(x) {
					if x == a {
						onChain = true
					}
				}
				if d.IsReachable(a) && d.Dominates(a, bb) != onChain {
					t.Errorf("%s: dominates(bb%d, bb%d) = %v", c.name, j, i, !onChain)
				}
				if d.IsReachable(a) && d.StrictlyDominates(a, bb) != (onChain && a != bb) {
					t.Errorf("%s: strictly_dominates(bb%d, bb%d) wrong", c.name, j, i)
				}
			}
		}
		if got := b.IsCfgCyclic(); got != c.cyclic {
			t.Errorf("%s: cyclic = %v", c.name, got)
		}
	}
}

func TestPathGraphDominators(t *testing.T) {
	one := NewCfgOnlyBody([]BasicBlockData{blk(&Return{})})
	d := one.BasicBlocks.Dominators()
	if d.ImmediateDominator(0) != NoBlock || !d.Dominates(0, 0) || d.StrictlyDominates(0, 0) {
		t.Errorf("single block dominators")
	}
	two := NewCfgOnlyBody([]BasicBlockData{blk(&Goto{Target: 1}), blk(&Return{})})
	d = two.BasicBlocks.Dominators()
	if d.ImmediateDominator(1) != 0 || !d.Dominates(0, 1) || d.Dominates(1, 0) {
		t.Errorf("two block dominators")
	}
}

func TestSuccessorsAndCacheInvalidation(t *testing.T) {
	b := cleanupBody()
	if got := b.BasicBlocks.Predecessors()[4]; !slices.Equal(got, bbs(1, 2, 7)) {
		t.Fatalf("preds %v", got)
	}
	blocks := b.BasicBlocks.Mut()
	SuccessorsMut(blocks[1].Terminator, func(s *BasicBlock) {
		if *s == 4 {
			*s = 3
		}
	})
	if got := b.BasicBlocks.Predecessors()[3]; !slices.Equal(got, bbs(0, 1)) {
		t.Errorf("after rewrite preds(bb3) = %v", got)
	}
	if got := Successors(blocks[1].Terminator); !slices.Equal(got, bbs(3, 5)) {
		t.Errorf("successors %v", got)
	}
	// Drop with unwind continue and an async drop edge: [target, drop].
	k := &Terminator{Kind: &Drop{Target: 1, Unwind: UnwindActionContinue, Drop: 2}}
	if got := Successors(k); !slices.Equal(got, bbs(1, 2)) {
		t.Errorf("drop successors %v", got)
	}
	// Call without target but with cleanup.
	k = &Terminator{Kind: &Call{Target: NoBlock, Unwind: UnwindActionCleanup(9)}}
	if got := Successors(k); !slices.Equal(got, bbs(9)) {
		t.Errorf("diverging call successors %v", got)
	}
	if s, ok := IdenticalSuccessor(&Terminator{Kind: sw([]uint64{1}, []BasicBlock{4}, 4)}); !ok || s != 4 {
		t.Errorf("identical successor")
	}
	asm := &Terminator{Kind: &InlineAsm{Targets: []BasicBlock{1, 2}, Unwind: UnwindActionCleanup(3)}}
	if got := Successors(asm); !slices.Equal(got, bbs(1, 2, 3)) {
		t.Errorf("asm successors %v", got)
	}
	var n int
	SuccessorsMut(asm, func(*BasicBlock) { n++ })
	if n != 3 || Unwind(asm).Block != 3 {
		t.Errorf("asm successors_mut/unwind")
	}
}

func TestSwitchTargets(t *testing.T) {
	s := NewSwitchTargets([]base.Uint128{base.U128From64(3)}, []BasicBlock{7}, 9)
	s.AddTarget(base.U128From64(5), 8)
	if !slices.Equal(s.Targets, bbs(7, 8, 9)) || s.Otherwise() != 9 {
		t.Fatalf("targets %v", s.Targets)
	}
	if s.TargetForValue(base.U128From64(5)) != 8 || s.TargetForValue(base.U128From64(6)) != 9 {
		t.Errorf("TargetForValue")
	}
	if !s.IsDistinct() {
		t.Errorf("IsDistinct")
	}
	st := StaticIf(base.U128From64(0), 1, 2)
	v, then, els, ok := st.AsStaticIf()
	if !ok || !v.IsZero() || then != 1 || els != 2 {
		t.Errorf("AsStaticIf")
	}
}
