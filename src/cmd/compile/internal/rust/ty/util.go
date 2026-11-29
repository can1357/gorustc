package ty

// Structural predicates and helpers that need no queries (rustc sty.rs /
// util.rs).

// IsUnit reports whether t is `()`.
func (t *Ty) IsUnit() bool { return t == Types.Unit }

// IsNever reports whether t is `!`.
func (t *Ty) IsNever() bool { return t.kind == Never }

// IsBool reports whether t is `bool`.
func (t *Ty) IsBool() bool { return t.kind == Bool }

// IsChar reports whether t is `char`.
func (t *Ty) IsChar() bool { return t.kind == Char }

// IsStr reports whether t is `str`.
func (t *Ty) IsStr() bool { return t.kind == Str }

// IsIntegral reports whether t is an integer type or integer variable.
func (t *Ty) IsIntegral() bool {
	return t.kind == Int || t.kind == Uint || (t.kind == Infer && InferKind(t.sub) == IntVar)
}

// IsFloatingPoint reports whether t is a float type or float variable.
func (t *Ty) IsFloatingPoint() bool {
	return t.kind == Float || (t.kind == Infer && InferKind(t.sub) == FloatVar)
}

// IsNumeric reports whether t is integral or floating point.
func (t *Ty) IsNumeric() bool { return t.IsIntegral() || t.IsFloatingPoint() }

// IsSigned reports whether t is a signed integer type.
func (t *Ty) IsSigned() bool { return t.kind == Int }

// IsPtrSizedIntegral reports whether t is isize or usize.
func (t *Ty) IsPtrSizedIntegral() bool {
	return (t.kind == Int && IntTy(t.sub) == Isize) || (t.kind == Uint && UintTy(t.sub) == Usize)
}

// IsScalar reports whether t is a scalar type (rustc is_scalar).
func (t *Ty) IsScalar() bool {
	switch t.kind {
	case Bool, Char, Int, Float, Uint, FnDef, FnPtr, RawPtr:
		return true
	case Infer:
		k := InferKind(t.sub)
		return k == IntVar || k == FloatVar
	}
	return false
}

// IsPrimitive reports whether t is bool, char, an integer or a float.
func (t *Ty) IsPrimitive() bool {
	switch t.kind {
	case Bool, Char, Int, Uint, Float:
		return true
	}
	return false
}

// IsAdt reports whether t is an ADT.
func (t *Ty) IsAdt() bool { return t.kind == Adt }

// IsEnum reports whether t is an enum.
func (t *Ty) IsEnum() bool { return t.kind == Adt && t.AdtDef().IsEnum() }

// IsUnion reports whether t is a union.
func (t *Ty) IsUnion() bool { return t.kind == Adt && t.AdtDef().IsUnion() }

// IsStruct reports whether t is a struct.
func (t *Ty) IsStruct() bool { return t.kind == Adt && t.AdtDef().IsStruct() }

// IsBox reports whether t is `Box<T, A>`.
func (t *Ty) IsBox() bool { return t.kind == Adt && t.AdtDef().IsBox() }

// IsPhantomData reports whether t is `PhantomData<T>`.
func (t *Ty) IsPhantomData() bool { return t.kind == Adt && t.AdtDef().IsPhantomData() }

// IsManuallyDrop reports whether t is `ManuallyDrop<T>`.
func (t *Ty) IsManuallyDrop() bool { return t.kind == Adt && t.AdtDef().IsManuallyDrop() }

// IsSimd reports whether t is a `repr(simd)` ADT.
func (t *Ty) IsSimd() bool { return t.kind == Adt && t.AdtDef().Repr.Simd() }

// IsSlice reports whether t is `[T]`.
func (t *Ty) IsSlice() bool { return t.kind == Slice }

// IsArray reports whether t is `[T; N]`.
func (t *Ty) IsArray() bool { return t.kind == Array }

// IsArraySlice reports whether t is a slice, or a reference or raw
// pointer to a slice (rustc is_array_slice).
func (t *Ty) IsArraySlice() bool {
	switch t.kind {
	case Slice:
		return true
	case RawPtr, Ref:
		return t.elem.kind == Str || t.elem.kind == Slice
	}
	return false
}

// IsTuple reports whether t is a tuple (including unit).
func (t *Ty) IsTuple() bool { return t.kind == Tuple }

// IsRef reports whether t is a reference.
func (t *Ty) IsRef() bool { return t.kind == Ref }

// IsUnsafePtr reports whether t is a raw pointer.
func (t *Ty) IsUnsafePtr() bool { return t.kind == RawPtr }

// IsAnyPtr reports whether t is a reference, raw pointer or fn pointer.
func (t *Ty) IsAnyPtr() bool { return t.kind == Ref || t.kind == RawPtr || t.kind == FnPtr }

// IsFnPtr reports whether t is a fn pointer.
func (t *Ty) IsFnPtr() bool { return t.kind == FnPtr }

// IsFn reports whether t is a fn item or fn pointer.
func (t *Ty) IsFn() bool { return t.kind == FnDef || t.kind == FnPtr }

// IsClosure reports whether t is a closure.
func (t *Ty) IsClosure() bool { return t.kind == Closure }

// IsCoroutine reports whether t is a coroutine.
func (t *Ty) IsCoroutine() bool { return t.kind == Coroutine }

// IsTrait reports whether t is a trait object.
func (t *Ty) IsTrait() bool { return t.kind == Dynamic }

// IsTyVar reports whether t is a general type variable.
func (t *Ty) IsTyVar() bool { return t.kind == Infer && InferKind(t.sub) == TyVar }

// IsTyOrNumericInfer reports whether t is any inference variable.
func (t *Ty) IsTyOrNumericInfer() bool {
	if t.kind != Infer {
		return false
	}
	k := InferKind(t.sub)
	return k == TyVar || k == IntVar || k == FloatVar
}

// IsPrimitiveTy reports whether t is a primitive type, str, or never
// (rustc is_primitive_ty, used by printing/diagnostics).
func (t *Ty) IsPrimitiveTy() bool { return t.IsPrimitive() || t.kind == Str || t.kind == Never }

// IsTriviallySized reports whether t is Sized without consulting trait
// solving (rustc is_trivially_sized). It is conservative for ADTs: an ADT
// is reported trivially sized only if it is a struct without fields or an
// enum (enums are always sized); callers needing the exact answer for
// structs must use the adt_sizedness_constraint query.
func (t *Ty) IsTriviallySized() bool {
	switch t.kind {
	case Int, Uint, Bool, Float, FnDef, FnPtr, RawPtr, Char, Ref, Coroutine, CoroutineWitness,
		Array, Pat, Closure, CoroutineClosure, Never, Error:
		return true
	case Infer:
		k := InferKind(t.sub)
		return k == IntVar || k == FloatVar || k == FreshIntTy || k == FreshFloatTy
	case Str, Slice, Dynamic, Foreign:
		return false
	case Tuple:
		f := t.TupleFields()
		return f.Len() == 0 || f.At(f.Len()-1).IsTriviallySized()
	case Adt:
		a := t.AdtDef()
		if a.IsEnum() {
			return true
		}
		return len(a.NonEnumVariant().Fields) == 0
	}
	return false
}

// BoxedTy returns T of `Box<T, A>`.
func (t *Ty) BoxedTy() *Ty {
	if !t.IsBox() {
		panic("ty: BoxedTy of non-box " + t.String())
	}
	return t.args.TypeAt(0)
}

// BuiltinDeref returns the type of `*t` for builtin dereferences:
// references and boxes always, raw pointers only if explicit (rustc
// builtin_deref).
func (t *Ty) BuiltinDeref(explicit bool) (*Ty, bool) {
	switch t.kind {
	case Adt:
		if t.AdtDef().IsBox() {
			return t.BoxedTy(), true
		}
	case Ref:
		return t.elem, true
	case RawPtr:
		if explicit {
			return t.elem, true
		}
	}
	return nil, false
}

// BuiltinIndex returns the element type of an array or slice.
func (t *Ty) BuiltinIndex() (*Ty, bool) {
	if t.kind == Array || t.kind == Slice {
		return t.elem, true
	}
	return nil, false
}

// SequenceElementType returns the element type of an array, slice or str
// (u8).
func (t *Ty) SequenceElementType() *Ty {
	switch t.kind {
	case Array, Slice:
		return t.elem
	case Str:
		return Types.U8
	}
	panic("ty: SequenceElementType of " + t.String())
}

// PeelRefs strips all outer references (rustc peel_refs).
func (t *Ty) PeelRefs() *Ty {
	for t.kind == Ref {
		t = t.elem
	}
	return t
}

// TupleFieldsOrNil returns the fields of a tuple, or nil for other types.
func (t *Ty) TupleFieldsOrNil() []*Ty {
	if t.kind != Tuple {
		return nil
	}
	return t.TupleFields().Slice()
}

// DiscriminantTyShallow returns the type of the discriminant of t for the
// cases that need no projection (rustc discriminant_ty): an enum's repr
// integer type, u32 for coroutines, and u8 for every other type that is
// not a parameter, alias or inference variable. ok is false for those.
func (t *Ty) DiscriminantTyShallow() (*Ty, bool) {
	switch t.kind {
	case Adt:
		if a := t.AdtDef(); a.IsEnum() {
			return a.Repr.DiscrType().ToTy(), true
		}
		return Types.U8, true
	case Coroutine:
		return Types.U32, true
	case Param, Alias, Infer:
		return nil, false
	}
	return Types.U8, true
}
