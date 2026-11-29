package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/partial_ord.rs and
// ord.rs.

// expandDerivingPartialOrd derives PartialOrd. When the type also derives
// Ord and has no type parameters, `partial_cmp` is
// `Some(Ord::cmp(self, other))`.
func expandDerivingPartialOrd(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error {
	orderingTy := cx.TyPath(cx.StdPath(span, "cmp", "Ordering"))
	retTy := cx.TyPath(cx.StdPathAll(span, []string{"option", "Option"}, []syntax.GenericArg{orderingTy}))

	discrThenData := discrDataOrder(item)

	hasDeriveOrd := cx.Host.HasDeriveOrd(cx.Host.CurrentExpansion().ExpnData().Parent)
	isSimple := false
	switch k := item.Kind.(type) {
	case *syntax.ItemStruct:
		// Unit structs get the default code, which is better.
		if k.Data.Kind != syntax.VariantUnit {
			isSimple = hasDeriveOrd && !hasTypeParam(&k.Generics)
		}
	case *syntax.ItemEnum:
		// So do zero-variant and single unit variant enums.
		if len(k.Def.Variants) != 0 && !(len(k.Def.Variants) == 1 && k.Def.Variants[0].Data.Kind == syntax.VariantUnit) {
			isSimple = hasDeriveOrd && !hasTypeParam(&k.Generics)
		}
	}

	var combine combineSubstructureFunc
	if isSimple {
		combine = func(cx *ExtCtxt, span base.Span, _ substructure) (blockOrExpr, error) {
			return csPartialCmpSimple(cx, span, cx.ExprName(span, "other")), nil
		}
	} else {
		combine = func(cx *ExtCtxt, span base.Span, substr substructure) (blockOrExpr, error) {
			return newExpr(cmpBody(cx, span, substr, discrThenData, ordlikePartialOrd)), nil
		}
	}

	td := &traitDef{
		span:                     span,
		path:                     cx.StdPath(span, "cmp", "PartialOrd"),
		needsCopyAsBoundIfPacked: true,
		methods: []*methodDef{{
			name:                      "partial_cmp",
			generics:                  cx.EmptyGenerics(span),
			explicitSelf:              true,
			nonselfArgs:               []nonselfArg{{ty: cx.TySelfRef(span), name: "other"}},
			hasOtherSelflikeArg:       true,
			retTy:                     retTy,
			attributes:                []*syntax.Attribute{cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenInline})},
			fieldlessVariantsStrategy: unifyFieldless,
			combineSubstructure:       combine,
		}},
		isConst: isConst,
	}
	return td.expandExt(cx, item, push, isSimple)
}

// expandDerivingOrd derives Ord.
func expandDerivingOrd(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error {
	discrThenData := discrDataOrder(item)
	td := &traitDef{
		span:                     span,
		path:                     cx.StdPath(span, "cmp", "Ord"),
		needsCopyAsBoundIfPacked: true,
		methods: []*methodDef{{
			name:                      "cmp",
			generics:                  cx.EmptyGenerics(span),
			explicitSelf:              true,
			nonselfArgs:               []nonselfArg{{ty: cx.TySelfRef(span), name: "other"}},
			hasOtherSelflikeArg:       true,
			retTy:                     cx.TyPath(cx.StdPath(span, "cmp", "Ordering")),
			attributes:                []*syntax.Attribute{cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenInline})},
			fieldlessVariantsStrategy: unifyFieldless,
			combineSubstructure: func(cx *ExtCtxt, span base.Span, substr substructure) (blockOrExpr, error) {
				return newExpr(cmpBody(cx, span, substr, discrThenData, ordlikeOrd)), nil
			},
		}},
		isConst: isConst,
	}
	return td.expand(cx, item, push)
}

// hasTypeParam reports whether g declares a type parameter.
func hasTypeParam(g *syntax.Generics) bool {
	for _, p := range g.Params {
		if _, ok := p.Kind.(*syntax.GenericParamType); ok {
			return true
		}
	}
	return false
}

// discrDataOrder is rustc's `discr_data_order`: whether the discriminants
// are compared before the variant data (true for structs and enums
// without data, false when it gives better code for the enum's layout).
func discrDataOrder(item *syntax.Item) bool {
	e, ok := item.Kind.(*syntax.ItemEnum)
	if !ok {
		return true
	}
	dataful := make([]bool, len(e.Def.Variants))
	count := 0
	for i, v := range e.Def.Variants {
		dataful[i] = len(v.Data.Fields) != 0
		if dataful[i] {
			count++
		}
	}
	switch {
	case count == 0:
		return true
	case count <= 2:
		return false
	}
	for i := range len(dataful) - 1 {
		if !dataful[i] {
			continue
		}
		for j, d := range dataful[i+1:] {
			if d {
				if j >= 2 {
					return true
				}
				break
			}
		}
	}
	return false
}

// csPartialCmpSimple is rustc's `cs_partial_cmp_simple`:
// `Some(Ord::cmp(self, other))`.
func csPartialCmpSimple(cx *ExtCtxt, span base.Span, otherExpr *syntax.Expr) blockOrExpr {
	ordCmpPath := cx.StdPath(span, "cmp", "Ord", "cmp")
	cmpExpr := cx.ExprCallGlobal(span, ordCmpPath, []*syntax.Expr{cx.ExprSelf(span), otherExpr})
	return newExpr(cx.ExprSome(span, cmpExpr))
}

// ordlikeDerive is rustc's OrdlikeDerive.
type ordlikeDerive uint8

const (
	ordlikePartialOrd ordlikeDerive = iota
	ordlikeOrd
)

// cmpBody is rustc's `cmp_body`: field comparisons chained by matches on
// `Ordering::Equal` (wrapped in `Some` for PartialOrd), with the enum
// discriminant comparison either first or in the default arm of the
// variant match.
func cmpBody(cx *ExtCtxt, span base.Span, substr substructure, discrThenData bool, derive ordlikeDerive) *syntax.Expr {
	isPartialOrd := derive == ordlikePartialOrd
	methodPath := []string{"cmp", "Ord", "cmp"}
	if isPartialOrd {
		methodPath = []string{"cmp", "PartialOrd", "partial_cmp"}
	}
	equalPath := cx.StdPath(span, "cmp", "Ordering", "Equal")

	// combine is
	//     match expr2 { Some(Ordering::Equal) => expr1, cmp => cmp }
	// or, when the data is matched first, expr2 placed in the wildcard arm
	// of the variant match expr1.
	combine := func(span base.Span, expr1, expr2 *syntax.Expr) *syntax.Expr {
		if !discrThenData {
			if m, ok := expr1.Kind.(*syntax.ExprMatch); ok && len(m.Arms) > 0 {
				last := m.Arms[len(m.Arms)-1]
				if _, ok := last.Pat.Kind.(*syntax.PatWild); ok {
					last.Body = expr2
					return expr1
				}
			}
		}
		eqPat := cx.PatPath(span, ClonePath(&equalPath))
		if isPartialOrd {
			eqPat = cx.PatSome(span, eqPat)
		}
		eqArm := cx.Arm(span, eqPat, expr1)
		neqArm := cx.Arm(span, cx.PatName(span, "cmp"), cx.ExprName(span, "cmp"))
		return cx.ExprMatch(span, expr2, []*syntax.Arm{eqArm, neqArm})
	}

	switch substr.kind {
	case subEnumMatching, subStruct:
		var old *syntax.Expr
		for i := len(substr.fields) - 1; i >= 0; i-- {
			field := &substr.fields[i]
			if field.otherSelflikeExpr == nil {
				base.Bugf("not exactly 2 arguments in `derive`")
			}
			args := []*syntax.Expr{field.selfExpr, field.otherSelflikeExpr}
			n := cx.ExprCallGlobal(field.span, cx.StdPath(field.span, methodPath...), args)
			if old != nil {
				old = combine(field.span, old, n)
			} else {
				old = n
			}
		}
		if old != nil {
			return old
		}
		// A struct or variant without fields.
		expr := cx.ExprPath(equalPath)
		if isPartialOrd {
			expr = cx.ExprSome(span, expr)
		}
		return expr
	case subEnumDiscr:
		selfExpr := cx.ExprAddrOf(span, callDiscriminantValue(cx, span, syntax.KwSelfLower))
		otherExpr := cx.ExprAddrOf(span, callDiscriminantValue(cx, span, "other"))
		discrCheckExpr := cx.ExprCallGlobal(span, cx.StdPath(span, methodPath...), []*syntax.Expr{selfExpr, otherExpr})
		if substr.matchExpr != nil {
			return combine(span, substr.matchExpr, discrCheckExpr)
		}
		return discrCheckExpr
	}
	base.Bugf("unexpected substructure in `derive`")
	return nil
}
