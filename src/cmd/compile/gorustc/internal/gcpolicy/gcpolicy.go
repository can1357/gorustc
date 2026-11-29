// Package gcpolicy installs gorustc's garbage collector policy as early as
// possible during program initialization.
//
// The compiler is a batch program whose heap mostly grows, so unless GOGC or
// GOMEMLIMIT are set it never collects below half a gigabyte of heap and
// paces the collector by the size of the live heap above that.
//
// It must run before the compiler's own packages are initialized: their
// package-level data crosses the runtime's initial 4 MB heap goal, and a
// collection during initialization stops and scans with every P (≈10 ms of
// CPU on a 112-core machine, more than the whole start-up budget). Go
// initializes packages in import-path order among those whose dependencies
// are ready; this package depends only on the runtime and sorts before
// cmd/compile/internal/..., so it is initialized first. Importing it from
// package main (blank import) is all that is needed.
package gcpolicy

import (
	"os"
	"runtime"
	"runtime/debug"
	"syscall"
)

func init() { tuneGC() }

// gcSteps is the garbage collector pacing policy used when GOGC is not set:
// the heap growth target (GOGC percentage) as a function of the live heap.
// Most of the compiler's heap (definitions, interned types, query results)
// stays live until exit, so with a small heap collecting rarely is nearly
// free and saves a third of the CPU time, while with a large live heap a big
// growth target multiplies peak memory: 400% of a 12 GB live heap is 60 GB.
var gcSteps = []struct {
	live    uint64 // live heap at or above which the step applies
	percent int
}{
	{0, 400},
	{1 << 30, 200},
	{4 << 30, 100},
	{16 << 30, 50},
}

// gcFreeHeap is the heap size below which the collector never runs: a
// compile that allocates less than this exits before its first collection.
const gcFreeHeap = 512 << 20

// tuneGC installs the compiler's garbage collector policy unless GOGC or
// GOMEMLIMIT configure it: no collection at all until the heap reaches
// gcFreeHeap, then pacing by gcSteps with a soft memory limit of a quarter
// of the machine's physical memory as a backstop for large crate graphs.
func tuneGC() {
	if os.Getenv("GOGC") != "" || os.Getenv("GOMEMLIMIT") != "" {
		return
	}
	// With the collector off, the memory limit is the only trigger, so the
	// first collection happens when the heap reaches gcFreeHeap.
	debug.SetGCPercent(-1)
	debug.SetMemoryLimit(gcFreeHeap)
	// A finalizer on a fresh sentinel object runs after every collection;
	// it re-arms itself and adjusts the policy to the heap that survived.
	// The first run replaces the start-up policy by the paced one.
	type sentinel struct{ _ [16]byte }
	current := -1
	var rearm func(*sentinel)
	rearm = func(*sentinel) {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		// HeapAlloc right after a collection approximates the live heap.
		want := gcSteps[0].percent
		for _, st := range gcSteps {
			if ms.HeapAlloc >= st.live {
				want = st.percent
			}
		}
		if current < 0 {
			limit := int64(1) << 62
			if total := physicalMemory(); total > 0 {
				limit = total / 4
			}
			debug.SetMemoryLimit(limit)
		}
		if want != current {
			current = want
			debug.SetGCPercent(want)
		}
		runtime.SetFinalizer(new(sentinel), rearm)
	}
	runtime.SetFinalizer(new(sentinel), rearm)
}

// physicalMemory returns the machine's physical memory in bytes, or 0 if it
// cannot be determined.
func physicalMemory() int64 {
	var si syscall.Sysinfo_t
	if err := syscall.Sysinfo(&si); err != nil {
		return 0
	}
	return int64(si.Totalram) * int64(si.Unit)
}
