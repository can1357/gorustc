package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/copy.rs and
// const_param_ty.rs: marker trait impls without methods.

// expandDerivingCopy derives Copy.
func expandDerivingCopy(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error {
	td := &traitDef{
		span:           span,
		path:           cx.StdPath(span, "marker", "Copy"),
		supportsUnions: true,
		isConst:        isConst,
	}
	return td.expand(cx, item, push)
}

// expandDerivingConstParamTy derives ConstParamTy (the trait
// `ConstParamTy_`, with an additional `Eq` bound).
func expandDerivingConstParamTy(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error {
	td := &traitDef{
		span:             span,
		path:             cx.StdPath(span, "marker", "ConstParamTy_"),
		additionalBounds: []syntax.Path{cx.StdPath(span, "cmp", "Eq")},
		isConst:          isConst,
	}
	return td.expand(cx, item, push)
}
