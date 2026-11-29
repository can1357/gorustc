package typeck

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
	"cmd/compile/internal/rust/ty"
)

// The typeck facts cache over the on-disk store (perf-design §3.6, C10).
//
// Key: cache.KindTypeckFacts over sha256(stable crate id ‖ def-path hash
// of the typeck root ‖ options hash). An entry is valid while every base
// input its type check recorded keeps its fingerprint; a stale entry is a
// miss, overwritten by the next Store.
//
// Dependency sets are stored like the instance cache's (mono/itemcache.go):
// one middle.DepTable per compilation that stores entries, written under
// its own key by Flush; an entry names its table and the set's id in it.
// A missing table (no Flush, eviction) makes its entries misses.
//
// Entry value (version 1):
//
//	byte      version
//	[16]byte  dependency table key, uvarint set id
//	uvarint   n; n × (def, ty)   hidden types of the opaques the root defines
//	uvarint   m; m × (def, ty)   type_of of its closures and fed anon consts
//
// Types are written with one ty.Enc (back-references shared); DefIds as
// (stable crate id, def-path hash). An entry naming a definition that no
// longer exists is a miss.

const factsCacheVersion = 1

// NewFactsCache returns the typeck facts cache of compilations with options
// hash opts over store. It implements middle.ItemCacheFlusher: call Flush
// once after the last Store.
func NewFactsCache(store *cache.Store, opts [16]byte) middle.TypeckFactsCache {
	return &factsCache{store: store, opts: opts, readers: map[cache.Key]*middle.DepTableReader{}}
}

type factsCache struct {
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

func (c *factsCache) key(tcx *middle.Ctxt, root base.DefId) cache.Key {
	var b [32]byte
	binary.LittleEndian.PutUint64(b[0:], tcx.Crate(root.Krate).StableID)
	binary.LittleEndian.PutUint64(b[8:], tcx.DefPathHash(root))
	copy(b[16:], c.opts[:])
	sum := sha256.Sum256(b[:])
	return cache.MakeKey(cache.KindTypeckFacts, sum[:])
}

// deps validates set id of table k and returns it re-interned.
func (c *factsCache) deps(tcx *middle.Ctxt, k cache.Key, id uint32) (middle.DepSet, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rd, ok := c.readers[k]
	if !ok {
		if c.tab != nil && k == c.tabKey {
			// Our own table, not flushed yet: an entry stored by this
			// compilation is not looked up again (the query memoizes).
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

// Lookup returns the entry of root if it is present, decodes and its
// dependencies are unchanged.
func (c *factsCache) Lookup(tcx *middle.Ctxt, root base.DefId) (*middle.TypeckFacts, middle.DepSet, bool) {
	v, ok := c.store.Get(c.key(tcx, root))
	if !ok {
		return nil, middle.DepSet{}, false
	}
	r := codec.NewReader(v)
	var tabKey cache.Key
	var id uint32
	if !decodeGuard(func() {
		if r.Byte() != factsCacheVersion {
			panic(&codec.Error{Off: 0, Msg: "version"})
		}
		tabKey = cache.Key(r.Raw(16))
		id = uint32(r.Uvarint())
	}) {
		return nil, middle.DepSet{}, false
	}
	deps, valid := c.deps(tcx, tabKey, id)
	if !valid {
		return nil, middle.DepSet{}, false
	}
	f, ok := decodeTypeckFacts(tcx, r)
	if !ok {
		return nil, middle.DepSet{}, false
	}
	return f, deps, true
}

// Store writes f as the entry of root. Entries whose dependency set is
// incomplete are not stored.
func (c *factsCache) Store(tcx *middle.Ctxt, root base.DefId, f *middle.TypeckFacts, deps middle.DepSet) {
	if !deps.Complete() {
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
		c.tabKey = cache.MakeKey(cache.KindTypeckFacts, sum[:])
	}
	depID := c.tab.Add(deps)
	tabKey := c.tabKey
	c.mu.Unlock()

	var w codec.Writer
	w.Byte(factsCacheVersion)
	w.Raw(tabKey[:])
	w.Uvarint(uint64(depID))
	encodeTypeckFacts(tcx, &w, f)
	c.store.Put(c.key(tcx, root), w.Bytes())
}

// Flush writes the dependency table of the entries stored.
func (c *factsCache) Flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tab != nil {
		c.store.Put(c.tabKey, c.tab.Bytes())
	}
}

// encodeTypeckFacts writes the facts part of an entry.
func encodeTypeckFacts(tcx *middle.Ctxt, w *codec.Writer, f *middle.TypeckFacts) {
	h := factsHooks{tcx}
	enc := ty.NewEnc(w, h)
	defer enc.Release()
	for _, l := range [2][]middle.DefType{f.HiddenTypes, f.Types} {
		w.Uvarint(uint64(len(l)))
		for _, e := range l {
			h.EncodeDefId(w, e.Def)
			enc.Ty(e.Ty)
		}
	}
}

// decodeTypeckFacts reads what encodeTypeckFacts wrote; false if the data
// is malformed or names a definition that does not exist.
func decodeTypeckFacts(tcx *middle.Ctxt, r *codec.Reader) (f *middle.TypeckFacts, ok bool) {
	h := factsHooks{tcx}
	d := ty.NewDec(r, h)
	defer d.Release()
	f = &middle.TypeckFacts{}
	ok = decodeGuard(func() {
		for _, l := range [2]*[]middle.DefType{&f.HiddenTypes, &f.Types} {
			n := r.Uvarint()
			if n > 1<<20 { // corrupt: no body has that many closures
				panic(&codec.Error{Off: r.Pos(), Msg: "facts count"})
			}
			if n > 0 {
				*l = make([]middle.DefType, n)
			}
			for j := range *l {
				def := h.DecodeDefId(r)
				t, err := d.Ty()
				if err != nil {
					panic(&codec.Error{Off: r.Pos(), Msg: err.Error()})
				}
				(*l)[j] = middle.DefType{Def: def, Ty: t}
			}
		}
		if !r.Done() {
			panic(&codec.Error{Off: r.Pos(), Msg: "trailing data"})
		}
	})
	if !ok {
		return nil, false
	}
	return f, true
}

// decodeGuard runs f and reports false if it panicked with a codec error.
func decodeGuard(f func()) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, isCodec := r.(*codec.Error); !isCodec {
				panic(r)
			}
			ok = false
		}
	}()
	f()
	return true
}

// factsHooks write DefIds in their session-independent form; facts hold
// no spans.
type factsHooks struct{ tcx *middle.Ctxt }

func (h factsHooks) EncodeDefId(w *codec.Writer, d base.DefId) {
	w.U64(h.tcx.Crate(d.Krate).StableID)
	w.U64(h.tcx.DefPathHash(d))
}

func (h factsHooks) DecodeDefId(r *codec.Reader) base.DefId {
	off := r.Pos()
	crate, dph := r.U64(), r.U64()
	d, ok := h.tcx.DefIdOfStable(crate, dph)
	if !ok {
		panic(&codec.Error{Off: off, Msg: "unknown definition"})
	}
	return d
}

func (factsHooks) EncodeSymbol(w *codec.Writer, s string) { w.String(s) }
func (factsHooks) DecodeSymbol(r *codec.Reader) string    { return r.String() }

func (factsHooks) EncodeSpan(*codec.Writer, base.Span) {
	base.Bugf("typeck: facts cache: span in a type")
}

func (factsHooks) DecodeSpan(r *codec.Reader) base.Span {
	panic(&codec.Error{Off: r.Pos(), Msg: "span in a type"})
}

func (h factsHooks) AdtDef(d base.DefId) *ty.AdtDef {
	switch h.tcx.DefKind(d) {
	case base.DefStruct, base.DefEnum, base.DefUnion:
		return h.tcx.AdtDef(d)
	}
	return nil
}
