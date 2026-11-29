package middle

import (
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/ty"
)

// Layout and call-ABI queries (rustc layout_of, fn_abi_of_instance,
// fn_abi_of_fn_ptr). Providers are registered by package layout/compute.

// LayoutKey asks for the layout of a type in a typing env (rustc
// PseudoCanonicalInput<Ty>).
type LayoutKey struct {
	Env ty.TypingEnv
	Ty  *ty.Ty
}

// LayoutResult is the layout of a type or why it is unavailable.
type LayoutResult struct {
	Layout layout.TyAndLayout
	Err    *layout.LayoutError
}

// FnAbiInstanceKey asks for the ABI of an instance; Extra are the types of
// C-variadic arguments at a call site.
type FnAbiInstanceKey struct {
	Env      ty.TypingEnv
	Instance ty.Instance
	Extra    ty.TyList
}

// FnAbiFnPtrKey asks for the ABI of a call through a fn pointer of type
// Sig.
type FnAbiFnPtrKey struct {
	Env   ty.TypingEnv
	Sig   *ty.FnSig
	Extra ty.TyList
}

// FnAbiResult is a function ABI or the layout error that prevented it.
type FnAbiResult struct {
	Abi *layout.FnAbi
	Err *layout.LayoutError
}

var (
	// LayoutOfQuery: the layout of a type (rustc layout_of).
	LayoutOfQuery = NewQuery[LayoutKey, LayoutResult]("layout_of")
	// FnAbiOfInstanceQuery: the ABI of an instance (rustc
	// fn_abi_of_instance).
	FnAbiOfInstanceQuery = NewQuery[FnAbiInstanceKey, FnAbiResult]("fn_abi_of_instance")
	// FnAbiOfFnPtrQuery: the ABI of a call through a fn pointer (rustc
	// fn_abi_of_fn_ptr).
	FnAbiOfFnPtrQuery = NewQuery[FnAbiFnPtrKey, FnAbiResult]("fn_abi_of_fn_ptr")
)

// LayoutOf returns the layout of t in env.
func (tcx *Ctxt) LayoutOf(env ty.TypingEnv, t *ty.Ty) (layout.TyAndLayout, *layout.LayoutError) {
	r := LayoutOfQuery.Get(tcx, LayoutKey{env, t})
	return r.Layout, r.Err
}

// FnAbiOfInstance returns the ABI of instance; extra are the types of the
// C-variadic arguments of a call (empty otherwise).
func (tcx *Ctxt) FnAbiOfInstance(env ty.TypingEnv, inst ty.Instance, extra ...*ty.Ty) (*layout.FnAbi, *layout.LayoutError) {
	r := FnAbiOfInstanceQuery.Get(tcx, FnAbiInstanceKey{env, inst, ty.NewTyList(extra...)})
	return r.Abi, r.Err
}

// FnAbiOfFnPtr returns the ABI of a call through a fn pointer with sig.
func (tcx *Ctxt) FnAbiOfFnPtr(env ty.TypingEnv, sig *ty.FnSig, extra ...*ty.Ty) (*layout.FnAbi, *layout.LayoutError) {
	r := FnAbiOfFnPtrQuery.Get(tcx, FnAbiFnPtrKey{env, sig, ty.NewTyList(extra...)})
	return r.Abi, r.Err
}
