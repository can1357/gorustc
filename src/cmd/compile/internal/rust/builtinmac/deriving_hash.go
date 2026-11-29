package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/hash.rs.

// expandDerivingHash derives Hash: `fn hash<__H: Hasher>(&self, state: &mut
// __H)` hashing the discriminant (for enums with several variants) and
// every field.
func expandDerivingHash(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error {
	path := cx.StdPath(span, "hash", "Hash")
	arg := cx.TyName(span, "__H")
	param := cx.TyParam(ident("__H", span), []syntax.GenericBound{cx.TraitBound(cx.StdPath(span, "hash", "Hasher"), false)}, nil)
	generics := syntax.Generics{
		Params:      []*syntax.GenericParam{param},
		WhereClause: syntax.WhereClause{Span: span},
		Span:        span,
	}
	td := &traitDef{
		span:                     span,
		path:                     path,
		needsCopyAsBoundIfPacked: true,
		methods: []*methodDef{{
			name:                      "hash",
			generics:                  generics,
			explicitSelf:              true,
			nonselfArgs:               []nonselfArg{{ty: cx.TyRef(span, arg, nil, syntax.MutMut), name: "state"}},
			retTy:                     cx.TyUnit(span),
			attributes:                []*syntax.Attribute{cx.GeneratedAttr(span, syntax.GeneratedAttr{Kind: syntax.GenInline})},
			fieldlessVariantsStrategy: unifyFieldless,
			combineSubstructure:       hashSubstructure,
		}},
		isConst: isConst,
	}
	return td.expand(cx, item, push)
}

// hashSubstructure is rustc's `hash_substructure`.
func hashSubstructure(cx *ExtCtxt, span base.Span, substr substructure) (blockOrExpr, error) {
	callHash := func(span base.Span, expr *syntax.Expr) *syntax.Stmt {
		hashPath := cx.ExprPath(cx.StdPath(span, "hash", "Hash", "hash"))
		return cx.StmtExpr(cx.ExprCall(span, hashPath, []*syntax.Expr{expr, cx.ExprName(span, "state")}))
	}
	switch substr.kind {
	case subStruct, subEnumMatching:
		stmts := make([]*syntax.Stmt, len(substr.fields))
		for i, f := range substr.fields {
			stmts[i] = callHash(f.span, f.selfExpr)
		}
		return newMixed(stmts, nil), nil
	case subEnumDiscr:
		stmts := []*syntax.Stmt{callHash(span, cx.ExprAddrOf(span, callDiscriminantValue(cx, span, syntax.KwSelfLower)))}
		return newMixed(stmts, substr.matchExpr), nil
	}
	base.Bugf("unexpected substructure in `derive(Hash)`")
	return blockOrExpr{}, nil
}
