package middle

import (
	"encoding/binary"
	"hash/fnv"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// This file is the contract between the stages and the two
// implementations of upstream crates (design §8.1, perf-design §2.6 M1):
// the in-memory state of crates expanded in this process, and the metadata
// decoder. Everything a downstream compile may ask about an upstream crate
// goes through a CrateStore (resolver and expander reads) or through a
// per-crate query whose extern provider serves upstream keys
// ([Query.ProvideExtern]).
//
// Per-crate queries are those whose key is a base.DefId (the def's crate),
// a base.CrateNum, or a type implementing [CrateKey]. Every other query is
// whole-program: computed locally from per-crate queries (trait_impls_of,
// lang_items, visible_parent_map, layout_of, instance queries, ...).

// ModChild is one name a module defines or re-exports (rustc ModChild).
type ModChild struct {
	// Ident is the name with the span of its definition or import; its
	// context takes part in lookups (see CrateStore.ModuleChild).
	Ident base.Ident
	// Res is what the name resolves to (definition kind and DefId; macro
	// kinds inside).
	Res hir.Res
	// Vis is the visibility of the binding (of the re-export, not of the
	// target).
	Vis ty.Visibility
	// Reexport is the chain of `use` items that re-export the binding,
	// outermost first; empty for the module's own definitions. Used by
	// visible-parent and doc(hidden) computations.
	Reexport []base.DefId
}

// MacroDefKind is the kind of a macro definition.
type MacroDefKind uint8

const (
	MacroDefRules      MacroDefKind = iota // macro_rules!
	MacroDefDecl                           // macro (decl macro 2.0)
	MacroDefBuiltin                        // #[rustc_builtin_macro]
	MacroDefProcBang                       // #[proc_macro]
	MacroDefProcAttr                       // #[proc_macro_attribute]
	MacroDefProcDerive                     // #[proc_macro_derive]
)

// ProcMacroRef locates a proc macro implementation: the host shared object
// of the proc-macro crate and the macro's exported name.
type ProcMacroRef struct {
	Dylib string
	Name  string
}

// MacroDefData is everything needed to invoke an upstream macro; the
// expander compiles macro_rules/decl-macro bodies itself, once per session.
type MacroDefData struct {
	Kind MacroDefKind
	// Name is the macro's name (diagnostics, ExpnKind descriptions).
	Name string
	// Span is the definition site (ExpnData.DefSite; a proc macro's
	// def_site).
	Span base.Span
	// MacroKinds are the kinds the macro can be invoked as (bang, attr,
	// derive); a macro_rules macro may have several rule kinds.
	MacroKinds hir.MacroKinds
	// Body is the definition's token trees: the `{ ... }` of macro_rules,
	// or the whole `(args) { body }` / `{ arms }` of a decl macro.
	Body         syntax.TokenStream
	Transparency base.Transparency
	Edition      base.Edition
	// LocalInnerMacros is `#[macro_export(local_inner_macros)]`.
	LocalInnerMacros bool
	// MacroExport is `#[macro_export]`.
	MacroExport bool
	// AllowInternalUnstable lists the features of
	// `#[allow_internal_unstable(..)]`.
	AllowInternalUnstable []string
	// BuiltinName is the name of a builtin macro. Body is kept for
	// builtin macros too (rustc keeps it) but the expander needs only
	// the name.
	BuiltinName string
	// HelperAttrs are a derive macro's helper attributes.
	HelperAttrs []string
	// ProcMacro locates a proc macro's implementation.
	ProcMacro ProcMacroRef
}

// CrateStore is everything the resolver and the expander may ask about an
// upstream crate. Implementations are safe for concurrent use and never
// return data the caller may modify.
type CrateStore interface {
	// ModuleChildren returns the children of module (or enum or trait)
	// mod in every namespace in rustc's module_children order: the
	// module's own definitions first, then its re-exports, each in
	// resolution insertion order, glob imports materialized. Visible
	// parents and trimmed paths depend on this order ("first wins").
	ModuleChildren(mod base.DefId) []ModChild
	// ModuleChild returns the child of mod named key in namespace ns:
	// the name and the context normalized to macros 2.0 must match, as
	// rustc's BindingKey (base.Ident.Macros20Key).
	ModuleChild(mod base.DefId, ns base.Namespace, key base.IdentKey) (ModChild, bool)
	// Macro returns the definition of macro def; nil if def is not a
	// macro of this crate.
	Macro(def base.DefId) *MacroDefData
	// ProcMacros returns the macros of a proc-macro crate in declaration
	// order; nil for other crates.
	ProcMacros() []MacroDefData
	// ExpnThatDefined returns the expansion that produced def (rustc
	// expn_that_defined); base.RootExpn for definitions written in
	// source.
	ExpnThatDefined(def base.DefId) base.ExpnId
	// ExpnParentModule returns the module an AST-pass or derive expansion
	// of the crate was invoked in (rustc's expn → parent module map used
	// by $crate resolution); false for expansions it does not know.
	ExpnParentModule(expn base.ExpnId) (base.DefId, bool)
	// DirectDeps returns the crates this crate loaded directly (rustc
	// ExternCrate.is_direct), for re-export reachability.
	DirectDeps() []base.CrateNum
	// Loads returns the crates this crate loaded, in load order.
	Loads() []CrateLoad
}

// CrateLoad is one crate a crate loaded (rustc's CStore crate metadata
// with its ExternCrate): the crate and whether the loading crate named it
// directly (an `extern crate` item, the extern prelude, an injected crate)
// rather than through another crate.
type CrateLoad struct {
	Crate  base.CrateNum
	Direct bool
}

// CrateLoader is the Loads part of CrateStore (kept for callers that
// assert it; every CrateStore implements it).
type CrateLoader interface {
	// Loads returns the crates the crate loaded, in load order.
	Loads() []CrateLoad
}

// crateStores is the per-compilation registry of crate stores.
type crateStores struct {
	stores []atomic.Pointer[CrateStore]
}

// SetCrateStore registers the store of crate c. The root crate may have
// one too (its in-memory state, read by the metadata encoder through
// [Ctxt.SourceStore]); [Ctxt.CrateStore] never returns it.
func (tcx *Ctxt) SetCrateStore(c base.CrateNum, s CrateStore) {
	cs := &tcx.g.cstores
	if int(c) >= len(cs.stores) {
		base.Bugf("middle: SetCrateStore: crate %d not in the crate graph", c)
	}
	cs.stores[c].Store(&s)
}

// CrateStore returns the store of upstream crate c as seen downstream:
// nil for the root crate and for crates without a registered store.
func (tcx *Ctxt) CrateStore(c base.CrateNum) CrateStore {
	if c == tcx.LocalCrate() {
		return nil
	}
	return tcx.SourceStore(c)
}

// SourceStore returns the registered store of any crate, the root crate
// included (the metadata encoder reads the crate it encodes through it);
// nil when none is registered.
func (tcx *Ctxt) SourceStore(c base.CrateNum) CrateStore {
	cs := &tcx.g.cstores
	if int(c) >= len(cs.stores) {
		return nil
	}
	if p := cs.stores[c].Load(); p != nil {
		return *p
	}
	return nil
}

// ---- def-path hashes ----

// DefPathHashQuery: the def-path hash of a definition, a 64-bit hash that
// is stable across sessions and compiler runs: H(stable crate id, parent's
// hash, def path data kind, name, disambiguator), the crate root hashing
// a zero parent. Provided by middle from the def table; metadata serves
// upstream crates from their DEFS table.
var DefPathHashQuery = NewQuery[base.DefId, uint64]("def_path_hash")

func init() { DefPathHashQuery.Provide(computeDefPathHash) }

// DefPathHash returns the def-path hash of def.
func (tcx *Ctxt) DefPathHash(def base.DefId) uint64 { return DefPathHashQuery.Get(tcx, def) }

// computeDefPathHash is the local provider of def_path_hash.
func computeDefPathHash(tcx *Ctxt, def base.DefId) uint64 {
	if cd := tcx.g.defs.crate(def.Krate, false); cd != nil && cd.ext != nil {
		return cd.ext.DefPathHash(def.Index)
	}
	d := tcx.defDataRaw(def)
	var parent uint64
	if d.Parent != base.InvalidDefIndex {
		parent = tcx.DefPathHash(base.DefId{Krate: def.Krate, Index: d.Parent})
	}
	return DefPathHashOf(tcx.Crate(def.Krate).StableID, parent, d.Path)
}

// DefPathHashOf computes a def-path hash from its inputs (the metadata
// encoder and decoder use it to check their tables).
func DefPathHashOf(stableCrateID, parent uint64, p ty.DisambiguatedDefPathData) uint64 {
	h := fnv.New64a()
	var buf [8 + 8 + 1 + 4 + binary.MaxVarintLen64]byte
	b := binary.LittleEndian.AppendUint64(buf[:0], stableCrateID)
	b = binary.LittleEndian.AppendUint64(b, parent)
	b = append(b, byte(p.Data.Kind))
	b = binary.LittleEndian.AppendUint32(b, p.Disambiguator)
	b = binary.AppendUvarint(b, uint64(len(p.Data.Name)))
	h.Write(b)
	h.Write([]byte(p.Data.Name))
	return h.Sum64()
}

// ---- per-crate tables (metadata payload; the providers compute them for
// the root crate, the metadata decoder serves upstream crates) ----

// The impl tables of a crate are crate_trait_impls(c) (trait → impl
// headers with simplified self types) and crate_inherent_impls(c),
// declared in q_hir.go and provided by collect; both are per-crate queries
// with extern providers.

// RootRole is the set of reasons an item is a codegen root.
type RootRole uint8

const (
	// RootExtern: CodegenFnAttrs.ContainsExternIndicator().
	RootExtern RootRole = 1 << iota
	// RootStdInternal: rustc_std_internal_symbol or an externally
	// implementable item (weak lang items included).
	RootStdInternal
	// RootUsed: #[used(compiler)] / #[used(linker)].
	RootUsed
	// RootGlobalAsm: a global_asm! item (no other field is meaningful).
	RootGlobalAsm
)

// RootItem is one row of a crate's codegen roots table.
type RootItem struct {
	Def base.DefId
	// Generic is DefHasTypeOrConstParams(Def).
	Generic bool
	// Linkage is CodegenFnAttrs.Linkage.
	Linkage Linkage
	// Symbol is CodegenFnAttrs.SymbolName ("" = mangled name).
	Symbol string
	Role   RootRole
}

// CrateCodegenRootsQuery: the codegen roots table of crate c: one row per
// definition of crate_codegen_attr_items(c), in definition order; rows
// with neither RootExtern nor RootUsed may be omitted. Provided by collect
// and by metadata for upstream crates.
var CrateCodegenRootsQuery = NewQuery[base.CrateNum, []RootItem]("crate_codegen_roots")

// CrateCodegenRoots returns the codegen roots table of crate c.
func (tcx *Ctxt) CrateCodegenRoots(c base.CrateNum) []RootItem {
	return CrateCodegenRootsQuery.Get(tcx, c)
}

// CrateNativeLibsQuery: the `#[link]` directives of crate c relevant for
// linking, converted to session.NativeLib (header nativeLibs). Provided by
// collect and by metadata for upstream crates.
var CrateNativeLibsQuery = NewQuery[base.CrateNum, []session.NativeLib]("crate_native_libs")

// CrateNativeLibs returns the native libraries of crate c.
func (tcx *Ctxt) CrateNativeLibs(c base.CrateNum) []session.NativeLib {
	return CrateNativeLibsQuery.Get(tcx, c)
}

// Visible parents and trimmed paths are computed downstream from
// CrateStore.ModuleChildren (with attrs for doc(hidden)); no table is
// stored.

// Lang and diagnostic item rows are [NamedDef]s, served per crate by
// crate_lang_item_defs and crate_diagnostic_item_defs (q_expn.go), which
// dispatch to extern providers like every per-crate query.
