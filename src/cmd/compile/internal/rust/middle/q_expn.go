package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
)

// Hygiene data of name resolution needed by later stages.

// ExpnThatDefinedQuery: the macro expansion a definition was created in,
// base.RootExpn for definitions written directly in source (rustc
// expn_that_defined). Used for hygienic comparison of field and
// associated item names (see base.Ident.HygienicEq and rustc
// adjust_ident_and_get_scope, which then takes the expansion's
// ExpnData.ParentModule). Provided by resolve.
var ExpnThatDefinedQuery = NewQuery[base.DefId, base.ExpnId]("expn_that_defined")

// ExpnThatDefined returns the expansion def was created in (rustc
// expn_that_defined).
func (tcx *Ctxt) ExpnThatDefined(def base.DefId) base.ExpnId {
	return ExpnThatDefinedQuery.Get(tcx, def)
}

// CrateLoadedQuery: whether a crate of the session graph is part of the
// program (design §5.1.1): the root and every crate a loaded crate loads
// (`extern crate`, extern prelude paths, injected compiler_builtins and
// panic runtime). Every query treats an unloaded crate as empty.
// Provided by resolve.
var CrateLoadedQuery = NewQuery[base.CrateNum, bool]("crate_loaded")

// CrateLoaded reports whether crate c is loaded.
func (tcx *Ctxt) CrateLoaded(c base.CrateNum) bool {
	return CrateLoadedQuery.Get(tcx, c)
}

// MainDefQuery: what `main` resolves to in the value namespace of crate
// c's root module, single and glob imports included (rustc
// Resolver::resolve_main, ResolverOutputs.main_def.res). Only resolved
// for executables; ResNone when c is not one or `main` does not resolve.
// Provided by resolve.
var MainDefQuery = NewQuery[base.CrateNum, hir.Res]("main_def")

// MainDef returns the resolution of crate c's `main` (rustc main_def).
func (tcx *Ctxt) MainDef(c base.CrateNum) (hir.Res, bool) {
	res := MainDefQuery.Get(tcx, c)
	return res, res.Kind != hir.ResNone
}

// CrateSet is a dense set of crates (a bitset indexed by CrateNum).
type CrateSet struct{ words []uint64 }

// NewCrateSet returns an empty set sized for n crates.
func NewCrateSet(n int) *CrateSet { return &CrateSet{words: make([]uint64, (n+63)/64)} }

// Add inserts c.
func (s *CrateSet) Add(c base.CrateNum) { s.words[c/64] |= 1 << (c % 64) }

// Has reports whether c is in the set.
func (s *CrateSet) Has(c base.CrateNum) bool {
	i := int(c / 64)
	return i < len(s.words) && s.words[i]&(1<<(c%64)) != 0
}

// CrateVisibleSetQuery: the crates crate c can see (design §5.1.2): the
// reflexive-transitive closure of the crates c loaded (§5.1.1: `extern
// crate` items incl. the injected ones, extern prelude paths, injected
// compiler_builtins and panic runtime; a macro's `$crate` names a crate
// already in the closure). A crate naming only `std` sees `core` and
// `alloc` because std loaded them. Provided by resolve.
var CrateVisibleSetQuery = NewQuery[base.CrateNum, *CrateSet]("crate_visible_set")

// CrateVisibleSet returns the crates crate c sees.
func (tcx *Ctxt) CrateVisibleSet(c base.CrateNum) *CrateSet {
	return CrateVisibleSetQuery.Get(tcx, c)
}

// NamedDef is a definition with an attribute-given name (lang item or
// diagnostic item).
type NamedDef struct {
	Name string
	Def  base.DefId
}

// CrateLangItemDefsQuery: the definitions of crate c carrying `#[lang =
// "name"]` (or `#[panic_handler]`, as "panic_impl"), in definition order;
// items, trait/impl/foreign items and variants (rustc's per-crate lang
// item collection, served from metadata for upstream crates). Provided by
// resolve.
var CrateLangItemDefsQuery = NewQuery[base.CrateNum, []NamedDef]("crate_lang_item_defs")

// CrateLangItemDefs returns the lang item definitions of crate c.
func (tcx *Ctxt) CrateLangItemDefs(c base.CrateNum) []NamedDef {
	return CrateLangItemDefsQuery.Get(tcx, c)
}

// CrateDiagnosticItemDefsQuery: the HIR owners of crate c (crate root
// included) carrying `#[rustc_diagnostic_item = "name"]`, empty unless c
// enables `rustc_attrs` (rustc diagnostic_items). Provided by resolve.
var CrateDiagnosticItemDefsQuery = NewQuery[base.CrateNum, []NamedDef]("crate_diagnostic_item_defs")

// CrateDiagnosticItemDefs returns the diagnostic item definitions of c.
func (tcx *Ctxt) CrateDiagnosticItemDefs(c base.CrateNum) []NamedDef {
	return CrateDiagnosticItemDefsQuery.Get(tcx, c)
}

// CrateCodegenAttrItemsQuery: the definitions of crate c, in definition
// order, that can be mono roots by their attributes alone: `global_asm!`
// items, and fns, impl fns and statics (not foreign items) carrying
// `no_mangle`, `export_name`, `rustc_std_internal_symbol`, `linkage`,
// `used`, `panic_handler` or `lang = "panic_impl"|"eh_personality"`
// (attributes as after expansion; nested items included). Empty for
// unloaded crates. Provided by resolve.
var CrateCodegenAttrItemsQuery = NewQuery[base.CrateNum, []base.DefId]("crate_codegen_attr_items")

// CrateCodegenAttrItems returns the attribute-rooted items of crate c.
func (tcx *Ctxt) CrateCodegenAttrItems(c base.CrateNum) []base.DefId {
	return CrateCodegenAttrItemsQuery.Get(tcx, c)
}

// DefHasTypeOrConstParamsQuery: whether def, or the impl/trait it is an
// associated item of, declares a type or const parameter (synthetic `impl
// Trait` parameters included, a trait's `Self` included, lifetimes not):
// generics_of(def).requires_monomorphization() without lowering. Provided
// by resolve.
var DefHasTypeOrConstParamsQuery = NewQuery[base.DefId, bool]("def_has_type_or_const_params")

// DefHasTypeOrConstParams reports whether def requires monomorphization.
func (tcx *Ctxt) DefHasTypeOrConstParams(def base.DefId) bool {
	return DefHasTypeOrConstParamsQuery.Get(tcx, def)
}

// LinkForeignMod is an `extern` block carrying a `#[link]` attribute.
type LinkForeignMod struct {
	Def base.DefId
	// RustAbi is set for `extern "Rust" { .. }`.
	RustAbi bool
}

// CrateLinkForeignModsQuery: the `extern` blocks of crate c carrying at
// least one `#[link..]` attribute (after cfg and expansion, nested ones
// included), in definition order; empty for unloaded crates. Provided by
// resolve.
var CrateLinkForeignModsQuery = NewQuery[base.CrateNum, []LinkForeignMod]("crate_link_foreign_mods")

// CrateLinkForeignMods returns the `#[link]` extern blocks of crate c.
func (tcx *Ctxt) CrateLinkForeignMods(c base.CrateNum) []LinkForeignMod {
	return CrateLinkForeignModsQuery.Get(tcx, c)
}

// HirCrateItemsForcedQuery: hir_crate_items of crate c with every lazy
// body of c forced first (`-Z gorustc-lazy-bodies`): the owners, bodies
// and nested items inside lazy bodies included, at their position in the
// AST walk (owner position, then position inside the body). Without lazy
// bodies it equals hir_crate_items. For consumers that need every body
// (mir_keys, check mode, mono collection over all items). Provided by
// resolve.
var HirCrateItemsForcedQuery = NewQuery[base.CrateNum, *ModuleItems]("hir_crate_items_forced")

// HirCrateItemsForced returns the item-likes of crate c, every lazy body
// forced.
func (tcx *Ctxt) HirCrateItemsForced(c base.CrateNum) *ModuleItems {
	return HirCrateItemsForcedQuery.Get(tcx, c)
}

func init() { HirCrateItemsForcedQuery.SingleFlight() }
