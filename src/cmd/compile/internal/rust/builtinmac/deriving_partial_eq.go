package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/partial_eq.rs.

// expandDerivingPartialEq derives PartialEq (only `eq`; the default `ne`
// suffices) together with a StructuralPartialEq impl carrying the same
// bounds.
func expandDerivingPartialEq(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error {
	structural := &traitDef{
		span:            span,
		path:            cx.StdPath(span, "marker", "StructuralPartialEq"),
		skipPathAsBound: true,
		// The StructuralPartialEq impl must have the same bounds as the
		// PartialEq impl (rust-lang/rust#147714).
		additionalBounds: []syntax.Path{cx.StdPath(span, "cmp", "PartialEq")},
		// Unions are rejected by the PartialEq impl below.
		supportsUnions: true,
	}
	if err := structural.expand(cx, item, push); err != nil {
		return err
	}

	td := &traitDef{
		span:                     span,
		path:                     cx.StdPath(span, "cmp", "PartialEq"),
		needsCopyAsBoundIfPacked: true,
		methods: []*methodDef{{
			name:                      "eq",
			generics:                  cx.EmptyGenerics(span),
			explicitSelf:              true,
			nonselfArgs:               []nonselfArg{{ty: cx.TySelfRef(span), name: "other"}},
			hasOtherSelflikeArg:       true,
			retTy:                     cx.TyName(span, "bool"),
			attributes:                []*syntax.Attribute{cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenInline})},
			fieldlessVariantsStrategy: unifyFieldless,
			combineSubstructure:       getSubstructureEqualityExpr,
		}},
		isConst: isConst,
	}
	return td.expand(cx, item, push)
}

// getSubstructureEqualityExpr is rustc's
// `get_substructure_equality_expr`: the `&&` chain of field comparisons,
// fields whose type names a scalar primitive first; for enums the
// discriminant comparison comes first.
func getSubstructureEqualityExpr(cx *ExtCtxt, span base.Span, substr substructure) (blockOrExpr, error) {
	switch substr.kind {
	case subEnumMatching, subStruct:
		var acc *syntax.Expr
		combine := func(field *fieldInfo) {
			if field.otherSelflikeExpr == nil {
				base.Bugf("not exactly 2 arguments in `derive(PartialEq)`")
			}
			rhs := cx.ExprBinary(field.span, syntax.BinEq,
				wrapBlockExpr(cx, peelRefsExpr(field.selfExpr)),
				wrapBlockExpr(cx, peelRefsExpr(field.otherSelflikeExpr)))
			if acc == nil {
				acc = rhs
			} else {
				acc = cx.ExprBinary(field.span, syntax.BinAnd, acc, rhs)
			}
		}
		for i := range substr.fields {
			if substr.fields[i].maybeScalar {
				combine(&substr.fields[i])
			}
		}
		for i := range substr.fields {
			if !substr.fields[i].maybeScalar {
				combine(&substr.fields[i])
			}
		}
		if acc == nil {
			acc = cx.ExprBool(span, true)
		}
		return newExpr(acc), nil
	case subEnumDiscr:
		selfExpr := callDiscriminantValue(cx, span, syntax.KwSelfLower)
		otherExpr := callDiscriminantValue(cx, span, "other")
		lhs := cx.ExprBinary(span, syntax.BinEq, selfExpr, otherExpr)
		if substr.matchExpr == nil {
			return newExpr(lhs), nil
		}
		return newExpr(cx.ExprBinary(span, syntax.BinAnd, lhs, substr.matchExpr)), nil
	}
	base.Bugf("unexpected substructure in `derive(PartialEq)`")
	return blockOrExpr{}, nil
}

// peelRefsExpr is rustc's `peel_refs` on expressions: strips leading
// immutable `&`.
func peelRefsExpr(e *syntax.Expr) *syntax.Expr {
	for {
		a, ok := e.Kind.(*syntax.ExprAddrOf)
		if !ok || a.Kind != syntax.BorrowRef || a.Mut != syntax.MutNot {
			return e
		}
		e = a.Expr
	}
}

// wrapBlockExpr is rustc's `wrap_block_expr`: a block expression is
// parenthesized.
func wrapBlockExpr(cx *ExtCtxt, e *syntax.Expr) *syntax.Expr {
	if _, ok := e.Kind.(*syntax.ExprBlock); ok {
		return cx.ExprParen(e.Span, e)
	}
	return e
}
