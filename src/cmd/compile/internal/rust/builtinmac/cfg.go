package builtinmac

import (
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// This file ports cfg.rs (`cfg!`) together with the parts of
// rustc_attr_parsing it relies on: parsing a cfg predicate into a CfgEntry
// (attributes/cfg.rs `parse_cfg_entry`) and evaluating it
// (`eval_config_entry`). They are exported for the expansion driver's
// cfg-stripping, which must agree with `cfg!` and `cfg_select!`.

// RustcRelease is the release of the rustc toolchain gorustc emulates
// (`rustc -vV`'s `release:` line), from which `cfg(version(..))` takes the
// current version.
const RustcRelease = "1.102.0-nightly"

// CurrentRustcVersion is the version `cfg(version("..."))` compares
// against for crate c (rustc's `RustcVersion::current_overridable`):
// RUSTC_OVERRIDE_VERSION_STRING from the crate's environment if it parses,
// otherwise the version of RustcRelease.
func CurrentRustcVersion(c *session.Crate) syntax.RustcVersion {
	if s, ok := c.Env["RUSTC_OVERRIDE_VERSION_STRING"]; ok {
		if v, ok := parseRustcVersionLoose(s); ok {
			return v
		}
	}
	v, ok := parseRustcVersionLoose(RustcRelease)
	if !ok {
		base.Bugf("unparsable RustcRelease %q", RustcRelease)
	}
	return v
}

// parseRustcVersionLoose is rustc's `RustcVersion::parse_str`: an optional
// patch, anything after the first `-` ignored.
func parseRustcVersionLoose(s string) (syntax.RustcVersion, bool) {
	s, _, _ = strings.Cut(s, "-")
	parts := strings.SplitN(s, ".", 3)
	if len(parts) < 2 {
		return syntax.RustcVersion{}, false
	}
	if len(parts) == 2 {
		parts = append(parts, "0")
	}
	return syntax.ParseRustcVersionStrict(strings.Join(parts, "."))
}

// expandCfg expands `cfg!(predicate)` to `true` or `false`.
func expandCfg(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	sp = cx.WithDefSiteCtxt(sp)
	p := cx.NewParser(ts)
	if p.AtEOF() {
		return nil, errorf(sp, "macro requires a cfg-pattern as an argument")
	}
	mi, err := p.ParseCfgMetaItemInner()
	if err != nil {
		return nil, err
	}
	cfg, err := ParseCfgEntry(&mi)
	if err != nil {
		return nil, err
	}
	p.Eat(syntax.TokComma)
	if !p.AtEOF() {
		return nil, errorf(sp, "expected 1 cfg-pattern")
	}
	return EagerExpr(cx.ExprBool(sp, EvalCfgEntry(cx.Host.Crate(), cfg))), nil
}

// ParseCfgEntry converts a cfg predicate written as a meta item (`unix`,
// `feature = "x"`, `all(..)`, `any(..)`, `not(..)`, `target(..)`,
// `version("1.2")`, `true`, `false`) into a CfgEntry (rustc's
// `parse_cfg_entry`).
func ParseCfgEntry(mi *syntax.MetaItemInner) (*syntax.CfgEntry, error) {
	if mi.Lit != nil {
		if mi.Lit.Kind.Kind == syntax.LvBool {
			return &syntax.CfgEntry{Kind: syntax.CfgBool, Bool: mi.Lit.Kind.Bool, Span: mi.Lit.Span}, nil
		}
		return nil, errorf(mi.Lit.Span, "expected identifier, found literal")
	}
	meta := mi.Item
	listSpan := base.Span{Lo: meta.Path.Span.Hi, Hi: meta.Span.Hi, Ctxt: meta.Span.Ctxt}
	if meta.Kind.Kind == syntax.MetaList {
		name, _ := meta.Name()
		list := meta.Kind.List
		switch name {
		case "not":
			if len(list) != 1 {
				return nil, errorf(listSpan, "expected a single argument here")
			}
			sub, err := ParseCfgEntry(&list[0])
			if err != nil {
				return nil, err
			}
			return &syntax.CfgEntry{Kind: syntax.CfgNot, Items: []*syntax.CfgEntry{sub}, Span: listSpan}, nil
		case "any", "all":
			e := &syntax.CfgEntry{Kind: syntax.CfgAll, Span: listSpan}
			if name == "any" {
				e.Kind = syntax.CfgAny
			}
			for i := range list {
				sub, err := ParseCfgEntry(&list[i])
				if err != nil {
					return nil, err
				}
				e.Items = append(e.Items, sub)
			}
			return e, nil
		case "target":
			e := &syntax.CfgEntry{Kind: syntax.CfgAll, Span: listSpan}
			for i := range list {
				sub := list[i].Item
				if sub == nil || sub.Kind.Kind != syntax.MetaNameValue {
					return nil, errorf(list[i].Span(), "expected a name-value pair")
				}
				n, ok := sub.Name()
				if !ok || syntax.IsPathSegmentKeyword(n) {
					return nil, errorf(sub.Path.Span, "expected identifier")
				}
				v, err := cfgNameValue("target_"+n, sub)
				if err != nil {
					return nil, err
				}
				e.Items = append(e.Items, v)
			}
			return e, nil
		case "version":
			if len(list) != 1 {
				return nil, errorf(listSpan, "expected single version literal")
			}
			lit := list[0].Lit
			if lit == nil {
				return nil, errorf(list[0].Span(), "expected a version literal")
			}
			s, ok := lit.Kind.AsStr()
			if !ok {
				return nil, errorf(lit.Span, "expected a version literal")
			}
			e := &syntax.CfgEntry{Kind: syntax.CfgVersion, Span: listSpan}
			if v, ok := parseVersion(s); ok {
				e.Version = &v
			}
			return e, nil
		}
		return nil, errorf(meta.Span, "expected one of `any`, `all`, `not`, `target`, `version`")
	}
	name, ok := meta.Name()
	if !ok || syntax.IsPathSegmentKeyword(name) {
		return nil, errorf(meta.Path.Span, "expected identifier")
	}
	return cfgNameValue(name, meta)
}

// cfgNameValue is rustc's `parse_name_value`.
func cfgNameValue(name string, meta *syntax.MetaItem) (*syntax.CfgEntry, error) {
	e := &syntax.CfgEntry{Kind: syntax.CfgNameValue, Name: name, Span: meta.Span}
	if meta.Kind.Kind == syntax.MetaNameValue {
		s, ok := meta.Kind.Lit.Kind.AsStr()
		if !ok {
			return nil, errorf(meta.Kind.Lit.Span, "expected a string literal")
		}
		e.Value, e.HasValue = s, true
	}
	return e, nil
}

// parseVersion is rustc's `parse_version`: `major.minor[.patch]` without a
// `-pre` suffix.
func parseVersion(s string) (syntax.RustcVersion, bool) {
	if strings.Contains(s, "-") {
		return syntax.RustcVersion{}, false
	}
	return parseRustcVersionLoose(s)
}

// EvalCfgEntry evaluates a cfg predicate for crate c (rustc's
// `eval_config_entry(..).as_bool()`).
func EvalCfgEntry(c *session.Crate, e *syntax.CfgEntry) bool {
	switch e.Kind {
	case syntax.CfgAll:
		for _, s := range e.Items {
			if !EvalCfgEntry(c, s) {
				return false
			}
		}
		return true
	case syntax.CfgAny:
		for _, s := range e.Items {
			if EvalCfgEntry(c, s) {
				return true
			}
		}
		return false
	case syntax.CfgNot:
		return !EvalCfgEntry(c, e.Items[0])
	case syntax.CfgBool:
		return e.Bool
	case syntax.CfgNameValue:
		if e.HasValue {
			return c.Cfg.HasKeyValue(e.Name, e.Value)
		}
		return c.Cfg.HasName(e.Name)
	case syntax.CfgVersion:
		if e.Version == nil {
			return false
		}
		v, m := CurrentRustcVersion(c), *e.Version
		if v.Major != m.Major {
			return v.Major > m.Major
		}
		if v.Minor != m.Minor {
			return v.Minor > m.Minor
		}
		return v.Patch >= m.Patch
	}
	base.Bugf("EvalCfgEntry: kind %d", e.Kind)
	return false
}

// configureAttrs decides whether a node with attributes attrs is kept by
// cfg-stripping (rustc's `StripUnconfigured::configure` on a node without
// inner structure, as for asm! arguments): every `#[cfg_attr]` is expanded,
// then every resulting `#[cfg]` must hold.
func (cx *ExtCtxt) configureAttrs(attrs []*syntax.Attribute) (bool, error) {
	for _, a := range attrs {
		keep, err := cx.attrKeeps(a)
		if err != nil || !keep {
			return false, err
		}
	}
	return true, nil
}

// attrKeeps evaluates the cfg attributes a expands to.
func (cx *ExtCtxt) attrKeeps(a *syntax.Attribute) (bool, error) {
	if a.Kind != syntax.AttrNormal {
		return true, nil
	}
	item := &a.Normal.Item
	switch {
	case item.Path.Is("cfg"):
		args := &item.Args
		if args.Kind != syntax.AttrArgsDelimited || args.Delim.Delim.Kind != syntax.DelimParen {
			return false, errorf(a.Span, "malformed `cfg` attribute input")
		}
		// Like rustc's `parse_cfg`, a `$e:expr` metavariable is reparsed as
		// a meta item (AllowExprMetavar::Yes).
		p := cx.NewParser(args.Delim.Tokens)
		mi, err := p.ParseCfgMetaItemInner()
		if err != nil {
			return false, err
		}
		p.Eat(syntax.TokComma)
		if !p.AtEOF() {
			return false, errorf(a.Span, "malformed `cfg` attribute input")
		}
		e, err := ParseCfgEntry(&mi)
		if err != nil {
			return false, err
		}
		return EvalCfgEntry(cx.Host.Crate(), e), nil
	case item.Path.Is("cfg_attr"):
		pred, attrItems, err := cx.ParseCfgAttr(a)
		if err != nil {
			return false, err
		}
		if !EvalCfgEntry(cx.Host.Crate(), pred) {
			return true, nil
		}
		for i := range attrItems {
			ai := &attrItems[i]
			expanded := syntax.MkAttrFromItem(cx.attrIds(), *ai, syntax.TokenStream{}, a.Style, ai.Span)
			keep, err := cx.attrKeeps(expanded)
			if err != nil || !keep {
				return false, err
			}
		}
	}
	return true, nil
}

// ParseCfgAttr parses `#[cfg_attr(predicate, attr, ...)]` into its
// predicate and the attribute items it expands to when the predicate holds
// (rustc's `parse_cfg_attr`).
func (cx *ExtCtxt) ParseCfgAttr(a *syntax.Attribute) (*syntax.CfgEntry, []syntax.AttrItem, error) {
	args := &a.Normal.Item.Args
	if args.Kind != syntax.AttrArgsDelimited || args.Delim.Delim.Kind != syntax.DelimParen {
		return nil, nil, errorf(a.Span, "malformed `cfg_attr` attribute input")
	}
	p := cx.NewParser(args.Delim.Tokens)
	mi, err := p.ParseCfgMetaItemInner()
	if err != nil {
		return nil, nil, err
	}
	pred, err := ParseCfgEntry(&mi)
	if err != nil {
		return nil, nil, err
	}
	if err := p.Expect(syntax.TokComma); err != nil {
		return nil, nil, err
	}
	var items []syntax.AttrItem
	for !p.AtEOF() {
		ai, err := p.ParseAttrItem()
		if err != nil {
			return nil, nil, err
		}
		items = append(items, ai)
		if !p.Eat(syntax.TokComma) {
			break
		}
	}
	if !p.AtEOF() {
		return nil, nil, p.Unexpected()
	}
	return pred, items, nil
}
