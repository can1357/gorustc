package expand

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/syntax"
)

// This file ports `Annotatable::to_tokens` / `TokenStream::from_ast`, the
// fake token streams of rustc_parse used when a node has no tokens, and
// rustc_builtin_macros' cfg_eval.rs together with the token configuration
// of StripUnconfigured (`config_tokens`).
//
// AST nodes carry in Tokens the contiguous token trees they were parsed
// from, outer attributes included; slices of one parse share storage, so a
// child's Tokens can be located inside its parent's by the address of its
// first tree. Configuring the tokens of a node replaces, inside its trees,
// the trees of every removed child by nothing and the trees of every
// expanded `cfg_attr` by the attributes it expands to, which is what
// rustc's AttrsTarget-based `to_configured_token_stream` produces.

// annotatableTokens is rustc's `Annotatable::to_tokens`: the node's current
// outer attributes, its target tokens, and its current inner attributes.
func (cx *ExtCtxt) annotatableTokens(a *Annotatable) syntax.TokenStream {
	switch a.Kind {
	case builtinmac.AnnItem:
		if a.Item.Tokens.IsEmpty() {
			return cx.fakeTokens(syntax.ItemToStringOpts(a.Item, cx.printOpts()), a.Item.Span)
		}
		return cx.tokensFromAst(a.Item.Attrs, a.Item.Tokens)
	case builtinmac.AnnAssocItem:
		if a.AssocItem.Tokens.IsEmpty() {
			return cx.fakeTokens(syntax.AssocItemToStringOpts(a.AssocItem, cx.printOpts()), a.AssocItem.Span)
		}
		return cx.tokensFromAst(a.AssocItem.Attrs, a.AssocItem.Tokens)
	case builtinmac.AnnForeignItem:
		if a.ForeignItem.Tokens.IsEmpty() {
			return cx.fakeTokens(syntax.ForeignItemToStringOpts(a.ForeignItem, cx.printOpts()), a.ForeignItem.Span)
		}
		return cx.tokensFromAst(a.ForeignItem.Attrs, a.ForeignItem.Tokens)
	case builtinmac.AnnStmt:
		s := a.Stmt
		if _, ok := s.Kind.(*syntax.StmtEmpty); ok {
			return syntax.TokenStream{}
		}
		if si, ok := s.Kind.(*syntax.StmtItem); ok {
			return cx.annotatableTokens(&Annotatable{Kind: builtinmac.AnnItem, Item: si.Item})
		}
		if s.Tokens.IsEmpty() {
			return cx.fakeTokens(syntax.StmtToStringOpts(s, cx.printOpts()), s.Span)
		}
		return cx.tokensFromAst(*stmtAttrs(s), s.Tokens)
	case builtinmac.AnnExpr:
		if a.Expr.Tokens.IsEmpty() {
			return cx.fakeTokens(syntax.ExprToStringOpts(a.Expr, cx.printOpts()), a.Expr.Span)
		}
		return cx.tokensFromAst(a.Expr.Attrs, a.Expr.Tokens)
	case builtinmac.AnnCrate:
		return cx.fakeTokens(syntax.CrateToStringForMacrosOpts(a.Crate, cx.printOpts()), a.Crate.Spans.InnerSpan)
	}
	var tokens syntax.TokenStream
	attrs := *annotatableAttrs(a)
	switch a.Kind {
	case builtinmac.AnnArm:
		tokens = a.Arm.Tokens
	case builtinmac.AnnExprField:
		tokens = a.ExprField.Tokens
	case builtinmac.AnnPatField:
		tokens = a.PatField.Tokens
	case builtinmac.AnnGenericParam:
		tokens = a.GenericParam.Tokens
	case builtinmac.AnnParam:
		tokens = a.Param.Tokens
	case builtinmac.AnnFieldDef:
		tokens = a.FieldDef.Tokens
	case builtinmac.AnnVariant:
		tokens = a.Variant.Tokens
	case builtinmac.AnnWherePredicate:
		tokens = a.WherePredicate.Tokens
	}
	if tokens.IsEmpty() {
		base.Unsupportedf(a.Span(), "token stream of a synthesized %s node", nodeKindName(a))
	}
	return cx.tokensFromAst(attrs, tokens)
}

func nodeKindName(a *Annotatable) string {
	return [...]string{"item", "associated item", "foreign item", "statement", "expression", "match arm",
		"field expression", "field pattern", "generic parameter", "parameter", "field", "variant",
		"where predicate", "crate"}[a.Kind]
}

// printOpts are the AST printer options of fake token streams: editions
// and `$crate` names as the resolver resolved them.
func (cx *ExtCtxt) printOpts() syntax.NodePrintOptions {
	return syntax.NodePrintOptions{EditionOf: cx.editionOf, DollarCrateName: cx.Resolver.DollarCrateName}
}

// attrTargetTokens returns the tokens an attribute macro receives for its
// annotated node (the token choice of rustc's `expand_invoc`).
func (cx *ExtCtxt) attrTargetTokens(attr *syntax.Attribute, item *Annotatable) syntax.TokenStream {
	if item.Kind == builtinmac.AnnItem {
		it := item.Item
		if m, ok := it.Kind.(*syntax.ItemMod); ok && attr.Style == syntax.AttrInner && !(m.Loaded && m.Inline) {
			base.Unsupportedf(attr.Span, "inner attribute macro on an out-of-line module")
		}
		if f, ok := it.Kind.(*syntax.Fn); ok && f.EiiImpl != nil {
			return cx.fakeTokens(syntax.ItemToStringOpts(it, cx.printOpts()), it.Span)
		}
	}
	return cx.annotatableTokens(item)
}

// fakeTokens is rustc's `fake_token_stream_for_*`: pretty-printed source
// lexed with every token given span sp.
func (cx *ExtCtxt) fakeTokens(src string, sp base.Span) syntax.TokenStream {
	ts, err := syntax.Lex(src, 0, syntax.LexOptions{Edition: cx.krate.Edition, Strip: syntax.StripNothing,
		OverrideSpan: sp, HasOverride: true})
	if err != nil {
		base.Bugf("relexing pretty-printed source failed: %v\n%s", err, src)
	}
	return ts
}

// attrTrees returns the token trees of an attribute as rustc's
// `Attribute::token_trees` does.
func (cx *ExtCtxt) attrTrees(a *syntax.Attribute) []syntax.TokenTree {
	switch {
	case a.Kind == syntax.AttrGenerated:
		return cx.fakeTokens(a.Generated.Descr(), a.Span).Trees()
	case a.Kind == syntax.AttrNormal && a.Normal.Tokens.IsEmpty():
		// Attributes synthesized without tokens (rustc's mk_attr builds
		// them): print and relex.
		return cx.fakeTokens(syntax.AttributeToString(a, cx.editionOf), a.Span).Trees()
	}
	return a.AttrTokens().Trees()
}

// isOuterAttrAt reports the number of trees of an outer attribute starting
// at trees[i] (0 if none starts there).
func outerAttrLen(trees []syntax.TokenTree, i int) int {
	t := &trees[i]
	if t.Group == nil {
		switch t.Token.Kind {
		case syntax.TokDocComment:
			if _, style, _ := t.Token.DocComment(); style == syntax.AttrOuter {
				return 1
			}
		case syntax.TokPound:
			if i+1 < len(trees) && trees[i+1].Group != nil && trees[i+1].Group.Delim.Kind == syntax.DelimBracket {
				return 2
			}
		}
	}
	return 0
}

// innerAttrLen reports the number of trees of an inner attribute starting
// at trees[i] (0 if none starts there).
func innerAttrLen(trees []syntax.TokenTree, i int) int {
	t := &trees[i]
	if t.Group == nil {
		switch t.Token.Kind {
		case syntax.TokDocComment:
			if _, style, _ := t.Token.DocComment(); style == syntax.AttrInner {
				return 1
			}
		case syntax.TokPound:
			if i+2 < len(trees) && trees[i+1].Group == nil && trees[i+1].Token.Kind == syntax.TokBang &&
				trees[i+2].Group != nil && trees[i+2].Group.Delim.Kind == syntax.DelimBracket {
				return 3
			}
		}
	}
	return 0
}

// tokensFromAst is rustc's `TokenStream::from_ast`: outer attributes from
// attrs, the node's own tokens without the attributes it was parsed with,
// and the inner attributes from attrs inserted at the start of the
// rightmost outermost braced group.
func (cx *ExtCtxt) tokensFromAst(attrs []*syntax.Attribute, tokens syntax.TokenStream) syntax.TokenStream {
	trees := tokens.Trees()
	start := 0
	for start < len(trees) {
		n := outerAttrLen(trees, start)
		if n == 0 {
			break
		}
		start += n
	}
	target := trees[start:]
	var out []syntax.TokenTree
	var inner []*syntax.Attribute
	for _, a := range attrs {
		if a.Style == syntax.AttrOuter {
			out = append(out, cx.attrTrees(a)...)
		} else {
			inner = append(inner, a)
		}
	}
	if len(out) == 0 && start == 0 && len(inner) == 0 && !hasInnerAttrs(target) {
		return tokens
	}
	n := len(out)
	out = append(out, target...)
	cx.replaceInnerAttrs(out[n:], inner)
	return syntax.NewTokenStream(out)
}

// hasInnerAttrs reports whether the rightmost outermost braced group of
// trees starts with inner attributes.
func hasInnerAttrs(trees []syntax.TokenTree) bool {
	g := rightmostBrace(trees)
	return g != nil && g.Group.Stream.Len() > 0 && innerAttrLen(g.Group.Stream.Trees(), 0) > 0
}

// rightmostBrace finds the rightmost outermost braced group, looking
// inside invisible groups (rustc's `insert_inner_attrs` search).
func rightmostBrace(trees []syntax.TokenTree) *syntax.TokenTree {
	for i := len(trees) - 1; i >= 0; i-- {
		t := &trees[i]
		if t.Group == nil {
			continue
		}
		switch t.Group.Delim.Kind {
		case syntax.DelimBrace:
			return t
		case syntax.DelimInvisible:
			if g := rightmostBrace(t.Group.Stream.Trees()); g != nil {
				return g
			}
		}
	}
	return nil
}

// replaceInnerAttrs replaces the leading inner attributes of the rightmost
// outermost braced group of trees (which the caller owns) by inner.
func (cx *ExtCtxt) replaceInnerAttrs(trees []syntax.TokenTree, inner []*syntax.Attribute) {
	for i := len(trees) - 1; i >= 0; i-- {
		t := &trees[i]
		if t.Group == nil {
			continue
		}
		switch t.Group.Delim.Kind {
		case syntax.DelimBrace:
			body := t.Group.Stream.Trees()
			skip := 0
			for skip < len(body) {
				n := innerAttrLen(body, skip)
				if n == 0 {
					break
				}
				skip += n
			}
			if skip == 0 && len(inner) == 0 {
				return
			}
			var nb []syntax.TokenTree
			for _, a := range inner {
				nb = append(nb, cx.attrTrees(a)...)
			}
			nb = append(nb, body[skip:]...)
			g := *t.Group
			g.Stream = syntax.NewTokenStream(nb)
			t.Group = &g
			return
		case syntax.DelimInvisible:
			if rightmostBrace(t.Group.Stream.Trees()) != nil {
				sub := append([]syntax.TokenTree(nil), t.Group.Stream.Trees()...)
				cx.replaceInnerAttrs(sub, inner)
				g := *t.Group
				g.Stream = syntax.NewTokenStream(sub)
				t.Group = &g
				return
			}
		}
	}
}

// cfgFinder reports whether a node contains a `cfg` or `cfg_attr`
// attribute (rustc's `has_cfg_or_cfg_attr`).
type cfgFinder struct {
	syntax.DefaultVisitor
	found bool
}

func (f *cfgFinder) VisitAttribute(_ syntax.Visitor, a *syntax.Attribute) {
	if isCfg(a) || isCfgAttr(a) {
		f.found = true
	}
}

func hasCfgOrCfgAttr(a *Annotatable) bool {
	f := &cfgFinder{}
	switch a.Kind {
	case builtinmac.AnnItem:
		f.VisitItem(f, a.Item)
	case builtinmac.AnnAssocItem:
		f.VisitAssocItem(f, a.AssocItem, a.AssocCtxt)
	case builtinmac.AnnForeignItem:
		f.VisitForeignItem(f, a.ForeignItem)
	case builtinmac.AnnStmt:
		f.VisitStmt(f, a.Stmt)
	case builtinmac.AnnExpr:
		f.VisitExpr(f, a.Expr)
	default:
		base.Bugf("cfg_eval of %s", nodeKindName(a))
	}
	return f.found
}

// cfgEval is rustc's `cfg_eval`: a copy of a in which every `cfg` and
// `cfg_attr` is evaluated, in the AST and in the tokens.
func (cx *ExtCtxt) cfgEval(a Annotatable) Annotatable {
	if !hasCfgOrCfgAttr(&a) {
		return a
	}
	toks := cx.annotatableTokens(&a)
	p := syntax.NewParser(cx.Sess, toks)
	ev := &cfgEvalVisitor{cx: cx, edits: make(map[*syntax.TokenTree]tokenEdit)}
	switch a.Kind {
	case builtinmac.AnnItem:
		it, err := p.ParseItem()
		checkErr(err)
		if it == nil {
			return a
		}
		if r := ev.FlatMapItem(ev, it, nil); len(r) == 1 {
			return builtinmac.ItemAnnotatable(r[0])
		}
	case builtinmac.AnnAssocItem:
		its, err := p.ParseTraitItemsToEOF()
		checkErr(err)
		if len(its) != 1 {
			return a
		}
		if r := ev.FlatMapAssocItem(ev, its[0], a.AssocCtxt, nil); len(r) == 1 {
			return Annotatable{Kind: builtinmac.AnnAssocItem, AssocItem: r[0], AssocCtxt: a.AssocCtxt}
		}
	case builtinmac.AnnForeignItem:
		its, err := p.ParseForeignItemsToEOF()
		checkErr(err)
		if len(its) != 1 {
			return a
		}
		if r := ev.FlatMapForeignItem(ev, its[0], nil); len(r) == 1 {
			return Annotatable{Kind: builtinmac.AnnForeignItem, ForeignItem: r[0]}
		}
	case builtinmac.AnnStmt:
		s, err := p.ParseStmt()
		checkErr(err)
		if s == nil {
			return a
		}
		if r := ev.FlatMapStmt(ev, s, nil); len(r) == 1 {
			return builtinmac.StmtAnnotatable(r[0])
		}
	case builtinmac.AnnExpr:
		e, err := p.ParseExpr()
		checkErr(err)
		ev.VisitExpr(ev, e)
		return Annotatable{Kind: builtinmac.AnnExpr, Expr: e}
	}
	return a
}

// tokenEdit replaces the n trees starting at its key by repl.
type tokenEdit struct {
	n    int
	repl []syntax.TokenTree
}

// cfgEvalVisitor is rustc's CfgEval: StripUnconfigured with config_tokens
// applied to every node.
type cfgEvalVisitor struct {
	syntax.DefaultMutVisitor
	cx    *ExtCtxt
	edits map[*syntax.TokenTree]tokenEdit
}

// configure processes the attributes of a node with tokens: cfg_attrs are
// expanded (recording token edits) and the node is kept iff every cfg
// holds; a removed node's tokens are recorded for removal.
func (ev *cfgEvalVisitor) configure(attrs *[]*syntax.Attribute, tokens syntax.TokenStream, sp base.Span) bool {
	var out []*syntax.Attribute
	changed := false
	for i, a := range *attrs {
		if !isCfgAttr(a) {
			if changed {
				out = append(out, a)
			}
			continue
		}
		if !changed {
			changed = true
			out = append(out, (*attrs)[:i]...)
		}
		n := len(out)
		var err error
		out, err = ev.cx.strip.processCfgAttr(a, out)
		checkErr(err)
		if !a.Normal.Tokens.IsEmpty() {
			var repl []syntax.TokenTree
			for _, x := range out[n:] {
				repl = append(repl, ev.cx.attrTrees(x)...)
			}
			ev.edits[a.Normal.Tokens.Get(0)] = tokenEdit{n: a.Normal.Tokens.Len(), repl: repl}
		}
	}
	if changed {
		*attrs = out
	}
	keep, err := ev.cx.strip.inCfg(*attrs)
	checkErr(err)
	if !keep {
		if tokens.IsEmpty() {
			base.Unsupportedf(sp, "cfg-stripping a node without tokens in derive input")
		}
		ev.edits[tokens.Get(0)] = tokenEdit{n: tokens.Len()}
	}
	return keep
}

// configured returns tokens with the recorded edits applied.
func (ev *cfgEvalVisitor) configured(tokens syntax.TokenStream) syntax.TokenStream {
	if len(ev.edits) == 0 || tokens.IsEmpty() {
		return tokens
	}
	trees, changed := ev.rebuild(tokens.Trees())
	if !changed {
		return tokens
	}
	return syntax.NewTokenStream(trees)
}

// rebuild applies the edits to trees, recursively.
func (ev *cfgEvalVisitor) rebuild(trees []syntax.TokenTree) ([]syntax.TokenTree, bool) {
	var out []syntax.TokenTree
	changed := false
	for i := 0; i < len(trees); {
		t := &trees[i]
		if e, ok := ev.edits[t]; ok && i+e.n <= len(trees) {
			if !changed {
				changed = true
				out = append(out, trees[:i]...)
			}
			out = append(out, e.repl...)
			i += e.n
			continue
		}
		if t.Group != nil {
			if sub, ok := ev.rebuild(t.Group.Stream.Trees()); ok {
				if !changed {
					changed = true
					out = append(out, trees[:i]...)
				}
				g := *t.Group
				g.Stream = syntax.NewTokenStream(sub)
				out = append(out, syntax.TokenTree{Group: &g})
				i++
				continue
			}
		}
		if changed {
			out = append(out, *t)
		}
		i++
	}
	if !changed {
		return trees, false
	}
	return out, true
}

// configureExpr is rustc's `configure_expr`: expressions outside list
// positions may not be cfg'd away.
func (ev *cfgEvalVisitor) configureExpr(e *syntax.Expr) {
	for _, a := range e.Attrs {
		if isCfg(a) {
			abort(errorf(a.Span, "removing an expression is not supported in this position"))
		}
	}
	ev.configure(&e.Attrs, e.Tokens, e.Span)
}

func (ev *cfgEvalVisitor) VisitExpr(v syntax.MutVisitor, e *syntax.Expr) {
	ev.configureExpr(e)
	syntax.MutWalkExpr(v, e)
	e.Tokens = ev.configured(e.Tokens)
}

func (ev *cfgEvalVisitor) VisitMethodReceiverExpr(v syntax.MutVisitor, e *syntax.Expr) {
	ev.VisitExpr(v, e)
}

func (ev *cfgEvalVisitor) FilterMapExpr(v syntax.MutVisitor, e *syntax.Expr) *syntax.Expr {
	if !ev.configure(&e.Attrs, e.Tokens, e.Span) {
		return nil
	}
	syntax.MutWalkExpr(v, e)
	e.Tokens = ev.configured(e.Tokens)
	return e
}

func (ev *cfgEvalVisitor) FlatMapGenericParam(v syntax.MutVisitor, x *syntax.GenericParam, out []*syntax.GenericParam) []*syntax.GenericParam {
	if !ev.configure(&x.Attrs, x.Tokens, x.Ident.Span) {
		return out
	}
	syntax.MutWalkGenericParam(v, x)
	x.Tokens = ev.configured(x.Tokens)
	return append(out, x)
}

func (ev *cfgEvalVisitor) FlatMapStmt(v syntax.MutVisitor, s *syntax.Stmt, out []*syntax.Stmt) []*syntax.Stmt {
	tokens := s.Tokens
	if si, ok := s.Kind.(*syntax.StmtItem); ok && tokens.IsEmpty() {
		tokens = si.Item.Tokens
	}
	if !ev.configure(stmtAttrs(s), tokens, s.Span) {
		return out
	}
	n := len(out)
	out = syntax.MutWalkFlatMapStmt(v, s, out)
	if len(out) > n {
		s.Tokens = ev.configured(s.Tokens)
	}
	return out
}

func (ev *cfgEvalVisitor) FlatMapItem(v syntax.MutVisitor, it *syntax.Item, out []*syntax.Item) []*syntax.Item {
	if !ev.configure(&it.Attrs, it.Tokens, it.Span) {
		return out
	}
	syntax.MutWalkItem(v, it)
	it.Tokens = ev.configured(it.Tokens)
	return append(out, it)
}

func (ev *cfgEvalVisitor) FlatMapAssocItem(v syntax.MutVisitor, it *syntax.AssocItem, ctxt syntax.AssocCtxt, out []*syntax.AssocItem) []*syntax.AssocItem {
	if !ev.configure(&it.Attrs, it.Tokens, it.Span) {
		return out
	}
	syntax.MutWalkAssocItem(v, it, ctxt)
	it.Tokens = ev.configured(it.Tokens)
	return append(out, it)
}

func (ev *cfgEvalVisitor) FlatMapForeignItem(v syntax.MutVisitor, it *syntax.ForeignItem, out []*syntax.ForeignItem) []*syntax.ForeignItem {
	if !ev.configure(&it.Attrs, it.Tokens, it.Span) {
		return out
	}
	syntax.MutWalkForeignItem(v, it)
	it.Tokens = ev.configured(it.Tokens)
	return append(out, it)
}

func (ev *cfgEvalVisitor) FlatMapArm(v syntax.MutVisitor, x *syntax.Arm, out []*syntax.Arm) []*syntax.Arm {
	if !ev.configure(&x.Attrs, x.Tokens, x.Span) {
		return out
	}
	syntax.MutWalkArm(v, x)
	x.Tokens = ev.configured(x.Tokens)
	return append(out, x)
}

func (ev *cfgEvalVisitor) FlatMapExprField(v syntax.MutVisitor, x *syntax.ExprField, out []*syntax.ExprField) []*syntax.ExprField {
	if !ev.configure(&x.Attrs, x.Tokens, x.Span) {
		return out
	}
	syntax.MutWalkExprField(v, x)
	x.Tokens = ev.configured(x.Tokens)
	return append(out, x)
}

func (ev *cfgEvalVisitor) FlatMapPatField(v syntax.MutVisitor, x *syntax.PatField, out []*syntax.PatField) []*syntax.PatField {
	if !ev.configure(&x.Attrs, x.Tokens, x.Span) {
		return out
	}
	syntax.MutWalkPatField(v, x)
	x.Tokens = ev.configured(x.Tokens)
	return append(out, x)
}

func (ev *cfgEvalVisitor) FlatMapParam(v syntax.MutVisitor, x *syntax.Param, out []*syntax.Param) []*syntax.Param {
	if !ev.configure(&x.Attrs, x.Tokens, x.Span) {
		return out
	}
	syntax.MutWalkParam(v, x)
	x.Tokens = ev.configured(x.Tokens)
	return append(out, x)
}

func (ev *cfgEvalVisitor) FlatMapFieldDef(v syntax.MutVisitor, x *syntax.FieldDef, out []*syntax.FieldDef) []*syntax.FieldDef {
	if !ev.configure(&x.Attrs, x.Tokens, x.Span) {
		return out
	}
	syntax.MutWalkFieldDef(v, x)
	x.Tokens = ev.configured(x.Tokens)
	return append(out, x)
}

func (ev *cfgEvalVisitor) FlatMapVariant(v syntax.MutVisitor, x *syntax.Variant, out []*syntax.Variant) []*syntax.Variant {
	if !ev.configure(&x.Attrs, x.Tokens, x.Span) {
		return out
	}
	syntax.MutWalkVariant(v, x)
	x.Tokens = ev.configured(x.Tokens)
	return append(out, x)
}
