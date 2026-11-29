// Package mirutil holds the MIR helpers that need the query context:
// typing of places, operands and rvalues, instantiation and normalization
// of bodies, constant evaluation wrappers, monomorphization-aware
// traversal, and the MIR printer's environment. The data model itself is
// package mir, which cannot import middle.
package mirutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// PlaceTy is the type of a place, with the variant it is downcast to (rustc
// PlaceTy). Variant is mir.NoVariant unless the last projection is a
// Downcast.
type PlaceTy struct {
	Ty      *ty.Ty
	Variant mir.VariantIdx
}

// NoVariant marks a PlaceTy that is not downcast.
const NoVariant mir.VariantIdx = ^mir.VariantIdx(0)

// PlaceTyFromTy returns the undowncast place type t.
func PlaceTyFromTy(t *ty.Ty) PlaceTy { return PlaceTy{Ty: t, Variant: NoVariant} }

// FieldTy returns the type of field f of selfTy, of variant v if v is not
// NoVariant (rustc PlaceTy::field_ty). The result is not normalized.
func FieldTy(tcx *middle.Ctxt, selfTy *ty.Ty, v mir.VariantIdx, f mir.FieldIdx) *ty.Ty {
	if v != NoVariant {
		switch selfTy.Kind() {
		case ty.Adt:
			adt := selfTy.AdtDef()
			if adt.IsEnum() {
				return tcx.TypeOfInstantiated(adt.Variant(int(v)).Fields[f].Did, selfTy.Args())
			}
		case ty.Coroutine:
			vars := CoroutineStateTys(tcx, selfTy.DefId(), selfTy.Args())
			if int(v) >= len(vars) || int(f) >= len(vars[v]) {
				base.Bugf("mirutil: field %d of variant %d out of range of %v", f, v, selfTy)
			}
			return vars[v][f]
		}
		base.Bugf("mirutil: can't downcast non-adt non-coroutine type %v", selfTy)
	}
	switch selfTy.Kind() {
	case ty.Adt:
		adt := selfTy.AdtDef()
		if !adt.IsEnum() {
			return tcx.TypeOfInstantiated(adt.NonEnumVariant().Fields[f].Did, selfTy.Args())
		}
	case ty.Closure:
		return elemAt(selfTy.ClosureArgs().UpvarTys(), f, selfTy)
	case ty.CoroutineClosure:
		return elemAt(selfTy.CoroutineClosureArgs().UpvarTys(), f, selfTy)
	case ty.Coroutine:
		return elemAt(selfTy.CoroutineArgs().UpvarTys(), f, selfTy)
	case ty.Tuple:
		return elemAt(selfTy.TupleFields().Slice(), f, selfTy)
	}
	base.Bugf("mirutil: can't project out of %v", selfTy)
	return nil
}

func elemAt(tys []*ty.Ty, f mir.FieldIdx, t *ty.Ty) *ty.Ty {
	if int(f) >= len(tys) {
		base.Bugf("mirutil: field %d out of range of %v", f, t)
	}
	return tys[f]
}

// CoroutineStateTys returns the types of the saved locals stored in each
// state variant of the coroutine def with args (rustc
// CoroutineArgs::state_tys).
func CoroutineStateTys(tcx *middle.Ctxt, def base.DefId, args ty.GenericArgs) [][]*ty.Ty {
	l := tcx.CoroutineLayout(def, args)
	if l == nil {
		base.Bugf("mirutil: coroutine layout of %v is too generic", def)
	}
	out := make([][]*ty.Ty, len(l.VariantFields))
	for v, fields := range l.VariantFields {
		out[v] = make([]*ty.Ty, len(fields))
		for i, local := range fields {
			out[v][i] = ty.Instantiate(l.FieldTys[local].Ty, args)
		}
	}
	return out
}

// ProjectionTy returns the type of projecting p by elem (rustc
// PlaceTy::projection_ty); field types come from the projection itself.
func (p PlaceTy) ProjectionTy(tcx *middle.Ctxt, elem mir.PlaceElem) PlaceTy {
	if p.Variant != NoVariant && elem.Kind != mir.ProjField {
		base.Bugf("mirutil: cannot use non field projection on downcasted place")
	}
	switch elem.Kind {
	case mir.ProjDeref:
		t, ok := p.Ty.BuiltinDeref(true)
		if !ok {
			base.Bugf("mirutil: deref projection of non-dereferenceable ty %v", p.Ty)
		}
		return PlaceTyFromTy(t)
	case mir.ProjPhantomDeref:
		return PlaceTyFromTy(p.Ty)
	case mir.ProjIndex, mir.ProjConstantIndex:
		t, ok := p.Ty.BuiltinIndex()
		if !ok {
			base.Bugf("mirutil: index projection of non-indexable ty %v", p.Ty)
		}
		return PlaceTyFromTy(t)
	case mir.ProjSubslice:
		switch p.Ty.Kind() {
		case ty.Slice:
			return PlaceTyFromTy(p.Ty)
		case ty.Array:
			from, to := elem.Offset, elem.MinLength
			if !elem.FromEnd {
				return PlaceTyFromTy(ty.NewArrayUsize(p.Ty.Elem(), to-from))
			}
			n, ok := p.Ty.ArrayLen().TryToTargetUsize()
			if !ok {
				base.Bugf("mirutil: subslice projection on array of unknown size %v", p.Ty)
			}
			return PlaceTyFromTy(ty.NewArrayUsize(p.Ty.Elem(), n-from-to))
		}
		base.Bugf("mirutil: cannot subslice non-array type %v", p.Ty)
	case mir.ProjDowncast:
		return PlaceTy{Ty: p.Ty, Variant: elem.Variant()}
	case mir.ProjField, mir.ProjOpaqueCast, mir.ProjUnwrapUnsafeBinder:
		return PlaceTyFromTy(elem.Ty)
	}
	base.Bugf("mirutil: unknown projection kind %d", elem.Kind)
	return PlaceTy{}
}

// MultiProjectionTy applies elems in order.
func (p PlaceTy) MultiProjectionTy(tcx *middle.Ctxt, elems []mir.PlaceElem) PlaceTy {
	for _, e := range elems {
		p = p.ProjectionTy(tcx, e)
	}
	return p
}

// PlaceTyOf returns the type of place in a body with locals decls (rustc
// Place::ty).
func PlaceTyOf(tcx *middle.Ctxt, decls []mir.LocalDecl, place mir.Place) PlaceTy {
	return PlaceTyFromTy(decls[place.Local].Ty).MultiProjectionTy(tcx, place.Projection.Slice())
}

// PlaceRefTyOf is PlaceTyOf for a PlaceRef.
func PlaceRefTyOf(tcx *middle.Ctxt, decls []mir.LocalDecl, place mir.PlaceRef) PlaceTy {
	return PlaceTyFromTy(decls[place.Local].Ty).MultiProjectionTy(tcx, place.Projection)
}

// OperandTy returns the type of op (rustc Operand::ty).
func OperandTy(tcx *middle.Ctxt, decls []mir.LocalDecl, op *mir.Operand) *ty.Ty {
	switch op.Kind {
	case mir.OpCopy, mir.OpMove:
		return PlaceTyOf(tcx, decls, op.Place).Ty
	case mir.OpConstant:
		return op.Const.Ty()
	}
	return ty.Types.Bool
}

// OperandSpan returns the span of op (rustc Operand::span).
func OperandSpan(decls []mir.LocalDecl, op *mir.Operand) base.Span {
	switch op.Kind {
	case mir.OpCopy, mir.OpMove:
		return decls[op.Place.Local].SourceInfo.Span
	case mir.OpConstant:
		return op.Const.Span
	}
	return base.Span{}
}

// RvalueTy returns the type of rv (rustc Rvalue::ty).
func RvalueTy(tcx *middle.Ctxt, decls []mir.LocalDecl, rv mir.Rvalue) *ty.Ty {
	switch rv := rv.(type) {
	case *mir.Use:
		return OperandTy(tcx, decls, &rv.Operand)
	case *mir.Repeat:
		return ty.NewArray(OperandTy(tcx, decls, &rv.Operand), rv.Count)
	case *mir.ThreadLocalRef:
		return ThreadLocalPtrTy(tcx, rv.Def)
	case *mir.Ref:
		return ty.NewRef(PlaceTyOf(tcx, decls, rv.Place).Ty, rv.Kind.Mutability())
	case *mir.Reborrow:
		return rv.Ty
	case *mir.RawPtr:
		return ty.NewPtr(PlaceTyOf(tcx, decls, rv.Place).Ty, rv.Kind.Mutability())
	case *mir.Cast:
		return rv.Ty
	case *mir.BinaryOp:
		return BinOpTy(tcx, rv.Op, OperandTy(tcx, decls, &rv.Lhs), OperandTy(tcx, decls, &rv.Rhs))
	case *mir.UnaryOp:
		return UnOpTy(tcx, rv.Op, OperandTy(tcx, decls, &rv.Operand))
	case *mir.Discriminant:
		return tcx.DiscriminantTy(PlaceTyOf(tcx, decls, rv.Place).Ty)
	case *mir.Aggregate:
		k := rv.Kind
		switch k.Kind {
		case mir.AggArray:
			return ty.NewArrayUsize(k.Ty, uint64(len(rv.Operands)))
		case mir.AggTuple:
			tys := make([]*ty.Ty, len(rv.Operands))
			for i := range rv.Operands {
				tys[i] = OperandTy(tcx, decls, &rv.Operands[i])
			}
			return ty.NewTup(tys...)
		case mir.AggAdt:
			return tcx.TypeOfInstantiated(k.Def, k.Args)
		case mir.AggClosure:
			return ty.NewClosure(k.Def, k.Args)
		case mir.AggCoroutine:
			return ty.NewCoroutine(k.Def, k.Args)
		case mir.AggCoroutineClosure:
			return ty.NewCoroutineClosure(k.Def, k.Args)
		case mir.AggRawPtr:
			return ty.NewPtr(k.Ty, k.Mutbl)
		}
	case *mir.CopyForDeref:
		return PlaceTyOf(tcx, decls, rv.Place).Ty
	case *mir.WrapUnsafeBinder:
		return rv.Ty
	}
	base.Bugf("mirutil: RvalueTy of %T", rv)
	return nil
}

// BinOpTy returns the result type of op on lhs and rhs (rustc BinOp::ty).
func BinOpTy(tcx *middle.Ctxt, op mir.BinOp, lhs, rhs *ty.Ty) *ty.Ty {
	switch op {
	case mir.BinAdd, mir.BinAddUnchecked, mir.BinSub, mir.BinSubUnchecked, mir.BinMul, mir.BinMulUnchecked,
		mir.BinDiv, mir.BinRem, mir.BinBitXor, mir.BinBitAnd, mir.BinBitOr:
		if lhs != rhs {
			base.Bugf("mirutil: %s on %v and %v", op.Name(), lhs, rhs)
		}
		return lhs
	case mir.BinAddWithOverflow, mir.BinSubWithOverflow, mir.BinMulWithOverflow:
		if lhs != rhs {
			base.Bugf("mirutil: %s on %v and %v", op.Name(), lhs, rhs)
		}
		return ty.NewTup(lhs, ty.Types.Bool)
	case mir.BinShl, mir.BinShlUnchecked, mir.BinShr, mir.BinShrUnchecked, mir.BinOffset:
		return lhs
	case mir.BinEq, mir.BinLt, mir.BinLe, mir.BinNe, mir.BinGe, mir.BinGt:
		return ty.Types.Bool
	case mir.BinCmp:
		if lhs != rhs {
			base.Bugf("mirutil: Cmp on %v and %v", lhs, rhs)
		}
		return TyOrderingEnum(tcx)
	}
	base.Bugf("mirutil: unknown BinOp %d", op)
	return nil
}

// UnOpTy returns the result type of op on arg (rustc UnOp::ty).
func UnOpTy(tcx *middle.Ctxt, op mir.UnOp, arg *ty.Ty) *ty.Ty {
	if op == mir.UnPtrMetadata {
		return tcx.PointeeMetadataTyOrProjection(arg)
	}
	return arg
}

// TyOrderingEnum returns `core::cmp::Ordering` (rustc ty_ordering_enum).
func TyOrderingEnum(tcx *middle.Ctxt) *ty.Ty {
	return tcx.TypeOf(tcx.RequireLangItem(middle.LangItemOrderingEnum, base.Span{}))
}

// ThreadLocalPtrTy returns the type of a ThreadLocalRef to def: `*mut T`
// for mutable statics, `*const T` for foreign ones, `&T` otherwise (rustc
// thread_local_ptr_ty).
func ThreadLocalPtrTy(tcx *middle.Ctxt, def base.DefId) *ty.Ty {
	t := tcx.TypeOf(def)
	switch {
	case tcx.IsMutableStatic(def):
		return ty.NewMutPtr(t)
	case tcx.IsForeignItem(def):
		return ty.NewImmPtr(t)
	}
	return ty.NewRef(t, ty.Immut)
}

// ProjectToField returns place.f for a struct-typed place (rustc
// Place::project_to_field).
func ProjectToField(tcx *middle.Ctxt, decls []mir.LocalDecl, place mir.Place, f mir.FieldIdx) mir.Place {
	t := PlaceTyOf(tcx, decls, place).Ty
	if t.Kind() != ty.Adt {
		base.Bugf("mirutil: projecting to field of non-ADT %v", t)
	}
	ft := tcx.TypeOfInstantiated(t.AdtDef().NonEnumVariant().Fields[f].Did, t.Args())
	return place.ProjectDeeper(mir.FieldElem(f, ft))
}
