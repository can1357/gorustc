package mono

import (
	"slices"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Root collection (rustc collect_roots with MonoItemCollectionStrategy::
// Lazy, extended to the whole crate graph).
//
// rustc compiles every dependency to an rlib that holds code for the
// crate's reachable non-generic items, and the final link pulls in, besides
// what the program references, every C-level exported symbol, `#[used]`
// static and `#[rustc_std_internal_symbol]` item of the linked crates
// (rustc_codegen_ssa back/linker.rs linked_symbols: "symbols.o"). gorustc
// compiles no library separately, so it roots exactly those items, in
// every linked crate, plus what rustc roots in the crate being compiled:
//
//   - every crate type: in each linked crate except compiler_builtins, the
//     non-generic functions and
//     statics whose codegen attributes carry an extern indicator
//     (`#[no_mangle]`, `#[export_name]`, `#[linkage]`,
//     `#[rustc_std_internal_symbol]`, weak lang items such as
//     `#[panic_handler]`), the `#[used]`/`#[used(linker)]`/
//     `#[used(compiler)]` statics (which covers `.init_array` constructors
//     registered through `#[link_section]`), and every `global_asm!`;
//   - every static of the root crate (rustc roots all local statics);
//   - bin: the entry function and `lang_start::<main's return type>`.
//
// compiler_builtins is linked as an archive whose members rustc's linker
// pulls in only when referenced, so its exported functions and statics are
// collected lazily: when the program references their symbol through an
// `extern` block, or when the backend may call it (backend_libcall_symbols:
// 128-bit division, memcpy, ...). Its `#[used]` statics stay roots.
//
// Linked crates are all crates of the graph except proc-macro crates and
// the panic runtime not selected by -C panic. The candidates come from each
// crate's codegen roots table (crate_codegen_roots: items carrying an export
// attribute, with linkage, symbol, genericness and role; served from
// metadata for upstream crates) and the crate's native libraries from
// crate_native_libs. Nothing of an upstream crate is lowered; only the root
// crate's item list is read, for its statics.

// rootInfo is what root collection learned besides the roots.
type rootInfo struct {
	// partial: the items of a Recollect (no roots, entry or allocator).
	partial bool
	// stdInternal are the std-internal roots (rustc_std_internal_symbol,
	// externally implementable items) outside compiler_builtins.
	stdInternal map[mir.MonoItem]bool
	// excluded (library images) are the roots left out of the image.
	excluded []middle.ExcludedItem
	hasEntry bool
	entry    base.DefId
	start    ty.Instance
	// exported are the roots with a C-level exported symbol (rustc
	// SymbolExportLevel::C outside compiler_builtins).
	exported map[mir.MonoItem]bool
	// lazyBuiltins maps the symbols of compiler_builtins' exported items
	// to those items; they are collected only when referenced.
	lazyBuiltins map[string]mir.MonoItem
	// hasGlobalAlloc / hasAllocErrorHandler: a `#[global_allocator]` or
	// `#[alloc_error_handler]` defines the `__rust_*` functions.
	hasGlobalAlloc       bool
	hasAllocErrorHandler bool
	linked               []base.CrateNum
}

// linkedCrates returns the crates whose code is part of the artifact.
func linkedCrates(tcx *middle.Ctxt) []base.CrateNum {
	var runtimes []base.CrateNum
	var out []base.CrateNum
	for _, c := range tcx.Crates() {
		if tcx.Crate(c).IsProcMacro() {
			continue
		}
		if syntax.ContainsAttrName(tcx.HirKrateAttrs(c), "panic_runtime") {
			runtimes = append(runtimes, c)
			continue
		}
		out = append(out, c)
	}
	if len(runtimes) > 0 {
		want := "panic_abort"
		if tcx.Sess().Opts.Panic == session.PanicUnwind {
			want = "panic_unwind"
		}
		var sel base.CrateNum
		found := false
		for _, c := range runtimes {
			if tcx.CrateName(c) == want {
				sel, found = c, true
			}
		}
		if !found && len(runtimes) == 1 {
			sel, found = runtimes[0], true
		}
		if !found {
			base.Unsupportedf(base.Span{}, "cannot choose a panic runtime among %d `#![panic_runtime]` crates", len(runtimes))
		}
		out = append(out, sel)
		slices.Sort(out)
	}
	return out
}

// crateRoots scans crate c for attribute roots.
type crateRoots struct {
	roots                []usedItem
	lazy                 map[string]mir.MonoItem
	exported             []mir.MonoItem
	stdInternal          []mir.MonoItem
	hasGlobalAlloc       bool
	hasAllocErrorHandler bool
}

// collectRoots finds the roots of the artifact.
func collectRoots(tcx *middle.Ctxt, cfg config, workers int) ([]usedItem, *rootInfo) {
	info := &rootInfo{exported: make(map[mir.MonoItem]bool), stdInternal: make(map[mir.MonoItem]bool), lazyBuiltins: make(map[string]mir.MonoItem), linked: linkedCrates(tcx)}
	root := tcx.Sess().Graph.Root

	// Scan the crates in parallel.
	per := make([]crateRoots, len(info.linked))
	next := make(chan int, len(info.linked))
	for i := range info.linked {
		next <- i
	}
	close(next)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var panics []any
	for range min(workers, len(info.linked)) {
		wg.Add(1)
		go func(tcx *middle.Ctxt) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					mu.Lock()
					panics = append(panics, r)
					mu.Unlock()
				}
			}()
			for i := range next {
				c := info.linked[i]
				per[i] = scanCrate(tcx, c, c == root)
			}
		}(tcx.Fork())
	}
	wg.Wait()
	if len(panics) > 0 {
		panic(panics[0])
	}

	var roots []usedItem
	for _, cr := range per {
		roots = append(roots, cr.roots...)
		for _, it := range cr.exported {
			info.exported[it] = true
		}
		for _, it := range cr.stdInternal {
			info.stdInternal[it] = true
		}
		for sym, it := range cr.lazy {
			info.lazyBuiltins[sym] = it
		}
		info.hasGlobalAlloc = info.hasGlobalAlloc || cr.hasGlobalAlloc
		info.hasAllocErrorHandler = info.hasAllocErrorHandler || cr.hasAllocErrorHandler
	}

	if len(info.lazyBuiltins) > 0 {
		for _, sym := range tcx.BackendLibcallSymbols() {
			if it, ok := info.lazyBuiltins[sym]; ok {
				roots = append(roots, usedItem{it, base.Span{}})
			}
		}
	}

	if tcx.Sess().Opts.Kind == session.CrateBin {
		entryFn := cfg.entryFn
		if entryFn == nil {
			entryFn = defaultEntryFn
		}
		if main, ok := entryFn(tcx); ok {
			roots = append(roots, pushExtraEntryRoots(tcx, info, main)...)
		}
	}

	// Only instantiable items can be code-generated (rustc
	// MonoItem::is_instantiable).
	roots = slices.DeleteFunc(roots, func(u usedItem) bool { return !isInstantiable(tcx, u.item) })
	return roots, info
}

// defSpan is the span recorded for def by the def collector: root spans
// only label errors, and tcx.DefSpan would lower the item's HIR.
func defSpan(tcx *middle.Ctxt, def base.DefId) base.Span { return tcx.DefData(def).Span }

// pushExtraEntryRoots roots main and `lang_start::<main's return type>`
// (rustc push_extra_entry_roots).
func pushExtraEntryRoots(tcx *middle.Ctxt, info *rootInfo, main base.DefId) []usedItem {
	info.hasEntry, info.entry = true, main
	mainInst := ty.NewInstance(main, ty.GenericArgs{})
	out := []usedItem{{mir.MonoFnItem(mainInst), defSpan(tcx, main)}}
	start, ok := tcx.LangItems().StartFn()
	if !ok {
		base.Bugf("mono: using `fn main` requires the standard library (no `start` lang item)")
	}
	ret := tcx.NormalizeErasingRegions(ty.FullyMonomorphized, tcx.FnSig(main).Output())
	info.start = tcx.ExpectResolveInstance(ty.FullyMonomorphized, start, ty.NewArgsFromTys(ret), base.Span{})
	return append(out, usedItem{mir.MonoFnItem(info.start), base.Span{}})
}

// isInstantiable reports whether all predicates of item hold (rustc
// MonoItem::is_instantiable).
func isInstantiable(tcx *middle.Ctxt, item mir.MonoItem) bool {
	switch item.Kind {
	case mir.MonoFn:
		return !tcx.InstantiateAndCheckImpossibleClauses(item.Instance.DefId(), item.Instance.Args)
	case mir.MonoStatic:
		return !tcx.InstantiateAndCheckImpossibleClauses(item.Def, ty.GenericArgs{})
	}
	return true
}

// firstAttrStr returns the string value of the first `#[name = ".."]`.
func firstAttrStr(attrs []*syntax.Attribute, name string) (string, bool) {
	return syntax.FirstAttrValueStrByName(attrs, name)
}
