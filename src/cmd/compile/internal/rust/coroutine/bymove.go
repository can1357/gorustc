package coroutine

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirxform"
	"cmd/compile/internal/rust/ty"
)

// By-move bodies of coroutine-closures (rustc coroutine/by_move_body.rs).
//
// The coroutine of an async closure borrows the closure's upvars; calling
// the closure through AsyncFnOnce/FnOnce consumes the closure, so the
// returned coroutine must own them. That call uses a second body of the
// coroutine, the by-move body, where the captures that borrow from the
// parent closure are taken by value instead. It lives in a
// SyntheticCoroutineBody definition, child of the coroutine-closure,
// which the resolver's def collector creates for every async closure
// right after the coroutine definition (so its index is the coroutine's
// plus one).

// fieldRemapping says how an upvar field of the by-ref coroutine maps to
// the by-move coroutine: field and type of the parent closure's capture,
// whether to peel the deref of a by-ref child capture, and the projections
// bridging the parent capture to the child's captured place.
type fieldRemapping struct {
	field     mir.FieldIdx
	ty        *ty.Ty
	peelDeref bool
	bridging  []ty.HirProjection
}

// coroutineByMoveBodyDefId is rustc's coroutine_by_move_body_def_id: the
// definition whose built MIR is the by-move body of coroutine def (the
// coroutine itself for FnOnce coroutine-closures). It feeds the queries of
// the synthetic definition.
func coroutineByMoveBodyDefId(tcx *middle.Ctxt, coroutineDef base.DefId) base.DefId {
	// rustc's mir_built is the built body after its pass list; gorustc's
	// MirBuilt is the raw body, so apply those passes to a copy.
	body := tcx.MirBuilt(coroutineDef).Borrow().Clone()
	mirxform.RunMirBuiltPasses(tcx, body)
	if k := tcx.CoroutineKind(coroutineDef); k.Tag != ty.DesugaredCoroutine || k.Source != ty.SourceClosure {
		base.Bugf("coroutine: by-move body of %v, which is not the coroutine of a coroutine-closure", tcx.DefPathStr(coroutineDef))
	}
	coroutineTy := body.LocalDecls[selfArg].Ty
	if coroutineTy.Kind() != ty.Coroutine {
		base.Bugf("coroutine: by-move body of non-coroutine receiver %v", coroutineTy)
	}
	coroutineKind, ok := coroutineTy.CoroutineArgs().KindTy().ToOptClosureKind()
	if !ok {
		base.Bugf("coroutine: coroutine %v has no closure kind", coroutineTy)
	}

	parentDef := tcx.Parent(coroutineDef)
	parentTy := tcx.TypeOf(parentDef)
	if parentTy.Kind() != ty.CoroutineClosure {
		base.Bugf("coroutine: parent of %v is not a coroutine-closure", tcx.DefPathStr(coroutineDef))
	}
	parentArgs := parentTy.Args().AsCoroutineClosure()
	sig := parentArgs.CoroutineClosureSig()
	numArgs := sig.TupledInputsTy.TupleFields().Len()

	parentCaptures := tcx.ClosureCaptures(parentDef)
	childCaptures := tcx.ClosureCaptures(coroutineDef)[numArgs:]
	remapping := map[mir.FieldIdx]fieldRemapping{}
	ty.AnalyzeCoroutineClosureCaptures(parentCaptures, childCaptures, func(pi int, parent *ty.CapturedPlace, ci int, child *ty.CapturedPlace) {
		// The projections of the child capture beyond the parent's.
		bridging := append([]ty.HirProjection(nil), child.Place.Projections[len(parent.Place.Projections):]...)
		// A by-ref parent capture needs a deref before them.
		if parent.IsByRef() {
			bridging = append([]ty.HirProjection{{Ty: parent.Place.Ty(), Kind: ty.HirProjectionKind{Tag: ty.ProjDeref}}}, bridging...)
		}
		// A by-ref child capture becomes by-value: peel the deref of its
		// uses in the body.
		peel := false
		if child.IsByRef() {
			if !parent.IsByRef() && coroutineKind == ty.ClosureFnOnce {
				base.Bugf("coroutine: FnOnce coroutine-closure returns a coroutine borrowing from its body")
			}
			peel = true
		}
		parentTy := parent.Place.Ty()
		if parent.Info.CaptureKind.Kind == ty.CaptureByRef {
			parentTy = ty.NewRef(parentTy, parent.Info.CaptureKind.Borrow.ToMutblLossy())
		}
		remapping[mir.FieldIdx(ci+numArgs)] = fieldRemapping{field: mir.FieldIdx(pi + numArgs), ty: parentTy, peelDeref: peel, bridging: bridging}
	})

	if coroutineKind == ty.ClosureFnOnce {
		if len(remapping) != len(parentCaptures) {
			base.Bugf("coroutine: FnOnce coroutine-closure capture mismatch")
		}
		// The by-move body is the body itself.
		return coroutineDef
	}

	byMoveTy := sig.ToCoroutineGivenKindAndUpvars(parentArgs.ParentArgs(), coroutineDef, ty.ClosureFnOnce,
		parentArgs.TupledUpvarsTy(), parentArgs.CoroutineCapturesByRefTy())

	byMove := body
	mir.WalkBodyMut(&makeByMoveBody{remapping: remapping, byMoveTy: byMoveTy}, byMove)

	bodyDef := syntheticCoroutineBodyDef(tcx, coroutineDef, parentDef)
	byMove.Source = mir.ItemSource(bodyDef)

	// The synthetic definition inherits the by-ref coroutine's
	// properties; its type is the by-move coroutine type.
	middle.CodegenFnAttrsQuery.Feed(tcx, bodyDef, tcx.CodegenFnAttrs(coroutineDef))
	middle.ConstnessQuery.Feed(tcx, bodyDef, tcx.Constness(coroutineDef))
	middle.CoroutineKindQuery.Feed(tcx, bodyDef, tcx.CoroutineKind(coroutineDef))
	middle.ExplicitPredicatesOfQuery.Feed(tcx, bodyDef, tcx.ExplicitPredicatesOf(coroutineDef))
	middle.PredicatesOfQuery.Feed(tcx, bodyDef, tcx.PredicatesOf(coroutineDef))
	middle.GenericsOfQuery.Feed(tcx, bodyDef, tcx.GenericsOf(coroutineDef))
	middle.ParamEnvQuery.Feed(tcx, bodyDef, tcx.ParamEnv(coroutineDef))
	middle.TypeOfQuery.Feed(tcx, bodyDef, byMoveTy)
	middle.MirBuiltQuery.Feed(tcx, bodyDef, mir.NewSteal(byMove))
	return bodyDef
}

// syntheticCoroutineBodyDef returns the SyntheticCoroutineBody definition
// the def collector created for the coroutine of coroutine-closure parent:
// the definition right after the coroutine's.
func syntheticCoroutineBodyDef(tcx *middle.Ctxt, coroutineDef, parent base.DefId) base.DefId {
	def := base.DefId{Krate: coroutineDef.Krate, Index: coroutineDef.Index + 1}
	if int(def.Index) >= tcx.NumDefs(def.Krate) || tcx.DefKind(def) != base.DefSyntheticCoroutineBody || tcx.Parent(def) != parent {
		base.Bugf("coroutine: no SyntheticCoroutineBody definition after %v", tcx.DefPathStr(coroutineDef))
	}
	return def
}

// makeByMoveBody rewrites the upvar accesses of the by-ref coroutine body
// to the by-move upvars (rustc MakeByMoveBody).
type makeByMoveBody struct {
	mir.MutVisitorBase
	remapping map[mir.FieldIdx]fieldRemapping
	byMoveTy  *ty.Ty
}

func (m *makeByMoveBody) VisitPlace(p *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	elems := p.Projection.Slice()
	if p.Local == selfArg && len(elems) > 0 && elems[0].Kind == mir.ProjField {
		if r, ok := m.remapping[elems[0].Field()]; ok {
			rest := elems[1:]
			if r.peelDeref {
				// The parent captures by value what the child borrowed:
				// the by-move upvar is the value itself.
				if len(rest) == 0 || rest[0].Kind != mir.ProjDeref {
					base.Bugf("coroutine: by-ref upvar use without a deref")
				}
				rest = rest[1:]
			}
			n := make([]mir.PlaceElem, 0, 1+len(r.bridging)+len(rest))
			n = append(n, mir.FieldElem(r.field, r.ty))
			for _, b := range r.bridging {
				switch {
				case b.Kind.Tag == ty.ProjDeref:
					n = append(n, mir.DerefElem)
				case b.Kind.Tag == ty.ProjField && b.Kind.Variant == 0:
					n = append(n, mir.FieldElem(mir.FieldIdx(b.Kind.Field), b.Ty))
				default:
					base.Bugf("coroutine: precise capture through %v", b.Kind)
				}
			}
			n = append(n, rest...)
			*p = mir.NewPlace(p.Local, n...)
		}
	}
	mir.SuperPlaceMut(m, p, ctx, loc)
}

func (m *makeByMoveBody) VisitLocalDecl(l mir.Local, d *mir.LocalDecl) {
	if l == selfArg {
		d.Ty = m.byMoveTy
	}
}
