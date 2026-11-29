package ty

import (
	"cmd/compile/internal/rust/base"
)

// Types holds the pre-interned common types.
var Types = mkCommonTypes()

// CommonTypes is the type of [Types].
type CommonTypes struct {
	Bool, Char, Str, Never, Unit, Error *Ty
	Isize, I8, I16, I32, I64, I128      *Ty
	Usize, U8, U16, U32, U64, U128      *Ty
	F16, F32, F64, F128                 *Ty
	// SelfParam is the `Self` parameter of a trait (index 0).
	SelfParam *Ty
	// TraitObjectDummySelf stands for the erased self type of a trait
	// object's existential trait ref (rustc trait_object_dummy_self, a
	// fresh type variable).
	TraitObjectDummySelf *Ty
	// StaticStr is `&str`.
	StaticStr *Ty
	// U8Slice is `[u8]`.
	U8Slice *Ty
}

func mkCommonTypes() *CommonTypes {
	c := &CommonTypes{
		Bool:  internTy(&Ty{kind: Bool}),
		Char:  internTy(&Ty{kind: Char}),
		Str:   internTy(&Ty{kind: Str}),
		Never: internTy(&Ty{kind: Never}),
		Unit:  internTy(&Ty{kind: Tuple, ext: (*listData[*Ty])(nil)}),
		Error: internTy(&Ty{kind: Error}),
	}
	ints := []**Ty{&c.Isize, &c.I8, &c.I16, &c.I32, &c.I64, &c.I128}
	for i, p := range ints {
		*p = internTy(&Ty{kind: Int, sub: uint8(i)})
	}
	uints := []**Ty{&c.Usize, &c.U8, &c.U16, &c.U32, &c.U64, &c.U128}
	for i, p := range uints {
		*p = internTy(&Ty{kind: Uint, sub: uint8(i)})
	}
	floats := []**Ty{&c.F16, &c.F32, &c.F64, &c.F128}
	for i, p := range floats {
		*p = internTy(&Ty{kind: Float, sub: uint8(i)})
	}
	c.SelfParam = internTy(&Ty{kind: Param, idx: 0, ext: "Self"})
	c.TraitObjectDummySelf = internTy(&Ty{kind: Infer, sub: uint8(FreshTy), idx: 0})
	c.StaticStr = internTy(&Ty{kind: Ref, elem: c.Str, sub: uint8(Immut)})
	c.U8Slice = internTy(&Ty{kind: Slice, elem: c.U8})
	return c
}

// NewInt returns the signed integer type t.
func NewInt(t IntTy) *Ty {
	return [...]*Ty{Types.Isize, Types.I8, Types.I16, Types.I32, Types.I64, Types.I128}[t]
}

// NewUint returns the unsigned integer type t.
func NewUint(t UintTy) *Ty {
	return [...]*Ty{Types.Usize, Types.U8, Types.U16, Types.U32, Types.U64, Types.U128}[t]
}

// NewFloat returns the float type t.
func NewFloat(t FloatTy) *Ty {
	return [...]*Ty{Types.F16, Types.F32, Types.F64, Types.F128}[t]
}

// NewAdt returns the ADT type adt<args>.
func NewAdt(adt *AdtDef, args GenericArgs) *Ty {
	return internTy(&Ty{kind: Adt, def: adt.Did, args: args, ext: adt})
}

// NewForeign returns the extern type def.
func NewForeign(def base.DefId) *Ty { return internTy(&Ty{kind: Foreign, def: def}) }

// NewArray returns `[elem; n]`.
func NewArray(elem *Ty, n *Const) *Ty { return internTy(&Ty{kind: Array, elem: elem, ext: n}) }

// NewArrayUsize returns `[elem; n]` for a known length.
func NewArrayUsize(elem *Ty, n uint64) *Ty { return NewArray(elem, NewUsizeConst(n)) }

// NewPat returns `pattern_type!(elem is pat)`.
func NewPat(elem *Ty, pat *Pattern) *Ty { return internTy(&Ty{kind: Pat, elem: elem, ext: pat}) }

// NewSlice returns `[elem]`.
func NewSlice(elem *Ty) *Ty { return internTy(&Ty{kind: Slice, elem: elem}) }

// NewPtr returns `*const elem` or `*mut elem`.
func NewPtr(elem *Ty, m Mutability) *Ty {
	return internTy(&Ty{kind: RawPtr, elem: elem, sub: uint8(m)})
}

// NewImmPtr returns `*const elem`.
func NewImmPtr(elem *Ty) *Ty { return NewPtr(elem, Immut) }

// NewMutPtr returns `*mut elem`.
func NewMutPtr(elem *Ty) *Ty { return NewPtr(elem, Mut) }

// NewRef returns `&elem` or `&mut elem`.
func NewRef(elem *Ty, m Mutability) *Ty {
	return internTy(&Ty{kind: Ref, elem: elem, sub: uint8(m)})
}

// NewImmRef returns `&elem`.
func NewImmRef(elem *Ty) *Ty { return NewRef(elem, Immut) }

// NewMutRef returns `&mut elem`.
func NewMutRef(elem *Ty) *Ty { return NewRef(elem, Mut) }

// NewFnDef returns the type of the function item def with args.
func NewFnDef(def base.DefId, args GenericArgs) *Ty {
	return internTy(&Ty{kind: FnDef, def: def, args: args})
}

// NewFnPtr returns the function pointer type with signature sig.
func NewFnPtr(sig *FnSig) *Ty { return internTy(&Ty{kind: FnPtr, ext: sig}) }

// NewDynamic returns the trait object type `dyn preds`.
func NewDynamic(preds ExistentialPredicates) *Ty {
	if preds.IsEmpty() {
		base.Bugf("ty: NewDynamic with no predicates")
	}
	return internTy(&Ty{kind: Dynamic, ext: preds.p})
}

// NewClosure returns the closure type def with args (see [ClosureArgs]).
func NewClosure(def base.DefId, args GenericArgs) *Ty {
	return internTy(&Ty{kind: Closure, def: def, args: args})
}

// NewCoroutineClosure returns the coroutine-closure type def with args (see
// [CoroutineClosureArgs]).
func NewCoroutineClosure(def base.DefId, args GenericArgs) *Ty {
	return internTy(&Ty{kind: CoroutineClosure, def: def, args: args})
}

// NewCoroutine returns the coroutine type def with args (see
// [CoroutineArgs]).
func NewCoroutine(def base.DefId, args GenericArgs) *Ty {
	return internTy(&Ty{kind: Coroutine, def: def, args: args})
}

// NewCoroutineWitness returns the witness type of coroutine def with args.
func NewCoroutineWitness(def base.DefId, args GenericArgs) *Ty {
	return internTy(&Ty{kind: CoroutineWitness, def: def, args: args})
}

// NewTup returns the tuple type of the given element types.
func NewTup(tys ...*Ty) *Ty {
	if len(tys) == 0 {
		return Types.Unit
	}
	return NewTupFromList(NewTyList(tys...))
}

// NewTupFromList returns the tuple type of an interned type list.
func NewTupFromList(l TyList) *Ty { return internTy(&Ty{kind: Tuple, ext: l.p}) }

// NewAlias returns the alias type a.
func NewAlias(a AliasTy) *Ty {
	return internTy(&Ty{kind: Alias, sub: uint8(a.Kind), def: a.Def, args: a.Args})
}

// NewProjection returns `<args[0] as Trait<args[1..]>>::Item` for the
// associated type def.
func NewProjection(def base.DefId, args GenericArgs) *Ty {
	return NewAlias(AliasTy{Kind: Projection, Def: def, Args: args})
}

// NewOpaque returns the opaque type def with args.
func NewOpaque(def base.DefId, args GenericArgs) *Ty {
	return NewAlias(AliasTy{Kind: Opaque, Def: def, Args: args})
}

// NewParam returns the type parameter with the given index and name.
func NewParam(index uint32, name string) *Ty {
	return internTy(&Ty{kind: Param, idx: index, ext: name})
}

// NewInfer returns the inference variable v.
func NewInfer(v InferTy) *Ty { return internTy(&Ty{kind: Infer, sub: uint8(v.Kind), idx: v.Index}) }

// NewTyVar returns the general type variable ?index.
func NewTyVar(index uint32) *Ty { return NewInfer(InferTy{TyVar, index}) }

// NewIntVar returns the integer variable ?indexi.
func NewIntVar(index uint32) *Ty { return NewInfer(InferTy{IntVar, index}) }

// NewFloatVar returns the float variable ?indexf.
func NewFloatVar(index uint32) *Ty { return NewInfer(InferTy{FloatVar, index}) }

// FromClosureKind returns the type encoding a closure kind in closure
// arguments: i8 for Fn, i16 for FnMut, i32 for FnOnce.
func FromClosureKind(k ClosureKind) *Ty {
	switch k {
	case ClosureFn:
		return Types.I8
	case ClosureFnMut:
		return Types.I16
	}
	return Types.I32
}

// FromCoroutineClosureKind is like [FromClosureKind] but maps Fn to the
// FnMut encoding: coroutine-closures only distinguish by-ref and by-move
// bodies.
func FromCoroutineClosureKind(k ClosureKind) *Ty {
	if k == ClosureFnOnce {
		return Types.I32
	}
	return Types.I16
}
