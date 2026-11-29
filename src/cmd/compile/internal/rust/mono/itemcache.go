package mono

import (
	"crypto/sha256"
	"encoding/binary"
	"os"
	"sync"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/cache"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// The instance cache over the on-disk store (perf-design §3.5, C7).
//
// Key: cache.KindInstance over sha256(ItemIdentity(item) ‖ options hash),
// so one entry per item and option set; the entry's recorded dependencies
// are validated on every lookup (a stale entry is a miss, overwritten by
// the next Store).
//
// Dependency sets are stored in their shared DAG form (middle.DepTable):
// one table per compilation that stores entries, holding every DAG node
// of every set stored once, written under its own key by Flush; an entry
// names its table and the set's id in it. A table that is missing (the
// storing process died before Flush, or eviction) makes its entries
// misses.
//
// Entry value (version 2):
//
//	byte      version
//	[16]byte  dependency table key, uvarint set id
//	uvarint   n; n × use (byte kind; fn: ty instance, static/global_asm:
//	          def) — one ty.Enc, back-references shared
//	uvarint   n; n × foreign def
//	uvarint   size
//	blob      code
//
// DefIds are written as (stable crate id, def-path hash) and resolved with
// middle's DefIdOfStable; an entry naming a definition that no longer
// exists is a miss.

const itemCacheVersion = 2

// NewItemCache returns the instance cache of compilations with options
// hash opts (perf-design §3.5: everything besides the item's identity
// that changes its code or its edges) over store. Call Flush (it
// implements middle.ItemCacheFlusher) once after the last Store.
func NewItemCache(store *cache.Store, opts [16]byte) middle.ItemCache {
	return &storeCache{store: store, opts: opts, readers: map[cache.Key]*middle.DepTableReader{}}
}

type storeCache struct {
	store *cache.Store
	opts  [16]byte

	mu sync.Mutex
	// tab collects the dependency DAG of the entries this compilation
	// stores, under tabKey (unique per compilation).
	tab    *middle.DepTable
	tabKey cache.Key
	// readers are the opened tables of entries looked up (nil: missing).
	readers map[cache.Key]*middle.DepTableReader
}

func (c *storeCache) key(tcx *middle.Ctxt, item mir.MonoItem) cache.Key {
	var b [32]byte
	id := ItemIdentity(tcx, item)
	copy(b[:16], id[:])
	copy(b[16:], c.opts[:])
	sum := sha256.Sum256(b[:])
	return cache.MakeKey(cache.KindInstance, sum[:])
}

// deps validates set id of table k and returns it re-interned.
func (c *storeCache) deps(tcx *middle.Ctxt, k cache.Key, id uint32) (middle.DepSet, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rd, ok := c.readers[k]
	if !ok {
		if c.tab != nil && k == c.tabKey {
			// Our own table, not flushed yet: its entries are not
			// looked up (each item is stored once per compilation).
			return middle.DepSet{}, false
		}
		if b, found := c.store.Get(k); found {
			// The reader keeps the handle it was opened with: give it
			// its own (it is used only under c.mu).
			rd, _ = tcx.Fork().OpenDepTable(b)
		}
		c.readers[k] = rd
	}
	if rd == nil || !rd.Valid(id) {
		return middle.DepSet{}, false
	}
	return rd.Set(id), true
}

// Lookup returns the entry of item if it is present, decodes and its
// dependencies are unchanged.
func (c *storeCache) Lookup(tcx *middle.Ctxt, item mir.MonoItem) (e *middle.CachedItem, ok bool) {
	v, ok := c.store.Get(c.key(tcx, item))
	if !ok {
		return nil, false
	}
	defer func() {
		if r := recover(); r != nil {
			if _, isCodec := r.(*codec.Error); !isCodec {
				panic(r)
			}
			e, ok = nil, false
		}
	}()
	r := codec.NewReader(v)
	if r.Byte() != itemCacheVersion {
		return nil, false
	}
	tabKey := cache.Key(r.Raw(16))
	deps, valid := c.deps(tcx, tabKey, uint32(r.Uvarint()))
	if !valid {
		return nil, false
	}
	h := cacheHooks{tcx}
	e = &middle.CachedItem{Deps: deps}
	d := ty.NewDec(r, h)
	defer d.Release()
	if n := r.Int(); n > 0 {
		e.Uses = make([]mir.MonoItem, n)
		for i := range e.Uses {
			switch k := mir.MonoItemKind(r.Byte()); k {
			case mir.MonoFn:
				inst, err := d.Instance()
				if err != nil {
					return nil, false
				}
				e.Uses[i] = mir.MonoFnItem(inst)
			case mir.MonoStatic:
				e.Uses[i] = mir.MonoStaticItem(h.DecodeDefId(r))
			case mir.MonoGlobalAsm:
				e.Uses[i] = mir.MonoGlobalAsmItem(h.DecodeDefId(r))
			default:
				return nil, false
			}
		}
	}
	if n := r.Int(); n > 0 {
		e.Foreign = make([]base.DefId, n)
		for i := range e.Foreign {
			e.Foreign[i] = h.DecodeDefId(r)
		}
	}
	e.Size = r.Int()
	e.Code = r.Blob()
	if !r.Done() {
		return nil, false
	}
	return e, true
}

// Store writes e as the entry of item. Entries whose dependency set is
// incomplete are not stored.
func (c *storeCache) Store(tcx *middle.Ctxt, item mir.MonoItem, e *middle.CachedItem) {
	if !e.Deps.Complete() {
		return
	}
	c.mu.Lock()
	if c.tab == nil {
		c.tab = middle.NewDepTable()
		var b [32]byte
		copy(b[:16], c.opts[:])
		binary.LittleEndian.PutUint64(b[16:], uint64(time.Now().UnixNano()))
		binary.LittleEndian.PutUint64(b[24:], uint64(os.Getpid()))
		sum := sha256.Sum256(b[:])
		c.tabKey = cache.MakeKey(cache.KindInstance, sum[:])
	}
	depID := c.tab.Add(e.Deps)
	tabKey := c.tabKey
	c.mu.Unlock()

	var w codec.Writer
	w.Byte(itemCacheVersion)
	w.Raw(tabKey[:])
	w.Uvarint(uint64(depID))
	h := cacheHooks{tcx}
	enc := ty.NewEnc(&w, h)
	w.Int(len(e.Uses))
	for _, u := range e.Uses {
		w.Byte(byte(u.Kind))
		if u.Kind == mir.MonoFn {
			enc.Instance(u.Instance)
		} else {
			h.EncodeDefId(&w, u.Def)
		}
	}
	enc.Release()
	w.Int(len(e.Foreign))
	for _, d := range e.Foreign {
		h.EncodeDefId(&w, d)
	}
	w.Int(e.Size)
	w.Blob(e.Code)
	c.store.Put(c.key(tcx, item), w.Bytes())
}

// Flush writes the dependency table of the entries stored.
func (c *storeCache) Flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tab != nil {
		c.store.Put(c.tabKey, c.tab.Bytes())
	}
}

// cacheHooks write DefIds in their session-independent form.
type cacheHooks struct{ tcx *middle.Ctxt }

func (h cacheHooks) EncodeDefId(w *codec.Writer, d base.DefId) {
	w.U64(h.tcx.Crate(d.Krate).StableID)
	w.U64(h.tcx.DefPathHash(d))
}

func (h cacheHooks) DecodeDefId(r *codec.Reader) base.DefId {
	off := r.Pos()
	crate, dph := r.U64(), r.U64()
	d, ok := h.tcx.DefIdOfStable(crate, dph)
	if !ok {
		panic(&codec.Error{Off: off, Msg: "unknown definition"})
	}
	return d
}

func (cacheHooks) EncodeSymbol(w *codec.Writer, s string) { w.String(s) }
func (cacheHooks) DecodeSymbol(r *codec.Reader) string    { return r.String() }

func (cacheHooks) EncodeSpan(*codec.Writer, base.Span) {
	base.Bugf("mono: instance cache: span in an instance")
}

func (cacheHooks) DecodeSpan(r *codec.Reader) base.Span {
	panic(&codec.Error{Off: r.Pos(), Msg: "span in an instance"})
}

func (h cacheHooks) AdtDef(d base.DefId) *ty.AdtDef {
	switch h.tcx.DefKind(d) {
	case base.DefStruct, base.DefEnum, base.DefUnion:
		return h.tcx.AdtDef(d)
	}
	return nil
}
