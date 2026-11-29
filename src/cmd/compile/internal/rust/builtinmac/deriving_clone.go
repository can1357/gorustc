package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/clone.rs.

// expandDerivingClone derives Clone. The simple form
// `fn clone(&self) -> Self { *self }` (with AssertParamIsClone
// assertions) is used when the type also derives Copy and has no type
// parameters, and for unions; it comes with an `unsafe impl TrivialClone`.
func expandDerivingClone(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error {
	var bounds []syntax.Path
	var combine combineSubstructureFunc
	var isSimple bool
	switch k := item.Kind.(type) {
	case *syntax.ItemStruct, *syntax.ItemEnum:
		params := syntax.ItemGenerics(k).Params
		hasDeriveCopy := cx.Host.HasDeriveCopy(cx.Host.CurrentExpansion().ExpnData().Parent)
		hasTyParam := false
		for _, p := range params {
			if _, ok := p.Kind.(*syntax.GenericParamType); ok {
				hasTyParam = true
				break
			}
		}
		if hasDeriveCopy && !hasTyParam {
			isSimple = true
			combine = func(cx *ExtCtxt, s base.Span, sub substructure) (blockOrExpr, error) {
				return csCloneSimple(cx, s, sub, false), nil
			}
		} else {
			typeIdent := itemIdent(item)
			combine = func(cx *ExtCtxt, s base.Span, sub substructure) (blockOrExpr, error) {
				return csClone(cx, s, sub, typeIdent), nil
			}
		}
	case *syntax.ItemUnion:
		bounds = []syntax.Path{cx.StdPath(span, "marker", "Copy")}
		isSimple = true
		combine = func(cx *ExtCtxt, s base.Span, sub substructure) (blockOrExpr, error) {
			return csCloneSimple(cx, s, sub, true), nil
		}
	default:
		base.Bugf("`derive(Clone)` on wrong item kind")
	}

	// A clone that just copies the value also implements TrivialClone,
	// which enables library optimizations.
	if isSimple {
		trivialBounds := make([]syntax.Path, len(bounds))
		for i := range bounds {
			trivialBounds[i] = ClonePath(&bounds[i])
		}
		trivialDef := &traitDef{
			span:                     span,
			path:                     cx.StdPath(span, "clone", "TrivialClone"),
			needsCopyAsBoundIfPacked: true,
			additionalBounds:         trivialBounds,
			supportsUnions:           true,
			isConst:                  isConst,
			safety:                   syntax.Safety{Kind: syntax.SafetyUnsafe},
			// TrivialClone is not an API guarantee.
			undocumented: true,
		}
		if err := trivialDef.expand(cx, item, push); err != nil {
			return err
		}
	}

	td := &traitDef{
		span:                     span,
		path:                     cx.StdPath(span, "clone", "Clone"),
		needsCopyAsBoundIfPacked: true,
		additionalBounds:         bounds,
		supportsUnions:           true,
		methods: []*methodDef{{
			name:                      "clone",
			generics:                  cx.EmptyGenerics(span),
			explicitSelf:              true,
			retTy:                     cx.TySelf(span),
			attributes:                []*syntax.Attribute{cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenInline})},
			fieldlessVariantsStrategy: defaultFieldless,
			combineSubstructure:       combine,
		}},
		isConst: isConst,
	}
	return td.expandExt(cx, item, push, isSimple)
}

// csCloneSimple is rustc's `cs_clone_simple`.
func csCloneSimple(cx *ExtCtxt, traitSpan base.Span, substr substructure, isUnion bool) blockOrExpr {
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
			stmts = assertTyBounds(cx, stmts, CloneTy(field.Ty), field.Span, "clone", "AssertParamIsClone")
		}
	}

	if isUnion {
		// A single assertion that the union is Copy.
		selfTy := cx.TySelf(base.Span{})
		stmts = assertTyBounds(cx, stmts, selfTy, traitSpan, "clone", "AssertParamIsCopy")
	} else {
		switch substr.kind {
		case subStaticStruct:
			processVariant(substr.vdata)
		case subStaticEnum:
			for _, v := range substr.enumDef.Variants {
				processVariant(&v.Data)
			}
		default:
			base.Bugf("unexpected substructure in simple `derive(Clone)`")
		}
	}
	return newMixed(stmts, cx.ExprDeref(traitSpan, cx.ExprSelf(traitSpan)))
}

// csClone is rustc's `cs_clone`. The constructor is named by the type's
// identifier rather than `Self` (rust-lang/rust#163800).
func csClone(cx *ExtCtxt, traitSpan base.Span, substr substructure, typeIdent base.Ident) blockOrExpr {
	subcall := func(field fieldInfo) *syntax.Expr {
		return cx.ExprCallGlobal(field.span, cx.StdPath(field.span, "clone", "Clone", "clone"), []*syntax.Expr{field.selfExpr})
	}

	var ctorPath syntax.Path
	var vdata *syntax.VariantData
	switch substr.kind {
	case subStruct:
		ctorPath = cx.Path(traitSpan, typeIdent)
		vdata = substr.vdata
	case subEnumMatching:
		ctorPath = cx.Path(traitSpan, typeIdent, substr.variant.Ident)
		vdata = &substr.variant.Data
	default:
		base.Bugf("unexpected substructure in `derive(Clone)`")
	}
	allFields := substr.fields

	var expr *syntax.Expr
	switch vdata.Kind {
	case syntax.VariantStruct:
		fields := make([]*syntax.ExprField, len(allFields))
		for i, f := range allFields {
			fields[i] = cx.FieldImm(f.span, f.name, subcall(f))
		}
		expr = cx.ExprStruct(traitSpan, ctorPath, fields)
	case syntax.VariantTuple:
		subcalls := make([]*syntax.Expr, len(allFields))
		for i, f := range allFields {
			subcalls[i] = subcall(f)
		}
		expr = cx.ExprCall(traitSpan, cx.ExprPath(ctorPath), subcalls)
	default:
		expr = cx.ExprPath(ctorPath)
	}
	return newExpr(expr)
}
