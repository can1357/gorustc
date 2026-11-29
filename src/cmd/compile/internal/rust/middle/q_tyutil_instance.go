package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// Instance resolution helpers (rustc_middle/src/ty/instance.rs) over the
// resolve_instance_raw query.

// TryResolveInstance resolves def with args to the instance that runs
// (rustc Instance::try_resolve). It returns false when the instance cannot
// be determined in env, e.g. `Debug::fmt` on a type parameter; in a
// monomorphic env it always succeeds. def must be a fn, const, static,
// tuple constructor, closure or synthetic coroutine body.
func (tcx *Ctxt) TryResolveInstance(env ty.TypingEnv, def base.DefId, args ty.GenericArgs) (ty.Instance, bool) {
	switch k := tcx.DefKind(def); k {
	case base.DefFn, base.DefAssocFn, base.DefConst, base.DefAssocConst, base.DefAnonConst,
		base.DefInlineConst, base.DefStatic, base.DefClosure, base.DefSyntheticCoroutineBody:
	case base.DefCtor:
		if tcx.DefData(def).CtorKind != base.CtorFn {
			base.Bugf("middle: TryResolveInstance of unit constructor %s", tcx.DefPathStr(def))
		}
	default:
		base.Bugf("middle: TryResolveInstance of %v %s; resolve associated types with normalization", k, tcx.DefPathStr(def))
	}
	r := ResolveInstanceRawQuery.Get(tcx, InstanceInput{env, def, args})
	return r.Instance, r.OK
}

// ExpectResolveInstance is [Ctxt.TryResolveInstance] for contexts where
// resolution must succeed (rustc Instance::expect_resolve).
func (tcx *Ctxt) ExpectResolveInstance(env ty.TypingEnv, def base.DefId, args ty.GenericArgs, sp base.Span) ty.Instance {
	i, ok := tcx.TryResolveInstance(env, def, args)
	if !ok {
		base.Bugf("middle: failed to resolve instance for %s", tcx.DefPathStrWithArgs(def, args))
	}
	return i
}

// ResolveInstanceForFnPtr resolves the instance a fn pointer to def with
// args points to: a reify shim for `#[track_caller]` functions and virtual
// calls (rustc Instance::resolve_for_fn_ptr; KCFI is not supported, so
// reify reasons are never recorded).
func (tcx *Ctxt) ResolveInstanceForFnPtr(env ty.TypingEnv, def base.DefId, args ty.GenericArgs) (ty.Instance, bool) {
	if tcx.IsClosureLike(def) {
		base.Bugf("middle: ResolveInstanceForFnPtr on closure %s", tcx.DefPathStr(def))
	}
	r, ok := tcx.TryResolveInstance(env, def, args)
	if !ok {
		return r, false
	}
	switch r.Def.Tag {
	case ty.InstItem:
		if tcx.RequiresCallerLocation(r.Def) {
			r.Def = ty.InstanceKind{Tag: ty.InstReifyShim, Def: r.Def.Def}
		}
	case ty.InstVirtual:
		r.Def = ty.InstanceKind{Tag: ty.InstReifyShim, Def: r.Def.Def}
	}
	return r, true
}

// ExpectResolveInstanceForVtable resolves the instance stored in a vtable
// slot for method def with args (rustc Instance::expect_resolve_for_vtable).
func (tcx *Ctxt) ExpectResolveInstanceForVtable(env ty.TypingEnv, def base.DefId, args ty.GenericArgs, sp base.Span) ty.Instance {
	sig := tcx.FnSig(def)
	if in := sig.Inputs(); len(in) > 0 && in[0].Kind() == ty.Param && in[0].ParamTy().Index == 0 && tcx.GenericsOf(def).HasSelf {
		// Associated item with unsizeable `self: Self`.
		return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstVTableShim, Def: def}, Args: args}
	}
	r := tcx.ExpectResolveInstance(env, def, args, sp)
	switch r.Def.Tag {
	case ty.InstItem:
		d := r.Def.Def
		// A caller of a trait object method cannot know about
		// `#[track_caller]` on the implementation: shim it unless the
		// attribute is inherited from the trait method or the body is the
		// trait's default.
		needsShim := tcx.RequiresCallerLocation(r.Def) && !tcx.ShouldInheritTrackCaller(d)
		if needsShim {
			if it, ok := tcx.OptAssociatedItem(d); ok && it.Container == ty.ContainerTrait {
				needsShim = false
			}
		}
		if needsShim {
			if tcx.IsClosureLike(d) {
				// Shim the Fn* method being called: invoking a closure
				// always goes through a trait.
				return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstReifyShim, Def: def}, Args: args}
			}
			r.Def = ty.InstanceKind{Tag: ty.InstReifyShim, Def: d}
		}
	case ty.InstVirtual:
		r.Def = ty.InstanceKind{Tag: ty.InstReifyShim, Def: r.Def.Def}
	}
	return r
}

// ResolveClosureInstance returns the instance for calling closure def with
// args through the Fn trait of kind requested (rustc
// Instance::resolve_closure): the closure body, or a FnOnce adapter shim
// when calling an Fn/FnMut closure by value.
func (tcx *Ctxt) ResolveClosureInstance(def base.DefId, args ty.GenericArgs, requested ty.ClosureKind) ty.Instance {
	actual := args.AsClosure().Kind()
	if requested == ty.ClosureFnOnce && actual != ty.ClosureFnOnce {
		return tcx.FnOnceAdapterInstance(def, args)
	}
	return ty.NewInstance(def, args)
}

// FnOnceAdapterInstance returns `<closure as FnOnce>::call_once` for an
// Fn/FnMut closure (rustc Instance::fn_once_adapter_instance).
func (tcx *Ctxt) FnOnceAdapterInstance(closure base.DefId, args ty.GenericArgs) ty.Instance {
	fnOnce := tcx.RequireLangItem(LangItemFnOnce, base.Span{})
	var callOnce base.DefId
	for _, it := range tcx.AssociatedItems(fnOnce).InDefinitionOrder() {
		if it.IsFn() {
			callOnce = it.Def
			break
		}
	}
	if !callOnce.IsValid() {
		base.Bugf("middle: FnOnce has no call_once")
	}
	def := ty.InstanceKind{
		Tag:  ty.InstClosureOnceShim,
		Def:  callOnce,
		Def2: closure,
		Flag: tcx.CodegenFnAttrs(closure).Has(AttrTrackCaller),
	}
	selfTy := ty.NewClosure(closure, args)
	tupledInputs := args.AsClosure().Sig().Inputs()[0]
	return ty.Instance{Def: def, Args: ty.NewArgsFromTys(selfTy, tupledInputs)}
}

// ResolveDropGlue returns the drop glue instance of monomorphic type t
// (rustc Instance::resolve_drop_glue).
func (tcx *Ctxt) ResolveDropGlue(t *ty.Ty) ty.Instance {
	def := tcx.RequireLangItem(LangItemDropGlue, base.Span{})
	return tcx.ExpectResolveInstance(ty.FullyMonomorphized, def, ty.NewArgsFromTys(t), base.Span{})
}

// ResolveAsyncDropInPlace returns the `async_drop_in_place::<t>` instance
// (rustc Instance::resolve_async_drop_in_place).
func (tcx *Ctxt) ResolveAsyncDropInPlace(t *ty.Ty) ty.Instance {
	def := tcx.RequireLangItem(LangItemAsyncDropInPlace, base.Span{})
	return tcx.ExpectResolveInstance(ty.FullyMonomorphized, def, ty.NewArgsFromTys(t), base.Span{})
}

// ResolveAsyncDropInPlacePoll returns the poll function instance of the
// `async_drop_in_place` coroutine def for t (rustc
// Instance::resolve_async_drop_in_place_poll).
func (tcx *Ctxt) ResolveAsyncDropInPlacePoll(def base.DefId, t *ty.Ty) ty.Instance {
	return tcx.ExpectResolveInstance(ty.FullyMonomorphized, def, ty.NewArgsFromTys(t), base.Span{})
}

// IsAsyncDropInPlaceCoroutine reports whether def is the coroutine of
// `async_drop_in_place` (rustc is_async_drop_in_place_coroutine).
func (tcx *Ctxt) IsAsyncDropInPlaceCoroutine(def base.DefId) bool {
	p, ok := tcx.OptParent(def)
	return ok && tcx.IsLangItem(p, LangItemAsyncDropInPlace)
}

// TryResolveItemForCoroutine resolves trait item traitItem of trait for a
// coroutine self type: Future::poll, Iterator::next,
// AsyncIterator::poll_next and Coroutine::resume map to the coroutine body
// (or its by-move body), other items to the trait's default method (rustc
// Instance::try_resolve_item_for_coroutine).
func (tcx *Ctxt) TryResolveItemForCoroutine(traitItem, trait base.DefId, rcvrArgs ty.GenericArgs) (ty.Instance, bool) {
	self := rcvrArgs.TypeAt(0)
	if self.Kind() != ty.Coroutine {
		return ty.Instance{}, false
	}
	coroutine, args := self.DefId(), self.Args()
	var callable LangItem
	switch {
	case tcx.IsLangItem(trait, LangItemFuture):
		callable = LangItemFuturePoll
	case tcx.IsLangItem(trait, LangItemIterator):
		callable = LangItemIteratorNext
	case tcx.IsLangItem(trait, LangItemAsyncIterator):
		callable = LangItemAsyncIteratorPollNext
	case tcx.IsLangItem(trait, LangItemCoroutine):
		callable = LangItemCoroutineResume
	default:
		return ty.Instance{}, false
	}
	if !tcx.IsLangItem(traitItem, callable) {
		// Default methods of the builtin trait (Iterator's combinators).
		return ty.NewInstance(traitItem, rcvrArgs), true
	}
	if tcx.IsAsyncDropInPlaceCoroutine(coroutine) {
		return resolveAsyncDropPoll(self), true
	}
	idTy := tcx.TypeOf(coroutine)
	if idTy.Kind() != ty.Coroutine {
		base.Bugf("middle: type_of coroutine %v is %v", coroutine, idTy)
	}
	// A kind type different from the identity's marks a coroutine built
	// by a ConstructCoroutineInClosure shim: it runs the by-move body.
	if args.AsCoroutine().KindTy() == idTy.Args().AsCoroutine().KindTy() {
		return ty.NewInstance(coroutine, args), true
	}
	return ty.NewInstance(tcx.CoroutineByMoveBodyDefId(coroutine), args), true
}

// resolveAsyncDropPoll resolves the poll function of an
// `async_drop_in_place` coroutine (rustc resolve_async_drop_poll).
func resolveAsyncDropPoll(corTy *ty.Ty) ty.Instance {
	first := corTy
	pollDef, proxyArgs := first.DefId(), first.Args()
	child := corTy
	for child.Kind() == ty.Coroutine {
		corTy = child
		if child.DefId() != pollDef {
			return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstFutureDropPollShim, Def: pollDef, Ty: first, Ty2: corTy}, Args: proxyArgs}
		}
		child = child.Args().At(0).ExpectTy()
	}
	if first != corTy {
		return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstFutureDropPollShim, Def: pollDef, Ty: first, Ty2: corTy}, Args: proxyArgs}
	}
	return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstAsyncDropGlue, Def: pollDef, Ty: corTy}, Args: corTy.Args()}
}

// BodyCodegenAttrs returns the codegen attributes of a body owner: those
// of fns, closures, statics and constructors, none for consts (rustc
// body_codegen_attrs).
func (tcx *Ctxt) BodyCodegenAttrs(def base.DefId) *CodegenFnAttrs {
	switch k := tcx.DefKind(def); k {
	case base.DefFn, base.DefAssocFn, base.DefCtor, base.DefClosure, base.DefStatic,
		base.DefSyntheticCoroutineBody:
		return tcx.CodegenFnAttrs(def)
	case base.DefAnonConst, base.DefInlineConst, base.DefAssocConst, base.DefConst, base.DefGlobalAsm:
		return EmptyCodegenFnAttrs
	default:
		base.Bugf("middle: BodyCodegenAttrs of %v %s", k, tcx.DefPathStr(def))
	}
	return nil
}

// ShouldInheritTrackCaller reports whether def implements a trait method
// marked `#[track_caller]` (rustc should_inherit_track_caller).
func (tcx *Ctxt) ShouldInheritTrackCaller(def base.DefId) bool {
	it, ok := tcx.OptAssociatedItem(def)
	if !ok {
		return false
	}
	ti, ok := it.TraitItemDefId()
	return ok && tcx.CodegenFnAttrs(ti).Flags&AttrTrackCaller != 0
}

// RequiresCallerLocation reports whether calls to k pass an implicit
// `#[track_caller]` location argument (rustc
// InstanceKind::requires_caller_location).
func (tcx *Ctxt) RequiresCallerLocation(k ty.InstanceKind) bool {
	switch k.Tag {
	case ty.InstItem, ty.InstVirtual, ty.InstVTableShim:
		return tcx.BodyCodegenAttrs(k.Def).Has(AttrTrackCaller)
	case ty.InstClosureOnceShim:
		return k.Flag
	}
	return false
}

// RequiresInline reports whether k is always emitted as an inline copy
// in every codegen unit using it (rustc InstanceKind::requires_inline).
func (tcx *Ctxt) RequiresInline(k ty.InstanceKind) bool {
	switch k.Tag {
	case ty.InstItem:
		switch tcx.DefKey(k.Def).Data.Data.Kind {
		case ty.DPCtor, ty.DPClosure:
			return true
		}
		return false
	case ty.InstVirtual, ty.InstIntrinsic, ty.InstLlvmIntrinsic:
		return true
	}
	return k.ShimRequiresInline()
}

// InstanceTy returns the type of instance i (its def's type instantiated
// with i.Args and normalized; rustc Instance::ty).
func (tcx *Ctxt) InstanceTy(i ty.Instance, env ty.TypingEnv) *ty.Ty {
	return InstantiateAndNormalizeErasingRegions(tcx, i.Args, env, tcx.TypeOf(i.DefId()))
}

// InstantiateMir instantiates a value from the MIR body of i with i's
// arguments when the body is polymorphic (rustc Instance::instantiate_mir).
func InstantiateMir[T ty.Foldable[T]](i ty.Instance, v T) T {
	if i.Def.HasPolymorphicMirBody() {
		return ty.Instantiate(v, i.Args)
	}
	return v
}

// InstantiateMirAndNormalizeErasingRegions is [InstantiateMir] followed by
// normalization (rustc Instance::instantiate_mir_and_normalize_erasing_regions).
func InstantiateMirAndNormalizeErasingRegions[T ty.Foldable[T]](tcx *Ctxt, i ty.Instance, env ty.TypingEnv, v T) T {
	return NormalizeErasingRegionsOf(tcx, env, InstantiateMir(i, v))
}

// TryInstantiateMirAndNormalizeErasingRegions is the fallible variant of
// [InstantiateMirAndNormalizeErasingRegions].
func TryInstantiateMirAndNormalizeErasingRegions[T ty.Foldable[T]](tcx *Ctxt, i ty.Instance, env ty.TypingEnv, v T) (T, bool) {
	return TryNormalizeErasingRegionsOf(tcx, env, InstantiateMir(i, v))
}
