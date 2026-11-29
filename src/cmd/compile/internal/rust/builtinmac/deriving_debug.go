package builtinmac

import (
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/debug.rs. rustc's
// `-Zfmt-debug` option does not exist in gorustc: the output is always
// rustc's default (`full`).

// expandDerivingDebug derives Debug.
func expandDerivingDebug(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error {
	// &mut ::core::fmt::Formatter
	fmtr := cx.TyRef(span, cx.TyPath(cx.StdPath(span, "fmt", "Formatter")), nil, syntax.MutMut)

	allFieldless := false
	if e, ok := item.Kind.(*syntax.ItemEnum); ok && len(e.Def.Variants) > 1 {
		allFieldless = true
		for _, v := range e.Def.Variants {
			if len(v.Data.Fields) != 0 {
				allFieldless = false
				break
			}
		}
	}

	typeIdent := itemIdent(item)
	td := &traitDef{
		span:                     span,
		path:                     cx.StdPath(span, "fmt", "Debug"),
		needsCopyAsBoundIfPacked: true,
		methods: []*methodDef{{
			name:                      "fmt",
			generics:                  cx.EmptyGenerics(span),
			explicitSelf:              true,
			nonselfArgs:               []nonselfArg{{ty: fmtr, name: "f"}},
			retTy:                     cx.TyPath(cx.StdPath(span, "fmt", "Result")),
			attributes:                []*syntax.Attribute{cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenInline})},
			fieldlessVariantsStrategy: defaultFieldless,
			combineSubstructure: func(cx *ExtCtxt, span base.Span, substr substructure) (blockOrExpr, error) {
				return showSubstructure(cx, span, substr, typeIdent), nil
			},
		}},
		isConst: isConst,
	}
	return td.expandExt(cx, item, push, allFieldless)
}

// debugCutoff is the number of fields handled by the
// `debug_{struct,tuple}_fieldN_finish` methods.
const debugCutoff = 5

// showSubstructure is rustc's `show_substructure`.
func showSubstructure(cx *ExtCtxt, span base.Span, substr substructure, typeIdent base.Ident) blockOrExpr {
	var id base.Ident
	var vdata *syntax.VariantData
	switch substr.kind {
	case subStruct:
		id, vdata = typeIdent, substr.vdata
	case subEnumMatching:
		id, vdata = substr.variant.Ident, &substr.variant.Data
	case subStaticEnum:
		return showFieldlessEnum(cx, span, substr.enumDef, typeIdent)
	default:
		base.Bugf("unexpected substructure in `derive(Debug)`")
	}
	fields := substr.fields

	exprName := func() *syntax.Expr { return cx.ExprStr(span, id.Name) }
	fmtExpr := cx.ExprName(span, "f")

	isStruct := vdata.Kind == syntax.VariantStruct

	n := len(fields)
	exprForField := func(field fieldInfo, index int) *syntax.Expr {
		if index < n-1 {
			return field.selfExpr
		}
		// Only the last field may be unsized; it needs an extra
		// indirection.
		return cx.ExprAddrOf(field.span, field.selfExpr)
	}

	switch {
	case n == 0:
		fnPathWriteStr := cx.StdPath(span, "fmt", "Formatter", "write_str")
		return newExpr(cx.ExprCallGlobal(span, fnPathWriteStr, []*syntax.Expr{fmtExpr, exprName()}))
	case n <= debugCutoff:
		debug := "debug_struct_field" + strconv.Itoa(n) + "_finish"
		fnPathDebug := cx.StdPath(span, "fmt", "Formatter", debug)
		args := make([]*syntax.Expr, 0, 2+n)
		args = append(args, fmtExpr)
		if isStruct {
			var names strings.Builder
			names.WriteString(id.Name)
			for _, f := range fields {
				names.WriteByte(' ')
				names.WriteString(f.name.Name)
			}
			args = append(args, cx.ExprStr(span, names.String()))
		} else {
			args = append(args, exprName())
		}
		for i, f := range fields {
			args = append(args, exprForField(f, i))
		}
		return newExpr(cx.ExprCallGlobal(span, fnPathDebug, args))
	}

	// Enough fields that the any-length method is needed.
	var names strings.Builder
	if isStruct {
		names.WriteString(id.Name)
	}
	valueExprs := make([]*syntax.Expr, 0, n)
	for i, f := range fields {
		if isStruct {
			names.WriteByte(' ')
			names.WriteString(f.name.Name)
		}
		valueExprs = append(valueExprs, exprForField(f, i))
	}

	// `let names: &'static _ = "StructName field1 field2";`
	var namesLet *syntax.Stmt
	if isStruct {
		ltStatic := cx.LifetimeStatic(span)
		tyStaticRef := cx.TyRef(span, cx.TyInfer(span), &ltStatic, syntax.MutNot)
		namesLet = cx.StmtLetTy(span, false, "names", tyStaticRef, cx.ExprStr(span, names.String()))
	}

	// `let values: &[&dyn Debug] = &[&&self.field1, &&self.field2];`
	pathDebug := cx.StdPath(span, "fmt", "Debug")
	tyDynDebug := cx.Ty(span, &syntax.TyTraitObject{
		Bounds: []syntax.GenericBound{cx.TraitBound(pathDebug, false)},
		Syntax: syntax.TraitObjectDyn,
	})
	tySlice := cx.Ty(span, &syntax.TySlice{Elem: cx.TyRef(span, tyDynDebug, nil, syntax.MutNot)})
	valuesLet := cx.StmtLetTy(span, false, "values", cx.TyRef(span, tySlice, nil, syntax.MutNot), cx.ExprArrayRef(span, valueExprs))

	// `fmt::Formatter::debug_struct_fields_finish(f, names, values)`
	fnPathDebugInternal := cx.StdPath(span, "fmt", "Formatter", "debug_struct_fields_finish")

	nameArg := exprName
	if isStruct {
		nameArg = func() *syntax.Expr { return cx.ExprName(span, "names") }
	}
	args := []*syntax.Expr{fmtExpr, nameArg(), cx.ExprName(span, "values")}
	expr := cx.ExprCallGlobal(span, fnPathDebugInternal, args)

	stmts := []*syntax.Stmt{valuesLet}
	if isStruct {
		stmts = []*syntax.Stmt{namesLet, valuesLet}
	}
	return newMixed(stmts, expr)
}

// fieldlessVariantPat is the pattern `Type::Variant` (`()`/`{}` forms
// included) of a fieldless variant.
func fieldlessVariantPat(cx *ExtCtxt, span base.Span, typeIdent base.Ident, v *syntax.Variant) *syntax.Pat {
	variantPath := cx.Path(span, typeIdent, v.Ident)
	switch v.Data.Kind {
	case syntax.VariantTuple:
		return cx.PatTupleStruct(span, variantPath, nil)
	case syntax.VariantStruct:
		return cx.PatStruct(span, variantPath, nil)
	}
	return cx.PatPath(span, variantPath)
}

// showFieldlessEnum is rustc's `show_fieldless_enum`:
// `Formatter::write_str(f, match self { A::A => "A", ... })`.
func showFieldlessEnum(cx *ExtCtxt, span base.Span, def *syntax.EnumDef, typeIdent base.Ident) blockOrExpr {
	if e := showFieldlessEnumConcatStr(cx, span, def, typeIdent); e != nil {
		return newExpr(e)
	}
	fmtExpr := cx.ExprName(span, "f")
	arms := make([]*syntax.Arm, len(def.Variants))
	for i, v := range def.Variants {
		arms[i] = cx.Arm(span, fieldlessVariantPat(cx, span, typeIdent, v), cx.ExprStr(span, v.Ident.Name))
	}
	name := cx.ExprMatch(span, cx.ExprSelf(span), arms)
	fnPathWriteStr := cx.StdPath(span, "fmt", "Formatter", "write_str")
	return newExpr(cx.ExprCallGlobal(span, fnPathWriteStr, []*syntax.Expr{fmtExpr, name}))
}

// debugConcatThreshold is the minimum variant count for which fieldless
// enums index into one concatenated string of variant names.
const debugConcatThreshold = 5

// showFieldlessEnumConcatStr is rustc's `show_fieldless_enum_concat_str`:
// `Formatter::debug_c_like_enum_write_str(f, "A B C", match self { A::A =>
// 0usize, ... })`; nil below the threshold.
func showFieldlessEnumConcatStr(cx *ExtCtxt, span base.Span, def *syntax.EnumDef, typeIdent base.Ident) *syntax.Expr {
	if len(def.Variants) < debugConcatThreshold {
		return nil
	}
	fmtExpr := cx.ExprName(span, "f")
	var names strings.Builder
	arms := make([]*syntax.Arm, len(def.Variants))
	for i, v := range def.Variants {
		offset := names.Len()
		names.WriteString(v.Ident.Name)
		if i != len(def.Variants)-1 {
			names.WriteByte(' ')
		}
		arms[i] = cx.Arm(span, fieldlessVariantPat(cx, span, typeIdent, v), cx.ExprUsize(span, uint64(offset)))
	}
	namesStrBody := cx.ExprStr(span, names.String())
	variantIndexExpr := cx.ExprMatch(span, cx.ExprSelf(span), arms)
	fnPath := cx.StdPath(span, "fmt", "Formatter", "debug_c_like_enum_write_str")
	return cx.ExprCallGlobal(span, fnPath, []*syntax.Expr{fmtExpr, namesStrBody, variantIndexExpr})
}
