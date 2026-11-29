// Package mangle computes the linker symbol names of instances and the
// 128-bit identity hash behind `core::any::TypeId`. It is a port of
// rustc_symbol_mangling: lib.rs (compute_symbol_name and the attribute
// overrides), v0.rs (the v0 mangling scheme, rustc's default at this
// toolchain: rustc_session's get_symbol_mangling_version falls back to
// SymbolManglingVersion::V0, so the legacy and hashed schemes are not
// ported) and mangle_internal_symbol for `#[rustc_std_internal_symbol]`
// items.
//
// The package provides the symbol_name query declared in middle/q_mir.go;
// call [Provide] once at startup. Codegen asks for names only through
// tcx.SymbolName, so every object gorustc writes agrees on them.
package mangle

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// Provide registers the symbol_name and type_id_hash providers with
// middle.
func Provide() {
	middle.SymbolNameQuery.Provide(symbolNameProvider)
	middle.TypeIdHashQuery.Provide(TypeIdHash)
}

// WholeProgramCrate is the instantiating-crate argument of whole-program
// mode: no instantiating-crate component at all. rustc appends the crate
// that instantiates a generic (or, at opt-level 0, shareable) instance so
// that the copies several crates of one program emit cannot clash; with
// -Zshare-generics it names the upstream crate that exported the
// instance instead. gorustc defines every instance exactly once per
// program, so the component only made symbols depend on the artifact
// being built (the root crate), which keeps machine code from being
// shared between artifacts. Without it a symbol is a function of the
// instance alone: its def path with disambiguators, the names and
// StableIDs of the crates it mentions, and its generic args. Demangled
// symbols are unchanged: demanglers do not print the component.
const WholeProgramCrate = ^base.CrateNum(0)

// symbolNameProvider is the symbol_name provider: rustc's
// symbol_name_provider with the instantiating crate replaced by
// [WholeProgramCrate], so that the symbol does not depend on the artifact
// being built.
func symbolNameProvider(tcx *middle.Ctxt, inst ty.Instance) string {
	return computeSymbolName(tcx, inst, WholeProgramCrate)
}

// SymbolNameForInstanceInCrate returns the symbol name inst has when it is
// instantiated by crate instantiating (rustc
// symbol_name_for_instance_in_crate): rustc's exact symbol, for comparison
// with rustc's output. The crate only matters for instances that carry an
// instantiating-crate suffix (generic instances and, at the final
// artifact's opt-level 0, shareable non-generic fns). Passing
// [WholeProgramCrate] gives the symbol_name query's result.
func SymbolNameForInstanceInCrate(tcx *middle.Ctxt, inst ty.Instance, instantiating base.CrateNum) string {
	return computeSymbolName(tcx, inst, instantiating)
}

// computeSymbolName is rustc's compute_symbol_name for the v0 scheme.
func computeSymbolName(tcx *middle.Ctxt, inst ty.Instance, instantiating base.CrateNum) string {
	if s, ok := SymbolNameFromAttrs(tcx, inst.Def); ok {
		return s
	}
	def := inst.DefId()
	kind := tcx.DefKind(def)

	// Generic instances and, for fn-like items whose instances may be
	// emitted by several crates, shared copies get the instantiating crate
	// appended so that the copies cannot clash (not in whole-program mode).
	avoidCrossCrateConflicts := instantiating != WholeProgramCrate && isGeneric(inst)
	if !avoidCrossCrateConflicts && instantiating != WholeProgramCrate {
		switch kind {
		case base.DefFn, base.DefAssocFn, base.DefClosure, base.DefSyntheticCoroutineBody, base.DefCtor:
			avoidCrossCrateConflicts = globallySharedMayConflict(tcx, inst)
		}
	}

	// Offload kernels omit the crate disambiguators (rustc
	// mangle_offload_export semantics). `#[export_stable]` items of sdylib
	// crates (rustc is_exportable) do not exist in gorustc.
	exportable := hir.DefKind{Tag: kind}.HasCodegenAttrs() && tcx.CodegenFnAttrs(def).Has(middle.AttrOffloadKernel)
	return mangleV0(tcx, inst, instantiating, avoidCrossCrateConflicts, exportable)
}

// isGeneric reports whether inst has type or const arguments (rustc
// is_generic: args.non_erasable_generics() is non-empty; gorustc's
// argument lists hold no lifetimes).
func isGeneric(inst ty.Instance) bool { return !inst.Args.IsEmpty() }

// globallySharedMayConflict reports whether MonoItem::Fn(inst) has
// rustc's instantiation mode GloballyShared { may_conflict: true } (a port
// of MonoItem::instantiation_mode). gorustc compiles without incremental
// compilation and without -Clink-dead-code; the optimization level is the
// final artifact's.
func globallySharedMayConflict(tcx *middle.Ctxt, inst ty.Instance) bool {
	def := inst.DefId()
	if isEntrypoint(tcx, def) {
		return false
	}
	attrs := middle.EmptyCodegenFnAttrs
	if (hir.DefKind{Tag: tcx.DefKind(def)}).HasCodegenAttrs() {
		attrs = tcx.CodegenInstanceAttrs(inst.Def)
	}
	if attrs.ContainsExternIndicator() || attrs.Has(middle.AttrNaked) {
		return false
	}
	optNo := tcx.Sess().Opts.OptLevel == 0
	if inst.Def.Tag == ty.InstDropGlue && inst.Def.Ty != nil {
		// GloballyShared { may_conflict: false } at opt-level 0, LocalCopy
		// otherwise (non-incremental).
		return false
	}
	if !tcx.CrossCrateInlinable(def) && !requiresInline(tcx, inst.Def) {
		return false
	}
	if attrs.Inline.Always() {
		return false
	}
	if attrs.Inline == middle.InlineNever && isGeneric(inst) {
		return true
	}
	return optNo
}

// requiresInline is rustc's InstanceKind::requires_inline.
func requiresInline(tcx *middle.Ctxt, k ty.InstanceKind) bool {
	switch k.Tag {
	case ty.InstItem:
		switch tcx.DefKey(k.Def).Data.Data.Kind {
		case ty.DPCtor, ty.DPClosure:
			return true
		}
		return false
	case ty.InstVirtual, ty.InstIntrinsic, ty.InstLlvmIntrinsic:
		return true
	}
	return k.ShimRequiresInline()
}

// isEntrypoint reports whether def is the program's entry function (rustc
// is_entrypoint). The `start` lang item half of rustc's test is not
// needed: start functions are generic and therefore always carry the
// instantiating-crate suffix. The entry function is the crate-root `fn
// main` of a binary root crate.
func isEntrypoint(tcx *middle.Ctxt, def base.DefId) bool {
	sess := tcx.Sess()
	if def.Krate != sess.Graph.Root || sess.Opts.Kind != session.CrateBin || tcx.DefKind(def) != base.DefFn {
		return false
	}
	key := tcx.DefKey(def)
	return key.Parent == middle.CrateRoot(def.Krate).Index && key.Data.Data.Name == "main"
}

// SymbolNameFromAttrs returns the symbol fixed by attributes, if any
// (rustc symbol_name_from_attrs): the proc-macro declarations static of a
// proc-macro crate, `#[rustc_std_internal_symbol]` items (and weak lang
// items, which carry that flag), and `#[no_mangle]`, `#[export_name]`,
// `#[link_name]` and plain foreign items, whose codegen_fn_attrs carry the
// symbol name.
func SymbolNameFromAttrs(tcx *middle.Ctxt, k ty.InstanceKind) (string, bool) {
	def := k.DefId()
	kind := tcx.DefKind(def)
	if isProcMacroDeclsStatic(tcx, def, kind) {
		return ProcMacroDeclsSymbol(tcx.Crate(def.Krate).StableID), true
	}
	attrs := middle.EmptyCodegenFnAttrs
	if (hir.DefKind{Tag: kind}).HasCodegenAttrs() {
		attrs = tcx.CodegenInstanceAttrs(k)
	}
	if attrs.Has(middle.AttrRustcStdInternalSymbol) {
		name := attrs.SymbolName
		if name == "" {
			name = tcx.ItemName(def)
		}
		return MangleInternalSymbol(name), true
	}
	if attrs.SymbolName != "" {
		return attrs.SymbolName, true
	}
	return "", false
}

// isProcMacroDeclsStatic reports whether def is the `#[rustc_proc_macro_decls]`
// static the proc-macro harness adds to a proc-macro crate (rustc
// proc_macro_decls_static). Only the crate's own artifact emits it, so the
// test does not ask which crate is the root.
func isProcMacroDeclsStatic(tcx *middle.Ctxt, def base.DefId, kind base.DefKind) bool {
	if kind != base.DefStatic || !tcx.Crate(def.Krate).IsProcMacro() {
		return false
	}
	for _, a := range tcx.Attrs(def) {
		if a.HasName("rustc_proc_macro_decls") {
			return true
		}
	}
	return false
}

// ProcMacroDeclsSymbol returns the symbol of the proc-macro declarations
// static of a crate (rustc generate_proc_macro_decls_symbol).
func ProcMacroDeclsSymbol(stableID uint64) string {
	return fmt.Sprintf("__rustc_proc_macro_decls_%08x__", stableID)
}
