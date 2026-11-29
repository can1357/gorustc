package builtinmac

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

func TestAssertGolden(t *testing.T) { runFormatAsmGoldens(t, "assert") }

func TestAssertErrors(t *testing.T) {
	for _, c := range []struct{ args, msg string }{
		{``, "macro requires a boolean expression as an argument"},
		{`x;`, "macro requires an expression as an argument"},
		{`x "msg"`, "unexpected string literal"},
	} {
		_, _, err := expandFmt(t, "assert", c.args)
		if e, ok := err.(*Error); !ok || e.Msg != c.msg {
			t.Errorf("assert!(%s): got %v, want %q", c.args, err, c.msg)
		}
	}
}

// TestAssertHygiene checks the call-site context of the generated `if` and
// the dummy span of the message literal.
func TestAssertHygiene(t *testing.T) {
	_, e, err := expandFmt(t, "assert", `x > 0`)
	if err != nil {
		t.Fatal(err)
	}
	outer := e.Span.Ctxt.OuterExpn()
	if !outer.ExpnData().Kind.IsMacro(base.MacroBang, "assert") ||
		e.Span.WithCtxt(base.RootCtxt).WithCallSiteCtxt(outer).Ctxt != e.Span.Ctxt {
		t.Errorf("if expression span is not call-site of the expansion")
	}
	call := e.Kind.(*syntax.ExprIf).Then.Stmts[0].Kind.(*syntax.StmtExpr).Expr.Kind.(*syntax.ExprCall)
	if lit := call.Args[0]; !lit.Span.IsDummy() {
		t.Errorf("message literal span %v, want dummy", lit.Span)
	}
}
