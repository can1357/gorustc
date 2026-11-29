package consteval

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Casts (rustc interpret/cast.rs); the numeric conversions live in
// numeric.go.

// cast evaluates `src as castTy` into dest.
func (ecx *interp) cast(src opTy, kind mir.CastKind, castTy *ty.Ty, dest placeTy) {
	castLay := dest.lay
	if castTy != dest.lay.Ty {
		castLay = ecx.layoutOf(castTy)
	}
	switch kind.Kind {
	case mir.CastPointerCoercion:
		ecx.pointerCoercion(src, kind.Coercion, castLay, dest)
	case mir.CastPointerExposeProvenance, mir.CastIntToInt, mir.CastIntToFloat:
		ecx.writeImm(immFromScalar(ecx.castFromIntLike(ecx.readScalarOp(src), src.lay, castTy)), ecx.placeAs(dest, castLay))
	case mir.CastPointerWithExposedProvenance:
		addr := ecx.castFromIntLike(ecx.readScalarOp(src), src.lay, ty.Types.Usize)
		ecx.writeImm(immFromScalar(addr), ecx.placeAs(dest, castLay))
	case mir.CastFloatToInt, mir.CastFloatToFloat:
		ecx.writeImm(immFromScalar(ecx.castFromFloat(ecx.readIntOp(src), src.lay.Ty.FloatTy(), castTy)), ecx.placeAs(dest, castLay))
	case mir.CastPtrToPtr, mir.CastFnPtrToPtr:
		ecx.writeImm(ecx.ptrToPtr(src, castLay), ecx.placeAs(dest, castLay))
	case mir.CastTransmute, mir.CastSubtype, mir.CastBoxDerefTransmute:
		if src.lay.Size != castLay.Size {
			ecx.throwf("transmuting from %d-byte type to %d-byte type: `%s` -> `%s`",
				src.lay.Size, castLay.Size, ecx.tcx.TyString(src.lay.Ty), ecx.tcx.TyString(castTy))
		}
		ecx.copyOp(src, ecx.placeAs(dest, castLay))
	default:
		base.Bugf("consteval: cast kind %s", kind.Kind.Name())
	}
}

func (ecx *interp) pointerCoercion(src opTy, c ty.PointerCoercion, castLay layout.TyAndLayout, dest placeTy) {
	switch c.Kind {
	case ty.Unsize:
		ecx.unsizeInto(src, castLay, ecx.placeAs(dest, castLay))
	case ty.ReifyFnPointer:
		t := src.lay.Ty
		if t.Kind() != ty.FnDef {
			base.Bugf("consteval: reify fn pointer on %v", t)
		}
		if t.HasParam() {
			ecx.throwTooGeneric()
		}
		inst, ok := ecx.tcx.ResolveInstanceForFnPtr(ecx.env, t.DefId(), t.Args())
		if !ok {
			ecx.throwTooGeneric()
		}
		ecx.writeImm(immFromScalar(ptrScalar(ecx.fnPtr(inst))), ecx.placeAs(dest, castLay))
	case ty.ClosureFnPointer:
		t := src.lay.Ty
		if t.Kind() != ty.Closure {
			base.Bugf("consteval: closure fn pointer on %v", t)
		}
		if t.HasParam() {
			ecx.throwTooGeneric()
		}
		inst := ecx.tcx.ResolveClosureInstance(t.DefId(), t.Args(), ty.ClosureFnOnce)
		ecx.writeImm(immFromScalar(ptrScalar(ecx.fnPtr(inst))), ecx.placeAs(dest, castLay))
	case ty.UnsafeFnPointer, ty.MutToConstPointer:
		ecx.writeImm(ecx.readImmediate(src), ecx.placeAs(dest, castLay))
	case ty.ArrayToPointer:
		ecx.writeImm(immFromScalar(ptrScalar(ecx.readPointer(src))), ecx.placeAs(dest, castLay))
	default:
		base.Bugf("consteval: pointer coercion %v", c)
	}
}

// castFromIntLike converts an integer, bool, char or address to an
// integer, float or char (rustc cast_from_int_like).
func (ecx *interp) castFromIntLike(s mir.Scalar, src layout.TyAndLayout, to *ty.Ty) mir.Scalar {
	v := ecx.scalarInt(s)
	signed := src.Ty.Kind() == ty.Int
	switch to.Kind() {
	case ty.Int:
		return scalarFromInt(castIntToInt(v, signed, uint8(to.IntTy().BitWidth()/8)))
	case ty.Uint:
		return scalarFromInt(castIntToInt(v, signed, uint8(to.UintTy().BitWidth()/8)))
	case ty.Float:
		return scalarFromInt(castIntToFloat(v, signed, to.FloatTy()))
	case ty.Char:
		if v.Data().Hi != 0 || v.Data().Lo > 0xff {
			base.Bugf("consteval: cast of %v to char", v.Data())
		}
		return mir.ScalarFromChar(rune(v.Data().Lo))
	}
	base.Bugf("consteval: invalid int-like cast from %v to %v", src.Ty, to)
	return mir.Scalar{}
}

// castFromFloat converts a float to an integer (saturating) or another
// float (rustc cast_from_float).
func (ecx *interp) castFromFloat(v ty.ScalarInt, from ty.FloatTy, to *ty.Ty) mir.Scalar {
	switch to.Kind() {
	case ty.Int:
		return scalarFromInt(castFloatToInt(v, from, uint8(to.IntTy().BitWidth()/8), true))
	case ty.Uint:
		return scalarFromInt(castFloatToInt(v, from, uint8(to.UintTy().BitWidth()/8), false))
	case ty.Float:
		return scalarFromInt(castFloatToFloat(v, from, to.FloatTy()))
	}
	base.Bugf("consteval: invalid float to %v cast", to)
	return mir.Scalar{}
}

// ptrToPtr changes the pointee type of a pointer, dropping metadata when
// casting a wide pointer to a thin one (rustc ptr_to_ptr).
func (ecx *interp) ptrToPtr(src opTy, to layout.TyAndLayout) immediate {
	imm := ecx.readImmediate(src)
	if to.Size == src.lay.Size {
		return imm
	}
	if imm.kind != immPair {
		ecx.throwf("using uninitialized data, but this operation requires initialized memory")
	}
	return immFromScalar(imm.a)
}

// unsizeInto performs an unsizing coercion of src to cast into dest
// (rustc unsize_into).
func (ecx *interp) unsizeInto(src opTy, cast layout.TyAndLayout, dest placeTy) {
	if imm, ok := ecx.unsizeImm(src, cast); ok {
		ecx.writeImm(imm, dest)
		return
	}
	s, c := src.lay.Ty, cast.Ty
	if s.Kind() == ty.Adt && c.Kind() == ty.Adt {
		dmp := ecx.forceAllocation(dest)
		found := false
		for i := range src.lay.Fields.FieldCount() {
			cf := ecx.fieldLayout(cast, i)
			sf := ecx.projectOp(src, mir.PlaceElem{Kind: mir.ProjField, Index: uint32(i), Ty: ecx.fieldLayout(src.lay, i).Ty})
			fmp, _ := ecx.projectFieldMem(dmp, cast, i)
			df := memPlace(fmp, cf)
			switch {
			case sf.lay.Is1ZST() && cf.Is1ZST():
			case sf.lay.Ty == cf.Ty:
				ecx.copyOp(sf, df)
			default:
				if found {
					base.Bugf("consteval: unsize_into: more than one field to cast")
				}
				found = true
				ecx.unsizeInto(sf, cf, df)
			}
		}
		return
	}
	if s.Kind() == ty.Pat && c.Kind() == ty.Pat {
		dmp := ecx.forceAllocation(dest)
		sf := ecx.projectOp(src, mir.PlaceElem{Kind: mir.ProjField, Index: 0, Ty: s.Elem()})
		cl := ecx.layoutOf(c.Elem())
		ecx.unsizeInto(sf, cl, memPlace(dmp, cl))
		return
	}
	if s.HasParam() || c.HasParam() {
		ecx.throwTooGeneric()
	}
	base.Bugf("consteval: invalid unsizing %v -> %v", s, c)
}

// unsizeImm computes the unsized value as an immediate when the cast type
// is a pointer or a wrapper whose only non-1-ZST field is one.
func (ecx *interp) unsizeImm(src opTy, cast layout.TyAndLayout) (immediate, bool) {
	s, c := src.lay.Ty, cast.Ty
	switch {
	case (s.Kind() == ty.Ref && (c.Kind() == ty.Ref || c.Kind() == ty.RawPtr)) || (s.Kind() == ty.RawPtr && c.Kind() == ty.RawPtr):
		return ecx.unsizePtr(src, s.Elem(), c.Elem()), true
	case s.Kind() == ty.Adt && c.Kind() == ty.Adt && isImmLayout(cast):
		idx := -1
		for i := range src.lay.Fields.FieldCount() {
			sf, cf := ecx.fieldLayout(src.lay, i), ecx.fieldLayout(cast, i)
			if sf.Is1ZST() && cf.Is1ZST() {
				continue
			}
			if idx >= 0 {
				return immediate{}, false
			}
			idx = i
		}
		if idx < 0 {
			return immediate{}, false
		}
		cf := ecx.fieldLayout(cast, idx)
		if cf.Size != cast.Size || !isImmLayout(cf) || !reprCompatible(cf, cast) {
			return immediate{}, false
		}
		sf := ecx.projectOp(src, mir.PlaceElem{Kind: mir.ProjField, Index: uint32(idx), Ty: ecx.fieldLayout(src.lay, idx).Ty})
		if sf.lay.Ty == cf.Ty {
			return ecx.readImmediate(sf), true
		}
		return ecx.unsizeImm(sf, cf)
	}
	return immediate{}, false
}

// unsizePtr unsizes a pointer to source into a pointer to target (rustc
// unsize_into_ptr).
func (ecx *interp) unsizePtr(src opTy, source, target *ty.Ty) immediate {
	a, b := ecx.tcx.StructLockstepTailsForCodegen(source, target, ecx.env)
	switch {
	case a.Kind() == ty.Array && b.Kind() == ty.Slice:
		n, ok := a.ArrayLen().TryToTargetUsize()
		if !ok {
			ecx.throwTooGeneric()
		}
		return immFromPair(ptrScalar(ecx.readPointer(src)), scalarFromUsize(n))
	case a.Kind() == ty.Dynamic && b.Kind() == ty.Dynamic:
		imm := ecx.readImmediate(src)
		if a.Preds() == b.Preds() {
			return imm
		}
		concrete, _ := ecx.ptrVtable(imm.b.ToPointer())
		return immFromPair(imm.a, ptrScalar(ecx.vtablePtr(concrete, b.Preds())))
	case b.Kind() == ty.Dynamic:
		if a.HasParam() {
			ecx.throwTooGeneric()
		}
		return immFromPair(ptrScalar(ecx.readPointer(src)), ptrScalar(ecx.vtablePtr(a, b.Preds())))
	}
	if a.HasParam() || b.HasParam() {
		ecx.throwTooGeneric()
	}
	base.Bugf("consteval: invalid pointer unsizing %v -> %v", source, target)
	return immediate{}
}
