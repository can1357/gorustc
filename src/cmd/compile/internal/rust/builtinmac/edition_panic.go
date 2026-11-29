package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports edition_panic.rs: the builtin halves of `core::panic!`,
// `std::panic!` and `unreachable!`, which dispatch on the edition.

// expandPanic expands to `$crate::panic::panic_2015!(...)` or
// `$crate::panic::panic_2021!(...)` depending on the edition (both
// `std_panic` and `core_panic`; `$crate` refers to the crate the macro is
// expanded from).
func expandPanic(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	mac := "panic_2015"
	if usePanic2021(cx, sp) {
		mac = "panic_2021"
	}
	return expandEditionPanic(cx, mac, sp, ts), nil
}

// expandUnreachable expands to `$crate::panic::unreachable_2015!(...)` or
// `$crate::panic::unreachable_2021!(...)` depending on the edition.
func expandUnreachable(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	mac := "unreachable_2015"
	if usePanic2021(cx, sp) {
		mac = "unreachable_2021"
	}
	return expandEditionPanic(cx, mac, sp, ts), nil
}

func expandEditionPanic(cx *ExtCtxt, mac string, sp base.Span, ts syntax.TokenStream) MacResult {
	sp = cx.WithCallSiteCtxt(sp)
	return EagerExpr(cx.ExprMacroCall(sp, cx.MacroCall(sp, cx.StdPath(sp, "panic", mac), syntax.Paren, ts)))
}

// usePanic2021 decides the panic edition of an invocation at span: the
// edition of the first expansion up the stack whose macro does not have
// `#[allow_internal_unstable(edition_panic)]` (so that e.g. `assert!` and
// `debug_assert!` use their caller's edition, not their definition's).
func usePanic2021(cx *ExtCtxt, span base.Span) bool {
	for {
		e := span.Ctxt.OuterExpn()
		d := e.ExpnData()
		if !e.IsRoot() && cx.Host.AllowInternalUnstable(e, "edition_panic") {
			span = d.CallSite
			continue
		}
		if e.IsRoot() {
			// The root expansion's edition is the edition of the code
			// written in the file.
			return cx.spanEdition(span) >= base.Edition2021
		}
		return d.Edition >= base.Edition2021
	}
}
