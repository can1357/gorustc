package middle

import (
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
)

var (
	testSFSlow  = NewQuery[int, int]("test_sf_slow")
	testSFPanic = NewQuery[int, int]("test_sf_panic")
	testSFA     = NewQuery[int, int]("test_sf_a")
	testSFB     = NewQuery[int, int]("test_sf_b")
	testSFFork  = NewQuery[int, int]("test_sf_fork")
	testSFOuter = NewQuery[int, int]("test_sf_outer")
	testSFInner = NewQuery[int, int]("test_sf_inner")
)

func init() {
	testSFSlow.SingleFlight()
	testSFPanic.SingleFlight()
	testSFA.SingleFlight()
	testSFB.SingleFlight()
	testSFFork.SingleFlight()
}

// TestSparseTableChains checks that keys spread over every bucket: the
// shard comes from the hash's high bits, the bucket from its low bits.
func TestSparseTableChains(t *testing.T) {
	tab := newSparseTable[uint64, int](nil)
	r := rand.New(rand.NewPCG(1, 2))
	e := &entry[int]{}
	const n = 1 << 20
	for range n {
		tab.store(r.Uint64(), e)
	}
	maxChain, total := 0, 0
	for i := range tab.shards {
		for j := range *tab.shards[i].buckets.Load() {
			c := 0
			for nd := (*tab.shards[i].buckets.Load())[j].Load(); nd != nil; nd = nd.next {
				c++
			}
			total += c
			maxChain = max(maxChain, c)
		}
	}
	if total != n {
		t.Fatalf("stored %d keys, found %d", n, total)
	}
	if maxChain > 12 {
		t.Errorf("max chain length %d over %d keys", maxChain, n)
	}
}

func TestSingleFlightComputesOnce(t *testing.T) {
	tcx := newTestCtxt("a")
	tcx.EnableQueryStats()
	var calls atomic.Int32
	testSFSlow.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		calls.Add(1)
		time.Sleep(20 * time.Millisecond)
		return k * 2
	})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if v := testSFSlow.Get(tcx.Fork(), 21); v != 42 {
				t.Errorf("value %d", v)
			}
		})
	}
	wg.Wait()
	if c := calls.Load(); c != 1 {
		t.Errorf("provider ran %d times", c)
	}
	st := tcx.QueryStats()
	if len(st) != 1 || st[0].Misses != 1 || st[0].Hits+st[0].Waits != 15 {
		t.Errorf("stats = %+v", st)
	}
}

func TestSingleFlightPanicPropagates(t *testing.T) {
	tcx := newTestCtxt("a")
	start := make(chan struct{})
	testSFPanic.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		<-start
		base.Bugf("boom %d", k)
		return 0
	})
	var wg sync.WaitGroup
	var ices atomic.Int32
	for range 8 {
		wg.Go(func() {
			defer func() {
				if ice, ok := recover().(*base.ICE); ok && strings.Contains(ice.Msg, "boom 7") {
					ices.Add(1)
				}
			}()
			testSFPanic.Get(tcx.Fork(), 7)
		})
	}
	time.Sleep(20 * time.Millisecond)
	close(start)
	wg.Wait()
	if n := ices.Load(); n != 8 {
		t.Errorf("%d of 8 callers saw the ICE", n)
	}
}

// TestSingleFlightCrossGoroutineCycle: A(1) -> B(1) on one goroutine and
// B(1) -> A(1) on another must not deadlock; the cycle is found on one
// stack and recovered.
func TestSingleFlightCrossGoroutineCycle(t *testing.T) {
	tcx := newTestCtxt("a")
	var both sync.WaitGroup
	both.Add(2)
	testSFA.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		if len(tcx.stack) == 1 {
			both.Done()
			both.Wait()
		}
		return testSFB.Get(tcx, k) + 1
	})
	testSFB.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		if len(tcx.stack) == 1 {
			both.Done()
			both.Wait()
		}
		return testSFA.Get(tcx, k) + 10
	})
	testSFA.SetCycleRecovery(func(tcx *Ctxt, k int) int { return 100 })
	testSFB.SetCycleRecovery(func(tcx *Ctxt, k int) int { return 1000 })
	defer testSFA.recovery.Store(nil)
	defer testSFB.recovery.Store(nil)
	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		wg.Go(func() { testSFA.Get(tcx.Fork(), 1) })
		wg.Go(func() { testSFB.Get(tcx.Fork(), 1) })
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock")
	}
}

// TestSingleFlightForkedChild: a provider that forks a goroutine computing
// the same key and joins it must not deadlock (the child computes itself).
func TestSingleFlightForkedChild(t *testing.T) {
	tcx := newTestCtxt("a")
	var calls atomic.Int32
	testSFFork.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		if calls.Add(1) > 1 {
			return k
		}
		child := tcx.Fork()
		var v int
		var wg sync.WaitGroup
		wg.Go(func() { v = testSFFork.Get(child, k) })
		wg.Wait()
		return v + 1
	})
	if v := testSFFork.Get(tcx, 5); v != 6 && v != 5 {
		t.Errorf("value %d", v)
	}
	if c := calls.Load(); c != 2 {
		t.Errorf("provider ran %d times", c)
	}
}

func TestQueryStatsSelfTime(t *testing.T) {
	tcx := newTestCtxt("a")
	tcx.EnableQueryStats()
	testSFInner.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		time.Sleep(30 * time.Millisecond)
		return k
	})
	testSFOuter.ProvideFor(tcx, func(tcx *Ctxt, k int) int { return testSFInner.Get(tcx, k) })
	testSFOuter.Get(tcx, 1)
	var b strings.Builder
	tcx.WriteQueryStats(&b)
	for _, q := range tcx.QueryStats() {
		switch q.Name {
		case "test_sf_outer":
			if q.Time < 30*time.Millisecond || q.Self > 15*time.Millisecond {
				t.Errorf("outer: total %v self %v", q.Time, q.Self)
			}
		case "test_sf_inner":
			if q.Self < 30*time.Millisecond {
				t.Errorf("inner self %v", q.Self)
			}
		}
	}
	if !strings.Contains(b.String(), "test_sf_inner") || !strings.Contains(b.String(), "TOTAL") {
		t.Errorf("table:\n%s", b.String())
	}
}

func TestForget(t *testing.T) {
	tcx := newTestCtxt("a")
	var calls atomic.Int32
	testSFSlow.ProvideFor(tcx, func(tcx *Ctxt, k int) int { return int(calls.Add(1)) })
	testSquare.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *int { v := int(calls.Add(1)); return &v })
	d := base.DefId{Krate: 0, Index: 9}
	a, b := testSFSlow.Get(tcx, 1), testSquare.Get(tcx, d)
	for k := 2; k < 40; k++ {
		testSFSlow.Get(tcx, k)
	}
	testSFSlow.Forget(tcx, 1)
	testSquare.Forget(tcx, d)
	if testSFSlow.Get(tcx, 1) == a || testSquare.Get(tcx, d) == b {
		t.Error("forgotten values must be recomputed")
	}
	for k := 2; k < 40; k++ {
		if _, ok := testSFSlow.Peek(tcx, k); !ok {
			t.Errorf("key %d lost", k)
		}
	}
}
