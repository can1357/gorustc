package ty

import (
	"cmd/compile/internal/rust/base"
)

// InstanceKindTag is the variant of an [InstanceKind]. rustc's
// InstanceKind::Shim(ShimKind) variants are flattened into this enum.
type InstanceKindTag uint8

const (
	// InstItem: a user-defined fn, closure or coroutine body (Def).
	InstItem InstanceKindTag = iota
	// InstIntrinsic: a `#[rustc_intrinsic]` fn (Def); no MIR body.
	InstIntrinsic
	// InstLlvmIntrinsic: an `extern "llvm-intrinsic"` fn (Def).
	InstLlvmIntrinsic
	// InstVirtual: dynamic dispatch to trait method Def through vtable
	// slot Index.
	InstVirtual
	// InstVTableShim: `<T as Trait>::method` with unsizeable `self: Self`
	// (Def is the method).
	InstVTableShim
	// InstReifyShim: fn pointer to Def where Def itself cannot be
	// pointed to (virtual call, #[track_caller]); Reify says why.
	InstReifyShim
	// InstFnPtrShim: `<fn() as FnTrait>::call_*`; Def is the call
	// method, Ty the fn pointer type.
	InstFnPtrShim
	// InstClosureOnceShim: `<Fn/FnMut closure as FnOnce>::call_once`; Def
	// is `call_once`, Def2 the closure, Flag is track_caller.
	InstClosureOnceShim
	// InstConstructCoroutineInClosureShim: `<coroutine-closure as
	// FnOnce/FnMut/Fn>::call_*`; Def is the coroutine-closure, Flag is
	// receiver_by_ref.
	InstConstructCoroutineInClosureShim
	// InstThreadLocalShim: accessor of the thread local Def.
	InstThreadLocalShim
	// InstFutureDropPollShim: async drop proxy; Def, Ty is the proxy
	// coroutine type, Ty2 the implementation coroutine type.
	InstFutureDropPollShim
	// InstDropGlue: `core::ptr::drop_glue::<T>` (Def); Ty is T, or nil for
	// empty drop glue.
	InstDropGlue
	// InstCloneShim: builtin `<T as Clone>::clone` (Def is Clone::clone,
	// Ty is T).
	InstCloneShim
	// InstFnPtrAsPtrShim: builtin `<T as FnPtr>::as_ptr` (Def, Ty T).
	InstFnPtrAsPtrShim
	// InstFnPtrFromPtrShim: builtin `<T as FnPtr>::from_ptr` (Def, Ty T).
	InstFnPtrFromPtrShim
	// InstAsyncDropGlueCtorShim: `async_drop_in_place::<T>` (Def, Ty T).
	InstAsyncDropGlueCtorShim
	// InstAsyncDropGlue: the poll function of `async_drop_in_place::<T>`'s
	// coroutine (Def, Ty is the coroutine type).
	InstAsyncDropGlue
)

// ReifyReason says why a reify shim was created.
type ReifyReason uint8

const (
	// ReifyUnspecified: the reason is not tracked (rustc None; only KCFI
	// distinguishes reasons).
	ReifyUnspecified ReifyReason = iota
	ReifyFnPtr
	ReifyVtable
)

// InstanceKind identifies the code of an [Instance] before
// monomorphization. It is a comparable value; which fields are meaningful
// depends on Tag (see the InstanceKindTag constants).
type InstanceKind struct {
	Tag   InstanceKindTag
	Def   base.DefId
	Def2  base.DefId
	Ty    *Ty
	Ty2   *Ty
	Index int
	Flag  bool
	Reify ReifyReason
}

// Item returns the InstItem kind for def.
func Item(def base.DefId) InstanceKind { return InstanceKind{Tag: InstItem, Def: def} }

// DefId returns the main def of the instance kind (rustc
// InstanceKind::def_id).
func (k InstanceKind) DefId() base.DefId { return k.Def }

// IsShim reports whether k is one of the shim kinds.
func (k InstanceKind) IsShim() bool { return k.Tag > InstVirtual }

// DefIdIfNotGuaranteedLocalCodegen returns the def of instances that might
// not require codegen locally (rustc def_id_if_not_guaranteed_local_codegen).
func (k InstanceKind) DefIdIfNotGuaranteedLocalCodegen() (base.DefId, bool) {
	switch k.Tag {
	case InstItem:
		return k.Def, true
	case InstDropGlue:
		return k.Def, k.Ty != nil
	case InstAsyncDropGlueCtorShim, InstAsyncDropGlue, InstFutureDropPollShim, InstThreadLocalShim:
		return k.Def, true
	}
	return base.NoDef, false
}

// HasPolymorphicMirBody reports whether the MIR body for k must be
// instantiated with the instance's args by its users (rustc
// has_polymorphic_mir_body).
func (k InstanceKind) HasPolymorphicMirBody() bool {
	switch k.Tag {
	case InstItem, InstIntrinsic, InstLlvmIntrinsic, InstVirtual:
		return true
	case InstCloneShim, InstThreadLocalShim, InstFnPtrShim, InstFnPtrAsPtrShim, InstFnPtrFromPtrShim,
		InstFutureDropPollShim, InstAsyncDropGlue, InstAsyncDropGlueCtorShim:
		return false
	case InstDropGlue:
		return k.Ty == nil
	}
	return true // ClosureOnce, ConstructCoroutineInClosure, Reify, VTable
}

// ShimRequiresInline reports, for shim kinds, whether the shim is always
// marked inline (rustc ShimKind::requires_inline). For non-shim kinds the
// answer depends on the def path (rustc InstanceKind::requires_inline) and
// must be computed by the caller.
func (k InstanceKind) ShimRequiresInline() bool {
	switch k.Tag {
	case InstDropGlue:
		return k.Ty != nil && k.Ty.kind == Array
	case InstAsyncDropGlueCtorShim:
		return k.Ty.kind == Coroutine
	case InstFutureDropPollShim, InstAsyncDropGlue, InstThreadLocalShim:
		return false
	}
	return true
}

// Instance is an [InstanceKind] with the generic arguments to instantiate it
// with. It is comparable and usable as a map key.
type Instance struct {
	Def  InstanceKind
	Args GenericArgs
}

// NewInstance returns Item(def) with args (rustc Instance::new_raw).
func NewInstance(def base.DefId, args GenericArgs) Instance {
	return Instance{Def: Item(def), Args: args}
}

// MonoInstance returns Item(def) with identity args for a non-generic item
// (rustc Instance::mono); def must have no generics.
func MonoInstance(env Env, def base.DefId) Instance {
	if env.GenericsOf(def).Count() != 0 {
		base.Bugf("ty: MonoInstance of generic item %v", def)
	}
	return Instance{Def: Item(def)}
}

// DefId returns the main def of the instance.
func (i Instance) DefId() base.DefId { return i.Def.Def }

func (i Instance) String() string { return PrintInstance(nil, i) }
