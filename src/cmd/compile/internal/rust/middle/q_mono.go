package middle

import (
	"encoding/binary"
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// Monomorphization queries, provided by package mono: the whole-program
// mono item collection with its codegen handoff (rustc
// collect_and_partition_mono_items plus the exported-symbol logic of
// rustc_codegen_ssa/src/back/symbol_export.rs), and cross_crate_inlinable
// (declared in q_mir.go). backend_replaced_intrinsics is provided by
// codegen.

// AllocatorKind says which allocator implements the global allocator
// functions (rustc AllocatorKind; None when nothing needs an allocator).
type AllocatorKind uint8

const (
	// AllocatorNone: no crate of the graph needs an allocator.
	AllocatorNone AllocatorKind = iota
	// AllocatorGlobal: a `#[global_allocator]` (or `#[alloc_error_handler]`)
	// item defines the `__rust_*` functions itself.
	AllocatorGlobal
	// AllocatorDefault: the shim forwards `__rust_<m>` to std's
	// `__rdl_<m>` (`#![default_lib_allocator]`).
	AllocatorDefault
)

// AllocatorTy is an argument or return type of an allocator shim method
// (rustc AllocatorTy). Layout is passed as two usizes (size, align).
type AllocatorTy uint8

const (
	AllocTyLayout AllocatorTy = iota
	AllocTyNever
	AllocTyPtr
	AllocTyResultPtr
	AllocTyUnit
	AllocTyUsize
)

// AllocatorMethod is one function of the allocator shim (rustc
// AllocatorMethod): `__rust_<Name>` forwarding to `__rdl_<Name>`, both
// mangled as `#[rustc_std_internal_symbol]` items.
type AllocatorMethod struct {
	Name   string
	Inputs []AllocatorTy
	Output AllocatorTy
}

// AllocatorShim describes the allocator shim the final artifact needs
// (rustc allocator_kind, alloc_error_handler_kind and
// allocator_shim_contents). When Kind is not AllocatorNone, codegen emits
// the empty function `__rust_no_alloc_shim_is_unstable_v2` and every
// method of Methods.
type AllocatorShim struct {
	Kind             AllocatorKind
	ErrorHandlerKind AllocatorKind
	Methods          []AllocatorMethod
}

// ExternalSymbol is a symbol the program references but does not define:
// a function or static of an `extern` block (or a `#[linkage]` import).
type ExternalSymbol struct {
	// Name is the link name (SymbolName of the foreign item).
	Name string
	Def  base.DefId
	// IsStatic distinguishes foreign statics from foreign functions.
	IsStatic bool
	// Weak marks `#[linkage = "extern_weak"]` imports (null if absent).
	Weak bool
}

// MonoError is a post-monomorphization error found by the collector
// (recursion limit, a constant that fails to evaluate).
type MonoError struct {
	Span base.Span
	Msg  string
}

func (e *MonoError) Error() string { return e.Msg }

// MonoItemPartitions is the result of mono item collection for the final
// artifact (rustc MonoItemPartitions plus what the linker needs). It is
// immutable.
type MonoItemPartitions struct {
	// AllMonoItems is every item to code-generate, sorted by symbol name
	// (global_asm items, which have no symbol, last in definition order).
	AllMonoItems []mir.MonoItem
	// CodegenUnits partitions AllMonoItems into size-balanced units for
	// parallel code generation. Every item is defined exactly once; Data
	// carries its linkage, visibility and size estimate.
	CodegenUnits []*mir.CodegenUnit
	// HasEntry reports a bin with an entry function EntryFn; StartInstance
	// is `lang_start::<main's return type>` (rooted), which the C `main`
	// wrapper calls.
	HasEntry      bool
	EntryFn       base.DefId
	StartInstance ty.Instance
	// ExportedSymbols is the sorted set of symbols exported from the
	// artifact (cdylib/staticlib: rustc's C-level exported symbols); empty
	// for executables. Items carrying these symbols have default
	// visibility, every other item is hidden.
	ExportedSymbols []string
	// ExternalSymbols are the undefined symbols referenced through extern
	// blocks, sorted by name.
	ExternalSymbols []ExternalSymbol
	// NativeLibs are the relevant `#[link]` directives of the linked
	// crates, in crate order.
	NativeLibs []session.NativeLib
	// CacheEntries, parallel to AllMonoItems when the instance cache is on
	// (ItemCache non-nil), are the items' cache entries: for a hit, the
	// entry Lookup returned (Code set); for a miss that can be cached, an
	// entry holding the collector's half (Deps, Uses, Foreign, Size; Code
	// nil) that codegen completes with the item's code and its own
	// dependencies before calling ItemCache.Store; nil for items that
	// cannot be cached (dependency recording off, errors); Store skips incomplete sets.
	CacheEntries []*CachedItem
	// ImageImports are the symbols of items the artifact uses but does not
	// define because the linked library image (LinkedImageExports) does,
	// sorted; the linker binds them dynamically.
	ImageImports []string
	// ImageExcluded (library images only) lists the items left out of the
	// image, sorted by symbol: items whose collection hit valid Rust the
	// compiler does not handle yet (base.Unsupportedf), and the image
	// items that use them (an image cannot reference a symbol it does not
	// define). None of them is exported; a final artifact that reaches one
	// collects it itself (and reports the same error if it really uses an
	// unsupported item).
	ImageExcluded []ExcludedItem
	// ImageUsers (library images only) maps every item to the items that
	// use it (function, static, vtable and fn-pointer edges), so that code
	// generation can exclude an item it cannot compile together with its
	// transitive users, as collection does (ImageExcluded).
	ImageUsers map[mir.MonoItem][]mir.MonoItem
	// Allocator describes the allocator shim to emit (empty for a library
	// image: the shim is per artifact).
	Allocator AllocatorShim
	// Errors are the post-monomorphization errors, sorted; when non-empty
	// the item lists are incomplete and compilation must stop.
	Errors []*MonoError
}

var (
	// CollectAndPartitionMonoItemsQuery collects every mono item of the
	// final artifact and partitions them for code generation (rustc
	// collect_and_partition_mono_items).
	CollectAndPartitionMonoItemsQuery = NewQuery[struct{}, *MonoItemPartitions]("collect_and_partition_mono_items")
	// MonoCollectionQuery is mono's *mono.Collection behind
	// CollectAndPartitionMonoItemsQuery (opaque here; read it with
	// mono.CollectionOf).
	MonoCollectionQuery = NewQuery[struct{}, any]("mono_collection")
	// BackendReplacedIntrinsicsQuery is the set of names of intrinsics with
	// a fallback body that the backend always implements natively, so the
	// fallback is never monomorphized (rustc Session::replaced_intrinsics).
	// Provided by codegen.
	BackendReplacedIntrinsicsQuery = NewQuery[struct{}, map[string]bool]("backend_replaced_intrinsics")
	// BackendLibcallSymbolsQuery lists the symbols generated code may call
	// without a reference in MIR (128-bit division and float conversions,
	// memcpy and friends, math functions). Mono instantiates the
	// compiler_builtins item defining such a symbol, if any (rustc's linker
	// pulls those archive members in on demand). Provided by codegen.
	BackendLibcallSymbolsQuery = NewQuery[struct{}, []string]("backend_libcall_symbols")
	// LinkedImageExportsQuery is the export table of the library image
	// (libstd-<key>.so) the artifact links against, nil when it is linked
	// statically. The collector does not collect items the image defines.
	// mono provides nil; dev-mode linking overrides it per compilation.
	LinkedImageExportsQuery = NewQuery[struct{}, ImageExports]("linked_image_exports")
	// ItemCacheQuery is the instance cache of the compilation (perf-design
	// §3.5), nil when caching is off. mono provides nil; the driver
	// overrides it per compilation.
	ItemCacheQuery = NewQuery[struct{}, ItemCache]("item_cache")
	// CollectLibraryImageQuery collects the mono items of a library image
	// for the crate set of the key: every monomorphic item of those crates
	// and every generic instance reachable from them, all exported.
	CollectLibraryImageQuery = NewQuery[LibraryImageKey, *MonoItemPartitions]("collect_library_image")
)

// ItemCache is the instance cache: one entry per mono item, keyed by the
// item's session-independent identity and the compilation's options, and
// valid while the base inputs it recorded are unchanged (perf-design §3.5).
type ItemCache interface {
	// Lookup returns the valid entry of item, if any.
	Lookup(tcx *Ctxt, item mir.MonoItem) (*CachedItem, bool)
	// Store records e as the entry of item, replacing any earlier one.
	Store(tcx *Ctxt, item mir.MonoItem, e *CachedItem)
}

// ItemCacheFlusher is implemented by item caches that buffer part of
// what Store writes (mono's on-disk cache buffers the shared dependency
// table); the driver calls Flush once after code generation.
type ItemCacheFlusher interface{ Flush() }

// CachedItem is an instance-cache entry.
type CachedItem struct {
	// Deps are the base inputs the item's collection and code generation
	// read.
	Deps DepSet
	// Uses are the mono items the item's code needs, in the collector's
	// discovery order (its edges).
	Uses []mir.MonoItem
	// Foreign are the foreign items (extern-block fns and statics) the
	// item references.
	Foreign []base.DefId
	// Size is rustc's size estimate of the item.
	Size int
	// Code is the item's compiled unit (backend export), opaque to mono.
	Code []byte
}

// ItemCache returns the instance cache of the compilation, nil when off.
func (tcx *Ctxt) ItemCache() ItemCache { return ItemCacheQuery.Get(tcx, struct{}{}) }

// ExcludedItem is an item left out of a library image.
type ExcludedItem struct {
	// Symbol is the item's symbol; "" for a root whose instance could
	// not be formed (Item then names the definition).
	Symbol string
	// Item is the printed mono item (or definition path).
	Item string
	// Reason is the Unsupported message, the ICE message with its Go
	// stack, or "uses <item>" for an item excluded because it uses an
	// excluded item.
	Reason string
	Span   base.Span
	// Stage is the stage that excluded the item ("collect" for mono).
	Stage string
	// Internal marks exclusions caused by an internal compiler error or
	// a runtime panic rather than an Unsupported construct (fatal under
	// GORUSTC_SYSROOT_STRICT=1).
	Internal bool
}

// ImageUser is an item to exclude from an image because it uses Uses,
// an excluded item.
type ImageUser struct{ Item, Uses mir.MonoItem }

// ImageUsersOf returns the items to exclude from the image together with
// failed (items a later stage could not build): the transitive users of
// failed by ImageUsers that are not in failed, each with the excluded
// item it uses, in a deterministic order.
func (p *MonoItemPartitions) ImageUsersOf(failed []mir.MonoItem) []ImageUser {
	gone := make(map[mir.MonoItem]bool, len(failed))
	for _, f := range failed {
		gone[f] = true
	}
	var out []ImageUser
	queue := slices.Clone(failed)
	for len(queue) > 0 {
		it := queue[0]
		queue = queue[1:]
		for _, u := range p.ImageUsers[it] {
			if !gone[u] {
				gone[u] = true
				queue = append(queue, u)
				out = append(out, ImageUser{Item: u, Uses: it})
			}
		}
	}
	return out
}

// ImageExports is the export table of a linked library image.
type ImageExports interface {
	// Defines reports whether the image defines and exports symbol.
	Defines(symbol string) bool
}

// LibraryImageKey names a crate set (see NewLibraryImageKey).
type LibraryImageKey struct{ crates string }

// NewLibraryImageKey returns the key of the crate set crates (order and
// duplicates do not matter).
func NewLibraryImageKey(crates []base.CrateNum) LibraryImageKey {
	s := slices.Clone(crates)
	slices.Sort(s)
	s = slices.Compact(s)
	b := make([]byte, 0, 4*len(s))
	for _, c := range s {
		b = binary.LittleEndian.AppendUint32(b, uint32(c))
	}
	return LibraryImageKey{string(b)}
}

// Crates returns the crate set of the key, sorted.
func (k LibraryImageKey) Crates() []base.CrateNum {
	out := make([]base.CrateNum, len(k.crates)/4)
	for i := range out {
		out[i] = base.CrateNum(binary.LittleEndian.Uint32([]byte(k.crates[4*i:])))
	}
	return out
}

// LinkedImageExports returns the export table of the linked library
// image, nil if none.
func (tcx *Ctxt) LinkedImageExports() ImageExports {
	return LinkedImageExportsQuery.Get(tcx, struct{}{})
}

// CollectLibraryImage returns the mono items of the library image of
// crates.
func (tcx *Ctxt) CollectLibraryImage(crates []base.CrateNum) *MonoItemPartitions {
	return CollectLibraryImageQuery.Get(tcx, NewLibraryImageKey(crates))
}

// CollectAndPartitionMonoItems returns the mono items of the final
// artifact.
func (tcx *Ctxt) CollectAndPartitionMonoItems() *MonoItemPartitions {
	return CollectAndPartitionMonoItemsQuery.Get(tcx, struct{}{})
}

// BackendReplacedIntrinsics returns the intrinsics whose fallback bodies
// the backend never uses.
func (tcx *Ctxt) BackendReplacedIntrinsics() map[string]bool {
	return BackendReplacedIntrinsicsQuery.Get(tcx, struct{}{})
}

// BackendLibcallSymbols returns the symbols the backend may call on its
// own.
func (tcx *Ctxt) BackendLibcallSymbols() []string {
	return BackendLibcallSymbolsQuery.Get(tcx, struct{}{})
}

// CodegenCrateOf returns the crate whose session settings (debug
// assertions, overflow checks: the value of RuntimeChecks operands) apply
// to the code of instance i. rustc generates a non-generic, not
// cross-crate-inlinable function in its own crate and every other
// instance (generic instances, shims, closures, constructors, `#[inline]`
// functions) in the crate that uses it; with one whole-program
// compilation that user is taken to be the root crate. Sysroot-only
// instances ([Ctxt.IsSysrootOnly]) are an exception: they are compiled
// into the shared sysroot image under artifact-independent symbols, so
// they use their defining crate's settings (perf-design §3.5).
func (tcx *Ctxt) CodegenCrateOf(i ty.Instance) base.CrateNum {
	if i.Def.Tag != ty.InstItem || !i.Args.IsEmpty() || tcx.RequiresInline(i.Def) || tcx.CrossCrateInlinable(i.Def.Def) {
		if tcx.IsSysrootOnly(i) {
			return i.Def.Def.Krate
		}
		return tcx.Sess().Graph.Root
	}
	return i.Def.Def.Krate
}

// IsSysrootOnly reports whether instance i involves sysroot crates only:
// its definition's crate is a sysroot crate, and so is every definition
// reachable from its generic arguments and, for shims, from its instance
// kind's definitions and types (ADTs, closures, coroutines, opaque and
// projection types, fn items, foreign types, trait objects' traits and
// projections, unevaluated constants).
func (tcx *Ctxt) IsSysrootOnly(i ty.Instance) bool {
	sys := func(d base.DefId) bool { return !d.IsValid() || tcx.Crate(d.Krate).IsSysroot }
	if !i.Def.Def.IsValid() || !sys(i.Def.Def) || !sys(i.Def.Def2) {
		return false
	}
	argOK := func(a ty.GenericArg) bool {
		for x := range ty.Walk(a) {
			if c := x.Const(); c != nil {
				if c.Kind() == ty.ConstUnevaluated && !sys(c.Unevaluated().Def) {
					return false
				}
				continue
			}
			t := x.ExpectTy()
			switch t.Kind() {
			case ty.Foreign, ty.FnDef, ty.Closure, ty.CoroutineClosure, ty.Coroutine, ty.CoroutineWitness, ty.Adt, ty.Alias:
				if !sys(t.DefId()) {
					return false
				}
			case ty.Dynamic:
				for _, p := range t.Preds().Slice() {
					if !sys(p.Def) {
						return false
					}
				}
			}
		}
		return true
	}
	for _, t := range []*ty.Ty{i.Def.Ty, i.Def.Ty2} {
		if t != nil && !argOK(ty.TypeArg(t)) {
			return false
		}
	}
	for _, a := range i.Args.Slice() {
		if !argOK(a) {
			return false
		}
	}
	return true
}

// MonoItemSymbolName returns the linker symbol of m (rustc
// MonoItem::symbol_name): the instance's symbol for functions, the
// static's for statics, "" for global_asm items.
func (tcx *Ctxt) MonoItemSymbolName(m mir.MonoItem) string {
	switch m.Kind {
	case mir.MonoFn:
		return tcx.SymbolName(m.Instance)
	case mir.MonoStatic:
		return tcx.SymbolName(ty.NewInstance(m.Def, ty.GenericArgs{}))
	}
	return ""
}

// MonoItemString formats m as rustc's Display for MonoItem does under
// with_no_trimmed_paths (`fn foo::<i32>`, `static BAR`, `global_asm`;
// root-crate paths unqualified, other crates' paths in full), the item
// text of -Zprint-mono-items.
func (tcx *Ctxt) MonoItemString(m mir.MonoItem) string {
	switch m.Kind {
	case mir.MonoFn:
		return "fn " + ty.PrintInstance(tcx, m.Instance)
	case mir.MonoStatic:
		return "static " + ty.PrintInstance(tcx, ty.NewInstance(m.Def, ty.GenericArgs{}))
	}
	return "global_asm"
}
