package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/from.rs.

// expandDerivingFrom derives `From<FieldTy>` for a struct with exactly one
// field: `fn from(value: FieldTy) -> Self { Self(value) }` (or
// `Self { field: value }`).
func expandDerivingFrom(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error {
	var field *syntax.FieldDef
	switch k := item.Kind.(type) {
	case *syntax.ItemStruct:
		if len(k.Data.Fields) != 1 {
			what := "no fields"
			if len(k.Data.Fields) > 1 {
				what = "multiple fields"
			}
			return errorf(span, "`#[derive(From)]` used on a struct with %s", what)
		}
		field = k.Data.Fields[0]
	case *syntax.ItemEnum:
		return errorf(span, "`#[derive(From)]` used on an enum")
	case *syntax.ItemUnion:
		return errorf(span, "`#[derive(From)]` used on a union")
	default:
		base.Bugf("Invalid derive(From) ADT input")
	}

	fromType := CloneTy(field.Ty)
	path := cx.StdPathAll(span, []string{"convert", "From"}, []syntax.GenericArg{CloneTy(fromType)})

	td := &traitDef{
		span:            span,
		path:            path,
		skipPathAsBound: true,
		methods: []*methodDef{{
			name:                      "from",
			generics:                  cx.EmptyGenerics(span),
			nonselfArgs:               []nonselfArg{{ty: fromType, name: "value"}},
			retTy:                     cx.TySelf(span),
			attributes:                []*syntax.Attribute{cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenInline})},
			fieldlessVariantsStrategy: defaultFieldless,
			combineSubstructure: func(cx *ExtCtxt, span base.Span, substr substructure) (blockOrExpr, error) {
				if substr.kind != subStaticStruct {
					base.Bugf("Invalid derive(From) ADT input")
				}
				selfKw := ident(syntax.KwSelfUpper, span)
				switch substr.vdata.Kind {
				case syntax.VariantStruct:
					// Self { field: value }
					return newExpr(cx.ExprStructIdent(span, selfKw, []*syntax.ExprField{
						cx.FieldImm(span, field.Ident, cx.ExprName(span, "value")),
					})), nil
				case syntax.VariantTuple:
					// Self(value)
					return newExpr(cx.ExprCallIdent(span, selfKw, []*syntax.Expr{cx.ExprName(span, "value")})), nil
				}
				base.Bugf("Invalid derive(From) ADT variant")
				return blockOrExpr{}, nil
			},
		}},
		isConst: isConst,
	}
	return td.expand(cx, item, push)
}
