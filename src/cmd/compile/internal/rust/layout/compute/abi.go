package compute

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// fnSigForFnAbi returns the signature the ABI of an instance is computed
// from: closures get their environment argument, coroutines their resume
// signature, vtable shims a raw self pointer (rustc fn_sig_for_fn_abi).
func fnSigForFnAbi(tcx *middle.Ctxt, inst ty.Instance, env ty.TypingEnv) *ty.FnSig {
	if inst.Def.Tag == ty.InstThreadLocalShim {
		return ty.NewFnSig(nil, threadLocalPtrTy(tcx, inst.DefId()), false, ty.Safe, ty.AbiRust)
	}
	t := middle.InstantiateAndNormalizeErasingRegions(tcx, inst.Args, env, tcx.TypeOf(inst.DefId()))
	switch t.Kind() {
	case ty.FnDef:
		sig := tcx.FnSigInstantiated(t.DefId(), t.Args())
		if inst.Def.Tag == ty.InstVTableShim {
			io := append([]*ty.Ty(nil), sig.InputsAndOutput().Slice()...)
			io[0] = ty.NewMutPtr(io[0])
			sig = sig.WithIO(ty.NewTyList(io...))
		}
		return sig
	case ty.Closure:
		ca := t.ClosureArgs()
		sig := ca.Sig()
		envTy := closureEnvTy(t, ca.Kind())
		io := append([]*ty.Ty{envTy}, sig.InputsAndOutput().Slice()...)
		return sig.WithIO(ty.NewTyList(io...))
	case ty.CoroutineClosure:
		ca := t.CoroutineClosureArgs()
		sig := ca.CoroutineClosureSig()
		kind := ca.Kind()
		var envTy *ty.Ty
		if inst.Def.Tag == ty.InstConstructCoroutineInClosureShim {
			kind = ty.ClosureFnOnce
			if inst.Def.Flag {
				envTy = ty.NewRef(t, ty.Immut)
			} else {
				envTy = t
			}
		} else {
			envTy = closureEnvTy(t, kind)
		}
		out := sig.ToCoroutineGivenKindAndUpvars(ca.ParentArgs(), tcx.CoroutineForClosure(t.DefId()), kind,
			ca.TupledUpvarsTy(), ca.CoroutineCapturesByRefTy())
		return sig.Sig.WithIO(ty.NewTyList(envTy, sig.TupledInputsTy, out))
	case ty.Coroutine:
		return coroutineFnSig(tcx, t)
	}
	base.Bugf("layout: unexpected type %v in Instance::fn_sig", t)
	return nil
}

// closureEnvTy returns the type of a closure's environment argument for
// its kind (rustc closure_env_ty).
func closureEnvTy(closure *ty.Ty, kind ty.ClosureKind) *ty.Ty {
	switch kind {
	case ty.ClosureFn:
		return ty.NewRef(closure, ty.Immut)
	case ty.ClosureFnMut:
		return ty.NewRef(closure, ty.Mut)
	}
	return closure
}

func threadLocalPtrTy(tcx *middle.Ctxt, def base.DefId) *ty.Ty {
	st := tcx.TypeOf(def)
	switch {
	case tcx.IsMutableStatic(def):
		return ty.NewMutPtr(st)
	case tcx.CodegenFnAttrs(def).Has(middle.AttrForeignItem):
		return ty.NewPtr(st, ty.Immut)
	}
	return ty.NewRef(st, ty.Immut)
}

func coroutineFnSig(tcx *middle.Ctxt, t *ty.Ty) *ty.FnSig {
	kind := tcx.CoroutineKind(t.DefId())
	sig := t.CoroutineArgs().Sig()
	envTy := ty.NewRef(t, ty.Mut)
	lang := func(item middle.LangItem, args ...*ty.Ty) *ty.Ty {
		return ty.NewAdt(tcx.AdtDef(tcx.RequireLangItem(item, base.Span{})), ty.NewArgsFromTys(args...))
	}
	isGen := kind.Tag == ty.DesugaredCoroutine && kind.Desugaring == ty.DesugarGen
	if !isGen {
		envTy = lang(middle.LangItemPin, envTy)
	}
	var resume, ret *ty.Ty
	switch {
	case kind.Tag == ty.DesugaredCoroutine && kind.Desugaring == ty.DesugarAsync:
		ret = lang(middle.LangItemPoll, sig.ReturnTy)
		resume = taskContextTy(tcx)
	case isGen:
		ret = lang(middle.LangItemOption, sig.YieldTy)
	case kind.Tag == ty.DesugaredCoroutine && kind.Desugaring == ty.DesugarAsyncGen:
		ret = sig.YieldTy
		resume = taskContextTy(tcx)
	default:
		ret = lang(middle.LangItemCoroutineState, sig.YieldTy, sig.ReturnTy)
		resume = sig.ResumeTy
	}
	if resume != nil {
		return ty.NewFnSig([]*ty.Ty{envTy, resume}, ret, false, ty.Safe, ty.AbiRust)
	}
	return ty.NewFnSig([]*ty.Ty{envTy}, ret, false, ty.Safe, ty.AbiRust)
}

// taskContextTy returns `&mut Context<'_>` (rustc Ty::new_task_context).
func taskContextTy(tcx *middle.Ctxt) *ty.Ty {
	ctx := tcx.AdtDef(tcx.RequireLangItem(middle.LangItemContext, base.Span{}))
	return ty.NewRef(ty.NewAdt(ctx, ty.GenericArgs{}), ty.Mut)
}

// requiresCallerLocation reports whether the instance takes the implicit
// #[track_caller] location argument (rustc
// InstanceKind::requires_caller_location).
func requiresCallerLocation(tcx *middle.Ctxt, k ty.InstanceKind) bool {
	switch k.Tag {
	case ty.InstItem, ty.InstVirtual, ty.InstVTableShim:
		return tcx.CodegenFnAttrs(k.Def).Has(middle.AttrTrackCaller)
	case ty.InstClosureOnceShim:
		return k.Flag
	}
	return false
}

// callerLocationTy returns `&'static core::panic::Location<'static>`.
func callerLocationTy(tcx *middle.Ctxt) *ty.Ty {
	loc := tcx.AdtDef(tcx.RequireLangItem(middle.LangItemPanicLocation, base.Span{}))
	return ty.NewRef(ty.NewAdt(loc, ty.GenericArgs{}), ty.Immut)
}

// canonizeAbi maps an ExternAbi to the calling convention of
// x86_64-unknown-linux-gnu (rustc AbiMap::canonize_abi).
func canonizeAbi(a ty.Abi) layout.CanonAbi {
	switch a {
	case ty.AbiRust, ty.AbiRustCall:
		return layout.CanonRust
	case ty.AbiRustCold:
		return layout.CanonRustCold
	case ty.AbiRustPreserveNone:
		return layout.CanonRustPreserveNone
	case ty.AbiRustTail:
		return layout.CanonRustTail
	case ty.AbiC, ty.AbiCUnwind, ty.AbiSystem, ty.AbiSystemUnwind, ty.AbiCdecl, ty.AbiCdeclUnwind:
		return layout.CanonC
	case ty.AbiSysV64, ty.AbiSysV64Unwind:
		return layout.CanonX86SysV64
	}
	base.Unsupportedf(base.Span{}, "calling convention %v on x86_64-unknown-linux-gnu", a)
	return 0
}

// fnCanUnwind reports whether a call may unwind (rustc fn_can_unwind).
func fnCanUnwind(tcx *middle.Ctxt, def base.DefId, hasDef bool, a ty.Abi) bool {
	unwinds := tcx.Sess().Opts.Panic == session.PanicUnwind
	if hasDef {
		attrs := tcx.CodegenFnAttrs(def)
		if attrs.Has(middle.AttrNeverUnwind) {
			return false
		}
		if !unwinds && !attrs.Has(middle.AttrForeignItem) {
			return false
		}
	}
	if a.IsRustic() {
		return unwinds
	}
	return a.Unwind()
}

type fnAbiDesc struct {
	cx             middle.LayoutCx
	sig            *ty.FnSig
	inst           ty.Instance
	hasInst        bool
	callerLocation *ty.Ty
	isVirtualCall  bool
	extra          []*ty.Ty
}

func fnAbiOfFnPtr(tcx *middle.Ctxt, key middle.FnAbiFnPtrKey) middle.FnAbiResult {
	return fnAbiNewUncached(fnAbiDesc{
		cx:    middle.LayoutCx{Tcx: tcx, Env: key.Env},
		sig:   middle.NormalizeErasingRegionsOf(tcx, key.Env, key.Sig),
		extra: key.Extra.Slice(),
	})
}

func fnAbiOfInstance(tcx *middle.Ctxt, key middle.FnAbiInstanceKey) middle.FnAbiResult {
	d := fnAbiDesc{
		cx:            middle.LayoutCx{Tcx: tcx, Env: key.Env},
		sig:           middle.NormalizeErasingRegionsOf(tcx, key.Env, fnSigForFnAbi(tcx, key.Instance, key.Env)),
		inst:          key.Instance,
		hasInst:       true,
		isVirtualCall: key.Instance.Def.Tag == ty.InstVirtual,
		extra:         key.Extra.Slice(),
	}
	if requiresCallerLocation(tcx, key.Instance.Def) {
		d.callerLocation = callerLocationTy(tcx)
	}
	return fnAbiNewUncached(d)
}

// argAttrsForRustScalar returns the attributes of a scalar argument; only
// noundef/nonnull are computed (pointee information is not needed by the
// Go backend).
func argAttrsForRustScalar(s layout.Scalar) layout.ArgAttributes {
	var a layout.ArgAttributes
	if !s.IsUninitValid() {
		a.Regular |= layout.AttrNoUndef
	}
	if s.Value.Kind == layout.PrimPointer && !s.Union && !s.ValidRange.Contains(base.Uint128{}) {
		a.Regular |= layout.AttrNonNull
	}
	return a
}

func fnAbiNewUncached(d fnAbiDesc) middle.FnAbiResult {
	tcx, cx, sig := d.cx.Tcx, d.cx, d.sig
	if sig.Abi() == ty.AbiLlvmIntrinsic {
		base.Bugf("layout: fn_abi_of_instance called on an LLVM intrinsic")
	}
	conv := canonizeAbi(sig.Abi())
	inputs := sig.Inputs()
	extra := d.extra
	if sig.Abi() == ty.AbiRustCall {
		if sig.CVariadic() || len(extra) != 0 {
			base.Bugf("layout: rust-call ABI with variadic or extra args")
		}
		if len(inputs) == 0 || inputs[len(inputs)-1].Kind() != ty.Tuple {
			base.Bugf("layout: argument to function with \"rust-call\" ABI is not a tuple")
		}
		extra = inputs[len(inputs)-1].TupleFields().Slice()
		inputs = inputs[:len(inputs)-1]
	} else if !sig.CVariadic() && len(extra) != 0 {
		base.Bugf("layout: extra args for non-variadic function")
	}
	argOf := func(t *ty.Ty, idx int) (layout.ArgAbi, *layout.LayoutError) {
		l, e := cx.LayoutOf(t)
		if e != nil {
			return layout.ArgAbi{}, e
		}
		if d.isVirtualCall && idx == 0 {
			l = makeThinSelfPtr(cx, l)
		}
		return layout.NewArgAbi(l, func(s layout.Scalar, _ layout.Size) layout.ArgAttributes {
			return argAttrsForRustScalar(s)
		}), nil
	}
	ret, e := argOf(sig.Output(), -1)
	if e != nil {
		return middle.FnAbiResult{Err: e}
	}
	all := make([]*ty.Ty, 0, len(inputs)+len(extra)+1)
	all = append(append(all, inputs...), extra...)
	if d.callerLocation != nil {
		all = append(all, d.callerLocation)
	}
	args := make([]layout.ArgAbi, len(all))
	for i, t := range all {
		if args[i], e = argOf(t, i); e != nil {
			return middle.FnAbiResult{Err: e}
		}
	}
	var def base.DefId
	hasDef := false
	if d.hasInst {
		switch d.inst.Def.Tag {
		case ty.InstItem, ty.InstIntrinsic, ty.InstDropGlue:
			def, hasDef = d.inst.Def.Def, true
		}
	}
	fa := &layout.FnAbi{
		Ret: ret, Args: args, CVariadic: sig.CVariadic(), FixedCount: uint32(len(inputs)),
		Conv: conv, CanUnwind: fnCanUnwind(tcx, def, hasDef, sig.Abi()),
	}
	if sig.Abi().IsRustic() {
		layout.AdjustForRustAbi(fa)
	} else {
		switch sig.Abi() {
		case ty.AbiC, ty.AbiCUnwind, ty.AbiSystem, ty.AbiSystemUnwind, ty.AbiCdecl, ty.AbiCdeclUnwind,
			ty.AbiSysV64, ty.AbiSysV64Unwind:
			layout.ComputeX86_64AbiInfo(cx, fa)
		default:
			base.Unsupportedf(base.Span{}, "calling convention %v", sig.Abi())
		}
	}
	fnAbiSanityCheck(cx, fa, sig.Abi())
	return middle.FnAbiResult{Abi: fa}
}

// makeThinSelfPtr gives the receiver of a virtual call the layout of a
// thin `*mut ()` while keeping a pointer type to the dyn data (rustc
// make_thin_self_ptr).
func makeThinSelfPtr(cx middle.LayoutCx, l layout.TyAndLayout) layout.TyAndLayout {
	var wide *ty.Ty
	if l.IsUnsized() {
		wide = ty.NewMutPtr(l.Ty)
	} else {
		if k := l.BackendRepr.Kind; k != layout.ReprScalar && k != layout.ReprScalarPair {
			base.Bugf("layout: receiver type has unsupported layout: %v", l)
		}
		w := l
		for w.Ty.Kind() != ty.RawPtr && w.Ty.Kind() != ty.Ref {
			_, f, ok := w.NonOneZSTField(cx)
			if !ok {
				base.Bugf("layout: not exactly one non-1-ZST field in a DispatchFromDyn type %v", w.Ty)
			}
			w = f
		}
		wide = w.Ty
	}
	ul, err := cx.Tcx.LayoutOf(ty.FullyMonomorphized, ty.NewMutPtr(ty.Types.Unit))
	if err != nil {
		base.Bugf("layout: layout of *mut (): %v", err)
	}
	return layout.TyAndLayout{Ty: wide, LayoutData: ul.LayoutData}
}

func fnAbiSanityCheck(cx middle.LayoutCx, fa *layout.FnAbi, a ty.Abi) {
	check := func(arg *layout.ArgAbi, isRet bool) {
		if a.IsRustic() {
			if arg.Layout.IsZST() && !arg.IsIgnore() {
				base.Bugf("layout: Rust ABI ZST argument not ignored: %v", arg.Layout)
			}
			if arg.Mode.Kind == layout.PassIndirect && arg.Mode.OnStack && a != ty.AbiRustTail {
				base.Bugf("layout: rust abi must use plain pointer mode")
			}
		}
		switch arg.Mode.Kind {
		case layout.PassIgnore:
			if !arg.Layout.IsZST() {
				base.Bugf("layout: Ignore for non-ZST %v", arg.Layout)
			}
		case layout.PassDirect:
			if k := arg.Layout.BackendRepr.Kind; k != layout.ReprScalar && k != layout.ReprSimdVector {
				base.Bugf("layout: PassMode::Direct for %v", arg.Layout)
			}
		case layout.PassPair:
			if arg.Layout.BackendRepr.Kind != layout.ReprScalarPair {
				base.Bugf("layout: PassMode::Pair for %v", arg.Layout)
			}
		case layout.PassCast, layout.PassIndirect:
			if !arg.Layout.IsSized() {
				base.Bugf("layout: %v for unsized %v", arg.Mode, arg.Layout)
			}
		case layout.PassIndirectUnsized:
			if !arg.Layout.IsUnsized() || isRet {
				base.Bugf("layout: IndirectUnsized for %v", arg.Layout)
			}
			if cx.Tcx.StructTailForCodegen(arg.Layout.Ty, cx.Env).Kind() == ty.Foreign {
				base.Bugf("layout: unsized arguments must not be `extern` types")
			}
		}
	}
	for i := range fa.Args {
		check(&fa.Args[i], false)
	}
	check(&fa.Ret, true)
}
