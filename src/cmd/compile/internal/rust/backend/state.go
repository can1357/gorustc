package backend

import (
	"strconv"
	"sync"

	"cmd/compile/internal/ssa"
	"cmd/compile/internal/types"
)

// This file holds the per-function scratch state of FunctionBuilders,
// recycled across functions so that building a function allocates little
// besides the SSA and IR objects it produces.

// fbState is the reusable state of one FunctionBuilder.
type fbState struct {
	cache     ssa.Cache
	varTypes  []Type
	defs      valueTable // (block, variable) -> latest value in the block
	startVals valueTable // (block, variable) -> value on entry to the block
	fwdRefs   []fwdRef
	reachable []bool
	stack     []*ssa.Block
	blocks    []*Block
	slabs     [][]Block // Block structs, handed out in order
	slab, off int       // next free Block: slabs[slab][off]
}

// blockSlabSize is the number of Blocks allocated at a time.
const blockSlabSize = 64

// freeStates holds the states of finished builders. Unlike a sync.Pool it
// is not emptied by garbage collections; it holds at most as many states
// as builders were ever live at once.
var freeStates struct {
	mu   sync.Mutex
	list []*fbState
}

func getState() *fbState {
	freeStates.mu.Lock()
	var st *fbState
	if n := len(freeStates.list); n > 0 {
		st = freeStates.list[n-1]
		freeStates.list[n-1] = nil
		freeStates.list = freeStates.list[:n-1]
	}
	freeStates.mu.Unlock()
	if st == nil {
		st = new(fbState)
	}
	st.cache.Reset()
	st.defs.reset()
	st.startVals.reset()
	st.slab, st.off = 0, 0
	return st
}

func putState(st *fbState) {
	freeStates.mu.Lock()
	freeStates.list = append(freeStates.list, st)
	freeStates.mu.Unlock()
}

// newBlock returns a zeroed Block.
func (st *fbState) newBlock() *Block {
	if st.slab < len(st.slabs) && st.off == blockSlabSize {
		st.slab, st.off = st.slab+1, 0
	}
	if st.slab == len(st.slabs) {
		st.slabs = append(st.slabs, make([]Block, blockSlabSize))
	}
	b := &st.slabs[st.slab][st.off]
	st.off++
	*b = Block{}
	return b
}

// valueTable maps (block ID, variable) pairs to SSA values: an
// open-addressing hash table cleared in constant time by bumping a
// generation number.
type valueTable struct {
	keys []uint64
	vals []*ssa.Value
	gens []uint32
	gen  uint32
	n    int
}

func (t *valueTable) reset() {
	t.n = 0
	t.gen++
	if t.gen == 0 { // wrapped: stale entries could look current
		clear(t.gens)
		t.gen = 1
	}
	if len(t.keys) > 1<<16 {
		// Do not keep a huge table alive for the next small function.
		t.keys, t.vals, t.gens = nil, nil, nil
	}
}

func tableKey(b *ssa.Block, v Variable) uint64 { return uint64(b.ID)<<32 | uint64(uint32(v)) }

func (t *valueTable) slot(k uint64) int {
	mask := len(t.keys) - 1
	i := int((k*0x9e3779b97f4a7c15)>>32) & mask
	for t.gens[i] == t.gen && t.keys[i] != k {
		i = (i + 1) & mask
	}
	return i
}

func (t *valueTable) get(b *ssa.Block, v Variable) *ssa.Value {
	if t.n == 0 {
		return nil
	}
	i := t.slot(tableKey(b, v))
	if t.gens[i] != t.gen {
		return nil
	}
	return t.vals[i]
}

func (t *valueTable) set(b *ssa.Block, v Variable, val *ssa.Value) {
	if 2*(t.n+1) > len(t.keys) {
		t.grow()
	}
	k := tableKey(b, v)
	i := t.slot(k)
	if t.gens[i] != t.gen {
		t.n++
		t.gens[i], t.keys[i] = t.gen, k
	}
	t.vals[i] = val
}

func (t *valueTable) grow() {
	keys, vals, gens, gen := t.keys, t.vals, t.gens, t.gen
	n := max(64, 2*len(keys))
	t.keys, t.vals, t.gens = make([]uint64, n), make([]*ssa.Value, n), make([]uint32, n)
	t.gen = 1
	for i, g := range gens {
		if g == gen {
			j := t.slot(keys[i])
			t.gens[j], t.keys[j], t.vals[j] = t.gen, keys[i], vals[i]
		}
	}
}

// localSyms interns the symbols of compiler-generated local names (the
// same names recur in every function).
var localSyms struct {
	mu sync.Mutex
	m  map[localSymKey]*types.Sym
}

type localSymKey struct {
	prefix string
	idx    int
}

// localSym returns the symbol for a compiler-generated local name.
func localSym(prefix string, idx int) *types.Sym {
	k := localSymKey{prefix, idx}
	localSyms.mu.Lock()
	defer localSyms.mu.Unlock()
	s := localSyms.m[k]
	if s == nil {
		if localSyms.m == nil {
			localSyms.m = make(map[localSymKey]*types.Sym)
		}
		s = &types.Sym{Name: prefix + strconv.Itoa(idx), Pkg: types.LocalPkg}
		localSyms.m[k] = s
	}
	return s
}

// memBlocks interns the memory-block types of stack slots and memory
// parameters.
var memBlocks struct {
	mu sync.Mutex
	m  map[[2]int64]*types.Type
}

// memBlock returns the type of an untyped memory block of the given size
// and alignment.
func memBlock(size, align int64) *types.Type {
	k := [2]int64{size, align}
	memBlocks.mu.Lock()
	defer memBlocks.mu.Unlock()
	t := memBlocks.m[k]
	if t == nil {
		if memBlocks.m == nil {
			memBlocks.m = make(map[[2]int64]*types.Type)
		}
		t = types.NewMemBlock(size, align)
		memBlocks.m[k] = t
	}
	return t
}
