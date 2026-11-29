package mono

import (
	"slices"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Library images (perf-design §3.3): a shared object built once for a
// crate set (the sysroot → libstd-<key>.so) that later artifacts link
// against. Its roots follow rustc's eager collection strategy over the
// set (MonoItemCollectionStrategy::Eager in collect_roots): every
// monomorphic function and method, the provided methods of every
// non-generic trait impl, every static, the drop glue of every
// non-generic ADT that needs drop, and every global_asm item. Collection
// from these roots then adds every generic instance they reach; since all
// roots belong to the set, such instances mention only items reachable
// from it. Everything is exported.
//
// Not in an image: the panic runtimes (#![panic_runtime] crates are
// dropped from the set; the artifact selects one at link time), foreign
// items (imports, e.g. alloc's `__rust_alloc` that the artifact's
// allocator shim defines), the allocator shim itself (per artifact), and
// compiler_builtins' exports beyond the backend libcalls (collected
// lazily as in artifacts). Closures of non-generic bodies that nothing
// uses are not rooted (rustc roots them only under -Clink-dead-code /
// eager mode for incremental reuse; unreachable code is never needed).
// Weak lang items with std (`rust_begin_unwind`, `rust_eh_personality`)
// are ordinary roots of std and live in the image (§3.2).

// imageRoots returns the roots of the image of crates.
func imageRoots(tcx *middle.Ctxt, crates []base.CrateNum, workers int, strict bool) ([]usedItem, *rootInfo) {
	info := &rootInfo{exported: make(map[mir.MonoItem]bool), lazyBuiltins: make(map[string]mir.MonoItem)}
	for _, c := range crates {
		if tcx.Crate(c).IsProcMacro() || syntax.ContainsAttrName(tcx.HirKrateAttrs(c), "panic_runtime") {
			continue
		}
		info.linked = append(info.linked, c)
	}
	per := make([][]usedItem, len(info.linked))
	lazy := make([]map[string]mir.MonoItem, len(info.linked))
	excl := make([][]middle.ExcludedItem, len(info.linked))
	parallelEach(tcx, len(info.linked), workers, func(tcx *middle.Ctxt, i int) {
		per[i], lazy[i], excl[i] = imageCrateRoots(tcx, info.linked[i], strict)
	})
	var roots []usedItem
	for i := range per {
		roots = append(roots, per[i]...)
		for s, it := range lazy[i] {
			info.lazyBuiltins[s] = it
		}
		info.excluded = append(info.excluded, excl[i]...)
	}
	for _, sym := range tcx.BackendLibcallSymbols() {
		if it, ok := info.lazyBuiltins[sym]; ok {
			roots = append(roots, usedItem{it, base.Span{}})
		}
	}
	roots = slices.DeleteFunc(roots, func(u usedItem) bool {
		keep := false
		if d, failed := skipFailure(strict, u.item, func() { keep = isInstantiable(tcx, u.item) }); failed {
			info.excluded = append(info.excluded, middle.ExcludedItem{Symbol: tcx.MonoItemSymbolName(u.item), Item: tcx.MonoItemString(u.item), Reason: d.err.Msg, Span: d.err.Span, Stage: "collect", Internal: d.internal})
		}
		return !keep
	})
	return roots, info
}

// imageCrateRoots computes the eager roots of crate c.
func imageCrateRoots(tcx *middle.Ctxt, c base.CrateNum, strict bool) (out []usedItem, lazy map[string]mir.MonoItem, excluded []middle.ExcludedItem) {
	lazy = map[string]mir.MonoItem{}
	builtins := syntax.ContainsAttrName(tcx.HirKrateAttrs(c), "compiler_builtins")
	if builtins {
		// Only the referenced builtins (see collectRoots); their exports
		// are looked up by symbol.
		for _, r := range tcx.CrateCodegenRoots(c) {
			if r.Role&middle.RootUsed != 0 {
				out = append(out, usedItem{rootMonoItem(tcx, r.Def), defSpan(tcx, r.Def)})
			} else if r.Role&middle.RootExtern != 0 && !r.Generic {
				it := rootMonoItem(tcx, r.Def)
				sym := r.Symbol
				if sym == "" {
					sym = tcx.MonoItemSymbolName(it)
				}
				lazy[sym] = it
			}
		}
		return out, lazy, nil
	}
	items := tcx.HirCrateItems(c)
	exclude := func(def base.DefId, f func()) {
		if d, failed := skipFailure(strict, mir.MonoItem{}, f); failed {
			excluded = append(excluded, middle.ExcludedItem{Item: tcx.DefPathStr(def), Reason: d.err.Msg, Span: d.err.Span, Stage: "collect", Internal: d.internal})
		}
	}
	fnRoot := func(def base.DefId) {
		// `#[rustc_comptime]` fns (Constness::Const{always}) never reach
		// codegen; `#[rustc_force_inline]` ones are always inlined.
		if tcx.DefHasTypeOrConstParams(def) || syntax.ContainsAttrName(tcx.Attrs(def), "rustc_comptime") || tcx.CodegenFnAttrs(def).Inline == middle.InlineForce {
			return
		}
		out = append(out, usedItem{mir.MonoFnItem(ty.NewInstance(def, ty.GenericArgs{})), defSpan(tcx, def)})
	}
	for _, def := range items.FreeItems {
		switch tcx.DefKind(def) {
		case base.DefFn:
			fnRoot(def)
		case base.DefStatic:
			out = append(out, usedItem{mir.MonoStaticItem(def), defSpan(tcx, def)})
		case base.DefGlobalAsm:
			out = append(out, usedItem{mir.MonoGlobalAsmItem(def), defSpan(tcx, def)})
		case base.DefStruct, base.DefEnum, base.DefUnion:
			exclude(def, func() {
				if !tcx.DefHasTypeOrConstParams(def) && !tcx.InstantiateAndCheckImpossibleClauses(def, ty.GenericArgs{}) {
					if t := tcx.TypeOf(def); tcx.NeedsDrop(ty.FullyMonomorphized, t) {
						out = append(out, usedItem{mir.MonoFnItem(tcx.ResolveDropGlue(t)), defSpan(tcx, def)})
					}
				}
			})
		case base.DefImpl:
			if tcx.DefData(def).ImplOfTrait {
				exclude(def, func() { out = append(out, defaultImplRoots(tcx, def)...) })
			}
		}
	}
	for _, def := range items.ImplItems {
		if tcx.DefKind(def) == base.DefAssocFn {
			fnRoot(def)
		}
	}
	return out, lazy, excluded
}

// skipFailure runs f, absorbing an Unsupported panic or (unless strict)
// an ICE or runtime panic: a root the compiler cannot handle is left out
// of the image (its users are handled by omitUnsupported).
func skipFailure(strict bool, item mir.MonoItem, f func()) (d droppedItem, failed bool) {
	defer func() {
		if r := recover(); r != nil {
			if d, failed = imageFailure(r, item, strict); !failed {
				panic(r)
			}
		}
	}()
	f()
	return droppedItem{}, false
}

// rootMonoItem is the mono item of a non-generic fn or static.
func rootMonoItem(tcx *middle.Ctxt, def base.DefId) mir.MonoItem {
	if tcx.DefKind(def) == base.DefStatic {
		return mir.MonoStaticItem(def)
	}
	return mir.MonoFnItem(ty.NewInstance(def, ty.GenericArgs{}))
}

// defaultImplRoots returns the provided trait methods a non-generic trait
// impl does not override (rustc create_mono_items_for_default_impls).
func defaultImplRoots(tcx *middle.Ctxt, impl base.DefId) []usedItem {
	if tcx.ImplPolarity(impl) == ty.ImplNegative || tcx.DefHasTypeOrConstParams(impl) {
		return nil
	}
	if tcx.InstantiateAndCheckImpossibleClauses(impl, ty.GenericArgs{}) {
		return nil
	}
	tr, ok := tcx.ImplTraitRef(impl)
	if !ok {
		return nil
	}
	tr.Args = middle.NormalizeErasingRegionsOf(tcx, ty.FullyMonomorphized, tr.Args)
	overridden := tcx.ImplItemImplementorIds(impl)
	var out []usedItem
	for _, it := range tcx.AssociatedItems(tr.Def).InDefinitionOrder() {
		if !it.IsFn() {
			continue
		}
		if _, ok := overridden[it.Def]; ok {
			continue
		}
		if d := tcx.Defaultness(it.Def); !(d.Default && d.HasValue) || len(tcx.GenericsOf(it.Def).OwnParams) > 0 {
			continue
		}
		inst := tcx.ExpectResolveInstance(ty.FullyMonomorphized, it.Def, tr.Args, base.Span{})
		item := mir.MonoFnItem(inst)
		if isInstantiable(tcx, item) {
			out = append(out, usedItem{item, base.Span{}})
		}
	}
	return out
}

// parallelEach runs f(i) for i in [0, n) on up to workers goroutines with
// forked contexts, re-raising the first panic.
func parallelEach(tcx *middle.Ctxt, n, workers int, f func(tcx *middle.Ctxt, i int)) {
	next := make(chan int, n)
	for i := range n {
		next <- i
	}
	close(next)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var panics []any
	for range max(1, min(workers, n)) {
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
				f(tcx, i)
			}
		}(tcx.Fork())
	}
	wg.Wait()
	if len(panics) > 0 {
		panic(panics[0])
	}
}
