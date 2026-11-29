package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// This file is a port of the terminator half of
// rustc_codegen_ssa/src/mir/block.rs: switches, returns, drops, asserts,
// unwinding (calls are in call.go).

// codegenTerminator generates the terminator of bb.
func (fx *fnCx) codegenTerminator(bb mir.BasicBlock, t *mir.Terminator) {
	switch k := t.Kind.(type) {
	case *mir.Goto:
		fx.fb.Jump(fx.llbb(k.Target))
	case *mir.SwitchInt:
		fx.codegenSwitch(bb, k)
	case *mir.Return:
		fx.codegenReturn()
	case *mir.Unreachable:
		fx.fb.Unreachable()
	case *mir.UnwindResume:
		fx.codegenResume()
	case *mir.UnwindTerminate:
		fx.callPanicNoUnwind(k.Reason)
	case *mir.Drop:
		fx.codegenDrop(k)
	case *mir.Call:
		fx.codegenCall(k, t.SourceInfo)
	case *mir.TailCall:
		fx.codegenTailCall(k, t.SourceInfo)
	case *mir.Assert:
		fx.codegenAssert(k, t.SourceInfo)
	case *mir.InlineAsm:
		fx.codegenInlineAsm(k)
	default:
		base.Bugf("codegen: terminator %s survived to codegen", t.Kind.Name())
	}
}

// codegenSwitch generates a SwitchInt.
func (fx *fnCx) codegenSwitch(bb mir.BasicBlock, k *mir.SwitchInt) {
	if bits, targets, ok := mirutil.TryConstMonoSwitchInt(fx.tcx, fx.inst, fx.crate, fx.mir.Block(bb)); ok {
		fx.fb.Jump(fx.llbb(targets.TargetForValue(bits)))
		return
	}
	d := fx.immOf(fx.codegenOperand(&k.Discr))
	ts := &k.Targets
	if d.wide() {
		for i, v := range ts.Values {
			next := fx.fb.CreateBlock()
			c := fx.wcmp(backend.IntEq, d, fx.wconst(v.Lo, v.Hi))
			fx.fb.Brif(c, fx.llbb(ts.Targets[i]), next)
			fx.fb.SwitchToBlock(next)
		}
		fx.fb.Jump(fx.llbb(ts.Otherwise()))
		return
	}
	x := fx.asInt(d.lo)
	if v, then, els, ok := ts.AsStaticIf(); ok {
		// `switchInt(x) -> [v: then, otherwise: els]`.
		if v.IsZero() {
			fx.fb.Brif(x, fx.llbb(els), fx.llbb(then))
			return
		}
		c := fx.fb.Icmp(backend.IntEq, x, fx.fb.Iconst(x.Type(), int64(v.Lo)))
		fx.fb.Brif(c, fx.llbb(then), fx.llbb(els))
		return
	}
	cases := make([]backend.SwitchCase, len(ts.Values))
	for i, v := range ts.Values {
		cases[i] = backend.SwitchCase{Value: v.Lo, Target: fx.llbb(ts.Targets[i])}
	}
	fx.fb.Switch(x, cases, fx.llbb(ts.Otherwise()))
}

// retValues converts the return operand to the values of the return ABI.
func (fx *fnCx) retValues(op operandRef) []backend.Value {
	a := &fx.fnAbi.Ret
	var out []backend.Value
	switch a.Mode.Kind {
	case layout.PassDirect:
		v := fx.immOf(op)
		out = append(out, v.lo)
		if v.wide() {
			out = append(out, v.hi)
		} else if fx.c && a.Mode.Attrs.ArgExt != layout.ExtNone && v.lo.Type().Size() < 4 {
			out[0] = fx.extend32(v.lo, a.Mode.Attrs.ArgExt)
		}
	case layout.PassPair:
		x, y := fx.loadIfRef(op).pair()
		out = appendVal(out, x)
		out = appendVal(out, y)
	case layout.PassCast:
		out = fx.castValues(out, a, op)
	}
	return out
}

// appendVal appends the backend values of v.
func appendVal(out []backend.Value, v val) []backend.Value {
	out = append(out, v.lo)
	if v.wide() {
		out = append(out, v.hi)
	}
	return out
}

// extend32 extends a narrow integer to I32 as the ABI requires.
func (fx *fnCx) extend32(v backend.Value, ext layout.ArgExtension) backend.Value {
	if ext == layout.ExtSext {
		return fx.fb.Sextend(backend.I32, v)
	}
	return fx.fb.Uextend(backend.I32, v)
}

// castValues loads the registers of a cast pass mode from op.
func (fx *fnCx) castValues(out []backend.Value, a *layout.ArgAbi, op operandRef) []backend.Value {
	regs := castRegs(a.Mode.Cast, fx.span)
	var src backend.Value
	if op.kind == opRef && castLoadSize(regs) <= int64(op.layout.Size) {
		src = op.ref.ptr
	} else {
		tmp := fx.newSlotSized(max(castLoadSize(regs), int64(op.layout.Size)), max(op.layout.Align, a.Mode.Cast.Align()), op.layout)
		fx.storeOperand(op, tmp)
		src = tmp.ptr
	}
	for _, r := range regs {
		out = append(out, fx.fb.Load(r.t, src, r.off))
	}
	return out
}

// codegenReturn generates Return (rustc codegen_return_terminator).
func (fx *fnCx) codegenReturn() {
	a := &fx.fnAbi.Ret
	switch a.Mode.Kind {
	case layout.PassIgnore:
		fx.fb.Return()
	case layout.PassIndirect:
		if fx.c {
			fx.fb.Return(fx.retPtr)
		} else {
			fx.fb.Return()
		}
	default:
		op := fx.codegenConsume(mir.ReturnPlaceP)
		fx.fb.Return(fx.retValues(op)...)
	}
}

// codegenResume generates UnwindResume: continue unwinding with the
// exception being handled.
func (fx *fnCx) codegenResume() {
	sym := fx.cx.cFunc("_Unwind_Resume", backend.NewSignature(backend.CCall, []backend.Param{backend.Scalar(backend.Ptr)}, nil, false))
	fx.fb.Call(sym, fx.fb.ExceptionPointer())
	fx.fb.Trap()
}

// abort ends the current block with an immediate abort (rustc
// abort_immediate: a trap).
func (fx *fnCx) abort() { fx.fb.Trap() }

// callPanicNoUnwind calls panic_cannot_unwind or panic_in_cleanup (rustc
// codegen_terminate_block) and traps after it.
func (fx *fnCx) callPanicNoUnwind(reason mir.UnwindTerminateReason) {
	item := middle.LangItemPanicCannotUnwind
	if reason == mir.TerminateInCleanup {
		item = middle.LangItemPanicInCleanup
	}
	fx.callLangItem(item, nil, mir.SourceInfo{Span: fx.span}, mir.UnwindActionUnreachable)
}

// unwindTarget returns the landing block for unwind action u, or nil when
// the call does not need an invoke.
func (fx *fnCx) unwindTarget(u mir.UnwindAction, canUnwind bool) *backend.Block {
	if !fx.cx.unwind || !canUnwind {
		return nil
	}
	switch u.Kind {
	case mir.UnwindCleanup:
		return fx.llbb(u.Block)
	case mir.UnwindTerminateAction:
		b := fx.fb.CreateBlock()
		cur := fx.fb.CurrentBlock()
		fx.fb.SwitchToBlock(b)
		fx.callPanicNoUnwind(u.Reason)
		fx.fb.SwitchToBlock(cur)
		return b
	}
	return nil
}

// codegenDrop generates a Drop terminator (rustc codegen_drop_terminator).
func (fx *fnCx) codegenDrop(k *mir.Drop) {
	pl := fx.codegenPlace(k.Place)
	t := pl.layout.Ty
	inst := fx.tcx.ResolveDropGlue(t)
	if inst.Def.Tag == ty.InstDropGlue && inst.Def.Ty == nil {
		fx.fb.Jump(fx.llbb(k.Target))
		return
	}
	if t.Kind() == ty.Dynamic {
		// Virtual drop through vtable slot 0, passing the data pointer.
		virt := ty.Instance{Def: ty.InstanceKind{Tag: ty.InstVirtual, Def: inst.DefId(), Index: vtableDropInPlace}, Args: inst.Args}
		fa := fnAbiOfInstance(fx.tcx, virt, fx.span)
		fn := fx.vtableSlot(pl.meta, vtableDropInPlace)
		// The slot is null for types without drop glue (rustc's
		// maybe_null drop): skip the call then.
		callBB := fx.fb.CreateBlock()
		isNull := fx.fb.Icmp(backend.IntEq, fx.fb.PtrToInt(fn), fx.i64c(0))
		fx.fb.Brif(isNull, fx.llbb(k.Target), callBB)
		fx.fb.SwitchToBlock(callBB)
		self := immOperand(single(pl.ptr), fx.layoutOf(ty.NewMutPtr(ty.Types.Unit)))
		fx.emitCall(callSpec{fa: fa, fnPtr: fn, args: []operandRef{self}, target: k.Target, unwind: k.Unwind})
		return
	}
	fa := fnAbiOfInstance(fx.tcx, inst, fx.span)
	arg := fx.addressOf(pl, fx.layoutOf(ty.NewMutPtr(t)))
	fx.emitCall(callSpec{fa: fa, sym: fx.cx.fnSym(fx.tcx, inst, fx.span), args: []operandRef{arg}, target: k.Target, unwind: k.Unwind})
}

// callerLocation returns the `&Location` for code at si (rustc
// get_caller_location).
func (fx *fnCx) callerLocation(si mir.SourceInfo) backend.Value {
	span, ok := mirutil.CallerLocationSpan(fx.tcx, fx.mir, si)
	if !ok && fx.callerLoc.IsValid() {
		return fx.callerLoc
	}
	return fx.constCallerLocation(span)
}

// codegenAssert generates an Assert terminator: a branch to the target or
// to a call of the matching panic lang item (rustc
// codegen_assert_terminator).
func (fx *fnCx) codegenAssert(k *mir.Assert, si mir.SourceInfo) {
	// Overflow checks of #[rustc_inherit_overflow_checks] code follow the
	// session of the crate the code is generated for (rustc
	// check_overflow).
	if k.Msg.IsOptionalOverflowCheck() && !fx.tcx.Crate(fx.crate).OverflowChecks {
		fx.fb.Jump(fx.llbb(k.Target))
		return
	}
	if c := k.Cond.Constant(); c != nil {
		if b, ok := mirutil.TryEvalBool(fx.tcx, fx.monoConst(c.Const), codegenEnv); ok && b == k.Expected {
			fx.fb.Jump(fx.llbb(k.Target))
			return
		}
	}
	cond := fx.immOf(fx.codegenOperand(&k.Cond)).lo
	ok := fx.llbb(k.Target)
	fail := fx.fb.CreateBlock()
	if k.Expected {
		fx.fb.Brif(cond, ok, fail)
	} else {
		fx.fb.Brif(cond, fail, ok)
	}
	fx.fb.SwitchToBlock(fail)
	msg := k.Msg
	var item middle.LangItem
	var args []operandRef
	switch msg.Kind {
	case mir.AssertBoundsCheck:
		item = middle.LangItemPanicBoundsCheck
		args = []operandRef{fx.codegenOperand(&msg.B), fx.codegenOperand(&msg.A)}
	case mir.AssertMisalignedPointerDereference:
		item = middle.LangItemPanicMisalignedPointerDereference
		args = []operandRef{fx.codegenOperand(&msg.A), fx.codegenOperand(&msg.B)}
	case mir.AssertNullPointerDereference:
		item = middle.LangItemPanicNullPointerDereference
	case mir.AssertNullReferenceConstructed:
		item = middle.LangItemPanicNullReferenceConstructed
	case mir.AssertInvalidEnumConstruction:
		item = middle.LangItemPanicInvalidEnumConstruction
		args = []operandRef{fx.codegenOperand(&msg.A)}
	default:
		item = assertLangItem(msg)
	}
	fx.callLangItem(item, args, si, k.Unwind)
}

// assertLangItem returns the `panic_const_*` lang item of an assert
// message (rustc AssertKind::panic_function).
func assertLangItem(m *mir.AssertKind) middle.LangItem {
	switch m.Kind {
	case mir.AssertOverflow:
		switch m.Op {
		case mir.BinAdd:
			return middle.LangItemPanicAddOverflow
		case mir.BinSub:
			return middle.LangItemPanicSubOverflow
		case mir.BinMul:
			return middle.LangItemPanicMulOverflow
		case mir.BinDiv:
			return middle.LangItemPanicDivOverflow
		case mir.BinRem:
			return middle.LangItemPanicRemOverflow
		case mir.BinShl:
			return middle.LangItemPanicShlOverflow
		case mir.BinShr:
			return middle.LangItemPanicShrOverflow
		}
	case mir.AssertOverflowNeg:
		return middle.LangItemPanicNegOverflow
	case mir.AssertDivisionByZero:
		return middle.LangItemPanicDivZero
	case mir.AssertRemainderByZero:
		return middle.LangItemPanicRemZero
	case mir.AssertResumedAfterReturn, mir.AssertResumedAfterPanic, mir.AssertResumedAfterDrop:
		return resumedLangItem(m.Kind, m.Coroutine)
	}
	base.Bugf("codegen: assert message %d has no panic function", m.Kind)
	return 0
}

// resumedLangItem returns the panic function for resuming a finished
// coroutine.
func resumedLangItem(k mir.AssertKindTag, c ty.CoroutineKind) middle.LangItem {
	type key struct {
		k   mir.AssertKindTag
		des ty.CoroutineDesugaring
		co  bool
	}
	isCo := c.Tag != ty.DesugaredCoroutine
	m := map[key]middle.LangItem{
		{mir.AssertResumedAfterReturn, 0, true}:                   middle.LangItemPanicCoroutineResumed,
		{mir.AssertResumedAfterPanic, 0, true}:                    middle.LangItemPanicCoroutineResumedPanic,
		{mir.AssertResumedAfterDrop, 0, true}:                     middle.LangItemPanicCoroutineResumedDrop,
		{mir.AssertResumedAfterReturn, ty.DesugarAsync, false}:    middle.LangItemPanicAsyncFnResumed,
		{mir.AssertResumedAfterPanic, ty.DesugarAsync, false}:     middle.LangItemPanicAsyncFnResumedPanic,
		{mir.AssertResumedAfterDrop, ty.DesugarAsync, false}:      middle.LangItemPanicAsyncFnResumedDrop,
		{mir.AssertResumedAfterReturn, ty.DesugarAsyncGen, false}: middle.LangItemPanicAsyncGenFnResumed,
		{mir.AssertResumedAfterPanic, ty.DesugarAsyncGen, false}:  middle.LangItemPanicAsyncGenFnResumedPanic,
		{mir.AssertResumedAfterDrop, ty.DesugarAsyncGen, false}:   middle.LangItemPanicAsyncGenFnResumedDrop,
		{mir.AssertResumedAfterReturn, ty.DesugarGen, false}:      middle.LangItemPanicGenFnNone,
		{mir.AssertResumedAfterPanic, ty.DesugarGen, false}:       middle.LangItemPanicGenFnNonePanic,
		{mir.AssertResumedAfterDrop, ty.DesugarGen, false}:        middle.LangItemPanicGenFnNoneDrop,
	}
	kk := key{k: k, co: isCo}
	if !isCo {
		kk.des = c.Desugaring
	}
	if it, ok := m[kk]; ok {
		return it
	}
	base.Bugf("codegen: no panic function for resumed coroutine %v", c)
	return 0
}

// callLangItem calls a diverging panic lang item with args and, when it
// is #[track_caller], the caller location of si; then the block is
// unreachable.
func (fx *fnCx) callLangItem(item middle.LangItem, args []operandRef, si mir.SourceInfo, unwind mir.UnwindAction) {
	def := fx.tcx.RequireLangItem(item, fx.span)
	inst := ty.Instance{Def: ty.Item(def)}
	fa := fnAbiOfInstance(fx.tcx, inst, fx.span)
	if fx.tcx.RequiresCallerLocation(inst.Def) {
		loc := fx.callerLocation(si)
		args = append(args, immOperand(single(loc), fa.Args[len(fa.Args)-1].Layout))
	}
	fx.emitCall(callSpec{fa: fa, sym: fx.cx.fnSym(fx.tcx, inst, fx.span), args: args, target: mir.NoBlock, unwind: unwind})
}
