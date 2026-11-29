package typeck

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// The expression use visitor: a port of
// rustc_hir_typeck/src/expr_use_visitor.rs for the `&FnCtxt` type
// information context. It walks a body and reports every place that is
// consumed, copied, borrowed, mutated, bound or fake-read to a Delegate,
// using the in-progress typeck results (types resolved through the
// inference context). rustc's Result plumbing is dropped: every error
// path is a broken invariant (base.Bugf).

// fakeReadCauseKind is the variant of a [fakeReadCause].
type fakeReadCauseKind uint8

const (
	// fakeReadForMatchedPlace: the scrutinee of a refutable match.
	fakeReadForMatchedPlace fakeReadCauseKind = iota
	// fakeReadForLet: the initializer of an irrefutable pattern.
	fakeReadForLet
)

// fakeReadCause is the part of rustc's mir::FakeReadCause the visitor
// produces: why a place is fake-read and, for upvar places, the closure.
type fakeReadCause struct {
	Kind       fakeReadCauseKind
	HasClosure bool
	Closure    base.DefId
}

// Delegate receives the uses the ExprUseVisitor finds (rustc
// euv::Delegate). diag is the id rustc uses for diagnostics, which also
// becomes the capture expression of closure captures.
type Delegate interface {
	// consume: the value at the place is moved.
	consume(p *ty.PlaceWithHirId, diag hir.HirId)
	// useCloned: the value is used by `.use` and is UseCloned.
	useCloned(p *ty.PlaceWithHirId, diag hir.HirId)
	// borrow: the place is borrowed with kind bk.
	borrow(p *ty.PlaceWithHirId, diag hir.HirId, bk ty.BorrowKind)
	// copy: the Copy value at the place is copied (rustc's default
	// forwards to an immutable borrow).
	copy(p *ty.PlaceWithHirId, diag hir.HirId)
	// mutate: the place is assigned to.
	mutate(p *ty.PlaceWithHirId, diag hir.HirId)
	// bind: a binding is initialized (rustc's default forwards to mutate).
	bind(p *ty.PlaceWithHirId, diag hir.HirId)
	// fakeRead: the place is fake-read for cause.
	fakeRead(p *ty.PlaceWithHirId, cause fakeReadCause, diag hir.HirId)
}

// ExprUseVisitor walks the body of fcx.bodyDefId reporting uses to its
// delegate (rustc ExprUseVisitor with Cx = &FnCtxt).
type ExprUseVisitor struct {
	fcx      *FnCtxt
	delegate Delegate
	// upvars are the upvars of the body owner, nil if it is not a closure
	// or captures nothing.
	upvars *middle.UpvarMap
}

// newExprUseVisitor returns a visitor for the body fcx checks.
func newExprUseVisitor(fcx *FnCtxt, d Delegate) *ExprUseVisitor {
	return &ExprUseVisitor{fcx: fcx, delegate: d, upvars: fcx.tcx.UpvarsMentioned(fcx.bodyDefId)}
}

// hasUpvar reports whether v is an upvar of the body owner.
func (v *ExprUseVisitor) hasUpvar(id hir.HirId) bool {
	if v.upvars == nil {
		return false
	}
	_, ok := v.upvars.Get(id)
	return ok
}

// typeIsCopyModuloRegions is rustc's InferCtxt::type_is_copy_modulo_regions
// in the visitor's param env.
func (v *ExprUseVisitor) typeIsCopyModuloRegions(t *ty.Ty) bool {
	return fcxTypeIsCopyModuloRegions(v.fcx, t)
}

// fcxTypeIsCopyModuloRegions reports whether t (resolved as far as known)
// is known to be Copy in fcx's param env.
func fcxTypeIsCopyModuloRegions(fcx *FnCtxt, t *ty.Ty) bool {
	t = fcx.deeplyResolveIgnoringRegions(t)
	copyDef := fcx.tcx.RequireLangItem(middle.LangItemCopy, base.Span{})
	return traits.TypeKnownToMeetBoundModuloRegions(fcx.infcx, fcx.paramEnv, t, copyDef)
}

// typeIsUseClonedModuloRegions is rustc's
// InferCtxt::type_is_use_cloned_modulo_regions.
func (v *ExprUseVisitor) typeIsUseClonedModuloRegions(t *ty.Ty) bool {
	t = v.fcx.deeplyResolveIgnoringRegions(t)
	def := v.fcx.tcx.RequireLangItem(middle.LangItemUseCloned, base.Span{})
	return traits.TypeKnownToMeetBoundModuloRegions(v.fcx.infcx, v.fcx.paramEnv, t, def)
}

// consumeBody walks the parameters and the value of body.
func (v *ExprUseVisitor) consumeBody(body *hir.Body) {
	for _, param := range body.Params {
		paramTy := v.patTyAdjusted(param.Pat)
		paramPlace := v.catRvalue(param.HirId, paramTy)
		v.fakeReadScrutinee(&paramPlace, false)
		v.walkPat(&paramPlace, param.Pat, false)
	}
	v.consumeExpr(body.Value)
}

// consumeOrCopy reports a move or, for Copy types, a copy.
func (v *ExprUseVisitor) consumeOrCopy(p *ty.PlaceWithHirId, diag hir.HirId) {
	if v.typeIsCopyModuloRegions(p.Place.Ty()) {
		v.delegate.copy(p, diag)
	} else {
		v.delegate.consume(p, diag)
	}
}

// consumeCloneOrCopy reports the use of `x.use`: a copy, a use-clone or a
// move.
func (v *ExprUseVisitor) consumeCloneOrCopy(p *ty.PlaceWithHirId, diag hir.HirId) {
	switch t := p.Place.Ty(); {
	case v.typeIsCopyModuloRegions(t):
		v.delegate.copy(p, diag)
	case v.typeIsUseClonedModuloRegions(t):
		v.delegate.useCloned(p, diag)
	default:
		v.delegate.consume(p, diag)
	}
}

func (v *ExprUseVisitor) consumeExprs(exprs []*hir.Expr) {
	for _, e := range exprs {
		v.consumeExpr(e)
	}
}

// consumeExpr reports the value of e as consumed and walks e.
func (v *ExprUseVisitor) consumeExpr(e *hir.Expr) {
	p := v.catExpr(e)
	v.consumeOrCopy(&p, p.HirId)
	v.walkExpr(e)
}

// consumeOrCloneExpr is consumeExpr for the operand of `.use`.
func (v *ExprUseVisitor) consumeOrCloneExpr(e *hir.Expr) {
	p := v.catExpr(e)
	v.consumeCloneOrCopy(&p, p.HirId)
	v.walkExpr(e)
}

// mutateExpr reports e as assigned to and walks it.
func (v *ExprUseVisitor) mutateExpr(e *hir.Expr) {
	p := v.catExpr(e)
	v.delegate.mutate(&p, p.HirId)
	v.walkExpr(e)
}

// borrowExpr reports e as borrowed with bk and walks it.
func (v *ExprUseVisitor) borrowExpr(e *hir.Expr, bk ty.BorrowKind) {
	p := v.catExpr(e)
	v.delegate.borrow(&p, p.HirId, bk)
	v.walkExpr(e)
}

// walkExpr reports the uses inside e (after its adjustments).
func (v *ExprUseVisitor) walkExpr(e *hir.Expr) {
	v.walkAdjustment(e)

	switch k := e.Kind.(type) {
	case *hir.ExprPath:
	case *hir.ExprType:
		v.walkExpr(k.Expr)
	case *hir.ExprUnsafeBinderCast:
		v.walkExpr(k.Expr)
	case *hir.ExprUnary:
		if k.Op == hir.UnDeref {
			v.walkExpr(k.Expr)
		} else {
			v.consumeExpr(k.Expr)
		}
	case *hir.ExprFieldAccess:
		v.walkExpr(k.Expr)
	case *hir.ExprIndex:
		v.walkExpr(k.Base)
		v.consumeExpr(k.Index)
	case *hir.ExprCall:
		v.consumeExpr(k.Fn)
		v.consumeExprs(k.Args)
	case *hir.ExprUse:
		v.consumeOrCloneExpr(k.Expr)
	case *hir.ExprMethodCall:
		v.consumeExpr(k.Receiver)
		v.consumeExprs(k.Args)
	case *hir.ExprStruct:
		v.walkStructExpr(k.Fields, &k.Tail)
	case *hir.ExprTup:
		v.consumeExprs(k.Elems)
	case *hir.ExprIf:
		v.consumeExpr(k.Cond)
		v.consumeExpr(k.Then)
		if k.Else != nil {
			v.consumeExpr(k.Else)
		}
	case *hir.LetExpr:
		v.walkLocal(k.Init, k.Pat, nil)
	case *hir.ExprMatch:
		discrPlace := v.catExpr(k.Scrutinee)
		v.fakeReadScrutinee(&discrPlace, true)
		v.walkExpr(k.Scrutinee)
		for _, arm := range k.Arms {
			v.walkArm(&discrPlace, arm)
		}
	case *hir.ExprArray:
		v.consumeExprs(k.Elems)
	case *hir.ExprAddrOf:
		v.borrowExpr(k.Expr, ty.BorrowKindFromMutbl(euvMutbl(k.Mutbl)))
	case *hir.InlineAsm:
		for _, op := range k.Operands {
			switch o := op.Op.(type) {
			case *hir.AsmIn:
				v.consumeExpr(o.Expr)
			case *hir.AsmOut:
				if o.Expr != nil {
					v.mutateExpr(o.Expr)
				}
			case *hir.AsmInOut:
				v.mutateExpr(o.Expr)
			case *hir.AsmSplitInOut:
				v.consumeExpr(o.InExpr)
				if o.OutExpr != nil {
					v.mutateExpr(o.OutExpr)
				}
			case *hir.AsmConst, *hir.AsmSymFn, *hir.AsmSymStatic:
			case *hir.AsmLabel:
				v.walkBlock(o.Block)
			default:
				base.Bugf("typeck: euv: unexpected asm operand %T", op.Op)
			}
		}
	case *hir.ExprContinue, *hir.ExprLit, *hir.ConstBlock, *hir.ExprOffsetOf, *hir.ExprErr:
	case *hir.ExprLoop:
		v.walkBlock(k.Body)
	case *hir.ExprBinary:
		v.consumeExpr(k.Lhs)
		v.consumeExpr(k.Rhs)
	case *hir.ExprBlock:
		v.walkBlock(k.Block)
	case *hir.ExprBreak:
		if k.Value != nil {
			v.consumeExpr(k.Value)
		}
	case *hir.ExprRet:
		if k.Value != nil {
			v.consumeExpr(k.Value)
		}
	case *hir.ExprBecome:
		v.consumeExpr(k.Expr)
	case *hir.ExprAssign:
		v.mutateExpr(k.Lhs)
		v.consumeExpr(k.Rhs)
	case *hir.ExprCast:
		v.consumeExpr(k.Expr)
	case *hir.ExprDropTemps:
		v.consumeExpr(k.Expr)
	case *hir.ExprAssignOp:
		if v.fcx.results.IsMethodCall(e) {
			v.consumeExpr(k.Lhs)
		} else {
			v.mutateExpr(k.Lhs)
		}
		v.consumeExpr(k.Rhs)
	case *hir.ExprRepeat:
		v.consumeExpr(k.Elem)
	case *hir.Closure:
		v.walkCaptures(k)
	case *hir.ExprYield:
		v.consumeExpr(k.Value)
	default:
		base.Bugf("typeck: euv: unexpected expression %T", e.Kind)
	}
}

// walkStmt reports the uses of a statement; nested items are skipped.
func (v *ExprUseVisitor) walkStmt(s *hir.Stmt) {
	switch k := s.Kind.(type) {
	case *hir.LetStmt:
		if k.Init != nil {
			v.walkLocal(k.Init, k.Pat, k.Els)
		}
	case *hir.StmtItem:
	case *hir.StmtExpr:
		v.consumeExpr(k.Expr)
	case *hir.StmtSemi:
		v.consumeExpr(k.Expr)
	}
}

// fakeReadScrutinee reports the fake read of a matched place.
func (v *ExprUseVisitor) fakeReadScrutinee(discr *ty.PlaceWithHirId, refutable bool) {
	cause := fakeReadCause{Kind: fakeReadForLet}
	if refutable {
		cause.Kind = fakeReadForMatchedPlace
	}
	if discr.Place.Base.Kind == ty.PlaceUpvar {
		cause.HasClosure = true
		cause.Closure = discr.Place.Base.Upvar.ClosureExprId
	}
	v.delegate.fakeRead(discr, cause, discr.HirId)
}

// walkLocal reports `let pat = init else { els }`.
func (v *ExprUseVisitor) walkLocal(init *hir.Expr, pat *hir.Pat, els *hir.Block) {
	v.walkExpr(init)
	place := v.catExpr(init)
	v.fakeReadScrutinee(&place, els != nil)
	v.walkPat(&place, pat, false)
	if els != nil {
		v.walkBlock(els)
	}
}

// walkBlock reports the statements and consumes the tail of a block.
func (v *ExprUseVisitor) walkBlock(b *hir.Block) {
	for _, s := range b.Stmts {
		v.walkStmt(s)
	}
	if b.Expr != nil {
		v.consumeExpr(b.Expr)
	}
}

// walkStructExpr consumes the field initializers and, for `..base`, the
// fields of base that are not mentioned.
func (v *ExprUseVisitor) walkStructExpr(fields []*hir.ExprField, tail *hir.StructTailExpr) {
	for _, f := range fields {
		v.consumeExpr(f.Expr)
		if _, ok := v.fcx.results.OptFieldIndex(f.HirId); !ok {
			base.Bugf("typeck: euv: couldn't resolve index for field at %v", f.Span)
		}
	}
	if tail.Kind != hir.StructTailBase {
		return
	}
	with := tail.Base
	withPlace := v.catExpr(with)
	t := v.fcx.structurallyResolveType(with.Span, withPlace.Place.Ty())
	if t.Kind() != ty.Adt || !t.AdtDef().IsStruct() {
		base.Bugf("typeck: euv: with expression doesn't evaluate to a struct at %v", with.Span)
	}
	for fIndex, withField := range t.AdtDef().NonEnumVariant().Fields {
		mentioned := false
		for _, f := range fields {
			if i, ok := v.fcx.results.OptFieldIndex(f.HirId); ok && i == fIndex {
				mentioned = true
				break
			}
		}
		if !mentioned {
			fieldPlace := v.catProjection(with.HirId, withPlace, v.fcx.tcx.TypeOfInstantiated(withField.Did, t.Args()), ty.FieldProjection(fIndex, 0))
			v.consumeOrCopy(&fieldPlace, fieldPlace.HirId)
		}
	}
	v.walkExpr(with)
}

// walkAdjustment reports the uses performed by the adjustments of e.
func (v *ExprUseVisitor) walkAdjustment(e *hir.Expr) {
	adjustments := v.fcx.results.ExprAdjustments(e)
	place := v.catExprUnadjusted(e)
	for i := range adjustments {
		adj := &adjustments[i]
		last := i+1 == len(adjustments)
		switch adj.Kind.Kind {
		case ty.AdjustNeverToAny, ty.AdjustPointer:
			v.consumeOrCopy(&place, place.HirId)
		case ty.AdjustDeref:
			if adj.Kind.DerefKind == ty.DerefOverloaded {
				v.delegate.borrow(&place, place.HirId, ty.BorrowKindFromMutbl(adj.Kind.OverloadedMutbl))
			}
		case ty.AdjustBorrow:
			v.walkAutoref(&place, adj.Kind.Borrow)
		case ty.AdjustGenericReborrow:
			if !last {
				base.Bugf("typeck: euv: generic reborrow adjustment must be terminal at %v", e.Span)
			}
			v.delegate.borrow(&place, place.HirId, ty.BorrowKindFromMutbl(adj.Kind.Mutbl))
		}
		place = v.catExprAdjusted(e, place, adj)
	}
}

// walkAutoref reports the borrow of an autoref applied to basePlace.
func (v *ExprUseVisitor) walkAutoref(basePlace *ty.PlaceWithHirId, autoref ty.AutoBorrow) {
	v.delegate.borrow(basePlace, basePlace.HirId, ty.BorrowKindFromMutbl(autoref.Mutability()))
}

// walkArm reports a match arm: its pattern, guard and body.
func (v *ExprUseVisitor) walkArm(discr *ty.PlaceWithHirId, arm *hir.Arm) {
	v.walkPat(discr, arm.Pat, arm.Guard != nil)
	if arm.Guard != nil {
		v.consumeExpr(arm.Guard)
	}
	v.consumeExpr(arm.Body)
}

// walkPat reports the reads, borrows, moves and bindings performed by
// matching pat against discr; it mirrors how MIR building lowers matches.
func (v *ExprUseVisitor) walkPat(discr *ty.PlaceWithHirId, pat *hir.Pat, hasGuard bool) {
	results := v.fcx.results
	v.catPattern(*discr, pat, func(place *ty.PlaceWithHirId, pat *hir.Pat) {
		readDiscriminant := func() { v.delegate.borrow(place, discr.HirId, ty.BorrowImmutable) }

		switch k := pat.Kind.(type) {
		case *hir.PatBinding:
			bm := results.ExtractBindingMode(pat.HirId, pat.Span)
			patTy := v.nodeTy(pat.HirId)
			bindingPlace := v.catRes(pat.HirId, pat.Span, patTy, hir.LocalRes(k.VarHirId))
			v.delegate.bind(&bindingPlace, bindingPlace.HirId)
			if hasGuard {
				readDiscriminant()
			}
			if bm.ByRef.Yes {
				v.delegate.borrow(place, discr.HirId, ty.BorrowKindFromMutbl(euvMutbl(bm.ByRef.Mutability)))
			} else {
				v.consumeOrCopy(place, discr.HirId)
			}
		case *hir.PatDeref:
			if m := results.DerefPatBorrowMode(place.Place.Ty(), k.Sub); m.Kind == ty.DerefPatBorrow {
				v.delegate.borrow(place, discr.HirId, ty.BorrowKindFromMutbl(m.Mutbl))
			}
		case *hir.PatNever:
			readDiscriminant()
		case *hir.PatExpr:
			if path, ok := k.Kind.(*hir.PatExprPath); ok {
				res := results.QPathRes(path.QPath, k.HirId)
				if res.IsDef(base.DefConst) || res.IsDef(base.DefAssocConst) {
					readDiscriminant()
				} else if v.isMultivariantAdt(place.Place.Ty(), k.Span) {
					readDiscriminant()
				}
			} else {
				readDiscriminant()
			}
		case *hir.PatRange:
			readDiscriminant()
		case *hir.PatStruct, *hir.PatTupleStruct:
			if v.isMultivariantAdt(place.Place.Ty(), pat.Span) {
				readDiscriminant()
			}
		case *hir.PatSlice:
			bare := len(k.Before) == 0 && k.Slice != nil && len(k.After) == 0
			if !bare && !place.Place.Ty().PeelRefs().IsArray() {
				readDiscriminant()
			}
		case *hir.PatOr, *hir.PatRef, *hir.PatGuard, *hir.PatTuple, *hir.PatWild, *hir.PatMissing, *hir.PatErr:
		default:
			base.Bugf("typeck: euv: unexpected pattern %T", pat.Kind)
		}
	})
}

// walkCaptures reports the captures of a nested closure as uses of the
// current body: places local to the current closure are skipped, and
// upvar places are rebased onto the current closure.
//
// rustc first replays the nested closure's fake reads (closure_fake_reads);
// those are borrowck-only and not kept in ty.TypeckResults, so they are not
// replayed (fake reads never influence captures).
func (v *ExprUseVisitor) walkCaptures(closure *hir.Closure) {
	tcx := v.fcx.tcx
	bodyOwnerIsClosure := tcx.BodyOwnerKind(v.fcx.bodyDefId) == hir.BodyOwnerClosure

	minCaptures := v.fcx.results.ClosureMinCaptures(closure.DefId)
	if minCaptures == nil {
		return
	}
	minCaptures.Entries(func(varHirId hir.HirId, minList []ty.CapturedPlace) {
		if v.upvars == nil {
			if bodyOwnerIsClosure {
				return
			}
		} else if !v.hasUpvar(varHirId) {
			return
		}
		for i := range minList {
			captured := &minList[i]
			info := captured.Info
			var placeBase ty.HirPlaceBase
			if bodyOwnerIsClosure {
				placeBase = ty.HirPlaceBase{Kind: ty.PlaceUpvar, Upvar: ty.NewUpvarId(varHirId, v.fcx.bodyDefId)}
			} else {
				placeBase = ty.HirPlaceBase{Kind: ty.PlaceLocal, Local: varHirId}
			}
			id := info.PathExprId
			if id == hir.InvalidHirId {
				id = info.CaptureKindExprId
				if id == hir.InvalidHirId {
					id = tcx.LocalDefIdToHirId(closure.DefId)
				}
			}
			p := ty.PlaceWithHirId{HirId: id, Place: ty.HirPlace{
				BaseTy:      captured.Place.BaseTy,
				Base:        placeBase,
				Projections: slices.Clone(captured.Place.Projections),
			}}
			switch info.CaptureKind.Kind {
			case ty.CaptureByValue:
				v.consumeOrCopy(&p, p.HirId)
			case ty.CaptureByUse:
				v.consumeCloneOrCopy(&p, p.HirId)
			case ty.CaptureByRef:
				v.delegate.borrow(&p, p.HirId, info.CaptureKind.Borrow)
			}
		}
	})
}

// ---- categorization (rustc's cat_* methods) ----

// expectAndResolveType resolves the recorded type t of node id.
func (v *ExprUseVisitor) expectAndResolveType(id hir.HirId, t *ty.Ty) *ty.Ty {
	if t == nil {
		base.Bugf("typeck: euv: no type for node %s", v.fcx.tcx.HirIdToString(id))
	}
	return v.fcx.deeplyResolveIgnoringRegions(t)
}

func (v *ExprUseVisitor) nodeTy(id hir.HirId) *ty.Ty {
	return v.expectAndResolveType(id, v.fcx.results.NodeTypeOpt(id))
}

func (v *ExprUseVisitor) exprTy(e *hir.Expr) *ty.Ty {
	return v.expectAndResolveType(e.HirId, v.fcx.results.ExprTyOpt(e))
}

func (v *ExprUseVisitor) exprTyAdjusted(e *hir.Expr) *ty.Ty {
	return v.expectAndResolveType(e.HirId, v.fcx.results.ExprTyAdjustedOpt(e))
}

// patTyAdjusted returns the type pat matches against, including implicit
// derefs of match ergonomics (the outermost type).
func (v *ExprUseVisitor) patTyAdjusted(pat *hir.Pat) *ty.Ty {
	if adj, ok := v.fcx.results.PatAdjustments().Get(pat.HirId); ok {
		if len(adj) > 0 {
			return adj[0].Source
		}
	} else if r, ok := pat.Kind.(*hir.PatRef); ok && v.fcx.results.SkippedRefPats().Contains(pat.HirId) {
		return v.patTyAdjusted(r.Sub)
	}
	return v.patTyUnadjusted(pat)
}

// patTyUnadjusted is patTyAdjusted ignoring implicit derefs; for a by-ref
// binding it returns the type of the borrowed value.
func (v *ExprUseVisitor) patTyUnadjusted(pat *hir.Pat) *ty.Ty {
	baseTy := v.nodeTy(pat.HirId)
	if _, ok := pat.Kind.(*hir.PatBinding); !ok {
		return baseTy
	}
	bm, ok := v.fcx.results.PatBindingModes().Get(pat.HirId)
	if !ok {
		base.Bugf("typeck: euv: missing binding mode at %v", pat.Span)
	}
	if !bm.ByRef.Yes {
		return baseTy
	}
	if bm.ByRef.Pinned == hir.Pinned {
		pinned, ok := euvPinnedTy(baseTy)
		if !ok {
			base.Bugf("typeck: euv: by-pin-ref binding of non-`Pin` type at %v", pat.Span)
		}
		baseTy = pinned
	}
	t, ok := v.fcx.structurallyResolveType(pat.Span, baseTy).BuiltinDeref(false)
	if !ok {
		base.Bugf("typeck: euv: by-ref binding of non-derefable type at %v", pat.Span)
	}
	return t
}

// euvPinnedTy returns T for `Pin<T>` (rustc Ty::pinned_ty).
func euvPinnedTy(t *ty.Ty) (*ty.Ty, bool) {
	if t.Kind() == ty.Adt && t.AdtDef().IsPin() {
		return t.Args().TypeAt(0), true
	}
	return nil, false
}

// catExpr categorizes e after all its adjustments.
func (v *ExprUseVisitor) catExpr(e *hir.Expr) ty.PlaceWithHirId {
	return v.catExprWith(e, v.fcx.results.ExprAdjustments(e))
}

// catExprWith categorizes e after adjustments; only builtin derefs need
// the place of the previous adjustment.
func (v *ExprUseVisitor) catExprWith(e *hir.Expr, adjustments []ty.Adjustment) ty.PlaceWithHirId {
	n := len(adjustments)
	if n == 0 {
		return v.catExprUnadjusted(e)
	}
	return v.catExprAdjustedWith(e, func() ty.PlaceWithHirId { return v.catExprWith(e, adjustments[:n-1]) }, &adjustments[n-1])
}

// catExprAdjusted applies one adjustment to the place previous.
func (v *ExprUseVisitor) catExprAdjusted(e *hir.Expr, previous ty.PlaceWithHirId, adj *ty.Adjustment) ty.PlaceWithHirId {
	return v.catExprAdjustedWith(e, func() ty.PlaceWithHirId { return previous }, adj)
}

func (v *ExprUseVisitor) catExprAdjustedWith(e *hir.Expr, previous func() ty.PlaceWithHirId, adj *ty.Adjustment) ty.PlaceWithHirId {
	target := v.fcx.deeplyResolveIgnoringRegions(adj.Target)
	switch adj.Kind.Kind {
	case ty.AdjustDeref:
		var b ty.PlaceWithHirId
		if adj.Kind.DerefKind == ty.DerefOverloaded {
			b = v.catRvalue(e.HirId, ty.NewRef(target, adj.Kind.OverloadedMutbl))
		} else {
			b = previous()
		}
		return v.catDeref(e.HirId, b)
	default:
		return v.catRvalue(e.HirId, target)
	}
}

// catExprUnadjusted categorizes e ignoring its adjustments.
func (v *ExprUseVisitor) catExprUnadjusted(e *hir.Expr) ty.PlaceWithHirId {
	exprTy := v.exprTy(e)
	results := v.fcx.results
	switch k := e.Kind.(type) {
	case *hir.ExprUnary:
		if k.Op != hir.UnDeref {
			break
		}
		if results.IsMethodCall(e) {
			return v.catOverloadedPlace(e, k.Expr)
		}
		return v.catDeref(e.HirId, v.catExpr(k.Expr))
	case *hir.ExprFieldAccess:
		b := v.catExpr(k.Expr)
		idx, ok := results.FieldIndices().Get(e.HirId)
		if !ok {
			base.Bugf("typeck: euv: field index not found at %v", e.Span)
		}
		return v.catProjection(e.HirId, b, exprTy, ty.FieldProjection(idx, 0))
	case *hir.ExprIndex:
		if results.IsMethodCall(e) {
			return v.catOverloadedPlace(e, k.Base)
		}
		return v.catProjection(e.HirId, v.catExpr(k.Base), exprTy, ty.HirProjectionKind{Tag: ty.ProjIndex})
	case *hir.ExprPath:
		res := results.QPathRes(k.QPath, e.HirId)
		return v.catRes(e.HirId, e.Span, exprTy, res)
	case *hir.ExprType:
		return v.catExpr(k.Expr)
	case *hir.ExprUnsafeBinderCast:
		if k.Kind == hir.UnsafeBinderWrap {
			break
		}
		return v.catProjection(e.HirId, v.catExpr(k.Expr), exprTy, ty.HirProjectionKind{Tag: ty.ProjUnwrapUnsafeBinder})
	}
	return v.catRvalue(e.HirId, exprTy)
}

// catRes categorizes a path resolving to res.
func (v *ExprUseVisitor) catRes(id hir.HirId, span base.Span, exprTy *ty.Ty, res hir.Res) ty.PlaceWithHirId {
	switch res.Kind {
	case hir.ResSelfCtor:
		return v.catRvalue(id, exprTy)
	case hir.ResDef:
		switch res.Def.Tag {
		case base.DefCtor, base.DefConst, base.DefConstParam, base.DefAssocConst, base.DefFn, base.DefAssocFn:
			return v.catRvalue(id, exprTy)
		case base.DefStatic:
			return ty.PlaceWithHirId{HirId: id, Place: ty.HirPlace{BaseTy: exprTy, Base: ty.HirPlaceBase{Kind: ty.PlaceStaticItem}}}
		}
	case hir.ResLocal:
		if v.hasUpvar(res.LocalHirId()) {
			return v.catUpvar(id, res.LocalHirId())
		}
		return ty.PlaceWithHirId{HirId: id, Place: ty.HirPlace{BaseTy: exprTy, Base: ty.HirPlaceBase{Kind: ty.PlaceLocal, Local: res.LocalHirId()}}}
	}
	base.Bugf("typeck: euv: unexpected definition %v at %v", res, span)
	return ty.PlaceWithHirId{}
}

// catUpvar categorizes an upvar of the current closure.
func (v *ExprUseVisitor) catUpvar(id, varId hir.HirId) ty.PlaceWithHirId {
	upvarId := ty.NewUpvarId(varId, v.fcx.bodyDefId)
	return ty.PlaceWithHirId{HirId: id, Place: ty.HirPlace{BaseTy: v.nodeTy(varId), Base: ty.HirPlaceBase{Kind: ty.PlaceUpvar, Upvar: upvarId}}}
}

// catRvalue is a temporary of type t.
func (v *ExprUseVisitor) catRvalue(id hir.HirId, t *ty.Ty) ty.PlaceWithHirId {
	return ty.PlaceWithHirId{HirId: id, Place: ty.HirPlace{BaseTy: t, Base: ty.HirPlaceBase{Kind: ty.PlaceRvalue}}}
}

// catProjection extends basePlace with a projection of kind producing t;
// projecting out of an opaque type first casts to the hidden type.
func (v *ExprUseVisitor) catProjection(node hir.HirId, basePlace ty.PlaceWithHirId, t *ty.Ty, kind ty.HirProjectionKind) ty.PlaceWithHirId {
	placeTy := basePlace.Place.Ty()
	projections := slices.Clone(basePlace.Place.Projections)
	nodeTy := v.fcx.results.NodeType(node)
	if nodeTy != placeTy {
		rt := v.fcx.structurallyResolveType(v.fcx.tcx.HirSpan(basePlace.HirId), placeTy)
		if rt.Kind() == ty.Alias && rt.AliasKind() == ty.Opaque {
			projections = append(projections, ty.HirProjection{Ty: nodeTy, Kind: ty.HirProjectionKind{Tag: ty.ProjOpaqueCast}})
		}
	}
	projections = append(projections, ty.HirProjection{Ty: t, Kind: kind})
	return ty.PlaceWithHirId{HirId: node, Place: ty.HirPlace{BaseTy: basePlace.Place.BaseTy, Base: basePlace.Place.Base, Projections: projections}}
}

// catOverloadedPlace categorizes `*base` / `base[i]` implemented by
// Deref(Mut)/Index(Mut): a deref of the returned reference temporary.
func (v *ExprUseVisitor) catOverloadedPlace(e, baseExpr *hir.Expr) ty.PlaceWithHirId {
	placeTy := v.exprTy(e)
	baseTy := v.exprTyAdjusted(baseExpr)
	rt := v.fcx.structurallyResolveType(baseExpr.Span, baseTy)
	if rt.Kind() != ty.Ref {
		base.Bugf("typeck: euv: cat_overloaded_place: base is not a reference at %v", e.Span)
	}
	b := v.catRvalue(e.HirId, ty.NewRef(placeTy, rt.Mutbl()))
	return v.catDeref(e.HirId, b)
}

// catDeref dereferences basePlace with a builtin deref.
func (v *ExprUseVisitor) catDeref(node hir.HirId, basePlace ty.PlaceWithHirId) ty.PlaceWithHirId {
	cur := basePlace.Place.Ty()
	derefTy, ok := v.fcx.structurallyResolveType(v.fcx.tcx.HirSpan(basePlace.HirId), cur).BuiltinDeref(true)
	if !ok {
		base.Bugf("typeck: euv: explicit deref of non-derefable type %v", cur)
	}
	projections := append(slices.Clone(basePlace.Place.Projections), ty.HirProjection{Ty: derefTy, Kind: ty.HirProjectionKind{Tag: ty.ProjDeref}})
	return ty.PlaceWithHirId{HirId: node, Place: ty.HirPlace{BaseTy: basePlace.Place.BaseTy, Base: basePlace.Place.Base, Projections: projections}}
}

// variantIndexForAdt returns the variant a struct or tuple struct pattern
// matches.
func (v *ExprUseVisitor) variantIndexForAdt(qpath hir.QPath, patId hir.HirId, span base.Span) int {
	res := v.fcx.results.QPathRes(qpath, patId)
	t := v.fcx.structurallyResolveType(span, v.fcx.results.NodeType(patId))
	if t.Kind() != ty.Adt {
		base.Bugf("typeck: euv: struct or tuple struct pattern not applied to an ADT at %v", span)
	}
	adt := t.AdtDef()
	switch res.Kind {
	case hir.ResSelfCtor, hir.ResSelfTyParam, hir.ResSelfTyAlias:
		return 0
	case hir.ResDef:
		switch res.Def.Tag {
		case base.DefVariant:
			return adt.VariantIndexWithId(res.DefId)
		case base.DefCtor:
			if res.Def.CtorOf == base.CtorOfVariant {
				return adt.VariantIndexWithCtorId(res.DefId)
			}
			return 0
		case base.DefStruct, base.DefUnion, base.DefTyAlias, base.DefAssocTy:
			return 0
		}
	}
	base.Bugf("typeck: euv: expected ADT path, found %v", res)
	return 0
}

// totalFieldsInAdtVariant returns the number of fields of the variant a
// pattern matches.
func (v *ExprUseVisitor) totalFieldsInAdtVariant(patId hir.HirId, variant int, span base.Span) int {
	t := v.fcx.structurallyResolveType(span, v.fcx.results.NodeType(patId))
	if t.Kind() != ty.Adt {
		base.Bugf("typeck: euv: struct or tuple struct pattern not applied to an ADT at %v", span)
	}
	return len(t.AdtDef().Variant(variant).Fields)
}

// totalFieldsInTuple returns the arity of the tuple a pattern matches.
func (v *ExprUseVisitor) totalFieldsInTuple(patId hir.HirId, span base.Span) int {
	t := v.fcx.structurallyResolveType(span, v.fcx.results.NodeType(patId))
	if t.Kind() != ty.Tuple {
		base.Bugf("typeck: euv: tuple pattern not applied to a tuple at %v", span)
	}
	return t.TupleFields().Len()
}

// catPattern walks pat against place, calling op with the place each
// subpattern matches (after applying the pattern's implicit adjustments).
func (v *ExprUseVisitor) catPattern(place ty.PlaceWithHirId, pat *hir.Pat, op func(*ty.PlaceWithHirId, *hir.Pat)) {
	results := v.fcx.results
	adjustments, _ := results.PatAdjustments().Get(pat.HirId)
	for i := range adjustments {
		switch adjustments[i].Kind {
		case ty.PatBuiltinDeref:
			place = v.catDeref(pat.HirId, place)
		case ty.PatOverloadedDeref:
			fake := &hir.Pat{HirId: pat.HirId, Kind: &hir.PatDeref{Sub: pat}, Span: pat.Span, DefaultBindingModes: pat.DefaultBindingModes}
			op(&place, fake)
			var target *ty.Ty
			if i+1 < len(adjustments) {
				target = adjustments[i+1].Source
			} else {
				target = v.patTyUnadjusted(pat)
			}
			place = v.patDerefPlace(pat.HirId, place, pat, target)
		case ty.PatPinDeref:
			target, ok := euvPinnedTy(adjustments[i].Source)
			if !ok {
				base.Bugf("typeck: euv: `PinDeref` of non-pinned-reference type at %v", pat.Span)
			}
			place = v.catProjection(pat.HirId, place, target, ty.FieldProjection(0, 0))
			place = v.catDeref(pat.HirId, place)
		}
	}

	op(&place, pat)

	switch k := pat.Kind.(type) {
	case *hir.PatTuple:
		total := v.totalFieldsInTuple(pat.HirId, pat.Span)
		hir.EnumerateAndAdjust(len(k.Pats), total, k.DotDot, func(fieldIndex, i int) {
			sub := k.Pats[i]
			subPlace := v.catProjection(pat.HirId, place, v.patTyAdjusted(sub), ty.FieldProjection(fieldIndex, 0))
			v.catPattern(subPlace, sub, op)
		})
	case *hir.PatTupleStruct:
		variant := v.variantIndexForAdt(k.QPath, pat.HirId, pat.Span)
		total := v.totalFieldsInAdtVariant(pat.HirId, variant, pat.Span)
		hir.EnumerateAndAdjust(len(k.Pats), total, k.DotDot, func(fieldIndex, i int) {
			sub := k.Pats[i]
			subPlace := v.catProjection(pat.HirId, place, v.patTyAdjusted(sub), ty.FieldProjection(fieldIndex, variant))
			v.catPattern(subPlace, sub, op)
		})
	case *hir.PatStruct:
		variant := v.variantIndexForAdt(k.QPath, pat.HirId, pat.Span)
		for _, fp := range k.Fields {
			fieldTy := v.patTyAdjusted(fp.Pat)
			idx, ok := results.FieldIndices().Get(fp.HirId)
			if !ok {
				base.Bugf("typeck: euv: no index for a field at %v", fp.Span)
			}
			fieldPlace := v.catProjection(pat.HirId, place, fieldTy, ty.FieldProjection(idx, variant))
			v.catPattern(fieldPlace, fp.Pat, op)
		}
	case *hir.PatOr:
		for _, alt := range k.Pats {
			v.catPattern(place, alt, op)
		}
	case *hir.PatBinding:
		if k.Sub != nil {
			v.catPattern(place, k.Sub, op)
		}
	case *hir.PatGuard:
		v.catPattern(place, k.Sub, op)
	case *hir.PatRef:
		if results.SkippedRefPats().Contains(pat.HirId) {
			v.catPattern(place, k.Sub, op)
		} else {
			v.catPattern(v.catDeref(pat.HirId, place), k.Sub, op)
		}
	case *hir.PatDeref:
		t := v.patTyAdjusted(k.Sub)
		v.catPattern(v.patDerefPlace(pat.HirId, place, k.Sub, t), k.Sub, op)
	case *hir.PatSlice:
		elemTy, ok := v.fcx.structurallyResolveType(pat.Span, place.Place.Ty()).BuiltinIndex()
		if !ok {
			base.Bugf("typeck: euv: explicit index of non-indexable type at %v", pat.Span)
		}
		eltPlace := v.catProjection(pat.HirId, place, elemTy, ty.HirProjectionKind{Tag: ty.ProjIndex})
		for _, b := range k.Before {
			v.catPattern(eltPlace, b, op)
		}
		if k.Slice != nil {
			slicePlace := v.catProjection(pat.HirId, place, v.patTyAdjusted(k.Slice), ty.HirProjectionKind{Tag: ty.ProjSubslice})
			v.catPattern(slicePlace, k.Slice, op)
		}
		for _, a := range k.After {
			v.catPattern(eltPlace, a, op)
		}
	}
}

// patDerefPlace is the place the inner pattern of a deref pattern matches:
// a builtin deref for boxes, otherwise the deref of the temporary holding
// the result of Deref::deref / DerefMut::deref_mut.
func (v *ExprUseVisitor) patDerefPlace(id hir.HirId, basePlace ty.PlaceWithHirId, inner *hir.Pat, target *ty.Ty) ty.PlaceWithHirId {
	m := v.fcx.results.DerefPatBorrowMode(basePlace.Place.Ty(), inner)
	if m.Kind == ty.DerefPatBox {
		return v.catDeref(id, basePlace)
	}
	b := v.catRvalue(id, ty.NewRef(target, m.Mutbl))
	return v.catDeref(id, b)
}

// isMultivariantAdt reports whether matching t may need to read its
// discriminant (several variants, or a non-exhaustive variant list).
func (v *ExprUseVisitor) isMultivariantAdt(t *ty.Ty, span base.Span) bool {
	t = v.fcx.structurallyResolveType(span, t)
	if t.Kind() != ty.Adt {
		return false
	}
	def := t.AdtDef()
	return len(def.Variants) > 1 || def.IsVariantListNonExhaustive()
}

// euvMutbl converts a HIR mutability to the ty one.
func euvMutbl(m hir.Mutability) ty.Mutability {
	if m == hir.Mut {
		return ty.Mut
	}
	return ty.Immut
}
