package mono

import (
	"fmt"
	"hash/maphash"
	"math/rand/v2"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// The mono item collector (a port of rustc_monomorphize/src/collector.rs).
//
// rustc walks the mono item graph depth-first from every root, one root
// per thread, sharing a visited set. gorustc runs the same per-item step
// (collect_items_rec minus the recursion) from a pool of workers fed by a
// shared work list: each worker owns a forked query context, takes an
// item, computes the items it uses and queues those it is the first to
// insert into the shared visited set. The visited set is the result; it is
// a pure function of the roots, so the output does not depend on
// scheduling. Only "used" collection is implemented (rustc
// CollectionMode::UsedItems): rustc's "mentioned items" pass exists to
// report const-evaluation errors in code that optimizations removed, which
// a compiler for valid programs does not need; required_consts are still
// evaluated so that a failing constant is reported.
//
// rustc tracks the recursion depth of each def along the current DFS path
// (recursion_depths). Here every work item carries its discovery path as a
// parent-linked list of (def, depth) frames; the depth of a function item
// is one more than the depth of the nearest frame with the same def. A
// polymorphic recursion therefore hits the limit on its unique discovery
// chain exactly as in rustc.

// itemRecord is what the collector learned about one mono item.
type itemRecord struct {
	item   mir.MonoItem
	span   base.Span
	symbol string
	// size is rustc's size estimate (statements plus terminators for
	// bodies, 1 otherwise).
	size int
	// used are the items used by this item (rustc UsageMap::used_map).
	used []mir.MonoItem
	// foreign are the foreign items the item references, deduplicated,
	// in first-reference order.
	foreign []base.DefId
	// entry is the item's instance-cache entry (see
	// middle.MonoItemPartitions.CacheEntries), nil if none.
	entry *middle.CachedItem
	// deps are the base inputs the item's collection read (empty unless
	// dependency recording is on; the entry's for a cache hit).
	deps middle.DepSet
}

// droppedItem is an item left out of a library image.
type droppedItem struct {
	item     mir.MonoItem
	err      *middle.MonoError
	internal bool
}

// imageFailure classifies a panic while collecting item for a library
// image: an Unsupported construct, or (unless strict) an ICE or runtime
// panic, which is kept with its Go stack as the reason.
func imageFailure(r any, item mir.MonoItem, strict bool) (droppedItem, bool) {
	if ice, ok := r.(*base.ICE); ok {
		if ice.Unsupported {
			return droppedItem{item: item, err: &middle.MonoError{Span: ice.Span, Msg: ice.Msg}}, true
		}
		if strict {
			return droppedItem{}, false
		}
		msg := "internal compiler error: " + ice.Msg
		if len(ice.Stack) > 0 {
			msg += "\n" + string(ice.Stack)
		}
		return droppedItem{item: item, err: &middle.MonoError{Span: ice.Span, Msg: msg}, internal: true}, true
	}
	if strict {
		return droppedItem{}, false
	}
	return droppedItem{item: item, err: &middle.MonoError{Msg: fmt.Sprintf("panic: %v\n%s", r, debug.Stack())}, internal: true}, true
}

// pathFrame is one frame of the discovery path of a work item.
type pathFrame struct {
	def    base.DefId
	depth  int
	parent *pathFrame
}

type workItem struct {
	item mir.MonoItem
	span base.Span
	path *pathFrame
}

const numShards = 64

// itemSet is a concurrent set of mono items (rustc SharedState::visited).
type itemSet struct {
	seed   maphash.Seed
	shards [numShards]struct {
		mu sync.Mutex
		m  map[mir.MonoItem]struct{}
		_  [48]byte // pad to a cache line
	}
}

func newItemSet() *itemSet {
	s := &itemSet{seed: maphash.MakeSeed()}
	for i := range s.shards {
		s.shards[i].m = make(map[mir.MonoItem]struct{})
	}
	return s
}

// all returns the members in unspecified order.
func (s *itemSet) all() []mir.MonoItem {
	var out []mir.MonoItem
	for i := range s.shards {
		for it := range s.shards[i].m {
			out = append(out, it)
		}
	}
	return out
}

// insert adds it and reports whether it was not present.
func (s *itemSet) insert(it mir.MonoItem) bool {
	sh := &s.shards[maphash.Comparable(s.seed, it)%numShards]
	sh.mu.Lock()
	_, ok := sh.m[it]
	if !ok {
		sh.m[it] = struct{}{}
	}
	sh.mu.Unlock()
	return !ok
}

// config tunes one collection run; the zero value is the production
// setting.
type config struct {
	// workers is the number of goroutines; 0 uses Opts.Jobs or
	// GOMAXPROCS.
	workers int
	// shuffleSeed, when nonzero, makes workers take random work items
	// instead of the most recent one (determinism tests).
	shuffleSeed int64
	// entryFn finds the entry function (collect.EntryFn by default).
	entryFn func(tcx *middle.Ctxt) (base.DefId, bool)
	// image, when set, collects the library image of image.Crates()
	// instead of the artifact's items.
	image    middle.LibraryImageKey
	hasImage bool
	// seeds are collected in addition to the roots, and known stops the
	// walk (Recollect). noRoots skips the root scan (the roots are in the
	// incremental state); lazy then are compiler_builtins' lazily
	// collected exports.
	seeds   []mir.MonoItem
	known   func(tcx *middle.Ctxt, item mir.MonoItem) bool
	noRoots bool
	lazy    map[string]mir.MonoItem
}

// collector is the state shared by the workers of one collection.
type collector struct {
	tcx   *middle.Ctxt
	limit int
	// lazy are compiler_builtins' exported items by symbol, collected when
	// an extern block references the symbol.
	lazy     map[string]mir.MonoItem
	replaced map[string]bool
	// visitDebugInfo mirrors rustc's DebugInfo::Full visit of
	// var_debug_info constants.
	visitDebugInfo bool

	visited *itemSet
	// exports is the export table of the linked library image (nil when
	// none); items it defines are recorded in imported, not collected.
	exports  middle.ImageExports
	imported *itemSet
	// cache is the instance cache (nil when off): hits supply an item's
	// edges without its MIR; misses record their dependencies.
	cache middle.ItemCache
	// known (Recollect) reports the items whose
	// collection is still valid: the walk stops there, like at image
	// items, without collecting them again.
	known func(tcx *middle.Ctxt, item mir.MonoItem) bool
	// dropUnsupported (library images) drops an item whose collection
	// hits valid Rust the compiler does not handle yet, instead of failing
	// the collection; see omitUnsupported.
	dropUnsupported bool
	// strict (GORUSTC_SYSROOT_STRICT=1) keeps ICEs and runtime panics
	// fatal in library images.
	strict bool

	mu       sync.Mutex
	cond     *sync.Cond
	work     []workItem
	pending  int // queued plus in progress
	rng      *rand.Rand
	records  []*itemRecord
	foreign  map[base.DefId]struct{}
	errs     []*middle.MonoError
	dropped  []droppedItem
	panics   []any
	fatal    atomic.Bool
	nworkers int
}

func newCollector(tcx *middle.Ctxt, cfg config) *collector {
	c := &collector{
		tcx:      tcx,
		limit:    recursionLimit(tcx),
		replaced: tcx.BackendReplacedIntrinsics(),
		visited:  newItemSet(),
		imported: newItemSet(),
		foreign:  make(map[base.DefId]struct{}),
	}
	c.visitDebugInfo = tcx.Sess().Opts.DebugInfo >= 2
	c.cond = sync.NewCond(&c.mu)
	if cfg.shuffleSeed != 0 {
		c.rng = rand.New(rand.NewPCG(uint64(cfg.shuffleSeed), 0x9e3779b97f4a7c15))
	}
	c.nworkers = cfg.workers
	if c.nworkers <= 0 {
		c.nworkers = tcx.Sess().Opts.Jobs
	}
	if c.nworkers <= 0 {
		c.nworkers = runtime.GOMAXPROCS(0)
	}
	return c
}

// recursionLimit is the root crate's `#![recursion_limit]` (rustc
// tcx.recursion_limit(), default 128).
func recursionLimit(tcx *middle.Ctxt) int {
	root := tcx.Sess().Graph.Root
	if s, ok := firstAttrStr(tcx.HirKrateAttrs(root), "recursion_limit"); ok {
		n := 0
		for _, ch := range s {
			if ch < '0' || ch > '9' {
				base.Bugf("mono: invalid `#![recursion_limit = %q]`", s)
			}
			n = n*10 + int(ch-'0')
			if n > 1<<30 {
				n = 1 << 30
			}
		}
		return n
	}
	return 128
}

// run collects everything reachable from roots (rustc
// collect_crate_mono_items' graph walk). Roots are deduplicated.
func (c *collector) run(roots []usedItem) {
	for _, r := range roots {
		if c.definedByImage(c.tcx, r.item) {
			c.imported.insert(r.item)
			continue
		}
		if c.known != nil && c.known(c.tcx, r.item) {
			continue
		}
		if c.visited.insert(r.item) {
			c.work = append(c.work, workItem{item: r.item, span: r.span})
			c.pending++
		}
	}
	var wg sync.WaitGroup
	for range c.nworkers {
		wg.Add(1)
		go func(tcx *middle.Ctxt) {
			defer wg.Done()
			w := &worker{c: c, tcx: tcx}
			for {
				wi, ok := c.take()
				if !ok {
					return
				}
				w.runOne(wi)
			}
		}(c.tcx.Fork())
	}
	wg.Wait()
	if len(c.panics) > 0 {
		slices.SortFunc(c.panics, func(a, b any) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
		panic(c.panics[0])
	}
}

// definedByImage reports whether the linked library image defines item
// (boundary-aware collection, perf-design §3.2): the walk stops there.
func (c *collector) definedByImage(tcx *middle.Ctxt, item mir.MonoItem) bool {
	if c.known != nil && c.known(tcx, item) {
		return false
	}
	return c.exports != nil && item.Kind != mir.MonoGlobalAsm && c.exports.Defines(tcx.MonoItemSymbolName(item))
}

// take returns the next work item, blocking while other workers may still
// produce some; false when the walk is complete.
func (c *collector) take() (workItem, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.work) == 0 {
		if c.pending == 0 {
			return workItem{}, false
		}
		c.cond.Wait()
	}
	i := len(c.work) - 1
	if c.rng != nil {
		j := c.rng.IntN(len(c.work))
		c.work[i], c.work[j] = c.work[j], c.work[i]
	}
	wi := c.work[i]
	c.work = c.work[:i]
	return wi, true
}

// finish records an item and queues its newly discovered uses.
func (c *collector) finish(rec *itemRecord, next []workItem, foreign []base.DefId, errs []*middle.MonoError) {
	c.mu.Lock()
	if rec != nil {
		c.records = append(c.records, rec)
	}
	for _, d := range foreign {
		c.foreign[d] = struct{}{}
	}
	c.errs = append(c.errs, errs...)
	if !c.fatal.Load() {
		c.work = append(c.work, next...)
		c.pending += len(next)
	}
	c.pending--
	c.mu.Unlock()
	c.cond.Broadcast()
}

// worker processes work items with its own query context.
type worker struct {
	c   *collector
	tcx *middle.Ctxt

	// Per-item scratch, reset by runOne.
	out     monoItems
	foreign []base.DefId
	errs    []*middle.MonoError
	seen    map[mir.AllocId]struct{}
}

// usedItem is a mono item with the span that caused its use.
type usedItem struct {
	item mir.MonoItem
	span base.Span
}

// monoItems is an insertion-ordered set of items keeping the first span
// (rustc MonoItems).
type monoItems struct {
	items []usedItem
	index map[mir.MonoItem]struct{}
}

func (m *monoItems) push(it mir.MonoItem, span base.Span) {
	if m.index == nil {
		m.index = make(map[mir.MonoItem]struct{})
	}
	if _, ok := m.index[it]; ok {
		return
	}
	m.index[it] = struct{}{}
	m.items = append(m.items, usedItem{it, span})
}

func (m *monoItems) reset() {
	m.items = m.items[:0]
	clear(m.index)
}

func (w *worker) error(span base.Span, format string, args ...any) {
	w.errs = append(w.errs, &middle.MonoError{Span: span, Msg: fmt.Sprintf(format, args...)})
}

// fatalError records an error that stops the collection (rustc
// emit_fatal).
func (w *worker) fatalError(span base.Span, format string, args ...any) {
	w.error(span, format, args...)
	w.c.fatal.Store(true)
}

// runOne is collect_items_rec for one item, without the recursion.
func (w *worker) runOne(wi workItem) {
	w.out.reset()
	w.foreign = w.foreign[:0]
	w.errs = nil
	clear(w.seen)
	var rec *itemRecord
	var next []workItem
	func() {
		defer func() {
			if r := recover(); r != nil {
				if w.c.dropUnsupported {
					if d, ok := imageFailure(r, wi.item, w.c.strict); ok {
						w.c.mu.Lock()
						w.c.dropped = append(w.c.dropped, d)
						w.c.mu.Unlock()
						w.foreign, w.errs = w.foreign[:0], nil
						rec, next = nil, nil
						return
					}
				}
				if _, ok := r.(*base.ICE); !ok {
					// A runtime error: keep the worker's stack, which
					// the re-panic in run would lose.
					r = &base.ICE{Msg: fmt.Sprintf("%v (in mono collection of %s)", r, w.tcx.MonoItemString(wi.item)), Stack: debug.Stack()}
				}
				w.c.mu.Lock()
				w.c.panics = append(w.c.panics, r)
				w.c.mu.Unlock()
				w.c.fatal.Store(true)
				rec, next = nil, nil
			}
		}()
		if w.c.fatal.Load() {
			return
		}
		rec, next = w.process(wi)
	}()
	w.c.finish(rec, next, w.foreign, w.errs)
}

func (w *worker) process(wi workItem) (*itemRecord, []workItem) {
	tcx := w.tcx
	rec := &itemRecord{item: wi.item, span: wi.span, size: 1}
	childPath := wi.path
	var miss *middle.CachedItem // entry of a cacheable miss, completed below
	if wi.item.Kind == mir.MonoFn {
		frame, ok := w.checkRecursionLimit(wi.item.Instance, wi.span, wi.path)
		if !ok {
			return nil, nil
		}
		childPath = frame
	}
	hit := false
	if w.c.cache != nil {
		if e, ok := w.c.cache.Lookup(tcx, wi.item); ok {
			// Hit: the entry's edges replace the walk of the item's MIR.
			for _, u := range e.Uses {
				w.out.items = append(w.out.items, usedItem{item: u})
			}
			w.foreign = append(w.foreign, e.Foreign...)
			rec.size = e.Size
			rec.entry = e
			rec.deps = e.Deps
			hit = true
		}
	}
	if !hit {
		ok := true
		if tcx.DepsEnabled() {
			rec.deps = tcx.Recording(func() { ok = w.collectItem(wi, rec) })
		} else {
			ok = w.collectItem(wi, rec)
		}
		if !ok {
			return nil, nil
		}
		// Completeness is checked when the entry is stored: DepSet
		// flattens lazily and the check would flatten every item's set.
		if w.c.cache != nil && tcx.DepsEnabled() && len(w.errs) == 0 {
			miss = &middle.CachedItem{Deps: rec.deps, Size: rec.size}
			rec.entry = miss
		}
	}
	rec.symbol = tcx.MonoItemSymbolName(wi.item)
	rec.used = make([]mir.MonoItem, len(w.out.items))
	for _, d := range w.foreign {
		if !slices.Contains(rec.foreign, d) {
			rec.foreign = append(rec.foreign, d)
		}
	}
	var next []workItem
	for i, u := range w.out.items {
		rec.used[i] = u.item
		if w.c.definedByImage(w.tcx, u.item) {
			w.c.imported.insert(u.item)
			continue
		}
		if w.c.known != nil && w.c.known(w.tcx, u.item) {
			continue
		}
		if w.c.visited.insert(u.item) {
			next = append(next, workItem{item: u.item, span: u.span, path: childPath})
		}
	}
	if miss != nil {
		miss.Uses, miss.Foreign = rec.used, rec.foreign
	}
	return rec, next
}

// collectItem collects the uses of wi.item into w.out and w.foreign
// (the per-kind arms of collect_items_rec), setting rec.size; false after
// a fatal error.
func (w *worker) collectItem(wi workItem, rec *itemRecord) bool {
	switch wi.item.Kind {
	case mir.MonoStatic:
		w.collectStatic(wi)
	case mir.MonoFn:
		size, ok := w.collectItemsOfInstance(wi.item.Instance)
		if !ok {
			return false
		}
		rec.size = size
	case mir.MonoGlobalAsm:
		w.collectGlobalAsm(wi.item.Def)
	}
	return true
}

// checkRecursionLimit computes the depth of inst's def on the discovery
// path and fails with rustc's fatal error past the limit (rustc
// check_recursion_limit). It returns the frame for inst's uses.
func (w *worker) checkRecursionLimit(inst ty.Instance, span base.Span, path *pathFrame) (*pathFrame, bool) {
	def := inst.DefId()
	depth := 0
	for f := path; f != nil; f = f.parent {
		if f.def == def {
			depth = f.depth + 1
			break
		}
	}
	adjusted := depth
	if w.tcx.IsLangItem(def, middle.LangItemDropGlue) {
		// drop_glue creates tight monomorphization loops: more margin.
		adjusted = depth / 4
	}
	if adjusted > w.c.limit {
		w.fatalError(span, "reached the recursion limit while instantiating `%s`", w.tcx.InstanceString(inst))
		return nil, false
	}
	return &pathFrame{def: def, depth: depth, parent: path}, true
}

// collectStatic is the MonoItem::Static arm of collect_items_rec.
func (w *worker) collectStatic(wi workItem) {
	tcx := w.tcx
	def := wi.item.Def
	if !tcx.DefData(def).StaticNested {
		t := tcx.InstanceTy(ty.NewInstance(def, ty.GenericArgs{}), ty.FullyMonomorphized)
		w.visitDropUse(t, true, wi.span)
	}
	alloc, err := tcx.EvalStaticInitializer(def)
	if err != nil {
		w.error(tcx.DefSpan(def), "could not evaluate static initializer of `%s`: %v", tcx.DefPathStr(def), err)
		return
	}
	for _, p := range alloc.Provenance.Ptrs {
		w.collectAlloc(p.Prov.AllocId())
	}
	// rustc's needs_thread_local_shim is false on this target
	// (dll_tls_export): `#[thread_local]` statics are accessed directly.
}

// collectGlobalAsm is the MonoItem::GlobalAsm arm of collect_items_rec.
func (w *worker) collectGlobalAsm(def base.DefId) {
	tcx := w.tcx
	item := tcx.HirExpectItem(def)
	ga, ok := item.Kind.(*hir.ItemGlobalAsm)
	if !ok {
		base.Bugf("mono: global_asm mono item %s is not a global_asm! item", tcx.DefPathDebugStr(def))
	}
	for _, op := range ga.Asm.Operands {
		switch o := op.Op.(type) {
		case *hir.AsmConst:
			val, err := tcx.ConstEvalPoly(o.AnonConst.DefId)
			if err != nil {
				if err.Kind == mir.TooGeneric {
					base.Bugf("mono: asm const cannot be resolved; too generic")
				}
				w.error(op.Span, "%v", err)
				continue
			}
			w.collectConstValue(val)
		case *hir.AsmSymFn:
			t := tcx.Typeck(def).ExprTy(o.Expr)
			w.visitFnUse(t, false, op.Span)
		case *hir.AsmSymStatic:
			w.pushStatic(o.DefId, op.Span)
		default:
			base.Bugf("mono: invalid operand type %T for global_asm!", op.Op)
		}
	}
}

// shouldCodegenLocally reports whether inst gets a mono item (rustc
// should_codegen_locally). The whole program is one compilation, so
// everything is instantiated here except foreign items, which are
// recorded as external symbols.
func (w *worker) shouldCodegenLocally(inst ty.Instance) bool {
	def, ok := inst.Def.DefIdIfNotGuaranteedLocalCodegen()
	if !ok {
		return true
	}
	if w.tcx.IsForeignItem(def) {
		w.foreign = append(w.foreign, def)
		if len(w.c.lazy) > 0 {
			if it, ok := w.c.lazy[w.tcx.MonoItemSymbolName(mir.MonoStaticItem(def))]; ok {
				w.out.push(it, base.Span{})
			}
		}
		return false
	}
	return true
}

// pushStatic adds static def (rustc's "collecting static" paths).
func (w *worker) pushStatic(def base.DefId, span base.Span) {
	if w.shouldCodegenLocally(ty.NewInstance(def, ty.GenericArgs{})) {
		w.out.push(mir.MonoStaticItem(def), span)
	}
}

func (w *worker) pushFn(inst ty.Instance, span base.Span) {
	w.out.push(mir.MonoFnItem(inst), span)
}

// visitDropUse is rustc visit_drop_use.
func (w *worker) visitDropUse(t *ty.Ty, direct bool, span base.Span) {
	w.visitInstanceUse(w.tcx.ResolveDropGlue(t), direct, span)
}

// visitFnUse is rustc visit_fn_use: t must be monomorphic.
func (w *worker) visitFnUse(t *ty.Ty, direct bool, span base.Span) {
	if t.Kind() != ty.FnDef {
		return
	}
	tcx := w.tcx
	var inst ty.Instance
	if direct {
		inst = tcx.ExpectResolveInstance(ty.FullyMonomorphized, t.DefId(), t.Args(), span)
	} else {
		var ok bool
		inst, ok = tcx.ResolveInstanceForFnPtr(ty.FullyMonomorphized, t.DefId(), t.Args())
		if !ok {
			base.Bugf("mono: failed to resolve instance for %s", tcx.TyString(t))
		}
	}
	w.visitInstanceUse(inst, direct, span)
}

// validityIntrinsics are the intrinsics codegen lowers to nothing or a
// call to panic_nounwind (rustc ValidityRequirement::from_intrinsic).
var validityIntrinsics = map[string]bool{
	"assert_inhabited":               true,
	"assert_zero_valid":              true,
	"assert_mem_uninitialized_valid": true,
}

// visitInstanceUse is rustc visit_instance_use.
func (w *worker) visitInstanceUse(inst ty.Instance, direct bool, span base.Span) {
	tcx := w.tcx
	if !w.shouldCodegenLocally(inst) {
		return
	}
	if intr := tcx.Intrinsic(inst.DefId()); intr != nil {
		if validityIntrinsics[intr.Name] {
			def := tcx.RequireLangItem(middle.LangItemPanicNounwind, span)
			p := ty.NewInstance(def, ty.GenericArgs{})
			if w.shouldCodegenLocally(p) {
				w.pushFn(p, span)
			}
		} else if !intr.MustBeOverridden && !w.c.replaced[intr.Name] {
			// Code-generate the fallback body.
			fb := ty.NewInstance(inst.DefId(), inst.Args)
			if w.shouldCodegenLocally(fb) {
				w.pushFn(fb, span)
			}
		}
	}
	switch inst.Def.Tag {
	case ty.InstVirtual, ty.InstIntrinsic, ty.InstLlvmIntrinsic:
		if !direct {
			base.Bugf("mono: %s being reified", tcx.InstanceString(inst))
		}
	case ty.InstThreadLocalShim:
		base.Bugf("mono: %s being reified", tcx.InstanceString(inst))
	case ty.InstDropGlue:
		// Empty drop glue is only emitted when its address is taken.
		if inst.Def.Ty != nil || !direct {
			w.pushFn(inst, span)
		}
	default:
		w.pushFn(inst, span)
	}
}

// collectAlloc scans a const-eval allocation for functions, vtables and
// statics (rustc collect_alloc).
func (w *worker) collectAlloc(id mir.AllocId) {
	tcx := w.tcx
	a := tcx.GlobalAlloc(id)
	switch a.Kind {
	case mir.GlobalStatic:
		if tcx.IsThreadLocalStatic(a.Def) {
			base.Bugf("mono: allocation pointing to thread local static %s", tcx.DefPathStr(a.Def))
		}
		w.pushStatic(a.Def, base.Span{})
	case mir.GlobalMemory:
		if len(a.Memory.Provenance.Ptrs) == 0 {
			return
		}
		if w.seen == nil {
			w.seen = make(map[mir.AllocId]struct{})
		}
		if _, ok := w.seen[id]; ok {
			return
		}
		w.seen[id] = struct{}{}
		for _, p := range a.Memory.Provenance.Ptrs {
			w.collectAlloc(p.Prov.AllocId())
		}
	case mir.GlobalFunction:
		if w.shouldCodegenLocally(a.Instance) {
			w.pushFn(a.Instance, base.Span{})
		}
	case mir.GlobalVTable:
		w.collectVtableAlloc(a.Ty, a.Preds)
	case mir.GlobalTypeId:
	}
}

// collectVtableAlloc collects the function pointers of the vtable of t
// for the trait object predicates preds: what collect_alloc finds in rustc's
// vtable_allocation (drop glue if t needs drop, the method entries, and
// the supertrait vtables of TraitVPtr entries).
func (w *worker) collectVtableAlloc(t *ty.Ty, preds ty.ExistentialPredicates) {
	tcx := w.tcx
	if principal, ok := preds.Principal(); ok {
		w.collectVtableEntries(t, principal.WithSelfTy(t), map[ty.TraitRef]bool{})
	} else if tcx.NeedsDrop(ty.FullyMonomorphized, t) {
		w.pushFnPtr(tcx.ResolveDropGlue(t))
	}
}

func (w *worker) collectVtableEntries(t *ty.Ty, tr ty.TraitRef, done map[ty.TraitRef]bool) {
	if done[tr] {
		return
	}
	done[tr] = true
	tcx := w.tcx
	for _, e := range tcx.VtableEntries(tr) {
		switch e.Kind {
		case middle.VtblMetadataDropInPlace:
			if tcx.NeedsDrop(ty.FullyMonomorphized, t) {
				w.pushFnPtr(tcx.ResolveDropGlue(t))
			}
		case middle.VtblMethod:
			w.pushFnPtr(e.Instance)
		case middle.VtblTraitVPtr:
			w.collectVtableEntries(t, e.TraitRef, done)
		}
	}
}

// pushFnPtr adds the target of a function pointer stored in memory (the
// GlobalAlloc::Function arm of collect_alloc).
func (w *worker) pushFnPtr(inst ty.Instance) {
	if w.shouldCodegenLocally(inst) {
		w.pushFn(inst, base.Span{})
	}
}

// collectConstValue is rustc collect_const_value.
func (w *worker) collectConstValue(v mir.ConstValue) {
	switch v.Kind {
	case mir.ConstValScalar:
		if v.Scalar.IsPtr {
			w.collectAlloc(v.Scalar.Ptr.Prov.AllocId())
		}
	case mir.ConstValIndirect, mir.ConstValSlice:
		w.collectAlloc(v.AllocId)
	}
}

// createMonoItemsForVtableMethods adds the methods of the vtable of
// implTy for the trait object type traitTy, and its drop glue (rustc
// create_mono_items_for_vtable_methods).
func (w *worker) createMonoItemsForVtableMethods(traitTy, implTy *ty.Ty, span base.Span) {
	tcx := w.tcx
	if traitTy.Kind() != ty.Dynamic {
		base.Bugf("mono: create_mono_items_for_vtable_methods: %s is not a trait type", tcx.TyString(traitTy))
	}
	if principal, ok := traitTy.Preds().Principal(); ok {
		for _, e := range tcx.VtableEntries(principal.WithSelfTy(implTy)) {
			// Supertrait vtables (TraitVPtr) only hold methods already
			// listed.
			if e.Kind == middle.VtblMethod && w.shouldCodegenLocally(e.Instance) {
				w.pushFn(e.Instance, span)
			}
		}
	}
	if tcx.NeedsDrop(ty.FullyMonomorphized, implTy) {
		w.visitDropUse(implTy, false, span)
	}
}

// findTailsForUnsizing returns the pair of types an unsizing coercion
// from source to target builds metadata for (rustc
// find_tails_for_unsizing).
func (w *worker) findTailsForUnsizing(source, target *ty.Ty) (*ty.Ty, *ty.Ty) {
	tcx := w.tcx
	env := ty.FullyMonomorphized
	switch {
	case source.Kind() == ty.Pat && target.Kind() == ty.Pat:
		return w.findTailsForUnsizing(source.Elem(), target.Elem())
	case source.Kind() == ty.Ref && (target.Kind() == ty.Ref || target.Kind() == ty.RawPtr),
		source.Kind() == ty.RawPtr && target.Kind() == ty.RawPtr:
		return tcx.StructLockstepTailsForCodegen(source.Elem(), target.Elem(), env)
	}
	if source.IsBox() && target.IsBox() {
		return tcx.StructLockstepTailsForCodegen(source.BoxedTy(), target.BoxedTy(), env)
	}
	if source.Kind() == ty.Adt && target.Kind() == ty.Adt {
		if source.AdtDef() != target.AdtDef() {
			base.Bugf("mono: unsizing between different ADTs %s -> %s", tcx.TyString(source), tcx.TyString(target))
		}
		idx := w.customCoerceUnsizeInfo(source, target)
		field := source.AdtDef().NonEnumVariant().Fields[idx].Did
		ft := tcx.TypeOf(field)
		sf := tcx.NormalizeErasingRegions(env, ty.Instantiate(ft, source.Args()))
		tf := tcx.NormalizeErasingRegions(env, ty.Instantiate(ft, target.Args()))
		return w.findTailsForUnsizing(sf, tf)
	}
	base.Bugf("mono: find_vtable_types_for_unsizing: invalid coercion %s -> %s", tcx.TyString(source), tcx.TyString(target))
	return nil, nil
}

// customCoerceUnsizeInfo returns the index of the field a struct
// CoerceUnsized impl coerces (rustc custom_coerce_unsize_info).
func (w *worker) customCoerceUnsizeInfo(source, target *ty.Ty) int {
	tcx := w.tcx
	trait := tcx.RequireLangItem(middle.LangItemCoerceUnsized, base.Span{})
	src, err := tcx.CodegenSelectCandidate(ty.FullyMonomorphized, ty.NewTraitRef(trait, ty.TypeArg(source), ty.TypeArg(target)))
	if err != nil || src.Kind != middle.ImplSourceUserDefined {
		base.Bugf("mono: invalid `CoerceUnsized` from %s to %s: %v", tcx.TyString(source), tcx.TyString(target), err)
	}
	return tcx.CoerceUnsizedInfo(src.Impl).Field
}

// collectItemsOfInstance scans the MIR of inst (rustc
// collect_items_of_instance in UsedItems mode). It returns the size
// estimate; false after a fatal error.
func (w *worker) collectItemsOfInstance(inst ty.Instance) (int, bool) {
	tcx := w.tcx
	// The body stays polymorphic: only the operands that produce edges
	// (callees, dropped types, casts, constants) are monomorphized. rustc's
	// check_normalization_error pass over every type of the body is not
	// ported: it only turns a normalization overflow (an invalid program)
	// into a diagnostic.
	body := tcx.InstanceMir(inst.Def)
	v := &usedCollector{w: w, tcx: tcx, body: body, inst: inst}
	if w.c.visitDebugInfo {
		for i := range body.VarDebugInfo {
			if c := body.VarDebugInfo[i].Const; c != nil {
				v.VisitConstOperand(c, mir.StartLocation)
			}
		}
	}
	codegenCrate := tcx.CodegenCrateOf(inst)
	reachable := mirutil.MonoReachable(tcx, inst, codegenCrate, body)
	for bb, ok := range reachable {
		if ok {
			mir.WalkBasicBlock(v, body, mir.BasicBlock(bb))
		}
	}
	// Required consts must evaluate; their values only feed "mentioned"
	// collection, which gorustc does not do.
	for i := range body.RequiredConsts {
		v.evalConstant(&body.RequiredConsts[i])
	}
	return sizeEstimate(inst, body), true
}

// sizeEstimate is rustc's size_estimate query.
func sizeEstimate(inst ty.Instance, body *mir.Body) int {
	switch inst.Def.Tag {
	case ty.InstItem, ty.InstDropGlue, ty.InstAsyncDropGlueCtorShim:
	default:
		return 1
	}
	n := 0
	for i := range body.BasicBlocks.All() {
		d := body.BasicBlocks.Get(mir.BasicBlock(i))
		for j := range d.Statements {
			switch d.Statements[j].Kind {
			case mir.StmtStorageLive, mir.StmtStorageDead:
			default:
				n++
			}
		}
		n++
	}
	return n
}
