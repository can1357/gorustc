package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// MacResult is the output of a bang macro, convertible into the fragment
// kind of the invocation's position (rustc's `dyn MacResult` together with
// `AstFragmentKind::make_from`).
type MacResult interface {
	// Make converts the result into a fragment of kind k. ok is false when
	// the result cannot stand in that position (rustc's `make_*` returning
	// None); the driver then reports rustc's "macro expansion ignores ..."
	// / "expected ..." error.
	Make(k AstFragmentKind) (frag AstFragment, ok bool, err error)
}

// MacEager is a result whose AST is already built (rustc's MacEager).
type MacEager struct {
	Expr  *syntax.Expr
	Items []*syntax.Item
	// HasItems distinguishes an empty item list from no items.
	HasItems bool
	Ty       *syntax.Ty
}

// EagerExpr returns a result holding an expression.
func EagerExpr(e *syntax.Expr) *MacEager { return &MacEager{Expr: e} }

// EagerItems returns a result holding items.
func EagerItems(items []*syntax.Item) *MacEager { return &MacEager{Items: items, HasItems: true} }

// EagerTy returns a result holding a type.
func EagerTy(t *syntax.Ty) *MacEager { return &MacEager{Ty: t} }

// Make implements MacResult.
func (m *MacEager) Make(k AstFragmentKind) (AstFragment, bool, error) {
	switch k {
	case FragOptExpr, FragExpr, FragMethodReceiverExpr:
		if m.Expr != nil {
			return AstFragment{Kind: k, Expr: m.Expr}, true, nil
		}
	case FragStmts:
		if m.Expr != nil {
			return AstFragment{Kind: k, Stmts: makeStmtsDefault(m.Expr)}, true, nil
		}
	case FragItems:
		if m.HasItems {
			return AstFragment{Kind: k, Items: m.Items}, true, nil
		}
	case FragTy:
		if m.Ty != nil {
			return AstFragment{Kind: k, Ty: m.Ty}, true, nil
		}
	case FragPat:
		if m.Expr != nil {
			switch m.Expr.Kind.(type) {
			case *syntax.ExprLit, *syntax.ExprIncludedBytes:
				pat := &syntax.Pat{Span: m.Expr.Span, Kind: &syntax.PatExpr{Expr: m.Expr}}
				return AstFragment{Kind: k, Pat: pat}, true, nil
			}
		}
	}
	return AstFragment{}, false, nil
}

// makeStmtsDefault is rustc's `make_stmts_default`: an expression result in
// statement position becomes one expression statement.
func makeStmtsDefault(e *syntax.Expr) []*syntax.Stmt {
	return []*syntax.Stmt{{Span: e.Span, Kind: &syntax.StmtExpr{Expr: e}}}
}

// DummyResult is the valid "anything" result of macros that expand to
// nothing (`log_syntax!`, `trace_macros!`): rustc's `DummyResult::any_valid`.
// As an expression it is `()`, as a pattern `_`, as a type `()`, and empty
// in every list position.
type DummyResult struct {
	Span base.Span
}

// Make implements MacResult.
func (d *DummyResult) Make(k AstFragmentKind) (AstFragment, bool, error) {
	unit := func() *syntax.Expr {
		return &syntax.Expr{Span: d.Span, Kind: &syntax.ExprTup{}}
	}
	switch k {
	case FragOptExpr, FragExpr, FragMethodReceiverExpr:
		return AstFragment{Kind: k, Expr: unit()}, true, nil
	case FragPat:
		return AstFragment{Kind: k, Pat: &syntax.Pat{Span: d.Span, Kind: &syntax.PatWild{}}}, true, nil
	case FragTy:
		return AstFragment{Kind: k, Ty: &syntax.Ty{Span: d.Span, Kind: &syntax.TyTup{}}}, true, nil
	case FragStmts:
		e := unit()
		return AstFragment{Kind: k, Stmts: []*syntax.Stmt{{Span: d.Span, Kind: &syntax.StmtExpr{Expr: e}}}}, true, nil
	case FragCrate:
		return AstFragment{Kind: k, Crate: &syntax.Crate{}}, true, nil
	}
	return AstFragment{Kind: k}, true, nil
}

// tokensResult is the output of a builtin that forwards tokens to be
// parsed at the call site like macro_rules output (rustc's
// `MacroExpanderResult::from_tts` / ParserAnyMacro).
type tokensResult struct {
	cx       *ExtCtxt
	tokens   syntax.TokenStream
	siteSpan base.Span
	armSpan  base.Span
}

// Make implements MacResult.
func (r *tokensResult) Make(k AstFragmentKind) (AstFragment, bool, error) {
	f, err := r.cx.Host.ParseAstFragment(r.tokens, k, r.siteSpan, r.armSpan)
	if err != nil {
		return AstFragment{}, false, err
	}
	return f, true, nil
}
