package mono

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// usedCollector visits the reachable blocks of an instance's MIR and
// records the items they use (rustc MirUsedCollector).
type usedCollector struct {
	mir.VisitorBase
	w    *worker
	tcx  *middle.Ctxt
	body *mir.Body
	inst ty.Instance
}

// monomorphize instantiates a type of the body with the instance's args
// and normalizes it.
func (v *usedCollector) monomorphize(t *ty.Ty) *ty.Ty {
	return mirutil.Monomorphize(v.tcx, v.inst, ty.FullyMonomorphized, t)
}

func (v *usedCollector) operandTy(op *mir.Operand) *ty.Ty {
	return mirutil.OperandTy(v.tcx, v.body.LocalDecls, op)
}

// evalConstant evaluates a not yet monomorphized constant (rustc
// eval_constant); false if evaluation failed (the error is recorded).
func (v *usedCollector) evalConstant(c *mir.ConstOperand) (mir.ConstValue, bool) {
	k := mirutil.MonomorphizeMirConst(v.tcx, v.inst, ty.FullyMonomorphized, c.Const)
	val, err := mirutil.ConstEval(v.tcx, k, ty.FullyMonomorphized, c.Span)
	if err != nil {
		if err.Kind == mir.TooGeneric {
			base.Bugf("mono: collection encountered polymorphic constant %s of type %s in %s", v.constString(k), v.tcx.TyString(k.Type()), v.tcx.InstanceString(v.inst))
		}
		v.w.error(c.Span, "erroneous constant encountered in `%s`: %v", v.tcx.InstanceString(v.inst), err)
		return mir.ConstValue{}, false
	}
	return val, true
}

// constString describes a monomorphized constant for error messages.
func (v *usedCollector) constString(k mir.Const) string {
	switch k.Kind {
	case mir.ConstUnevaluated:
		s := "`" + v.tcx.DefPathStrWithArgs(k.Uneval.Def, k.Uneval.Args) + "`"
		if k.Uneval.Promoted.IsSome() {
			s += " (promoted)"
		}
		return s
	case mir.ConstTy:
		return "`" + ty.PrintConst(v.tcx, k.TyConst) + "`"
	}
	return "value"
}

func (v *usedCollector) VisitRvalue(rv mir.Rvalue, loc mir.Location) {
	span := v.body.SourceInfoAt(loc).Span
	switch r := rv.(type) {
	case *mir.Cast:
		if r.Kind.Kind != mir.CastPointerCoercion {
			break
		}
		switch r.Kind.Coercion.Kind {
		case ty.Unsize:
			// Unsizing to a trait object needs the vtable's methods.
			source := v.monomorphize(v.operandTy(&r.Operand))
			target := v.monomorphize(r.Ty)
			source, target = v.w.findTailsForUnsizing(source, target)
			if target.IsTrait() && !source.IsTrait() {
				v.w.createMonoItemsForVtableMethods(target, source, span)
			}
		case ty.ReifyFnPointer:
			v.w.visitFnUse(v.monomorphize(v.operandTy(&r.Operand)), false, span)
		case ty.ClosureFnPointer:
			source := v.monomorphize(v.operandTy(&r.Operand))
			if source.Kind() != ty.Closure {
				base.Bugf("mono: ClosureFnPointer cast of non-closure %s", v.tcx.TyString(source))
			}
			inst := v.tcx.ResolveClosureInstance(source.DefId(), source.Args(), ty.ClosureFnOnce)
			if v.w.shouldCodegenLocally(inst) {
				v.w.pushFn(inst, span)
			}
		}
	case *mir.ThreadLocalRef:
		if !v.tcx.IsThreadLocalStatic(r.Def) {
			base.Bugf("mono: ThreadLocalRef to non-thread-local %s", v.tcx.DefPathStr(r.Def))
		}
		v.w.pushStatic(r.Def, span)
	}
	mir.SuperRvalue(v, rv, loc)
}

// VisitConstOperand evaluates the constant and walks its value; the
// constant's MIR is not visited (codegen only needs the value). Only the
// provenance of the value can produce edges, so evaluated values are
// walked as they are, without monomorphizing their type, and type-system
// values of primitive type are skipped.
func (v *usedCollector) VisitConstOperand(c *mir.ConstOperand, _ mir.Location) {
	switch c.Const.Kind {
	case mir.ConstVal:
		v.w.collectConstValue(c.Const.Val)
		return
	case mir.ConstTy:
		if k := c.Const.TyConst; k.Kind() == ty.ConstValue && k.Ty().IsPrimitive() {
			return
		}
	}
	if val, ok := v.evalConstant(c); ok {
		v.w.collectConstValue(val)
	}
}

func (v *usedCollector) pushMonoLangItem(item middle.LangItem, span base.Span) {
	def := v.tcx.RequireLangItem(item, span)
	inst := ty.NewInstance(def, ty.GenericArgs{})
	if v.w.shouldCodegenLocally(inst) {
		v.w.pushFn(inst, span)
	}
}

func (v *usedCollector) VisitTerminator(t *mir.Terminator, loc mir.Location) {
	span := v.body.SourceInfoAt(loc).Span
	tcx := v.tcx
	switch k := t.Kind.(type) {
	case *mir.Call:
		v.visitCall(&k.Func, false, span)
	case *mir.TailCall:
		v.visitCall(&k.Func, true, span)
	case *mir.Drop:
		pt := mirutil.PlaceTyOf(tcx, v.body.LocalDecls, k.Place).Ty
		v.w.visitDropUse(v.monomorphize(pt), true, span)
	case *mir.InlineAsm:
		for i := range k.Operands {
			op := &k.Operands[i]
			switch op.Kind {
			case mir.AsmOpSymFn:
				v.w.visitFnUse(v.monomorphize(op.Const.Const.Type()), false, span)
			case mir.AsmOpSymStatic:
				v.w.pushStatic(op.Def, span)
			}
		}
	case *mir.Assert:
		v.pushMonoLangItem(assertLangItem(k.Msg), span)
	case *mir.UnwindTerminate:
		v.pushMonoLangItem(terminateLangItem(k.Reason), span)
	case *mir.Goto, *mir.SwitchInt, *mir.UnwindResume, *mir.Return, *mir.Unreachable:
	case *mir.CoroutineDrop, *mir.Yield:
		base.Bugf("mono: %s terminator in runtime MIR of %s", t.Kind.Name(), tcx.InstanceString(v.inst))
	}
	if u := mir.Unwind(t); u != nil && u.Kind == mir.UnwindTerminateAction {
		v.pushMonoLangItem(terminateLangItem(u.Reason), span)
	}
	mir.SuperTerminator(v, t, loc)
}

// visitCall handles the callee of a Call or TailCall terminator.
func (v *usedCollector) visitCall(fn *mir.Operand, tail bool, span base.Span) {
	tcx := v.tcx
	callee := v.monomorphize(v.operandTy(fn))
	// Tail calls to `#[track_caller]` functions are made indirectly
	// (rustc's explicit_tail_calls hack), so collect them as reified.
	direct := true
	if tail && callee.Kind() == ty.FnDef {
		inst := tcx.ExpectResolveInstance(ty.FullyMonomorphized, callee.DefId(), callee.Args(), span)
		if tcx.RequiresCallerLocation(inst.Def) {
			direct = false
		}
	}
	v.w.visitFnUse(callee, direct, span)
	if callee.Kind() == ty.FnDef && tcx.IsIntrinsic(callee.DefId(), "offload") {
		base.Unsupportedf(span, "the `offload` intrinsic is not supported")
	}
}

// assertLangItem is the panic function of an Assert terminator (rustc's
// collector arms plus AssertKind::panic_function).
func assertLangItem(m *mir.AssertKind) middle.LangItem {
	switch m.Kind {
	case mir.AssertBoundsCheck:
		return middle.LangItemPanicBoundsCheck
	case mir.AssertMisalignedPointerDereference:
		return middle.LangItemPanicMisalignedPointerDereference
	case mir.AssertNullPointerDereference:
		return middle.LangItemPanicNullPointerDereference
	case mir.AssertNullReferenceConstructed:
		return middle.LangItemPanicNullReferenceConstructed
	case mir.AssertInvalidEnumConstruction:
		return middle.LangItemPanicInvalidEnumConstruction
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
		case mir.BinShr:
			return middle.LangItemPanicShrOverflow
		case mir.BinShl:
			return middle.LangItemPanicShlOverflow
		}
		base.Bugf("mono: %s cannot overflow", m.Op.Name())
	case mir.AssertOverflowNeg:
		return middle.LangItemPanicNegOverflow
	case mir.AssertDivisionByZero:
		return middle.LangItemPanicDivZero
	case mir.AssertRemainderByZero:
		return middle.LangItemPanicRemZero
	case mir.AssertResumedAfterReturn:
		return coroutineLangItem(m.Coroutine, middle.LangItemPanicCoroutineResumed, middle.LangItemPanicAsyncFnResumed,
			middle.LangItemPanicAsyncGenFnResumed, middle.LangItemPanicGenFnNone)
	case mir.AssertResumedAfterPanic:
		return coroutineLangItem(m.Coroutine, middle.LangItemPanicCoroutineResumedPanic, middle.LangItemPanicAsyncFnResumedPanic,
			middle.LangItemPanicAsyncGenFnResumedPanic, middle.LangItemPanicGenFnNonePanic)
	case mir.AssertResumedAfterDrop:
		return coroutineLangItem(m.Coroutine, middle.LangItemPanicCoroutineResumedDrop, middle.LangItemPanicAsyncFnResumedDrop,
			middle.LangItemPanicAsyncGenFnResumedDrop, middle.LangItemPanicGenFnNoneDrop)
	}
	base.Bugf("mono: unexpected assert kind %d", m.Kind)
	return 0
}

func coroutineLangItem(k ty.CoroutineKind, plain, async, asyncGen, gen middle.LangItem) middle.LangItem {
	switch {
	case k.Tag == ty.PlainCoroutine:
		return plain
	case k.Tag == ty.DesugaredCoroutine && k.Desugaring == ty.DesugarAsync:
		return async
	case k.Tag == ty.DesugaredCoroutine && k.Desugaring == ty.DesugarAsyncGen:
		return asyncGen
	case k.Tag == ty.DesugaredCoroutine && k.Desugaring == ty.DesugarGen:
		return gen
	}
	base.Bugf("mono: coroutine assert outside a coroutine")
	return 0
}

// terminateLangItem is rustc UnwindTerminateReason::lang_item.
func terminateLangItem(r mir.UnwindTerminateReason) middle.LangItem {
	if r == mir.TerminateAbi {
		return middle.LangItemPanicCannotUnwind
	}
	return middle.LangItemPanicInCleanup
}
