package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// This file is a port of rustc_codegen_ssa/src/mir/place.rs.

// codegenPlace computes the address of a MIR place (rustc codegen_place).
func (fx *fnCx) codegenPlace(p mir.Place) placeRef {
	lr := fx.locals[p.Local]
	elems := p.Projection.Slice()
	if lr.kind == localOperand {
		if len(elems) == 0 || elems[0].Kind != mir.ProjDeref {
			base.Bugf("codegen: using operand local %v as a place", p.Local)
		}
		op := fx.readOperandVars(lr, fx.localLayouts[p.Local])
		return fx.projectPlace(fx.deref(op), elems[1:])
	}
	return fx.projectPlace(lr.place, elems)
}

// projectPlace applies projections to a place.
func (fx *fnCx) projectPlace(pl placeRef, elems []mir.PlaceElem) placeRef {
	for _, e := range elems {
		switch e.Kind {
		case mir.ProjDeref:
			pl = fx.deref(fx.loadOperand(pl))
		case mir.ProjField:
			pl = fx.projectField(pl, int(e.Field()))
		case mir.ProjIndex:
			idx := fx.codegenConsume(mir.PlaceFromLocal(e.Local)).immediate()
			pl = fx.projectIndex(pl, idx.lo)
		case mir.ProjConstantIndex:
			var idx backend.Value
			if e.FromEnd {
				idx = fx.fb.Isub(fx.placeLen(pl), fx.usizeConst(int64(e.Offset)))
			} else {
				idx = fx.usizeConst(int64(e.Offset))
			}
			pl = fx.projectIndex(pl, idx)
		case mir.ProjSubslice:
			sub := fx.projectIndex(pl, fx.usizeConst(int64(e.Offset)))
			pt := mirutil.PlaceTyFromTy(pl.layout.Ty).ProjectionTy(fx.tcx, e).Ty
			sub.layout = fx.layoutOf(pt)
			if sub.layout.IsUnsized() {
				sub.meta = fx.fb.Isub(pl.meta, fx.usizeConst(int64(e.Offset+e.MinLength)))
			}
			pl = sub
		case mir.ProjDowncast:
			pl.layout = fx.lcx.ForVariantOf(pl.layout, int(e.Variant()))
		case mir.ProjOpaqueCast, mir.ProjUnwrapUnsafeBinder:
			pl.layout = fx.layoutOf(fx.monomorphize(e.Ty))
		default:
			base.Bugf("codegen: projection %d in codegen", e.Kind)
		}
	}
	return pl
}

// placeLen returns the element count of an array or slice place.
func (fx *fnCx) placeLen(pl placeRef) backend.Value {
	if pl.layout.Fields.Kind == layout.FieldsArray && pl.layout.IsSized() {
		return fx.usizeConst(int64(pl.layout.Fields.Count))
	}
	if !pl.meta.IsValid() {
		base.Bugf("codegen: length of %v without metadata", pl.layout.Ty)
	}
	return pl.meta
}

// projectField returns the place of field i (rustc project_field), with
// the dynamic offset computation for unsized tails.
func (fx *fnCx) projectField(pl placeRef, i int) placeRef {
	fl := fx.lcx.FieldOf(pl.layout, i)
	off := pl.layout.Fields.Offset(i)
	align := pl.align.RestrictForOffset(off)
	simple := func() placeRef {
		ptr := pl.ptr
		if off != 0 {
			ptr = fx.ptrAdd(ptr, int64(off))
		}
		var meta backend.Value
		if fl.IsUnsized() {
			meta = pl.meta
		}
		return placeRef{placeValue{ptr: ptr, meta: meta, align: align}, fl}
	}
	if fl.IsSized() || off == 0 {
		return simple()
	}
	switch fl.Ty.Kind() {
	case ty.Slice, ty.Str:
		return simple()
	}
	// The field's alignment is only known at run time (a dyn tail):
	// round the offset up to it.
	_, ualign := fx.sizeAndAlignOfDst(fl.Ty, pl.meta)
	if pl.layout.Ty.Kind() == ty.Adt {
		if pack := pl.layout.Ty.AdtDef().Repr.Pack; pack != 0 {
			pk := fx.usizeConst(int64(pack))
			ualign = fx.fb.Select(fx.fb.Icmp(backend.IntULt, ualign, pk), ualign, pk)
		}
	}
	o := fx.usizeConst(int64(off))
	am1 := fx.fb.Isub(ualign, fx.usizeConst(1))
	o = fx.fb.Iadd(o, fx.fb.Band(fx.fb.Ineg(o), am1))
	ptr := fx.fb.IntToPtr(fx.fb.Iadd(fx.fb.PtrToInt(pl.ptr), o))
	return placeRef{placeValue{ptr: ptr, meta: pl.meta, align: align}, fl}
}

// projectIndex returns the place of element idx of an array or slice.
func (fx *fnCx) projectIndex(pl placeRef, idx backend.Value) placeRef {
	el := fx.lcx.FieldOf(pl.layout, 0)
	ptr := pl.ptr
	if el.Size != 0 {
		off := fx.fb.Imul(fx.toUsize(idx), fx.usizeConst(int64(el.Size)))
		ptr = fx.fb.IntToPtr(fx.fb.Iadd(fx.fb.PtrToInt(ptr), off))
	}
	return placeRef{placeValue{ptr: ptr, align: pl.align.RestrictForOffset(el.Size)}, el}
}

// toUsize widens or narrows an integer value to I64.
func (fx *fnCx) toUsize(v backend.Value) backend.Value {
	switch {
	case v.Type() == backend.Ptr:
		return fx.fb.PtrToInt(v)
	case v.Type().Size() < 8:
		return fx.fb.Uextend(backend.I64, v)
	}
	return v
}

// ptrAdd returns ptr+off.
func (fx *fnCx) ptrAdd(ptr backend.Value, off int64) backend.Value {
	if off == 0 {
		return ptr
	}
	return fx.fb.IntToPtr(fx.fb.Iadd(fx.fb.PtrToInt(ptr), fx.usizeConst(off)))
}

// codegenSetDiscr writes the tag of variant v into pl (rustc
// codegen_set_discr).
func (fx *fnCx) codegenSetDiscr(pl placeRef, v mir.VariantIdx) {
	l := pl.layout
	if l.IsVariantUninhabited(int(v)) {
		fx.abort()
		fx.fb.SwitchToBlock(fx.fb.CreateBlock())
		return
	}
	switch l.Variants.Kind {
	case layout.VariantsSingle:
		return
	case layout.VariantsMultiple:
	default:
		base.Bugf("codegen: set_discr on %v", l.Ty)
	}
	tf := l.Variants.TagField
	tag := fx.projectField(pl, tf)
	var bits base.Uint128
	switch enc := l.Variants.TagEncoding; enc.Kind {
	case layout.TagDirect:
		bits = fx.discrForVariant(l.Ty, v)
	case layout.TagNiche:
		if int(v) == enc.UntaggedVariant {
			return
		}
		nv := base.U128From64(uint64(int(v) - enc.NicheVariantsStart))
		bits = tag.layout.Size.Truncate(nv.Add(enc.NicheStart))
	}
	fx.storeScalar(fx.scalarConst(tag.layout.BackendRepr.A, bits), tag.ptr, 0)
}

// discrForVariant returns the discriminant value of variant v of an enum
// or coroutine (rustc Ty::discriminant_for_variant), as raw bits.
func (fx *fnCx) discrForVariant(t *ty.Ty, v mir.VariantIdx) base.Uint128 {
	if t.Kind() == ty.Adt && t.AdtDef().IsEnum() {
		def := t.AdtDef()
		ds := def.Discriminants(func(d base.DefId) base.Uint128 {
			cv, err := fx.tcx.ConstEvalPoly(d)
			if err != nil {
				base.Bugf("codegen: explicit discriminant of %v: %v", def.Did, err)
			}
			s, ok := cv.TryToScalarInt()
			if !ok {
				base.Bugf("codegen: explicit discriminant of %v is not an integer", def.Did)
			}
			return s.Data()
		})
		return ds[v].Wrap()
	}
	return base.U128From64(uint64(v))
}
