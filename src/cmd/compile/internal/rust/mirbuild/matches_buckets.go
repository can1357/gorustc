package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/thir"
)

// Port of rustc_mir_build/src/builder/matches/buckets.rs: partitioning
// candidates by test outcome.

// targetCandidates is rustc's FxIndexMap<TestBranch, Vec<&mut Candidate>>:
// branches in insertion order, with an index for lookup.
// Instances are recycled through Builder.getTargets/putTargets.
type targetCandidates struct {
	branches []testBranch
	cands    [][]*candidate
	index    map[testBranch]int
	// blocks is testCandidates' scratch for the branch blocks.
	blocks []branchBlock
}

func (b *Builder) getTargets() *targetCandidates {
	fl := &b.s.targets
	if n := len(*fl); n > 0 {
		t := (*fl)[n-1]
		*fl = (*fl)[:n-1]
		return t
	}
	return &targetCandidates{}
}

func (b *Builder) putTargets(t *targetCandidates) {
	for i := range t.cands {
		clear(t.cands[i])
		t.cands[i] = t.cands[i][:0]
	}
	t.branches, t.cands, t.blocks = t.branches[:0], t.cands[:0], t.blocks[:0]
	clear(t.index)
	b.s.targets = append(b.s.targets, t)
}

func (t *targetCandidates) get(br testBranch) ([]*candidate, bool) {
	i, ok := t.index[br]
	if !ok {
		return nil, false
	}
	return t.cands[i], true
}

func (t *targetCandidates) push(br testBranch, c *candidate) {
	i, ok := t.index[br]
	if !ok {
		if t.index == nil {
			t.index = make(map[testBranch]int)
		}
		i = len(t.branches)
		t.index[br] = i
		t.branches = append(t.branches, br)
		if len(t.cands) < cap(t.cands) {
			t.cands = t.cands[:len(t.cands)+1]
		} else {
			t.cands = append(t.cands, nil)
		}
	}
	t.cands[i] = append(t.cands[i], c)
}

// partitionCandidatesIntoBuckets puts each leading candidate that matches
// in exactly one outcome of test into that outcome's bucket, removing the
// match pairs the outcome entails, and stops at the first candidate the
// test does not usefully apply to. It returns the buckets and the
// remaining candidates.
func (b *Builder) partitionCandidatesIntoBuckets(matchPlace mir.Place, t *test, candidates []*candidate) (*targetCandidates, []*candidate) {
	targets := b.getTargets()
	total := len(candidates)
	for len(candidates) > 0 {
		br, ok := b.chooseBucketForCandidate(matchPlace, t, candidates[0], targets)
		if !ok {
			break
		}
		targets.push(br, candidates[0])
		candidates = candidates[1:]
	}
	if total == len(candidates) {
		base.Bugf("mirbuild: test did not apply to the first candidate")
	}
	return targets, candidates
}

// rangeEq is PartialEq on PatRange.
func rangeEq(a, b *thir.PatRange) bool {
	if a == b {
		return true
	}
	return a.Ty == b.Ty && a.End == b.End && boundaryEq(a.Lo, b.Lo) && boundaryEq(a.Hi, b.Hi)
}

func boundaryEq(a, b thir.PatRangeBoundary) bool {
	if a.Kind != b.Kind {
		return false
	}
	return a.Kind != thir.BoundaryFinite || a.Value.Leaf() == b.Value.Leaf()
}

// chooseBucketForCandidate returns the outcome of test in which c can
// match, if exactly one, and removes the match pair the outcome fully
// entails (adding its sub-pairs).
func (b *Builder) chooseBucketForCandidate(testPlace mir.Place, t *test, c *candidate, prior *targetCandidates) (testBranch, bool) {
	idx := -1
	for i := range c.matchPairs {
		if mp := &c.matchPairs[i]; !mp.isOr && mp.place == testPlace {
			idx = i
			break
		}
	}
	if idx < 0 {
		return testBranch{}, false
	}
	tc := &c.matchPairs[idx].testableCase

	fullyMatched := false
	var ret testBranch
	ok := false
	switch {
	case t.kind.tag == testSwitch && tc.kind == caseVariant:
		if tc.adtDef != t.kind.adtDef {
			base.Bugf("mirbuild: variant switch on mismatched ADTs")
		}
		fullyMatched = true
		ret, ok = testBranch{kind: branchVariant, variant: tc.variantIndex}, true

	case t.kind.tag == testSwitchInt && tc.kind == caseConstant && tc.constKind == constIntOrChar:
		value := tc.value
		conflict := false
		if fails, has := prior.get(failureBranch); has {
		outer:
			for _, pc := range fails {
				for j := range pc.matchPairs {
					mp := &pc.matchPairs[j]
					if !mp.isOr && mp.place == testPlace && mp.testableCase.kind == caseRange {
						in, known := mp.testableCase.rng.Contains(value)
						if !known || in {
							conflict = true
							break outer
						}
					}
				}
			}
		}
		if !conflict {
			fullyMatched = true
			ret, ok = testBranch{kind: branchConstant, value: value}, true
		}

	case t.kind.tag == testSwitchInt && tc.kind == caseRange:
		notContained := true
		for _, br := range prior.branches {
			if br.kind != branchConstant {
				continue
			}
			in, known := tc.rng.Contains(br.value)
			if !(known && !in) {
				notContained = false
				break
			}
		}
		if notContained {
			ret, ok = failureBranch, true
		}

	case t.kind.tag == testIf && tc.kind == caseConstant && tc.constKind == constBool:
		fullyMatched = true
		v, isBool := tc.value.TryToBool()
		if !isBool {
			base.Bugf("mirbuild: expected boolean value but got %v", tc.value)
		}
		ret, ok = failureBranch, true
		if v {
			ret = successBranch
		}

	case t.kind.tag == testSliceLen && tc.kind == caseSlice:
		testLen, patLen := t.kind.len, tc.sliceLen
		cmp := 0
		if testLen < patLen {
			cmp = -1
		} else if testLen > patLen {
			cmp = 1
		}
		patEq := tc.sliceOp == sliceLenEqual
		if t.kind.op == sliceLenEqual {
			switch {
			case cmp == 0 && patEq:
				fullyMatched = true
				ret, ok = successBranch, true
			case cmp < 0:
				ret, ok = failureBranch, true
			case !patEq:
				// test `len == n`, pattern `len >= m` with m <= n.
			default:
				ret, ok = failureBranch, true
			}
		} else {
			switch {
			case cmp == 0 && !patEq:
				fullyMatched = true
				ret, ok = successBranch, true
			case cmp < 0 || (cmp == 0 && patEq):
				ret, ok = successBranch, true
			case cmp > 0 && patEq:
				ret, ok = failureBranch, true
			}
		}

	case t.kind.tag == testRange && tc.kind == caseRange:
		if rangeEq(t.kind.rng, tc.rng) {
			fullyMatched = true
			ret, ok = successBranch, true
		} else {
			overlap, known := t.kind.rng.Overlaps(tc.rng)
			if !known {
				return testBranch{}, false
			}
			if !overlap {
				ret, ok = failureBranch, true
			}
		}

	case t.kind.tag == testRange && tc.kind == caseConstant && (tc.constKind == constBool || tc.constKind == constIntOrChar || tc.constKind == constFloat):
		in, known := t.kind.rng.Contains(tc.value)
		if !known {
			return testBranch{}, false
		}
		if !in {
			ret, ok = failureBranch, true
		}

	case t.kind.tag == testStringEq && tc.kind == caseConstant && tc.constKind == constString,
		t.kind.tag == testScalarEq && tc.kind == caseConstant && (tc.constKind == constFloat || tc.constKind == constOther):
		if t.kind.value == tc.value {
			fullyMatched = true
			ret, ok = successBranch, true
		} else {
			ret, ok = failureBranch, true
		}

	case t.kind.tag == testDeref && tc.kind == caseDeref && t.kind.temp == tc.temp:
		fullyMatched = true
		ret, ok = successBranch, true

	case t.kind.tag == testNever:
		fullyMatched = true
		ret, ok = successBranch, true
	}

	if fullyMatched {
		mp := c.matchPairs[idx]
		if mp.isOr {
			base.Bugf("mirbuild: match pair must have been refutable")
		}
		mps := make([]matchPairTree, 0, len(c.matchPairs)-1+len(mp.subpairs))
		mps = append(mps, c.matchPairs[:idx]...)
		mps = append(mps, c.matchPairs[idx+1:]...)
		mps = append(mps, mp.subpairs...)
		c.matchPairs = mps
		c.sortMatchPairs()
	}
	return ret, ok
}
