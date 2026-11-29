package collect

import (
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Attribute parsers over the expanded AST attributes, porting the semantics
// of rustc_attr_parsing (attributes/{repr,inline,codegen_attrs,link_attrs,
// rustc_internal,stability}.rs) for valid input. rustc parses every
// attribute once into rustc_attr_ir::AttributeKind; here each consumer
// parses the attributes it needs on demand. Malformed attributes are
// rejected by rustc, so they are internal errors here.
//
// rustc's "single" attributes keep the first occurrence (duplicates are
// warnings or errors); the parsers below do the same. `#[unsafe(attr)]`
// wrappers need no handling: the attribute path is still `attr`.

// attrName renders the path of a for messages.
func attrName(a *syntax.Attribute) string { return strings.Join(a.AttrPath(), "::") }

// attrList returns the elements of `#[name(...)]`; any other form is an
// internal error.
func attrList(a *syntax.Attribute) []syntax.MetaItemInner {
	l, ok := a.MetaItemList()
	if !ok {
		base.Bugf("collect: malformed `#[%s]`: expected a list", attrName(a))
	}
	return l
}

// attrStr returns the value of `#[name = "value"]`; any other form is an
// internal error.
func attrStr(a *syntax.Attribute) string {
	s, ok := a.ValueStr()
	if !ok {
		base.Bugf("collect: malformed `#[%s]`: expected `= \"...\"`", attrName(a))
	}
	return s
}

// attrSingleInt returns N of `#[name(N)]` for an integer literal N of any
// suffix (rustc parse_single_integer).
func attrSingleInt(a *syntax.Attribute) base.Uint128 {
	l := attrList(a)
	if len(l) != 1 || l[0].Lit == nil || l[0].Lit.Kind.Kind != syntax.LvInt {
		base.Bugf("collect: malformed `#[%s]`: expected a single integer literal", attrName(a))
	}
	return l[0].Lit.Kind.Int
}

// metaWord returns the name of a list element that is a single-segment
// word (no arguments).
func metaWord(mi *syntax.MetaItemInner) (string, bool) {
	if mi.Item == nil || !mi.Item.IsWord() {
		return "", false
	}
	return mi.Item.Name()
}

// metaStr returns key and value of a `key = "value"` list element.
func metaStr(a *syntax.Attribute, mi *syntax.MetaItemInner) (string, string) {
	name, ok := mi.Name()
	v, ok2 := mi.ValueStr()
	if !ok || !ok2 {
		base.Bugf("collect: malformed `#[%s]`: expected `key = \"value\"` elements", attrName(a))
	}
	return name, v
}

// AttrValueStr returns the value of the first `#[name = "value"]` in attrs
// (e.g. `#[rustc_diagnostic_item = ".."]`), false if there is none.
func AttrValueStr(attrs []*syntax.Attribute, name string) (string, bool) {
	a := syntax.FindAttrByName(attrs, name)
	if a == nil {
		return "", false
	}
	return attrStr(a), true
}

// HasAttr reports whether attrs contain an attribute with the
// single-segment path name, e.g. a `#[rustc_*]` word attribute.
func HasAttr(attrs []*syntax.Attribute, name string) bool {
	return syntax.ContainsAttrName(attrs, name)
}

// ParseRepr computes the `#[repr]` options of an ADT from its attributes
// as rustc's repr_options_of_def does: every `#[repr(..)]` attribute
// contributes; `C`, `transparent` and `simd` set flags; the last integer
// type wins; `align(N)` keeps the maximum and `packed(N)` (`packed` = 1)
// the minimum; `#[rustc_pass_indirectly_in_non_rustic_abis]` sets its flag.
// The internal flags ReprLinear (Box) and ReprRandomizeLayout and the field
// shuffle seed are left to the caller (adt_def). ok reports whether any
// `#[repr]` attribute was present.
func ParseRepr(attrs []*syntax.Attribute) (r ty.ReprOptions, ok bool) {
	for _, a := range attrs {
		switch {
		case a.HasName("repr"):
			ok = true
			l := attrList(a)
			for i := range l {
				parseReprItem(a, &l[i], &r)
			}
		case a.HasName("rustc_pass_indirectly_in_non_rustic_abis"):
			r.Flags |= ty.ReprPassIndirectlyInNonRusticAbis
		case a.HasName("rustc_scalable_vector"):
			base.Unsupportedf(a.Span, "`#[rustc_scalable_vector]` (scalable SIMD vectors) is not supported")
		}
	}
	return r, ok
}

// reprInts maps the integer names accepted by `#[repr]` to their
// discriminant type.
var reprInts = map[string]ty.IntegerType{
	"i8": {Fixed: ty.IntegerI8, Signed: true}, "u8": {Fixed: ty.IntegerI8},
	"i16": {Fixed: ty.IntegerI16, Signed: true}, "u16": {Fixed: ty.IntegerI16},
	"i32": {Fixed: ty.IntegerI32, Signed: true}, "u32": {Fixed: ty.IntegerI32},
	"i64": {Fixed: ty.IntegerI64, Signed: true}, "u64": {Fixed: ty.IntegerI64},
	"i128": {Fixed: ty.IntegerI128, Signed: true}, "u128": {Fixed: ty.IntegerI128},
	"isize": {Pointer: true, Signed: true}, "usize": {Pointer: true},
}

// parseReprItem applies one element of `#[repr(..)]` (rustc parse_repr).
func parseReprItem(a *syntax.Attribute, mi *syntax.MetaItemInner, r *ty.ReprOptions) {
	if mi.Item == nil {
		base.Bugf("collect: malformed `#[repr]`: literal element")
	}
	name, _ := mi.Item.Name()
	switch name {
	case "align":
		n := parseAlignment(a, mi)
		r.Align = max(r.Align, n)
		return
	case "packed":
		n := uint64(1)
		if !mi.Item.IsWord() {
			n = parseAlignment(a, mi)
		}
		if r.Pack == 0 || n < r.Pack {
			r.Pack = n
		}
		return
	}
	if !mi.Item.IsWord() {
		base.Bugf("collect: malformed `#[repr(%s)]`: unexpected arguments", name)
	}
	switch name {
	case "Rust":
	case "C":
		r.Flags |= ty.ReprC
	case "simd":
		r.Flags |= ty.ReprSimd
	case "transparent":
		r.Flags |= ty.ReprTransparent
	default:
		it, ok := reprInts[name]
		if !ok {
			base.Bugf("collect: unknown `#[repr(%s)]`", name)
		}
		r.Int, r.HasInt = it, true
	}
}

// parseAlignment reads the N of `align(N)`/`packed(N)`: an unsuffixed
// power of two of at most 2^29 that fits isize (rustc parse_alignment).
func parseAlignment(a *syntax.Attribute, mi *syntax.MetaItemInner) uint64 {
	l, ok := mi.MetaItemList()
	if !ok || len(l) != 1 || l[0].Lit == nil {
		base.Bugf("collect: malformed `#[%s]`: expected one alignment literal", attrName(a))
	}
	return alignmentLit(a, l[0].Lit)
}

// alignmentLit validates an alignment literal.
func alignmentLit(a *syntax.Attribute, lit *syntax.MetaItemLit) uint64 {
	v := lit.Kind
	if v.Kind != syntax.LvInt || v.IntTy.Kind != syntax.LitIntUnsuffixed || !v.Int.FitsU64() {
		base.Bugf("collect: malformed `#[%s]`: alignment is not an unsuffixed integer", attrName(a))
	}
	n := v.Int.Lo
	if n == 0 || n&(n-1) != 0 || n > 1<<29 {
		base.Bugf("collect: invalid alignment %d in `#[%s]`", n, attrName(a))
	}
	return n
}

// ParseInline returns the inlining hint of `#[inline]`, `#[inline(always)]`,
// `#[inline(never)]` or `#[rustc_force_inline]` (with or without a reason);
// the first such attribute wins (rustc InlineParser).
func ParseInline(attrs []*syntax.Attribute) middle.InlineAttr {
	for _, a := range attrs {
		switch {
		case a.HasName("rustc_force_inline"):
			return middle.InlineForce
		case a.HasName("inline"):
			if a.IsWord() {
				return middle.InlineHint
			}
			l := attrList(a)
			if len(l) == 1 {
				switch w, _ := metaWord(&l[0]); w {
				case "always":
					return middle.InlineAlways
				case "never":
					return middle.InlineNever
				}
			}
			base.Bugf("collect: malformed `#[inline]`")
		}
	}
	return middle.InlineNone
}

// ParseOptimize returns the `#[optimize(size|speed|none)]` setting of the
// first `#[optimize]` attribute.
func ParseOptimize(attrs []*syntax.Attribute) middle.OptimizeAttr {
	a := syntax.FindAttrByName(attrs, "optimize")
	if a == nil {
		return middle.OptimizeDefault
	}
	l := attrList(a)
	if len(l) == 1 {
		switch w, _ := metaWord(&l[0]); w {
		case "size":
			return middle.OptimizeSize
		case "speed":
			return middle.OptimizeSpeed
		case "none":
			return middle.OptimizeDoNotOptimize
		}
	}
	base.Bugf("collect: malformed `#[optimize]`")
	return middle.OptimizeDefault
}

// ParseLayoutScalarValidRange returns the bounds of
// `#[rustc_layout_scalar_valid_range_start(N)]` and
// `#[rustc_layout_scalar_valid_range_end(N)]`.
func ParseLayoutScalarValidRange(attrs []*syntax.Attribute) (start, end base.Uint128, hasStart, hasEnd bool) {
	if a := syntax.FindAttrByName(attrs, "rustc_layout_scalar_valid_range_start"); a != nil {
		start, hasStart = attrSingleInt(a), true
	}
	if a := syntax.FindAttrByName(attrs, "rustc_layout_scalar_valid_range_end"); a != nil {
		end, hasEnd = attrSingleInt(a), true
	}
	return
}

// ParseLinkName returns the value of the first `#[link_name = ".."]`.
func ParseLinkName(attrs []*syntax.Attribute) (string, bool) { return AttrValueStr(attrs, "link_name") }

// ParseExportName returns the value of the first `#[export_name = ".."]`
// (also written `#[unsafe(export_name = "..")]`).
func ParseExportName(attrs []*syntax.Attribute) (string, bool) {
	return AttrValueStr(attrs, "export_name")
}

// ParseLinkSection returns the value of the first `#[link_section = ".."]`.
func ParseLinkSection(attrs []*syntax.Attribute) (string, bool) {
	return AttrValueStr(attrs, "link_section")
}

// linkages maps the values accepted by `#[linkage]` (rustc LinkageParser;
// `external` and `internal` are not accepted).
var linkages = map[string]middle.Linkage{
	"available_externally": middle.LinkageAvailableExternally,
	"extern_weak":          middle.LinkageExternalWeak,
	"linkonce":             middle.LinkageLinkOnceAny,
	"linkonce_odr":         middle.LinkageLinkOnceODR,
	"weak":                 middle.LinkageWeakAny,
	"weak_odr":             middle.LinkageWeakODR,
}

// ParseLinkage returns the first `#[linkage = ".."]`, LinkageNone if none.
func ParseLinkage(attrs []*syntax.Attribute) middle.Linkage {
	a := syntax.FindAttrByName(attrs, "linkage")
	if a == nil {
		return middle.LinkageNone
	}
	l, ok := linkages[attrStr(a)]
	if !ok {
		base.Bugf("collect: unknown `#[linkage = %q]`", attrStr(a))
	}
	return l
}

// ParseUsed returns the flag `#[used]`, `#[used(compiler)]` and
// `#[used(linker)]` set (rustc UsedParser and the Default handling of
// codegen_fn_attrs): linker wins over compiler; plain `#[used]` means
// `#[used(linker)]` on ELF targets. Zero if there is no `#[used]`.
func ParseUsed(attrs []*syntax.Attribute) middle.CodegenFnAttrFlags {
	var compiler, linker bool
	for _, a := range attrs {
		if !a.HasName("used") {
			continue
		}
		if a.IsWord() {
			linker = true
			continue
		}
		l := attrList(a)
		if len(l) != 1 {
			base.Bugf("collect: malformed `#[used]`")
		}
		switch w, _ := metaWord(&l[0]); w {
		case "compiler":
			compiler = true
		case "linker":
			linker = true
		default:
			base.Bugf("collect: malformed `#[used]`")
		}
	}
	switch {
	case linker:
		return middle.AttrUsedLinker
	case compiler:
		return middle.AttrUsedCompiler
	}
	return 0
}

// ParseTargetFeatures returns the features of every
// `#[target_feature(enable = "a,b")]` (Kind TargetFeatureEnabled) and
// `#[force_target_feature(enable = "..")]` (Kind TargetFeatureForced), in
// attribute order. Features implied by the named ones are not added (rustc adds
// them from the target's feature table; gorustc's target has none
// enabled).
func ParseTargetFeatures(attrs []*syntax.Attribute) []middle.TargetFeature {
	var fs []middle.TargetFeature
	for _, a := range attrs {
		var kind middle.TargetFeatureKind
		switch {
		case a.HasName("target_feature"):
			kind = middle.TargetFeatureEnabled
		case a.HasName("force_target_feature"):
			kind = middle.TargetFeatureForced
		default:
			continue
		}
		l := attrList(a)
		for i := range l {
			key, v := metaStr(a, &l[i])
			if key != "enable" {
				base.Bugf("collect: malformed `#[%s]`: unexpected `%s`", attrName(a), key)
			}
			for _, f := range strings.Split(v, ",") {
				fs = append(fs, middle.TargetFeature{Name: f, Kind: kind})
			}
		}
	}
	return fs
}

// ParseRustcAlign returns the largest alignment of the `#[name(N)]`
// attributes, name being `rustc_align` (functions) or `rustc_align_static`
// (statics); 0 if there are none.
func ParseRustcAlign(attrs []*syntax.Attribute, name string) uint64 {
	var n uint64
	for _, a := range attrs {
		if !a.HasName(name) {
			continue
		}
		l := attrList(a)
		if len(l) != 1 || l[0].Lit == nil {
			base.Bugf("collect: malformed `#[%s]`", name)
		}
		n = max(n, alignmentLit(a, l[0].Lit))
	}
	return n
}

// ParseLangItem returns the lang item name of `#[lang = ".."]`, with
// `#[panic_handler]` meaning `panic_impl` (rustc PanicHandlerParser).
func ParseLangItem(attrs []*syntax.Attribute) (string, bool) {
	for _, a := range attrs {
		switch {
		case a.HasName("lang"):
			return attrStr(a), true
		case a.HasName("panic_handler"):
			return "panic_impl", true
		}
	}
	return "", false
}

// WeakLangItemLinkName returns the fixed symbol of a weak lang item (rustc
// rustc_attr_ir weak_lang_items: panic_impl → rust_begin_unwind,
// eh_personality → rust_eh_personality).
func WeakLangItemLinkName(lang string) (string, bool) {
	switch lang {
	case "panic_impl":
		return "rust_begin_unwind", true
	case "eh_personality":
		return "rust_eh_personality", true
	}
	return "", false
}

// ParsePatchableFunctionEntry returns
// `#[patchable_function_entry(prefix_nops = m, entry_nops = n, section = "s")]`,
// nil if absent.
func ParsePatchableFunctionEntry(attrs []*syntax.Attribute) *middle.PatchableFunctionEntry {
	a := syntax.FindAttrByName(attrs, "patchable_function_entry")
	if a == nil {
		return nil
	}
	p := &middle.PatchableFunctionEntry{}
	for _, mi := range attrList(a) {
		name, _ := mi.Name()
		if mi.Item == nil {
			base.Bugf("collect: malformed `#[patchable_function_entry]`")
		}
		lit, ok := mi.Item.NameValueLiteral()
		if !ok {
			base.Bugf("collect: malformed `#[patchable_function_entry]`")
		}
		if name == "section" {
			s, ok := lit.Kind.AsStr()
			if !ok {
				base.Bugf("collect: malformed `#[patchable_function_entry]` section")
			}
			p.Section = s
			continue
		}
		if lit.Kind.Kind != syntax.LvInt || !lit.Kind.Int.FitsU64() || lit.Kind.Int.Lo > 255 {
			base.Bugf("collect: malformed `#[patchable_function_entry]` %s", name)
		}
		v := uint8(lit.Kind.Int.Lo)
		switch name {
		case "prefix_nops":
			p.Prefix, p.HasPrefix = v, true
		case "entry_nops":
			p.Entry, p.HasEntry = v, true
		default:
			base.Bugf("collect: malformed `#[patchable_function_entry]`: unknown `%s`", name)
		}
	}
	return p
}
