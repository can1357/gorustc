package builtinmac

import (
	"strconv"
	"strings"
	"unicode"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/assert/context.rs: the rich
// `assert!` expansion of `#![feature(generic_assert)]`, which captures the
// variables of the condition and prints them when the assertion fails.

// assertContext is rustc's assert::context::Context.
type assertContext struct {
	cx *ExtCtxt
	// bestCaseCaptures are the try_capture statements of elements that are
	// not consumed, run only after the assertion failed.
	bestCaseCaptures []*syntax.Stmt
	// captureDecls are the top-level `let mut __captureN = Capture::new();`.
	captureDecls []assertCapture
	// fmtString lists the captured variables for the panic message.
	fmtString strings.Builder
	// isConsumed says whether the expression being visited consumes itself.
	isConsumed bool
	// localBindDecls are the top-level `let __local_bindN = &expr;`.
	localBindDecls []*syntax.Stmt
	// paths avoids capturing a path twice.
	paths map[base.IdentKey]bool
	span  base.Span
}

// assertCapture is one generated `__captureN` variable.
type assertCapture struct {
	decl  *syntax.Stmt
	ident base.Ident
}

func newAssertContext(cx *ExtCtxt, span base.Span) *assertContext {
	return &assertContext{cx: cx, isConsumed: true, paths: map[base.IdentKey]bool{}, span: span}
}

// build builds the whole expansion; for `assert!(elem == 1)`:
//
//	{
//	    #[allow(unused_imports)]
//	    use ::core::asserting::{TryCaptureGeneric, TryCapturePrintable};
//	    let mut __capture0 = ::core::asserting::Capture::new();
//	    let __local_bind0 = &elem;
//	    if ::core::intrinsics::unlikely(!(*{
//	        (&::core::asserting::Wrapper(__local_bind0)).try_capture(&mut __capture0);
//	        __local_bind0
//	    } == 1)) {
//	        panic!("Assertion failed: elem == 1\nWith captures:\n  elem = {:?}\n", __capture0,)
//	    }
//	}
func (c *assertContext) build(condExpr *syntax.Expr, panicPath syntax.Path) *syntax.Expr {
	cx := c.cx
	exprStr := syntax.ExprToString(condExpr, cx.spanEdition)
	c.manageCondExpr(condExpr)
	initialImports := c.buildInitialImports()
	panic := c.buildPanic(exprStr, panicPath)
	cond := c.buildUnlikely(condExpr)

	thenStmts := make([]*syntax.Stmt, 0, len(c.bestCaseCaptures)+1)
	thenStmts = append(thenStmts, c.bestCaseCaptures...)
	thenStmts = append(thenStmts, cx.StmtExpr(panic))
	then := cx.Block(c.span, thenStmts)

	stmts := make([]*syntax.Stmt, 0, 2+len(c.captureDecls)+len(c.localBindDecls))
	stmts = append(stmts, initialImports)
	for _, cd := range c.captureDecls {
		stmts = append(stmts, cd.decl)
	}
	stmts = append(stmts, c.localBindDecls...)
	stmts = append(stmts, cx.StmtExpr(cx.Expr(c.span, &syntax.ExprIf{Cond: cond, Then: then})))
	return cx.ExprBlock(cx.Block(c.span, stmts))
}

// buildInitialImports is
// `#[allow(unused_imports)] use $crate::asserting::{TryCaptureGeneric, TryCapturePrintable};`.
func (c *assertContext) buildInitialImports() *syntax.Stmt {
	cx := c.cx
	nested := func(name string) syntax.UseTreeAndId {
		return syntax.UseTreeAndId{Tree: syntax.UseTree{Prefix: cx.PathName(c.span, name), Kind: syntax.UseTreeSimple}}
	}
	item := cx.Item(c.span, []*syntax.Attribute{cx.AttrNestedWord("allow", "unused_imports", c.span)},
		&syntax.ItemUse{Tree: syntax.UseTree{
			Prefix:     cx.StdPath(c.span, "asserting"),
			Kind:       syntax.UseTreeNested,
			Nested:     []syntax.UseTreeAndId{nested("TryCaptureGeneric"), nested("TryCapturePrintable")},
			NestedSpan: c.span,
		}})
	return cx.StmtItem(c.span, item)
}

// buildUnlikely wraps `!cond` in `$crate::intrinsics::unlikely(..)`.
func (c *assertContext) buildUnlikely(cond *syntax.Expr) *syntax.Expr {
	not := c.cx.Expr(c.span, &syntax.ExprUnary{Op: syntax.UnNot, Expr: cond})
	return c.cx.ExprCallIntrinsic(c.span, "unlikely", []*syntax.Expr{not})
}

// buildPanic is `panic!("Assertion failed: ...", __capture0, ...)`.
func (c *assertContext) buildPanic(exprStr string, panicPath syntax.Path) *syntax.Expr {
	msg := "Assertion failed: " + escapeToFmt(exprStr)
	if c.fmtString.Len() > 0 {
		msg += "\nWith captures:\n" + c.fmtString.String()
	}
	trees := []syntax.TokenTree{
		syntax.TokenJoint(syntax.NewLitToken(syntax.Lit{Kind: syntax.LitStr, Symbol: msg}, c.span)),
		syntax.TokenAlone(syntax.NewToken(syntax.TokComma, c.span)),
	}
	for _, cap := range c.captureDecls {
		trees = append(trees,
			syntax.TokenJoint(syntax.NewIdentToken(cap.ident.Name, syntax.IdentNormal, cap.ident.Span)),
			syntax.TokenAlone(syntax.NewToken(syntax.TokComma, c.span)))
	}
	return c.cx.Expr(c.span, &syntax.MacCall{Path: panicPath, Args: &syntax.DelimArgs{
		DSpan: syntax.DelimSpanFromSingle(c.span), Delim: syntax.Paren, Tokens: syntax.NewTokenStream(trees)}})
}

// manageCondExpr walks the condition and instruments the paths it may
// capture.
func (c *assertContext) manageCondExpr(e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.ExprAddrOf:
		c.withIsConsumed(k.Mut == syntax.MutMut, func() { c.manageCondExpr(k.Expr) })
	case *syntax.ExprArray:
		for _, x := range k.Elems {
			c.manageCondExpr(x)
		}
	case *syntax.ExprBinary:
		consumed := false
		switch k.Op.Kind {
		case syntax.BinAdd, syntax.BinAnd, syntax.BinBitAnd, syntax.BinBitOr, syntax.BinBitXor, syntax.BinDiv,
			syntax.BinMul, syntax.BinOr, syntax.BinRem, syntax.BinShl, syntax.BinShr, syntax.BinSub:
			consumed = true
		}
		c.withIsConsumed(consumed, func() {
			c.manageCondExpr(k.Lhs)
			c.manageCondExpr(k.Rhs)
		})
	case *syntax.ExprCall:
		for _, x := range k.Args {
			c.manageCondExpr(x)
		}
	case *syntax.ExprCast:
		c.manageCondExpr(k.Expr)
	case *syntax.ExprIf:
		c.manageCondExpr(k.Cond)
	case *syntax.ExprIndex:
		c.manageCondExpr(k.Expr)
		c.manageCondExpr(k.Index)
	case *syntax.ExprLet:
		c.manageCondExpr(k.Expr)
	case *syntax.ExprMatch:
		c.manageCondExpr(k.Scrutinee)
	case *syntax.MethodCall:
		for _, x := range k.Args {
			c.manageCondExpr(x)
		}
	case *syntax.ExprMove:
		c.manageCondExpr(k.Expr)
	case *syntax.ExprPath:
		if len(k.Path.Segments) == 1 {
			c.manageInitialCapture(e, k.Path.Segments[0].Ident)
		}
	case *syntax.ExprParen:
		c.manageCondExpr(k.Expr)
	case *syntax.ExprRange:
		if k.Start != nil {
			c.manageCondExpr(k.Start)
		}
		if k.End != nil {
			c.manageCondExpr(k.End)
		}
	case *syntax.ExprRepeat:
		c.manageCondExpr(k.Elem)
		c.manageCondExpr(k.Count.Value)
	case *syntax.StructExpr:
		for _, f := range k.Fields {
			c.manageCondExpr(f.Expr)
		}
		if k.Rest.Kind == syntax.StructRestBase {
			c.manageCondExpr(k.Rest.Base)
		}
	case *syntax.ExprTup:
		for _, x := range k.Elems {
			c.manageCondExpr(x)
		}
	case *syntax.ExprUnary:
		c.withIsConsumed(k.Op == syntax.UnNeg || k.Op == syntax.UnNot, func() { c.manageCondExpr(k.Expr) })
	}
	// Every other kind is not worth or cannot be captured.
}

// manageInitialCapture declares `__captureN` for a path seen for the first
// time and instruments e.
func (c *assertContext) manageInitialCapture(e *syntax.Expr, pathIdent base.Ident) {
	if c.paths[pathIdent.Key()] {
		return
	}
	c.fmtString.WriteString("  ")
	c.fmtString.WriteString(pathIdent.Name)
	c.fmtString.WriteString(" = {:?}\n")
	c.paths[pathIdent.Key()] = true

	cx := c.cx
	idx := len(c.captureDecls)
	id := ident("__capture"+strconv.Itoa(idx), c.span)
	init := cx.ExprCall(c.span, cx.ExprPath(cx.StdPath(c.span, "asserting", "Capture", "new")), nil)
	c.captureDecls = append(c.captureDecls, assertCapture{decl: cx.StmtLet(c.span, true, id.Name, init), ident: id})
	c.manageTryCapture(id, idx, e)
}

// manageTryCapture binds e to `__local_bindN` and replaces it by
// `*{ (&Wrapper(__local_bindN)).try_capture(&mut __captureN); __local_bindN }`
// (or `*__local_bindN`, capturing after failure, when not consumed).
func (c *assertContext) manageTryCapture(capture base.Ident, idx int, e *syntax.Expr) {
	cx := c.cx
	localBind := "__local_bind" + strconv.Itoa(idx)
	c.localBindDecls = append(c.localBindDecls, cx.StmtLet(c.span, false, localBind, cx.ExprAddrOf(c.span, CloneExpr(e))))
	wrapper := cx.ExprCall(c.span, cx.ExprPath(cx.StdPath(c.span, "asserting", "Wrapper")),
		[]*syntax.Expr{cx.ExprPath(cx.PathName(c.span, localBind))})
	captureRef := cx.Expr(c.span, &syntax.ExprAddrOf{Kind: syntax.BorrowRef, Mut: syntax.MutMut,
		Expr: cx.ExprPath(syntax.PathFromIdent(capture))})
	call := cx.ExprMethodCall(c.span, cx.ExprParen(c.span, cx.ExprAddrOf(c.span, wrapper)),
		ident("try_capture", c.span), []*syntax.Expr{captureRef})
	tryCapture := &syntax.Stmt{Span: call.Span, Kind: &syntax.StmtSemi{Expr: call}}
	localBindPath := cx.ExprPath(cx.PathName(c.span, localBind))
	var rslt *syntax.Expr
	if c.isConsumed {
		rslt = cx.ExprBlock(cx.Block(c.span, []*syntax.Stmt{tryCapture, cx.StmtExpr(localBindPath)}))
	} else {
		c.bestCaseCaptures = append(c.bestCaseCaptures, tryCapture)
		rslt = localBindPath
	}
	*e = *cx.ExprDeref(c.span, rslt)
}

func (c *assertContext) withIsConsumed(consumed bool, f func()) {
	prev := c.isConsumed
	c.isConsumed = consumed
	f()
	c.isConsumed = prev
}

// escapeToFmt is rustc's `escape_to_fmt`: every char through
// `char::escape_debug`, with `{` and `}` doubled.
func escapeToFmt(s string) string {
	var sb strings.Builder
	for _, ch := range s {
		switch ch {
		case 0:
			sb.WriteString(`\0`)
		case '\t':
			sb.WriteString(`\t`)
		case '\r':
			sb.WriteString(`\r`)
		case '\n':
			sb.WriteString(`\n`)
		case '\\', '"', '\'':
			sb.WriteByte('\\')
			sb.WriteRune(ch)
		case '{', '}':
			sb.WriteRune(ch)
			sb.WriteRune(ch)
		default:
			if unicode.Is(unicode.Mn, ch) || !(unicode.IsPrint(ch) || ch == ' ') {
				sb.WriteString(`\u{`)
				sb.WriteString(strconv.FormatInt(int64(ch), 16))
				sb.WriteByte('}')
			} else {
				sb.WriteRune(ch)
			}
		}
	}
	return sb.String()
}
