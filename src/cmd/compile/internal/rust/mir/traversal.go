package mir

import "cmd/compile/internal/rust/base"

// AppendSuccessors appends the successors of t to dst in rustc's order
// (TerminatorKind::successors) and returns the extended slice.
func AppendSuccessors(dst []BasicBlock, t *Terminator) []BasicBlock {
	switch k := t.Kind.(type) {
	case *Goto:
		return append(dst, k.Target)
	case *SwitchInt:
		return append(dst, k.Targets.Targets...)
	case *UnwindResume, *UnwindTerminate, *Return, *Unreachable, *CoroutineDrop, *TailCall:
		return dst
	case *Drop:
		dst = append(dst, k.Target)
		if k.Unwind.Kind == UnwindCleanup {
			dst = append(dst, k.Unwind.Block)
		}
		if k.Drop != NoBlock {
			dst = append(dst, k.Drop)
		}
		return dst
	case *Call:
		if k.Target != NoBlock {
			dst = append(dst, k.Target)
		}
		if k.Unwind.Kind == UnwindCleanup {
			dst = append(dst, k.Unwind.Block)
		}
		return dst
	case *Assert:
		dst = append(dst, k.Target)
		if k.Unwind.Kind == UnwindCleanup {
			dst = append(dst, k.Unwind.Block)
		}
		return dst
	case *Yield:
		dst = append(dst, k.Resume)
		if k.Drop != NoBlock {
			dst = append(dst, k.Drop)
		}
		return dst
	case *InlineAsm:
		dst = append(dst, k.Targets...)
		if k.Unwind.Kind == UnwindCleanup {
			dst = append(dst, k.Unwind.Block)
		}
		return dst
	}
	base.Bugf("mir: successors of %T", t.Kind)
	return nil
}

// Successors returns the successors of t (rustc Terminator::successors).
func Successors(t *Terminator) []BasicBlock { return AppendSuccessors(nil, t) }

// SuccessorsMut calls f with a pointer to every successor field of t, in
// the order of [Successors] (rustc successors_mut).
func SuccessorsMut(t *Terminator, f func(*BasicBlock)) {
	switch k := t.Kind.(type) {
	case *Goto:
		f(&k.Target)
	case *SwitchInt:
		for i := range k.Targets.Targets {
			f(&k.Targets.Targets[i])
		}
	case *UnwindResume, *UnwindTerminate, *Return, *Unreachable, *CoroutineDrop, *TailCall:
	case *Drop:
		f(&k.Target)
		if k.Unwind.Kind == UnwindCleanup {
			f(&k.Unwind.Block)
		}
		if k.Drop != NoBlock {
			f(&k.Drop)
		}
	case *Call:
		if k.Target != NoBlock {
			f(&k.Target)
		}
		if k.Unwind.Kind == UnwindCleanup {
			f(&k.Unwind.Block)
		}
	case *Assert:
		f(&k.Target)
		if k.Unwind.Kind == UnwindCleanup {
			f(&k.Unwind.Block)
		}
	case *Yield:
		f(&k.Resume)
		if k.Drop != NoBlock {
			f(&k.Drop)
		}
	case *InlineAsm:
		for i := range k.Targets {
			f(&k.Targets[i])
		}
		if k.Unwind.Kind == UnwindCleanup {
			f(&k.Unwind.Block)
		}
	default:
		base.Bugf("mir: successors of %T", t.Kind)
	}
}

// IdenticalSuccessor returns the successor if t has at least one and all
// are the same block.
func IdenticalSuccessor(t *Terminator) (BasicBlock, bool) {
	var buf [4]BasicBlock
	s := AppendSuccessors(buf[:0], t)
	if len(s) == 0 {
		return NoBlock, false
	}
	for _, b := range s[1:] {
		if b != s[0] {
			return NoBlock, false
		}
	}
	return s[0], true
}

// Unwind returns a pointer to the unwind action of t, or nil if t cannot
// unwind (rustc unwind / unwind_mut).
func Unwind(t *Terminator) *UnwindAction {
	switch k := t.Kind.(type) {
	case *Call:
		return &k.Unwind
	case *Assert:
		return &k.Unwind
	case *Drop:
		return &k.Unwind
	case *InlineAsm:
		return &k.Unwind
	}
	return nil
}

// CallReturnPlaces calls f with every place written when t returns
// normally: a call's destination, a yield's resume argument, or an
// inline asm's output places.
func CallReturnPlaces(t *Terminator, f func(Place)) {
	switch k := t.Kind.(type) {
	case *Call:
		f(k.Destination)
	case *Yield:
		f(k.ResumeArg)
	case *InlineAsm:
		for i := range k.Operands {
			op := &k.Operands[i]
			if (op.Kind == AsmOpOut || op.Kind == AsmOpInOut) && op.HasPlace {
				f(op.Place)
			}
		}
	}
}

// Preorder returns the blocks reachable from the start block in preorder
// (rustc traversal::preorder: a worklist that pushes successors in order
// and pops the last one first).
func Preorder(b *BasicBlocks) []BasicBlock {
	return PreorderFrom(b, StartBlock)
}

// PreorderFrom is [Preorder] from root.
func PreorderFrom(b *BasicBlocks, root BasicBlock) []BasicBlock {
	n := b.Len()
	if n == 0 {
		return nil
	}
	visited := make([]bool, n)
	out := make([]BasicBlock, 0, n)
	work := []BasicBlock{root}
	for len(work) > 0 {
		bb := work[len(work)-1]
		work = work[:len(work)-1]
		if visited[bb] {
			continue
		}
		visited[bb] = true
		out = append(out, bb)
		if t := b.Get(bb).Terminator; t != nil {
			work = AppendSuccessors(work, t)
		}
	}
	return out
}

// Postorder returns the blocks reachable from the start block in
// postorder (rustc traversal::Postorder: successors are explored from the
// last one).
func Postorder(b *BasicBlocks) []BasicBlock {
	if b.Len() == 0 {
		return nil
	}
	var buf []BasicBlock
	return PostorderWith(b.Len(), StartBlock, func(bb BasicBlock) []BasicBlock {
		buf = AppendSuccessors(buf[:0], b.Get(bb).Term())
		return buf
	})
}

// PostorderWith is the postorder of a graph of n nodes from root, with
// successors given by succ (used by mirutil for mono-reachable traversal).
// The slice returned by succ is copied before succ is called again.
func PostorderWith(n int, root BasicBlock, succ func(BasicBlock) []BasicBlock) []BasicBlock {
	type frame struct {
		bb   BasicBlock
		succ []BasicBlock // remaining successors, consumed from the back
	}
	visited := make([]bool, n)
	out := make([]BasicBlock, 0, n)
	var stack []frame
	visit := func(bb BasicBlock) {
		if visited[bb] {
			return
		}
		visited[bb] = true
		stack = append(stack, frame{bb, append([]BasicBlock(nil), succ(bb)...)})
	}
	traverse := func() {
		for len(stack) > 0 {
			top := &stack[len(stack)-1]
			if len(top.succ) == 0 {
				return
			}
			s := top.succ[len(top.succ)-1]
			top.succ = top.succ[:len(top.succ)-1]
			visit(s)
		}
	}
	visit(root)
	traverse()
	for len(stack) > 0 {
		bb := stack[len(stack)-1].bb
		stack = stack[:len(stack)-1]
		out = append(out, bb)
		traverse()
	}
	return out
}

// ReachableBlocks returns, for each block, whether it is reachable from
// the start block (rustc reachable_as_bitset).
func ReachableBlocks(b *BasicBlocks) []bool {
	r := make([]bool, b.Len())
	for _, bb := range Preorder(b) {
		r[bb] = true
	}
	return r
}

// Dominators is the dominator tree of a CFG (rustc Dominators).
type Dominators struct {
	path  bool // 1-2 node path graph: block i is dominated by 0..i
	idom  []BasicBlock
	start []uint32
	end   []uint32
}

// ComputeDominators computes the dominators of b with the simple
// Lengauer-Tarjan algorithm (port of rustc_data_structures::graph::
// dominators).
func ComputeDominators(b *BasicBlocks) *Dominators {
	n := b.Len()
	if n == 1 {
		return &Dominators{path: true}
	}
	if n == 2 {
		for _, s := range Successors(b.Get(StartBlock).Term()) {
			if s == 1 {
				return &Dominators{path: true}
			}
		}
	}
	preds := b.Predecessors()

	const none = ^uint32(0)
	realToPre := make([]uint32, n)
	for i := range realToPre {
		realToPre[i] = none
	}
	preToReal := make([]BasicBlock, 0, n)
	parent := make([]uint32, 0, n)
	type frame struct {
		pre  uint32
		succ []BasicBlock
	}
	preToReal = append(preToReal, StartBlock)
	parent = append(parent, 0)
	realToPre[StartBlock] = 0
	stack := []frame{{0, Successors(b.Get(StartBlock).Term())}}
recurse:
	for len(stack) > 0 {
		f := &stack[len(stack)-1]
		for len(f.succ) > 0 {
			s := f.succ[0]
			f.succ = f.succ[1:]
			if realToPre[s] == none {
				p := uint32(len(preToReal))
				preToReal = append(preToReal, s)
				realToPre[s] = p
				parent = append(parent, f.pre)
				stack = append(stack, frame{p, Successors(b.Get(s).Term())})
				continue recurse
			}
		}
		stack = stack[:len(stack)-1]
	}

	reach := uint32(len(preToReal))
	idom := make([]uint32, reach)
	semi := make([]uint32, reach)
	label := make([]uint32, reach)
	for i := range semi {
		semi[i] = uint32(i)
		label[i] = uint32(i)
	}
	bucket := make([][]uint32, reach)
	lastlinked := none
	processed := func(v uint32) bool { return lastlinked != none && v >= lastlinked }
	var cstack []uint32
	compress := func(v uint32) {
		cstack = append(cstack[:0], v)
		u := parent[v]
		for processed(u) {
			cstack = append(cstack, u)
			u = parent[u]
		}
		for i := len(cstack) - 2; i >= 0; i-- {
			v, u := cstack[i], cstack[i+1]
			if semi[label[u]] < semi[label[v]] {
				label[v] = label[u]
			}
			parent[v] = parent[u]
		}
	}
	eval := func(v uint32) uint32 {
		if processed(v) {
			compress(v)
			return label[v]
		}
		return v
	}
	for w := reach - 1; w >= 1; w-- {
		for _, v := range bucket[w] {
			y := eval(v)
			if semi[y] < w {
				idom[v] = y
			} else {
				idom[v] = w
			}
		}
		semi[w] = w
		for _, vr := range preds[preToReal[w]] {
			v := realToPre[vr]
			if v == none {
				continue
			}
			x := eval(v)
			semi[w] = min(semi[w], semi[x])
		}
		z := parent[w]
		if z != semi[w] {
			bucket[semi[w]] = append(bucket[semi[w]], w)
		} else {
			idom[w] = z
		}
		lastlinked = w
	}
	for w := uint32(1); w < reach; w++ {
		if idom[w] != semi[w] {
			idom[w] = idom[idom[w]]
		}
	}

	d := &Dominators{idom: make([]BasicBlock, n)}
	for i := range d.idom {
		d.idom[i] = NoBlock
	}
	for p, node := range preToReal {
		d.idom[node] = preToReal[idom[p]]
	}
	d.idom[StartBlock] = NoBlock
	d.computeTimes(n)
	return d
}

func (d *Dominators) computeTimes(n int) {
	// Children lists of the dominator tree in CSR form.
	first := make([]uint32, n+1)
	for _, p := range d.idom {
		if p != NoBlock {
			first[p+1]++
		}
	}
	for i := 1; i <= n; i++ {
		first[i] += first[i-1]
	}
	children := make([]BasicBlock, first[n])
	fill := append([]uint32(nil), first[:n]...)
	for i, p := range d.idom {
		if p != NoBlock {
			children[fill[p]] = BasicBlock(i)
			fill[p]++
		}
	}
	d.start = make([]uint32, n)
	d.end = make([]uint32, n)
	next := append([]uint32(nil), first[:n]...)
	discovered := uint32(1)
	stack := []BasicBlock{StartBlock}
	d.start[StartBlock] = discovered
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		if next[i] == first[i+1] {
			d.end[i] = discovered
			stack = stack[:len(stack)-1]
			continue
		}
		j := children[next[i]]
		next[i]++
		discovered++
		d.start[j] = discovered
		stack = append(stack, j)
	}
}

// IsReachable reports whether bb is reachable from the start block.
func (d *Dominators) IsReachable(bb BasicBlock) bool { return d.path || d.start[bb] != 0 }

// ImmediateDominator returns the immediate dominator of bb, or NoBlock for
// the start block and unreachable blocks.
func (d *Dominators) ImmediateDominator(bb BasicBlock) BasicBlock {
	if d.path {
		if bb > 0 {
			return bb - 1
		}
		return NoBlock
	}
	return d.idom[bb]
}

// Dominates reports whether a dominates b; b must be reachable.
func (d *Dominators) Dominates(a, b BasicBlock) bool {
	if d.path {
		return a <= b
	}
	if d.start[b] == 0 {
		base.Bugf("mir: %v is not reachable", b)
	}
	return d.start[a] <= d.start[b] && d.end[b] <= d.end[a]
}

// StrictlyDominates reports whether a dominates b and a != b. (rustc's
// interval test `a.start < b.start && b.finish < a.finish` misses a
// block's last dominator-tree descendant, whose finish time equals its
// ancestor's; this is the exact relation.)
func (d *Dominators) StrictlyDominates(a, b BasicBlock) bool {
	return a != b && d.Dominates(a, b)
}
