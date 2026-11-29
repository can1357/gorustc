package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// CodegenFnAttrFlags are the flag-like codegen attributes of a function or
// static (rustc CodegenFnAttrFlags).
type CodegenFnAttrFlags uint32

const (
	// AttrCold: `#[cold]`.
	AttrCold CodegenFnAttrFlags = 1 << iota
	// AttrNeverUnwind: `#[rustc_nounwind]`.
	AttrNeverUnwind
	// AttrNaked: `#[unsafe(naked)]`.
	AttrNaked
	// AttrRustcStdInternalSymbol: `#[rustc_std_internal_symbol]`.
	AttrRustcStdInternalSymbol
	// AttrThreadLocal: `#[thread_local]`.
	AttrThreadLocal
	// AttrUsedCompiler: `#[used(compiler)]` (and plain `#[used]` on illumos).
	AttrUsedCompiler
	// AttrUsedLinker: `#[used(linker)]` (and plain `#[used]` on every other
	// target, as in rustc).
	AttrUsedLinker
	// AttrTrackCaller: `#[track_caller]`.
	AttrTrackCaller
	// AttrFfiPure: `#[ffi_pure]`.
	AttrFfiPure
	// AttrFfiConst: `#[ffi_const]`.
	AttrFfiConst
	// AttrAllocator: `#[rustc_allocator]`.
	AttrAllocator
	// AttrDeallocator: `#[rustc_deallocator]`.
	AttrDeallocator
	// AttrReallocator: `#[rustc_reallocator]`.
	AttrReallocator
	// AttrAllocatorZeroed: `#[rustc_allocator_zeroed]`.
	AttrAllocatorZeroed
	// AttrNoBuiltins: `#![no_builtins]` on the crate.
	AttrNoBuiltins
	// AttrForeignItem: the item is in an `extern` block.
	AttrForeignItem
	// AttrOffloadKernel: `#[rustc_offload_kernel]`.
	AttrOffloadKernel
	// AttrExternallyImplementableItem: an EII declaration/implementation.
	AttrExternallyImplementableItem
	// AttrNoMangle: `#[no_mangle]` was written (SymbolName is then the item
	// name unless `#[export_name]` overrides it).
	AttrNoMangle
)

// InlineAttr is the `#[inline]` hint.
type InlineAttr uint8

const (
	InlineNone InlineAttr = iota
	// InlineHint: `#[inline]`.
	InlineHint
	// InlineAlways: `#[inline(always)]`.
	InlineAlways
	// InlineNever: `#[inline(never)]`.
	InlineNever
	// InlineForce: `#[rustc_force_inline]`.
	InlineForce
)

// Always reports `#[inline(always)]` or `#[rustc_force_inline]`.
func (i InlineAttr) Always() bool { return i == InlineAlways || i == InlineForce }

// OptimizeAttr is `#[optimize(..)]`.
type OptimizeAttr uint8

const (
	OptimizeDefault OptimizeAttr = iota
	OptimizeDoNotOptimize
	OptimizeSpeed
	OptimizeSize
)

// Linkage is `#[linkage = ".."]`.
type Linkage uint8

const (
	// LinkageNone: no `#[linkage]` attribute.
	LinkageNone Linkage = iota
	LinkageAvailableExternally
	LinkageExternalWeak
	LinkageExternal
	LinkageInternal
	LinkageLinkOnceAny
	LinkageLinkOnceODR
	LinkageWeakAny
	LinkageWeakODR
)

// TargetFeatureKind says how a target feature was enabled.
type TargetFeatureKind uint8

const (
	TargetFeatureImplied TargetFeatureKind = iota
	TargetFeatureEnabled
	TargetFeatureForced
)

// TargetFeature is one `#[target_feature(enable = "..")]` feature.
type TargetFeature struct {
	Name string
	Kind TargetFeatureKind
}

// PatchableFunctionEntry is `#[patchable_function_entry(..)]`.
type PatchableFunctionEntry struct {
	Prefix, Entry       uint8
	HasPrefix, HasEntry bool
	Section             string
}

// CodegenFnAttrs are the codegen-relevant attributes of a function or
// static (rustc CodegenFnAttrs). The zero value means "no attributes".
type CodegenFnAttrs struct {
	Flags    CodegenFnAttrFlags
	Inline   InlineAttr
	Optimize OptimizeAttr
	// SymbolName is the explicit symbol: `#[export_name]`, `#[link_name]`
	// on foreign items, or the item name for `#[no_mangle]`; "" if none.
	SymbolName string
	// LinkOrdinal is `#[link_ordinal(N)]` (Windows only; kept for
	// completeness).
	LinkOrdinal    uint16
	HasLinkOrdinal bool
	TargetFeatures []TargetFeature
	// SafeTargetFeatures: a safe fn with `#[target_feature]`.
	SafeTargetFeatures bool
	Linkage            Linkage
	// ImportLinkage is `#[linkage]` on a foreign item.
	ImportLinkage Linkage
	// LinkSection is `#[link_section = ".."]`, "" if none.
	LinkSection string
	// Alignment is `#[rustc_align(N)]` in bytes, 0 if none.
	Alignment              uint64
	PatchableFunctionEntry *PatchableFunctionEntry
}

// EmptyCodegenFnAttrs is the attribute set of items without attributes.
var EmptyCodegenFnAttrs = &CodegenFnAttrs{}

// Has reports whether all flags in f are set.
func (a *CodegenFnAttrs) Has(f CodegenFnAttrFlags) bool { return a.Flags&f == f }

// ContainsExternIndicator reports whether the item must be exported with
// its own symbol (rustc contains_extern_indicator).
func (a *CodegenFnAttrs) ContainsExternIndicator() bool {
	if a.Has(AttrForeignItem) {
		return false
	}
	return a.Has(AttrRustcStdInternalSymbol) || a.Has(AttrExternallyImplementableItem) ||
		a.Has(AttrOffloadKernel) || a.SymbolName != "" ||
		(a.Linkage != LinkageNone && a.Linkage != LinkageInternal)
}

// CodegenFnAttrsQuery computes the codegen attributes of a function or
// static (rustc codegen_fn_attrs).
var CodegenFnAttrsQuery = NewQuery[base.DefId, *CodegenFnAttrs]("codegen_fn_attrs")

// CodegenFnAttrs returns the codegen attributes of def.
func (tcx *Ctxt) CodegenFnAttrs(def base.DefId) *CodegenFnAttrs {
	return CodegenFnAttrsQuery.Get(tcx, def)
}

// CodegenInstanceAttrs returns the codegen attributes of an instance:
// those of its def, with `#[naked]` dropped for shims, symbol-name
// attributes dropped for #[track_caller] reify shims, and the closure's
// optimize attribute applied to closure-once shims (rustc
// codegen_instance_attrs).
func (tcx *Ctxt) CodegenInstanceAttrs(k ty.InstanceKind) *CodegenFnAttrs {
	a := tcx.CodegenFnAttrs(k.DefId())
	var c *CodegenFnAttrs
	mut := func() *CodegenFnAttrs {
		if c == nil {
			cp := *a
			c = &cp
		}
		return c
	}
	if k.Tag != ty.InstItem && a.Has(AttrNaked) {
		mut().Flags &^= AttrNaked
	}
	if k.Tag == ty.InstReifyShim && a.Has(AttrTrackCaller) {
		m := mut()
		m.Flags &^= AttrRustcStdInternalSymbol | AttrExternallyImplementableItem
		m.SymbolName = ""
	}
	if k.Tag == ty.InstClosureOnceShim {
		mut().Optimize = tcx.CodegenFnAttrs(k.Def2).Optimize
	}
	if c != nil {
		return c
	}
	return a
}
