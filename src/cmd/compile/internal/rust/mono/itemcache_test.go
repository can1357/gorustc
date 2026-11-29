package mono

import (
	"bytes"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/cache"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// memCache is an in-memory instance cache keyed by the printed item.
type memCache struct {
	mu      sync.Mutex
	m       map[string]*middle.CachedItem
	lookups int
}

func (c *memCache) Lookup(tcx *middle.Ctxt, item mir.MonoItem) (*middle.CachedItem, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lookups++
	e, ok := c.m[tcx.MonoItemString(item)]
	return e, ok
}

func (c *memCache) Store(tcx *middle.Ctxt, item mir.MonoItem, e *middle.CachedItem) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[tcx.MonoItemString(item)] = e
}

// TestItemCacheColdHot checks that a hot collection takes every cached
// item's edges from the cache without reading its MIR, and that the
// mono-items dump is identical with the cache off, cold and hot
// (perf-design §3.8).
func TestItemCacheColdHot(t *testing.T) {
	mc := &memCache{m: map[string]*middle.CachedItem{}}
	testColdHot(t, true, func() middle.ItemCache { return mc })
}

// TestStoreItemCacheColdHot runs the same over the on-disk store, which
// keeps only entries with complete dependency sets: here the items that
// read nothing of the upstream crate (built in process, not loaded from
// metadata, so its inputs have no fingerprints) — k.
func TestStoreItemCacheColdHot(t *testing.T) {
	s, err := cache.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	stale := testColdHot(t, false, func() middle.ItemCache { return NewItemCache(s, [16]byte{7}) })
	// A changed base input (k's body) invalidates the entries that
	// recorded it.
	e, p := stale(2)
	for i, en := range p.CacheEntries {
		if en != nil && en.Code != nil {
			t.Errorf("stale: %s hit", e.tcx.MonoItemString(p.AllMonoItems[i]))
		}
	}
}

// testColdHot returns a function collecting once more over the same
// cache with k's body at version v. storesAll: the cache keeps entries
// whose dependency sets are incomplete.
func testColdHot(t *testing.T, storesAll bool, newCache func() middle.ItemCache) func(v int) (*env, *middle.MonoItemPartitions) {
	kVersion := 1
	build := func(cache middle.ItemCache) (*env, config, base.DefId) {
		e, main, cfg := binEnv(t)
		e.tcx.EnableDeps()
		g, gT := e.fn(1, "g", "T")
		h, _ := e.fn(1, "h")
		k, _ := e.fn(0, "k")
		fm := e.free(e.def(e.roots[0], ty.DPForeignMod, "", base.DefForeignMod))
		ext := e.def(fm, ty.DPValueNs, "ext", base.DefFn)
		e.typeOf[ext] = fnTy(ext)
		e.cgAttrs[ext] = &middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: "ext"}
		e.body(h).ret()
		e.body(g, gT[0]).call(fnOp(h)).ret()
		e.body(k).call(fnOp(ext)).ret()
		e.body(main).call(fnOp(g, ty.Types.U8)).call(fnOp(k)).ret()
		middle.OptimizedMirQuery.ProvideFor(e.tcx, func(tcx *middle.Ctxt, d base.DefId) *mir.Body {
			tcx.RecordOwnerBody(d)
			return e.mirs[d]
		})
		fp := func(*middle.Ctxt, base.DefId) middle.Fingerprint { return middle.Fingerprint{1, 2} }
		middle.OwnerSigFingerprintQuery.ProvideFor(e.tcx, fp)
		middle.OwnerBodyFingerprintQuery.ProvideFor(e.tcx, func(_ *middle.Ctxt, d base.DefId) middle.Fingerprint {
			if d == k {
				return middle.Fingerprint{uint64(kVersion)}
			}
			return middle.Fingerprint{1, 2}
		})
		middle.OwnerPosFingerprintQuery.ProvideFor(e.tcx, fp)
		middle.ImplSetFingerprintQuery.ProvideFor(e.tcx, func(*middle.Ctxt, middle.ImplSetKey) middle.Fingerprint { return middle.Fingerprint{1, 2} })
		middle.CrateTableFingerprintQuery.ProvideFor(e.tcx, func(*middle.Ctxt, middle.CrateTableKey) middle.Fingerprint { return middle.Fingerprint{1, 2} })
		if cache != nil {
			middle.ItemCacheQuery.ProvideFor(e.tcx, func(*middle.Ctxt, struct{}) middle.ItemCache { return cache })
		}
		return e, cfg, k
	}
	dump := func(e *env, p *middle.MonoItemPartitions) string {
		var b bytes.Buffer
		if err := PrintMonoItems(e.tcx, &b, p); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}

	e0, cfg, _ := build(nil)
	off := collectAndPartition(e0.tcx, cfg)
	if off.CacheEntries != nil {
		t.Errorf("cache off: entries %v", off.CacheEntries)
	}

	cache := newCache()
	e1, cfg, _ := build(cache)
	cold := collectAndPartition(e1.tcx, cfg)
	if len(cold.CacheEntries) != len(cold.AllMonoItems) {
		t.Fatalf("cold: %d entries for %d items", len(cold.CacheEntries), len(cold.AllMonoItems))
	}
	cached := map[string]bool{}
	for i, it := range cold.AllMonoItems {
		en := cold.CacheEntries[i]
		if en == nil || en.Code != nil {
			t.Fatalf("cold: entry of %s = %+v, want a miss entry", e1.tcx.MonoItemString(it), en)
		}
		if storesAll || en.Deps.Complete() {
			cached[e1.tcx.MonoItemString(it)] = true
		}
		// What codegen does after compiling a miss.
		en.Code = []byte{1}
		cache.Store(e1.tcx, it, en)
	}
	if f, ok := cache.(middle.ItemCacheFlusher); ok {
		f.Flush()
	}
	if !cached["fn k"] {
		t.Fatalf("cold: k not cacheable")
	}

	e2, cfg, _ := build(newCache())
	mirOf := map[base.DefId]bool{}
	for _, it := range cold.AllMonoItems {
		if cached[e1.tcx.MonoItemString(it)] {
			mirOf[it.DefId()] = true
		}
	}
	middle.OptimizedMirQuery.ProvideFor(e2.tcx, func(tcx *middle.Ctxt, d base.DefId) *mir.Body {
		if mirOf[d] {
			t.Errorf("hot collection read the MIR of cached %s", tcx.DefPathStr(d))
		}
		tcx.RecordOwnerBody(d)
		return e2.mirs[d]
	})
	hot := collectAndPartition(e2.tcx, cfg)
	for i, en := range hot.CacheEntries {
		s := e2.tcx.MonoItemString(hot.AllMonoItems[i])
		if hit := en != nil && en.Code != nil; hit != cached[s] {
			t.Errorf("hot: %s hit=%v, want %v", s, hit, cached[s])
		}
	}
	d0, d1, d2 := dump(e0, off), dump(e1, cold), dump(e2, hot)
	if d0 != d1 || d0 != d2 {
		t.Errorf("mono-items dumps differ:\noff:\n%s\ncold:\n%s\nhot:\n%s", d0, d1, d2)
	}
	if len(hot.ExternalSymbols) != 1 || len(off.ExternalSymbols) != 1 {
		t.Errorf("external symbols: off %v, hot %v", off.ExternalSymbols, hot.ExternalSymbols)
	}
	return func(v int) (*env, *middle.MonoItemPartitions) {
		kVersion = v
		e, cfg, _ := build(newCache())
		return e, collectAndPartition(e.tcx, cfg)
	}
}
