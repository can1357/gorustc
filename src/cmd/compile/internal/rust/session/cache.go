package session

import (
	"maps"
	"sync"
)

// CacheMode selects how compiles use the cross-build caches (perf-design
// §3.5–§3.8).
type CacheMode uint8

const (
	// CacheOn looks results up and stores misses (the default).
	CacheOn CacheMode = iota
	// CacheOff neither reads nor writes the caches.
	CacheOff
	// CacheVerify recomputes a fraction (CacheOptions.VerifyRate) of the
	// hits and reports a mismatch as an internal compiler error.
	CacheVerify
)

// IncrMode selects the persistent per-artifact state (perf-design §3.4,
// `<artifact>.gorustc-state` next to Options.Output).
type IncrMode uint8

const (
	// IncrOff compiles from scratch (the default).
	IncrOff IncrMode = iota
	// IncrOn reuses and updates the artifact's state.
	IncrOn
	// IncrVerify also recomputes from scratch and compares.
	IncrVerify
)

// CacheOptions configure the caches of a compilation.
type CacheOptions struct {
	Mode CacheMode
	// Dir is the store directory: <cargo target dir>/gorustc-cache when the
	// output lies in a cargo target dir, else the per-user cache; empty
	// when Mode is CacheOff.
	Dir string
	// VerifyRate is the fraction of hits recomputed in CacheVerify mode
	// (1 = every hit).
	VerifyRate float64
	// Stats requests one line of per-family counters on stderr at exit.
	Stats bool
}

// CacheVerified counts, per family ("instance", "mir", ...), the cache hits
// recomputed and found equal in CacheVerify mode; the store counts hits,
// misses and puts itself. A nil *CacheVerified ignores all calls. Safe for
// concurrent use.
type CacheVerified struct {
	mu  sync.Mutex
	fam map[string]int64
}

// Verified records a hit of family recomputed and found equal.
func (v *CacheVerified) Verified(family string) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.fam == nil {
		v.fam = map[string]int64{}
	}
	v.fam[family]++
}

// Counts returns the verified hits per family.
func (v *CacheVerified) Counts() map[string]int64 {
	if v == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return maps.Clone(v.fam)
}
