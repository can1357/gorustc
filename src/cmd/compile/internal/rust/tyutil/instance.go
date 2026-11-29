package tyutil

import (
	"errors"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Instance resolution (rustc_ty_utils/src/instance.rs).

func init() {
	providers = append(providers, func() { middle.ResolveInstanceRawQuery.Provide(resolveInstanceRaw) })
}

func resolveInstanceRaw(tcx *middle.Ctxt, key middle.InstanceInput) middle.ResolveInstanceResult {
	env, def, args := key.Env, key.Def, key.Args
	if trait, ok := tcx.TraitOfAssoc(def); ok {
		i, ok := resolveAssociatedItem(tcx, def, env, trait, middle.NormalizeErasingRegionsOf(tcx, env, args))
		return middle.ResolveInstanceResult{Instance: i, OK: ok}
	}
	var kind ty.InstanceKind
	switch {
	case tcx.Intrinsic(def) != nil:
		kind = ty.InstanceKind{Tag: ty.InstIntrinsic, Def: def}
	case tcx.IsLangItem(def, middle.LangItemDropGlue):
		t := args.TypeAt(0)
		kind = ty.InstanceKind{Tag: ty.InstDropGlue, Def: def}
		if tcx.NeedsDrop(env, t) {
			switch t.Kind() {
			case ty.Coroutine, ty.Closure, ty.CoroutineClosure, ty.Tuple, ty.Adt, ty.Dynamic, ty.Array, ty.Slice:
				// Coroutines with async drop (feature async_drop) would
				// get empty glue here; their MIR is not inspected.
				kind.Ty = t
			default:
				// Drop shims can only be built for these types.
				return middle.ResolveInstanceResult{}
			}
		}
	case tcx.IsLangItem(def, middle.LangItemAsyncDropInPlace):
		t := args.TypeAt(0)
		if tcx.NeedsAsyncDrop(env, t) {
			switch t.Kind() {
			case ty.Closure, ty.CoroutineClosure, ty.Coroutine, ty.Tuple, ty.Adt, ty.Dynamic, ty.Array, ty.Slice:
			default:
				return middle.ResolveInstanceResult{}
			}
		}
		kind = ty.InstanceKind{Tag: ty.InstAsyncDropGlueCtorShim, Def: def, Ty: t}
	case tcx.IsAsyncDropInPlaceCoroutine(def):
		kind = ty.InstanceKind{Tag: ty.InstAsyncDropGlue, Def: def, Ty: args.TypeAt(0)}
	case tcx.DefKind(def) == base.DefFn && isLlvmIntrinsicName(tcx.CodegenFnAttrs(def).SymbolName):
		kind = ty.InstanceKind{Tag: ty.InstLlvmIntrinsic, Def: def}
	default:
		kind = ty.Item(def)
	}
	return middle.ResolveInstanceResult{Instance: ty.Instance{Def: kind, Args: args}, OK: true}
}

func isLlvmIntrinsicName(s string) bool { return len(s) >= 5 && s[:5] == "llvm." }

// resolveAssociatedItem resolves trait item traitItem of trait with
// receiver args through the selected impl source (rustc
// resolve_associated_item).
func resolveAssociatedItem(tcx *middle.Ctxt, traitItem base.DefId, env ty.TypingEnv, trait base.DefId, rcvrArgs ty.GenericArgs) (ty.Instance, bool) {
	traitRef := ty.TraitRefFromAssoc(tcx, trait, rcvrArgs)
	src, err := tcx.CodegenSelectCandidate(env, traitRef)
	if err != nil {
		var e middle.CodegenObligationError
		if errors.As(err, &e) && e == middle.CodegenUnconstrainedParam {
			base.Bugf("tyutil: impl selected for %s has unconstrained parameters", ty.PrintTraitRef(tcx, traitRef))
		}
		return ty.Instance{}, false
	}
	switch src.Kind {
	case middle.ImplSourceUserDefined:
		return resolveUserDefined(tcx, traitItem, env, rcvrArgs, traitRef, src)
	case middle.ImplSourceBuiltin:
		switch src.Builtin.Kind {
		case middle.BuiltinObject:
			return resolveObject(tcx, traitItem, trait, rcvrArgs)
		case middle.BuiltinMisc, middle.BuiltinTrivial:
			return resolveBuiltin(tcx, traitItem, trait, rcvrArgs, traitRef)
		}
	}
	// ImplSourceParam, BuiltinTraitUpcasting.
	return ty.Instance{}, false
}

func resolveUserDefined(tcx *middle.Ctxt, traitItem base.DefId, env ty.TypingEnv, rcvrArgs ty.GenericArgs, traitRef ty.TraitRef, src *middle.ImplSource) (ty.Instance, bool) {
	if rcvrArgs.HasInfer() || traitRef.Flags()&ty.HasInfer != 0 {
		base.Bugf("tyutil: resolving %s with inference variables", ty.PrintTraitRef(tcx, traitRef))
	}
	impl := src.Impl
	implTrait, _ := tcx.ImplTraitRef(impl)
	leaf, ok := tcx.Ancestors(implTrait.Def, impl).LeafDef(tcx, traitItem)
	if !ok {
		base.Bugf("tyutil: %s not found in %s", tcx.DefPathStr(traitItem), tcx.DefPathStr(impl))
	}
	// A trait default or a specializable item can only be resolved after
	// analysis, for monomorphic trait refs (keep in sync with projection).
	if !leaf.IsFinal() {
		switch env.Mode.Kind {
		case ty.TypingPostAnalysis, ty.TypingCodegen:
			if traitRef.Flags()&ty.StillFurtherSpecializable != 0 {
				return ty.Instance{}, false
			}
		default:
			return ty.Instance{}, false
		}
	}
	// Aliases are never marked rigid in this model, so only the env needs
	// revealing (rustc with_post_analysis_normalized_invalidating_rigid_aliases).
	penv := tcx.WithPostAnalysisNormalized(env)
	args := rcvrArgs.RebaseOnto(tcx, implTrait.Def, src.Args)
	args = traits.TranslateArgsInEnv(tcx, penv, impl, args, leaf.DefiningNode)

	// Overlapping `dyn Trait` builtin impls and user blanket impls: unless
	// the impl requires `Self: Sized`, the self type must be rigid.
	self := rcvrArgs.TypeAt(0)
	if !self.IsKnownRigid() {
		sized, hasSized := tcx.LangItem(middle.LangItemSized)
		found := false
		for _, sp := range tcx.PredicatesOf(impl).Instantiate(tcx, src.Args) {
			if tp, ok := sp.Pred.AsTrait(); ok && hasSized && tp.Def() == sized && tp.SelfTy() == self {
				found = true
				break
			}
		}
		if !found {
			return ty.Instance{}, false
		}
	}
	d := tcx.Defaultness(leaf.Item.Def)
	if d.Default && !d.HasValue {
		base.Bugf("tyutil: missing value for associated item %s in impl", tcx.DefPathStr(leaf.Item.Def))
	}
	if tcx.GenericsOf(leaf.Item.Def).Count() != args.Len() {
		base.Bugf("tyutil: incompatible arguments %v for %s", args, tcx.DefPathStr(leaf.Item.Def))
	}
	return ty.NewInstance(leaf.Item.Def, args), true
}

func resolveObject(tcx *middle.Ctxt, traitItem, trait base.DefId, rcvrArgs ty.GenericArgs) (ty.Instance, bool) {
	traitRef := ty.TraitRefFromAssoc(tcx, trait, rcvrArgs)
	// `final` methods are called directly.
	if tcx.Defaultness(traitItem).IsFinal() {
		return ty.NewInstance(traitItem, rcvrArgs), true
	}
	if traitRef.Flags()&(ty.HasInfer|ty.HasParam) != 0 {
		// Only fully instantiated vtable entries are resolved.
		return ty.Instance{}, false
	}
	vbase := tcx.FirstMethodVtableSlot(traitRef)
	for off, d := range tcx.OwnExistentialVtableEntries(trait) {
		if d == traitItem {
			return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstVirtual, Def: traitItem, Index: vbase + off}, Args: rcvrArgs}, true
		}
	}
	return ty.Instance{}, false
}

func resolveBuiltin(tcx *middle.Ctxt, traitItem, trait base.DefId, rcvrArgs ty.GenericArgs, traitRef ty.TraitRef) (ty.Instance, bool) {
	self := traitRef.SelfTy()
	switch {
	case tcx.IsLangItem(trait, middle.LangItemClone):
		switch self.Kind() {
		case ty.FnDef, ty.FnPtr, ty.Coroutine, ty.CoroutineWitness, ty.Closure, ty.CoroutineClosure, ty.Tuple:
		default:
			return ty.Instance{}, false
		}
		switch l, _ := tcx.AsLangItem(traitItem); l {
		case middle.LangItemCloneFn:
			return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstCloneShim, Def: traitItem, Ty: self}, Args: rcvrArgs}, true
		case middle.LangItemCloneFromFn:
			// The default `Clone::clone_from`.
			return ty.NewInstance(traitItem, rcvrArgs), true
		}
		base.Bugf("tyutil: unknown Clone item %s", tcx.DefPathStr(traitItem))
	case tcx.IsLangItem(trait, middle.LangItemFnPtrTrait):
		if self.Kind() != ty.FnPtr {
			return ty.Instance{}, false
		}
		switch {
		case tcx.IsLangItem(traitItem, middle.LangItemFnPtrAsPtr):
			return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstFnPtrAsPtrShim, Def: traitItem, Ty: self}, Args: rcvrArgs}, true
		case tcx.IsLangItem(traitItem, middle.LangItemFnPtrFromPtr):
			return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstFnPtrFromPtrShim, Def: traitItem, Ty: self}, Args: rcvrArgs}, true
		}
		return ty.NewInstance(traitItem, rcvrArgs), true
	}
	if target, ok := tcx.FnTraitKind(trait); ok {
		switch name := tcx.ItemName(traitItem); name {
		case "call", "call_mut", "call_once":
		default:
			base.Bugf("tyutil: no definition for `%s::%s` for builtin callable type", ty.PrintTraitRef(tcx, traitRef), name)
		}
		switch self.Kind() {
		case ty.Closure:
			return tcx.ResolveClosureInstance(self.DefId(), self.Args(), target), true
		case ty.FnDef, ty.FnPtr:
			return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstFnPtrShim, Def: traitItem, Ty: self}, Args: rcvrArgs}, true
		case ty.CoroutineClosure:
			// Coroutine-closures implement the Fn traits through FnOnce's
			// output, so they dispatch to the by-move/by-ref bodies.
			cc, args := self.DefId(), self.Args()
			if args.AsCoroutineClosure().Kind() == ty.ClosureFnOnce {
				return ty.NewInstance(cc, args), true
			}
			return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstConstructCoroutineInClosureShim, Def: cc, Flag: target != ty.ClosureFnOnce}, Args: args}, true
		}
		base.Bugf("tyutil: no builtin definition for `%s::%s` for non-fn type", ty.PrintTraitRef(tcx, traitRef), tcx.ItemName(traitItem))
	}
	if target, ok := tcx.AsyncFnTraitKind(trait); ok {
		switch self.Kind() {
		case ty.CoroutineClosure:
			cc, args := self.DefId(), self.Args()
			if target == ty.ClosureFnOnce && args.AsCoroutineClosure().Kind() != ty.ClosureFnOnce {
				// AsyncFnOnce of a by-ref closure: a body with the by-move
				// return types.
				return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstConstructCoroutineInClosureShim, Def: cc}, Args: args}, true
			}
			return ty.NewInstance(cc, args), true
		case ty.Closure:
			return tcx.ResolveClosureInstance(self.DefId(), self.Args(), target), true
		case ty.FnDef, ty.FnPtr:
			return ty.Instance{Def: ty.InstanceKind{Tag: ty.InstFnPtrShim, Def: traitItem, Ty: self}, Args: rcvrArgs}, true
		}
		base.Bugf("tyutil: no builtin definition for `%s::%s` for non-lending-closure type", ty.PrintTraitRef(tcx, traitRef), tcx.ItemName(traitItem))
	}
	switch {
	case tcx.IsLangItem(trait, middle.LangItemTransmuteTrait):
		return ty.NewInstance(traitItem, rcvrArgs), true
	case tcx.IsLangItem(trait, middle.LangItemField):
		if !tcx.IsLangItem(traitItem, middle.LangItemFieldOffset) {
			base.Bugf("tyutil: unexpected associated item %s of Field", tcx.DefPathStr(traitItem))
		}
		if self.Kind() != ty.Adt || self.AdtDef().Flags&ty.AdtIsFieldRepresentingType == 0 {
			base.Bugf("tyutil: expected field representing type, found %v", self)
		}
		return ty.Instance{Def: ty.Item(traitItem), Args: rcvrArgs}, true
	}
	return tcx.TryResolveItemForCoroutine(traitItem, trait, rcvrArgs)
}
