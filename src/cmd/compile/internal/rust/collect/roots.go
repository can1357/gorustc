package collect

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
)

func init() {
	providers = append(providers, func() {
		middle.CrateCodegenRootsQuery.Provide(CodegenRoots)
		middle.CrateNativeLibsQuery.Provide(NativeLibs)
	})
}

// CodegenRoots computes the codegen roots table of crate c (provider of
// crate_codegen_roots): one row per definition of
// tcx.CrateCodegenAttrItems(c), in that order, with these semantics:
//
//   - global_asm! items: {Def, Role: RootGlobalAsm}, no other field set.
//   - fns, assoc fns and statics: Role has RootExtern when
//     CodegenFnAttrs.ContainsExternIndicator(), RootUsed for
//     #[used(compiler)]/#[used(linker)], RootStdInternal for
//     rustc_std_internal_symbol or an externally implementable item;
//     Linkage and Symbol copy CodegenFnAttrs.Linkage/SymbolName; Generic
//     is DefHasTypeOrConstParams (meaningful for fns only: mono never
//     treats statics as generic).
//   - fn rows with neither RootExtern nor RootUsed are omitted (mono never
//     roots them). Every static row is kept, even with Role 0, because
//     the root crate roots all its statics; mono applies that rule itself
//     (statics outside crate_codegen_attr_items come from hir_crate_items).
//   - other definition kinds produce no row.
//
// What mono needs beyond the row is derivable from the definition table,
// which metadata also serves for upstream crates: the DefKind (static vs
// fn vs assoc fn, for MonoStaticItem/MonoFnItem and the free-fn-only
// __rust_alloc check) via tcx.DefKind, and the item name
// (__rust_alloc / __rust_alloc_error_handler) via tcx.OptItemName. The
// compiler_builtins property is a crate attribute (HirKrateAttrs), and the
// mangled symbol of lazy builtins comes from MonoItemSymbolName.
func CodegenRoots(tcx *middle.Ctxt, c base.CrateNum) []middle.RootItem {
	var out []middle.RootItem
	for _, def := range tcx.CrateCodegenAttrItems(c) {
		kind := tcx.DefKind(def)
		switch kind {
		case base.DefGlobalAsm:
			out = append(out, middle.RootItem{Def: def, Role: middle.RootGlobalAsm})
			continue
		case base.DefStatic, base.DefFn, base.DefAssocFn:
		default:
			continue
		}
		a := tcx.CodegenFnAttrs(def)
		var role middle.RootRole
		if a.ContainsExternIndicator() {
			role |= middle.RootExtern
		}
		if a.Flags&(middle.AttrUsedCompiler|middle.AttrUsedLinker) != 0 {
			role |= middle.RootUsed
		}
		if role == 0 && kind != base.DefStatic {
			continue
		}
		if a.Has(middle.AttrRustcStdInternalSymbol) || a.Has(middle.AttrExternallyImplementableItem) {
			role |= middle.RootStdInternal
		}
		out = append(out, middle.RootItem{
			Def:     def,
			Generic: kind != base.DefStatic && tcx.DefHasTypeOrConstParams(def),
			Linkage: a.Linkage,
			Symbol:  a.SymbolName,
			Role:    role,
		})
	}
	return out
}

// NativeLibs computes the `#[link]` directives of crate c relevant for
// linking (provider of crate_native_libs): NativeLibraries(tcx, c)
// filtered to Relevant, converted to session.NativeLib; wasm import
// modules are dropped.
func NativeLibs(tcx *middle.Ctxt, c base.CrateNum) []session.NativeLib {
	var out []session.NativeLib
	for _, l := range NativeLibraries(tcx, c) {
		if !l.Relevant {
			continue
		}
		nl := session.NativeLib{
			Name:         l.Name,
			Verbatim:     l.Verbatim == Yes,
			WholeArchive: l.WholeArchive == Yes,
			NoBundle:     l.Bundle == No,
			NoAsNeeded:   l.AsNeeded == No,
		}
		switch l.Kind {
		case NativeLibUnspecified:
		case NativeLibStatic:
			nl.Kind = "static"
		case NativeLibDylib:
			nl.Kind = "dylib"
		case NativeLibFramework:
			nl.Kind = "framework"
		case NativeLibWasmImportModule:
			continue
		default:
			base.Unsupportedf(tcx.DefSpan(l.ForeignModule), "`#[link(kind = ..)]` kind %d of library `%s` is not supported", l.Kind, l.Name)
		}
		out = append(out, nl)
	}
	return out
}
