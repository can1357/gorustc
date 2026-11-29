package mirbuild

import (
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// Allocation discipline of MIR building (perf design R4): the builder's
// transient state (scope stacks, drop trees, block context, maps, match
// lowering scratch) lives in a scratch value recycled across bodies through
// a sync.Pool, and the nodes of the result (terminator kinds, rvalues,
// constant operands, operand lists, and the block/statement/local arrays)
// are carved out of typed chunks owned by that scratch, so that building a
// body allocates O(1) objects beyond what the chunks amortize. Chunks are
// shared by the bodies built through one scratch; a chunk stays reachable
// as long as one of those bodies does.

// slab hands out pointers to elements of chunked backing arrays. Elements
// are never reused, so pointers stay valid for the lifetime of the chunk.
type slab[T any] struct{ buf []T }

const (
	slabMinChunk = 32
	slabMaxChunk = 1024
)

func (s *slab[T]) grow(n int) {
	c := 2 * cap(s.buf)
	if c < slabMinChunk {
		c = slabMinChunk
	}
	if c > slabMaxChunk {
		c = slabMaxChunk
	}
	if c < n {
		c = n
	}
	s.buf = make([]T, 0, c)
}

// put stores v in the slab and returns its address.
func (s *slab[T]) put(v T) *T {
	if len(s.buf) == cap(s.buf) {
		s.grow(1)
	}
	n := len(s.buf)
	s.buf = append(s.buf, v)
	return &s.buf[n]
}

// slice returns a zeroed slice of n elements with capacity n (appending to
// it copies).
func (s *slab[T]) slice(n int) []T {
	if n == 0 {
		return nil
	}
	if cap(s.buf)-len(s.buf) < n {
		s.grow(n)
	}
	l := len(s.buf)
	s.buf = s.buf[:l+n]
	return s.buf[l : l+n : l+n]
}

// copyOf returns a copy of v in the slab, with capacity len(v).
func (s *slab[T]) copyOf(v []T) []T {
	out := s.slice(len(v))
	copy(out, v)
	return out
}

// tslab allocates transient builder data (match candidates and trees)
// from chunks reused across bodies: reset rewinds it at the start of each
// body, so nothing it hands out may reach the result.
type tslab[T any] struct {
	chunks [][]T
	ci     int
}

func (s *tslab[T]) reset() {
	for i := 0; i <= s.ci && i < len(s.chunks); i++ {
		clear(s.chunks[i])
		s.chunks[i] = s.chunks[i][:0]
	}
	s.ci = 0
}

// slice returns n zeroed elements with capacity n.
func (s *tslab[T]) slice(n int) []T {
	if n == 0 {
		return nil
	}
	for ; s.ci < len(s.chunks); s.ci++ {
		c := s.chunks[s.ci]
		if l := len(c); cap(c)-l >= n {
			s.chunks[s.ci] = c[:l+n]
			return c[l : l+n : l+n]
		}
		if s.ci+1 < len(s.chunks) {
			// Leave the chunk; the next one starts empty.
			continue
		}
		break
	}
	size := slabMaxChunk
	if n > size {
		size = n
	}
	c := make([]T, n, size)
	s.chunks = append(s.chunks, c)
	s.ci = len(s.chunks) - 1
	return c[:n:n]
}

func (s *tslab[T]) put(v T) *T {
	p := &s.slice(1)[0]
	*p = v
	return p
}

// resultArena allocates the nodes of built bodies.
type resultArena struct {
	gotos      slab[mir.Goto]
	switches   slab[mir.SwitchInt]
	drops      slab[mir.Drop]
	calls      slab[mir.Call]
	asserts    slab[mir.Assert]
	assertMsgs slab[mir.AssertKind]
	yields     slab[mir.Yield]
	terms      slab[mir.Terminator]

	uses      slab[mir.Use]
	refs      slab[mir.Ref]
	rawPtrs   slab[mir.RawPtr]
	casts     slab[mir.Cast]
	binOps    slab[mir.BinaryOp]
	unOps     slab[mir.UnaryOp]
	discrs    slab[mir.Discriminant]
	aggs      slab[mir.Aggregate]
	aggKinds  slab[mir.AggregateKind]
	repeats   slab[mir.Repeat]
	consts    slab[mir.ConstOperand]
	operands  slab[mir.Operand]
	args      slab[mir.Spanned[mir.Operand]]
	bbs       slab[mir.BasicBlock]
	u128s     slab[base.Uint128]
	stmts     slab[mir.Statement]
	blocks    slab[mir.BasicBlockData]
	locals    slab[mir.LocalDecl]
	scopes    slab[mir.SourceScopeData]
	debugInfo slab[mir.VarDebugInfo]
}

// scratch is the reusable state of one Builder.
type scratch struct {
	// b is the builder itself, reset for each body.
	b     Builder
	arena resultArena

	cfg       cfg
	locals    []mir.LocalDecl
	srcScopes []mir.SourceScopeData
	debug     []mir.VarDebugInfo
	lintRoots []hir.HirId
	lintCache []bool

	scopes    scopes
	letScopes []thir.Scope
	targets   []*targetCandidates

	cands      tslab[candidate]
	candPtrs   tslab[*candidate]
	branches   tslab[matchTreeBranch]
	interPats  tslab[interPat]
	ctx        blockContext
	guard      []guardFrame
	varIndices map[thir.LocalVarId]localsForNode
	fixedTemps map[thir.ExprId]mir.Local
	needDrop   map[*ty.Ty]bool
	isCopy     map[*ty.Ty]bool

	// u128Buf, bbBuf and opBuf are short-lived buffers for building
	// operand lists and switch targets before they are copied into the
	// arena.
	u128Buf []base.Uint128
	bbBuf   []mir.BasicBlock
	opBuf   []mir.Operand
	hasBuf  []bool
}

var scratchPool = sync.Pool{New: func() any { return &scratch{} }}
