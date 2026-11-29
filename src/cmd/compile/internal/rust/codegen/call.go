package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// This file is a port of the call half of rustc_codegen_ssa/src/mir/block.rs
// (codegen_call_terminator, codegen_argument, store_return).

// callSpec is a lowered call: the callee (a symbol or a function pointer),
// its ABI, the argument operands in ABI order (untupled, with the caller
// location appended), where the result goes, and the continuation.
type callSpec struct {
	fa    *layout.FnAbi
	sym   *backend.Symbol
	fnPtr backend.Value
	args  []operandRef
	moves []bool // per arg: the operand is a move out of a place
	// dest receives the result unless hasDest is false.
	dest    mir.Place
	hasDest bool
	// target is the continuation (mir.NoBlock: the call diverges);
	// tail returns the result from the current function instead.
	target mir.BasicBlock
	tail   bool
	unwind mir.UnwindAction
}

// codegenCall generates a Call terminator.
func (fx *fnCx) codegenCall(k *mir.Call, si mir.SourceInfo) {
	// #[track_caller] locations use the span of the callee expression
	// (rustc: SourceInfo { span: fn_span, ..source_info }).
	if !k.FnSpan.IsDummy() {
		si.Span = k.FnSpan
	}
	fnTy := fx.operandTy(&k.Func)
	cs := callSpec{dest: k.Destination, hasDest: true, target: k.Target, unwind: k.Unwind}
	fx.prepareCall(&cs, fnTy, &k.Func, k.Args, si, func() bool {
		return fx.tryIntrinsicCall(k, si)
	})
}

// codegenTailCall generates `become f(args)` as a call whose result is
// returned (the backend has no guaranteed tail calls).
func (fx *fnCx) codegenTailCall(k *mir.TailCall, si mir.SourceInfo) {
	if !k.FnSpan.IsDummy() {
		si.Span = k.FnSpan
	}
	fnTy := fx.operandTy(&k.Func)
	cs := callSpec{dest: mir.ReturnPlaceP, hasDest: true, tail: true, target: mir.NoBlock, unwind: mir.UnwindActionContinue}
	fx.prepareCall(&cs, fnTy, &k.Func, k.Args, si, nil)
}

// prepareCall resolves the callee and its ABI, evaluates the arguments
// and emits the call. intrinsic handles a call to an intrinsic instance
// natively, reporting false to fall back to its Rust body.
func (fx *fnCx) prepareCall(cs *callSpec, fnTy *ty.Ty, fnOp *mir.Operand, args []mir.Spanned[mir.Operand], si mir.SourceInfo, intrinsic func() bool) {
	var sig *ty.FnSig
	var inst ty.Instance
	isInst := false
	switch fnTy.Kind() {
	case ty.FnDef:
		inst = fx.tcx.ExpectResolveInstance(codegenEnv, fnTy.DefId(), fnTy.Args(), fx.span)
		isInst = true
		sig = fx.tcx.FnSigInstantiated(fnTy.DefId(), fnTy.Args())
		switch inst.Def.Tag {
		case ty.InstIntrinsic:
			if intrinsic != nil && intrinsic() {
				return
			}
			inst = ty.Instance{Def: ty.Item(inst.DefId()), Args: inst.Args}
		case ty.InstLlvmIntrinsic:
			fx.codegenLlvmIntrinsicCall(inst, cs, args)
			return
		case ty.InstDropGlue:
			if inst.Def.Ty == nil {
				// Empty drop glue: nothing to call.
				fx.finishNoCall(cs)
				return
			}
		}
	case ty.FnPtr:
		sig = fnTy.FnSig()
	default:
		base.Bugf("codegen: calling a value of type %v", fnTy)
	}

	// Arguments, untupling the last one for "rust-call".
	ops, moves := fx.opsBuf, fx.movesBuf
	fx.opsBuf, fx.movesBuf = nil, nil
	for i := range args {
		a := &args[i].Node
		op := fx.codegenOperand(a)
		if sig.Abi() == ty.AbiRustCall && i == len(args)-1 && op.layout.Ty.Kind() == ty.Tuple {
			var pl placeRef
			if op.kind == opRef {
				pl = placeRef{op.ref, op.layout}
			}
			for f := range op.layout.Fields.FieldCount() {
				if op.kind == opRef {
					ops = append(ops, fx.loadOperand(fx.projectField(pl, f)))
					moves = append(moves, false)
				} else {
					ops = append(ops, fx.extractField(op, f))
					moves = append(moves, false)
				}
			}
			continue
		}
		ops = append(ops, op)
		moves = append(moves, a.Kind == mir.OpMove)
	}

	// C-variadic extra arguments.
	var extra []*ty.Ty
	if sig.CVariadic() {
		for _, op := range ops[len(sig.Inputs()):] {
			extra = append(extra, op.layout.Ty)
		}
	}

	switch {
	case isInst && inst.Def.Tag == ty.InstVirtual:
		cs.fa = fnAbiOfInstance(fx.tcx, inst, fx.span, extra...)
		// The receiver is a wide pointer (or an unsized place passed by
		// reference): call through the vtable with the data pointer.
		recv := ops[0]
		var data, vtable backend.Value
		switch {
		case recv.kind == opRef && recv.layout.IsUnsized():
			data, vtable = recv.ref.ptr, recv.ref.meta
		default:
			recv = fx.loadIfRef(recv)
			x, y := recv.pair()
			data, vtable = x.lo, y.lo
		}
		ops[0] = immOperand(single(data), cs.fa.Args[0].Layout)
		cs.fnPtr = fx.vtableSlot(vtable, inst.Def.Index)
	case isInst:
		cs.fa = fnAbiOfInstance(fx.tcx, inst, fx.span, extra...)
		cs.sym = fx.cx.fnSym(fx.tcx, inst, fx.span)
	default:
		fa, err := fx.tcx.FnAbiOfFnPtr(codegenEnv, sig, extra...)
		if err != nil {
			base.Unsupportedf(fx.span, "codegen: ABI of %v: %v", sig, err)
		}
		cs.fa = fa
		cs.fnPtr = fx.immOf(fx.codegenOperand(fnOp)).lo
	}
	if isInst && fx.tcx.RequiresCallerLocation(inst.Def) {
		loc := fx.callerLocation(si)
		ops = append(ops, immOperand(single(loc), cs.fa.Args[len(cs.fa.Args)-1].Layout))
		moves = append(moves, false)
	}
	cs.args, cs.moves = ops, moves
	fx.emitCall(*cs)
	if fx.opsBuf == nil {
		clear(ops)
		fx.opsBuf, fx.movesBuf = ops[:0], moves[:0]
	}
}

// finishNoCall continues after a call that needs no code.
func (fx *fnCx) finishNoCall(cs *callSpec) {
	switch {
	case cs.tail:
		fx.codegenReturn()
	case cs.target != mir.NoBlock:
		fx.fb.Jump(fx.llbb(cs.target))
	default:
		fx.fb.Unreachable()
	}
}

// lowerArg appends the backend values passing op as argument a (rustc
// codegen_argument).
func (fx *fnCx) lowerArg(out []backend.Value, a *layout.ArgAbi, op operandRef, move bool, c bool) []backend.Value {
	switch a.Mode.Kind {
	case layout.PassIgnore:
		return out
	case layout.PassDirect:
		v := fx.immOf(retype(op, a.Layout))
		if v.wide() {
			return append(out, v.lo, v.hi)
		}
		x := v.lo
		if c && a.Mode.Attrs.ArgExt != layout.ExtNone && x.Type().Size() < 4 {
			x = fx.extend32(x, a.Mode.Attrs.ArgExt)
		}
		return append(out, x)
	case layout.PassPair:
		x, y := fx.loadIfRef(op).pair()
		return appendVal(appendVal(out, x), y)
	case layout.PassCast:
		return fx.castValues(out, a, op)
	case layout.PassIndirect:
		if op.kind == opRef && (move || (c && a.Mode.OnStack)) {
			return append(out, op.ref.ptr)
		}
		// Pass a pointer to a copy the callee may modify.
		tmp := fx.newSlot(op.layout)
		fx.storeOperand(op, tmp)
		return append(out, tmp.ptr)
	case layout.PassIndirectUnsized:
		if op.kind != opRef || !op.ref.meta.IsValid() {
			base.Bugf("codegen: unsized argument %v is not a place", op.layout.Ty)
		}
		return append(out, op.ref.ptr, fx.asInt(op.ref.meta))
	}
	base.Bugf("codegen: pass mode %v", a.Mode)
	return nil
}

// emitCall emits a lowered call, its result store and the jump to the
// continuation (rustc do_call + store_return).
func (fx *fnCx) emitCall(cs callSpec) {
	fa := cs.fa
	c := cconv(fa)
	vals := fx.valsBuf
	fx.valsBuf = nil
	defer func() {
		if fx.valsBuf == nil {
			clear(vals)
			fx.valsBuf = vals[:0]
		}
	}()

	// Indirect return: pass the destination (or a temporary) as sret.
	var retSlot placeRef
	retInPlace := false
	if fa.Ret.Mode.Kind == layout.PassIndirect {
		if cs.hasDest && cs.tail && fx.fnAbi.Ret.Mode.Kind == layout.PassIndirect {
			retSlot = fx.locals[mir.ReturnPlace].place
			retInPlace = true
		} else if l, ok := cs.dest.AsLocal(); cs.hasDest && !cs.tail && !(ok && fx.locals[l].kind == localOperand) {
			retSlot = fx.codegenPlace(cs.dest)
			retInPlace = true
		} else {
			retSlot = fx.newSlot(fa.Ret.Layout)
		}
		vals = append(vals, retSlot.ptr)
	}
	n := len(cs.args)
	if len(fa.Args) < n {
		base.Bugf("codegen: call with %d arguments to a function with %d", n, len(fa.Args))
	}
	var sig *backend.Signature
	if cs.sym == nil {
		sig = fx.cx.signature(fa, fx.span)
	}
	calleeSig := sig
	if cs.sym != nil {
		calleeSig = cs.sym.Signature()
	}
	// `become` is a guaranteed tail call when caller and callee have the
	// same Rust-ABI signature (which rustc's checks ensure, except for
	// a #[track_caller] callee, whose location argument has no effect).
	guaranteedTail := cs.tail && !fa.CVariadic && sameSignature(fx.fb.Signature(), calleeSig)

	// Indirect arguments of a tail call cannot point into the caller's
	// frame: they are first copied to temporaries (all of them, before any
	// is written back), then into the caller's own incoming argument
	// slots, which the callee receives (rustc tail_call_temporaries).
	type tailTmp struct {
		val, arg int
		tmp      placeRef
	}
	var tmps []tailTmp
	for i, op := range cs.args {
		move := i < len(cs.moves) && cs.moves[i]
		if guaranteedTail && fa.Args[i].Mode.Kind == layout.PassIndirect {
			tmp := fx.newSlot(op.layout)
			fx.storeOperand(op, tmp)
			tmps = append(tmps, tailTmp{len(vals), i, tmp})
			vals = append(vals, tmp.ptr)
			continue
		}
		vals = fx.lowerArg(vals, &fa.Args[i], op, move, c)
	}
	if guaranteedTail {
		for _, t := range tmps {
			dst := fx.indirectArgs[t.arg]
			if !dst.IsValid() {
				base.Bugf("codegen: tail call argument %d is indirect but the caller's is not", t.arg)
			}
			fx.fb.Memcpy(dst, t.tmp.ptr, int64(t.tmp.layout.Size))
			vals[t.val] = dst
		}
		if cs.sym != nil {
			fx.fb.TailCall(cs.sym, vals...)
		} else {
			fx.fb.TailCallIndirect(sig, fx.toPtr(cs.fnPtr), vals...)
		}
		return
	}
	unwind := fx.unwindTarget(cs.unwind, fa.CanUnwind)
	var res []backend.Value
	if unwind != nil {
		normal := fx.fb.CreateBlock()
		if cs.sym != nil {
			res = fx.fb.Invoke(cs.sym, vals, normal, unwind)
		} else {
			res = fx.fb.InvokeIndirect(sig, fx.toPtr(cs.fnPtr), vals, normal, unwind)
		}
		fx.fb.SwitchToBlock(normal)
	} else if cs.sym != nil {
		res = fx.fb.Call(cs.sym, vals...)
	} else {
		res = fx.fb.CallIndirect(sig, fx.toPtr(cs.fnPtr), vals...)
	}

	if cs.target == mir.NoBlock && !cs.tail {
		fx.fb.Unreachable()
		return
	}
	if cs.hasDest {
		ret := &fa.Ret
		switch ret.Mode.Kind {
		case layout.PassIgnore:
		case layout.PassIndirect:
			if !retInPlace {
				fx.storeToPlace(cs.dest, fx.loadOperand(retSlot))
			}
		default:
			fx.storeToPlace(cs.dest, fx.resultOperand(ret, res))
		}
	}
	if cs.tail {
		fx.codegenReturn()
		return
	}
	fx.fb.Jump(fx.llbb(cs.target))
}

// resultOperand converts the results of a call to an operand.
func (fx *fnCx) resultOperand(a *layout.ArgAbi, res []backend.Value) operandRef {
	switch a.Mode.Kind {
	case layout.PassDirect, layout.PassPair:
		return fx.incomingOperand(a, res)
	case layout.PassCast:
		regs := castRegs(a.Mode.Cast, fx.span)
		tmp := fx.newSlotSized(max(castLoadSize(regs), int64(a.Layout.Size)), max(a.Layout.Align, a.Mode.Cast.Align()), a.Layout)
		for i, r := range regs {
			fx.fb.Store(res[i], tmp.ptr, r.off)
		}
		return fx.loadOperand(tmp)
	}
	base.Bugf("codegen: result mode %v", a.Mode)
	return operandRef{}
}

// sameSignature reports whether two signatures are identical Rust-ABI
// signatures (the precondition of a backend tail call).
func sameSignature(a, b *backend.Signature) bool {
	if a.Conv != backend.RustCall || b.Conv != backend.RustCall || a.Variadic || b.Variadic ||
		len(a.Params) != len(b.Params) || len(a.Results) != len(b.Results) {
		return false
	}
	for i := range a.Params {
		if a.Params[i] != b.Params[i] {
			return false
		}
	}
	for i := range a.Results {
		if a.Results[i] != b.Results[i] {
			return false
		}
	}
	return true
}
