package thirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// Expression lowering: a port of rustc_mir_build/src/thir/cx/expr.rs.

func (c *cx) push(e thir.Expr) thir.ExprId { return c.thir.PushExpr(e) }

func (c *cx) mirrorExprs(es []*hir.Expr) []thir.ExprId {
	out := c.a.exprIds.Make(len(es))
	for i, e := range es {
		out[i] = c.mirrorExpr(e)
	}
	return out
}

// mirrorExpr lowers a HIR expression with its adjustments applied, wrapped
// in its Scope node (rustc mirror_expr).
func (c *cx) mirrorExpr(h *hir.Expr) thir.ExprId {
	expr := c.makeMirrorUnadjusted(h)
	for _, adj := range c.tr.ExprAdjustments(h) {
		expr = c.applyAdjustment(h, expr, adj, expr.Span)
	}
	value := c.push(expr)
	return c.push(thir.Expr{
		TempScopeId: h.HirId.Local,
		Ty:          expr.Ty,
		Span:        h.Span,
		Kind:        c.a.exprScope.New(thir.ExprScope{RegionScope: thir.NodeScope(h.HirId.Local), HirId: h.HirId, Value: value}),
	})
}

func autoBorrowKind(m ty.AutoBorrowMutability) thir.BorrowKind {
	switch m {
	case ty.AutoBorrowMut:
		return thir.BorrowMut
	case ty.AutoBorrowMutTwoPhase:
		return thir.BorrowMutTwoPhase
	}
	return thir.BorrowShared
}

func mutBorrowKind(m ty.Mutability) thir.BorrowKind {
	if m == ty.Mut {
		return thir.BorrowMut
	}
	return thir.BorrowShared
}

// overloadedDerefMethod is rustc OverloadedDeref::method_call: the
// `deref`/`deref_mut` method of the Deref/DerefMut trait.
func (c *cx) overloadedDerefMethod(m ty.Mutability, sp base.Span) base.DefId {
	item := middle.LangItemDeref
	if m == ty.Mut {
		item = middle.LangItemDerefMut
	}
	trait := c.tcx.RequireLangItem(item, sp)
	for _, it := range c.tcx.AssociatedItems(trait).InDefinitionOrder() {
		if it.IsFn() {
			return it.Def
		}
	}
	base.Bugf("thirbuild: %v has no method", trait)
	return base.NoDef
}

func (c *cx) applyAdjustment(h *hir.Expr, expr thir.Expr, adj ty.Adjustment, span base.Span) thir.Expr {
	temp := expr.TempScopeId
	// Point at the tail expression of a block rather than the block.
	adjustSpan := func(e *thir.Expr) {
		if b, ok := e.Kind.(*thir.ExprBlock); ok {
			if blk := c.thir.Block(b.Block); blk.HasExpr {
				span = c.thir.Expr(blk.Expr).Span
				e.Span = span
			}
		}
	}
	var kind thir.ExprKind
	a := adj.Kind
	switch a.Kind {
	case ty.AdjustPointer:
		if a.Pointer.Kind == ty.Unsize {
			adjustSpan(&expr)
		}
		fromAs := false
		if p, ok := c.tcx.ParentHirNode(h.HirId).(*hir.Expr); ok {
			if _, isCast := p.Kind.(*hir.ExprCast); isCast {
				span = p.Span
				fromAs = true
			}
		}
		kind = &thir.ExprPointerCoercion{Cast: a.Pointer, Source: c.push(expr), IsFromAsCast: fromAs}
	case ty.AdjustNeverToAny:
		if adj.Target.IsNever() {
			return expr
		}
		kind = &thir.ExprNeverToAny{Source: c.push(expr)}
	case ty.AdjustDeref:
		switch a.DerefKind {
		case ty.DerefBuiltin:
			adjustSpan(&expr)
			kind = c.a.exprDeref.New(thir.ExprDeref{Arg: c.push(expr)})
		case ty.DerefPin:
			adjustSpan(&expr)
			// pointer = (expr).pointer; expr = *pointer
			pinTy := pinnedTy(expr.Ty)
			ptr := thir.Expr{TempScopeId: temp, Ty: pinTy, Span: span, Kind: c.a.exprField.New(thir.ExprField{Lhs: c.push(expr), VariantIndex: 0, Name: 0})}
			kind = c.a.exprDeref.New(thir.ExprDeref{Arg: c.push(ptr)})
		case ty.DerefOverloaded:
			// Deref coercions always start with a builtin deref, so no
			// span adjustment here.
			method := c.overloadedDerefMethod(a.OverloadedMutbl, a.OverloadedSpan)
			callee := ty.Instantiate(c.tcx.TypeOf(method), ty.NewArgsFromTys(expr.Ty))
			borrow := thir.Expr{
				TempScopeId: temp,
				Ty:          ty.NewRef(expr.Ty, a.OverloadedMutbl),
				Span:        span,
				Kind:        c.a.exprBorrow.New(thir.ExprBorrow{BorrowKind: mutBorrowKind(a.OverloadedMutbl), Arg: c.push(expr)}),
			}
			kind = c.overloadedPlace(h, adj.Target, callee, c.ids(c.push(borrow)), a.OverloadedSpan)
		}
	case ty.AdjustBorrow:
		switch a.Borrow.Kind {
		case ty.AutoBorrowRef:
			kind = c.a.exprBorrow.New(thir.ExprBorrow{BorrowKind: autoBorrowKind(a.Borrow.RefMutbl), Arg: c.push(expr)})
		case ty.AutoBorrowRawPtr:
			kind = &thir.ExprRawBorrow{Mutability: a.Borrow.Mutability(), Arg: c.push(expr)}
		case ty.AutoBorrowPin:
			// expr = &pin (mut|const) target, as Pin { pointer: &target }.
			m := a.Borrow.Mutability()
			target := ty.NewRef(expr.Ty, m)
			arg := c.push(expr)
			ref := c.push(thir.Expr{TempScopeId: temp, Ty: target, Span: span, Kind: c.a.exprBorrow.New(thir.ExprBorrow{BorrowKind: mutBorrowKind(m), Arg: arg})})
			pin := c.tcx.RequireLangItem(middle.LangItemPin, span)
			kind = c.a.adtExpr.New(thir.AdtExpr{
				AdtDef: c.tcx.AdtDef(pin),
				Args:   ty.NewArgsFromTys(target),
				Fields: []thir.FieldExpr{{Name: 0, Expr: ref}},
			})
		}
	case ty.AdjustGenericReborrow:
		kind = &thir.ExprReborrow{Source: c.push(expr), Mutability: a.Mutbl, Target: adj.Target}
	default:
		base.Bugf("thirbuild: unexpected adjustment %v", a)
	}
	return thir.Expr{TempScopeId: temp, Ty: adj.Target, Span: span, Kind: kind}
}

// pinnedTy returns P of Pin<P>.
func pinnedTy(t *ty.Ty) *ty.Ty {
	if t.Kind() != ty.Adt || !t.AdtDef().IsPin() {
		base.Bugf("thirbuild: Deref(Pin) of non-Pin type %v", t)
	}
	return t.Args().TypeAt(0)
}

// discriminantDefForVariant is rustc AdtDef::discriminant_def_for_variant:
// the explicit discriminant const the variant's value is relative to (if
// any) and the offset from it.
func discriminantDefForVariant(adt *ty.AdtDef, idx int) (base.DefId, bool, uint32) {
	explicit := idx
	for {
		d := adt.Variants[explicit].Discr
		switch {
		case d.Kind == ty.DiscrExplicit:
			return d.Def, true, uint32(idx - explicit)
		case d.Offset == 0:
			return base.NoDef, false, uint32(idx - explicit)
		default:
			explicit -= int(d.Offset)
		}
	}
}

// intTyBytes returns the size of an integer type (pointer-sized types are
// 8 bytes on the one target).
func intTyBytes(t *ty.Ty) uint8 {
	switch t.Kind() {
	case ty.Int:
		return uint8(t.IntTy().BitWidth() / 8)
	case ty.Uint:
		return uint8(t.UintTy().BitWidth() / 8)
	}
	base.Bugf("thirbuild: not an integer type: %v", t)
	return 0
}

// mirrorExprCast lowers `source as T` (rustc mirror_expr_cast).
func (c *cx) mirrorExprCast(source *hir.Expr, temp hir.ItemLocalId, span base.Span) thir.ExprKind {
	if c.tr.IsCoercionCast(source.HirId) {
		// The cast is a coercion (or a no-op): force a value.
		return &thir.ExprValueExpr{Source: c.mirrorExpr(source)}
	}
	if c.tr.ExprTy(source).IsRef() {
		// `&[T; N] as *const T`: checked as an array-to-pointer coercion.
		return &thir.ExprPointerCoercion{Source: c.mirrorExpr(source), Cast: ty.PointerCoercion{Kind: ty.ArrayToPointer}, IsFromAsCast: true}
	}
	if p, ok := source.Kind.(*hir.ExprPath); ok {
		res := c.tr.QPathRes(p.QPath, source.HirId)
		srcTy := c.tr.NodeType(source.HirId)
		if srcTy.Kind() == ty.Adt && res.Kind == hir.ResDef && res.Def.Tag == base.DefCtor &&
			res.Def.CtorOf == base.CtorOfVariant && res.Def.CtorKind == base.CtorConst {
			// Casting a unit variant: refer to the discriminant initializer
			// (always an integer) instead of the enum's layout, so that
			// `B = A as isize + 4` does not cycle.
			adt := srcTy.AdtDef()
			idx := adt.VariantIndexWithCtorId(res.DefId)
			discrDid, hasDid, offset := discriminantDefForVariant(adt, idx)
			discrTy := adt.Repr.DiscrType().ToTy()
			lit := ty.NewScalarInt(base.U128From64(uint64(offset)), intTyBytes(discrTy))
			off := c.push(thir.Expr{TempScopeId: temp, Ty: discrTy, Span: span, Kind: &thir.ExprNonHirLiteral{Lit: lit}})
			src := off
			if hasDid {
				lhs := c.push(thir.Expr{TempScopeId: temp, Ty: discrTy, Span: span, Kind: c.a.exprNamedConst.New(thir.ExprNamedConst{DefId: discrDid})})
				src = c.push(thir.Expr{TempScopeId: temp, Ty: discrTy, Span: span, Kind: c.a.exprBinary.New(thir.ExprBinary{Op: hir.BinAdd, Lhs: lhs, Rhs: off})})
			}
			return &thir.ExprCast{Source: src}
		}
	}
	// Every other explicit cast; MIR building picks the MIR cast kind
	// from the types.
	return &thir.ExprCast{Source: c.mirrorExpr(source)}
}

// isSyntacticPlaceExpr is rustc Expr::is_syntactic_place_expr.
func isSyntacticPlaceExpr(e *hir.Expr) bool {
	switch k := e.Kind.(type) {
	case *hir.ExprPath:
		if q, ok := k.QPath.(*hir.QPathResolved); ok {
			switch q.Path.Res.Kind {
			case hir.ResLocal:
				return true
			case hir.ResDef:
				return q.Path.Res.Def.Tag == base.DefStatic
			case hir.ResErr:
				return true
			}
		}
		return false
	case *hir.ExprType:
		return isSyntacticPlaceExpr(k.Expr)
	case *hir.ExprUnary:
		return k.Op == hir.UnDeref
	case *hir.ExprFieldAccess, *hir.ExprIndex, *hir.ExprErr:
		return true
	case *hir.ExprUnsafeBinderCast:
		return k.Kind == hir.UnsafeBinderUnwrap && isSyntacticPlaceExpr(k.Expr)
	}
	return false
}

func (c *cx) hasExprAttr(id hir.HirId, name string) bool {
	return syntax.ContainsAttrName(c.tcx.HirAttrs(id), name)
}

func (c *cx) makeMirrorUnadjusted(e *hir.Expr) thir.Expr {
	exprTy := c.tr.ExprTy(e)
	mk := func(kind thir.ExprKind) thir.Expr {
		return thir.Expr{TempScopeId: e.HirId.Local, Span: e.Span, Ty: exprTy, Kind: kind}
	}
	switch k := e.Kind.(type) {
	case *hir.ExprMethodCall:
		if c.tr.IsSplattedCall(e) {
			return mk(c.convertSplattedCallee(e, k.Span, k.Args, k.Receiver, nil))
		}
		// a.b(c) becomes Trait::b(a, c).
		callee := c.methodCallee(e, k.Segment.Ident.Span, nil)
		args := c.a.exprIds.Make(1 + len(k.Args))[:0]
		args = append(args, c.mirrorExpr(k.Receiver))
		args = append(args, c.mirrorExprs(k.Args)...)
		return mk(c.a.exprCall.New(thir.ExprCall{Ty: callee.Ty, Fun: c.push(callee), Args: args, FromHirCall: true, FnSpan: k.Span}))

	case *hir.ExprCall:
		if c.tr.IsMethodCall(e) {
			// An Fn* call: f(u, v) becomes FnOnce::call_once(f, (u, v)).
			method := c.methodCallee(e, k.Fn.Span, nil)
			argTys := make([]*ty.Ty, len(k.Args))
			for i, a := range k.Args {
				argTys[i] = c.tr.ExprTyAdjusted(a)
			}
			tupled := c.push(thir.Expr{Ty: ty.NewTup(argTys...), TempScopeId: e.HirId.Local, Span: e.Span, Kind: c.a.exprTuple.New(thir.ExprTuple{Fields: c.mirrorExprs(k.Args)})})
			fun := c.push(method)
			return mk(c.a.exprCall.New(thir.ExprCall{Ty: method.Ty, Fun: fun, Args: c.ids(c.mirrorExpr(k.Fn), tupled), FromHirCall: true, FnSpan: e.Span}))
		}
		if c.tr.IsSplattedCall(e) {
			return mk(c.convertSplattedCallee(e, k.Fn.Span, k.Args, nil, k.Fn))
		}
		// Tuple-like ADT constructors are calls in HIR.
		if adt, idx, ok := c.ctorCall(k.Fn, exprTy); ok {
			fields := c.a.fieldExprs.Make(len(k.Args))
			for i, a := range k.Args {
				fields[i] = thir.FieldExpr{Name: i, Expr: c.mirrorExpr(a)}
			}
			return mk(c.a.adtExpr.New(thir.AdtExpr{AdtDef: adt, Args: c.tr.NodeArgs(k.Fn.HirId), VariantIndex: idx, Fields: fields}))
		}
		fnTy := c.tr.NodeType(k.Fn.HirId)
		fun := c.mirrorExpr(k.Fn)
		return mk(c.a.exprCall.New(thir.ExprCall{Ty: fnTy, Fun: fun, Args: c.mirrorExprs(k.Args), FromHirCall: true, FnSpan: e.Span}))

	case *hir.ExprUse:
		return mk(&thir.ExprByUse{Expr: c.mirrorExpr(k.Expr), Span: k.Span})

	case *hir.ExprAddrOf:
		m := ty.Mutability(k.Mutbl)
		switch k.Kind {
		case hir.BorrowRef:
			return mk(c.a.exprBorrow.New(thir.ExprBorrow{BorrowKind: mutBorrowKind(m), Arg: c.mirrorExpr(k.Expr)}))
		case hir.BorrowRaw:
			return mk(&thir.ExprRawBorrow{Mutability: m, Arg: c.mirrorExpr(k.Expr)})
		}
		return mk(c.pinBorrow(e, k, exprTy))

	case *hir.ExprBlock:
		return mk(c.a.exprBlock.New(thir.ExprBlock{Block: c.mirrorBlock(k.Block)}))

	case *hir.ExprAssign:
		return mk(&thir.ExprAssign{Lhs: c.mirrorExpr(k.Lhs), Rhs: c.mirrorExpr(k.Rhs)})

	case *hir.ExprAssignOp:
		if c.tr.IsMethodCall(e) {
			lhs := c.mirrorExpr(k.Lhs)
			rhs := c.mirrorExpr(k.Rhs)
			return mk(c.overloadedOperator(e, c.ids(lhs, rhs)))
		}
		return mk(&thir.ExprAssignOp{Op: k.Op.Node, Lhs: c.mirrorExpr(k.Lhs), Rhs: c.mirrorExpr(k.Rhs)})

	case *hir.ExprLit:
		return mk(c.a.exprLiteral.New(thir.ExprLiteral{Lit: k.Lit}))

	case *hir.ExprBinary:
		if c.tr.IsMethodCall(e) {
			lhs := c.mirrorExpr(k.Lhs)
			rhs := c.mirrorExpr(k.Rhs)
			return mk(c.overloadedOperator(e, c.ids(lhs, rhs)))
		}
		switch k.Op.Node {
		case hir.BinAnd:
			return mk(c.a.exprLogicalOp.New(thir.ExprLogicalOp{Op: thir.LogicalAnd, Lhs: c.mirrorExpr(k.Lhs), Rhs: c.mirrorExpr(k.Rhs)}))
		case hir.BinOr:
			return mk(c.a.exprLogicalOp.New(thir.ExprLogicalOp{Op: thir.LogicalOr, Lhs: c.mirrorExpr(k.Lhs), Rhs: c.mirrorExpr(k.Rhs)}))
		}
		return mk(c.a.exprBinary.New(thir.ExprBinary{Op: k.Op.Node, Lhs: c.mirrorExpr(k.Lhs), Rhs: c.mirrorExpr(k.Rhs)}))

	case *hir.ExprIndex:
		if c.tr.IsMethodCall(e) {
			lhs := c.mirrorExpr(k.Base)
			idx := c.mirrorExpr(k.Index)
			return mk(c.overloadedPlace(e, exprTy, nil, c.ids(lhs, idx), k.Span))
		}
		return mk(&thir.ExprIndex{Lhs: c.mirrorExpr(k.Base), Index: c.mirrorExpr(k.Index)})

	case *hir.ExprUnary:
		switch k.Op {
		case hir.UnDeref:
			if c.tr.IsMethodCall(e) {
				arg := c.mirrorExpr(k.Expr)
				return mk(c.overloadedPlace(e, exprTy, nil, c.ids(arg), e.Span))
			}
			return mk(c.a.exprDeref.New(thir.ExprDeref{Arg: c.mirrorExpr(k.Expr)}))
		case hir.UnNot:
			if c.tr.IsMethodCall(e) {
				return mk(c.overloadedOperator(e, c.ids(c.mirrorExpr(k.Expr))))
			}
			return mk(&thir.ExprUnary{Op: hir.UnNot, Arg: c.mirrorExpr(k.Expr)})
		default:
			if c.tr.IsMethodCall(e) {
				return mk(c.overloadedOperator(e, c.ids(c.mirrorExpr(k.Expr))))
			}
			if lit, ok := k.Expr.Kind.(*hir.ExprLit); ok {
				return mk(c.a.exprLiteral.New(thir.ExprLiteral{Lit: lit.Lit, Neg: true}))
			}
			return mk(&thir.ExprUnary{Op: hir.UnNeg, Arg: c.mirrorExpr(k.Expr)})
		}

	case *hir.ExprStruct:
		return mk(c.structExpr(e, k, exprTy))

	case *hir.Closure:
		return mk(c.closureExpr(e))

	case *hir.ExprPath:
		return mk(c.convertPathExpr(e, c.tr.QPathRes(k.QPath, e.HirId)))

	case *hir.InlineAsm:
		return mk(c.inlineAsm(k))

	case *hir.ExprOffsetOf:
		return mk(c.offsetOf(e))

	case *hir.ConstBlock:
		return mk(c.a.exprConstBlock.New(thir.ExprConstBlock{Did: k.DefId, Args: c.inlineConstArgs(k)}))

	case *hir.ExprRepeat:
		if exprTy.Kind() != ty.Array {
			base.Bugf("thirbuild: unexpected repeat expression type %v", exprTy)
		}
		return mk(&thir.ExprRepeat{Value: c.mirrorExpr(k.Elem), Count: exprTy.ArrayLen()})

	case *hir.ExprRet:
		r := &thir.ExprReturn{}
		if k.Value != nil {
			r.Value, r.HasValue = c.mirrorExpr(k.Value), true
		}
		return mk(r)

	case *hir.ExprBecome:
		return mk(&thir.ExprBecome{Value: c.mirrorExpr(k.Expr)})

	case *hir.ExprBreak:
		label := thir.NodeScope(k.Dest.TargetId.Local)
		if !k.Dest.TargetId.IsValid() {
			base.Bugf("thirbuild: invalid loop id for break at %v", e.HirId)
		}
		if c.hasExprAttr(e.HirId, "const_continue") {
			if k.Value == nil || k.Dest.Label == nil {
				base.Bugf("thirbuild: #[const_continue] without label or value")
			}
			return mk(&thir.ExprConstContinue{Label: label, Value: c.mirrorExpr(k.Value)})
		}
		b := &thir.ExprBreak{Label: label}
		if k.Value != nil {
			b.Value, b.HasValue = c.mirrorExpr(k.Value), true
		}
		return mk(b)

	case *hir.ExprContinue:
		if !k.Dest.TargetId.IsValid() {
			base.Bugf("thirbuild: invalid loop id for continue at %v", e.HirId)
		}
		return mk(&thir.ExprContinue{Label: thir.NodeScope(k.Dest.TargetId.Local)})

	case *hir.LetExpr:
		return mk(&thir.ExprLet{Expr: c.mirrorExpr(k.Init), Pat: c.patternFromHir(k.Pat)})

	case *hir.ExprIf:
		data := thir.ScopeIfThen
		if c.atLeast2024(e.Span) {
			data = thir.ScopeIfThenRescope
		}
		r := c.a.exprIf.New(thir.ExprIf{IfThenScope: thir.MakeScope(k.Then.HirId.Local, data), Cond: c.mirrorExpr(k.Cond), Then: c.mirrorExpr(k.Then)})
		if k.Else != nil {
			r.Else, r.HasElse = c.mirrorExpr(k.Else), true
		}
		return mk(r)

	case *hir.ExprMatch:
		scrut := c.mirrorExpr(k.Scrutinee)
		arms := c.a.armIds.Make(len(k.Arms))
		for i, a := range k.Arms {
			arms[i] = c.convertArm(a)
		}
		return mk(c.a.exprMatch.New(thir.ExprMatch{Scrutinee: scrut, Arms: arms, MatchSource: k.Source}))

	case *hir.ExprLoop:
		if c.hasExprAttr(e.HirId, "loop_match") {
			return mk(c.loopMatch(k))
		}
		blockTy := c.tr.NodeType(k.Body.HirId)
		blk := c.mirrorBlock(k.Body)
		body := c.push(thir.Expr{Ty: blockTy, TempScopeId: k.Body.HirId.Local, Span: c.thir.Block(blk).Span, Kind: c.a.exprBlock.New(thir.ExprBlock{Block: blk})})
		return mk(&thir.ExprLoop{Body: body})

	case *hir.ExprFieldAccess:
		return mk(c.a.exprField.New(thir.ExprField{Lhs: c.mirrorExpr(k.Expr), VariantIndex: 0, Name: c.tr.FieldIndex(e.HirId)}))

	case *hir.ExprCast:
		// rustc wraps the cast in a ValueTypeAscription when typeck saved
		// a user type annotation for the cast type (only borrowck reads
		// it, but MIR building creates a temporary for the ascription).
		cast := mk(c.mirrorExprCast(k.Expr, e.HirId.Local, e.Span))
		if !c.savesUserProvidedTy(k.Ty, cast.Ty) {
			return cast
		}
		return thir.Expr{Ty: cast.Ty, TempScopeId: cast.TempScopeId, Span: cast.Span,
			Kind: &thir.ExprValueTypeAscription{Source: c.push(cast), UserTySpan: k.Ty.Span}}

	case *hir.ExprType:
		src := c.mirrorExpr(k.Expr)
		if isSyntacticPlaceExpr(k.Expr) {
			return mk(&thir.ExprPlaceTypeAscription{Source: src, UserTySpan: k.Ty.Span})
		}
		return mk(&thir.ExprValueTypeAscription{Source: src, UserTySpan: k.Ty.Span})

	case *hir.ExprUnsafeBinderCast:
		src := c.mirrorExpr(k.Expr)
		if k.Kind == hir.UnsafeBinderWrap {
			return mk(&thir.ExprWrapUnsafeBinder{Source: src})
		}
		if isSyntacticPlaceExpr(k.Expr) {
			return mk(&thir.ExprPlaceUnwrapUnsafeBinder{Source: src})
		}
		return mk(&thir.ExprValueUnwrapUnsafeBinder{Source: src})

	case *hir.ExprDropTemps:
		return mk(&thir.ExprValueExpr{Source: c.mirrorExpr(k.Expr)})

	case *hir.ExprArray:
		return mk(&thir.ExprArray{Fields: c.mirrorExprs(k.Elems)})

	case *hir.ExprTup:
		return mk(c.a.exprTuple.New(thir.ExprTuple{Fields: c.mirrorExprs(k.Elems)}))

	case *hir.ExprYield:
		return mk(&thir.ExprYield{Value: c.mirrorExpr(k.Value)})

	case *hir.ExprErr:
		base.Bugf("thirbuild: cannot lower an error expression to THIR")
	}
	base.Bugf("thirbuild: unexpected expression %T", e.Kind)
	return thir.Expr{}
}

// ctorCall recognizes a call of a tuple struct/variant constructor.
func (c *cx) ctorCall(fn *hir.Expr, exprTy *ty.Ty) (*ty.AdtDef, int, bool) {
	p, ok := fn.Kind.(*hir.ExprPath)
	if !ok || exprTy.Kind() != ty.Adt {
		return nil, 0, false
	}
	adt := exprTy.AdtDef()
	switch q := p.QPath.(type) {
	case *hir.QPathResolved:
		res := q.Path.Res
		if res.Kind == hir.ResDef && res.Def.Tag == base.DefCtor && res.Def.CtorKind == base.CtorFn {
			return adt, adt.VariantIndexWithCtorId(res.DefId), true
		}
		if res.Kind == hir.ResSelfCtor {
			return adt, 0, true
		}
	case *hir.QPathTypeRelative:
		if d, ok := c.tr.TypeDependentDef(fn.HirId); ok && d.Kind.Tag == base.DefCtor && d.Kind.CtorKind == base.CtorFn {
			return adt, adt.VariantIndexWithCtorId(d.DefId), true
		}
	}
	return nil, 0, false
}

// pinBorrow lowers `&pin mut e` / `&pin const e` to
// `Pin { pointer: &mut { e } }` / `Pin { pointer: &e }`.
func (c *cx) pinBorrow(e *hir.Expr, k *hir.ExprAddrOf, exprTy *ty.Ty) thir.ExprKind {
	if exprTy.Kind() != ty.Adt || !c.tcx.IsLangItem(exprTy.AdtDef().Did, middle.LangItemPin) {
		base.Bugf("thirbuild: unexpected type for pinned borrow: %v", exprTy)
	}
	args := exprTy.Args()
	refTy := args.TypeAt(0)
	argTy := c.tr.ExprTy(k.Expr)
	arg := c.mirrorExpr(k.Expr)
	m := ty.Mutability(k.Mutbl)
	// `&pin mut place` of a !Unpin place moves the place so that it cannot
	// be used afterwards.
	if m == ty.Mut && !c.tcx.IsUnpin(c.typingEnv, argTy) {
		blk := c.thir.PushBlock(thir.Block{RegionScope: thir.NodeScope(k.Expr.HirId.Local), Span: k.Expr.Span, Expr: arg, HasExpr: true})
		arg = c.push(thir.Expr{TempScopeId: k.Expr.HirId.Local, Ty: argTy, Span: k.Expr.Span, Kind: c.a.exprBlock.New(thir.ExprBlock{Block: blk})})
	}
	ref := c.push(thir.Expr{TempScopeId: e.HirId.Local, Ty: refTy, Span: e.Span, Kind: c.a.exprBorrow.New(thir.ExprBorrow{BorrowKind: mutBorrowKind(m), Arg: arg})})
	return c.a.adtExpr.New(thir.AdtExpr{AdtDef: exprTy.AdtDef(), Args: args, Fields: []thir.FieldExpr{{Name: 0, Expr: ref}}})
}

func (c *cx) structExpr(e *hir.Expr, k *hir.ExprStruct, exprTy *ty.Ty) thir.ExprKind {
	if exprTy.Kind() != ty.Adt {
		base.Bugf("thirbuild: unexpected type for struct literal: %v", exprTy)
	}
	adt := exprTy.AdtDef()
	r := c.a.adtExpr.New(thir.AdtExpr{AdtDef: adt, Args: exprTy.Args(), Fields: c.fieldRefs(k.Fields)})
	if adt.IsEnum() {
		res := c.tr.QPathRes(k.QPath, e.HirId)
		if res.Kind != hir.ResDef || res.Def.Tag != base.DefVariant || k.Tail.Kind == hir.StructTailBase {
			base.Bugf("thirbuild: unexpected res %v for enum struct literal", res)
		}
		r.VariantIndex = adt.VariantIndexWithId(res.DefId)
	}
	switch k.Tail.Kind {
	case hir.StructTailBase:
		r.Base = thir.AdtExprBase{Kind: thir.AdtBaseBase, Fru: thir.FruInfo{
			Base:       c.mirrorExpr(k.Tail.Base),
			FieldTypes: c.tr.FruFieldTypes().Index(e.HirId),
		}}
	case hir.StructTailDefaultFields:
		r.Base = thir.AdtExprBase{Kind: thir.AdtBaseDefaultFields, DefaultFieldTypes: c.tr.FruFieldTypes().Index(e.HirId)}
	}
	return r
}

// fieldRefs lowers the named fields of a struct expression.
func (c *cx) fieldRefs(fields []*hir.ExprField) []thir.FieldExpr {
	out := c.a.fieldExprs.Make(len(fields))
	for i, f := range fields {
		out[i] = thir.FieldExpr{Name: c.tr.FieldIndex(f.HirId), Expr: c.mirrorExpr(f.Expr)}
	}
	return out
}

func (c *cx) closureExpr(e *hir.Expr) thir.ExprKind {
	closureTy := c.tr.ExprTy(e)
	r := &thir.ClosureExpr{ClosureId: closureTy.DefId(), Args: ty.UpvarArgsOf(closureTy)}
	if closureTy.Kind() == ty.Coroutine {
		r.Movability, r.HasMovability = c.tcx.CoroutineMovability(r.ClosureId), true
	}
	captures := c.tcx.ClosureCaptures(r.ClosureId)
	upvarTys := r.Args.UpvarTys()
	if len(captures) != len(upvarTys) {
		base.Bugf("thirbuild: %d captures but %d upvar types for %v", len(captures), len(upvarTys), r.ClosureId)
	}
	r.Upvars = c.a.exprIds.Make(len(captures))
	for i, cp := range captures {
		r.Upvars[i] = c.push(c.captureUpvar(e, cp, upvarTys[i]))
	}
	return r
}

// inlineConstArgs is the generic args of an inline const: the typeck
// root's identity args plus the const's type.
func (c *cx) inlineConstArgs(k *hir.ConstBlock) ty.GenericArgs {
	t := c.tr.NodeType(k.HirId)
	parent := c.tcx.IdentityArgs(c.tcx.TypeckRoot(k.DefId))
	return parent.Append(ty.TypeArg(t))
}

func (c *cx) inlineAsm(a *hir.InlineAsm) thir.ExprKind {
	r := &thir.InlineAsmExpr{AsmMacro: a.AsmMacro, Template: a.Template, Options: a.Options, LineSpans: a.LineSpans}
	for _, op := range a.Operands {
		switch o := op.Op.(type) {
		case *hir.AsmIn:
			r.Operands = append(r.Operands, &thir.AsmIn{Reg: o.Reg, Expr: c.mirrorExpr(o.Expr)})
		case *hir.AsmOut:
			out := &thir.AsmOut{Reg: o.Reg, Late: o.Late}
			if o.Expr != nil {
				out.Expr, out.HasExpr = c.mirrorExpr(o.Expr), true
			}
			r.Operands = append(r.Operands, out)
		case *hir.AsmInOut:
			r.Operands = append(r.Operands, &thir.AsmInOut{Reg: o.Reg, Late: o.Late, Expr: c.mirrorExpr(o.Expr)})
		case *hir.AsmSplitInOut:
			s := &thir.AsmSplitInOut{Reg: o.Reg, Late: o.Late, InExpr: c.mirrorExpr(o.InExpr)}
			if o.OutExpr != nil {
				s.OutExpr, s.HasOut = c.mirrorExpr(o.OutExpr), true
			}
			r.Operands = append(r.Operands, s)
		case *hir.AsmConst:
			ac := o.AnonConst
			r.Operands = append(r.Operands, &thir.AsmConst{Def: ac.DefId, Args: c.inlineConstArgs(ac), Ty: c.tr.NodeType(ac.HirId), Span: c.tcx.DefSpan(ac.DefId)})
		case *hir.AsmSymFn:
			r.Operands = append(r.Operands, &thir.AsmSymFn{Value: c.mirrorExpr(o.Expr)})
		case *hir.AsmSymStatic:
			r.Operands = append(r.Operands, &thir.AsmSymStatic{DefId: o.DefId})
		case *hir.AsmLabel:
			r.Operands = append(r.Operands, &thir.AsmLabel{Block: c.mirrorBlock(o.Block)})
		default:
			base.Bugf("thirbuild: unexpected asm operand %T", op.Op)
		}
	}
	return r
}

// offsetOf lowers `offset_of!` to a sum of calls of the offset_of
// intrinsic, one per (container, variant, field) step.
func (c *cx) offsetOf(e *hir.Expr) thir.ExprKind {
	intrinsic := c.tcx.RequireLangItem(middle.LangItemOffsetOf, e.Span)
	mk := func(kind thir.ExprKind, t *ty.Ty) thir.ExprId {
		return c.push(thir.Expr{TempScopeId: e.HirId.Local, Span: e.Span, Ty: t, Kind: kind})
	}
	u32 := func(v int) thir.ExprKind {
		return &thir.ExprNonHirLiteral{Lit: ty.NewScalarInt(base.U128From64(uint64(v)), 4)}
	}
	call := func(f ty.OffsetOfField) thir.ExprKind {
		funTy := ty.Instantiate(c.tcx.TypeOf(intrinsic), ty.NewArgsFromTys(f.Container))
		fun := mk(&thir.ExprZstLiteral{}, funTy)
		return c.a.exprCall.New(thir.ExprCall{Ty: funTy, Fun: fun, Args: c.ids(mk(u32(f.Variant), ty.Types.U32), mk(u32(f.Field), ty.Types.U32)), FnSpan: e.Span})
	}
	steps, ok := c.tr.OffsetOfData().Get(e.HirId)
	if !ok {
		base.Bugf("thirbuild: no offset_of data for %v", e.HirId)
	}
	var kind thir.ExprKind
	for _, s := range steps {
		next := call(s)
		if kind == nil {
			kind = next
			continue
		}
		last := mk(kind, ty.Types.Usize)
		kind = c.a.exprBinary.New(thir.ExprBinary{Op: hir.BinAdd, Lhs: last, Rhs: mk(next, ty.Types.Usize)})
	}
	if kind == nil {
		kind = &thir.ExprNonHirLiteral{Lit: ty.NewScalarInt(base.Uint128{}, 8)}
	}
	return kind
}

// loopMatch lowers `#[loop_match] loop { state = 'blk: { match state {..} } }`.
// The shape was validated by rustc for valid input; violations are bugs.
func (c *cx) loopMatch(k *hir.ExprLoop) thir.ExprKind {
	body := k.Body
	var bodyExpr *hir.Expr
	switch {
	case len(body.Stmts) == 0 && body.Expr != nil:
		bodyExpr = body.Expr
	case len(body.Stmts) == 1 && body.Expr == nil:
		switch s := body.Stmts[0].Kind.(type) {
		case *hir.StmtExpr:
			bodyExpr = s.Expr
		case *hir.StmtSemi:
			bodyExpr = s.Expr
		}
	}
	if bodyExpr == nil {
		base.Bugf("thirbuild: malformed #[loop_match]")
	}
	assign, ok := bodyExpr.Kind.(*hir.ExprAssign)
	if !ok {
		base.Bugf("thirbuild: #[loop_match] body is not an assignment")
	}
	blk, ok := assign.Rhs.Kind.(*hir.ExprBlock)
	if !ok || blk.Block.Expr == nil {
		base.Bugf("thirbuild: #[loop_match] rhs is not a block")
	}
	m, ok := blk.Block.Expr.Kind.(*hir.ExprMatch)
	if !ok {
		base.Bugf("thirbuild: #[loop_match] block is not a match")
	}
	state := c.mirrorExpr(assign.Lhs)
	scrut := c.mirrorExpr(m.Scrutinee)
	arms := c.a.armIds.Make(len(m.Arms))
	for i, a := range m.Arms {
		arms[i] = c.convertArm(a)
	}
	return &thir.ExprLoopMatch{
		State:       state,
		RegionScope: thir.NodeScope(blk.Block.HirId.Local),
		MatchData:   thir.LoopMatchMatchData{Scrutinee: scrut, Arms: arms, Span: blk.Block.Expr.Span},
	}
}

// methodCallee builds the callee of a method call or overloaded operator:
// a ZST literal of the method's FnDef type, or overloadedCallee if given.
func (c *cx) methodCallee(e *hir.Expr, span base.Span, overloadedCallee *ty.Ty) thir.Expr {
	t := overloadedCallee
	if t == nil {
		d, ok := c.tr.TypeDependentDef(e.HirId)
		if !ok {
			base.Bugf("thirbuild: no type-dependent def for method callee %v", e.HirId)
		}
		t = ty.Instantiate(c.tcx.TypeOf(d.DefId), c.tr.NodeArgs(e.HirId))
	}
	return thir.Expr{TempScopeId: e.HirId.Local, Ty: t, Span: span, Kind: &thir.ExprZstLiteral{}}
}

// convertSplattedCallee rewrites a splatted call `receiver.f(a, u, v)` /
// `f(a, u, v)` into `f(receiver, a, #[rustc_splat] (u, v))`; exactly one of
// receiver and fnExpr is set.
func (c *cx) convertSplattedCallee(call *hir.Expr, fnSpan base.Span, args []*hir.Expr, receiver, fnExpr *hir.Expr) thir.ExprKind {
	sd, ok := c.tr.SplattedDef(call.HirId)
	if !ok {
		base.Bugf("thirbuild: no splatted def for %v", call.HirId)
	}
	idx, n := int(sd.ArgIndex), int(sd.ArgCount)
	if idx+n > len(args) {
		base.Bugf("thirbuild: splatted arg index %d+%d out of bounds of %d args", idx, n, len(args))
	}
	initial := c.mirrorExprs(args[:idx])
	var tupledArgs []*hir.Expr
	if idx != len(args) && n != 0 {
		tupledArgs = args[idx : idx+n]
	}
	final := c.mirrorExprs(args[idx+n:])
	tys := make([]*ty.Ty, len(tupledArgs))
	for i, a := range tupledArgs {
		tys[i] = c.tr.ExprTyAdjusted(a)
	}
	tupled := c.push(thir.Expr{Ty: ty.NewTup(tys...), TempScopeId: call.HirId.Local, Span: call.Span, Kind: c.a.exprTuple.New(thir.ExprTuple{Fields: c.mirrorExprs(tupledArgs)})})
	var all []thir.ExprId
	if receiver != nil {
		all = append(all, c.mirrorExpr(receiver))
	} else {
		fnSpan = call.Span
	}
	all = append(all, initial...)
	all = append(all, tupled)
	all = append(all, final...)

	var fnTy *ty.Ty
	var fun thir.ExprId
	switch sd.Kind {
	case ty.SplattedFnDef:
		fnTy = ty.Instantiate(c.tcx.TypeOf(sd.DefId), c.tr.NodeArgs(call.HirId))
		fun = c.push(thir.Expr{TempScopeId: call.HirId.Local, Ty: fnTy, Span: fnSpan, Kind: &thir.ExprZstLiteral{}})
	default:
		if fnExpr == nil || !sd.FnPtrType.IsFn() {
			base.Bugf("thirbuild: malformed splatted fn pointer call")
		}
		fnTy = sd.FnPtrType
		fun = c.mirrorExpr(fnExpr)
	}
	return c.a.exprCall.New(thir.ExprCall{Ty: fnTy, Fun: fun, Args: all, FromHirCall: true, FnSpan: fnSpan})
}

func (c *cx) convertArm(a *hir.Arm) thir.ArmId {
	arm := thir.Arm{
		Pattern: c.patternFromHir(a.Pat),
		HirId:   a.HirId,
		Scope:   thir.NodeScope(a.HirId.Local),
		Span:    a.Span,
	}
	if a.Guard != nil {
		arm.Guard, arm.HasGuard = c.mirrorExpr(a.Guard), true
	}
	arm.Body = c.mirrorExpr(a.Body)
	return c.thir.PushArm(arm)
}

func (c *cx) convertPathExpr(e *hir.Expr, res hir.Res) thir.ExprKind {
	args := c.tr.NodeArgs(e.HirId)
	switch res.Kind {
	case hir.ResSelfCtor:
		return &thir.ExprZstLiteral{}
	case hir.ResLocal:
		return c.convertVar(res.LocalHirId())
	case hir.ResDef:
		switch res.Def.Tag {
		case base.DefFn, base.DefAssocFn:
			return &thir.ExprZstLiteral{}
		case base.DefCtor:
			if res.Def.CtorKind == base.CtorFn {
				return &thir.ExprZstLiteral{}
			}
			// A unit struct/variant used as a value.
			t := c.tr.NodeType(e.HirId)
			if t.Kind() != ty.Adt {
				base.Bugf("thirbuild: unexpected type %v for unit constructor", t)
			}
			adt := t.AdtDef()
			return c.a.adtExpr.New(thir.AdtExpr{AdtDef: adt, VariantIndex: adt.VariantIndexWithCtorId(res.DefId), Args: t.Args()})
		case base.DefConstParam:
			owner := c.tcx.Parent(res.DefId)
			g := c.tcx.GenericsOf(owner)
			index, ok := g.ParamDefIdIndex(c.tcx, res.DefId)
			if !ok {
				base.Bugf("thirbuild: const param %v not in generics of %v", res.DefId, owner)
			}
			return c.a.exprConstParam.New(thir.ExprConstParam{Param: ty.ParamConst{Index: index, Name: c.tcx.ItemName(res.DefId)}, DefId: res.DefId})
		case base.DefConst, base.DefAssocConst:
			return c.a.exprNamedConst.New(thir.ExprNamedConst{DefId: res.DefId, Args: args})
		case base.DefStatic:
			// `STATIC` is the place `*&STATIC` (`*&raw` for extern and
			// mutable statics); thread-locals are distinguished.
			id := res.DefId
			t := c.staticPtrTy(id)
			var kind thir.ExprKind
			if c.tcx.IsThreadLocalStatic(id) {
				kind = &thir.ExprThreadLocalRef{DefId: id}
			} else {
				kind = &thir.ExprStaticRef{Ty: t, DefId: id}
			}
			return c.a.exprDeref.New(thir.ExprDeref{Arg: c.push(thir.Expr{Ty: t, TempScopeId: e.HirId.Local, Span: e.Span, Kind: kind})})
		}
	}
	base.Bugf("thirbuild: res %v not supported in path expression", res)
	return nil
}

// staticPtrTy is rustc static_ptr_ty: `*mut T` for mutable statics,
// `*const T` for extern statics, `&T` otherwise.
func (c *cx) staticPtrTy(def base.DefId) *ty.Ty {
	t := c.tcx.NormalizeErasingRegions(c.typingEnv, c.tcx.TypeOf(def))
	switch {
	case c.tcx.IsMutableStatic(def):
		return ty.NewMutPtr(t)
	case c.tcx.IsForeignItem(def):
		return ty.NewImmPtr(t)
	}
	return ty.NewImmRef(t)
}

// convertVar lowers a local: an UpvarRef when the variable is an upvar of
// the closure being lowered (captures are handled in MIR).
func (c *cx) convertVar(v hir.HirId) thir.ExprKind {
	if c.isUpvar(v) {
		return &thir.ExprUpvarRef{ClosureDefId: c.bodyOwner, VarHirId: thir.LocalVarId{HirId: v}}
	}
	return c.a.exprVarRef.New(thir.ExprVarRef{Id: thir.LocalVarId{HirId: v}})
}

func (c *cx) isUpvar(v hir.HirId) bool {
	if !c.upvarsSet {
		c.upvars, c.upvarsSet = c.tcx.UpvarsMentioned(c.bodyOwner), true
	}
	if c.upvars == nil {
		return false
	}
	_, ok := c.upvars.IndexOf(v)
	return ok
}

func (c *cx) overloadedOperator(e *hir.Expr, args []thir.ExprId) thir.ExprKind {
	fun := c.push(c.methodCallee(e, e.Span, nil))
	return c.a.exprCall.New(thir.ExprCall{Ty: c.thir.Expr(fun).Ty, Fun: fun, Args: args, FnSpan: e.Span})
}

// overloadedPlace lowers an overloaded `*x` or `x[y]` of type placeTy: the
// method returns a reference with the receiver's mutability, which is
// dereferenced.
func (c *cx) overloadedPlace(e *hir.Expr, placeTy, overloadedCallee *ty.Ty, args []thir.ExprId, span base.Span) thir.ExprKind {
	recv := c.thir.Expr(args[0]).Ty
	if recv.Kind() != ty.Ref {
		base.Bugf("thirbuild: overloaded place receiver %v is not a reference", recv)
	}
	refTy := ty.NewRef(placeTy, recv.Mutbl())
	fun := c.push(c.methodCallee(e, span, overloadedCallee))
	funTy := c.thir.Expr(fun).Ty
	ref := c.push(thir.Expr{TempScopeId: e.HirId.Local, Ty: refTy, Span: span, Kind: c.a.exprCall.New(thir.ExprCall{Ty: funTy, Fun: fun, Args: args, FnSpan: span})})
	return c.a.exprDeref.New(thir.ExprDeref{Arg: ref})
}

// convertCapturedHirPlace lowers a captured place as seen from the closure
// creation site: the root variable followed by the projections.
func (c *cx) convertCapturedHirPlace(closure *hir.Expr, place *ty.HirPlace) thir.Expr {
	temp := closure.HirId.Local
	if place.Base.Kind != ty.PlaceUpvar {
		base.Bugf("thirbuild: expected an upvar, found %v", place.Base)
	}
	e := thir.Expr{TempScopeId: temp, Ty: place.BaseTy, Span: closure.Span, Kind: c.convertVar(place.Base.Upvar.VarPath.HirId)}
	for _, proj := range place.Projections {
		var kind thir.ExprKind
		switch proj.Kind.Tag {
		case ty.ProjDeref:
			kind = c.a.exprDeref.New(thir.ExprDeref{Arg: c.push(e)})
		case ty.ProjField:
			kind = c.a.exprField.New(thir.ExprField{Lhs: c.push(e), VariantIndex: proj.Kind.Variant, Name: proj.Kind.Field})
		case ty.ProjOpaqueCast:
			kind = &thir.ExprValueExpr{Source: c.push(e)}
		case ty.ProjUnwrapUnsafeBinder:
			kind = &thir.ExprPlaceUnwrapUnsafeBinder{Source: c.push(e)}
		default:
			// Index and Subslice are never captured.
			continue
		}
		e = thir.Expr{TempScopeId: temp, Ty: proj.Ty, Span: closure.Span, Kind: kind}
	}
	return e
}

func (c *cx) captureUpvar(closure *hir.Expr, cp *ty.CapturedPlace, upvarTy *ty.Ty) thir.Expr {
	place := c.convertCapturedHirPlace(closure, &cp.Place)
	temp := closure.HirId.Local
	switch cp.Info.CaptureKind.Kind {
	case ty.CaptureByValue:
		return place
	case ty.CaptureByUse:
		sp := place.Span
		return thir.Expr{TempScopeId: temp, Ty: upvarTy, Span: closure.Span, Kind: &thir.ExprByUse{Expr: c.push(place), Span: sp}}
	}
	bk := thir.BorrowShared
	switch cp.Info.CaptureKind.Borrow {
	case ty.BorrowUniqueImmutable:
		bk = thir.BorrowMutClosureCapture
	case ty.BorrowMutable:
		bk = thir.BorrowMut
	}
	return thir.Expr{TempScopeId: temp, Ty: upvarTy, Span: closure.Span, Kind: c.a.exprBorrow.New(thir.ExprBorrow{BorrowKind: bk, Arg: c.push(place)})}
}

// savesUserProvidedTy reports whether rustc's typeck records a user type
// annotation for the written type h lowering to t
// (FnCtxt::lower_ty_saving_user_provided_ty): when t can contain user
// lifetime bounds (can_contain_user_lifetime_bounds), i.e. it has free
// regions (references, trait objects, ADTs with lifetime parameters),
// aliases, inference variables (`_`) or type/const parameters.
func (c *cx) savesUserProvidedTy(h *hir.Ty, t *ty.Ty) bool {
	if t.Flags()&ty.HasParam != 0 {
		return true
	}
	w := ty.NewWalker(ty.TypeArg(t))
	for a, ok := w.Next(); ok; a, ok = w.Next() {
		if !a.IsType() {
			continue
		}
		switch u := a.Ty(); u.Kind() {
		case ty.FnPtr:
			// Regions of fn pointer signatures are late-bound (not free)
			// unless written explicitly; aliases inside still count.
			for b := range u.Walk() {
				if b.IsType() && b.Ty().Kind() == ty.Alias {
					return true
				}
			}
			w.SkipCurrentSubtree()
		case ty.Ref, ty.Dynamic, ty.Alias:
			return true
		case ty.Adt:
			if c.tcx.GenericsOf(u.AdtDef().Did).OwnLifetimes > 0 {
				return true
			}
		}
	}
	v := &inferFinder{}
	v.Self = v
	hir.VisitTyUnambig(v, h)
	return v.found
}

// inferFinder finds a `_` in a written type.
type inferFinder struct {
	hir.VisitorBase
	found bool
}

func (v *inferFinder) VisitInfer(hir.HirId, base.Span, hir.InferKind) { v.found = true }
