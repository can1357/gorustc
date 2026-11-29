package ty

import (
	"cmd/compile/internal/rust/base"
)

// Kind is the variant of a [Ty]. It mirrors rustc_type_ir::TyKind minus the
// region-related variants (Bound, Placeholder) and UnsafeBinder, which the
// standard library does not use.
type Kind uint8

const (
	// Bool is `bool`.
	Bool Kind = iota
	// Char is `char`.
	Char
	// Int is a signed integer type; see [Ty.IntTy].
	Int
	// Uint is an unsigned integer type; see [Ty.UintTy].
	Uint
	// Float is a floating-point type; see [Ty.FloatTy].
	Float
	// Adt is a struct, enum or union with generic arguments; see
	// [Ty.AdtDef] and [Ty.Args].
	Adt
	// Foreign is an `extern { type T; }` type; see [Ty.DefId].
	Foreign
	// Str is `str`.
	Str
	// Array is `[T; N]`; see [Ty.Elem] and [Ty.ArrayLen].
	Array
	// Pat is a pattern type `pattern_type!(T is pat)`; see [Ty.Elem] and
	// [Ty.Pattern].
	Pat
	// Slice is `[T]`; see [Ty.Elem].
	Slice
	// RawPtr is `*const T` / `*mut T`; see [Ty.Elem] and [Ty.Mutbl].
	RawPtr
	// Ref is `&T` / `&mut T` (region erased); see [Ty.Elem] and [Ty.Mutbl].
	Ref
	// FnDef is the zero-sized type of a function item; see [Ty.DefId] and
	// [Ty.Args].
	FnDef
	// FnPtr is a function pointer type; see [Ty.FnSig].
	FnPtr
	// Dynamic is a trait object `dyn P + Auto...`; see [Ty.Preds].
	Dynamic
	// Closure is the type of a closure; see [Ty.DefId] and [Ty.ClosureArgs].
	Closure
	// CoroutineClosure is the type of an async closure; see
	// [Ty.CoroutineClosureArgs].
	CoroutineClosure
	// Coroutine is the type of a coroutine (async block/fn body, gen
	// block); see [Ty.CoroutineArgs].
	Coroutine
	// CoroutineWitness is the type standing for the types saved across
	// suspension points of a coroutine; see [Ty.DefId] and [Ty.Args].
	CoroutineWitness
	// Never is `!`.
	Never
	// Tuple is `(T, U, ...)`; see [Ty.TupleFields]. The unit type is the
	// empty tuple.
	Tuple
	// Alias is a projection, inherent associated type, opaque type or free
	// type alias; see [Ty.Alias].
	Alias
	// Param is a type parameter; see [Ty.ParamTy].
	Param
	// Infer is an inference variable; see [Ty.InferTy].
	Infer
	// Error stands for a type that could not be computed.
	Error
)

var kindNames = [...]string{
	Bool: "Bool", Char: "Char", Int: "Int", Uint: "Uint", Float: "Float", Adt: "Adt",
	Foreign: "Foreign", Str: "Str", Array: "Array", Pat: "Pat", Slice: "Slice",
	RawPtr: "RawPtr", Ref: "Ref", FnDef: "FnDef", FnPtr: "FnPtr", Dynamic: "Dynamic",
	Closure: "Closure", CoroutineClosure: "CoroutineClosure", Coroutine: "Coroutine",
	CoroutineWitness: "CoroutineWitness", Never: "Never", Tuple: "Tuple", Alias: "Alias",
	Param: "Param", Infer: "Infer", Error: "Error",
}

func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "Kind?"
}

// IntTy is a signed integer type.
type IntTy uint8

const (
	Isize IntTy = iota
	I8
	I16
	I32
	I64
	I128
)

// Name returns the Rust spelling of the type, e.g. "i32".
func (t IntTy) Name() string {
	return [...]string{"isize", "i8", "i16", "i32", "i64", "i128"}[t]
}

// BitWidth returns the width in bits, with isize taken as 64 bits (the only
// supported target is x86_64).
func (t IntTy) BitWidth() uint {
	return [...]uint{64, 8, 16, 32, 64, 128}[t]
}

// ToUnsigned returns the unsigned type of the same width.
func (t IntTy) ToUnsigned() UintTy { return UintTy(t) }

func (t IntTy) String() string { return t.Name() }

// UintTy is an unsigned integer type.
type UintTy uint8

const (
	Usize UintTy = iota
	U8
	U16
	U32
	U64
	U128
)

// Name returns the Rust spelling of the type, e.g. "u8".
func (t UintTy) Name() string {
	return [...]string{"usize", "u8", "u16", "u32", "u64", "u128"}[t]
}

// BitWidth returns the width in bits, with usize taken as 64 bits.
func (t UintTy) BitWidth() uint {
	return [...]uint{64, 8, 16, 32, 64, 128}[t]
}

// ToSigned returns the signed type of the same width.
func (t UintTy) ToSigned() IntTy { return IntTy(t) }

func (t UintTy) String() string { return t.Name() }

// FloatTy is a floating-point type.
type FloatTy uint8

const (
	F16 FloatTy = iota
	F32
	F64
	F128
)

// Name returns the Rust spelling of the type, e.g. "f64".
func (t FloatTy) Name() string {
	return [...]string{"f16", "f32", "f64", "f128"}[t]
}

// BitWidth returns the width in bits.
func (t FloatTy) BitWidth() uint {
	return [...]uint{16, 32, 64, 128}[t]
}

func (t FloatTy) String() string { return t.Name() }

// Mutability distinguishes `&T`/`*const T` from `&mut T`/`*mut T`.
type Mutability uint8

const (
	// Immut is rustc's Mutability::Not.
	Immut Mutability = iota
	// Mut is rustc's Mutability::Mut.
	Mut
)

// PrefixStr returns "" or "mut " (the spelling after `&`).
func (m Mutability) PrefixStr() string {
	if m == Mut {
		return "mut "
	}
	return ""
}

// PtrStr returns "const" or "mut" (the spelling after `*`).
func (m Mutability) PtrStr() string {
	if m == Mut {
		return "mut"
	}
	return "const"
}

// AliasTyKind distinguishes the alias types.
type AliasTyKind uint8

const (
	// Projection is `<T as Trait>::Assoc`; the def is the trait's
	// associated type.
	Projection AliasTyKind = iota
	// Inherent is an associated type in an inherent impl; the def is the
	// impl's associated type and the args are "Self form" (self type,
	// then the associated type's own args).
	Inherent
	// Opaque is an `impl Trait` type; the def is the opaque type item.
	Opaque
	// Free is a type alias that must be expanded lazily (lazy_type_alias
	// or aliases referencing opaque types).
	Free
)

func (k AliasTyKind) String() string {
	return [...]string{"Projection", "Inherent", "Opaque", "Free"}[k]
}

// Descr returns rustc's human description of the alias kind.
func (k AliasTyKind) Descr() string {
	return [...]string{"associated type", "inherent associated type", "opaque type", "type alias"}[k]
}

// InferKind distinguishes inference variables.
type InferKind uint8

const (
	// TyVar is a general type variable, printed as `_`.
	TyVar InferKind = iota
	// IntVar is an integer-literal variable, printed as `{integer}`.
	IntVar
	// FloatVar is a float-literal variable, printed as `{float}`.
	FloatVar
	// FreshTy replaces an unresolved TyVar for caching (TypeFreshener).
	FreshTy
	// FreshIntTy replaces an unresolved IntVar.
	FreshIntTy
	// FreshFloatTy replaces an unresolved FloatVar.
	FreshFloatTy
)

// InferTy is an inference variable: its kind and index.
type InferTy struct {
	Kind  InferKind
	Index uint32
}

// ParamTy is a type parameter: its index in the item's [GenericArgs] and its
// name (for printing).
type ParamTy struct {
	Index uint32
	Name  string
}

// Ty is an interned Rust type. Pointer equality is type equality.
//
// Fields are accessed through methods whose validity depends on [Ty.Kind];
// calling an accessor for the wrong kind panics.
type Ty struct {
	kind  Kind
	sub   uint8 // IntTy, UintTy, FloatTy, Mutability, AliasTyKind, InferKind
	flags TypeFlags
	id    uint32
	idx   uint32     // Param index, Infer index
	def   base.DefId // Foreign, FnDef, Closure..., Alias def; Adt did
	elem  *Ty        // Array, Pat, Slice, RawPtr, Ref
	args  GenericArgs
	// ext holds the remaining payload: *AdtDef (Adt), *Const (Array),
	// *Pattern (Pat), *FnSig (FnPtr), *listData[ExistentialPredicate]
	// (Dynamic), *listData[*Ty] (Tuple), string (Param name).
	ext any
}

// Kind returns the variant of t.
func (t *Ty) Kind() Kind { return t.kind }

// Flags returns the precomputed flags of t.
func (t *Ty) Flags() TypeFlags { return t.flags }

// ID returns a unique id of t, assigned at interning time. It is stable for
// the lifetime of the process and suitable for hashing and for ordering
// within one compilation, but it depends on interning order: never let it
// influence program output.
func (t *Ty) ID() uint32 { return t.id }

func (t *Ty) expect(k Kind) {
	if t.kind != k {
		base.Bugf("ty: expected %v type, found %v (%v)", k, t.kind, t)
	}
}

// IntTy returns the integer type of an Int type.
func (t *Ty) IntTy() IntTy { t.expect(Int); return IntTy(t.sub) }

// UintTy returns the integer type of a Uint type.
func (t *Ty) UintTy() UintTy { t.expect(Uint); return UintTy(t.sub) }

// FloatTy returns the float type of a Float type.
func (t *Ty) FloatTy() FloatTy { t.expect(Float); return FloatTy(t.sub) }

// AdtDef returns the definition of an Adt type.
func (t *Ty) AdtDef() *AdtDef { t.expect(Adt); return t.ext.(*AdtDef) }

// DefId returns the definition of a Foreign, FnDef, Closure,
// CoroutineClosure, Coroutine, CoroutineWitness, Adt or Alias type.
func (t *Ty) DefId() base.DefId {
	switch t.kind {
	case Foreign, FnDef, Closure, CoroutineClosure, Coroutine, CoroutineWitness, Adt, Alias:
		return t.def
	}
	base.Bugf("ty: DefId of %v type %v", t.kind, t)
	return base.NoDef
}

// Args returns the generic arguments of an Adt, FnDef, Closure,
// CoroutineClosure, Coroutine, CoroutineWitness or Alias type.
func (t *Ty) Args() GenericArgs {
	switch t.kind {
	case Adt, FnDef, Closure, CoroutineClosure, Coroutine, CoroutineWitness, Alias:
		return t.args
	}
	base.Bugf("ty: Args of %v type %v", t.kind, t)
	return GenericArgs{}
}

// Elem returns the element/pointee type of an Array, Pat, Slice, RawPtr or
// Ref type.
func (t *Ty) Elem() *Ty {
	switch t.kind {
	case Array, Pat, Slice, RawPtr, Ref:
		return t.elem
	}
	base.Bugf("ty: Elem of %v type %v", t.kind, t)
	return nil
}

// Mutbl returns the mutability of a RawPtr or Ref type.
func (t *Ty) Mutbl() Mutability {
	if t.kind != RawPtr && t.kind != Ref {
		base.Bugf("ty: Mutbl of %v type %v", t.kind, t)
	}
	return Mutability(t.sub)
}

// ArrayLen returns the length constant of an Array type.
func (t *Ty) ArrayLen() *Const { t.expect(Array); return t.ext.(*Const) }

// Pattern returns the pattern of a Pat type.
func (t *Ty) Pattern() *Pattern { t.expect(Pat); return t.ext.(*Pattern) }

// FnSig returns the signature of a FnPtr type.
func (t *Ty) FnSig() *FnSig { t.expect(FnPtr); return t.ext.(*FnSig) }

// Preds returns the existential predicates of a Dynamic type.
func (t *Ty) Preds() ExistentialPredicates {
	t.expect(Dynamic)
	return ExistentialPredicates{t.ext.(*listData[ExistentialPredicate])}
}

// TupleFields returns the element types of a Tuple type.
func (t *Ty) TupleFields() TyList {
	t.expect(Tuple)
	return TyList{t.ext.(*listData[*Ty])}
}

// Alias returns the alias of an Alias type.
func (t *Ty) Alias() AliasTy {
	t.expect(Alias)
	return AliasTy{Kind: AliasTyKind(t.sub), Def: t.def, Args: t.args}
}

// AliasKind returns the kind of an Alias type.
func (t *Ty) AliasKind() AliasTyKind { t.expect(Alias); return AliasTyKind(t.sub) }

// ParamTy returns the parameter of a Param type.
func (t *Ty) ParamTy() ParamTy {
	t.expect(Param)
	return ParamTy{Index: t.idx, Name: t.ext.(string)}
}

// InferTy returns the variable of an Infer type.
func (t *Ty) InferTy() InferTy {
	t.expect(Infer)
	return InferTy{Kind: InferKind(t.sub), Index: t.idx}
}

// ClosureArgs returns the arguments of a Closure type as a structured view.
func (t *Ty) ClosureArgs() ClosureArgs { t.expect(Closure); return ClosureArgs{t.args} }

// CoroutineArgs returns the arguments of a Coroutine type as a structured
// view.
func (t *Ty) CoroutineArgs() CoroutineArgs { t.expect(Coroutine); return CoroutineArgs{t.args} }

// CoroutineClosureArgs returns the arguments of a CoroutineClosure type as a
// structured view.
func (t *Ty) CoroutineClosureArgs() CoroutineClosureArgs {
	t.expect(CoroutineClosure)
	return CoroutineClosureArgs{t.args}
}

// String prints t in rustc's user-facing style without access to the
// definition table: definitions are printed as their DefId. Use [Print] or
// [TypeName] with a [PrintEnv] for real paths.
func (t *Ty) String() string { return Print(nil, t) }
