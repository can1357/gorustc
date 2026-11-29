package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/ty"
)

// LayoutCx is a query context with a typing env, the receiver of layout
// computations that walk fields (rustc LayoutCx). It implements
// layout.Cx, so TyAndLayout.Field and ForVariant take it.
type LayoutCx struct {
	Tcx *Ctxt
	Env ty.TypingEnv
}

var _ layout.Cx = LayoutCx{}

// LayoutOf returns the layout of t in cx's env.
func (cx LayoutCx) LayoutOf(t *ty.Ty) (layout.TyAndLayout, *layout.LayoutError) {
	return cx.Tcx.LayoutOf(cx.Env, t)
}

// MustLayoutOf returns the layout of t, reporting an internal compiler
// error when it is unavailable (for types known to have a layout).
func (cx LayoutCx) MustLayoutOf(t *ty.Ty) layout.TyAndLayout {
	l, err := cx.LayoutOf(t)
	if err != nil {
		base.Bugf("layout: failed to get layout for `%v`: %v", t, err)
	}
	return l
}

func (cx LayoutCx) tagLayout(tag layout.Scalar) layout.TyAndLayout {
	return layout.TyAndLayout{Ty: PrimitiveToTy(tag.Value), LayoutData: layout.ScalarLayout(tag)}
}

// PrimitiveToTy returns the Rust type of a primitive (rustc
// Primitive::to_ty); pointers become `*mut ()`.
func PrimitiveToTy(p layout.Primitive) *ty.Ty {
	switch p.Kind {
	case layout.PrimInt:
		return IntegerToTy(p.Int, p.Signed)
	case layout.PrimFloat:
		return ty.NewFloat(ty.FloatTy(p.Float))
	}
	return ty.NewMutPtr(ty.Types.Unit)
}

// IntegerToTy returns the fixed-width integer type (rustc Integer::to_ty).
func IntegerToTy(i layout.Integer, signed bool) *ty.Ty {
	if signed {
		return ty.NewInt(ty.IntTy(i + 1))
	}
	return ty.NewUint(ty.UintTy(i + 1))
}

// FieldOf returns the layout of field i of l (rustc ty_and_layout_field).
func (cx LayoutCx) FieldOf(l layout.TyAndLayout, i int) layout.TyAndLayout {
	t, fl, direct := cx.fieldTyOrLayout(l, i)
	if direct {
		return fl
	}
	f, err := cx.Tcx.LayoutOf(cx.Env, t)
	if err != nil {
		base.Bugf("layout: failed to get layout for `%v`: %v, despite it being field #%d of %v", t, err, i, l)
	}
	return f
}

func (cx LayoutCx) fieldTyOrLayout(l layout.TyAndLayout, i int) (*ty.Ty, layout.TyAndLayout, bool) {
	tcx := cx.Tcx
	t := l.Ty
	switch t.Kind() {
	case ty.Pat:
		if i != 0 {
			base.Bugf("layout: field %d of pattern type", i)
		}
		return t.Elem(), layout.TyAndLayout{}, false
	case ty.Ref, ty.RawPtr:
		if i >= l.Fields.FieldCount() {
			base.Bugf("layout: field %d of %v", i, l)
		}
		if i == 0 {
			var unitPtr *ty.Ty
			if t.Kind() == ty.RawPtr {
				unitPtr = ty.NewMutPtr(ty.Types.Unit)
			} else {
				unitPtr = ty.NewRef(ty.Types.Unit, ty.Mut)
			}
			ul, err := tcx.LayoutOf(ty.FullyMonomorphized, unitPtr)
			if err != nil {
				base.Bugf("layout: layout of %v: %v", unitPtr, err)
			}
			return nil, layout.TyAndLayout{Ty: t, LayoutData: ul.LayoutData}, true
		}
		tail := tcx.StructTailForCodegen(t.Elem(), cx.Env)
		switch tail.Kind() {
		case ty.Slice, ty.Str:
			return ty.Types.Usize, layout.TyAndLayout{}, false
		case ty.Dynamic:
			p, has := tail.Preds().Principal()
			n := tcx.VtableMinEntries(p, has)
			return ty.NewRef(ty.NewArray(ty.Types.Usize, ty.NewUsizeConst(uint64(n))), ty.Immut), layout.TyAndLayout{}, false
		}
		base.Bugf("layout: TyAndLayout::field(%v): not applicable", l)
	case ty.Array, ty.Slice:
		return t.Elem(), layout.TyAndLayout{}, false
	case ty.Str:
		return ty.Types.U8, layout.TyAndLayout{}, false
	case ty.Closure:
		return cx.fieldTyOrLayout(layout.TyAndLayout{Ty: t.ClosureArgs().TupledUpvarsTy(), LayoutData: l.LayoutData}, i)
	case ty.CoroutineClosure:
		return cx.fieldTyOrLayout(layout.TyAndLayout{Ty: t.CoroutineClosureArgs().TupledUpvarsTy(), LayoutData: l.LayoutData}, i)
	case ty.Coroutine:
		switch l.Variants.Kind {
		case layout.VariantsSingle:
			info := tcx.CoroutineLayout(t.DefId(), t.Args())
			local := info.VariantFields[l.Variants.Index][i]
			return ty.Instantiate(info.FieldTys[local].Ty, t.Args()), layout.TyAndLayout{}, false
		case layout.VariantsMultiple:
			if i == l.Variants.TagField {
				return nil, cx.tagLayout(l.Variants.Tag), true
			}
			return t.CoroutineArgs().UpvarTys()[i], layout.TyAndLayout{}, false
		}
		base.Bugf("layout: field of empty coroutine layout")
	case ty.Tuple:
		return t.TupleFields().At(i), layout.TyAndLayout{}, false
	case ty.Adt:
		switch l.Variants.Kind {
		case layout.VariantsSingle:
			f := &t.AdtDef().Variants[l.Variants.Index].Fields[i]
			return tcx.TypeOfInstantiated(f.Did, t.Args()), layout.TyAndLayout{}, false
		case layout.VariantsMultiple:
			if i != 0 {
				base.Bugf("layout: field %d of multi-variant enum layout", i)
			}
			return nil, cx.tagLayout(l.Variants.Tag), true
		}
		base.Bugf("layout: there is no field in Variants::Empty types")
	}
	base.Bugf("layout: TyAndLayout::field(%v): not applicable", l)
	return nil, layout.TyAndLayout{}, false
}

// ForVariantOf returns the layout of variant v of l (rustc
// ty_and_layout_for_variant).
func (cx LayoutCx) ForVariantOf(l layout.TyAndLayout, v int) layout.TyAndLayout {
	switch l.Variants.Kind {
	case layout.VariantsSingle:
		if l.Variants.Index == v {
			return l
		}
		fallthrough
	case layout.VariantsEmpty:
		var n int
		if l.Ty.Kind() == ty.Adt {
			def := l.Ty.AdtDef()
			if len(def.Variants) == 0 {
				base.Bugf("layout: for_variant called on zero-variant enum %v", l.Ty)
			}
			n = len(def.Variants[v].Fields)
		} else {
			base.Bugf("layout: ty_and_layout_for_variant on unexpected type %v", l.Ty)
		}
		return layout.TyAndLayout{Ty: l.Ty, LayoutData: layout.UninhabitedVariantLayout(v, n)}
	}
	return layout.TyAndLayout{Ty: l.Ty, LayoutData: layout.VariantLayoutData(l.LayoutData, v)}
}
