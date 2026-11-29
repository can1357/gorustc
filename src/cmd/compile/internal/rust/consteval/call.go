package consteval

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Calls, returns and drops (rustc interpret/call.rs, the call parts of
// step.rs, and the CompileTimeMachine call hooks). Arguments are passed by
// copying each caller value into the callee's argument local, transmuting
// when the types differ (rustc checks ABI compatibility; valid programs
// only pass ABI-compatible values).

// callee is a resolved call target with the caller-side ABI facts.
type callee struct {
	inst    ty.Instance
	rustAbi bool // false: "rust-call" (untuple the last argument)
}

func (ecx *interp) evalCallee(fn opTy) callee {
	t := fn.lay.Ty
	switch t.Kind() {
	case ty.FnDef:
		inst := ecx.resolve(t.DefId(), t.Args())
		return callee{inst: inst, rustAbi: ecx.tcx.FnSig(t.DefId()).Abi() != ty.AbiRustCall}
	case ty.FnPtr:
		return callee{inst: ecx.ptrFn(ecx.readPointer(fn)), rustAbi: t.FnSig().Abi() != ty.AbiRustCall}
	}
	base.Bugf("consteval: invalid callee of type %v", t)
	return callee{}
}

// resolve resolves a fn item to an instance (rustc InterpCx::resolve).
func (ecx *interp) resolve(def base.DefId, args ty.GenericArgs) ty.Instance {
	if args.HasParam() {
		ecx.throwTooGeneric()
	}
	inst, ok := ecx.tcx.TryResolveInstance(ecx.env, def, args)
	if !ok {
		ecx.throwTooGeneric()
	}
	return inst
}

func (ecx *interp) evalArgs(args []mir.Spanned[mir.Operand]) []opTy {
	out := make([]opTy, len(args))
	for i := range args {
		out[i] = ecx.evalOperand(&args[i].Node)
	}
	return out
}

func (ecx *interp) evalCall(k *mir.Call) {
	dest := ecx.evalPlace(k.Destination)
	c := ecx.evalCallee(ecx.evalOperand(&k.Func))
	args := ecx.evalArgs(k.Args)
	ecx.initFnCall(c, args, dest, k.Target)
}

// evalTailCall replaces the current frame by a call (rustc
// init_fn_tail_call). The old frame's memory is freed only after the
// arguments were copied into the new frame.
func (ecx *interp) evalTailCall(k *mir.TailCall) {
	c := ecx.evalCallee(ecx.evalOperand(&k.Func))
	args := ecx.evalArgs(k.Args)
	fi := len(ecx.stack) - 1
	fr := ecx.stack[fi]
	if fr.stop {
		base.Bugf("consteval: tail call from the root frame")
	}
	var mem []mir.Pointer
	for i := fr.base; i < len(ecx.locals); i++ {
		if ls := &ecx.locals[i]; ls.live && ls.inMem {
			mem = append(mem, ls.mp.ptr)
		}
	}
	// Arguments that are immediates of the old frame are values already;
	// arguments in the old frame's memory stay valid until freed below.
	ecx.locals = ecx.locals[:fr.base]
	ecx.stack = ecx.stack[:fi]
	ecx.initFnCall(c, args, fr.ret, fr.retBlock)
	for _, p := range mem {
		ecx.deallocate(p, memStack)
	}
}

// initFnCall starts a call: intrinsics run immediately, everything else
// pushes a frame (rustc init_fn_call).
func (ecx *interp) initFnCall(c callee, args []opTy, dest placeTy, target mir.BasicBlock) {
	inst := c.inst
	switch inst.Def.Tag {
	case ty.InstIntrinsic:
		fallback, ok := ecx.callIntrinsic(inst, args, dest, target)
		if ok {
			return
		}
		ecx.initFnCall(callee{inst: fallback, rustAbi: c.rustAbi}, args, dest, target)
		return
	case ty.InstLlvmIntrinsic:
		ecx.throwf("LLVM intrinsic `%s` is not supported at compile-time", ecx.tcx.ItemName(inst.DefId()))
	case ty.InstVirtual:
		ecx.virtualCall(c, args, dest, target)
		return
	}
	if inst.Def.Tag == ty.InstItem {
		var ok bool
		if inst, ok = ecx.hookSpecialConstFn(inst, args); !ok {
			return
		}
	}
	if inst.Def.Tag == ty.InstItem && ecx.isCVariadic(inst.DefId()) {
		base.Unsupportedf(ecx.curSpan(), "consteval: calling C-variadic function `%s` in const evaluation", ecx.tcx.InstanceString(inst))
	}
	body := ecx.loadMir(inst)
	if !c.rustAbi && len(args) > 0 {
		last := args[len(args)-1]
		tup := last.lay.Ty
		if tup.Kind() != ty.Tuple {
			base.Bugf("consteval: untupled argument of type %v", tup)
		}
		rest := append([]opTy(nil), args[:len(args)-1]...)
		for i := range tup.TupleFields().Len() {
			rest = append(rest, ecx.projectOp(last, mir.FieldElem(mir.FieldIdx(i), tup.TupleFields().At(i))))
		}
		args = rest
	}
	ecx.pushCallFrame(inst, body, args, dest, target)
}

// loadMir returns the body the CTFE machine runs for inst (rustc
// CompileTimeMachine::load_mir).
func (ecx *interp) loadMir(inst ty.Instance) *mir.Body {
	if inst.Def.Tag == ty.InstItem {
		def := inst.DefId()
		if !ecx.tcx.IsCtfeMirAvailable(def) {
			ecx.throwf("calling non-const function `%s`", ecx.tcx.InstanceString(inst))
		}
		return ecx.tcx.MirForCtfe(def)
	}
	return ecx.tcx.InstanceMir(inst.Def)
}

// hookSpecialConstFn intercepts the panic entry points (rustc
// hook_special_const_fn). ok is false if the call was handled.
func (ecx *interp) hookSpecialConstFn(inst ty.Instance, args []opTy) (ty.Instance, bool) {
	def := inst.DefId()
	if ecx.tcx.IsLangItem(def, middle.LangItemPanicDisplay) || ecx.tcx.IsLangItem(def, middle.LangItemBeginPanic) {
		if len(args) != 1 {
			base.Bugf("consteval: panic entry point with %d arguments", len(args))
		}
		mp, lay := ecx.deref(args[0])
		for lay.Ty.Kind() == ty.Ref {
			mp, lay = ecx.deref(memOp(mp, lay))
		}
		msg := ecx.readStr(mp)
		panic(&interpError{msg: "evaluation panicked: " + msg, span: ecx.closestUntrackedCallerLocation()})
	}
	if ecx.tcx.IsLangItem(def, middle.LangItemPanicFmt) {
		cdef := ecx.tcx.RequireLangItem(middle.LangItemConstPanicFmt, ecx.curSpan())
		return ecx.tcx.ExpectResolveInstance(ecx.env, cdef, inst.Args, ecx.curSpan()), true
	}
	return inst, true
}

// pushCallFrame pushes the callee frame and passes the arguments (rustc
// init_stack_frame).
func (ecx *interp) pushCallFrame(inst ty.Instance, body *mir.Body, args []opTy, dest placeTy, target mir.BasicBlock) {
	bi := ecx.bodyInfoFor(inst, mir.NoPromoted, body)
	ecx.pushFrame(bi, dest, target, false)
	fi := len(ecx.stack) - 1
	n := 0
	// A non-capturing closure called through a fn pointer receives no
	// `self` argument.
	skipSelf := body.ArgCount == len(args)+1 && body.ArgCount > 0 && ecx.isClosureLikeInstance(inst) &&
		ecx.localLayout(fi, 1).Is1ZST()
	for l := mir.Local(1); int(l) <= body.ArgCount; l++ {
		if skipSelf && l == 1 {
			continue
		}
		dest := placeTy{lay: ecx.localLayout(fi, l), isLocal: true, frame: fi, local: l}
		if l == body.SpreadArg {
			t := dest.lay.Ty
			if t.Kind() != ty.Tuple {
				base.Bugf("consteval: non-tuple spread argument %v", t)
			}
			mp := ecx.forceAllocation(dest)
			for i := range t.TupleFields().Len() {
				fmp, fl := ecx.projectFieldMem(mp, dest.lay, i)
				ecx.copyOp(ecx.argAt(args, n), memPlace(fmp, fl))
				n++
			}
			continue
		}
		src := ecx.argAt(args, n)
		if src.lay.IsUnsized() {
			base.Unsupportedf(ecx.curSpan(), "consteval: passing unsized argument of type `%s`", ecx.tcx.TyString(src.lay.Ty))
		}
		ecx.copyOp(src, dest)
		n++
	}
	if n != len(args) {
		ecx.throwf("calling a function with more arguments than it expected")
	}
}

func (ecx *interp) argAt(args []opTy, n int) opTy {
	if n >= len(args) {
		ecx.throwf("calling a function with fewer arguments than it requires")
	}
	return args[n]
}

func (ecx *interp) isClosureLikeInstance(inst ty.Instance) bool {
	return inst.Def.Tag == ty.InstClosureOnceShim || ecx.tcx.IsClosureLike(inst.DefId())
}

// returnFromFrame pops the current frame, copying the return value to the
// caller (rustc return_from_current_stack_frame).
func (ecx *interp) returnFromFrame() {
	fi := len(ecx.stack) - 1
	fr := &ecx.stack[fi]
	ret := ecx.localToOp(fi, mir.ReturnPlace)
	dest := fr.ret
	if dest.lay.Ty != nil {
		ecx.copyOp(ret, ecx.placeAs(dest, ret.lay))
	}
	old := ecx.popFrame()
	if old.stop {
		return
	}
	if old.retBlock == mir.NoBlock {
		ecx.throwf("returning from a function that cannot return")
	}
	ecx.goToBlock(old.retBlock)
}

// returnToBlock continues after an intrinsic that was executed in place.
func (ecx *interp) returnToBlock(target mir.BasicBlock) {
	if target == mir.NoBlock {
		ecx.throwf("entering unreachable code")
	}
	ecx.goToBlock(target)
}

// virtualCall dispatches a call through a vtable (rustc init_fn_call,
// InstanceKind::Virtual).
func (ecx *interp) virtualCall(c callee, args []opTy, dest placeTy, target mir.BasicBlock) {
	idx := c.inst.Def.Index
	recv := args[0]
	var mp mplace
	var lay layout.TyAndLayout
	for {
		k := recv.lay.Ty.Kind()
		if k == ty.Ref || k == ty.RawPtr {
			pointee, _ := recv.lay.Ty.BuiltinDeref(true)
			mp, lay = ecx.immPtrToMplace(ecx.readImmediate(recv), pointee)
			break
		}
		if k == ty.Dynamic {
			mp, lay = recv.mp, recv.lay
			break
		}
		i, _, ok := recv.lay.NonOneZSTField(ecx.lcx)
		if !ok {
			base.Bugf("consteval: dyn receiver %v without a single non-ZST field", recv.lay.Ty)
		}
		recv = ecx.projectOp(recv, mir.PlaceElem{Kind: mir.ProjField, Index: uint32(i), Ty: ecx.fieldLayout(recv.lay, i).Ty})
	}
	tail := ecx.tcx.StructTailForCodegen(lay.Ty, ecx.env)
	if tail.Kind() != ty.Dynamic {
		base.Bugf("consteval: dynamic call on non-dyn type %v", tail)
	}
	dynTy, _ := ecx.ptrVtable(mp.meta.ToPointer())
	entries := ecx.vtableEntries(tail.Preds(), dynTy)
	if idx >= len(entries) || entries[idx].Kind != middle.VtblMethod {
		ecx.throwf("`dyn` call trying to call something that is not a method")
	}
	fn := entries[idx].Instance
	nargs := append([]opTy(nil), args...)
	nargs[0] = scalarOp(ptrScalar(mp.ptr), ecx.layoutOf(ty.NewMutPtr(dynTy)))
	ecx.initFnCall(callee{inst: fn, rustAbi: c.rustAbi}, nargs, dest, target)
}

// vtableEntries returns the vtable layout of t for a trait object with
// predicates preds (rustc vtable_entries).
func (ecx *interp) vtableEntries(preds ty.ExistentialPredicates, t *ty.Ty) []middle.VtblEntry {
	p, ok := preds.Principal()
	if !ok {
		return middle.CommonVtableEntries()
	}
	return ecx.tcx.VtableEntries(p.WithSelfTy(t))
}

// evalDrop runs the drop glue of a place (rustc Drop terminator and
// init_drop_in_place_call).
func (ecx *interp) evalDrop(k *mir.Drop) {
	pl := ecx.evalPlace(k.Place)
	t := pl.lay.Ty
	inst := ecx.tcx.ResolveDropGlue(t)
	if inst.Def.Tag == ty.InstDropGlue && inst.Def.Ty == nil {
		ecx.goToBlock(k.Target)
		return
	}
	mp := ecx.forceAllocation(pl)
	lay := pl.lay
	if t.Kind() == ty.Dynamic {
		concrete, _ := ecx.ptrVtable(mp.meta.ToPointer())
		mp, lay = mplace{ptr: mp.ptr}, ecx.layoutOf(concrete)
		inst = ecx.tcx.ResolveDropGlue(concrete)
		if inst.Def.Tag == ty.InstDropGlue && inst.Def.Ty == nil {
			ecx.goToBlock(k.Target)
			return
		}
	}
	arg := immOp(mp.toRef(), ecx.layoutOf(ty.NewMutRef(lay.Ty)))
	ret := memPlace(mplace{ptr: mir.Pointer{Offset: 1}}, ecx.unitLayout())
	ecx.initFnCall(callee{inst: inst, rustAbi: true}, []opTy{arg}, ret, k.Target)
}

// closestUntrackedCallerLocation returns the span of the innermost call
// site not inside a #[track_caller] function (rustc
// find_closest_untracked_caller_location).
func (ecx *interp) closestUntrackedCallerLocation() base.Span {
	sp, _ := ecx.callerLocationAndOwner()
	return sp
}

// callerLocationAndOwner is closestUntrackedCallerLocation that also
// returns the item whose body the span is in (NoDef for the root span
// outside any frame).
func (ecx *interp) callerLocationAndOwner() (base.Span, base.DefId) {
	for i := len(ecx.stack) - 1; i >= 0; i-- {
		fr := &ecx.stack[i]
		bd := fr.body.Block(fr.block)
		var si mir.SourceInfo
		if fr.stmt < len(bd.Statements) {
			si = bd.Statements[fr.stmt].SourceInfo
		} else {
			si = bd.Term().SourceInfo
			if call, ok := bd.Term().Kind.(*mir.Call); ok && !call.FnSpan.IsDummy() {
				si.Span = call.FnSpan
			}
		}
		tracked := ecx.tcx.RequiresCallerLocation(fr.info.inst.Def)
		if sp, ok := ecx.callerLocationSpan(fr.body, si, tracked); ok {
			return sp, fr.info.inst.DefId()
		}
	}
	if len(ecx.stack) > 0 {
		return ecx.rootSpan, ecx.stack[0].info.inst.DefId()
	}
	return ecx.rootSpan, base.NoDef
}

// callerLocationSpan walks inlined scopes (rustc Body::caller_location_span);
// ok is false when the location must come from the caller's frame.
func (ecx *interp) callerLocationSpan(b *mir.Body, si mir.SourceInfo, tracked bool) (base.Span, bool) {
	for int(si.Scope) < len(b.SourceScopes) {
		sd := &b.SourceScopes[si.Scope]
		if sd.Inlined != nil {
			if !ecx.tcx.RequiresCallerLocation(sd.Inlined.Instance.Def) {
				return si.Span, true
			}
			si.Span = sd.Inlined.CallSite
		}
		if sd.InlinedParentScope == mir.NoSourceScope {
			break
		}
		si.Scope = sd.InlinedParentScope
	}
	if tracked {
		return base.Span{}, false
	}
	return si.Span, true
}

// isCVariadic reports a `...` function (calls to which rustc's interpreter
// supports with VaList allocations, not ported).
func (ecx *interp) isCVariadic(def base.DefId) bool {
	switch ecx.tcx.DefKind(def) {
	case base.DefFn, base.DefAssocFn:
		return ecx.tcx.FnSig(def).CVariadic()
	}
	return false
}
