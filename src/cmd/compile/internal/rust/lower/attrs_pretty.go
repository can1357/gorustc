package lower

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// ParsedAttrs returns the hir.PrettyOptions.ParseAttrs hook mapping the
// attributes of a HIR node to the lines rustc's `-Zunpretty=hir` prints
// for them: rustc keeps builtin attributes as parsed attributes printed
// `#[attr = ...]` (rustc_attr_ir's PrintAttribute output), merging all
// lint attributes of a node into one LintCheck, all `#[doc(...)]` into
// one Doc and the traces of expanded `#[cfg]`/`#[cfg_attr]` into one
// CfgTrace/CfgAttrTrace (whose spans sm renders). It covers the
// attributes common in std and ordinary crates; other attributes print as
// written.
func ParsedAttrs(sm *base.SourceMap) func(attrs []*syntax.Attribute) []hir.PrettyAttr {
	return func(attrs []*syntax.Attribute) []hir.PrettyAttr { return parsedAttrs(sm, attrs) }
}

func parsedAttrs(sm *base.SourceMap, attrs []*syntax.Attribute) []hir.PrettyAttr {
	out := make([]hir.PrettyAttr, 0, len(attrs))
	var lints []parsedLint
	var cfgs, cfgAttrs []*syntax.CfgEntry
	var features []string
	lintAt, docAt, cfgAt, cfgAttrAt, featAt := -1, -1, -1, -1, -1
	for _, a := range attrs {
		switch a.Kind {
		case syntax.AttrSynthetic:
			e := &a.Synthetic.Entry
			if a.Synthetic.Kind == syntax.SyntheticCfgTrace {
				if cfgAt < 0 {
					cfgAt = len(out)
					out = append(out, hir.PrettyAttr{})
				}
				cfgs = append(cfgs, e)
			} else {
				if cfgAttrAt < 0 {
					cfgAttrAt = len(out)
					out = append(out, hir.PrettyAttr{})
				}
				cfgAttrs = append(cfgAttrs, e)
			}
			continue
		case syntax.AttrDocComment:
			out = append(out, hir.PrettyAttr{Raw: a})
			continue
		case syntax.AttrGenerated:
			switch a.Generated.Kind {
			case syntax.GenDocHidden:
				if docAt < 0 {
					docAt = len(out)
					out = append(out, hir.PrettyAttr{Parsed: printDocAttr})
				}
			case syntax.GenAutomaticallyDerived:
				out = append(out, hir.PrettyAttr{Parsed: func(p *syntax.Printer) { p.Word("AutomaticallyDerived") }})
			case syntax.GenInline:
				out = append(out, hir.PrettyAttr{Parsed: func(p *syntax.Printer) { p.Word("Inline(Hint)") }})
			case syntax.GenCoverageOff:
				out = append(out, hir.PrettyAttr{Parsed: func(p *syntax.Printer) { p.Word("Coverage(Off)") }})
			default:
				out = append(out, hir.PrettyAttr{Raw: a})
			}
			continue
		}
		if l, ok := lintAttr(a); ok {
			if lintAt < 0 {
				lintAt = len(out)
				out = append(out, hir.PrettyAttr{})
			}
			lints = append(lints, l...)
			continue
		}
		if fs, ok := targetFeatureAttr(a); ok {
			if featAt < 0 {
				featAt = len(out)
				out = append(out, hir.PrettyAttr{})
			}
			features = append(features, fs...)
			continue
		}
		if docHiddenAttr(a) {
			if docAt < 0 {
				docAt = len(out)
				out = append(out, hir.PrettyAttr{Parsed: printDocAttr})
			}
			continue
		}
		if p, ok := ParsedAttr(a); ok {
			out = append(out, hir.PrettyAttr{Parsed: p})
			continue
		}
		out = append(out, hir.PrettyAttr{Raw: a})
	}
	if lintAt >= 0 {
		out[lintAt].Parsed = func(p *syntax.Printer) { printLintCheck(p, lints) }
	}
	if featAt >= 0 {
		out[featAt].Parsed = func(p *syntax.Printer) {
			p.Word("TargetFeature")
			p.Nbsp()
			p.Word("{")
			p.Word("features")
			p.Word(":")
			p.Nbsp()
			printAttrList(p, len(features), func(i int) { p.Word(strconv.Quote(features[i])) })
			p.WordSpace(",")
			p.Word("was_forced")
			p.Word(":")
			p.Nbsp()
			p.Word("false")
			p.Word("}")
		}
	}
	if cfgAt >= 0 {
		out[cfgAt].Parsed = func(p *syntax.Printer) { p.Word("CfgTrace(" + cfgEntriesDebug(sm, cfgs) + ")") }
	}
	if cfgAttrAt >= 0 {
		out[cfgAttrAt].Parsed = func(p *syntax.Printer) { p.Word("CfgAttrTrace(" + cfgEntriesDebug(sm, cfgAttrs) + ")") }
	}
	return out
}

// cfgEntriesDebug renders cfg predicates as rustc's `{:?}` of
// `[CfgEntry]` (one word: rustc prints it without breaks).
func cfgEntriesDebug(sm *base.SourceMap, es []*syntax.CfgEntry) string {
	var sb strings.Builder
	sb.WriteString("[")
	for i, e := range es {
		if i > 0 {
			sb.WriteString(", ")
		}
		writeCfgEntryDebug(&sb, sm, e)
	}
	sb.WriteString("]")
	return sb.String()
}

func writeCfgEntryDebug(sb *strings.Builder, sm *base.SourceMap, e *syntax.CfgEntry) {
	sp := spanDebug(sm, e.Span)
	switch e.Kind {
	case syntax.CfgAll, syntax.CfgAny:
		if e.Kind == syntax.CfgAll {
			sb.WriteString("All(")
		} else {
			sb.WriteString("Any(")
		}
		sb.WriteString(cfgEntriesDebug(sm, e.Items))
		sb.WriteString(", " + sp + ")")
	case syntax.CfgNot:
		sb.WriteString("Not(")
		writeCfgEntryDebug(sb, sm, e.Items[0])
		sb.WriteString(", " + sp + ")")
	case syntax.CfgBool:
		sb.WriteString("Bool(" + strconv.FormatBool(e.Bool) + ", " + sp + ")")
	case syntax.CfgNameValue:
		v := "None"
		if e.HasValue {
			v = "Some(" + strconv.Quote(e.Value) + ")"
		}
		sb.WriteString("NameValue { name: " + strconv.Quote(e.Name) + ", value: " + v + ", span: " + sp + " }")
	case syntax.CfgVersion:
		v := "None"
		if e.Version != nil {
			v = fmt.Sprintf("Some(RustcVersion { major: %d, minor: %d, patch: %d })", e.Version.Major, e.Version.Minor, e.Version.Patch)
		}
		sb.WriteString("Version(" + v + ", " + sp + ")")
	}
}

// spanDebug renders a span as rustc's `{:?}`: `file:line:col: line:col
// (#ctxt)`, columns counted in characters from 1.
func spanDebug(sm *base.SourceMap, sp base.Span) string {
	var f *base.SourceFile
	if sm != nil {
		f = sm.File(sp.Lo)
	}
	if f == nil {
		return "no-location (" + sp.Ctxt.String() + ")"
	}
	pos := func(p base.Pos) string {
		line, col := f.CharLineCol(p)
		return strconv.Itoa(line) + ":" + strconv.Itoa(col)
	}
	return f.Name + ":" + pos(sp.Lo) + ": " + pos(sp.Hi) + " (" + sp.Ctxt.String() + ")"
}

// ParsedAttr renders a single builtin attribute as rustc's PrintAttribute
// does (the text after `#[attr = `); false if rustc does not parse it (or
// this emulation does not know it).
func ParsedAttr(a *syntax.Attribute) (func(p *syntax.Printer), bool) {
	m, ok := a.Meta()
	if !ok || len(m.Path.Segments) != 1 {
		return nil, false
	}
	name := m.Path.Segments[0].Ident.Name
	word := func(w string) func(p *syntax.Printer) {
		return func(p *syntax.Printer) { p.Word(w) }
	}
	if m.IsWord() {
		if w, ok := parsedWordAttrs()[name]; ok {
			return word(w), true
		}
	}
	switch name {
	case "inline":
		if m.IsWord() {
			return word("Inline(Hint)"), true
		}
		if l, ok := m.MetaItemList(); ok && len(l) == 1 && l[0].Item != nil && l[0].Item.IsWord() {
			switch {
			case l[0].Item.HasName("always"):
				return word("Inline(Always)"), true
			case l[0].Item.HasName("never"):
				return word("Inline(Never)"), true
			}
		}
	case "must_use":
		if m.IsWord() {
			return word("MustUse"), true
		}
		if v, ok := m.ValueStr(); ok {
			return word("MustUse {reason: " + strconv.Quote(v) + "}"), true
		}
	case "export_name", "link_section", "link_name":
		if v, ok := m.ValueStr(); ok {
			kind := map[string]string{"export_name": "ExportName", "link_section": "LinkSection", "link_name": "LinkName"}[name]
			return func(p *syntax.Printer) {
				p.Word(kind)
				p.Nbsp()
				p.Word("{")
				p.Word("name")
				p.Word(":")
				p.Nbsp()
				p.Word(strconv.Quote(v))
				p.Word("}")
			}, true
		}
	case "path":
		if v, ok := m.ValueStr(); ok {
			return word("Path(" + strconv.Quote(v) + ")"), true
		}
	case "lang":
		if v, ok := m.ValueStr(); ok {
			if li, ok := middle.LangItemFromName(v); ok {
				return word("Lang(" + li.String() + ")"), true
			}
		}
	case "macro_export":
		local := "false"
		if l, ok := m.MetaItemList(); ok {
			if len(l) != 1 || l[0].Item == nil || !l[0].Item.HasName("local_inner_macros") {
				return nil, false
			}
			local = "true"
		} else if !m.IsWord() {
			return nil, false
		}
		return func(p *syntax.Printer) {
			p.Word("MacroExport")
			p.Nbsp()
			p.Word("{")
			p.Word("local_inner_macros")
			p.Word(":")
			p.Nbsp()
			p.Word(local)
			p.Word("}")
		}, true
	case "feature":
		l, ok := m.MetaItemList()
		if !ok {
			return nil, false
		}
		var names []string
		for _, e := range l {
			if e.Item == nil || !e.Item.IsWord() {
				return nil, false
			}
			n, _ := e.Item.Name()
			names = append(names, n+"#0")
		}
		return func(p *syntax.Printer) {
			p.Word("Feature(")
			printAttrList(p, len(names), func(i int) { p.Word(names[i]) })
			p.Word(")")
		}, true
	case "link":
		// Only `#[link(name = "...")]`; kinds and modifiers print as written.
		l, ok := m.MetaItemList()
		if !ok || len(l) != 1 || l[0].Item == nil || !l[0].Item.HasName("name") {
			return nil, false
		}
		v, ok := l[0].Item.ValueStr()
		if !ok {
			return nil, false
		}
		return func(p *syntax.Printer) {
			p.Word("Link(")
			printAttrList(p, 1, func(int) {
				p.Word("LinkEntry")
				p.Nbsp()
				p.Word("{")
				p.Word("kind")
				p.Word(":")
				p.Nbsp()
				p.Word("Unspecified")
				p.WordSpace(",")
				p.Word("name")
				p.Word(":")
				p.Nbsp()
				p.Word(strconv.Quote(v))
				p.Word("}")
			})
			p.Word(")")
		}, true
	case "coverage":
		if l, ok := m.MetaItemList(); ok && len(l) == 1 && l[0].Item != nil && l[0].Item.IsWord() {
			switch {
			case l[0].Item.HasName("off"):
				return word("Coverage(Off)"), true
			case l[0].Item.HasName("on"):
				return word("Coverage(On)"), true
			}
		}
	case "repr":
		return parsedReprAttr(m)
	}
	return nil, false
}

// parsedWordAttrs are the word attributes rustc parses into a unit
// variant (built on first use).
var parsedWordAttrs = sync.OnceValue(func() map[string]string {
	return map[string]string{
		"cold":                      "Cold",
		"track_caller":              "TrackCaller",
		"no_mangle":                 "NoMangle",
		"automatically_derived":     "AutomaticallyDerived",
		"non_exhaustive":            "NonExhaustive",
		"no_core":                   "NoCore",
		"no_std":                    "NoStd",
		"no_main":                   "NoMain",
		"no_implicit_prelude":       "NoImplicitPrelude",
		"rustc_intrinsic":           "RustcIntrinsic",
		"rustc_paren_sugar":         "RustcParenSugar",
		"rustc_coherence_is_core":   "RustcCoherenceIsCore",
		"panic_handler":             "Lang(PanicImpl)",
		"rustc_std_internal_symbol": "RustcStdInternalSymbol",
		"rustc_allocator":           "RustcAllocator",
		"rustc_deallocator":         "RustcDeallocator",
		"rustc_reallocator":         "RustcReallocator",
		"rustc_allocator_zeroed":    "RustcAllocatorZeroed",
		"rustc_nounwind":            "RustcNounwind",
		"prelude_import":            "PreludeImport",
		"used":                      "Used {used_by: Default}",
		"naked":                     "Naked",
		"thread_local":              "ThreadLocal",
		"coroutine":                 "Coroutine",
	}
})

// printAttrList is PrintAttribute for slices.
func printAttrList(p *syntax.Printer, n int, elem func(i int)) {
	p.Word("[")
	for i := range n {
		if i > 0 {
			p.WordSpace(",")
		}
		elem(i)
	}
	p.Word("]")
}

// parsedLint is one lint of a lint attribute.
type parsedLint struct{ tool, name, level string }

// lintAttr splits `#[allow(a, tool::b)]` (and warn/deny/forbid/expect).
func lintAttr(a *syntax.Attribute) ([]parsedLint, bool) {
	m, ok := a.Meta()
	if !ok || len(m.Path.Segments) != 1 {
		return nil, false
	}
	name := m.Path.Segments[0].Ident.Name
	switch name {
	case "allow", "warn", "deny", "forbid", "expect":
	default:
		return nil, false
	}
	l, ok := m.MetaItemList()
	if !ok {
		return nil, false
	}
	level := strings.ToUpper(name[:1]) + name[1:]
	var lints []parsedLint
	for _, e := range l {
		if e.Item == nil || !e.Item.IsWord() {
			return nil, false
		}
		segs := e.Item.Path.Segments
		switch len(segs) {
		case 1:
			lints = append(lints, parsedLint{"", segs[0].Ident.Name, level})
		case 2:
			lints = append(lints, parsedLint{segs[0].Ident.Name, segs[1].Ident.Name, level})
		default:
			return nil, false
		}
	}
	return lints, true
}

func printLintCheck(p *syntax.Printer, lints []parsedLint) {
	p.Word("LintCheck(")
	printAttrList(p, len(lints), func(i int) {
		tool := "None"
		if lints[i].tool != "" {
			tool = "Some(" + strconv.Quote(lints[i].tool) + ")"
		}
		p.Word("LintCheck")
		p.Nbsp()
		p.Word("{")
		p.Word("lint_name")
		p.Word(":")
		p.Nbsp()
		p.Word("LintName { tool: " + tool + ", name: " + strconv.Quote(lints[i].name) + " }")
		p.WordSpace(",")
		p.Word("kind")
		p.Word(":")
		p.Nbsp()
		p.Word(lints[i].level)
		p.Word("}")
	})
	p.Word(")")
}

// docHiddenAttr reports whether a is `#[doc(hidden)]`.
func docHiddenAttr(a *syntax.Attribute) bool {
	m, ok := a.Meta()
	if !ok || !m.Path.Is("doc") {
		return false
	}
	l, ok := m.MetaItemList()
	return ok && len(l) == 1 && l[0].Item != nil && l[0].Item.IsWord() && l[0].Item.HasName("hidden")
}

// printDocAttr prints the Doc attribute of `#[doc(hidden)]` (whose
// `hidden` flag rustc's printer does not show).
func printDocAttr(p *syntax.Printer) {
	p.Word("Doc(")
	p.Word("DocAttribute")
	p.Nbsp()
	p.Word("{")
	for i, f := range []string{"aliases", "cfg", "auto_cfg", "auto_cfg_change", "test_attrs"} {
		if i > 0 {
			p.WordSpace(",")
		}
		p.Word(f)
		p.Word(":")
		p.Nbsp()
		p.Word("[]")
	}
	p.Word("}")
	p.Word(")")
}

func parsedReprAttr(m *syntax.MetaItem) (func(p *syntax.Printer), bool) {
	l, ok := m.MetaItemList()
	if !ok {
		return nil, false
	}
	var reprs []string
	for _, e := range l {
		if e.Item == nil {
			return nil, false
		}
		n, _ := e.Item.Name()
		if e.Item.IsWord() {
			switch n {
			case "C":
				reprs = append(reprs, "ReprC")
			case "Rust":
				reprs = append(reprs, "ReprRust")
			case "transparent":
				reprs = append(reprs, "ReprTransparent")
			case "simd":
				reprs = append(reprs, "ReprSimd")
			case "packed":
				reprs = append(reprs, "ReprPacked(Align(1 bytes))")
			case "i8", "i16", "i32", "i64", "i128", "isize":
				reprs = append(reprs, "ReprInt(SignedInt("+n+"))")
			case "u8", "u16", "u32", "u64", "u128", "usize":
				reprs = append(reprs, "ReprInt(UnsignedInt("+n+"))")
			default:
				return nil, false
			}
			continue
		}
		args, ok := e.Item.MetaItemList()
		if !ok || len(args) != 1 || args[0].Lit == nil || (n != "align" && n != "packed") {
			return nil, false
		}
		v := args[0].Lit.Symbol
		if n == "align" {
			reprs = append(reprs, "ReprAlign(Align("+v+" bytes))")
		} else {
			reprs = append(reprs, "ReprPacked(Align("+v+" bytes))")
		}
	}
	return func(p *syntax.Printer) {
		p.Word("Repr")
		p.Nbsp()
		p.Word("{")
		p.Word("reprs")
		p.Word(":")
		p.Nbsp()
		printAttrList(p, len(reprs), func(i int) { p.Word(reprs[i]) })
		p.Word("}")
	}, true
}

// targetFeatureAttr returns the features of `#[target_feature(enable =
// "a,b")]`.
func targetFeatureAttr(a *syntax.Attribute) ([]string, bool) {
	m, ok := a.Meta()
	if !ok || !m.Path.Is("target_feature") {
		return nil, false
	}
	l, ok := m.MetaItemList()
	if !ok {
		return nil, false
	}
	var out []string
	for _, e := range l {
		if e.Item == nil || !e.Item.HasName("enable") {
			return nil, false
		}
		v, ok := e.Item.ValueStr()
		if !ok {
			return nil, false
		}
		out = append(out, strings.Split(v, ",")...)
	}
	return out, true
}
