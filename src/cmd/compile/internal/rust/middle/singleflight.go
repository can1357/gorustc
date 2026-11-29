package middle

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"cmd/compile/internal/rust/base"
)

// Single-flight queries (Query.SingleFlight): the first goroutine that
// misses on a key registers a flight and computes; later goroutines missing
// on the same key wait for it and read the memoized value. A wait that
// could deadlock is skipped and the waiter computes the value itself, which
// is exactly what a non-single-flight query does: when the flight's owner
// is (transitively) waiting for the would-be waiter, the keys form a query
// cycle spread over goroutines, and computing locally lets the waiter's own
// query stack detect and report it (or apply the query's cycle recovery).

// flight is one in-progress single-flight computation.
type flight struct {
	owner *Ctxt
	done  chan struct{}
	// panicked is the value the computation panicked with (an ICE), set
	// before done is closed; waiters re-panic with it.
	panicked any
}

// flightTable holds the in-progress computations of one query.
type flightTable[K comparable] struct {
	mu sync.Mutex
	m  map[K]*flight
}

// waitGraph tracks which handles are blocked on which flights, for
// deadlock avoidance. Only handles currently waiting are recorded.
type waitGraph struct {
	mu      sync.Mutex
	waiting map[*Ctxt]struct{}
}

// isAncestorOrSelf reports whether a is tcx or one of the handles tcx was
// (transitively) forked from.
func (tcx *Ctxt) isAncestorOrSelf(a *Ctxt) bool {
	for c := tcx; c != nil; c = c.parent {
		if c == a {
			return true
		}
	}
	return false
}

// startWait records that tcx waits for f unless that could deadlock: f's
// owner, or a handle forked from it (which the owner may be joining), is
// waiting, directly or through other flights, for tcx or an ancestor of
// tcx.
func (tcx *Ctxt) startWait(f *flight) bool {
	w := &tcx.g.waits
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := map[*flight]bool{f: true}
	todo := []*flight{f}
	for len(todo) > 0 {
		cur := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		o := cur.owner
		if tcx.isAncestorOrSelf(o) {
			return false
		}
		for h := range w.waiting {
			if h.isAncestorOrSelf(o) && !seen[h.waitingOn] {
				seen[h.waitingOn] = true
				todo = append(todo, h.waitingOn)
			}
		}
	}
	if w.waiting == nil {
		w.waiting = make(map[*Ctxt]struct{})
	}
	tcx.waitingOn = f
	w.waiting[tcx] = struct{}{}
	return true
}

func (tcx *Ctxt) endWait() {
	w := &tcx.g.waits
	w.mu.Lock()
	tcx.waitingOn = nil
	delete(w.waiting, tcx)
	w.mu.Unlock()
}

// getSingle is Get's miss path for single-flight queries.
func (q *Query[K, V]) getSingle(tcx *Ctxt, p Provider[K, V], key K, boxed any) V {
	g := tcx.g
	slot := &g.flights[q.info.id]
	fp := atomic.LoadPointer(slot)
	if fp == nil {
		n := unsafe.Pointer(&flightTable[K]{m: make(map[K]*flight)})
		if !atomic.CompareAndSwapPointer(slot, nil, n) {
			n = atomic.LoadPointer(slot)
		}
		fp = n
	}
	ft := (*flightTable[K])(fp)
	memo := q.table(tcx)
	ft.mu.Lock()
	if e := memo.load(key); e != nil {
		ft.mu.Unlock()
		if g.depsOn {
			tcx.addDeps(e.deps)
		}
		return e.v
	}
	if f := ft.m[key]; f != nil {
		ft.mu.Unlock()
		if !tcx.startWait(f) {
			return q.computeAndStore(tcx, p, key, boxed)
		}
		var start time.Time
		if g.statsOn {
			start = time.Now()
		}
		<-f.done
		tcx.endWait()
		if g.statsOn {
			el := int64(time.Since(start))
			s := &g.stats[q.info.id]
			s.waits.Add(1)
			s.waitNanos.Add(el)
			if n := len(tcx.stack); n > 0 {
				tcx.stack[n-1].childNanos += el
			}
		}
		if f.panicked != nil {
			panic(f.panicked)
		}
		if e := memo.load(key); e != nil {
			if g.depsOn {
				tcx.addDeps(e.deps)
			}
			return e.v
		}
		base.Bugf("middle: single-flight %s(%v) finished without a value", q.info.name, key)
	}
	f := &flight{owner: tcx, done: make(chan struct{})}
	ft.m[key] = f
	ft.mu.Unlock()
	finished := false
	defer func() {
		var r any
		if !finished {
			// nil: the goroutine is exiting (runtime.Goexit); waiters
			// still must not block.
			r = recover()
			f.panicked = r
			if r == nil {
				f.panicked = fmt.Sprintf("middle: single-flight %s(%v): computing goroutine exited", q.info.name, key)
			}
		}
		ft.mu.Lock()
		delete(ft.m, key)
		ft.mu.Unlock()
		close(f.done)
		if r != nil {
			panic(r)
		}
	}()
	v := q.computeAndStore(tcx, p, key, boxed)
	finished = true
	return v
}

// The expensive queries whose duplicate computation under concurrency cost
// the most (perf-design.md §1.7.2). thir_body is not memoized (callers own
// its result), so it cannot wait for another computation.
func init() {
	HirOwnerQuery.SingleFlight()
	TypeckRootQuery.SingleFlight()
	MirBuiltQuery.SingleFlight()
	MirPromotedQuery.SingleFlight()
	PromotedMirQuery.SingleFlight()
	// Readers of stealable MIR (a duplicate computation would read a
	// stolen value).
	MirConstQualifQuery.SingleFlight()
	CoroutineByMoveBodyDefIdQuery.SingleFlight()
	MirCoroutineWitnessesQuery.SingleFlight()
	MirInlinerCalleesQuery.SingleFlight()
	MirDropsElaboratedAndConstCheckedQuery.SingleFlight()
	MirForCtfeQuery.SingleFlight()
	OptimizedMirQuery.SingleFlight()
	MirShimsQuery.SingleFlight()
	LayoutOfQuery.SingleFlight()
	FnAbiOfInstanceQuery.SingleFlight()
	FnAbiOfFnPtrQuery.SingleFlight()
	EvalToAllocationRawQuery.SingleFlight()
	EvalToConstValueRawQuery.SingleFlight()
	EvalToValTreeQuery.SingleFlight()
	EvalStaticInitializerQuery.SingleFlight()
	SymbolNameQuery.SingleFlight()
}
