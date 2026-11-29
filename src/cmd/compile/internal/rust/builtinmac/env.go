package builtinmac

import (
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports env.rs: `env!` and `option_env!`, read from the
// environment rustc was invoked with for the crate (session.Crate.Env).
// The variables looked up are reported to the driver for dep-info.

// lookupEnv returns the value of var in the crate's environment.
func (cx *ExtCtxt) lookupEnv(name string) (string, bool) {
	v, ok := cx.Host.Crate().Env[name]
	cx.Host.RecordEnvDep(name, v, ok)
	return v, ok
}

// expandOptionEnv expands `option_env!("VAR")` to
// `$crate::option::Option::Some("value")` or
// `$crate::option::Option::None::<&'static str>`.
func expandOptionEnv(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	varExpr, err := cx.getSingleExprFromTTs(sp, ts, "option_env!")
	if err != nil {
		return nil, err
	}
	name, _, err := cx.ExprToString(varExpr, "argument must be a string literal")
	if err != nil {
		return nil, err
	}
	sp = cx.WithDefSiteCtxt(sp)
	value, ok := cx.lookupEnv(name)
	if !ok {
		lt := cx.Lifetime(sp, ident(syntax.KwStaticLifetime, sp))
		strRef := cx.TyRef(sp, cx.TyName(sp, "str"), &lt, syntax.MutNot)
		return EagerExpr(cx.ExprPath(cx.StdPathAll(sp, []string{"option", "Option", "None"},
			[]syntax.GenericArg{strRef}))), nil
	}
	return EagerExpr(cx.ExprCallGlobal(sp, cx.StdPath(sp, "option", "Option", "Some"),
		[]*syntax.Expr{cx.ExprStr(sp, value)})), nil
}

// expandEnv expands `env!("VAR")` / `env!("VAR", "message")` to the
// variable's value as a string literal.
func expandEnv(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	exprs, err := cx.getExprsFromTTs(ts)
	if err != nil {
		return nil, err
	}
	if len(exprs) == 0 || len(exprs) > 2 {
		return nil, errorf(sp, "`env!()` takes 1 or 2 arguments")
	}
	name, _, err := cx.ExprToString(exprs[0], "expected string literal")
	if err != nil {
		return nil, err
	}
	var customMsg string
	hasCustom := false
	if len(exprs) == 2 {
		customMsg, _, err = cx.ExprToString(exprs[1], "expected string literal")
		if err != nil {
			return nil, err
		}
		hasCustom = true
	}
	span := cx.WithDefSiteCtxt(sp)
	value, ok := cx.lookupEnv(name)
	if !ok {
		if hasCustom {
			return nil, errorf(span, "%s", customMsg)
		}
		return nil, errorf(span, "environment variable `%s` not defined at compile time", escapeDebug(name))
	}
	return EagerExpr(cx.ExprStr(span, value)), nil
}

// escapeDebug is Rust's `str::escape_debug` (close enough for messages).
func escapeDebug(s string) string {
	q := strconv.Quote(s)
	return strings.ReplaceAll(q[1:len(q)-1], `\"`, `"`)
}
