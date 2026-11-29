//go:build typeck_stress

package typeck_test

import (
	"math/rand"
	"os"
	"runtime"
	"strconv"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/typeck"
)

// TestTypeckCrateOrder type-checks the bodies selected like
// TestTypeckCrateStress in two fresh sessions, once in a seeded random
// order on GOMAXPROCS goroutines and once in the reverse of that order on
// one goroutine, and requires identical results (DumpResults) for every
// body: typeck must not depend on query order or scheduling.
//
//	GORUSTC_TYPECK_STRESS=core go test -tags typeck_stress -run TestTypeckCrateOrder -v cmd/compile/internal/rust/typeck
//
// GORUSTC_TYPECK_ORDER_SEED sets the seed (default 1).
func TestTypeckCrateOrder(t *testing.T) {
	seed := int64(1)
	if s := os.Getenv("GORUSTC_TYPECK_ORDER_SEED"); s != "" {
		var err error
		if seed, err = strconv.ParseInt(s, 10, 64); err != nil {
			t.Fatal(err)
		}
	}
	tcx1, defs, crate := loadStressBodies(t)
	order := append([]base.DefId(nil), defs...)
	rand.New(rand.NewSource(seed)).Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
	first := dumpAll(tcx1, order, runtime.GOMAXPROCS(0))

	tcx2, _, _ := loadStressBodies(t)
	rev := make([]base.DefId, len(order))
	for i, d := range order {
		rev[len(order)-1-i] = d
	}
	second := dumpAll(tcx2, rev, 1)

	diffs := 0
	for _, d := range defs {
		if first[d] != second[d] {
			if diffs < 5 {
				t.Errorf("%s: results depend on order:\n--- shuffled (seed %d)\n%s\n--- reversed\n%s", typeck.SafeDefPathStrForTest(tcx1, d), seed, first[d], second[d])
			}
			diffs++
		}
	}
	t.Logf("%s: %d bodies, %d differ", crate, len(defs), diffs)
}

// dumpAll type-checks defs in order on n goroutines and returns each body's
// DumpResults (or its ICE message).
func dumpAll(tcx *middle.Ctxt, defs []base.DefId, n int) map[base.DefId]string {
	out := make(map[base.DefId]string, len(defs))
	var mu sync.Mutex
	next := 0
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func(tcx *middle.Ctxt) {
			defer wg.Done()
			for {
				mu.Lock()
				i := next
				next++
				mu.Unlock()
				if i >= len(defs) {
					return
				}
				d := defs[i]
				s := func() (s string) {
					defer func() {
						if r := recover(); r != nil {
							if ice, ok := r.(*base.ICE); ok {
								s = "ICE: " + ice.Msg
							} else {
								panic(r)
							}
						}
					}()
					return typeck.DumpResults(tcx, d)
				}()
				mu.Lock()
				out[d] = s
				mu.Unlock()
			}
		}(tcx.Fork())
	}
	wg.Wait()
	return out
}
