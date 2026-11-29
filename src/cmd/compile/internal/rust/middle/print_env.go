package middle

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// This file implements ty.PrintEnv on *Ctxt and declares the queries the
// printer uses for rustc's re-export-aware ("visible") and trimmed paths.

// VisibleParentMap maps an upstream definition to the module it is publicly
// reachable through and the name it is exported under there.
type VisibleParentMap map[base.DefId]ty.VisibleParent

// TrimmedDefPaths maps a definition to the unique name it is printed as
// when paths are trimmed.
type TrimmedDefPaths map[base.DefId]string

var (
	// VisibleParentMapQuery computes rustc's visible_parent_map as seen when
	// compiling the key crate. Provider: resolve. Algorithm: port of the
	// visible_parent_map provider in
	// rustc_metadata/src/rmeta/decoder/cstore_impl.rs — a breadth-first walk
	// over module_children (public children only) of every crate that is a
	// direct dependency of the key crate (or of every crate in the graph,
	// in rustc's crates() order, filtered to direct extern-prelude/`extern
	// crate` dependencies), recording the first (shortest-path) module
	// each definition is reachable through, preferring non-`_`, non-glob
	// parents as rustc's fallback_map logic does. Constructors are included
	// as children of the module re-exporting them (value namespace). Name is
	// the name of the first public, non-`_` child of Parent whose
	// resolution is the definition (rustc's lookup in
	// try_print_visible_def_path), or "" if there is none. Definitions of
	// the key crate itself are not included. Without a provider the printer
	// falls back to defining paths (`alloc::vec::Vec`).
	VisibleParentMapQuery = NewQuery[base.CrateNum, VisibleParentMap]("visible_parent_map")
	// TrimmedDefPathsQuery computes rustc's trimmed_def_paths as seen when
	// compiling the key crate. Provider: resolve. Algorithm: port of
	// trimmed_def_paths / for_each_def in rustc_middle/src/ty/print/pretty.rs
	// — every non-`use` free item of the key crate and every public,
	// non-doc(hidden) item reachable through public module children of its
	// direct dependencies (skipping associated types and type aliases) is
	// keyed by (namespace, name); names imported by a glob import anywhere
	// in the key crate (rustc glob_map) and names bound to more than one
	// definition map to nothing; each remaining definition maps to its
	// unique name (the lexicographically smallest if it has several).
	// Without a provider no path is trimmed.
	TrimmedDefPathsQuery = NewQuery[base.CrateNum, TrimmedDefPaths]("trimmed_def_paths")
)

// HasProvider reports whether the query has a provider for the compilation
// of tcx.
func (q *Query[K, V]) HasProvider(tcx *Ctxt) bool { return q.getProvider(tcx) != nil }

// LocalCrate returns the crate being compiled (the root of the crate graph),
// which printing treats as rustc's LOCAL_CRATE.
func (tcx *Ctxt) LocalCrate() base.CrateNum {
	if g := tcx.g.sess.Graph; g != nil {
		return g.Root
	}
	return ^base.CrateNum(0)
}

// VisibleParent returns the visible_parent_map entry of def as seen from
// crate local (ty.PrintEnv).
func (tcx *Ctxt) VisibleParent(local base.CrateNum, def base.DefId) (ty.VisibleParent, bool) {
	if !VisibleParentMapQuery.HasProvider(tcx) {
		return ty.VisibleParent{}, false
	}
	vp, ok := VisibleParentMapQuery.Get(tcx, local)[def]
	return vp, ok
}

// TrimmedDefPath returns the trimmed name of def as seen from crate local
// (ty.PrintEnv).
func (tcx *Ctxt) TrimmedDefPath(local base.CrateNum, def base.DefId) (string, bool) {
	if !TrimmedDefPathsQuery.HasProvider(tcx) {
		return "", false
	}
	n, ok := TrimmedDefPathsQuery.Get(tcx, local)[def]
	return n, ok
}

// SafeTargetFeatures reports a safe fn with `#[target_feature]`
// (ty.PrintEnv). Without a codegen_fn_attrs provider it reports false.
func (tcx *Ctxt) SafeTargetFeatures(def base.DefId) bool {
	switch tcx.DefKind(def) {
	case base.DefFn, base.DefAssocFn:
	default:
		return false
	}
	return CodegenFnAttrsQuery.HasProvider(tcx) && tcx.CodegenFnAttrs(def).SafeTargetFeatures
}

// FnTraitDef returns the Fn/FnMut/FnOnce (or AsyncFn* if async) lang item
// trait of kind (rustc fn_trait_kind_to_def_id).
func (tcx *Ctxt) FnTraitDef(kind ty.ClosureKind, async bool) (base.DefId, bool) {
	items := [2][3]LangItem{
		{LangItemFn, LangItemFnMut, LangItemFnOnce},
		{LangItemAsyncFn, LangItemAsyncFnMut, LangItemAsyncFnOnce},
	}
	i := 0
	if async {
		i = 1
	}
	return tcx.LangItem(items[i][kind])
}

// LangItemName returns the `#[lang]` name of def, if it is a lang item.
func (tcx *Ctxt) LangItemName(def base.DefId) (string, bool) {
	l, ok := tcx.AsLangItem(def)
	if !ok {
		return "", false
	}
	return l.Name(), true
}

// SpanString formats sp as rustc's span_to_diagnostic_string:
// `file:line:col: line:col` with 1-based lines and character columns. The
// file is named as rustc names it (see [Ctxt.SourceFileName]).
func (tcx *Ctxt) SpanString(sp base.Span) string {
	sm := tcx.g.sess.Sources
	if sm == nil || sp.IsDummy() {
		return "no-location"
	}
	f := sm.File(sp.Lo)
	if f == nil {
		return "no-location"
	}
	l1, c1 := f.CharLineCol(sp.Lo)
	l2, c2 := f.CharLineCol(sp.Hi)
	return fmt.Sprintf("%s:%d:%d: %d:%d", tcx.SourceFileName(f), l1, c1, l2, c2)
}

// SourceFileName returns the name rustc's diagnostics (and span strings in
// dumps such as `{closure@file:L:C: L:C}`) use for f: for a file of the
// local crate, its command-line spelling remapped in the diagnostics scope
// (session.Crate.FileNameAt); for a file of another crate, the name rustc
// sees through that crate's metadata, where the standard library's virtual
// `/rustc/<commit>/library` prefix maps back to the local rust-src
// checkout (session.Crate.ImportedFileName).
func (tcx *Ctxt) SourceFileName(f *base.SourceFile) string {
	g := tcx.g.sess.Graph
	if g == nil || int(f.Krate) >= len(g.Crates) || g.Crates[f.Krate] == nil {
		return f.Path
	}
	c := g.Crates[f.Krate]
	if f.Krate == tcx.LocalCrate() {
		return c.FileNameAt(f.Path, session.RemapDiagnostics)
	}
	return c.ImportedFileName(f.Path, c.DisplayPath(f.Path), session.RemapDiagnostics)
}

// SpanSnippet returns the source text of sp (rustc span_to_snippet).
func (tcx *Ctxt) SpanSnippet(sp base.Span) (string, bool) {
	sm := tcx.g.sess.Sources
	if sm == nil || sp.IsDummy() {
		return "", false
	}
	f := sm.File(sp.Lo)
	if f == nil || sp.Hi < sp.Lo || sp.Hi > f.End() {
		return "", false
	}
	if f.Source() == nil {
		return "", false
	}
	return f.Text(sp), true
}
