package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/util.rs: argument helpers
// shared by the bang macros. Lints and duplicate-attribute warnings are
// dropped.

// SpannedString is a string literal found in macro arguments after eager
// expansion (rustc's ExprToSpannedString).
type SpannedString struct {
	// Symbol is the unescaped value.
	Symbol string
	Style  syntax.StrStyle
	Span   base.Span
	// Uncooked is the literal as written (kind and symbol, no suffix).
	Uncooked syntax.Lit
}

// ExprToSpannedString eagerly expands expr and extracts the string literal
// it must be, failing with errMsg otherwise (rustc's
// `expr_to_spanned_string`). It returns ErrRetry if expr is a macro call
// whose path cannot be resolved yet.
func (cx *ExtCtxt) ExprToSpannedString(expr *syntax.Expr, errMsg string) (SpannedString, error) {
	expr, err := cx.eagerExpandExpr(expr)
	if err != nil {
		return SpannedString{}, err
	}
	if l, ok := expr.Kind.(*syntax.ExprLit); ok {
		v, lerr := syntax.LitValueFromToken(l.Lit)
		if lerr != nil {
			return SpannedString{}, errorf(expr.Span, "%s", lerr.Error())
		}
		if v.Kind == syntax.LvStr {
			return SpannedString{Symbol: v.Str, Style: v.Style, Span: expr.Span,
				Uncooked: syntax.Lit{Kind: l.Lit.Kind, N: l.Lit.N, Symbol: l.Lit.Symbol}}, nil
		}
	}
	return SpannedString{}, errorf(expr.Span, "%s", errMsg)
}

// eagerExpandExpr is the expansion step shared by expr_to_spanned_string
// and get_exprs_from_tts: a macro call that cannot be resolved yet makes
// the whole invocation indeterminate; otherwise every macro in the
// expression is expanded.
func (cx *ExtCtxt) eagerExpandExpr(expr *syntax.Expr) (*syntax.Expr, error) {
	if m, ok := expr.Kind.(*syntax.MacCall); ok && !cx.Host.ForceMode() && !cx.Host.MacroAccessible(&m.Path) {
		return nil, ErrRetry
	}
	f, err := cx.Host.FullyExpandFragment(ExprFragment(expr), false)
	if err != nil {
		return nil, err
	}
	return f.Expr, nil
}

// ExprToString is ExprToSpannedString returning the value and style
// (rustc's `expr_to_string`).
func (cx *ExtCtxt) ExprToString(expr *syntax.Expr, errMsg string) (string, syntax.StrStyle, error) {
	s, err := cx.ExprToSpannedString(expr, errMsg)
	return s.Symbol, s.Style, err
}

// checkZeroTTs is rustc's `check_zero_tts`.
func checkZeroTTs(span base.Span, ts syntax.TokenStream, name string) error {
	if !ts.IsEmpty() {
		return errorf(span, "%s takes no arguments", name)
	}
	return nil
}

// getSingleStrFromTTs is rustc's `get_single_str_from_tts`.
func (cx *ExtCtxt) getSingleStrFromTTs(span base.Span, ts syntax.TokenStream, name string) (string, error) {
	s, _, err := cx.getSingleStrSpannedFromTTs(span, ts, name)
	return s, err
}

// getSingleStrSpannedFromTTs is rustc's `get_single_str_spanned_from_tts`.
func (cx *ExtCtxt) getSingleStrSpannedFromTTs(span base.Span, ts syntax.TokenStream, name string) (string, base.Span, error) {
	e, err := cx.getSingleExprFromTTs(span, ts, name)
	if err != nil {
		return "", base.Span{}, err
	}
	s, err := cx.ExprToSpannedString(e, "argument must be a string literal")
	return s.Symbol, s.Span, err
}

// getSingleExprFromTTs is rustc's `get_single_expr_from_tts`: exactly one
// expression, optionally followed by a comma.
func (cx *ExtCtxt) getSingleExprFromTTs(span base.Span, ts syntax.TokenStream, name string) (*syntax.Expr, error) {
	p := cx.NewParser(ts)
	if p.AtEOF() {
		return nil, errorf(span, "%s takes 1 argument", name)
	}
	e, err := p.ParseExpr()
	if err != nil {
		return nil, err
	}
	p.Eat(syntax.TokComma)
	if !p.AtEOF() {
		return nil, errorf(span, "%s takes 1 argument", name)
	}
	return e, nil
}

// getExprsFromTTs is rustc's `get_exprs_from_tts`: comma-separated
// expressions, each eagerly expanded.
func (cx *ExtCtxt) getExprsFromTTs(ts syntax.TokenStream) ([]*syntax.Expr, error) {
	p := cx.NewParser(ts)
	var es []*syntax.Expr
	for !p.AtEOF() {
		e, err := p.ParseExpr()
		if err != nil {
			return nil, err
		}
		e, err = cx.eagerExpandExpr(e)
		if err != nil {
			return nil, err
		}
		es = append(es, e)
		if p.Eat(syntax.TokComma) {
			continue
		}
		if !p.AtEOF() {
			return nil, errorf(p.Token().Span, "expected token: `,`")
		}
	}
	return es, nil
}

// checkBuiltinMacroAttribute is rustc's `check_builtin_macro_attribute`:
// the builtin attribute macros take no arguments.
func checkBuiltinMacroAttribute(meta *syntax.MetaItem, name string) error {
	if !meta.IsWord() {
		return errorf(meta.Span, "malformed `%s` attribute input", name)
	}
	return nil
}
