package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/deriving/mod.rs: the
// BuiltinDerive wrapper shared by every builtin derive and the small
// expression helpers the derives use.

// builtinDeriveFn is rustc's BuiltinDeriveFn: it derives an impl for item
// (a struct, enum or union) and hands each produced item to push.
type builtinDeriveFn func(cx *ExtCtxt, span base.Span, item *syntax.Item, push func(*syntax.Item), isConst bool) error

// derivingBuiltins returns the builtin derives, as rustc's
// `register_derive!` registers them.
func derivingBuiltins() []*Builtin {
	derive := func(name string, f builtinDeriveFn) *Builtin {
		return &Builtin{Name: name, Kind: BuiltinDerive, Attr: builtinDerive(f)}
	}
	return []*Builtin{
		derive("Clone", expandDerivingClone),
		derive("CoerceShared", expandDerivingCoerceShared),
		derive("Copy", expandDerivingCopy),
		derive("ConstParamTy", expandDerivingConstParamTy),
		derive("Debug", expandDerivingDebug),
		derive("Default", expandDerivingDefault),
		derive("Eq", expandDerivingEq),
		derive("Hash", expandDerivingHash),
		derive("Ord", expandDerivingOrd),
		derive("PartialEq", expandDerivingPartialEq),
		derive("PartialOrd", expandDerivingPartialOrd),
		derive("CoercePointee", expandDerivingCoercePointee),
		derive("Reborrow", expandDerivingReborrow),
		derive("From", expandDerivingFrom),
	}
}

// builtinDerive is rustc's `impl MultiItemModifier for BuiltinDerive`: it
// gives the derive span the def-site context of the derive's expansion and
// wraps the produced items as statements when the derive is applied to an
// item statement.
func builtinDerive(f builtinDeriveFn) AttrExpander {
	return func(cx *ExtCtxt, span base.Span, _ *syntax.MetaItem, item Annotatable, isDeriveConst bool) ([]Annotatable, error) {
		span = cx.WithDefSiteCtxt(span)
		var items []Annotatable
		var err error
		switch item.Kind {
		case AnnStmt:
			si, ok := item.Stmt.Kind.(*syntax.StmtItem)
			if !ok {
				base.Bugf("derive applied to a non-item statement")
			}
			err = f(cx, span, si.Item, func(a *syntax.Item) {
				items = append(items, StmtAnnotatable(cx.StmtItem(span, a)))
			}, isDeriveConst)
		case AnnItem:
			err = f(cx, span, item.Item, func(a *syntax.Item) {
				items = append(items, ItemAnnotatable(a))
			}, isDeriveConst)
		default:
			base.Bugf("derive applied to annotatable kind %d", item.Kind)
		}
		if err != nil {
			return nil, err
		}
		return items, nil
	}
}

// callDiscriminantValue is rustc's `call_discriminant_value`:
// `$crate::intrinsics::discriminant_value(arg)`.
func callDiscriminantValue(cx *ExtCtxt, span base.Span, arg string) *syntax.Expr {
	return cx.ExprCallIntrinsic(span, "discriminant_value", []*syntax.Expr{cx.ExprName(span, arg)})
}

// callUnreachable is rustc's `call_unreachable`: a compiler-generated
// `unsafe { $crate::intrinsics::unreachable() }` block.
func callUnreachable(cx *ExtCtxt, span base.Span) *syntax.Expr {
	call := cx.ExprCallIntrinsic(span, "unreachable", nil)
	return cx.ExprBlock(&syntax.Block{
		Stmts: []*syntax.Stmt{cx.StmtExpr(call)},
		Rules: syntax.BlockUnsafeCompilerGenerated,
		Span:  span,
	})
}

// assertTyBounds is rustc's `assert_ty_bounds`: appends the statement
// `let _: $crate::assert_path<ty>;` to stmts.
func assertTyBounds(cx *ExtCtxt, stmts []*syntax.Stmt, ty *syntax.Ty, span base.Span, assertPath ...string) []*syntax.Stmt {
	span = cx.WithDefSiteCtxt(span)
	p := cx.StdPathAll(span, assertPath, []syntax.GenericArg{ty})
	return append(stmts, cx.StmtLetTypeOnly(span, cx.TyPath(p)))
}
