// Package mono is the monomorphization collector of gorustc: it finds
// every function instance, static and global_asm item the final artifact
// needs, starting from its roots, and hands them to codegen with symbol
// names, linkage, visibility, the exported and external symbol sets, the
// native libraries and the allocator shim description. It is a port of
// rustc_monomorphize (collector.rs; partitioning.rs is replaced by a
// whole-program layout, see partition.go) and of the export logic of
// rustc_codegen_ssa/src/back/symbol_export.rs, adapted to one
// whole-program compilation: every instance exists exactly once, nothing
// is shared with upstream crates. It also provides cross_crate_inlinable
// (rustc_mir_transform/src/cross_crate_inline.rs), which symbol names and
// the codegen-crate rule depend on.
//
// Call [Provide] once at startup; codegen reads the result through
// tcx.CollectAndPartitionMonoItems(), and [PrintMonoItems] dumps it in
// the format of rustc -Zprint-mono-items.
package mono

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/middle"
)

// Provide registers the providers of collect_and_partition_mono_items,
// collect_library_image and cross_crate_inlinable, and the defaults (no
// image, no cache) of linked_image_exports and item_cache.
func Provide() {
	middle.CollectAndPartitionMonoItemsQuery.Provide(func(tcx *middle.Ctxt, _ struct{}) *middle.MonoItemPartitions {
		checkCrateType(tcx)
		return partitionCollection(tcx, config{}, CollectionOf(tcx))
	})
	middle.MonoCollectionQuery.Provide(func(tcx *middle.Ctxt, _ struct{}) any { return collectWith(tcx, config{}) })
	middle.CollectLibraryImageQuery.Provide(func(tcx *middle.Ctxt, k middle.LibraryImageKey) *middle.MonoItemPartitions {
		return collectAndPartition(tcx, config{image: k, hasImage: true})
	})
	middle.LinkedImageExportsQuery.Provide(func(*middle.Ctxt, struct{}) middle.ImageExports { return nil })
	middle.ItemCacheQuery.Provide(func(*middle.Ctxt, struct{}) middle.ItemCache { return nil })
	middle.CrossCrateInlinableQuery.Provide(crossCrateInlinable)
}

// defaultEntryFn is the entry function of the root crate (rustc
// entry_fn).
func defaultEntryFn(tcx *middle.Ctxt) (base.DefId, bool) { return collect.EntryFn(tcx) }
