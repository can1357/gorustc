package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/eq.rs.

// expandDerivingEq derives Eq with the hidden `assert_fields_are_eq`
// method holding AssertParamIsEq assertions for the field types.
func expandDerivingEq(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error {
	span = cx.WithDefSiteCtxt(span)
	td := &traitDef{
		span:                     span,
		path:                     cx.StdPath(span, "cmp", "Eq"),
		needsCopyAsBoundIfPacked: true,
		supportsUnions:           true,
		methods: []*methodDef{{
			name:         "assert_fields_are_eq",
			generics:     cx.EmptyGenerics(span),
			explicitSelf: true,
			retTy:        cx.TyUnit(span),
			// The method is never called; `#[inline]` avoids codegen for it.
			attributes: []*syntax.Attribute{
				cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenInline}),
				cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenDocHidden}),
				cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenCoverageOff}),
			},
			fieldlessVariantsStrategy: unifyFieldless,
			combineSubstructure:       csTotalEqAssert,
		}},
		isConst: isConst,
	}
	return td.expandExt(cx, item, push, true)
}

// csTotalEqAssert is rustc's `cs_total_eq_assert`.
func csTotalEqAssert(cx *ExtCtxt, traitSpan base.Span, substr substructure) (blockOrExpr, error) {
	var stmts []*syntax.Stmt
	seenTypeNames := map[string]bool{}
	processVariant := func(variant *syntax.VariantData) {
		for _, field := range variant.Fields {
			// Only assertions for simple type names are deduplicated.
			if name, ok := tySimplePath(field.Ty); ok {
				if seenTypeNames[name] {
					continue
				}
				seenTypeNames[name] = true
			}
			stmts = assertTyBounds(cx, stmts, CloneTy(field.Ty), field.Span, "cmp", "AssertParamIsEq")
		}
	}
	switch substr.kind {
	case subStaticStruct:
		processVariant(substr.vdata)
	case subStaticEnum:
		for _, v := range substr.enumDef.Variants {
			processVariant(&v.Data)
		}
	default:
		base.Bugf("unexpected substructure in `derive(Eq)`")
	}
	return newStmts(stmts), nil
}
