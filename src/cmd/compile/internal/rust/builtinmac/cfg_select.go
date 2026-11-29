package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports cfg_select.rs and the branch parsing of rustc_attr_parsing
// (`parse_cfg_select`). Branches that are not selected are not parsed: they
// are only checked for diagnostics by rustc.

// cfgSelectBranch is one `predicate => { tokens }` branch.
type cfgSelectBranch struct {
	cfg    *syntax.CfgEntry // nil for `_`
	tokens syntax.TokenStream
	span   base.Span
}

// expandCfgSelect expands `cfg_select! { pred => { .. } _ => { .. } }` to
// the tokens of the first branch whose predicate holds (or of the first
// wildcard), parsed in the invocation's position.
func expandCfgSelect(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	branches, err := parseCfgSelect(cx.NewParser(ts))
	if err != nil {
		return nil, err
	}
	c := cx.Host.Crate()
	for _, b := range branches {
		var entry *syntax.CfgEntry
		if b.cfg == nil {
			entry = &syntax.CfgEntry{Kind: syntax.CfgBool, Bool: true, Span: b.span}
		} else if EvalCfgEntry(c, b.cfg) {
			entry = b.cfg
		} else {
			continue
		}
		return &cfgSelectResult{cx: cx, siteSpan: sp, tokens: b.tokens, span: b.span, entry: entry}, nil
	}
	return nil, errorf(sp, "none of the predicates in this `cfg_select` evaluated to true")
}

// parseCfgSelect parses the branches in order. Branches after the first
// wildcard are unreachable; they are parsed but never selected.
func parseCfgSelect(p *syntax.Parser) ([]cfgSelectBranch, error) {
	var branches []cfgSelectBranch
	sawWildcard := false
	for !p.AtEOF() {
		if p.Check(syntax.TokPound) {
			return nil, errorf(p.Token().Span, "attributes are not allowed on `cfg_select` branches")
		}
		var b cfgSelectBranch
		var lo base.Span
		if p.EatKeyword(syntax.KwUnderscore) {
			lo = p.PrevSpan()
		} else {
			mi, err := p.ParseCfgMetaItemInner()
			if err != nil {
				return nil, err
			}
			lo = mi.Span()
			if b.cfg, err = ParseCfgEntry(&mi); err != nil {
				return nil, err
			}
		}
		if err := p.Expect(syntax.TokFatArrow); err != nil {
			return nil, err
		}
		tts, err := p.ParseCfgSelectBranchRHS()
		if err != nil {
			return nil, err
		}
		b.tokens = tts
		b.span = lo.To(p.Token().Span)
		if !sawWildcard {
			branches = append(branches, b)
		}
		if b.cfg == nil {
			sawWildcard = true
		}
	}
	return branches, nil
}

// cfgSelectResult parses the selected branch in the invocation's position;
// selected items get a `cfg_attr_trace` attribute recording the predicate.
type cfgSelectResult struct {
	cx       *ExtCtxt
	siteSpan base.Span
	tokens   syntax.TokenStream
	span     base.Span
	entry    *syntax.CfgEntry
}

// Make implements MacResult.
func (r *cfgSelectResult) Make(k AstFragmentKind) (AstFragment, bool, error) {
	switch k {
	case FragOptExpr, FragExpr, FragMethodReceiverExpr, FragStmts, FragItems, FragImplItems,
		FragTraitImplItems, FragTraitItems, FragForeignItems, FragTy, FragPat:
	default:
		return AstFragment{}, false, nil
	}
	f, err := r.cx.Host.ParseAstFragment(r.tokens, k, r.siteSpan, r.span)
	if err != nil {
		return AstFragment{}, false, err
	}
	if k == FragItems {
		for _, it := range f.Items {
			it.Attrs = append(it.Attrs, &syntax.Attribute{
				Kind:      syntax.AttrSynthetic,
				Synthetic: &syntax.SyntheticAttr{Kind: syntax.SyntheticCfgAttrTrace, Entry: *r.entry},
				ID:        r.cx.attrIds().MkAttrId(),
				Style:     syntax.AttrOuter,
				Span:      r.entry.Span,
			})
		}
	}
	return f, true, nil
}
