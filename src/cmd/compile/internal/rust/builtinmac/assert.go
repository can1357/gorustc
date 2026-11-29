package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/assert.rs: `assert!`. The rich
// output of the unstable `generic_assert` feature is in assert_context.go.

// expandAssert is rustc's `expand_assert`.
func expandAssert(cx *ExtCtxt, span base.Span, ts syntax.TokenStream) (MacResult, error) {
	condExpr, customMessage, err := parseAssert(cx, span, ts)
	if err != nil {
		return nil, err
	}

	// `core::panic` and `std::panic` are different macros, so call-site
	// context picks up whichever is in scope.
	callSiteSpan := cx.WithCallSiteCtxt(span)

	panicPath := func() syntax.Path {
		if usePanic2021(cx, span) {
			// Edition 2021 always calls `$crate::panic::panic_2021!()`.
			return cx.StdPath(callSiteSpan, "panic", "panic_2021")
		}
		// Before 2021, `panic!()` is called unqualified so that it is
		// either `std::panic!()` or `core::panic!()`.
		return syntax.Path{Span: callSiteSpan, Segments: []syntax.PathSegment{{Ident: ident("panic", callSiteSpan)}}}
	}

	var expr *syntax.Expr
	switch {
	case customMessage != nil:
		then := cx.ExprMacroCall(callSiteSpan,
			cx.MacroCall(callSiteSpan, panicPath(), syntax.Paren, *customMessage))
		expr = exprIfNot(cx, callSiteSpan, condExpr, then)
	case cx.Host.FeatureEnabled("generic_assert"):
		expr = newAssertContext(cx, callSiteSpan).build(condExpr, panicPath())
	default:
		// The message goes to $crate::panicking::panic() directly because
		// it may contain `{` and `}` that must be passed literally.
		msg := "assertion failed: " + syntax.ExprToString(condExpr, cx.spanEdition)
		then := cx.ExprCallGlobal(callSiteSpan,
			cx.StdPath(callSiteSpan, "panicking", "panic"),
			[]*syntax.Expr{cx.ExprStr(base.Span{}, msg)})
		expr = exprIfNot(cx, callSiteSpan, condExpr, then)
	}
	return EagerExpr(expr), nil
}

// exprIfNot is rustc's `expr_if_not`: `if !cond { then }`.
func exprIfNot(cx *ExtCtxt, span base.Span, cond, then *syntax.Expr) *syntax.Expr {
	return cx.ExprIf(span, cx.Expr(span, &syntax.ExprUnary{Op: syntax.UnNot, Expr: cond}), then, nil)
}

// parseAssert is rustc's `parse_assert`: the condition and the optional
// custom message tokens.
func parseAssert(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (*syntax.Expr, *syntax.TokenStream, error) {
	p := cx.NewParser(ts)
	if p.AtEOF() {
		return nil, nil, errorf(sp, "macro requires a boolean expression as an argument")
	}
	cond, err := p.ParseExpr()
	if err != nil {
		return nil, nil, err
	}
	if p.Check(syntax.TokSemi) {
		return nil, nil, errorf(sp, "macro requires an expression as an argument")
	}
	if t := p.Token(); t.Kind == syntax.TokLiteral && t.Lit().Kind == syntax.LitStr {
		return nil, nil, errorf(t.Span, "unexpected string literal")
	}
	var msg *syntax.TokenStream
	if p.Eat(syntax.TokComma) {
		if m := p.ParseTokens(); !m.IsEmpty() {
			msg = &m
		}
	}
	if !p.AtEOF() {
		return nil, nil, p.Unexpected()
	}
	return cond, msg, nil
}
