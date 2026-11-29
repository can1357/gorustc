package session

import (
	"fmt"
	"io"
	"runtime/metrics"
	"sync"
	"time"
)

// Timings records wall time and allocated bytes per compilation phase for
// `-Z gorustc-time-passes`. A nil *Timings is valid and records nothing,
// so stages call sess.Timings.Start unconditionally. It is safe for
// concurrent use.
type Timings struct {
	mu     sync.Mutex
	start  time.Time
	alloc0 uint64
	phases []*phaseTiming
	byName map[string]*phaseTiming
}

type phaseTiming struct {
	name  string
	count int
	wall  time.Duration
	alloc uint64
}

// NewTimings returns an enabled recorder; the report's total runs from
// this call.
func NewTimings() *Timings {
	return &Timings{start: time.Now(), alloc0: allocatedBytes(), byName: map[string]*phaseTiming{}}
}

// allocatedBytes is the cumulative heap allocation of the process. It is
// read through runtime/metrics, which does not stop the world.
func allocatedBytes() uint64 {
	s := []metrics.Sample{{Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 {
		return 0
	}
	return s[0].Value.Uint64()
}

// Start begins a phase and returns the function that ends it:
//
//	defer sess.Timings.Start("mono collection")()
//
// Phases with the same name accumulate (the report shows how often they
// ran). Allocation is the process-wide growth while the phase ran, so
// phases running concurrently are charged each other's allocations.
func (t *Timings) Start(name string) func() {
	if t == nil {
		return func() {}
	}
	begin, alloc := time.Now(), allocatedBytes()
	return func() {
		wall, bytes := time.Since(begin), allocatedBytes()-alloc
		t.mu.Lock()
		defer t.mu.Unlock()
		p := t.byName[name]
		if p == nil {
			p = &phaseTiming{name: name}
			t.byName[name] = p
			t.phases = append(t.phases, p)
		}
		p.count++
		p.wall += wall
		p.alloc += bytes
	}
}

// Add records a phase measured elsewhere (e.g. the linker's own phases),
// with no allocation charged.
func (t *Timings) Add(name string, wall time.Duration) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.byName[name]
	if p == nil {
		p = &phaseTiming{name: name}
		t.byName[name] = p
		t.phases = append(t.phases, p)
	}
	p.count++
	p.wall += wall
}

// Report writes one line per phase, in the order phases first ended, and
// a total since NewTimings, in the style of rustc's -Z time-passes.
func (t *Timings) Report(w io.Writer) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	line := func(name string, count int, wall time.Duration, alloc uint64) {
		suffix := ""
		if count > 1 {
			suffix = fmt.Sprintf(" (x%d)", count)
		}
		fmt.Fprintf(w, "time: %8.3fs; alloc: %9.1fMB\t%s%s\n", wall.Seconds(), float64(alloc)/(1<<20), name, suffix)
	}
	for _, p := range t.phases {
		line(p.name, p.count, p.wall, p.alloc)
	}
	line("total", 1, time.Since(t.start), allocatedBytes()-t.alloc0)
}
