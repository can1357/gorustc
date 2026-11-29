package collect

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// The codegen_fn_attrs provider: a port of rustc_codegen_ssa/src/
// codegen_attrs.rs (process_builtin_attrs, handle_lang_items,
// apply_overrides; check_result only reports errors and is dropped).
// Sanitizer settings, instrumentation, Objective-C and ARM instruction-set
// attributes do not apply to gorustc's target and are ignored.

func init() { providers = append(providers, provideCodegenAttrs) }

func provideCodegenAttrs() { middle.CodegenFnAttrsQuery.Provide(codegenFnAttrs) }

// codegenFnAttrs computes the codegen attributes of a fn, closure,
// constructor or static (rustc codegen_fn_attrs).
func codegenFnAttrs(tcx *middle.Ctxt, def base.DefId) *middle.CodegenFnAttrs {
	if !(hir.DefKind{Tag: tcx.DefKind(def)}).HasCodegenAttrs() {
		base.Bugf("collect: codegen_fn_attrs of %s (%v)", tcx.DefPathDebugStr(def), tcx.DefKind(def))
	}
	attrs := tcx.Attrs(def)
	var a middle.CodegenFnAttrs
	processBuiltinAttrs(tcx, def, attrs, &a)
	handleLangItems(attrs, &a)
	applyOverrides(tcx, def, &a)
	if isEmptyCodegenAttrs(&a) {
		return middle.EmptyCodegenFnAttrs
	}
	return &a
}

func isEmptyCodegenAttrs(a *middle.CodegenFnAttrs) bool {
	return a.Flags == 0 && a.Inline == middle.InlineNone && a.Optimize == middle.OptimizeDefault &&
		a.SymbolName == "" && !a.HasLinkOrdinal && len(a.TargetFeatures) == 0 && !a.SafeTargetFeatures &&
		a.Linkage == middle.LinkageNone && a.ImportLinkage == middle.LinkageNone && a.LinkSection == "" &&
		a.Alignment == 0 && a.PatchableFunctionEntry == nil
}

// processBuiltinAttrs applies the attributes that translate directly to
// codegen attributes (rustc process_builtin_attrs).
func processBuiltinAttrs(tcx *middle.Ctxt, def base.DefId, attrs []*syntax.Attribute, a *middle.CodegenFnAttrs) {
	foreign := tcx.IsForeignItem(def)
	var seenExport, seenLinkName, seenSection, seenOrdinal, seenLinkage, seenTF bool
	for _, at := range attrs {
		name, ok := at.Name()
		if !ok {
			continue
		}
		switch name {
		case "cold":
			a.Flags |= middle.AttrCold
		case "export_name":
			if !seenExport {
				seenExport = true
				a.SymbolName = attrStr(at)
			}
		case "naked":
			a.Flags |= middle.AttrNaked
		case "link_name":
			// #[link_name] only renames foreign items.
			if !seenLinkName {
				seenLinkName = true
				if foreign {
					a.SymbolName = attrStr(at)
				}
			}
		case "link_ordinal":
			if !seenOrdinal {
				seenOrdinal = true
				n := attrSingleInt(at)
				if !n.FitsU64() || n.Lo > 0xffff {
					base.Bugf("collect: `#[link_ordinal]` out of range")
				}
				a.LinkOrdinal, a.HasLinkOrdinal = uint16(n.Lo), true
			}
		case "link_section":
			if !seenSection {
				seenSection = true
				a.LinkSection = attrStr(at)
			}
		case "no_mangle":
			a.Flags |= middle.AttrNoMangle
			// #[export_name] and #[link_name] take precedence.
			if n, ok := tcx.OptItemName(def); ok && a.SymbolName == "" {
				a.SymbolName = n
			}
		case "target_feature", "force_target_feature":
			if seenTF {
				continue
			}
			seenTF = true
			fs := ParseTargetFeatures(attrs)
			sig := hir.NodeFnSig(tcx.HirNodeByDefId(def))
			if sig == nil {
				base.Bugf("collect: `#[target_feature]` on non-fn %s", tcx.DefPathDebugStr(def))
			}
			a.SafeTargetFeatures = sig.Header.Safety.SafeTargetFeatures
			a.TargetFeatures = fs
		case "track_caller":
			a.Flags |= middle.AttrTrackCaller
		case "ffi_const":
			a.Flags |= middle.AttrFfiConst
		case "ffi_pure":
			a.Flags |= middle.AttrFfiPure
		case "rustc_std_internal_symbol":
			a.Flags |= middle.AttrRustcStdInternalSymbol
		case "linkage":
			if !seenLinkage {
				seenLinkage = true
				if l := ParseLinkage([]*syntax.Attribute{at}); foreign {
					a.ImportLinkage = l
				} else {
					a.Linkage = l
				}
			}
		case "rustc_eii_foreign_item":
			base.Unsupportedf(at.Span, "externally implementable items (`#[rustc_eii_foreign_item]`) are not supported")
		case "thread_local":
			a.Flags |= middle.AttrThreadLocal
		case "rustc_allocator":
			a.Flags |= middle.AttrAllocator
		case "rustc_deallocator":
			a.Flags |= middle.AttrDeallocator
		case "rustc_reallocator":
			a.Flags |= middle.AttrReallocator
		case "rustc_allocator_zeroed":
			a.Flags |= middle.AttrAllocatorZeroed
		case "rustc_nounwind":
			a.Flags |= middle.AttrNeverUnwind
		case "rustc_offload_kernel":
			a.Flags |= middle.AttrOffloadKernel
		}
	}
	a.Flags |= ParseUsed(attrs)
	a.Optimize = ParseOptimize(attrs)
	a.PatchableFunctionEntry = ParsePatchableFunctionEntry(attrs)
	if tcx.IsStatic(def) {
		a.Alignment = ParseRustcAlign(attrs, "rustc_align_static")
	} else {
		a.Alignment = ParseRustcAlign(attrs, "rustc_align")
	}
	// EII implementations need `extern_item_impls` (or `eii_internals`):
	// look at the crate's item lists only in crates enabling one.
	if (tcx.FeatureEnabled(def.Krate, "extern_item_impls") || tcx.FeatureEnabled(def.Krate, "eii_internals")) &&
		slices.Contains(tcx.HirCrateItems(def.Krate).Eiis, def) {
		base.Unsupportedf(tcx.DefData(def).Span, "externally implementable items are not supported")
	}

	// On an `async fn` (or similar) inlining hints are meant for the body
	// coroutine; the constructor is left to the usual heuristics.
	if inl := ParseInline(attrs); inl != middle.InlineNone && !constructsDesugaredBodyCoroutine(tcx, def) {
		a.Inline = inl
	}
	// The body coroutine takes the inlining hint (except
	// #[rustc_force_inline]) and #[cold] of the fn it was desugared from.
	if isDesugaredBodyCoroutine(tcx, def) {
		pattrs := tcx.Attrs(tcx.Parent(def))
		if inl := ParseInline(pattrs); inl != middle.InlineNone && inl != middle.InlineForce {
			a.Inline = inl
		}
		if syntax.ContainsAttrName(pattrs, "cold") {
			a.Flags |= middle.AttrCold
		}
	}
}

// isDesugaredBodyCoroutine reports whether def is the coroutine holding the
// body of an `async fn`, `gen fn`, `async gen fn` or async closure (not an
// `async {}` block).
func isDesugaredBodyCoroutine(tcx *middle.Ctxt, def base.DefId) bool {
	k := tcx.CoroutineKind(def)
	return k.Tag == ty.DesugaredCoroutine && (k.Source == ty.SourceFn || k.Source == ty.SourceClosure)
}

// constructsDesugaredBodyCoroutine reports whether def's body only
// constructs a desugared body coroutine (def is an `async fn` or similar).
func constructsDesugaredBodyCoroutine(tcx *middle.Ctxt, def base.DefId) bool {
	switch tcx.DefKind(def) {
	case base.DefFn, base.DefAssocFn, base.DefClosure:
	default:
		return false
	}
	body := tcx.HirMaybeBodyOwnedBy(def)
	if body == nil {
		return false
	}
	c, ok := body.Value.Kind.(*hir.Closure)
	return ok && isDesugaredBodyCoroutine(tcx, c.DefId)
}

// handleLangItems gives weak lang items (`#[panic_handler]`,
// `#[lang = "eh_personality"]`) their fixed symbol and the
// rustc_std_internal_symbol treatment (rustc handle_lang_items).
func handleLangItems(attrs []*syntax.Attribute, a *middle.CodegenFnAttrs) {
	lang, ok := ParseLangItem(attrs)
	if !ok {
		return
	}
	if name, ok := WeakLangItemLinkName(lang); ok {
		a.Flags |= middle.AttrRustcStdInternalSymbol
		a.SymbolName = name
	}
}

// applyOverrides applies the rules that do not come from the item's own
// attributes (rustc apply_overrides). -Zmin-function-alignment is not
// supported, so its minimum is 0.
func applyOverrides(tcx *middle.Ctxt, def base.DefId, a *middle.CodegenFnAttrs) {
	traitItem, hasTraitItem := traitItemOf(tcx, def)
	var traitAttrs *middle.CodegenFnAttrs
	if hasTraitItem {
		traitAttrs = tcx.CodegenFnAttrs(traitItem)
		// Trait impl methods inherit `#[rustc_align]` of the prototype.
		a.Alignment = max(a.Alignment, traitAttrs.Alignment)
	}

	// A naked function must not be inlined.
	if a.Has(middle.AttrNaked) {
		a.Inline = middle.InlineNever
	}

	if tcx.IsClosureLike(def) {
		owner := tcx.Parent(def)
		if (hir.DefKind{Tag: tcx.DefKind(owner)}).HasCodegenAttrs() {
			oa := tcx.CodegenFnAttrs(owner)
			// Closures inherit #[target_feature] unless #[inline(always)]
			// (body coroutines of async/gen fns always inherit).
			if a.Inline != middle.InlineAlways || tcx.CoroutineKind(def).IsFnLike() {
				a.TargetFeatures = append(a.TargetFeatures, oa.TargetFeatures...)
			}
			// Closures inherit #[optimize].
			if a.Optimize == middle.OptimizeDefault {
				a.Optimize = oa.Optimize
			}
		}
	}

	// `#![no_builtins]` applies to every function of the crate.
	if syntax.ContainsAttrName(tcx.HirKrateAttrs(def.Krate), "no_builtins") {
		a.Flags |= middle.AttrNoBuiltins
	}

	// Trait impl methods inherit #[track_caller] of the prototype (rustc
	// should_inherit_track_caller).
	if hasTraitItem && traitAttrs.Has(middle.AttrTrackCaller) {
		a.Flags |= middle.AttrTrackCaller
	}

	// Foreign items are not mangled: they get an implicit #[link_name] of
	// their own name, except std-internal symbols (mangled specially), EIIs,
	// items with an explicit name and #[link_ordinal] items.
	if tcx.IsForeignItem(def) {
		a.Flags |= middle.AttrForeignItem
		switch {
		case a.Has(middle.AttrRustcStdInternalSymbol), a.Has(middle.AttrExternallyImplementableItem),
			a.SymbolName != "", a.HasLinkOrdinal:
		default:
			a.SymbolName = tcx.ItemName(def)
		}
	}
}

// traitItemOf returns the trait item a trait impl method implements (rustc
// trait_item_of, restricted to the fns codegen attributes apply to).
func traitItemOf(tcx *middle.Ctxt, def base.DefId) (base.DefId, bool) {
	if tcx.DefKind(def) != base.DefAssocFn {
		return base.NoDef, false
	}
	if impl, ok := tcx.ImplOfAssoc(def); !ok || !tcx.IsTraitImpl(impl) {
		return base.NoDef, false
	}
	return tcx.AssociatedItem(def).TraitItemDefId()
}
