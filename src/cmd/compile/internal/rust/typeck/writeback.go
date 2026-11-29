package typeck

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/ty"
)

// Writeback: a port of rustc_hir_typeck/src/writeback.rs (old solver).
//
// Tables rustc writes back that our TypeckResults does not keep (see its
// doc) are skipped: closure_size_eval, closure_fake_reads,
// closure_kind_origins, user provided types/sigs,
// rust_2024_migration_desugared_pats, coroutine_stalled_predicates,
// transmutes_to_check, offloads_to_check,
// potentially_region_dependent_goals, used_trait_imports. Regions are
// erased already, so the region folding of rustc's Resolver is a no-op;
// the new-solver normalization in Resolver is reduced to revealing the
// opaque types this body defines (revealDefinedOpaques) and the
// generic_const_exprs const normalization is not ported.

// resolveTypeVarsInBody fully resolves every table of the results being
// built and returns the final results (not frozen yet) (rustc
// resolve_type_vars_in_body). It also runs rustc's
// detect_opaque_types_added_during_writeback, which the rustc driver calls
// right after it.
func (fcx *FnCtxt) resolveTypeVarsInBody(body *hir.Body) *ty.TypeckResults {
	tcx := fcx.tcx
	itemDefId := tcx.HirBodyOwnerDefId(body.Id())

	wb := &writebackCx{fcx: fcx, results: ty.NewTypeckResults(body.Id().HirId.Owner)}
	wb.results.ReserveLocalIds(len(fcx.locals))
	wb.VisitorBase.Self = wb
	for _, p := range body.Params {
		wb.visitNodeId(p.Pat.Span, p.HirId)
	}
	switch tcx.BodyOwnerKind(itemDefId) {
	case hir.BodyOwnerConst, hir.BodyOwnerInlineConst, hir.BodyOwnerStatic,
		hir.BodyOwnerStaticMut, hir.BodyOwnerGlobalAsm:
		// The type of a const or static is used during THIR building.
		wb.visitNodeId(body.Value.Span, tcx.LocalDefIdToHirId(itemDefId))
	}
	wb.VisitBody(body)
	wb.visitMinCaptureMap()
	wb.visitLiberatedFnSigs()
	wb.visitFruFieldTypes()
	checked := wb.visitOpaqueTypes()
	wb.visitCoercionCasts()
	wb.visitOffsetOfContainerTypes()

	fcx.detectOpaqueTypesAddedDuringWriteback(checked)
	return wb.results
}

// writebackCx walks the HIR of the body, moving every entry of the
// in-progress results into fresh results with all inference variables
// resolved (rustc WritebackCx).
type writebackCx struct {
	hir.VisitorBase
	fcx     *FnCtxt
	results *ty.TypeckResults
}

// wbResolve fully resolves v; an unresolved variable means the program
// needs a type annotation, which rustc reports as an error (rustc
// WritebackCx::resolve).
func wbResolve[T ty.Foldable[T]](wb *writebackCx, v T, span base.Span) T {
	r, err := infer.FullyResolve(wb.fcx.infcx, v)
	if err != nil {
		base.Bugf("typeck: type annotations needed at %v: %v", span, err)
	}
	return revealDefinedOpaques(wb, r)
}

// revealDefinedOpaques replaces the opaque types this body defines by
// their hidden types. rustc's Resolver deeply normalizes every written-back
// value with the next trait solver, which the reference toolchain enables
// globally; in the defining scope that normalizes such opaques to their
// hidden types (so, e.g., the liberated signature of `fn f() -> impl Fn()`
// returns the closure type).
func revealDefinedOpaques[T ty.Foldable[T]](wb *writebackCx, v T) T {
	infcx := wb.fcx.infcx
	if v.Flags()&ty.HasTyOpaque == 0 || len(infcx.DefiningOpaqueTypes()) == 0 {
		return v
	}
	var f *ty.BottomUpFolder
	f = &ty.BottomUpFolder{TyOp: func(t *ty.Ty) *ty.Ty {
		if t.Kind() != ty.Alias || t.AliasKind() != ty.Opaque || !infcx.CanDefineOpaqueTy(t.DefId()) {
			return t
		}
		h, ok := infcx.LookupOpaqueHiddenType(infer.OpaqueTypeKey{Def: t.DefId(), Args: t.Args()})
		if !ok {
			return t
		}
		hidden, err := infer.FullyResolve(infcx, h.Ty)
		if err != nil {
			return t
		}
		return f.FoldTy(hidden)
	}}
	return v.FoldWith(f)
}

// writeTyToTypeckResults records the final type of node id (rustc
// write_ty_to_typeck_results).
func (wb *writebackCx) writeTyToTypeckResults(id hir.HirId, t *ty.Ty) {
	if t.HasInfer() {
		base.Bugf("typeck: %v can't be put into typeck results", t)
	}
	wb.results.NodeTypes().Insert(id, t)
}

// popAdjustment drops the last adjustment of node id, returning it.
func (wb *writebackCx) popAdjustment(id hir.HirId) (ty.Adjustment, bool) {
	a, ok := wb.results.Adjustments().Get(id)
	if !ok || len(a) == 0 {
		return ty.Adjustment{}, false
	}
	last := a[len(a)-1]
	wb.results.Adjustments().Insert(id, a[:len(a)-1])
	return last, true
}

// clearOverload removes the method resolution recorded for an operator
// expression that turned out to be builtin.
func (wb *writebackCx) clearOverload(id hir.HirId) bool {
	_, had := wb.results.TypeDependentDefs().Remove(id)
	wb.results.NodeArgsTable().Remove(id)
	return had
}

// fixScalarBuiltinExpr clears the overloaded-operator resolution of unary,
// binary and compound-assignment operators on scalars, which are builtin,
// together with the autoref adjustments of by-ref operands (rustc
// fix_scalar_builtin_expr).
func (wb *writebackCx) fixScalarBuiltinExpr(e *hir.Expr) {
	r := wb.results
	switch k := e.Kind.(type) {
	case *hir.ExprUnary:
		if k.Op == hir.UnNeg || k.Op == hir.UnNot {
			if r.NodeType(k.Expr.HirId).IsScalar() {
				wb.clearOverload(e.HirId)
			}
		}
	case *hir.ExprBinary:
		// Builtin operations on primitives were never resolved to a method
		// (checkOverloadedBinop): only resolved ones carry the autorefs.
		if r.NodeType(k.Lhs.HirId).IsScalar() && r.NodeType(k.Rhs.HirId).IsScalar() && wb.clearOverload(e.HirId) {
			if !k.Op.Node.IsByValue() {
				wb.popAdjustment(k.Lhs.HirId)
				wb.popAdjustment(k.Rhs.HirId)
			}
		}
	case *hir.ExprAssignOp:
		if r.NodeType(k.Lhs.HirId).IsScalar() && r.NodeType(k.Rhs.HirId).IsScalar() && wb.clearOverload(e.HirId) {
			wb.popAdjustment(k.Lhs.HirId)
		}
	}
}

// isBuiltinIndex reports whether indexing e (base type baseTy, index type
// indexTy) is builtin slice/array indexing by usize whose result type
// matches (rustc is_builtin_index).
func (wb *writebackCx) isBuiltinIndex(e *hir.Expr, baseTy, indexTy *ty.Ty) bool {
	elem, ok := baseTy.BuiltinIndex()
	if !ok {
		return false
	}
	exp := wb.results.ExprTyOpt(e)
	return exp != nil && elem == exp && indexTy == ty.Types.Usize
}

// fixIndexBuiltinExpr turns an index expression whose base is a slice or
// array indexed by usize back into builtin indexing: the Index method
// resolution and the base's autoref (plus the unsizing before it) are
// removed (rustc fix_index_builtin_expr).
func (wb *writebackCx) fixIndexBuiltinExpr(e *hir.Expr) {
	k, ok := e.Kind.(*hir.ExprIndex)
	if !ok {
		return
	}
	baseTy := wb.results.ExprTyAdjusted(k.Base)
	if baseTy.Kind() != ty.Ref {
		return
	}
	indexTy := wb.results.ExprTyAdjusted(k.Index)
	if !wb.isBuiltinIndex(e, baseTy.Elem(), indexTy) {
		return
	}
	wb.clearOverload(e.HirId)
	if last, ok := wb.popAdjustment(k.Base.HirId); ok &&
		last.Kind.Kind == ty.AdjustPointer && last.Kind.Pointer.Kind == ty.Unsize {
		wb.popAdjustment(k.Base.HirId)
	}
}

// VisitExpr writes back an expression, its closure parameters and body,
// its field indices, then fixes builtin operators (rustc visit_expr).
func (wb *writebackCx) VisitExpr(e *hir.Expr) {
	switch k := e.Kind.(type) {
	case *hir.Closure:
		body := wb.fcx.tcx.HirBody(k.Body)
		for _, p := range body.Params {
			wb.visitNodeId(e.Span, p.HirId)
		}
		wb.VisitBody(body)
	case *hir.ExprStruct:
		for _, f := range k.Fields {
			wb.visitFieldId(f.HirId)
		}
	case *hir.ExprFieldAccess, *hir.ExprOffsetOf:
		wb.visitFieldId(e.HirId)
	}

	wb.visitNodeId(e.Span, e.HirId)
	hir.WalkExpr(wb, e)

	wb.fixScalarBuiltinExpr(e)
	wb.fixIndexBuiltinExpr(e)
}

// VisitInlineConst writes back an inline const and its body (rustc
// visit_inline_const).
func (wb *writebackCx) VisitInlineConst(c *hir.ConstBlock) {
	wb.visitNodeId(wb.fcx.tcx.DefSpan(c.DefId), c.HirId)
	wb.VisitBody(wb.fcx.tcx.HirBody(c.Body))
}

// VisitGenericParam rejects generic parameters (only type and const ones
// exist in our HIR), which cannot occur inside a body (rustc visit_generic_param).
func (wb *writebackCx) VisitGenericParam(p *hir.GenericParam) {
	base.Bugf("typeck: unexpected generic param in body at %v", p.Span)
}

// VisitBlock writes back a block (rustc visit_block).
func (wb *writebackCx) VisitBlock(b *hir.Block) {
	wb.visitNodeId(b.Span, b.HirId)
	hir.WalkBlock(wb, b)
}

// VisitPat writes back a pattern's binding mode, field indices, skipped
// ref pats, pattern adjustments and type (rustc visit_pat).
func (wb *writebackCx) VisitPat(p *hir.Pat) {
	switch k := p.Kind.(type) {
	case *hir.PatBinding:
		bm := wb.fcx.results.ExtractBindingMode(p.HirId, p.Span)
		wb.results.PatBindingModes().Insert(p.HirId, bm)
	case *hir.PatStruct:
		for _, f := range k.Fields {
			wb.visitFieldId(f.HirId)
		}
	}
	wb.visitSkippedRefPats(p.HirId)
	wb.visitPatAdjustments(p.Span, p.HirId)
	wb.visitNodeId(p.Span, p.HirId)
	hir.WalkPat(wb, p)
}

// VisitPatExpr writes back a pattern literal/path (rustc visit_pat_expr).
func (wb *writebackCx) VisitPatExpr(e *hir.PatExpr) {
	wb.visitNodeId(e.Span, e.HirId)
	hir.WalkPatExpr(wb, e)
}

// VisitLocal writes back the type of a `let` (rustc visit_local).
func (wb *writebackCx) VisitLocal(l *hir.LetStmt) {
	hir.WalkLocal(wb, l)
	t := wbResolve(wb, wb.fcx.localTy(l.Span, l.HirId), l.Span)
	wb.writeTyToTypeckResults(l.HirId, t)
}

// VisitTy writes back the lowered type of a HIR type, if recorded (rustc
// visit_ty).
func (wb *writebackCx) VisitTy(t *hir.Ty) {
	hir.WalkTy(wb, t)
	if nt := wb.fcx.nodeTyOpt(t.HirId); nt != nil {
		wb.writeTyToTypeckResults(t.HirId, wbResolve(wb, nt, t.Span))
	}
}

// VisitInfer writes back the type inferred for a `_`, if recorded (rustc
// visit_infer).
func (wb *writebackCx) VisitInfer(id hir.HirId, span base.Span, _ hir.InferKind) {
	wb.VisitId(id)
	if nt := wb.fcx.nodeTyOpt(id); nt != nil {
		wb.writeTyToTypeckResults(id, wbResolve(wb, nt, span))
	}
}

// visitMinCaptureMap writes back the minimal captures of every closure,
// resolving the types in their places (rustc visit_min_capture_map).
func (wb *writebackCx) visitMinCaptureMap() {
	tcx := wb.fcx.tcx
	for _, closure := range wb.fcx.results.ClosuresWithCaptures() {
		src := wb.fcx.results.ClosureMinCaptures(closure)
		dst := &ty.RootVariableMinCaptureList{}
		src.Entries(func(v hir.HirId, places []ty.CapturedPlace) {
			out := make([]ty.CapturedPlace, len(places))
			for i, cp := range places {
				span := base.Span{}
				if cp.Info.PathExprId != hir.InvalidHirId {
					span = tcx.HirSpan(cp.Info.PathExprId)
				} else {
					span = tcx.DefSpan(closure)
				}
				cp.Place = wb.resolvePlace(cp.Place, span)
				out[i] = cp
			}
			dst.Set(v, out)
		})
		wb.results.SetClosureMinCaptures(closure, dst)
	}
}

// resolvePlace returns p with every type resolved.
func (wb *writebackCx) resolvePlace(p ty.HirPlace, span base.Span) ty.HirPlace {
	p.BaseTy = wbResolve(wb, p.BaseTy, span)
	projs := make([]ty.HirProjection, len(p.Projections))
	for i, pr := range p.Projections {
		pr.Ty = wbResolve(wb, pr.Ty, span)
		projs[i] = pr
	}
	p.Projections = projs
	return p
}

// visitCoercionCasts copies the set of coercion casts (rustc
// visit_coercion_casts).
func (wb *writebackCx) visitCoercionCasts() {
	wb.fcx.results.CoercionCasts().Items(func(id hir.ItemLocalId) bool {
		wb.results.SetCoercionCast(id)
		return true
	})
}

// visitFieldId moves the field index of node id (rustc visit_field_id).
func (wb *writebackCx) visitFieldId(id hir.HirId) {
	if i, ok := wb.fcx.results.FieldIndices().Remove(id); ok {
		wb.results.FieldIndices().Insert(id, i)
	}
}

// visitNodeId moves the type-dependent def, splatted def, adjustments,
// type and generic args of node id, resolving them (rustc visit_node_id).
func (wb *writebackCx) visitNodeId(span base.Span, id hir.HirId) {
	src := wb.fcx.results
	if d, ok := src.TypeDependentDefs().Remove(id); ok {
		wb.results.TypeDependentDefs().Insert(id, d)
	}
	if d, ok := src.SplattedDefs().Remove(id); ok {
		if d.FnPtrType != nil {
			d.FnPtrType = wbResolve(wb, d.FnPtrType, span)
		}
		wb.results.SplattedDefs().Insert(id, d)
	}

	wb.visitAdjustments(span, id)

	wb.writeTyToTypeckResults(id, wbResolve(wb, wb.fcx.nodeTy(id), span))

	if args, ok := src.NodeArgsOpt(id); ok {
		args = wbResolve(wb, args, span)
		wb.results.NodeArgsTable().Insert(id, args)
	}
}

// visitAdjustments moves and resolves the adjustments of node id (rustc
// visit_adjustments).
func (wb *writebackCx) visitAdjustments(span base.Span, id hir.HirId) {
	adj, ok := wb.fcx.results.Adjustments().Remove(id)
	if !ok {
		return
	}
	out := make([]ty.Adjustment, len(adj))
	for i, a := range adj {
		a.Target = wbResolve(wb, a.Target, span)
		out[i] = a
	}
	wb.results.Adjustments().Insert(id, out)
}

// visitPatAdjustments moves and resolves the implicit derefs of pattern id
// (rustc visit_pat_adjustments).
func (wb *writebackCx) visitPatAdjustments(span base.Span, id hir.HirId) {
	adj, ok := wb.fcx.results.PatAdjustments().Remove(id)
	if !ok {
		return
	}
	out := make([]ty.PatAdjustment, len(adj))
	for i, a := range adj {
		a.Source = wbResolve(wb, a.Source, span)
		out[i] = a
	}
	wb.results.PatAdjustments().Insert(id, out)
}

// visitSkippedRefPats moves the skipped-ref-pat mark of pattern id (rustc
// visit_skipped_ref_pats).
func (wb *writebackCx) visitSkippedRefPats(id hir.HirId) {
	if wb.fcx.results.SkippedRefPats().Remove(id) {
		wb.results.SkippedRefPats().Insert(id)
	}
}

// visitLiberatedFnSigs resolves the liberated signatures (rustc
// visit_liberated_fn_sigs).
func (wb *writebackCx) visitLiberatedFnSigs() {
	owner := wb.results.HirOwner
	wb.fcx.results.LiberatedFnSigs().Items(func(local hir.ItemLocalId, sig *ty.FnSig) bool {
		id := hir.HirId{Owner: owner, Local: local}
		wb.results.LiberatedFnSigs().Insert(id, wbResolve(wb, sig, wb.fcx.tcx.HirSpan(id)))
		return true
	})
}

// visitFruFieldTypes resolves the field types of functional record updates
// (rustc visit_fru_field_types).
func (wb *writebackCx) visitFruFieldTypes() {
	owner := wb.results.HirOwner
	wb.fcx.results.FruFieldTypes().Items(func(local hir.ItemLocalId, tys []*ty.Ty) bool {
		id := hir.HirId{Owner: owner, Local: local}
		span := wb.fcx.tcx.HirSpan(id)
		out := make([]*ty.Ty, len(tys))
		for i, t := range tys {
			out[i] = wbResolve(wb, t, span)
		}
		wb.results.FruFieldTypes().Insert(id, out)
		return true
	})
}

// visitOffsetOfContainerTypes resolves the container types of
// `offset_of!` expressions (rustc visit_offset_of_container_types).
func (wb *writebackCx) visitOffsetOfContainerTypes() {
	owner := wb.results.HirOwner
	wb.fcx.results.OffsetOfData().Items(func(local hir.ItemLocalId, fields []ty.OffsetOfField) bool {
		id := hir.HirId{Owner: owner, Local: local}
		span := wb.fcx.tcx.HirSpan(id)
		out := make([]ty.OffsetOfField, len(fields))
		for i, f := range fields {
			f.Container = wbResolve(wb, f.Container, span)
			out[i] = f
		}
		wb.results.OffsetOfData().Insert(id, out)
		return true
	})
}

// visitOpaqueTypes records the hidden type of every opaque type defined by
// the body, mapped to the opaque's own generics, and returns the size of
// the opaque type storage it inspected (rustc visit_opaque_types, old
// solver). The defining-use-args check, hidden type mismatches and
// recursive opaques only reject invalid programs: the latter two are
// internal compiler errors here, the former is not ported.
func (wb *writebackCx) visitOpaqueTypes() infer.OpaqueTypeStorageEntries {
	infcx := wb.fcx.infcx
	entries := infcx.CloneOpaqueTypes()
	num := infcx.OpaqueTypeStorageNumEntries()
	for _, e := range entries {
		span := e.Hidden.Span
		hidden := wbResolve(wb, e.Hidden.Ty, span)
		key := infer.OpaqueTypeKey{Def: e.Key.Def, Args: wbResolve(wb, e.Key.Args, span)}
		if hidden.Kind() == ty.Alias && hidden.AliasKind() == ty.Opaque &&
			hidden.DefId() == key.Def && hidden.Args() == key.Args {
			continue
		}

		h := remapGenericParamsToDeclarationParams(wb.fcx, key, hidden, span)
		if prev, ok := wb.results.HiddenType(key.Def); ok {
			if prev.Ty != h.Ty {
				base.Bugf("typeck: concrete type differs from previous defining opaque type use of %v: %v vs %v at %v",
					key.Def, prev.Ty, h.Ty, span)
			}
			if !prev.Span.IsDummy() {
				h.Span = prev.Span
			}
		}
		wb.results.AddHiddenType(h)
	}

	for _, h := range wb.results.HiddenTypes {
		v := &hasRecursiveOpaque{def: h.Def, results: wb.results}
		if h.Ty.VisitWith(v) {
			base.Bugf("typeck: cannot resolve opaque type %v at %v", h.Def, h.Span)
		}
	}
	return num
}

// hasRecursiveOpaque finds a use of opaque def in a hidden type, looking
// through the hidden types of other opaques of the same body (rustc
// HasRecursiveOpaque).
type hasRecursiveOpaque struct {
	def     base.DefId
	seen    map[base.DefId]bool
	results *ty.TypeckResults
}

// VisitTy implements ty.TypeVisitor.
func (v *hasRecursiveOpaque) VisitTy(t *ty.Ty) bool {
	if t.Kind() == ty.Alias && t.AliasKind() == ty.Opaque {
		def := t.DefId()
		if def == v.def {
			return true
		}
		if !v.seen[def] {
			if v.seen == nil {
				v.seen = make(map[base.DefId]bool)
			}
			v.seen[def] = true
			if h, ok := v.results.HiddenType(def); ok {
				if ty.Instantiate(h.Ty, t.Args()).VisitWith(v) {
					return true
				}
			}
		}
	}
	return ty.SuperVisitTy(v, t)
}

// VisitConst implements ty.TypeVisitor.
func (v *hasRecursiveOpaque) VisitConst(c *ty.Const) bool { return ty.SuperVisitConst(v, c) }
