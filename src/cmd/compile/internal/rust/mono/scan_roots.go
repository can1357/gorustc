package mono

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// scanCrate classifies the rows of crate c's codegen roots table
// (crate_codegen_roots, served from metadata for upstream crates). Only
// the root crate's own item list is read, for its statics without export
// attributes; nothing of an upstream crate is lowered.
func scanCrate(tcx *middle.Ctxt, c base.CrateNum, isRoot bool) crateRoots {
	var out crateRoots
	builtins := syntax.ContainsAttrName(tcx.HirKrateAttrs(c), "compiler_builtins")
	inTable := map[base.DefId]bool{}
	for _, r := range tcx.CrateCodegenRoots(c) {
		def := r.Def
		inTable[def] = true
		if r.Role&middle.RootGlobalAsm != 0 {
			out.roots = append(out.roots, usedItem{mir.MonoGlobalAsmItem(def), defSpan(tcx, def)})
			continue
		}
		static := tcx.DefKind(def) == base.DefStatic
		extern := r.Role&middle.RootExtern != 0
		used := r.Role&middle.RootUsed != 0
		if !(extern || used || (static && isRoot)) {
			continue
		}
		var item mir.MonoItem
		if static {
			item = mir.MonoStaticItem(def)
		} else {
			item = mir.MonoFnItem(ty.NewInstance(def, ty.GenericArgs{}))
		}
		if builtins && extern && !used {
			sym := r.Symbol
			if sym == "" {
				sym = tcx.MonoItemSymbolName(item)
			}
			if out.lazy == nil {
				out.lazy = make(map[string]mir.MonoItem)
			}
			out.lazy[sym] = item
			continue
		}
		// Generic items are never roots.
		if !static && r.Generic {
			continue
		}
		out.roots = append(out.roots, usedItem{item, defSpan(tcx, def)})
		stdInternal := r.Role&middle.RootStdInternal != 0
		if extern && !stdInternal && !builtins {
			out.exported = append(out.exported, item)
		}
		if stdInternal && !builtins {
			out.stdInternal = append(out.stdInternal, item)
		}
		if !static && stdInternal && tcx.DefKind(def) == base.DefFn {
			switch n, _ := tcx.OptItemName(def); n {
			case "__rust_alloc":
				out.hasGlobalAlloc = true
			case "__rust_alloc_error_handler":
				out.hasAllocErrorHandler = true
			}
		}
	}
	if isRoot {
		// Every static of the root crate is a root.
		for _, d := range tcx.HirCrateItems(c).FreeItems {
			if tcx.DefKind(d) == base.DefStatic && !inTable[d] {
				out.roots = append(out.roots, usedItem{mir.MonoStaticItem(d), defSpan(tcx, d)})
			}
		}
	}
	return out
}

// nativeLibs concatenates the relevant `#[link]` directives of the linked
// crates (crate_native_libs, from the crate header for upstream crates).
func nativeLibs(tcx *middle.Ctxt, linked []base.CrateNum) []session.NativeLib {
	var out []session.NativeLib
	for _, c := range linked {
		out = append(out, tcx.CrateNativeLibs(c)...)
	}
	return out
}
