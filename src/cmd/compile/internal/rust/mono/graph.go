package mono

import (
	"cmp"
	"fmt"
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/incr"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// The collection half of the persistent mono graph (perf-design §3.4.1).
// The graph itself (items, edges, refcounts, roots, the inverted
// dependency index and their storage in `<artifact>.gorustc-state`)
// belongs to package incr; mono fills it from a full collection
// (RecordGraph) and recomputes the items it reports stale (Recollect).
// An item's payload is its mono item in the instance-cache encoding (kind
// byte, then the ty-codec instance or the DefId as stable crate id and
// def-path hash), its key ItemIdentity, its kind the mir.MonoItemKind.
// An item whose dependency set is incomplete records the single input
// {Kind: DepIncomplete}, which the incremental driver treats as always
// changed.

// RecordGraph records the compilation's collection (the one behind
// collect_and_partition_mono_items; dependency recording must have been
// on) into st, normally empty: a cold build.
func RecordGraph(tcx *middle.Ctxt, st *incr.State) error {
	col := CollectionOf(tcx)
	if col == nil {
		return fmt.Errorf("mono: no collection to record")
	}
	if !tcx.DepsEnabled() {
		return fmt.Errorf("mono: the collection was made without dependency recording")
	}
	recordGraph(tcx, st, col)
	return nil
}

func recordGraph(tcx *middle.Ctxt, st *incr.State, col *Collection) {
	ids := make([]incr.ItemID, len(col.Items))
	for i, it := range col.Items {
		ids[i] = stateItem(tcx, st, it, col.Symbols[i])
	}
	st.SetRoots(RootItems(tcx, st, col.Roots))
	for i := range col.Items {
		st.SetItem(ids[i], itemData(tcx, st, col, i))
	}
}

// RootItems returns the state items of roots, adding the missing ones
// (stale until computed by Recollect), sorted. Roots the linked library
// image defines are not part of the graph.
func RootItems(tcx *middle.Ctxt, st *incr.State, roots []mir.MonoItem) []incr.ItemID {
	exports := tcx.LinkedImageExports()
	var out []incr.ItemID
	for _, r := range roots {
		if exports != nil && r.Kind != mir.MonoGlobalAsm && exports.Defines(tcx.MonoItemSymbolName(r)) {
			continue
		}
		out = append(out, stateItem(tcx, st, r, tcx.MonoItemSymbolName(r)))
	}
	slices.SortFunc(out, func(a, b incr.ItemID) int { return cmp.Compare(a, b) })
	return slices.Compact(out)
}

// AllRoots returns the roots of the artifact, as a full collection uses
// them (Collection.Roots).
func AllRoots(tcx *middle.Ctxt) []mir.MonoItem {
	c := newCollector(tcx, config{})
	roots, _ := collectRoots(tcx, config{}, c.nworkers)
	return rootItems(roots)
}

// RootsOf returns the roots that the crates crates contribute to the
// artifact (their codegen roots tables; for the root crate also its
// statics and the entry function's roots; for compiler_builtins the
// backend libcalls), for re-deriving the root set when those crates
// changed without scanning the others.
func RootsOf(tcx *middle.Ctxt, crates []base.CrateNum) []mir.MonoItem {
	root := tcx.Sess().Graph.Root
	info := &rootInfo{exported: map[mir.MonoItem]bool{}, lazyBuiltins: map[string]mir.MonoItem{}}
	var roots []usedItem
	for _, c := range crates {
		cr := scanCrate(tcx, c, c == root)
		roots = append(roots, cr.roots...)
		for sym, it := range cr.lazy {
			info.lazyBuiltins[sym] = it
		}
		if c == root && tcx.Sess().Opts.Kind == session.CrateBin {
			if main, ok := defaultEntryFn(tcx); ok {
				roots = append(roots, pushExtraEntryRoots(tcx, info, main)...)
			}
		}
	}
	for _, sym := range tcx.BackendLibcallSymbols() {
		if it, ok := info.lazyBuiltins[sym]; ok {
			roots = append(roots, usedItem{it, base.Span{}})
		}
	}
	var out []mir.MonoItem
	for _, r := range roots {
		if isInstantiable(tcx, r.item) {
			out = append(out, r.item)
		}
	}
	return out
}

// Recollect computes the stale items of st: items (normally from
// st.Invalidate) and every live stale item (st.Pending: new roots, items
// newly reached), each collected again under dependency recording; the
// walk stops at items whose state is valid. It returns the collection of
// exactly the recomputed items, for code generation.
func Recollect(tcx *middle.Ctxt, st *incr.State, items []incr.ItemID) (*Collection, error) {
	return recollect(tcx, config{}, st, items)
}

func recollect(tcx *middle.Ctxt, cfg config, st *incr.State, items []incr.ItemID) (*Collection, error) {
	lazy := lazyBuiltins(tcx)
	done := map[incr.ItemID]bool{}
	var out *Collection
	for round := 0; ; round++ {
		var seeds []mir.MonoItem
		for _, id := range append(items, st.Pending()...) {
			if done[id] || !st.Stale(id) {
				continue
			}
			done[id] = true
			it, ok := decodeMonoItemSafe(tcx, st.Payload(id))
			if !ok {
				if st.Live(id) {
					return nil, fmt.Errorf("mono: state item %s cannot be decoded (its definition is gone) but is still used", st.Symbol(id))
				}
				continue
			}
			seeds = append(seeds, it)
		}
		items = nil
		if len(seeds) == 0 {
			if out == nil {
				out = &Collection{Usage: &UsageMap{used: map[mir.MonoItem][]mir.MonoItem{}, users: map[mir.MonoItem][]mir.MonoItem{}}, foreignOf: map[mir.MonoItem][]base.DefId{}}
			}
			return out, nil
		}
		c := cfg
		c.seeds = seeds
		c.noRoots = true
		c.lazy = lazy
		c.known = func(tcx *middle.Ctxt, item mir.MonoItem) bool {
			id, ok := st.Lookup(incr.ItemKey(ItemIdentity(tcx, item)))
			return ok && !st.Stale(id)
		}
		col := collectWith(tcx, c)
		ids := make([]incr.ItemID, len(col.Items))
		for i, it := range col.Items {
			ids[i] = stateItem(tcx, st, it, col.Symbols[i])
			done[ids[i]] = true
		}
		for i := range col.Items {
			st.SetItem(ids[i], itemData(tcx, st, col, i))
		}
		out = mergeCollections(out, col)
	}
}

// stateItem returns the state item of item, adding it if missing.
func stateItem(tcx *middle.Ctxt, st *incr.State, item mir.MonoItem, symbol string) incr.ItemID {
	key := incr.ItemKey(ItemIdentity(tcx, item))
	if id, ok := st.Lookup(key); ok {
		return id
	}
	var w codec.Writer
	encodeMonoItem(tcx, &w, item)
	return st.AddItem(key, incr.ItemKind(item.Kind), symbol, w.Bytes())
}

// itemData is the state record of col.Items[i].
func itemData(tcx *middle.Ctxt, st *incr.State, col *Collection, i int) incr.ItemData {
	it := col.Items[i]
	d := incr.ItemData{Size: uint32(col.Sizes[i])}
	for _, u := range col.Usage.UsedItems(it) {
		// Items defined by a linked image are not part of the graph.
		if id, ok := st.Lookup(incr.ItemKey(ItemIdentity(tcx, u))); ok {
			d.Uses = append(d.Uses, id)
		}
	}
	for _, f := range foreignRefs(tcx, col.foreignOf[it]) {
		d.Foreign = append(d.Foreign, incr.Foreign{Symbol: f.Symbol, Flags: boolBits(f.IsStatic, f.Weak)})
	}
	var deps middle.DepSet
	if col.Deps != nil {
		deps = col.Deps[i]
	}
	if col.Deps == nil || !deps.Complete() {
		d.Deps = []incr.Dep{{DepKey: incr.DepKey{Kind: uint32(middle.DepIncomplete)}}}
		return d
	}
	deps.Visit(func(in middle.DepInput) {
		d.Deps = append(d.Deps, incr.Dep{
			DepKey: incr.DepKey{Kind: uint32(in.Kind), Sub: in.Sub, Crate: in.Crate, Crate2: in.Crate2, Key: in.Key},
			FP:     incr.Fingerprint(in.FP),
		})
	})
	return d
}

func foreignRefs(tcx *middle.Ctxt, defs []base.DefId) []ForeignRef {
	var out []ForeignRef
	for _, d := range defs {
		a := tcx.CodegenFnAttrs(d)
		out = append(out, ForeignRef{
			Symbol:   tcx.MonoItemSymbolName(mir.MonoStaticItem(d)),
			IsStatic: tcx.IsStatic(d),
			Weak:     a.ImportLinkage == middle.LinkageExternalWeak,
		})
	}
	return out
}

// lazyBuiltins maps the symbols of compiler_builtins' exports to their
// items, from that crate's roots table alone.
func lazyBuiltins(tcx *middle.Ctxt) map[string]mir.MonoItem {
	for _, c := range tcx.Crates() {
		if !tcx.Crate(c).IsProcMacro() && syntax.ContainsAttrName(tcx.HirKrateAttrs(c), "compiler_builtins") {
			return scanCrate(tcx, c, false).lazy
		}
	}
	return nil
}

// mergeCollections appends b's items to a (nil a: b).
func mergeCollections(a, b *Collection) *Collection {
	if a == nil {
		return b
	}
	a.Items = append(a.Items, b.Items...)
	a.Symbols = append(a.Symbols, b.Symbols...)
	a.Sizes = append(a.Sizes, b.Sizes...)
	a.Deps = append(a.Deps, b.Deps...)
	a.Entries = append(a.Entries, b.Entries...)
	for k, v := range b.Usage.used {
		a.Usage.used[k] = v
	}
	for k, v := range b.Usage.users {
		a.Usage.users[k] = append(a.Usage.users[k], v...)
	}
	for k, v := range b.foreignOf {
		a.foreignOf[k] = v
	}
	a.Foreign = append(a.Foreign, b.Foreign...)
	slices.SortFunc(a.Foreign, compareDefs)
	a.Foreign = slices.Compact(a.Foreign)
	a.Imports = append(a.Imports, b.Imports...)
	slices.Sort(a.Imports)
	a.Imports = slices.Compact(a.Imports)
	a.Errors = append(a.Errors, b.Errors...)
	return a
}

func decodeMonoItemSafe(tcx *middle.Ctxt, enc []byte) (item mir.MonoItem, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			if _, isCodec := r.(*codec.Error); !isCodec {
				panic(r)
			}
			ok = false
		}
	}()
	return decodeMonoItem(tcx, codec.NewReader(enc))
}

func encodeMonoItem(tcx *middle.Ctxt, w *codec.Writer, item mir.MonoItem) {
	h := cacheHooks{tcx}
	w.Byte(byte(item.Kind))
	if item.Kind == mir.MonoFn {
		e := ty.NewEnc(w, h)
		e.Instance(item.Instance)
		e.Release()
	} else {
		h.EncodeDefId(w, item.Def)
	}
}

func decodeMonoItem(tcx *middle.Ctxt, r *codec.Reader) (mir.MonoItem, bool) {
	h := cacheHooks{tcx}
	switch k := mir.MonoItemKind(r.Byte()); k {
	case mir.MonoFn:
		d := ty.NewDec(r, h)
		defer d.Release()
		inst, err := d.Instance()
		if err != nil {
			return mir.MonoItem{}, false
		}
		return mir.MonoFnItem(inst), true
	case mir.MonoStatic:
		return mir.MonoStaticItem(h.DecodeDefId(r)), true
	case mir.MonoGlobalAsm:
		return mir.MonoGlobalAsmItem(h.DecodeDefId(r)), true
	}
	return mir.MonoItem{}, false
}
