package mono

import (
	"cmp"
	"os"
	"slices"
	"strconv"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// The codegen handoff: rustc's partitioning is replaced by a whole-program
// layout. Every item is defined exactly once with its explicit
// `#[linkage]` or external linkage; items carrying an exported symbol
// (cdylib/staticlib: rustc's C-level exports outside compiler_builtins)
// get default visibility, everything else is hidden. Codegen units only
// balance work across codegen goroutines: items are distributed by size
// estimate (largest first onto the lightest unit), which is deterministic.

// defaultNumCodegenUnits is the unit count when Opts.Jobs is unset; it is
// fixed (not GOMAXPROCS) so that object layout does not depend on the
// machine.
const defaultNumCodegenUnits = 16

// UsageMap records, for every collected item, the items it uses and the
// items using it (rustc UsageMap).
type UsageMap struct {
	used  map[mir.MonoItem][]mir.MonoItem
	users map[mir.MonoItem][]mir.MonoItem
}

// UsedItems returns the items item uses, in discovery order.
func (u *UsageMap) UsedItems(item mir.MonoItem) []mir.MonoItem { return u.used[item] }

// UserItems returns the items that use item (rustc get_user_items), in an
// unspecified but deterministic order.
func (u *UsageMap) UserItems(item mir.MonoItem) []mir.MonoItem { return u.users[item] }

// Collection is the result of collect_crate_mono_items.
type Collection struct {
	// Items are the collected items sorted by (symbol, def, printed form),
	// global_asm items last; Symbols and Sizes are parallel to Items (the
	// symbol name and rustc's size estimate of each item).
	Items   []mir.MonoItem
	Symbols []string
	Sizes   []int
	// Entries are the items' instance-cache entries, parallel to Items;
	// nil when the cache is off (see middle.MonoItemPartitions.CacheEntries).
	Entries []*middle.CachedItem
	// Deps are the base inputs each item's collection read, parallel to
	// Items; nil unless dependency recording is on.
	Deps []middle.DepSet
	// Roots are the collection's roots.
	Roots []mir.MonoItem
	// Usage is the usage graph between Items.
	Usage *UsageMap
	// Foreign are the foreign items referenced, sorted by DefId.
	Foreign []base.DefId
	// Imports are the symbols of used items defined by the linked library
	// image instead (not collected), sorted.
	Imports []string
	// Excluded (library images only) are the items left out of the image
	// (see middle.MonoItemPartitions.ImageExcluded).
	Excluded []middle.ExcludedItem
	// Errors are the post-monomorphization errors, sorted.
	Errors    []*middle.MonoError
	rootInfo  *rootInfo
	foreignOf map[mir.MonoItem][]base.DefId
}

// CollectCrateMonoItems collects the mono items of the final artifact
// (rustc collect_crate_mono_items) with the production configuration.
func CollectCrateMonoItems(tcx *middle.Ctxt) *Collection { return collectWith(tcx, config{}) }

func collectWith(tcx *middle.Ctxt, cfg config) *Collection {
	c := newCollector(tcx, cfg)
	var roots []usedItem
	var info *rootInfo
	if cfg.hasImage {
		roots, info = imageRoots(tcx, cfg.image.Crates(), c.nworkers, os.Getenv("GORUSTC_SYSROOT_STRICT") == "1")
	} else {
		c.exports = tcx.LinkedImageExports()
		c.cache = tcx.ItemCache()
		if cfg.noRoots {
			info = &rootInfo{exported: map[mir.MonoItem]bool{}, lazyBuiltins: cfg.lazy}
		} else {
			roots, info = collectRoots(tcx, cfg, c.nworkers)
		}
	}
	c.lazy = info.lazyBuiltins
	c.dropUnsupported = cfg.hasImage
	c.strict = cfg.hasImage && os.Getenv("GORUSTC_SYSROOT_STRICT") == "1"
	c.known = cfg.known
	walk := roots
	if len(cfg.seeds) > 0 {
		walk = slices.Clone(roots)
		for _, s := range cfg.seeds {
			walk = append(walk, usedItem{item: s})
		}
	}
	c.run(walk)

	recs := c.records
	excluded := info.excluded
	if len(c.dropped) > 0 {
		var more []middle.ExcludedItem
		recs, more = omitUnsupported(tcx, recs, c.dropped)
		excluded = append(excluded, more...)
	}
	slices.SortFunc(excluded, compareExcluded)
	slices.SortFunc(recs, func(a, b *itemRecord) int { return compareItems(tcx, a, b) })
	out := &Collection{rootInfo: info, Roots: rootItems(roots), Usage: &UsageMap{
		used:  make(map[mir.MonoItem][]mir.MonoItem, len(recs)),
		users: make(map[mir.MonoItem][]mir.MonoItem),
	}, foreignOf: make(map[mir.MonoItem][]base.DefId)}
	for _, r := range recs {
		out.Items = append(out.Items, r.item)
		out.Symbols = append(out.Symbols, r.symbol)
		out.Sizes = append(out.Sizes, r.size)
		if c.cache != nil {
			out.Entries = append(out.Entries, r.entry)
		}
		if tcx.DepsEnabled() {
			out.Deps = append(out.Deps, r.deps)
		}
		out.Usage.used[r.item] = r.used
		if len(r.foreign) > 0 {
			out.foreignOf[r.item] = r.foreign
		}
		for _, u := range r.used {
			out.Usage.users[u] = append(out.Usage.users[u], r.item)
		}
	}
	for d := range c.foreign {
		out.Foreign = append(out.Foreign, d)
	}
	slices.SortFunc(out.Foreign, compareDefs)
	out.Excluded = excluded
	out.Errors = c.errs
	slices.SortFunc(out.Errors, func(a, b *middle.MonoError) int {
		return cmp.Or(cmp.Compare(a.Span.Lo, b.Span.Lo), cmp.Compare(a.Msg, b.Msg))
	})
	for _, it := range c.imported.all() {
		out.Imports = append(out.Imports, tcx.MonoItemSymbolName(it))
	}
	slices.Sort(out.Imports)
	out.Imports = slices.Compact(out.Imports)
	out.Errors = slices.CompactFunc(out.Errors, func(a, b *middle.MonoError) bool { return *a == *b })
	return out
}

// omitUnsupported removes from a library image the dropped items' users,
// transitively: an image must not reference a symbol it does not define.
// Items reachable only through dropped items were never collected; items
// a removed user reached stay (exported code nothing in the image calls).
func omitUnsupported(tcx *middle.Ctxt, recs []*itemRecord, dropped []droppedItem) ([]*itemRecord, []middle.ExcludedItem) {
	users := make(map[mir.MonoItem][]*itemRecord, len(recs))
	for _, r := range recs {
		for _, u := range r.used {
			users[u] = append(users[u], r)
		}
	}
	gone := make(map[mir.MonoItem]bool)
	var out []middle.ExcludedItem
	var queue []mir.MonoItem
	for _, d := range dropped {
		if gone[d.item] {
			continue
		}
		gone[d.item] = true
		queue = append(queue, d.item)
		out = append(out, middle.ExcludedItem{Symbol: tcx.MonoItemSymbolName(d.item), Item: tcx.MonoItemString(d.item), Reason: d.err.Msg, Span: d.err.Span, Stage: "collect", Internal: d.internal})
	}
	for len(queue) > 0 {
		it := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		for _, r := range users[it] {
			if !gone[r.item] {
				gone[r.item] = true
				queue = append(queue, r.item)
				out = append(out, middle.ExcludedItem{Symbol: r.symbol, Item: tcx.MonoItemString(r.item), Reason: "uses " + tcx.MonoItemString(it), Span: r.span, Stage: "collect"})
			}
		}
	}
	recs = slices.DeleteFunc(recs, func(r *itemRecord) bool { return gone[r.item] })
	return recs, out
}

func compareExcluded(a, b middle.ExcludedItem) int {
	return cmp.Or(cmp.Compare(a.Symbol, b.Symbol), cmp.Compare(a.Item, b.Item))
}

func rootItems(roots []usedItem) []mir.MonoItem {
	out := make([]mir.MonoItem, len(roots))
	for i, r := range roots {
		out[i] = r.item
	}
	return out
}

func compareDefs(a, b base.DefId) int {
	return cmp.Or(cmp.Compare(a.Krate, b.Krate), cmp.Compare(a.Index, b.Index))
}

// compareItems orders items by symbol (global_asm last), then by def and
// printed form for the rare duplicate symbols (weak definitions).
func compareItems(tcx *middle.Ctxt, a, b *itemRecord) int {
	ag, bg := a.item.Kind == mir.MonoGlobalAsm, b.item.Kind == mir.MonoGlobalAsm
	if ag != bg {
		if ag {
			return 1
		}
		return -1
	}
	if c := cmp.Or(cmp.Compare(a.symbol, b.symbol), compareDefs(a.item.DefId(), b.item.DefId())); c != 0 {
		return c
	}
	return cmp.Compare(tcx.MonoItemString(a.item), tcx.MonoItemString(b.item))
}

// collectAndPartition collects and partitions with configuration cfg.
func collectAndPartition(tcx *middle.Ctxt, cfg config) *middle.MonoItemPartitions {
	if !cfg.hasImage {
		checkCrateType(tcx)
	}
	return partitionCollection(tcx, cfg, collectWith(tcx, cfg))
}

func checkCrateType(tcx *middle.Ctxt) {
	switch k := tcx.Sess().Opts.Kind; k {
	case session.CrateBin, session.CrateCdylib, session.CrateStaticlib:
	default:
		base.Unsupportedf(base.Span{}, "code generation for crate type %d is not supported (only bin, cdylib and staticlib)", k)
	}
}

// CollectionOf returns the collection behind the compilation's
// collect_and_partition_mono_items result (collecting if needed).
func CollectionOf(tcx *middle.Ctxt) *Collection {
	c, _ := middle.MonoCollectionQuery.Get(tcx, struct{}{}).(*Collection)
	return c
}

// PartitionRecollected returns the partitions of exactly col's items (a
// Recollect result) for code generation: no entry wrapper, no allocator
// shim, linkage and visibility as a full build gives them.
func PartitionRecollected(tcx *middle.Ctxt, col *Collection) *middle.MonoItemPartitions {
	if col.rootInfo == nil {
		info := &rootInfo{exported: map[mir.MonoItem]bool{}, partial: true, linked: linkedCrates(tcx)}
		if tcx.Sess().Opts.Kind != session.CrateBin {
			for _, it := range col.Items {
				if exportedByAttrs(tcx, it) {
					info.exported[it] = true
				}
			}
		}
		col.rootInfo = info
	}
	return partitionCollection(tcx, config{}, col)
}

// exportedByAttrs reports whether item is a C-level export of the
// artifact (what the roots tables mark as RootExtern outside
// compiler_builtins and std-internal symbols).
func exportedByAttrs(tcx *middle.Ctxt, item mir.MonoItem) bool {
	var def base.DefId
	switch item.Kind {
	case mir.MonoFn:
		if item.Instance.Def.Tag != ty.InstItem || item.Instance.Args.Len() > 0 {
			return false
		}
		def = item.Instance.DefId()
	case mir.MonoStatic:
		def = item.Def
	default:
		return false
	}
	if syntax.ContainsAttrName(tcx.HirKrateAttrs(def.Krate), "compiler_builtins") {
		return false
	}
	a := tcx.CodegenFnAttrs(def)
	return a.ContainsExternIndicator() && !a.Has(middle.AttrRustcStdInternalSymbol) && !a.Has(middle.AttrExternallyImplementableItem)
}

// stdInternalByAttrs reports whether item is a non-generic
// `#[rustc_std_internal_symbol]` or externally implementable item.
func stdInternalByAttrs(tcx *middle.Ctxt, item mir.MonoItem) bool {
	var def base.DefId
	switch item.Kind {
	case mir.MonoFn:
		if item.Instance.Def.Tag != ty.InstItem || item.Instance.Args.Len() > 0 {
			return false
		}
		def = item.Instance.DefId()
	case mir.MonoStatic:
		def = item.Def
	default:
		return false
	}
	a := tcx.CodegenFnAttrs(def)
	return a.Has(middle.AttrRustcStdInternalSymbol) || a.Has(middle.AttrExternallyImplementableItem)
}

// partitionCollection partitions col.
func partitionCollection(tcx *middle.Ctxt, cfg config, col *Collection) *middle.MonoItemPartitions {
	sess := tcx.Sess()
	info := col.rootInfo
	p := &middle.MonoItemPartitions{
		AllMonoItems:  col.Items,
		HasEntry:      info.hasEntry,
		EntryFn:       info.entry,
		StartInstance: info.start,
		ImageImports:  col.Imports,
		ImageExcluded: col.Excluded,
		CacheEntries:  col.Entries,
		Errors:        col.Errors,
	}

	// Exported symbols: everything for a library image, rustc's C-level
	// exports for cdylib/staticlib, nothing for executables.
	exportedSyms := map[string]bool{}
	if cfg.hasImage {
		for _, s := range col.Symbols {
			if s != "" {
				exportedSyms[s] = true
			}
		}
		for s := range exportedSyms {
			p.ExportedSymbols = append(p.ExportedSymbols, s)
		}
		slices.Sort(p.ExportedSymbols)
	} else if sess.Opts.Kind != session.CrateBin {
		for i, it := range col.Items {
			if info.exported[it] {
				exportedSyms[col.Symbols[i]] = true
			}
		}
		for s := range exportedSyms {
			p.ExportedSymbols = append(p.ExportedSymbols, s)
		}
		slices.Sort(p.ExportedSymbols)
	}

	// An executable linked against a library image exports the
	// std-internal items it defines for the image (the selected panic
	// runtime's `__rust_start_panic`/`__rust_panic_cleanup`, a
	// `#[global_allocator]`'s `__rust_alloc`...): the image imports them.
	if !cfg.hasImage && tcx.LinkedImageExports() != nil {
		n := len(p.ExportedSymbols)
		for i, it := range col.Items {
			if (info.stdInternal[it] || info.partial && stdInternalByAttrs(tcx, it)) && !exportedSyms[col.Symbols[i]] {
				exportedSyms[col.Symbols[i]] = true
				p.ExportedSymbols = append(p.ExportedSymbols, col.Symbols[i])
			}
		}
		if len(p.ExportedSymbols) != n {
			slices.Sort(p.ExportedSymbols)
		}
	}

	// External symbols: foreign items whose symbol no collected item
	// defines.
	defined := make(map[string]bool, len(col.Symbols))
	for _, s := range col.Symbols {
		defined[s] = true
	}
	for _, d := range col.Foreign {
		name := tcx.MonoItemSymbolName(mir.MonoStaticItem(d))
		if defined[name] {
			continue
		}
		a := tcx.CodegenFnAttrs(d)
		p.ExternalSymbols = append(p.ExternalSymbols, middle.ExternalSymbol{
			Name:     name,
			Def:      d,
			IsStatic: tcx.IsStatic(d),
			Weak:     a.ImportLinkage == middle.LinkageExternalWeak,
		})
	}
	slices.SortStableFunc(p.ExternalSymbols, func(a, b middle.ExternalSymbol) int { return cmp.Compare(a.Name, b.Name) })

	p.CodegenUnits = partition(tcx, col, exportedSyms)
	p.NativeLibs = nativeLibs(tcx, info.linked)
	switch {
	case cfg.hasImage:
		p.ImageUsers = col.Usage.users
	case !info.partial:
		p.Allocator = allocatorShim(tcx, info)
	}
	return p
}

// itemLinkage returns the linkage of item: its `#[linkage]` or external
// (rustc MonoItem::explicit_linkage).
func itemLinkage(tcx *middle.Ctxt, item mir.MonoItem) mir.Linkage {
	var a *middle.CodegenFnAttrs
	switch item.Kind {
	case mir.MonoFn:
		if !(hir.DefKind{Tag: tcx.DefKind(item.Instance.DefId())}).HasCodegenAttrs() {
			return mir.LinkageExternal
		}
		a = tcx.CodegenInstanceAttrs(item.Instance.Def)
	case mir.MonoStatic:
		a = tcx.CodegenFnAttrs(item.Def)
	default:
		return mir.LinkageExternal
	}
	switch a.Linkage {
	case middle.LinkageAvailableExternally:
		return mir.LinkageAvailableExternally
	case middle.LinkageExternalWeak:
		return mir.LinkageExternalWeak
	case middle.LinkageInternal:
		return mir.LinkageInternal
	case middle.LinkageLinkOnceAny:
		return mir.LinkageLinkOnceAny
	case middle.LinkageLinkOnceODR:
		return mir.LinkageLinkOnceODR
	case middle.LinkageWeakAny:
		return mir.LinkageWeakAny
	case middle.LinkageWeakODR:
		return mir.LinkageWeakODR
	}
	return mir.LinkageExternal
}

// partition places the items into size-balanced codegen units.
func partition(tcx *middle.Ctxt, col *Collection, exported map[string]bool) []*mir.CodegenUnit {
	n := tcx.Sess().Opts.Jobs
	if n <= 0 {
		n = defaultNumCodegenUnits
	}
	n = min(n, len(col.Items))
	if n == 0 {
		return nil
	}
	order := make([]int, len(col.Items))
	for i := range order {
		order[i] = i
	}
	// Largest first; ties keep the symbol order.
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(col.Sizes[b], col.Sizes[a]) })
	unitOf := make([]int, len(col.Items))
	load := make([]int, n)
	for _, i := range order {
		best := 0
		for u := 1; u < n; u++ {
			if load[u] < load[best] {
				best = u
			}
		}
		unitOf[i] = best
		load[best] += col.Sizes[i]
	}
	units := make([]*mir.CodegenUnit, n)
	for u := range units {
		units[u] = mir.NewCodegenUnit("cgu." + strconv.Itoa(u))
		units[u].Primary = u == 0
	}
	for i, it := range col.Items {
		vis := mir.VisibilityHidden
		if exported[col.Symbols[i]] {
			vis = mir.VisibilityDefault
		}
		units[unitOf[i]].Add(it, mir.MonoItemData{
			Linkage:      itemLinkage(tcx, it),
			Visibility:   vis,
			SizeEstimate: col.Sizes[i],
		})
	}
	return units
}

// allocatorMethods are the shim functions of the default allocator (rustc
// ALLOCATOR_METHODS).
var allocatorMethods = []middle.AllocatorMethod{
	{Name: "alloc", Inputs: []middle.AllocatorTy{middle.AllocTyLayout}, Output: middle.AllocTyResultPtr},
	{Name: "dealloc", Inputs: []middle.AllocatorTy{middle.AllocTyPtr, middle.AllocTyLayout}, Output: middle.AllocTyUnit},
	{Name: "realloc", Inputs: []middle.AllocatorTy{middle.AllocTyPtr, middle.AllocTyLayout, middle.AllocTyUsize}, Output: middle.AllocTyResultPtr},
	{Name: "alloc_zeroed", Inputs: []middle.AllocatorTy{middle.AllocTyLayout}, Output: middle.AllocTyResultPtr},
}

// allocatorShim decides the allocator of the artifact (rustc
// CrateLoader::inject_allocator_crate and allocator_shim_contents).
func allocatorShim(tcx *middle.Ctxt, info *rootInfo) middle.AllocatorShim {
	needs, defaultLib := false, false
	for _, c := range info.linked {
		attrs := tcx.HirKrateAttrs(c)
		needs = needs || syntax.ContainsAttrName(attrs, "needs_allocator")
		defaultLib = defaultLib || syntax.ContainsAttrName(attrs, "default_lib_allocator")
	}
	if !needs {
		return middle.AllocatorShim{}
	}
	var s middle.AllocatorShim
	if info.hasGlobalAlloc {
		s.Kind = middle.AllocatorGlobal
	} else {
		if !defaultLib {
			base.Bugf("mono: no global memory allocator found but one is required; link to std or add `#[global_allocator]`")
		}
		s.Kind = middle.AllocatorDefault
		s.Methods = append(s.Methods, allocatorMethods...)
	}
	if info.hasAllocErrorHandler {
		s.ErrorHandlerKind = middle.AllocatorGlobal
	} else {
		s.ErrorHandlerKind = middle.AllocatorDefault
		s.Methods = append(s.Methods, middle.AllocatorMethod{Name: "alloc_error_handler", Inputs: []middle.AllocatorTy{middle.AllocTyLayout}, Output: middle.AllocTyNever})
	}
	return s
}
