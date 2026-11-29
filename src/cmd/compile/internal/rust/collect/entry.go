package collect

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// EntryFn returns the `main` function of the root crate of the compilation
// (`tcx.Sess().Graph.Root`), a port of rustc_passes/src/entry.rs entry_fn:
// nothing unless the crate is a bin crate without `#![no_main]`; otherwise
// the first free fn with `#[rustc_main]` (the test harness generates one),
// else the fn the name `main` resolves to in the crate root's value
// namespace (the resolver's main_def: a fn item of the root module or a
// single or glob import of a local or foreign fn). ok is false when there
// is no entry function (rustc reports an error for bin crates; valid input
// always has one). Checking the signature (`fn main() -> T` with
// `T: Termination`) is the type checker's business; the sigpipe setting
// rustc attaches comes from -Zon-broken-pipe and is the driver's.
func EntryFn(tcx *middle.Ctxt) (def base.DefId, ok bool) {
	root := tcx.Sess().Graph.Root
	if !slices.Contains(tcx.Crate(root).Types, session.CrateBin) {
		return base.NoDef, false
	}
	if syntax.ContainsAttrName(tcx.HirKrateAttrs(root), "no_main") {
		return base.NoDef, false
	}
	for _, it := range tcx.HirCrateItems(root).FreeItems {
		if tcx.DefKind(it) == base.DefFn && syntax.ContainsAttrName(tcx.Attrs(it), "rustc_main") {
			return it, true
		}
	}
	if res, ok := tcx.MainDef(root); ok && res.IsDef(base.DefFn) {
		return res.DefId, true
	}
	return base.NoDef, false
}
