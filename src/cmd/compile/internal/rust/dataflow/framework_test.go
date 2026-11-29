package dataflow

import (
	"math/rand/v2"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
)

// genKill is a test analysis over k facts (fact i is local i):
// StorageLive(i) gens i, StorageDead(i) kills it, a Call kills its
// destination local in its primary effect and gens it on return, and the
// start block begins with fact 0.
type genKill struct {
	AnalysisDefaults[*DenseBitSet[uint32]]
	dir Direction
	k   int
}

func (g *genKill) Direction() Direction { return g.dir }

func (g *genKill) BottomValue(*mir.Body) *DenseBitSet[uint32] { return NewDenseBitSet[uint32](g.k) }

func (g *genKill) InitializeStartBlock(_ *mir.Body, s *DenseBitSet[uint32]) {
	if g.dir == Forward {
		s.Insert(0)
	}
}

func (g *genKill) ApplyPrimaryStatementEffect(s *DenseBitSet[uint32], st *mir.Statement, _ mir.Location) {
	switch st.Kind {
	case mir.StmtStorageLive:
		s.Gen(uint32(st.Local))
	case mir.StmtStorageDead:
		s.Kill(uint32(st.Local))
	}
}

func (g *genKill) ApplyPrimaryTerminatorEffect(s *DenseBitSet[uint32], t *mir.Terminator, _ mir.Location) {
	if c, ok := t.Kind.(*mir.Call); ok {
		s.Kill(uint32(c.Destination.Local))
	}
}

func (g *genKill) ApplyCallReturnEffect(s *DenseBitSet[uint32], _ mir.BasicBlock, p CallReturnPlaces) {
	p.ForEach(func(pl mir.Place) { s.Gen(uint32(pl.Local)) })
}

func randomBody(rng *rand.Rand, k int) *mir.Body {
	n := 1 + rng.IntN(12)
	blocks := make([]mir.BasicBlockData, n)
	bb := func() mir.BasicBlock { return mir.BasicBlock(rng.IntN(n)) }
	for i := range blocks {
		for range rng.IntN(4) {
			l := mir.Local(rng.IntN(k))
			if rng.IntN(2) == 0 {
				blocks[i].Statements = append(blocks[i].Statements, mir.NewStorageLive(mir.SourceInfo{}, l))
			} else {
				blocks[i].Statements = append(blocks[i].Statements, mir.NewStorageDead(mir.SourceInfo{}, l))
			}
		}
		var kind mir.TerminatorKind
		switch rng.IntN(5) {
		case 0:
			kind = &mir.Goto{Target: bb()}
		case 1:
			nv := 1 + rng.IntN(3)
			vals := make([]base.Uint128, nv)
			tgts := make([]mir.BasicBlock, nv)
			for j := range vals {
				vals[j] = base.U128From64(uint64(j))
				tgts[j] = bb()
			}
			kind = &mir.SwitchInt{Discr: mir.CopyOf(mir.PlaceFromLocal(0)), Targets: mir.NewSwitchTargets(vals, tgts, bb())}
		case 2, 3:
			c := &mir.Call{Func: mir.CopyOf(mir.PlaceFromLocal(0)), Destination: mir.PlaceFromLocal(mir.Local(rng.IntN(k))),
				Target: mir.NoBlock, Unwind: mir.UnwindActionContinue}
			if rng.IntN(4) != 0 {
				c.Target = bb()
			}
			if rng.IntN(2) == 0 {
				c.Unwind = mir.UnwindActionCleanup(bb())
			}
			kind = c
		default:
			kind = &mir.Return{}
		}
		blocks[i].Terminator = &mir.Terminator{Kind: kind}
	}
	return mir.NewCfgOnlyBody(blocks)
}

// naiveTransfer applies the effects of block bd to s in direction dir.
func naiveTransfer(g *genKill, s *DenseBitSet[uint32], bb mir.BasicBlock, bd *mir.BasicBlockData) {
	if g.dir == Forward {
		for i := range bd.Statements {
			g.ApplyPrimaryStatementEffect(s, &bd.Statements[i], mir.Location{})
		}
		g.ApplyPrimaryTerminatorEffect(s, bd.Terminator, mir.Location{})
		return
	}
	g.ApplyPrimaryTerminatorEffect(s, bd.Terminator, mir.Location{})
	for i := len(bd.Statements) - 1; i >= 0; i-- {
		g.ApplyPrimaryStatementEffect(s, &bd.Statements[i], mir.Location{})
	}
}

// naiveFixpoint is round-robin iteration over all reachable blocks until
// nothing changes.
func naiveFixpoint(g *genKill, body *mir.Body) []*DenseBitSet[uint32] {
	n := body.BasicBlocks.Len()
	reach := mir.ReachableBlocks(&body.BasicBlocks)
	entry := make([]*DenseBitSet[uint32], n)
	for i := range entry {
		entry[i] = g.BottomValue(body)
	}
	g.InitializeStartBlock(body, entry[0])
	for changed := true; changed; {
		changed = false
		for b := range n {
			if !reach[b] {
				continue
			}
			bd := body.Block(mir.BasicBlock(b))
			if g.dir == Forward {
				s := entry[b].Clone()
				naiveTransfer(g, s, mir.BasicBlock(b), bd)
				c, isCall := bd.Terminator.Kind.(*mir.Call)
				for _, succ := range mir.Successors(bd.Terminator) {
					out := s
					if isCall && succ == c.Target && (c.Unwind.Kind != mir.UnwindCleanup || succ != c.Unwind.Block) {
						out = s.Clone()
						out.Gen(uint32(c.Destination.Local))
					}
					if isCall && succ == c.Target && c.Unwind.Kind == mir.UnwindCleanup && succ == c.Unwind.Block {
						// Same block reached by both edges: join both states.
						ret := s.Clone()
						ret.Gen(uint32(c.Destination.Local))
						changed = entry[succ].Union(ret) || changed
					}
					changed = entry[succ].Union(out) || changed
				}
			} else {
				// Backward: the entry state of b is the join over its
				// successors of their start states (with the call return
				// effect on a call's return edge).
				c, isCall := bd.Terminator.Kind.(*mir.Call)
				for _, succ := range mir.Successors(bd.Terminator) {
					s := entry[succ].Clone()
					naiveTransfer(g, s, succ, body.Block(succ))
					if isCall && succ == c.Target {
						s.Gen(uint32(c.Destination.Local))
					}
					changed = entry[b].Union(s) || changed
				}
			}
		}
	}
	return entry
}

func TestIterateToFixpointRandom(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 7))
	const k = 6
	for iter := range 3000 {
		body := randomBody(rng, k)
		for _, dir := range []Direction{Forward, Backward} {
			g := &genKill{dir: dir, k: k}
			res := IterateToFixpoint(g, body)
			want := naiveFixpoint(g, body)
			reach := mir.ReachableBlocks(&body.BasicBlocks)
			for b := range want {
				if reach[b] && !res.EntryStates[b].Equal(want[b]) {
					t.Fatalf("iter %d dir %d bb%d: got %v want %v\n%s", iter, dir, b,
						collect32(res.EntryStates[b]), collect32(want[b]), dumpCfg(body))
				}
			}
			checkCursor(t, rng, g, body, res)
		}
	}
}

func collect32(s *DenseBitSet[uint32]) []uint32 {
	var out []uint32
	for e := range s.All() {
		out = append(out, e)
	}
	return out
}

func dumpCfg(body *mir.Body) string {
	s := ""
	for i, bd := range body.BasicBlocks.All() {
		s += mir.BasicBlock(i).String() + ": "
		for _, st := range bd.Statements {
			s += st.Kind.Name() + "(" + st.Local.String() + ") "
		}
		s += bd.Terminator.Kind.Name()
		for _, succ := range mir.Successors(bd.Terminator) {
			s += " " + succ.String()
		}
		s += "\n"
	}
	return s
}

// recorder records the state after every primary effect.
type recorder struct {
	ResultsVisitorDefaults[*DenseBitSet[uint32]]
	after map[mir.Location][]uint32
	exit  map[mir.BasicBlock][]uint32
}

func (r *recorder) VisitAfterPrimaryStatementEffect(s *DenseBitSet[uint32], _ *mir.Statement, loc mir.Location) {
	r.after[loc] = collect32(s)
}

func (r *recorder) VisitAfterPrimaryTerminatorEffect(s *DenseBitSet[uint32], _ *mir.Terminator, loc mir.Location) {
	r.after[loc] = collect32(s)
}

func (r *recorder) VisitBlockExit(s *DenseBitSet[uint32], bb mir.BasicBlock) {
	r.exit[bb] = collect32(s)
}

// checkCursor compares random cursor seeks with a visitor walk.
func checkCursor(t *testing.T, rng *rand.Rand, g *genKill, body *mir.Body, res *Results[*DenseBitSet[uint32]]) {
	rec := &recorder{after: map[mir.Location][]uint32{}, exit: map[mir.BasicBlock][]uint32{}}
	VisitReachableResults(body, res, rec)
	var locs []mir.Location
	for loc := range rec.after {
		locs = append(locs, loc)
	}
	cur := res.Cursor(body)
	for range 3 * len(locs) {
		loc := locs[rng.IntN(len(locs))]
		cur.SeekAfterPrimaryEffect(loc)
		if got := collect32(cur.Get()); !equalU32(got, rec.after[loc]) {
			t.Fatalf("cursor at %v: got %v want %v", loc, got, rec.after[loc])
		}
		if rng.IntN(8) == 0 {
			cur.ApplyCustomEffect(func(_ Analysis[*DenseBitSet[uint32]], s *DenseBitSet[uint32]) { s.InsertAll() })
		}
		if rng.IntN(4) == 0 {
			if g.dir == Forward {
				cur.SeekToBlockEnd(loc.Block)
			} else {
				cur.SeekToBlockStart(loc.Block)
			}
			if got := collect32(cur.Get()); !equalU32(got, rec.exit[loc.Block]) {
				t.Fatalf("cursor at exit of %v: got %v want %v", loc.Block, got, rec.exit[loc.Block])
			}
		}
	}
}

func equalU32(a, b []uint32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
