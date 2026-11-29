package traits

// Port of rustc_data_structures::obligation_forest: a forest of pending
// obligations with index-based nodes, processed to a fixpoint and
// compressed after every round.

// ForestObligation is an obligation stored in an [ObligationForest]. Two
// obligations with equal cache keys must be interchangeable for the
// purposes of success and error caching.
type ForestObligation[K comparable] interface {
	CacheKey() K
}

// ProcessResultKind is the outcome kind of processing one obligation.
type ProcessResultKind uint8

const (
	// ProcessUnchanged: ambiguous; nothing changed.
	ProcessUnchanged ProcessResultKind = iota
	// ProcessChanged: shallowly successful; Children are the
	// subobligations.
	ProcessChanged
	// ProcessError: the obligation failed with Err.
	ProcessError
)

// ProcessResult is the result of [ObligationProcessor.ProcessObligation].
type ProcessResult[O any, E any] struct {
	Kind     ProcessResultKind
	Children []O
	Err      E
}

// ObligationProcessor processes obligations of a forest.
type ObligationProcessor[O any, E any] interface {
	// SkippableObligations returns the length of the prefix of the n
	// obligations (accessed through at) for which NeedsProcessObligation
	// would return false.
	SkippableObligations(n int, at func(i int) *O) int
	// NeedsProcessObligation is a fast check whether processing could
	// change the obligation's state.
	NeedsProcessObligation(o *O) bool
	// ProcessObligation processes o, which it may modify in place.
	ProcessObligation(o *O) ProcessResult[O, E]
	// ProcessBackedge is called for a cycle among successful
	// obligations, from the start of the cycle toward the top of the
	// stack. A non-nil error marks the cycle as an error.
	ProcessBackedge(cycle []*O) (E, bool)
}

// ForestError is an error with the backtrace of obligations from the
// failed one up to its root.
type ForestError[O any, E any] struct {
	Err       E
	Backtrace []O
}

// Outcome is the result of [ObligationForest.ProcessObligations].
type Outcome[O any, E any] struct {
	Errors []ForestError[O, E]
	// Completed is filled only when the forest's RecordCompleted is set
	// (tests).
	Completed []O
}

type nodeState uint8

const (
	statePending nodeState = iota
	stateSuccess
	stateWaiting
	stateDone
	stateError
)

type forestNode[O any] struct {
	obligation O
	state      nodeState
	// hasParent: the first dependent is the parent.
	hasParent bool
	treeID    int32
	// The dependents are dep0 (if >= 0) followed by more: nearly every
	// node has exactly one (its parent), which needs no allocation.
	dep0 int32
	more []int32
}

func (n *forestNode[O]) numDeps() int {
	if n.dep0 < 0 {
		return 0
	}
	return 1 + len(n.more)
}

func (n *forestNode[O]) dep(i int) int {
	if i == 0 {
		return int(n.dep0)
	}
	return int(n.more[i-1])
}

func (n *forestNode[O]) addDep(d int) {
	if n.dep0 < 0 {
		n.dep0 = int32(d)
		return
	}
	n.more = append(n.more, int32(d))
}

// removeDep removes the i-th dependent, moving the last one into its
// place.
func (n *forestNode[O]) removeDep(i int) {
	last := len(n.more)
	if last == 0 {
		n.dep0 = -1
		return
	}
	if i == 0 {
		n.dep0 = n.more[last-1]
	} else {
		n.more[i-1] = n.more[last-1]
	}
	n.more = n.more[:last-1]
}

func (n *forestNode[O]) setDep(i, d int) {
	if i == 0 {
		n.dep0 = int32(d)
	} else {
		n.more[i-1] = int32(d)
	}
}

// ObligationForest tracks pending obligations and their dependencies (rustc
// ObligationForest).
type ObligationForest[O ForestObligation[K], K comparable] struct {
	nodes       []forestNode[O]
	doneCache   map[K]struct{}
	activeCache map[K]int
	reused      []int
	// atFn is the method value f.at, bound once.
	atFn       func(int) *O
	nextTreeID int32
	errorCache map[int32]map[K]struct{}
	// RecordCompleted makes ProcessObligations report completed
	// obligations in Outcome.Completed.
	RecordCompleted bool
}

// NewObligationForest returns an empty forest. Its caches are allocated
// on first use: many forests never hold a node.
func NewObligationForest[O ForestObligation[K], K comparable]() *ObligationForest[O, K] {
	return &ObligationForest[O, K]{}
}

// reset empties the forest, keeping its storage.
func (f *ObligationForest[O, K]) reset() {
	clear(f.nodes)
	f.nodes = f.nodes[:0]
	clear(f.doneCache)
	clear(f.activeCache)
	f.errorCache = nil
	f.nextTreeID = 0
}

// Len returns the number of nodes not yet fully resolved.
func (f *ObligationForest[O, K]) Len() int { return len(f.nodes) }

// RegisterObligation registers a root obligation.
func (f *ObligationForest[O, K]) RegisterObligation(o O) { f.registerAt(o, -1) }

// registerAt returns false if the obligation is already known to fail.
func (f *ObligationForest[O, K]) registerAt(o O, parent int) bool {
	key := o.CacheKey()
	if _, ok := f.doneCache[key]; ok {
		if statsEnabled {
			tstats.dedup.Add(1)
		}
		return true
	}
	if idx, ok := f.activeCache[key]; ok {
		if statsEnabled {
			tstats.dedup.Add(1)
		}
		n := &f.nodes[idx]
		if parent >= 0 {
			found := false
			for i := range n.numDeps() {
				if n.dep(i) == parent {
					found = true
					break
				}
			}
			if !found {
				n.addDep(parent)
			}
		}
		return n.state != stateError
	}
	var tree int32
	if parent >= 0 {
		tree = f.nodes[parent].treeID
		if errs, ok := f.errorCache[tree]; ok {
			if _, failed := errs[key]; failed {
				return false
			}
		}
	} else {
		tree = f.nextTreeID
		f.nextTreeID++
	}
	if statsEnabled {
		tstats.nodes.Add(1)
	}
	if f.activeCache == nil {
		f.activeCache = make(map[K]int)
	}
	f.activeCache[key] = len(f.nodes)
	f.nodes = append(f.nodes, forestNode[O]{obligation: o, treeID: tree, dep0: int32(parent), hasParent: parent >= 0})
	return true
}

// ToErrors converts all pending obligations to errors with err and removes
// them from the forest (rustc to_errors).
func ToErrors[O ForestObligation[K], K comparable, E any](f *ObligationForest[O, K], err E) []ForestError[O, E] {
	var out []ForestError[O, E]
	for i := range f.nodes {
		if f.nodes[i].state == statePending {
			out = append(out, ForestError[O, E]{Err: err, Backtrace: f.errorAt(i)})
		}
	}
	f.compress(nil)
	return out
}

// PendingObligations returns the obligations in the pending state.
func (f *ObligationForest[O, K]) PendingObligations() []O {
	var out []O
	for i := range f.nodes {
		if f.nodes[i].state == statePending {
			out = append(out, f.nodes[i].obligation)
		}
	}
	return out
}

// HasPendingObligations reports whether a node is pending.
func (f *ObligationForest[O, K]) HasPendingObligations() bool {
	for i := range f.nodes {
		if f.nodes[i].state == statePending {
			return true
		}
	}
	return false
}

func (f *ObligationForest[O, K]) insertIntoErrorCache(i int) {
	n := &f.nodes[i]
	if f.errorCache == nil {
		f.errorCache = make(map[int32]map[K]struct{})
	}
	m := f.errorCache[n.treeID]
	if m == nil {
		m = make(map[K]struct{})
		f.errorCache[n.treeID] = m
	}
	m[n.obligation.CacheKey()] = struct{}{}
}

// ProcessObligations runs processor over the pending obligations until a
// fixpoint (rustc process_obligations).
func ProcessObligations[O ForestObligation[K], K comparable, E any](f *ObligationForest[O, K], p ObligationProcessor[O, E]) Outcome[O, E] {
	var outcome Outcome[O, E]
	for {
		if statsEnabled {
			tstats.passes.Add(1)
		}
		hasChanged := false
		if f.atFn == nil {
			f.atFn = f.at
		}
		index := p.SkippableObligations(len(f.nodes), f.atFn)
		for index < len(f.nodes) {
			n := &f.nodes[index]
			if n.state != statePending || !p.NeedsProcessObligation(&n.obligation) {
				index++
				continue
			}
			r := p.ProcessObligation(&f.nodes[index].obligation)
			switch r.Kind {
			case ProcessChanged:
				hasChanged = true
				f.nodes[index].state = stateSuccess
				for _, c := range r.Children {
					if !f.registerAt(c, index) {
						f.errorAt(index)
					}
				}
			case ProcessError:
				hasChanged = true
				outcome.Errors = append(outcome.Errors, ForestError[O, E]{Err: r.Err, Backtrace: f.errorAt(index)})
			}
			index++
		}
		if !hasChanged {
			break
		}
		f.markSuccesses()
		processCycles(f, p, &outcome)
		if f.RecordCompleted {
			f.compress(func(o *O) { outcome.Completed = append(outcome.Completed, *o) })
		} else {
			f.compress(nil)
		}
	}
	return outcome
}

func (f *ObligationForest[O, K]) at(i int) *O { return &f.nodes[i].obligation }

// errorAt puts index and its ancestors and dependents into the error state
// and returns the backtrace from index to its root.
func (f *ObligationForest[O, K]) errorAt(index int) []O {
	var stack []int
	var trace []O
	for {
		n := &f.nodes[index]
		n.state = stateError
		trace = append(trace, n.obligation)
		first := 0
		if n.hasParent {
			first = 1
		}
		for i := first; i < n.numDeps(); i++ {
			stack = append(stack, n.dep(i))
		}
		if !n.hasParent {
			break
		}
		index = int(n.dep0)
	}
	for len(stack) > 0 {
		i := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n := &f.nodes[i]
		if n.state != stateError {
			n.state = stateError
			for j := range n.numDeps() {
				stack = append(stack, n.dep(j))
			}
		}
	}
	return trace
}

func (f *ObligationForest[O, K]) markSuccesses() {
	for i := range f.nodes {
		if f.nodes[i].state == stateWaiting {
			f.nodes[i].state = stateSuccess
		}
	}
	for i := range f.nodes {
		if f.nodes[i].state == statePending {
			f.markDependentsAsWaiting(i)
		}
	}
}

func (f *ObligationForest[O, K]) markDependentsAsWaiting(i int) {
	n := &f.nodes[i]
	for j := range n.numDeps() {
		d := n.dep(j)
		if f.nodes[d].state == stateSuccess {
			f.nodes[d].state = stateWaiting
			f.markDependentsAsWaiting(d)
		}
	}
}

func processCycles[O ForestObligation[K], K comparable, E any](f *ObligationForest[O, K], p ObligationProcessor[O, E], outcome *Outcome[O, E]) {
	stack := f.reused[:0]
	for i := range f.nodes {
		if f.nodes[i].state == stateSuccess {
			stack = findCyclesFromNode(f, stack, p, i, outcome)
		}
	}
	f.reused = stack[:0]
}

func findCyclesFromNode[O ForestObligation[K], K comparable, E any](f *ObligationForest[O, K], stack []int, p ObligationProcessor[O, E], index int, outcome *Outcome[O, E]) []int {
	if f.nodes[index].state != stateSuccess {
		return stack
	}
	rpos := -1
	for j := len(stack) - 1; j >= 0; j-- {
		if stack[j] == index {
			rpos = j
			break
		}
	}
	if rpos < 0 {
		stack = append(stack, index)
		for j := 0; j < f.nodes[index].numDeps(); j++ {
			stack = findCyclesFromNode(f, stack, p, f.nodes[index].dep(j), outcome)
		}
		stack = stack[:len(stack)-1]
		f.nodes[index].state = stateDone
		return stack
	}
	cycle := make([]*O, 0, len(stack)-rpos)
	for _, i := range stack[rpos:] {
		cycle = append(cycle, &f.nodes[i].obligation)
	}
	if err, failed := p.ProcessBackedge(cycle); failed {
		outcome.Errors = append(outcome.Errors, ForestError[O, E]{Err: err, Backtrace: f.errorAt(index)})
	}
	return stack
}

// compress removes done and error nodes, preserving the order of the rest
// and rewriting dependent indices.
func (f *ObligationForest[O, K]) compress(completed func(*O)) {
	orig := len(f.nodes)
	rewrites := f.reused[:0]
	for i := range orig {
		rewrites = append(rewrites, i)
	}
	dead := 0
	for i := range orig {
		switch f.nodes[i].state {
		case statePending, stateWaiting:
			if dead > 0 {
				f.nodes[i], f.nodes[i-dead] = f.nodes[i-dead], f.nodes[i]
				rewrites[i] -= dead
			}
		case stateDone:
			n := &f.nodes[i]
			key := n.obligation.CacheKey()
			delete(f.activeCache, key)
			if f.doneCache == nil {
				f.doneCache = make(map[K]struct{})
			}
			f.doneCache[key] = struct{}{}
			if completed != nil {
				completed(&n.obligation)
			}
			rewrites[i] = orig
			dead++
		case stateError:
			delete(f.activeCache, f.nodes[i].obligation.CacheKey())
			f.insertIntoErrorCache(i)
			rewrites[i] = orig
			dead++
		default:
			panic("traits: obligation forest: success node during compress")
		}
	}
	if dead > 0 {
		clear(f.nodes[orig-dead:])
		f.nodes = f.nodes[:orig-dead]
		f.applyRewrites(rewrites)
	}
	f.reused = rewrites[:0]
}

func (f *ObligationForest[O, K]) applyRewrites(rewrites []int) {
	orig := len(rewrites)
	for k := range f.nodes {
		n := &f.nodes[k]
		i := 0
		for i < n.numDeps() {
			ni := rewrites[n.dep(i)]
			if ni >= orig {
				n.removeDep(i)
				if i == 0 && n.hasParent {
					n.hasParent = false
				}
			} else {
				n.setDep(i, ni)
				i++
			}
		}
	}
	for key, idx := range f.activeCache {
		ni := rewrites[idx]
		if ni >= orig {
			delete(f.activeCache, key)
		} else {
			f.activeCache[key] = ni
		}
	}
}
