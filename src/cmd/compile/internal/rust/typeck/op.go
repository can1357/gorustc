package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Operators: a port of rustc_hir_typeck/src/op.rs (minus error
// reporting). Binary operators other than `&&`/`||` are always checked as
// overloaded trait calls; builtin operand types additionally get the
// builtin typing rules enforced, which guides inference (`1u32 << 2`).

// opKind is an assignment operator or a binary operator (rustc Op).
type opKind struct {
	isAssign bool
	bin      hir.BinOp
	assign   hir.AssignOp
}

func (o opKind) span() base.Span {
	if o.isAssign {
		return o.assign.Span
	}
	return o.bin.Span
}

func (o opKind) isByValue() bool {
	if o.isAssign {
		return o.assign.Node.IsByValue()
	}
	return o.bin.Node.IsByValue()
}

// langItemForOp returns the trait method name and trait lang item of an
// operator (rustc lang_item_for_binop / lang_item_for_unop).
func langItemForOp(method, langItem string) (string, middle.LangItem) {
	li, ok := middle.LangItemFromName(langItem)
	if !ok {
		base.Bugf("typeck: unknown operator lang item %q", langItem)
	}
	return method, li
}

func (o opKind) langItem() (string, middle.LangItem) {
	if o.isAssign {
		return langItemForOp(o.assign.Node.OverloadMethod())
	}
	return langItemForOp(o.bin.Node.OverloadMethod())
}

// checkExprAssignOp type-checks `lhs op= rhs`.
func (fcx *FnCtxt) checkExprAssignOp(expr *hir.Expr, op hir.AssignOp, lhs, rhs *hir.Expr, expected Expectation) *ty.Ty {
	o := opKind{isAssign: true, assign: op}
	lhsTy, rhsTy, _ := fcx.checkOverloadedBinop(expr, lhs, rhs, o, expected)
	cat := op.Node.Category()
	if !lhsTy.IsTyVar() && !rhsTy.IsTyVar() && isBuiltinBinop(lhsTy, rhsTy, cat) {
		fcx.enforceBuiltinBinopTypes(lhs.Span, lhsTy, rhs.Span, rhsTy, cat)
	}
	fcx.checkLhsAssignable(lhs, op.Span)
	return ty.Types.Unit
}

// checkExprBinop type-checks `lhs op rhs`.
func (fcx *FnCtxt) checkExprBinop(expr *hir.Expr, op hir.BinOp, lhs, rhs *hir.Expr, expected Expectation) *ty.Ty {
	cat := op.Node.Category()
	if cat == hir.CategoryShortcircuit {
		fcx.checkExprCoercibleToType(lhs, ty.Types.Bool, nil)
		lhsDiverges := fcx.diverges
		fcx.checkExprCoercibleToType(rhs, ty.Types.Bool, nil)
		// The RHS may never execute, depending on the LHS.
		fcx.diverges = lhsDiverges
		return ty.Types.Bool
	}
	lhsTy, rhsTy, returnTy := fcx.checkOverloadedBinop(expr, lhs, rhs, opKind{bin: op}, expected)
	if !lhsTy.IsTyVar() && !rhsTy.IsTyVar() && isBuiltinBinop(lhsTy, rhsTy, cat) {
		builtin := fcx.enforceBuiltinBinopTypes(lhs.Span, lhsTy, rhs.Span, rhsTy, cat)
		if returnTy != nil {
			fcx.demandEqtype(expr.Span, builtin, returnTy)
		}
		return builtin
	}
	return returnTy
}

func (fcx *FnCtxt) enforceBuiltinBinopTypes(lhsSpan base.Span, lhsTy *ty.Ty, rhsSpan base.Span, rhsTy *ty.Ty, cat hir.BinOpCategory) *ty.Ty {
	// One layer of referencing is special-cased (`5.0 + &6.0f32`).
	lhsTy, rhsTy = derefTyIfPossible(lhsTy), derefTyIfPossible(rhsTy)
	switch cat {
	case hir.CategoryShortcircuit:
		fcx.demandSuptype(lhsSpan, ty.Types.Bool, lhsTy)
		fcx.demandSuptype(rhsSpan, ty.Types.Bool, rhsTy)
		return ty.Types.Bool
	case hir.CategoryShift:
		return lhsTy
	case hir.CategoryMath, hir.CategoryBitwise:
		fcx.demandSuptype(rhsSpan, lhsTy, rhsTy)
		return lhsTy
	default: // comparison
		fcx.demandSuptype(rhsSpan, lhsTy, rhsTy)
		return ty.Types.Bool
	}
}

func (fcx *FnCtxt) checkOverloadedBinop(expr, lhsExpr, rhsExpr *hir.Expr, op opKind, expected Expectation) (lhsTy, rhsTy, returnTy *ty.Ty) {
	if op.isAssign {
		// Assign-op LHS places cannot be coerced to a supertype.
		lhsTy = fcx.checkExpr(lhsExpr)
	} else {
		// Coerce the LHS to a fresh variable, so that `Self` is a suitable
		// supertype of the LHS's type.
		t := fcx.checkExpr(lhsExpr)
		fresh := fcx.infcx.NextTyVar(lhsExpr.Span)
		lhsTy = fcx.demandCoerce(lhsExpr, t, fresh, rhsExpr, false)
	}
	lhsTy = fcx.deeplyResolveIgnoringRegionsWithObligations(lhsTy)

	// The RHS is checked against a variable that the operator lookup may
	// constrain (`String + &String`).
	rhsTyVar := fcx.infcx.NextTyVar(rhsExpr.Span)
	var method MethodCallee
	var ok bool
	if isPrimitiveOperand(lhsTy) && fcx.opLookupLeavesRhsOpen(lhsTy, op) {
		// The operator impls of a primitive `Self` do not constrain the
		// RHS variable (core has a by-value and a by-reference impl for
		// each, so selection is ambiguous until the RHS is known), so the
		// lookup is deferred until the RHS is checked. When both operands are
		// primitive scalars the operation is builtin: rustc's lookup
		// result would be discarded by writeback (fix_scalar_builtin_expr)
		// and only the builtin typing rules remain, so it is skipped.
		rhsTy = fcx.checkExprCoercibleToType(rhsExpr, rhsTyVar, lhsExpr)
		rhsTy = fcx.deeplyResolveIgnoringRegionsWithObligations(rhsTy)
		if isPrimitiveOperand(rhsTy) && isBuiltinBinop(lhsTy, rhsTy, op.category()) {
			if op.isAssign {
				// The `&mut` autoref of the `*_assign` method (removed by
				// writeback) turns the LHS place's overloaded derefs and
				// indexing mutable (`v[i] += 1` uses IndexMut).
				fcx.convertPlaceDerefsToMutable(lhsExpr)
			}
			return lhsTy, rhsTy, nil
		}
		method, ok = fcx.lookupOpMethod(lhsTy, rhsTy, op.langItem, op.span())
	} else {
		method, ok = fcx.lookupOpMethod(lhsTy, rhsTyVar, op.langItem, op.span())
		rhsTy = fcx.checkExprCoercibleToType(rhsExpr, rhsTyVar, lhsExpr)
		rhsTy = fcx.deeplyResolveIgnoringRegionsWithObligations(rhsTy)
	}

	if !ok {
		if lhsTy.HasError() || rhsTy.HasError() {
			return lhsTy, rhsTy, ty.Types.Error
		}
		base.Bugf("typeck: binary operation `%v` cannot be applied to types %v and %v at %v", opStr(op),
			fcx.resolveVarsIfPossible(lhsTy), fcx.resolveVarsIfPossible(rhsTy), expr.Span)
	}
	byRef := !op.isByValue()
	if op.isAssign || byRef {
		ins := method.Sig.Inputs()
		if ins[0].Kind() == ty.Ref {
			fcx.applyAdjustments(lhsExpr, []ty.Adjustment{autorefAdjustment(ins[0])})
		}
		if byRef && ins[1].Kind() == ty.Ref {
			// The RHS may already carry reborrow adjustments; the autoref
			// is appended without the composition checks of
			// applyAdjustments.
			adj := fcx.results.Adjustments()
			prev, _ := adj.Get(rhsExpr.HirId)
			adj.Insert(rhsExpr.HirId, append(prev, autorefAdjustment(ins[1])))
		}
	}
	fcx.writeMethodCallAndEnforceEffects(expr.HirId, expr.Span, method)
	return lhsTy, rhsTy, method.Sig.Output()
}

// opLookupLeavesRhsOpen reports whether looking up op's trait method for
// the primitive lhsTy with an unknown RHS type cannot constrain that type:
// at least two impls of the trait may apply to lhsTy (selection is then
// ambiguous) and no where clause of the body names the trait.
func (fcx *FnCtxt) opLookupLeavesRhsOpen(lhsTy *ty.Ty, op opKind) bool {
	_, li := op.langItem()
	trait, ok := fcx.tcx.LangItem(li)
	if !ok {
		return false
	}
	for _, c := range fcx.paramEnv.CallerBounds.Slice() {
		if tp, ok := c.AsTrait(); ok && tp.Def() == trait {
			return false
		}
	}
	n := 0
	fcx.tcx.ForEachRelevantImplIn(fcx.infcx.View(), trait, lhsTy, func(base.DefId) bool {
		n++
		return n < 2
	})
	return n >= 2
}

// isPrimitiveOperand reports whether t is a scalar operand type whose
// operator impls are core's builtin ones: an integer, float, bool or char
// (or an integer/float variable). References, pointers and fn types are
// excluded (their operators are user-visible trait calls).
func isPrimitiveOperand(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Bool, ty.Char, ty.Int, ty.Uint, ty.Float:
		return true
	case ty.Infer:
		return t.IsIntegral() || t.IsFloatingPoint()
	}
	return false
}

func (o opKind) category() hir.BinOpCategory {
	if o.isAssign {
		return o.assign.Node.Category()
	}
	return o.bin.Node.Category()
}

func opStr(o opKind) string {
	if o.isAssign {
		return o.assign.Node.AsStr()
	}
	return o.bin.Node.AsStr()
}

// autorefAdjustment is an operator operand's autoref to the method's
// reference parameter type (two-phase borrows allowed).
func autorefAdjustment(target *ty.Ty) ty.Adjustment {
	return ty.Adjustment{
		Kind:   ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRef, RefMutbl: ty.NewAutoBorrowMutability(target.Mutbl(), true)}),
		Target: target,
	}
}

// checkUserUnop type-checks `!x` or `-x` as a call of Not::not/Neg::neg.
func (fcx *FnCtxt) checkUserUnop(ex, operand *hir.Expr, operandTy *ty.Ty, op hir.UnOp, expected Expectation) *ty.Ty {
	if !op.IsByValue() {
		base.Bugf("typeck: overloaded unary operator %v is not by value", op)
	}
	method, ok := fcx.lookupOpMethod(operandTy, nil, func() (string, middle.LangItem) {
		return langItemForOp(op.OverloadMethod())
	}, ex.Span)
	if !ok {
		actual := fcx.deeplyResolveIgnoringRegions(operandTy)
		if actual.HasError() {
			return ty.Types.Error
		}
		base.Bugf("typeck: cannot apply unary operator `%v` to type %v at %v", op, actual, ex.Span)
	}
	fcx.writeMethodCallAndEnforceEffects(ex.HirId, ex.Span, method)
	return method.Sig.Output()
}

// lookupOpMethod looks up the operator trait method for lhsTy (and the RHS
// type rhsTy of binary operators, nil for unary ones). Opaques are treated
// as inference variables: no other candidate is considered if this fails.
func (fcx *FnCtxt) lookupOpMethod(lhsTy, rhsTy *ty.Ty, langItem func() (string, middle.LangItem), span base.Span) (MethodCallee, bool) {
	name, li := langItem()
	trait, ok := fcx.tcx.LangItem(li)
	if !ok {
		// The operator trait is not defined.
		return MethodCallee{}, false
	}
	res, found := fcx.lookupMethodForOperator(fcx.misc(span), name, trait, lhsTy, rhsTy, TreatOpaquesAsInfer)
	if !found {
		return MethodCallee{}, false
	}
	method := registerInferOk(fcx.rootCtxt, res)
	fcx.selectObligationsWherePossible()
	return method, true
}

// derefTyIfPossible removes one layer of shared reference.
func derefTyIfPossible(t *ty.Ty) *ty.Ty {
	if t.Kind() == ty.Ref && t.Mutbl() == ty.Immut {
		return t.Elem()
	}
	return t
}

// isBuiltinBinop reports whether lhs op rhs is a builtin operation (e.g.
// u32 + u32), whose typing rules are enforced in addition to the trait
// call.
func isBuiltinBinop(lhs, rhs *ty.Ty, cat hir.BinOpCategory) bool {
	lhs, rhs = derefTyIfPossible(lhs), derefTyIfPossible(rhs)
	err := lhs.HasError() || rhs.HasError()
	switch cat {
	case hir.CategoryShortcircuit:
		return true
	case hir.CategoryShift:
		return err || lhs.IsIntegral() && rhs.IsIntegral()
	case hir.CategoryMath:
		return err || lhs.IsIntegral() && rhs.IsIntegral() || lhs.IsFloatingPoint() && rhs.IsFloatingPoint()
	case hir.CategoryBitwise:
		return err || lhs.IsIntegral() && rhs.IsIntegral() || lhs.IsFloatingPoint() && rhs.IsFloatingPoint() ||
			lhs.IsBool() && rhs.IsBool()
	default:
		return err || lhs.IsScalar() && rhs.IsScalar()
	}
}
