package expand

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// This file ports config.rs (StripUnconfigured: `#[cfg]` and `#[cfg_attr]`
// processing, crate features, pre-configuration of crate attributes) and
// the cfg/cfg_attr attribute parsers of rustc_attr_parsing it relies on.
// Predicates are parsed and evaluated by builtinmac.ParseCfgEntry and
// builtinmac.EvalCfgEntry, which `cfg!` and `cfg_select!` share.

// stripUnconfigured is rustc's StripUnconfigured: the cfg configuration of
// one crate. Token configuration (`config_tokens`) is done by cfgeval.go.
type stripUnconfigured struct {
	krate    *session.Crate
	attrIDs  *syntax.AttrIdGenerator
	sessPars *syntax.ParseSess
}

// isCfg reports whether a is `#[cfg(..)]`.
func isCfg(a *syntax.Attribute) bool { return a.Kind == syntax.AttrNormal && a.HasName("cfg") }

// isCfgAttr reports whether a is `#[cfg_attr(..)]`.
func isCfgAttr(a *syntax.Attribute) bool { return a.Kind == syntax.AttrNormal && a.HasName("cfg_attr") }

// parseCfg parses the predicate of a `#[cfg(pred)]` attribute (rustc's
// `parse_cfg` attribute parser, AllowExprMetavar::Yes: the predicate may
// come from a `$e:expr` metavariable).
func (s *stripUnconfigured) parseCfg(a *syntax.Attribute) (*syntax.CfgEntry, error) {
	args := &a.Normal.Item.Args
	if args.Kind != syntax.AttrArgsDelimited || args.Delim.Delim.Kind != syntax.DelimParen || args.Delim.Tokens.IsEmpty() {
		return nil, errorf(a.Span, "malformed `cfg` attribute input")
	}
	p := syntax.NewParser(s.sessPars, args.Delim.Tokens)
	mi, err := p.ParseCfgMetaItemInner()
	if err != nil {
		return nil, err
	}
	p.Eat(syntax.TokComma)
	if !p.AtEOF() {
		return nil, errorf(a.Span, "malformed `cfg` attribute input: expected a single predicate")
	}
	return builtinmac.ParseCfgEntry(&mi)
}

// cfgTrue evaluates a `#[cfg]` attribute (rustc's `cfg_true`); the parsed
// predicate is returned for the trace attribute.
func (s *stripUnconfigured) cfgTrue(a *syntax.Attribute) (bool, *syntax.CfgEntry, error) {
	e, err := s.parseCfg(a)
	if err != nil {
		return false, nil, err
	}
	return builtinmac.EvalCfgEntry(s.krate, e), e, nil
}

// inCfg reports whether a node with attributes attrs is kept: every
// `#[cfg]` among them holds (rustc's `in_cfg`).
func (s *stripUnconfigured) inCfg(attrs []*syntax.Attribute) (bool, error) {
	for _, a := range attrs {
		if !isCfg(a) {
			continue
		}
		ok, _, err := s.cfgTrue(a)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// processCfgAttrs expands every `#[cfg_attr]` in attrs recursively (rustc's
// `process_cfg_attrs`). It returns attrs itself when there is none.
func (s *stripUnconfigured) processCfgAttrs(attrs []*syntax.Attribute) ([]*syntax.Attribute, error) {
	i := 0
	for i < len(attrs) && !isCfgAttr(attrs[i]) {
		i++
	}
	if i == len(attrs) {
		return attrs, nil
	}
	out := append(make([]*syntax.Attribute, 0, len(attrs)+1), attrs[:i]...)
	for _, a := range attrs[i:] {
		var err error
		out, err = s.processCfgAttr(a, out)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// processCfgAttr appends the attributes a expands to (rustc's
// `process_cfg_attr`).
func (s *stripUnconfigured) processCfgAttr(a *syntax.Attribute, out []*syntax.Attribute) ([]*syntax.Attribute, error) {
	if !isCfgAttr(a) {
		return append(out, a), nil
	}
	return s.expandCfgAttr(a, true, out)
}

// toSynthetic is rustc's `convert_normal_to_synthetic`: the trace left in
// place of an expanded `cfg` / `cfg_attr`.
func toSynthetic(a *syntax.Attribute, kind syntax.SyntheticAttrKind, e *syntax.CfgEntry) *syntax.Attribute {
	return &syntax.Attribute{Kind: syntax.AttrSynthetic, Synthetic: &syntax.SyntheticAttr{Kind: kind, Entry: *e},
		ID: a.ID, Style: a.Style, Span: a.Span}
}

// cfgAttrItem is one attribute of a `cfg_attr` list with its tokens and
// span.
type cfgAttrItem struct {
	item   syntax.AttrItem
	tokens syntax.TokenStream
	span   base.Span
}

// splitTopLevelCommas splits ts at its top-level commas.
func splitTopLevelCommas(ts syntax.TokenStream) []syntax.TokenStream {
	var out []syntax.TokenStream
	start := 0
	for i := range ts.Len() {
		tt := ts.Get(i)
		if tt.Group == nil && tt.Token.Kind == syntax.TokComma {
			out = append(out, ts.Slice(start, i))
			start = i + 1
		}
	}
	return append(out, ts.Slice(start, ts.Len()))
}

// parseCfgAttr parses `#[cfg_attr(pred, attr, ...)]` (rustc_attr_parsing's
// `parse_cfg_attr`).
func (s *stripUnconfigured) parseCfgAttr(a *syntax.Attribute) (*syntax.CfgEntry, []cfgAttrItem, error) {
	args := &a.Normal.Item.Args
	if args.Kind != syntax.AttrArgsDelimited || args.Delim.Tokens.IsEmpty() {
		return nil, nil, errorf(a.Span, "malformed `cfg_attr` attribute input")
	}
	parts := splitTopLevelCommas(args.Delim.Tokens)
	if len(parts) < 2 {
		return nil, nil, errorf(a.Span, "malformed `cfg_attr` attribute input: expected `,`")
	}
	p := syntax.NewParser(s.sessPars, parts[0])
	mi, err := p.ParseCfgMetaItemInner()
	if err != nil {
		return nil, nil, err
	}
	if !p.AtEOF() {
		return nil, nil, p.Unexpected()
	}
	pred, err := builtinmac.ParseCfgEntry(&mi)
	if err != nil {
		return nil, nil, err
	}
	items := parts[1:]
	if n := len(items); items[n-1].IsEmpty() {
		items = items[:n-1]
	}
	out := make([]cfgAttrItem, 0, len(items))
	for _, ts := range items {
		if ts.IsEmpty() {
			return nil, nil, errorf(a.Span, "malformed `cfg_attr` attribute input: expected attribute")
		}
		p := syntax.NewParser(s.sessPars, ts)
		ai, err := p.ParseAttrItem()
		if err != nil {
			return nil, nil, err
		}
		if !p.AtEOF() {
			return nil, nil, p.Unexpected()
		}
		out = append(out, cfgAttrItem{item: ai, tokens: ts, span: ts.Get(0).Span().To(ts.Get(ts.Len() - 1).Span())})
	}
	return pred, out, nil
}

// expandCfgAttr appends the expansion of one `#[cfg_attr]` attribute: its
// trace and, when the predicate holds, the listed attributes, themselves
// expanded when recursive (rustc's `expand_cfg_attr`).
func (s *stripUnconfigured) expandCfgAttr(a *syntax.Attribute, recursive bool, out []*syntax.Attribute) ([]*syntax.Attribute, error) {
	pred, items, err := s.parseCfgAttr(a)
	if err != nil {
		return nil, err
	}
	out = append(out, toSynthetic(a, syntax.SyntheticCfgAttrTrace, pred))
	if !builtinmac.EvalCfgEntry(s.krate, pred) {
		return out, nil
	}
	for i := range items {
		na := s.expandCfgAttrItem(a, &items[i])
		if recursive {
			out, err = s.processCfgAttr(na, out)
			if err != nil {
				return nil, err
			}
		} else {
			out = append(out, na)
		}
	}
	return out, nil
}

// expandCfgAttrItem converts `#[cfg_attr(pred, attr)]` into `#[attr]`,
// reusing the `#`, `!` and bracket tokens of the cfg_attr (rustc's
// `expand_cfg_attr_item`).
func (s *stripUnconfigured) expandCfgAttrItem(cfgAttr *syntax.Attribute, it *cfgAttrItem) *syntax.Attribute {
	orig := cfgAttr.Normal.Tokens
	var trees []syntax.TokenTree
	var bracket *syntax.Delimited
	idx := 0
	if orig.Len() > 0 && orig.Get(0).Group == nil && orig.Get(0).Token.Kind == syntax.TokPound {
		pound := orig.Get(0).Token
		idx = 1
		if cfgAttr.Style == syntax.AttrInner {
			bang := orig.Get(1).Token
			idx = 2
			trees = append(trees, syntax.TokenJoint(pound), syntax.TokenJointHidden(bang))
		} else {
			trees = append(trees, syntax.TokenJointHidden(pound))
		}
		if idx < orig.Len() {
			bracket = orig.Get(idx).Group
		}
	} else {
		sp := cfgAttr.Span
		trees = append(trees, syntax.TokenJointHidden(syntax.NewToken(syntax.TokPound, sp)))
		if cfgAttr.Style == syntax.AttrInner {
			trees[0].Spacing = syntax.SpacingJoint
			trees = append(trees, syntax.TokenJointHidden(syntax.NewToken(syntax.TokBang, sp)))
		}
	}
	if bracket == nil {
		sp := cfgAttr.Span
		bracket = &syntax.Delimited{DSpan: syntax.DelimSpanFromSingle(sp), Delim: syntax.Bracket}
	}
	trees = append(trees, syntax.NewDelimitedTree(bracket.DSpan, bracket.Spacing, syntax.Bracket, it.tokens))
	return syntax.MkAttrFromItem(s.attrIDs, it.item, syntax.NewTokenStream(trees), cfgAttr.Style, it.span)
}

// configureAttrs is the attribute part of rustc's `StripUnconfigured::
// configure`: cfg_attrs are expanded and the node is kept iff every cfg
// holds. It returns the new attributes and whether the node is kept.
func (s *stripUnconfigured) configureAttrs(attrs []*syntax.Attribute) ([]*syntax.Attribute, bool, error) {
	attrs, err := s.processCfgAttrs(attrs)
	if err != nil {
		return nil, false, err
	}
	keep, err := s.inCfg(attrs)
	return attrs, keep, err
}

// PreConfigureAttrs is rustc's `pre_configure_attrs`: the crate attributes
// with `#[cfg_attr]` expanded, up to (excluding) the first `#![cfg]` that
// does not hold. Crate-level settings (features, `no_std`,
// `recursion_limit`, ...) are read from them.
func PreConfigureAttrs(sess *syntax.ParseSess, krate *session.Crate, attrs []*syntax.Attribute) ([]*syntax.Attribute, error) {
	s := &stripUnconfigured{krate: krate, attrIDs: sess.AttrIds, sessPars: sess}
	var expanded []*syntax.Attribute
	for _, a := range attrs {
		var err error
		expanded, err = s.processCfgAttr(a, expanded)
		if err != nil {
			return nil, err
		}
	}
	for i, a := range expanded {
		if !isCfg(a) {
			continue
		}
		// rustc evaluates with ShouldEmit::Nothing: an unparsable cfg
		// counts as true.
		ok, _, err := s.cfgTrue(a)
		if err == nil && !ok {
			return expanded[:i], nil
		}
	}
	return expanded, nil
}

// Features are the features a crate enables with `#![feature(...)]`
// (rustc's Features: lang and lib features are not distinguished).
type Features struct {
	enabled map[string]base.Span
	order   []string
}

// Enabled reports whether feature name is enabled.
func (f *Features) Enabled(name string) bool {
	_, ok := f.enabled[name]
	return ok
}

// List returns the enabled features in declaration order.
func (f *Features) List() []string { return f.order }

// CollectFeatures is rustc's `config::features`: the features enabled by
// the `#![feature]` attributes among the (pre-configured) crate
// attributes. Removed features are an error.
func CollectFeatures(attrs []*syntax.Attribute) (*Features, error) {
	f := &Features{enabled: make(map[string]base.Span)}
	for _, a := range attrs {
		if a.Kind != syntax.AttrNormal || !a.HasName("feature") {
			continue
		}
		list, ok := a.MetaItemList()
		if !ok {
			return nil, errorf(a.Span, "malformed `feature` attribute input")
		}
		for i := range list {
			mi := list[i].Item
			if mi == nil || mi.Kind.Kind != syntax.MetaWord {
				return nil, errorf(list[i].Span(), "malformed `feature` attribute input")
			}
			name, ok := mi.Name()
			if !ok {
				return nil, errorf(mi.Span, "malformed `feature` attribute input")
			}
			if _, dup := f.enabled[name]; !dup {
				f.order = append(f.order, name)
			}
			f.enabled[name] = mi.Span
		}
	}
	return f, nil
}
