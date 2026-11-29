package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Overloaded place operations: a port of rustc_hir_typeck/src/place_op.rs.

// lookupDerefing type-checks `*oprnd` with oprnd already checked (rustc
// lookup_derefing); false if oprndTy cannot be dereferenced.
func (fcx *FnCtxt) lookupDerefing(expr, oprnd *hir.Expr, oprndTy *ty.Ty) (*ty.Ty, bool) {
	if t, ok := oprndTy.BuiltinDeref(true); ok {
		return t, true
	}
	ok, found := fcx.tryOverloadedDeref(expr.Span, oprndTy)
	if !found {
		return nil, false
	}
	method := registerInferOk(fcx.rootCtxt, ok)
	in := method.Sig.Inputs()[0]
	if in.Kind() != ty.Ref || in.Mutbl() != ty.Immut {
		base.Bugf("typeck: input to deref is not a ref at %v", expr.Span)
	}
	fcx.applyAdjustments(oprnd, []ty.Adjustment{{Kind: ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRef, RefMutbl: ty.AutoBorrowNot}), Target: in}})
	t := fcx.makeOverloadedPlaceReturnType(method)
	fcx.writeMethodCallAndEnforceEffects(expr.HirId, expr.Span, method)
	return t, true
}

// lookupIndexing type-checks `base[index]` with both operands already
// checked (rustc lookup_indexing), returning the index and element types:
// it autoderefs the base until a type (or its unsized array) implements
// Index.
func (fcx *FnCtxt) lookupIndexing(expr, baseExpr *hir.Expr, baseTy *ty.Ty, indexExpr *hir.Expr, idxTy *ty.Ty) (indexTy, elemTy *ty.Ty, ok bool) {
	a := fcx.autoderef(baseExpr.Span, baseTy)
	for !ok {
		if _, _, more := a.Next(); !more {
			break
		}
		indexTy, elemTy, ok = fcx.tryIndexStep(expr, baseExpr, a, idxTy, indexExpr)
	}
	fcx.registerPredicates(a.Obligations())
	return indexTy, elemTy, ok
}

// tryIndexStep tries the current autoderef type, then its unsized array,
// for an Index impl (rustc try_index_step).
func (fcx *FnCtxt) tryIndexStep(expr, baseExpr *hir.Expr, a *Autoderef, indexTy *ty.Ty, indexExpr *hir.Expr) (*ty.Ty, *ty.Ty, bool) {
	tcx := fcx.tcx
	adjustedTy := fcx.structurallyResolveType(a.Span(), a.FinalTy())

	if u, ok := indexExpr.Kind.(*hir.ExprUnary); ok && u.Op == hir.UnNeg {
		if l, ok := u.Expr.Kind.(*hir.ExprLit); ok && l.Lit.Kind == hir.LitInt {
			isVec := adjustedTy.Kind() == ty.Adt && tcx.IsDiagnosticItem("Vec", adjustedTy.AdtDef().Did)
			if isVec || adjustedTy.Kind() == ty.Slice || adjustedTy.Kind() == ty.Array {
				base.Bugf("typeck: negative integers cannot be used to index on a `%v` at %v", adjustedTy, indexExpr.Span)
			}
		}
	}

	for _, unsize := range [2]bool{false, true} {
		selfTy := adjustedTy
		if unsize {
			// Only arrays are unsized here.
			if adjustedTy.Kind() != ty.Array {
				continue
			}
			cause := fcx.cause(baseExpr.Span, infer.CauseArrayLen)
			fcx.registerPredicate(infer.NewObligation(cause, fcx.paramEnv, ty.NewConstArgHasType(adjustedTy.ArrayLen(), ty.Types.Usize)))
			selfTy = ty.NewSlice(adjustedTy.Elem())
		}

		inputTy := fcx.infcx.NextTyVar(baseExpr.Span)
		ok, found := fcx.tryOverloadedPlaceOp(expr.Span, selfTy, inputTy, PlaceOpIndex)
		if !found {
			continue
		}
		method := registerInferOk(fcx.rootCtxt, ok)
		adjustments := fcx.adjustSteps(a)
		in := method.Sig.Inputs()[0]
		if in.Kind() != ty.Ref || in.Mutbl() != ty.Immut {
			base.Bugf("typeck: input to index is not a ref at %v", expr.Span)
		}
		adjustments = append(adjustments, ty.Adjustment{
			Kind:   ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRef, RefMutbl: ty.AutoBorrowNot}),
			Target: ty.NewImmRef(adjustedTy),
		})
		if unsize {
			adjustments = append(adjustments, ty.Adjustment{Kind: ty.AdjustPointerOf(ty.PointerCoercion{Kind: ty.Unsize}), Target: in})
		}
		fcx.applyAdjustments(baseExpr, adjustments)
		fcx.writeMethodCallAndEnforceEffects(expr.HirId, expr.Span, method)
		return inputTy, fcx.makeOverloadedPlaceReturnType(method), true
	}
	return nil, nil, false
}

// tryOverloadedPlaceOp resolves the immutable Deref/Index method for
// baseTy (rustc try_overloaded_place_op); the mutable variants are
// substituted later by convertPlaceDerefsToMutable.
func (fcx *FnCtxt) tryOverloadedPlaceOp(span base.Span, baseTy, optRhsTy *ty.Ty, op PlaceOp) (infer.InferOk[MethodCallee], bool) {
	item, name := middle.LangItemDeref, "deref"
	if op == PlaceOpIndex {
		item, name = middle.LangItemIndex, "index"
	}
	trait, ok := fcx.tcx.LangItem(item)
	if !ok {
		return infer.InferOk[MethodCallee]{}, false
	}
	return fcx.lookupMethodForOperator(fcx.misc(span), name, trait, baseTy, optRhsTy, TreatOpaquesAsInfer)
}

// tryMutableOverloadedPlaceOp resolves the DerefMut/IndexMut method for
// baseTy (rustc try_mutable_overloaded_place_op).
func (fcx *FnCtxt) tryMutableOverloadedPlaceOp(span base.Span, baseTy, optRhsTy *ty.Ty, op PlaceOp) (infer.InferOk[MethodCallee], bool) {
	item, name := middle.LangItemDerefMut, "deref_mut"
	if op == PlaceOpIndex {
		item, name = middle.LangItemIndexMut, "index_mut"
	}
	trait, ok := fcx.tcx.LangItem(item)
	if !ok {
		return infer.InferOk[MethodCallee]{}, false
	}
	return fcx.lookupMethodForOperator(fcx.misc(span), name, trait, baseTy, optRhsTy, TreatOpaquesAsInfer)
}

// convertPlaceDerefsToMutable turns the implicit Deref/Index operations in
// the place expression expr into DerefMut/IndexMut (rustc
// convert_place_derefs_to_mutable): a second pass needed because whether a
// place is used mutably is not always known when it is checked.
func (fcx *FnCtxt) convertPlaceDerefsToMutable(expr *hir.Expr) {
	exprs := []*hir.Expr{expr}
	for {
		var inner *hir.Expr
		switch k := exprs[len(exprs)-1].Kind.(type) {
		case *hir.ExprFieldAccess:
			inner = k.Expr
		case *hir.ExprIndex:
			inner = k.Base
		case *hir.ExprUnary:
			if k.Op == hir.UnDeref {
				inner = k.Expr
			}
		}
		if inner == nil {
			break
		}
		exprs = append(exprs, inner)
	}

	tbl := fcx.results.Adjustments()
	insideUnion := false
	for i := len(exprs) - 1; i >= 0; i-- {
		e := exprs[i]
		source := fcx.nodeTy(e.HirId)
		if u, ok := e.Kind.(*hir.ExprUnary); ok && u.Op == hir.UnDeref {
			// A union field behind a pointer indirection is no longer
			// "inside the union".
			insideUnion = false
		}
		if source.IsUnion() {
			insideUnion = true
		}
		// Autorefs only precede overloaded place ops, which fix them.
		if prev, had := tbl.Remove(e.HirId); had {
			adjustments := append([]ty.Adjustment(nil), prev...)
			for j := range adjustments {
				adj := &adjustments[j]
				if adj.Kind.IsOverloadedDeref() {
					if ok, found := fcx.tryMutableOverloadedPlaceOp(e.Span, source, nil, PlaceOpDeref); found {
						method := registerInferOk(fcx.rootCtxt, ok)
						out := method.Sig.Output()
						if out.Kind() != ty.Ref {
							base.Bugf("typeck: expected DerefMut to return a &mut, found %v", out)
						}
						adj.Kind = ty.AdjustOverloadedDeref(out.Mutbl(), adj.Kind.OverloadedSpan)
						if insideUnion && source.IsManuallyDrop() {
							base.Bugf("typeck: not automatically applying `DerefMut` on `ManuallyDrop` union field at %v", e.Span)
						}
					}
				}
				source = adj.Target
			}
			tbl.Insert(e.HirId, adjustments)
		}

		switch k := e.Kind.(type) {
		case *hir.ExprIndex:
			fcx.convertPlaceOpToMutable(PlaceOpIndex, e, k.Base)
		case *hir.ExprUnary:
			if k.Op == hir.UnDeref {
				fcx.convertPlaceOpToMutable(PlaceOpDeref, e, k.Expr)
			}
		}
	}
}

// convertPlaceOpToMutable replaces the overloaded Deref/Index call of expr
// by DerefMut/IndexMut and makes the autoref of baseExpr mutable (rustc
// convert_place_op_to_mutable). Builtin operations are left alone, and so
// is the immutable call when no mutable variant applies.
func (fcx *FnCtxt) convertPlaceOpToMutable(op PlaceOp, expr, baseExpr *hir.Expr) {
	results := fcx.results
	if !results.IsMethodCall(expr) {
		return
	}
	baseTy, ok := results.ExprTyAdjusted(baseExpr).BuiltinDeref(false)
	if !ok {
		base.Bugf("typeck: place op takes something that is not a ref at %v", expr.Span)
	}
	var argTy *ty.Ty
	if op == PlaceOpIndex {
		// The `Idx` of `<_ as Index<Idx>>::index` resolved by
		// tryIndexStep, not the index expression's type (which coercions
		// may have changed).
		argTy = results.NodeArgs(expr.HirId).TypeAt(1)
	}
	mok, found := fcx.tryMutableOverloadedPlaceOp(expr.Span, baseTy, argTy, op)
	if !found {
		return
	}
	method := registerInferOk(fcx.rootCtxt, mok)
	fcx.writeMethodCallAndEnforceEffects(expr.HirId, expr.Span, method)

	in := method.Sig.Inputs()[0]
	if in.Kind() != ty.Ref || in.Mutbl() != ty.Mut {
		base.Bugf("typeck: input to mutable place op is not a mut ref at %v", expr.Span)
	}

	tbl := results.Adjustments()
	prev, had := tbl.Get(baseExpr.HirId)
	if !had {
		return
	}
	adjustments := append([]ty.Adjustment(nil), prev...)
	source := fcx.nodeTy(baseExpr.HirId)
	for j := range adjustments {
		adj := &adjustments[j]
		if adj.IsRegionBorrow() {
			// Overloaded place ops could use two-phase borrows, but
			// rustc does not (see AllowTwoPhase).
			adj.Kind = ty.AdjustBorrowOf(ty.AutoBorrow{Kind: ty.AutoBorrowRef, RefMutbl: ty.AutoBorrowMut})
			adj.Target = ty.NewRef(source, ty.Mut)
		}
		source = adj.Target
	}
	// An autoref followed by unsizing: retarget the unsize.
	if n := len(adjustments); n >= 2 && adjustments[n-2].IsRegionBorrow() &&
		adjustments[n-1].Kind.Kind == ty.AdjustPointer && adjustments[n-1].Kind.Pointer.Kind == ty.Unsize {
		adjustments[n-1].Target = in
	}
	tbl.Insert(baseExpr.HirId, adjustments)
}
