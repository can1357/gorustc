package mirxform

// Structural const qualification (port of rustc_const_eval::check_consts:
// ConstCx from mod.rs and the Qualif trait with its in_* functions from
// qualifs.rs). Only what promotion and mir_const_qualif need is ported;
// const checking and its diagnostics are dropped.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// constCx is the item being const-checked or promoted from (rustc
// ConstCx). hasConstKind is false for runtime bodies (rustc const_kind
// None).
type constCx struct {
	tcx          *middle.Ctxt
	body         *mir.Body
	typingEnv    ty.TypingEnv
	constKind    hir.ConstContext
	hasConstKind bool
}

// newConstCx returns the const context of body (rustc ConstCx::new).
func newConstCx(tcx *middle.Ctxt, body *mir.Body) *constCx {
	k, ok := tcx.HirBodyConstContext(body.Source.DefId())
	return &constCx{tcx: tcx, body: body, typingEnv: bodyTypingEnv(tcx, body), constKind: k, hasConstKind: ok}
}

// isStatic reports whether the body is a static initializer (rustc
// Some(ConstContext::Static(_))).
func (cx *constCx) isStatic() bool {
	return cx.hasConstKind && (cx.constKind == hir.ConstContextStatic || cx.constKind == hir.ConstContextStaticMut)
}

// placeTy returns the type of place in the body.
func (cx *constCx) placeTy(p mir.PlaceRef) mirutil.PlaceTy {
	return mirutil.PlaceRefTyOf(cx.tcx, cx.body.LocalDecls, p)
}

// qualif is one of the value-based qualifications (rustc Qualif
// implementors HasMutInterior, NeedsDrop, NeedsNonConstDrop).
type qualif uint8

const (
	// qualifHasMutInterior: the value contains an `UnsafeCell`.
	qualifHasMutInterior qualif = iota
	// qualifNeedsDrop: the value has drop glue.
	qualifNeedsDrop
	// qualifNeedsNonConstDrop: the value has drop glue that is not
	// `[const] Destruct`.
	qualifNeedsNonConstDrop
)

// isClearedOnMove reports whether moving out of a local clears the qualif
// (rustc Qualif::IS_CLEARED_ON_MOVE).
func (q qualif) isClearedOnMove() bool { return q != qualifHasMutInterior }

// allowPromoted reports whether the qualif may see promoted constants
// (rustc Qualif::ALLOW_PROMOTED).
func (q qualif) allowPromoted() bool { return q != qualifHasMutInterior }

// inQualifs extracts the field of qs for q (rustc Qualif::in_qualifs).
func (q qualif) inQualifs(qs mir.ConstQualifs) bool {
	switch q {
	case qualifHasMutInterior:
		return qs.HasMutInterior
	case qualifNeedsDrop:
		return qs.NeedsDrop
	}
	return qs.NeedsNonConstDrop
}

// inAnyValueOfTy reports whether any value of type t could have the
// qualif (rustc Qualif::in_any_value_of_ty).
func (q qualif) inAnyValueOfTy(cx *constCx, t *ty.Ty) bool {
	switch q {
	case qualifHasMutInterior:
		if middle.IsTriviallyFreeze(t) {
			return false
		}
		if t.Kind() == ty.Adt && t.AdtDef().IsUnsafeCell() {
			return true
		}
		// rustc builds a Freeze obligation in TypingMode::analysis_in_body
		// to avoid revealing opaque types (a borrowck cycle); with
		// lifetimes erased and no borrowck, the body's typing env is used.
		return !cx.tcx.IsFreeze(cx.typingEnv, t)
	case qualifNeedsDrop:
		return cx.tcx.NeedsDrop(cx.typingEnv, t)
	}
	if !cx.tcx.NeedsDrop(cx.typingEnv, t) {
		return false
	}
	return !cx.isConstDestruct(t)
}

// isStructuralInAdtValue reports whether the qualif of an aggregate of adt
// may be computed from its operands (rustc
// Qualif::is_structural_in_adt_value).
func (q qualif) isStructuralInAdtValue(cx *constCx, adt *ty.AdtDef) bool {
	if q == qualifHasMutInterior {
		return !adt.IsUnsafeCell()
	}
	return cx.tcx.AdtDestructor(adt.Did) == nil
}

// isConstDestruct evaluates the host-effect goal `t: [const] Destruct` (in
// const fns) or `t: const Destruct` (in consts and statics) as rustc's
// evaluate_host_effect_for_destruct_goal does: structurally over fields,
// elements, tuple fields and closure upvars, failing for ADTs with a
// non-const Drop impl, coroutines, trait objects, parameters, aliases and
// foreign types. Host-effect clauses are not represented, so a parameter
// bounded by `[const] Destruct` in the param env and the const conditions
// of a `const Drop` impl are not consulted: parameters fail and const Drop
// impls are assumed to hold.
func (cx *constCx) isConstDestruct(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Bool, ty.Char, ty.Int, ty.Uint, ty.Float, ty.Str, ty.RawPtr, ty.Ref, ty.FnDef, ty.FnPtr, ty.Never, ty.Error:
		return true
	case ty.Adt:
		adt := t.AdtDef()
		if adt.IsManuallyDrop() {
			return true
		}
		if d := cx.tcx.AdtDestructor(adt.Did); d != nil && cx.tcx.Constness(d.Did) != ty.ConstnessConst {
			return false
		}
		for _, f := range adt.AllFields() {
			if !cx.isConstDestruct(cx.tcx.TypeOfInstantiated(f.Did, t.Args())) {
				return false
			}
		}
		return true
	case ty.Array, ty.Pat, ty.Slice:
		return cx.isConstDestruct(t.Elem())
	case ty.Tuple:
		for _, f := range t.TupleFields().Slice() {
			if !cx.isConstDestruct(f) {
				return false
			}
		}
		return true
	case ty.Closure:
		for _, f := range t.ClosureArgs().UpvarTys() {
			if !cx.isConstDestruct(f) {
				return false
			}
		}
		return true
	case ty.CoroutineClosure, ty.Coroutine, ty.CoroutineWitness, ty.Dynamic, ty.Param, ty.Alias, ty.Foreign:
		return false
	}
	base.Bugf("mirxform: unexpected type %v in a Destruct goal", t)
	return false
}

// qualifsOfAnyValue returns the qualifs of any value of type t (rustc
// qualifs::in_any_value_of_ty).
func qualifsOfAnyValue(cx *constCx, t *ty.Ty) mir.ConstQualifs {
	return mir.ConstQualifs{
		HasMutInterior:    qualifHasMutInterior.inAnyValueOfTy(cx, t),
		NeedsDrop:         qualifNeedsDrop.inAnyValueOfTy(cx, t),
		NeedsNonConstDrop: qualifNeedsNonConstDrop.inAnyValueOfTy(cx, t),
	}
}

// inRvalue reports whether rv has qualif q, with inLocal giving the
// qualif of locals (rustc qualifs::in_rvalue).
func inRvalue(cx *constCx, q qualif, inLocal func(mir.Local) bool, rv mir.Rvalue) bool {
	switch rv := rv.(type) {
	case *mir.ThreadLocalRef:
		return q.inAnyValueOfTy(cx, mirutil.RvalueTy(cx.tcx, cx.body.LocalDecls, rv))
	case *mir.Discriminant:
		return inPlace(cx, q, inLocal, rv.Place.AsRef())
	case *mir.CopyForDeref:
		return inPlace(cx, q, inLocal, rv.Place.AsRef())
	case *mir.Use:
		return inOperand(cx, q, inLocal, &rv.Operand)
	case *mir.Repeat:
		return inOperand(cx, q, inLocal, &rv.Operand)
	case *mir.UnaryOp:
		return inOperand(cx, q, inLocal, &rv.Operand)
	case *mir.Cast:
		return inOperand(cx, q, inLocal, &rv.Operand)
	case *mir.BinaryOp:
		return inOperand(cx, q, inLocal, &rv.Lhs) || inOperand(cx, q, inLocal, &rv.Rhs)
	case *mir.Ref:
		return inBorrowedPlace(cx, q, inLocal, rv.Place)
	case *mir.RawPtr:
		return inBorrowedPlace(cx, q, inLocal, rv.Place)
	case *mir.Reborrow:
		return inPlace(cx, q, inLocal, rv.Place.AsRef())
	case *mir.WrapUnsafeBinder:
		return inOperand(cx, q, inLocal, &rv.Operand)
	case *mir.Aggregate:
		if rv.Kind.Kind == mir.AggAdt {
			def := cx.tcx.AdtDef(rv.Kind.Def)
			if def.IsUnion() || !q.isStructuralInAdtValue(cx, def) {
				return q.inAnyValueOfTy(cx, mirutil.RvalueTy(cx.tcx, cx.body.LocalDecls, rv))
			}
		}
		for i := range rv.Operands {
			if inOperand(cx, q, inLocal, &rv.Operands[i]) {
				return true
			}
		}
		return false
	}
	base.Bugf("mirxform: inRvalue of %T", rv)
	return false
}

// inBorrowedPlace is the qualif of `&place` / `&raw place`: reborrows
// `&*r` of references are treated like copies of r.
func inBorrowedPlace(cx *constCx, q qualif, inLocal func(mir.Local) bool, place mir.Place) bool {
	if b, e, ok := place.AsRef().LastProjection(); ok && e.Kind == mir.ProjDeref {
		if cx.placeTy(b).Ty.Kind() == ty.Ref {
			return inPlace(cx, q, inLocal, b)
		}
	}
	return inPlace(cx, q, inLocal, place.AsRef())
}

// inPlace reports whether place has qualif q (rustc qualifs::in_place).
func inPlace(cx *constCx, q qualif, inLocal func(mir.Local) bool, place mir.PlaceRef) bool {
	for {
		b, elem, ok := place.LastProjection()
		if !ok {
			break
		}
		if elem.Kind == mir.ProjIndex && inLocal(elem.Local) {
			return true
		}
		projTy := cx.placeTy(b).ProjectionTy(cx.tcx, elem).Ty
		if !q.inAnyValueOfTy(cx, projTy) {
			return false
		}
		// Deref is never structural: assume *ptr qualifies.
		if elem.Kind == mir.ProjDeref {
			return true
		}
		place = b
	}
	return inLocal(place.Local)
}

// inOperand reports whether op has qualif q (rustc qualifs::in_operand).
// Constants of const items use the item's mir_const_qualif.
func inOperand(cx *constCx, q qualif, inLocal func(mir.Local) bool, op *mir.Operand) bool {
	switch op.Kind {
	case mir.OpCopy, mir.OpMove:
		return inPlace(cx, q, inLocal, op.Place.AsRef())
	case mir.OpRuntimeChecks:
		return q.inAnyValueOfTy(cx, ty.Types.Bool)
	}
	c := op.Const
	if c.Const.Kind == mir.ConstUnevaluated {
		uv := c.Const.Uneval
		if uv.Promoted.IsSome() && !q.allowPromoted() {
			base.Bugf("mirxform: promoted constant in a %d qualif computation", q)
		}
		if !uv.Promoted.IsSome() {
			if _, isAssoc := cx.tcx.TraitOfAssoc(uv.Def); !isAssoc {
				if !q.inQualifs(cx.tcx.MirConstQualif(uv.Def)) {
					return false
				}
			}
		}
	}
	return q.inAnyValueOfTy(cx, c.Ty())
}
