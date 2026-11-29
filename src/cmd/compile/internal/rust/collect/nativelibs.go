package collect

import (
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// NativeLibKind is the `kind` of a `#[link]` attribute (rustc
// NativeLibKind).
type NativeLibKind uint8

const (
	// NativeLibUnspecified: no `kind` (the linker decides, usually dylib).
	NativeLibUnspecified NativeLibKind = iota
	// NativeLibStatic: `kind = "static"`.
	NativeLibStatic
	// NativeLibDylib: `kind = "dylib"`.
	NativeLibDylib
	// NativeLibFramework: `kind = "framework"` (Apple only).
	NativeLibFramework
	// NativeLibRawDylib: `kind = "raw-dylib"`.
	NativeLibRawDylib
	// NativeLibLinkArg: `kind = "link-arg"`: Name is a raw linker argument.
	NativeLibLinkArg
	// NativeLibWasmImportModule: `wasm_import_module = ".."` (wasm only).
	NativeLibWasmImportModule
)

// OptBool is an optional link modifier: unset, `+modifier` or `-modifier`.
type OptBool uint8

const (
	// Unset: the modifier was not written; the kind's default applies.
	Unset OptBool = iota
	// Yes: `+modifier`.
	Yes
	// No: `-modifier`.
	No
)

// NativeLib is one `#[link(..)]` directive on an `extern` block (rustc
// NativeLib).
type NativeLib struct {
	Name string
	Kind NativeLibKind
	// Verbatim is `+verbatim`/`-verbatim`.
	Verbatim OptBool
	// Bundle, WholeArchive and ExportSymbols are the static-only modifiers
	// `bundle`, `whole-archive` and `export-symbols`.
	Bundle, WholeArchive, ExportSymbols OptBool
	// AsNeeded is the dylib/framework/raw-dylib modifier `as-needed`.
	AsNeeded OptBool
	// ForeignModule is the `extern` block carrying the attribute.
	ForeignModule base.DefId
	// Cfg is the `cfg(..)` predicate, nil if none.
	Cfg *syntax.CfgEntry
	// Relevant reports whether Cfg holds for the crate's cfg set (rustc
	// relevant_lib); irrelevant libraries are not linked.
	Relevant bool
}

// NativeLibraries returns the `#[link]` directives of crate c in source
// order (rustc native_libraries for one crate: rustc_metadata/src/
// native_libs.rs Collector::process_module over the crate's foreign
// modules). Only attributes are read, except that a block carrying `#[link]`
// is lowered to see its ABI (`extern "Rust"` blocks are skipped). Libraries
// given with `-l` on the command line (session.Crate.NativeLibs) are the
// driver's business. raw-dylib import lists are not computed (ELF raw-dylib
// is unstable and unused).
func NativeLibraries(tcx *middle.Ctxt, c base.CrateNum) []NativeLib {
	var libs []NativeLib
	cfg := tcx.Crate(c).Cfg
	for _, lfm := range linkForeignMods(tcx, c) {
		if lfm.RustAbi {
			continue
		}
		fm := lfm.Def
		var links []*syntax.Attribute
		for _, a := range tcx.Attrs(fm) {
			if a.HasName("link") {
				links = append(links, a)
			}
		}
		for _, a := range links {
			lib, ok := parseLink(a)
			if !ok {
				continue
			}
			lib.ForeignModule = fm
			lib.Relevant = lib.Cfg == nil || EvalCfg(lib.Cfg, cfg)
			libs = append(libs, lib)
		}
	}
	return libs
}

// linkForeignMods returns the `extern` blocks of crate c carrying
// `#[link]`, from resolve's pre-scan (crate_link_foreign_mods) when it has
// a provider, else (worlds without a resolver) from the crate's items and
// their lowered ABI.
func linkForeignMods(tcx *middle.Ctxt, c base.CrateNum) []middle.LinkForeignMod {
	if middle.CrateLinkForeignModsQuery.HasProvider(tcx) {
		return tcx.CrateLinkForeignMods(c)
	}
	var out []middle.LinkForeignMod
	for _, fm := range tcx.HirCrateItems(c).FreeItems {
		if tcx.DefKind(fm) != base.DefForeignMod || !HasAttr(tcx.Attrs(fm), "link") {
			continue
		}
		m, ok := tcx.HirExpectItem(fm).Kind.(*hir.ItemForeignMod)
		out = append(out, middle.LinkForeignMod{Def: fm, RustAbi: !ok || m.Abi == hir.AbiRust})
	}
	return out
}

// parseLink parses one `#[link(..)]` attribute (rustc LinkParser::extend);
// ok is false for the tolerated legacy form `#[link = "dl"]`.
func parseLink(a *syntax.Attribute) (lib NativeLib, ok bool) {
	if s, isStr := a.ValueStr(); isStr && s == "dl" {
		return NativeLib{}, false
	}
	var name, modifiers, wasm string
	var hasName, hasModifiers, hasWasm bool
	for _, mi := range attrList(a) {
		if mi.Item == nil {
			base.Bugf("collect: malformed `#[link]`: literal element")
		}
		key, _ := mi.Item.Name()
		switch key {
		case "name":
			_, name = metaStr(a, &mi)
			hasName = true
		case "kind":
			_, k := metaStr(a, &mi)
			switch k {
			case "static":
				lib.Kind = NativeLibStatic
			case "dylib":
				lib.Kind = NativeLibDylib
			case "framework":
				lib.Kind = NativeLibFramework
			case "raw-dylib":
				lib.Kind = NativeLibRawDylib
			case "link-arg":
				lib.Kind = NativeLibLinkArg
			default:
				base.Bugf("collect: unknown `#[link(kind = %q)]`", k)
			}
		case "modifiers":
			_, modifiers = metaStr(a, &mi)
			hasModifiers = true
		case "cfg":
			l, ok := mi.MetaItemList()
			if !ok || len(l) != 1 {
				base.Bugf("collect: malformed `#[link(cfg(..))]`")
			}
			lib.Cfg = ParseCfgEntry(&l[0])
		case "wasm_import_module":
			_, wasm = metaStr(a, &mi)
			hasWasm = true
		case "import_name_type":
			// x86 (32-bit) Windows only; irrelevant here.
		default:
			base.Bugf("collect: malformed `#[link]`: unexpected `%s`", key)
		}
	}
	if hasModifiers {
		for _, m := range strings.Split(modifiers, ",") {
			if m == "" || (m[0] != '+' && m[0] != '-') {
				base.Bugf("collect: invalid link modifier %q", m)
			}
			v := No
			if m[0] == '+' {
				v = Yes
			}
			switch m[1:] {
			case "bundle":
				lib.Bundle = v
			case "export-symbols":
				lib.ExportSymbols = v
			case "verbatim":
				lib.Verbatim = v
			case "whole-archive":
				lib.WholeArchive = v
			case "as-needed":
				lib.AsNeeded = v
			default:
				base.Bugf("collect: unknown link modifier %q", m)
			}
		}
	}
	if hasWasm {
		name, hasName, lib.Kind = wasm, true, NativeLibWasmImportModule
	}
	if !hasName {
		base.Bugf("collect: `#[link]` without name")
	}
	lib.Name = name
	return lib, true
}

// ParseCfgEntry parses a cfg predicate written as a meta item: `name`,
// `name = "value"`, `true`/`false`, `all(..)`, `any(..)`, `not(..)`,
// `version("..")` (rustc parse_cfg_entry).
func ParseCfgEntry(mi *syntax.MetaItemInner) *syntax.CfgEntry {
	if b, ok := mi.BooleanLiteral(); ok {
		return &syntax.CfgEntry{Kind: syntax.CfgBool, Bool: b, Span: mi.Span()}
	}
	if mi.Item == nil {
		base.Bugf("collect: malformed cfg predicate: literal")
	}
	m := mi.Item
	name, ok := m.Name()
	if !ok {
		base.Bugf("collect: malformed cfg predicate: multi-segment path")
	}
	e := &syntax.CfgEntry{Span: m.Span}
	switch m.Kind.Kind {
	case syntax.MetaWord:
		e.Kind, e.Name = syntax.CfgNameValue, name
	case syntax.MetaNameValue:
		v, ok := m.ValueStr()
		if !ok {
			base.Bugf("collect: malformed cfg predicate `%s = ..`", name)
		}
		e.Kind, e.Name, e.Value, e.HasValue = syntax.CfgNameValue, name, v, true
	case syntax.MetaList:
		switch name {
		case "all", "any", "not":
			e.Kind = map[string]syntax.CfgEntryKind{"all": syntax.CfgAll, "any": syntax.CfgAny, "not": syntax.CfgNot}[name]
			for i := range m.Kind.List {
				e.Items = append(e.Items, ParseCfgEntry(&m.Kind.List[i]))
			}
			if name == "not" && len(e.Items) != 1 {
				base.Bugf("collect: malformed cfg predicate `not(..)`")
			}
		case "version":
			base.Unsupportedf(m.Span, "`cfg(version(..))` in `#[link]` is not supported")
		default:
			base.Bugf("collect: malformed cfg predicate `%s(..)`", name)
		}
	}
	return e
}

// EvalCfg evaluates a cfg predicate against a crate's cfg set (rustc
// eval_config_entry). gorustc's target sets no `target_feature`, so
// `target_feature = ".."` atoms are false.
func EvalCfg(e *syntax.CfgEntry, set *session.CfgSet) bool {
	switch e.Kind {
	case syntax.CfgAll:
		for _, x := range e.Items {
			if !EvalCfg(x, set) {
				return false
			}
		}
		return true
	case syntax.CfgAny:
		for _, x := range e.Items {
			if EvalCfg(x, set) {
				return true
			}
		}
		return false
	case syntax.CfgNot:
		return !EvalCfg(e.Items[0], set)
	case syntax.CfgBool:
		return e.Bool
	case syntax.CfgNameValue:
		if set == nil {
			return false
		}
		if e.HasValue {
			return set.HasKeyValue(e.Name, e.Value)
		}
		return set.HasName(e.Name)
	}
	base.Unsupportedf(e.Span, "cfg predicate `%s` is not supported", e.String())
	return false
}
