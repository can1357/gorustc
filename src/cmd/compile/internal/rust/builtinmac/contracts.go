package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports contracts.rs (`#[core::contracts::requires(..)]`,
// `#[core::contracts::ensures(..)]`), rustdoc_skip_body.rs and offload.rs.

// expandContractsRequires injects `contract_requires { cond }` before the
// function body.
func expandContractsRequires(cx *ExtCtxt, span base.Span, annotation, annotated syntax.TokenStream) (syntax.TokenStream, error) {
	return expandContractClauseTTs(cx, span, annotation, annotated, syntax.KwContractRequires)
}

// expandContractsEnsures injects `contract_ensures { closure }` before the
// function body.
func expandContractsEnsures(cx *ExtCtxt, span base.Span, annotation, annotated syntax.TokenStream) (syntax.TokenStream, error) {
	return expandContractClauseTTs(cx, span, annotation, annotated, syntax.KwContractEnsures)
}

func expandContractClauseTTs(cx *ExtCtxt, attrSpan base.Span, annotation, annotated syntax.TokenStream, kw string) (syntax.TokenStream, error) {
	if annotation.IsEmpty() {
		name, example := "requires", "condition"
		if kw == syntax.KwContractEnsures {
			name, example = "ensures", "|result: &T| condition"
		}
		return syntax.TokenStream{}, errorf(attrSpan, "`%s` attribute requires an argument, e.g., `#[%s(%s)]`", name, name, example)
	}
	featureSpan := cx.WithDefSiteCtxt(attrSpan)
	return expandContractClause(attrSpan, annotated, func(out []syntax.TokenTree) []syntax.TokenTree {
		out = append(out, syntax.TokenJoint(syntax.NewIdentToken(kw, syntax.IdentNormal, featureSpan)))
		return append(out, syntax.NewDelimitedTree(syntax.DelimSpanFromSingle(attrSpan),
			syntax.DelimSpacing{Open: syntax.SpacingJointHidden, Close: syntax.SpacingJointHidden}, syntax.Brace, annotation))
	})
}

// expandContractClause copies the function's tokens up to its `where`
// clause or body, lets inject append the contract clause, and copies the
// rest.
func expandContractClause(attrSpan base.Span, annotated syntax.TokenStream, inject func([]syntax.TokenTree) []syntax.TokenTree) (syntax.TokenStream, error) {
	trees := annotated.Trees()
	isKw := func(tt *syntax.TokenTree, kw string) bool { return tt.Group == nil && tt.Token.IsIdentNamed(kw) }
	isBrace := func(tt *syntax.TokenTree) bool { return tt.Group != nil && tt.Group.Delim.Kind == syntax.DelimBrace }
	noBody := errorf(attrSpan, "contract annotations is only supported in functions with bodies")

	var out []syntax.TokenTree
	i := 0
	found := false
	for ; i < len(trees); i++ {
		out = append(out, trees[i])
		if isKw(&trees[i], syntax.KwFn) {
			i++
			found = true
			break
		}
	}
	if !found {
		return syntax.TokenStream{}, errorf(attrSpan, "contract annotations can only be used on functions")
	}
	for k := range out {
		if isKw(&out[k], syntax.KwAsync) || isKw(&out[k], syntax.KwGen) {
			return syntax.TokenStream{}, errorf(attrSpan, "contract annotations are not yet supported on async or gen functions")
		}
	}
	var next *syntax.TokenTree
	for ; i < len(trees); i++ {
		tt := &trees[i]
		if i == len(trees)-1 {
			if !isBrace(tt) {
				return syntax.TokenStream{}, noBody
			}
			next = tt
			i++
			break
		}
		if isKw(tt, syntax.KwWhere) {
			next = tt
			i++
			break
		}
		out = append(out, *tt)
	}
	if next == nil {
		return syntax.TokenStream{}, noBody
	}
	out = inject(out)
	out = append(out, *next)
	for ; i < len(trees); i++ {
		out = append(out, trees[i])
		if i == len(trees)-1 && !isBrace(&trees[i]) {
			return syntax.TokenStream{}, noBody
		}
	}
	return syntax.NewTokenStream(out), nil
}

// expandRustdocSkipBody replaces a function body by
// `{ #[cfg(doc)] loop {} #[cfg(not(doc))] { body } }`.
func expandRustdocSkipBody(cx *ExtCtxt, sp base.Span, meta *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
	if !meta.IsWord() {
		return nil, errorf(sp, "`rustdoc_skip_body` doesn't take arguments")
	}
	var fn *syntax.Fn
	switch item.Kind {
	case AnnItem:
		fn, _ = item.Item.Kind.(*syntax.Fn)
	case AnnAssocItem:
		fn, _ = item.AssocItem.Kind.(*syntax.Fn)
	}
	if fn == nil {
		return nil, errorf(sp, "`rustdoc_skip_body` can only be used on functions")
	}
	if fn.Body == nil && fn.Lazy != nil {
		blk, err := fn.Lazy.Parse(cx.Host.ParseSess())
		if err != nil {
			return nil, err
		}
		fn.Body, fn.Lazy = blk, nil
	}
	if fn.Body != nil {
		oldBody := cx.ExprBlock(fn.Body)
		oldBody.Attrs = append(oldBody.Attrs, cx.cfgNotDoc(sp))
		loopExpr := cx.Expr(sp, &syntax.ExprLoop{Body: cx.Block(sp, nil), Span: sp})
		loopExpr.Attrs = append(loopExpr.Attrs, cx.AttrNestedWord("cfg", "doc", sp))
		fn.Body = cx.Block(sp, []*syntax.Stmt{cx.StmtExpr(loopExpr), cx.StmtExpr(oldBody)})
	}
	return []Annotatable{item}, nil
}

// cfgNotDoc builds `#[cfg(not(doc))]`.
func (cx *ExtCtxt) cfgNotDoc(sp base.Span) *syntax.Attribute {
	notDoc := syntax.NewTokenStream([]syntax.TokenTree{
		syntax.TokenAlone(syntax.NewIdentToken("not", syntax.IdentNormal, sp)),
		syntax.NewDelimitedTree(syntax.DelimSpanFromSingle(sp),
			syntax.DelimSpacing{Open: syntax.SpacingJointHidden, Close: syntax.SpacingAlone}, syntax.Paren,
			syntax.TokenStreamAlone(syntax.NewIdentToken("doc", syntax.IdentNormal, sp))),
	})
	return cx.AttrNested(syntax.AttrItem{
		Path: cx.PathIdent(sp, ident("cfg", sp)),
		Args: syntax.AttrArgs{Kind: syntax.AttrArgsDelimited, Delim: syntax.DelimArgs{
			DSpan: syntax.DelimSpanFromSingle(sp), Delim: syntax.Paren, Tokens: notDoc}},
		Span: sp,
	}, sp)
}

// expandOffloadKernel is `#[offload_kernel]`. gorustc never compiles for an
// offload device, so it always produces rustc's host-side function: the
// same signature with `_` parameters, `#[rustc_offload_kernel]
// #[inline(never)]`, and an `unimplemented!()` body.
func expandOffloadKernel(cx *ExtCtxt, expandSpan base.Span, _ *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
	var fn *syntax.Fn
	if item.Kind == AnnItem {
		fn, _ = item.Item.Kind.(*syntax.Fn)
	}
	if fn == nil {
		return nil, errorf(item.Span(), "autodiff must be applied to function")
	}
	span := cx.WithDefSiteCtxt(expandSpan)
	offloadAttr := func() *syntax.Attribute {
		id := base.Ident{Name: "rustc_offload_kernel"}
		return syntax.MkAttrFromItem(cx.attrIds(), syntax.AttrItem{Path: syntax.PathFromIdent(id)},
			syntax.TokenStream{}, syntax.AttrOuter, span)
	}
	macroExpr := cx.ExprMacroCall(span, cx.MacroCall(span, cx.StdPath(span, "unimplemented"), syntax.Paren, syntax.TokenStream{}))
	body := cx.Block(span, []*syntax.Stmt{cx.StmtExpr(macroExpr)})
	g := CloneGenerics(&fn.Generics)
	hostFn := cx.ItemFn(cloneFnSig(&fn.Sig), fn.Ident, g, body)
	for _, p := range hostFn.Sig.Decl.Inputs {
		p.Pat = cx.PatWild(p.Pat.Span)
	}
	never := syntax.DelimArgs{DSpan: syntax.DelimSpanFromSingle(span), Delim: syntax.Paren,
		Tokens: syntax.NewTokenStream([]syntax.TokenTree{syntax.TokenJoint(syntax.NewIdentToken("never", syntax.IdentNormal, span))})}
	inlineNever := syntax.MkAttrFromItem(cx.attrIds(), syntax.AttrItem{
		Path: syntax.PathFromIdent(base.Ident{Name: "inline"}),
		Args: syntax.AttrArgs{Kind: syntax.AttrArgsDelimited, Delim: never},
	}, syntax.TokenStream{}, syntax.AttrOuter, span)
	it := cx.Item(span, []*syntax.Attribute{offloadAttr(), inlineNever}, hostFn)
	it.Vis = item.Item.Vis
	return []Annotatable{ItemAnnotatable(it)}, nil
}

// cloneFnSig deep-copies a function signature.
func cloneFnSig(s *syntax.FnSig) syntax.FnSig {
	c := *s
	c.Decl = CloneFnDecl(s.Decl)
	if s.Header.CoroutineMarker != nil {
		m := *s.Header.CoroutineMarker
		c.Header.CoroutineMarker = &m
	}
	return c
}
