package builtinmac

import (
	"fmt"
	"os"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports the small builtins: compile_error.rs, log_syntax.rs,
// trace_macros.rs, gca.rs, iter.rs, pattern_type.rs, view_type.rs,
// test_binder_constraints.rs, define_opaque.rs, cfg_accessible.rs,
// cfg_eval.rs, and the unsupported autodiff/quote entry points.

// expandCompileError reports the string argument as an error.
func expandCompileError(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	msg, err := cx.getSingleStrFromTTs(sp, ts, "compile_error!")
	if err != nil {
		return nil, err
	}
	cx.Host.MarkScopeWithCompileError()
	return nil, &Error{Span: sp, Msg: msg}
}

// expandLogSyntax prints its tokens to standard output, as rustc does, and
// expands to nothing.
func expandLogSyntax(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	fmt.Fprintln(os.Stdout, syntax.TTsToString(ts, cx.spanEdition))
	return &DummyResult{Span: sp}, nil
}

// expandTraceMacros accepts `true` or `false` and expands to nothing;
// gorustc does not trace macro expansions.
func expandTraceMacros(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	trees := ts.Trees()
	if len(trees) != 1 || trees[0].Group != nil ||
		!(trees[0].Token.IsKeyword(syntax.KwTrue) || trees[0].Token.IsKeyword(syntax.KwFalse)) {
		return nil, errorf(sp, "trace_macros! accepts only `true` or `false`")
	}
	return &DummyResult{Span: sp}, nil
}

// expandGca expands `gca!(expr)` to a generic const argument macro node in
// expression or type position.
func expandGca(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	e, err := cx.getSingleExprFromTTs(sp, ts, "gca!")
	if err != nil {
		return nil, err
	}
	return &MacEager{
		Expr: cx.Expr(sp, &syntax.ExprGcaMacro{Expr: CloneExpr(e)}),
		Ty:   cx.Ty(sp, &syntax.TyGcaMacro{Expr: e}),
	}, nil
}

// expandIter expands `iter!(|args| body)` to a `gen` closure.
func expandIter(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	p := cx.NewParser(ts)
	closure, err := p.ParseExpr()
	if err != nil {
		return nil, err
	}
	c, ok := closure.Kind.(*syntax.Closure)
	if !ok {
		return nil, errorf(closure.Span, "`iter!` body must be a closure")
	}
	if c.CoroutineMarker != nil {
		return nil, errorf(c.CoroutineMarker.Span, "only plain closures allowed in `iter!`")
	}
	c.CoroutineMarker = &syntax.CoroutineMarker{Kind: syntax.CoroutineGen, Span: sp}
	if !p.AtEOF() {
		return nil, p.Unexpected()
	}
	return EagerExpr(closure), nil
}

// expandPatternType expands `pattern_type!(Ty is pat)` to a pattern type.
func expandPatternType(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	p := cx.NewParser(ts)
	ty, err := p.ParseTy()
	if err != nil {
		return nil, err
	}
	if err := p.ExpectKeyword("is"); err != nil {
		return nil, err
	}
	start := p.Token().Span
	var pat *syntax.TyPattern
	if p.Eat(syntax.TokBang) {
		if err := p.ExpectKeyword("null"); err != nil {
			return nil, err
		}
		pat = &syntax.TyPattern{Kind: &syntax.TyPatNotNull{}, Span: start.To(p.Token().Span)}
	} else {
		ap, err := p.ParsePatAllowTopAlt()
		if err != nil {
			return nil, err
		}
		if pat, err = patToTyPat(ap); err != nil {
			return nil, err
		}
	}
	if !p.AtEOF() {
		return nil, p.Unexpected()
	}
	return EagerTy(cx.Ty(sp, &syntax.TyPat{Ty: ty, Pat: pat})), nil
}

// patToTyPat converts the pattern of a pattern type (rustc's
// `pat_to_ty_pat`): ranges, or-patterns and parentheses only.
func patToTyPat(pat *syntax.Pat) (*syntax.TyPattern, error) {
	tp := &syntax.TyPattern{Span: pat.Span}
	switch k := pat.Kind.(type) {
	case *syntax.PatRange:
		r := &syntax.TyPatRange{EndKind: k.EndKind, EndSpan: k.EndSpan}
		if k.Start != nil {
			r.Start = &syntax.AnonConst{Value: k.Start}
		}
		if k.End != nil {
			r.End = &syntax.AnonConst{Value: k.End}
		}
		tp.Kind = r
	case *syntax.PatOr:
		or := &syntax.TyPatOr{}
		for _, v := range k.Pats {
			sub, err := patToTyPat(v)
			if err != nil {
				return nil, err
			}
			or.Pats = append(or.Pats, sub)
		}
		tp.Kind = or
	case *syntax.PatParen:
		inner, err := patToTyPat(k.Pat)
		if err != nil {
			return nil, err
		}
		tp.Kind = inner.Kind
	default:
		return nil, errorf(pat.Span, "pattern not supported in pattern types")
	}
	return tp, nil
}

// expandViewType expands `view_type!(Ty.{a, b})` to a view type.
func expandViewType(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	p := cx.NewParser(ts)
	ty, err := p.ParseTy()
	if err != nil {
		return nil, err
	}
	if err := p.Expect(syntax.TokDot); err != nil {
		return nil, err
	}
	if err := p.Expect(syntax.TokOpenBrace); err != nil {
		return nil, err
	}
	var fields []base.Ident
	for !p.Check(syntax.TokCloseBrace) {
		// parse_field_name: an identifier or an unsuffixed integer.
		if t := p.Token(); t.Kind == syntax.TokLiteral && t.Lit().Kind == syntax.LitInteger && t.Lit().Suffix == "" {
			fields = append(fields, base.Ident{Name: t.Lit().Symbol, Span: t.Span})
			p.Bump()
		} else {
			id, err := p.ParseIdent()
			if err != nil {
				return nil, err
			}
			fields = append(fields, id)
		}
		if !p.Eat(syntax.TokComma) {
			break
		}
	}
	if err := p.Expect(syntax.TokCloseBrace); err != nil {
		return nil, err
	}
	return EagerTy(cx.Ty(sp, &syntax.TyView{Ty: ty, Fields: fields})), nil
}

// expandTestBinderConstraints is rustc's internal type-system test macro:
// it expands to a TestBinderConstraints item.
func expandTestBinderConstraints(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	const name = "test_binder_constraints!"
	p := cx.NewParser(ts)
	if p.AtEOF() {
		return nil, errorf(sp, "%s takes 1 argument", name)
	}
	t, err := p.ParseTestBinderConstraints()
	if err != nil {
		return nil, err
	}
	if !p.AtEOF() {
		return nil, errorf(p.Token().Span, "%s takes 1 argument", name)
	}
	return EagerItems([]*syntax.Item{cx.Item(sp, nil, t)}), nil
}

// expandDefineOpaque records the paths of `#[define_opaque(A, B)]` on a
// function, const or static.
func expandDefineOpaque(cx *ExtCtxt, _ base.Span, meta *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
	var target *[]syntax.OpaquePath
	itemTarget := func(k syntax.ItemKind) {
		switch k := k.(type) {
		case *syntax.Fn:
			target = &k.DefineOpaque
		case *syntax.ConstItem:
			target = &k.DefineOpaque
		case *syntax.StaticItem:
			target = &k.DefineOpaque
		}
	}
	switch item.Kind {
	case AnnItem:
		itemTarget(item.Item.Kind)
	case AnnAssocItem:
		switch k := item.AssocItem.Kind.(type) {
		case *syntax.Fn:
			target = &k.DefineOpaque
		case *syntax.ConstItem:
			target = &k.DefineOpaque
		}
	case AnnStmt:
		if si, ok := item.Stmt.Kind.(*syntax.StmtItem); ok {
			itemTarget(si.Item.Kind)
		}
	}
	list, ok := meta.MetaItemList()
	if !ok {
		return nil, errorf(meta.Span, "expected list of type aliases")
	}
	if target == nil {
		return nil, errorf(meta.Span, "only functions, statics, and consts can define opaque types")
	}
	paths := make([]syntax.OpaquePath, 0, len(list))
	for i := range list {
		e := &list[i]
		if e.Item == nil || !e.Item.IsWord() {
			return nil, errorf(e.Span(), "expected path to type alias")
		}
		paths = append(paths, syntax.OpaquePath{Path: ClonePath(&e.Item.Path)})
	}
	*target = paths
	return []Annotatable{item}, nil
}

// expandCfgAccessible keeps the item iff the path of
// `#[cfg_accessible(path)]` resolves.
func expandCfgAccessible(cx *ExtCtxt, span base.Span, meta *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
	list, ok := meta.MetaItemList()
	if !ok {
		return nil, errorf(meta.Span, "malformed `cfg_accessible` attribute input")
	}
	switch {
	case len(list) == 0:
		return nil, errorf(meta.Span, "`cfg_accessible` path is not specified")
	case len(list) > 1:
		return nil, errorf(list[len(list)-1].Span(), "multiple `cfg_accessible` paths are specified")
	case list[0].Item == nil:
		return nil, errorf(list[0].Span(), "`cfg_accessible` path cannot be a literal")
	case !list[0].Item.IsWord():
		return nil, errorf(list[0].Item.Span, "`cfg_accessible` path cannot accept arguments")
	}
	acc, err := cx.Host.CfgAccessible(&list[0].Item.Path)
	if err == ErrRetry && cx.Host.ForceMode() {
		return nil, errorf(span, "cannot determine whether the path is accessible or not")
	}
	if err != nil {
		return nil, err
	}
	if acc {
		return []Annotatable{item}, nil
	}
	return nil, nil
}

// expandCfgEval fully configures the annotated node.
func expandCfgEval(cx *ExtCtxt, _ base.Span, meta *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
	if err := checkBuiltinMacroAttribute(meta, "cfg_eval"); err != nil {
		return nil, err
	}
	a, err := cx.Host.CfgEval(item)
	if err != nil {
		return nil, err
	}
	return []Annotatable{a}, nil
}

// expandAutodiff is `#[autodiff_forward]` / `#[autodiff_reverse]`, which
// needs Enzyme.
func expandAutodiff(cx *ExtCtxt, span base.Span, _ *syntax.MetaItem, _ Annotatable, _ bool) ([]Annotatable, error) {
	base.Unsupportedf(span, "#[autodiff] (requires the Enzyme LLVM plugin)")
	return nil, nil
}

// expandQuote is `proc_macro::quote!`, implemented by rustc as a proc
// macro client compiled into the compiler.
func expandQuote(cx *ExtCtxt, span base.Span, _ syntax.TokenStream) (syntax.TokenStream, error) {
	base.Unsupportedf(span, "proc_macro::quote! (needs the proc-macro bridge server of pure mode)")
	return syntax.TokenStream{}, nil
}
