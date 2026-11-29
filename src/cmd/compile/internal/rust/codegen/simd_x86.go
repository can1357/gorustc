package codegen

// The `extern "unadjusted"` LLVM intrinsics of core::arch (rustc
// codegen_llvm_intrinsic_call), lowered lane by lane like the simd_*
// intrinsics. Functions of the x86-64 baseline features (sse, sse2, fxsr,
// x87) are compiled normally, so every `llvm.x86.sse.*` and
// `llvm.x86.sse2.*` declaration of stdarch's x86/{sse,sse2}.rs and
// x86_64/{sse,sse2}.rs is implemented here, plus the baseline scalar
// helpers stdarch calls without a target feature (adc/sbb, rdtsc, fxsr).
// Functions needing other features are trap stubs (needsTrapStub) and
// never reach this file.
//
// Status (all implemented unless noted):
//
//	sse.rcp.ss/ps, sse.rsqrt.ss/ps      exact 1/x and 1/sqrt(x); hardware returns a 12-bit
//	                                    approximation, so results differ from native code in
//	                                    the low mantissa bits (both are within Intel's bound)
//	sse.min/max.ss/ps, sse2.min/max.sd/pd  x86 operand order: the second operand when either is
//	                                    NaN or both are zero
//	sse.cmp.ss/ps, sse2.cmp.sd/pd       immediate predicates 0-31 (signaling and quiet alike)
//	sse.(u)comi*.ss, sse2.(u)comi*.sd   ordered predicates false on NaN, neq true on NaN
//	sse.cvtss2si(64), sse2.cvtsd2si(64), sse2.cvtps2dq, sse2.cvtpd2dq
//	                                    rounding by the current MXCSR mode (libm rint), out of
//	                                    range and NaN give the integer indefinite 0x80..0
//	sse.cvttss2si(64), sse2.cvttsd2si(64), sse2.cvttps2dq, sse2.cvttpd2dq
//	                                    truncation, integer indefinite as above
//	sse2.cvtsd2ss                       rounding by MXCSR (the backend's CVTSD2SS)
//	sse2.pavg.b/w, sse2.pmadd.wd, sse2.pmulh.w, sse2.pmulhu.w, sse2.psad.bw
//	sse2.psll/psrl.w/d/q, sse2.psra.w/d shift by the low 64 bits of the count vector; counts
//	                                    above the lane width give 0 (sign fill for psra)
//	sse2.packsswb/packssdw/packuswb.128 signed/unsigned saturation
//	sse2.maskmov.dqu                    byte stores of the enabled lanes (no non-temporal hint)
//	sse.sfence, sse2.lfence/mfence      backend Fence(SeqCst) (MFENCE)
//	sse2.pause                          PAUSE
//	sse2.clflush, sse.stmxcsr/ldmxcsr, rdtsc, rdtscp, fxsave(64)/fxrstor(64)
//	                                    tiny module-assembly stubs (the real instructions; the
//	                                    MXCSR is the hardware register the backend's scalar SSE
//	                                    code also uses)
//	addcarry.32/64, subborrow.32/64     backend AddCarry/SubBorrow (carry in is c != 0)
//	llvm.prefetch(.p0)                  no code (a hint)
//	any other llvm.* name               Unsupportedf naming it

import (
	"math"
	"strings"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// codegenLlvmIntrinsicCall generates a call of an `extern "unadjusted"`
// LLVM intrinsic declaration (rustc codegen_llvm_intrinsic_call).
func (fx *fnCx) codegenLlvmIntrinsicCall(inst ty.Instance, cs *callSpec, args []mir.Spanned[mir.Operand]) {
	name := fx.tcx.CodegenFnAttrs(inst.DefId()).SymbolName
	ic := &intrCall{fx: fx, name: name, args: args, ops: make([]operandRef, len(args)), done: make([]bool, len(args))}
	if cs.hasDest {
		ic.dest = fx.layoutOf(mirutil.PlaceTyOf(fx.tcx, fx.mir.LocalDecls, cs.dest).Ty)
	} else {
		ic.dest = fx.layoutOf(fx.tcx.FnSigInstantiated(inst.DefId(), inst.Args).Output())
	}
	res := ic.llvmIntrinsic()
	if cs.hasDest && !ic.dest.IsZST() {
		fx.storeToPlace(cs.dest, res)
	}
	fx.finishNoCall(cs)
}

// llvmIntrinsic dispatches on the link name.
func (ic *intrCall) llvmIntrinsic() operandRef {
	fx, fb := ic.fx, ic.fx.fb
	name := ic.name
	switch name {
	case "llvm.prefetch", "llvm.prefetch.p0":
		return zstOperand(ic.dest)
	}
	n, ok := strings.CutPrefix(name, "llvm.x86.")
	if !ok {
		base.Unsupportedf(fx.span, "codegen: LLVM intrinsic %s", name)
	}
	ret := func(op operandRef, _ intrOutcome) operandRef { return op }
	switch n {
	case "sse2.pause":
		fb.SpinLoopHint()
		return zstOperand(ic.dest)
	case "sse.sfence", "sse2.lfence", "sse2.mfence":
		fb.Fence(backend.SeqCst)
		return zstOperand(ic.dest)
	case "sse2.clflush":
		ic.memStub("clflush", "clflush [rdi]")
		return zstOperand(ic.dest)
	case "sse.stmxcsr":
		ic.memStub("stmxcsr", "stmxcsr dword ptr [rdi]")
		return zstOperand(ic.dest)
	case "sse.ldmxcsr":
		ic.memStub("ldmxcsr", "ldmxcsr dword ptr [rdi]")
		return zstOperand(ic.dest)
	case "fxsave", "fxrstor", "fxsave64", "fxrstor64":
		ic.memStub(n, n+" [rdi]")
		return zstOperand(ic.dest)
	case "rdtsc":
		r := fb.CallRegs(fx.x86Stub("rdtsc", "rdtsc\n\tshl rdx, 32\n\tor rax, rdx"), nil,
			[]backend.RegOut{{Reg: backend.RAX, Type: backend.I64}})
		return immOperand(single(r[0]), ic.dest)
	case "rdtscp":
		r := fb.CallRegs(fx.x86Stub("rdtscp", "rdtscp\n\tshl rdx, 32\n\tor rax, rdx"), nil,
			[]backend.RegOut{{Reg: backend.RAX, Type: backend.I64}, {Reg: backend.RCX, Type: backend.I32}})
		return fx.intrAggregate(ic.dest, single(r[0]), single(r[1]))
	case "addcarry.32", "addcarry.64", "subborrow.32", "subborrow.64":
		c := ic.v(0)
		cin := fb.Icmp(backend.IntNe, c, fb.Iconst(c.Type(), 0))
		var r, co backend.Value
		if strings.HasPrefix(n, "add") {
			r, co = fb.AddCarry(ic.v(1), ic.v(2), cin)
		} else {
			r, co = fb.SubBorrow(ic.v(1), ic.v(2), cin)
		}
		return fx.intrAggregate(ic.dest, single(co), single(r))

	case "sse.rcp.ps":
		return ret(ic.simdMap(1, func(xs []backend.Value) backend.Value { return fx.recip(xs[0], false) }))
	case "sse.rcp.ss":
		return ic.lane0(1, func(xs []backend.Value) backend.Value { return fx.recip(xs[0], false) })
	case "sse.rsqrt.ps":
		return ret(ic.simdMap(1, func(xs []backend.Value) backend.Value { return fx.recip(xs[0], true) }))
	case "sse.rsqrt.ss":
		return ic.lane0(1, func(xs []backend.Value) backend.Value { return fx.recip(xs[0], true) })
	case "sse.min.ps", "sse2.min.pd", "sse.max.ps", "sse2.max.pd":
		isMax := strings.Contains(n, "max")
		return ret(ic.simdMap(2, func(xs []backend.Value) backend.Value { return fx.x86MinMax(xs[0], xs[1], isMax) }))
	case "sse.min.ss", "sse2.min.sd", "sse.max.ss", "sse2.max.sd":
		isMax := strings.Contains(n, "max")
		return ic.lane0(2, func(xs []backend.Value) backend.Value { return fx.x86MinMax(xs[0], xs[1], isMax) })
	case "sse.cmp.ps", "sse2.cmp.pd":
		pred := ic.constArg(2)
		return ret(ic.simdMap(2, func(xs []backend.Value) backend.Value { return fx.x86Cmp(xs[0], xs[1], pred) }))
	case "sse.cmp.ss", "sse2.cmp.sd":
		pred := ic.constArg(2)
		return ic.lane0(2, func(xs []backend.Value) backend.Value { return fx.x86Cmp(xs[0], xs[1], pred) })
	case "sse.cvtss2si", "sse.cvtss2si64", "sse2.cvtsd2si", "sse2.cvtsd2si64",
		"sse.cvttss2si", "sse.cvttss2si64", "sse2.cvttsd2si", "sse2.cvttsd2si64":
		v, p := ic.vec(0)
		t, _ := scalarType(ic.dest.BackendRepr.A, fx.span)
		return immOperand(single(fx.cvtIndefinite(fx.loadLane(v, p, lane{c: 0}), t, !strings.Contains(n, "cvtt"))), ic.dest)
	case "sse2.cvtps2dq", "sse2.cvttps2dq":
		round := n == "sse2.cvtps2dq"
		return ret(ic.simdMap(1, func(xs []backend.Value) backend.Value { return fx.cvtIndefinite(xs[0], backend.I32, round) }))
	case "sse2.cvtpd2dq", "sse2.cvttpd2dq":
		round := n == "sse2.cvtpd2dq"
		v, p := ic.vec(0)
		ov := fx.simdVecOf(ic.dest)
		out := fx.newSlot(ic.dest)
		for i := range ov.n {
			x := fb.Iconst(backend.I32, 0)
			if i < v.n {
				x = fx.cvtIndefinite(fx.loadLane(v, p, lane{c: i}), backend.I32, round)
			}
			fx.storeLane(ov, out.ptr, lane{c: i}, x)
		}
		return fx.loadOperand(out)
	case "sse2.cvtsd2ss":
		a, pa := ic.vec(0)
		b, pb := ic.vec(1)
		out := fx.newSlot(ic.dest)
		fb.Memcpy(out.ptr, pa, int64(a.l.Size))
		fx.storeLane(a, out.ptr, lane{c: 0}, fb.Fdemote(fx.loadLane(b, pb, lane{c: 0})))
		return fx.loadOperand(out)
	case "sse2.pavg.b", "sse2.pavg.w":
		return ret(ic.simdMap(2, func(xs []backend.Value) backend.Value {
			t := xs[0].Type()
			s := fb.Iadd(fb.Iadd(fb.Uextend(backend.I32, xs[0]), fb.Uextend(backend.I32, xs[1])), fb.Iconst(backend.I32, 1))
			return fb.Ireduce(t, fb.Ushr(s, fb.Iconst(backend.I32, 1)))
		}))
	case "sse2.pmulh.w", "sse2.pmulhu.w":
		signed := n == "sse2.pmulh.w"
		return ret(ic.simdMap(2, func(xs []backend.Value) backend.Value {
			ext := fb.Uextend
			sh := fb.Ushr
			if signed {
				ext, sh = fb.Sextend, fb.Sshr
			}
			p := fb.Imul(ext(backend.I32, xs[0]), ext(backend.I32, xs[1]))
			return fb.Ireduce(backend.I16, sh(p, fb.Iconst(backend.I32, 16)))
		}))
	case "sse2.pmadd.wd":
		return ic.pairwise(func(a0, a1, b0, b1 backend.Value) backend.Value {
			m0 := fb.Imul(fb.Sextend(backend.I32, a0), fb.Sextend(backend.I32, b0))
			m1 := fb.Imul(fb.Sextend(backend.I32, a1), fb.Sextend(backend.I32, b1))
			return fb.Iadd(m0, m1)
		})
	case "sse2.psad.bw":
		return ic.psadbw()
	case "sse2.psll.w", "sse2.psll.d", "sse2.psll.q", "sse2.psrl.w", "sse2.psrl.d", "sse2.psrl.q",
		"sse2.psra.w", "sse2.psra.d":
		return ic.shiftByVector(n[5:9])
	case "sse2.packsswb.128", "sse2.packssdw.128", "sse2.packuswb.128":
		return ic.pack(n == "sse2.packuswb.128")
	case "sse2.maskmov.dqu":
		a, pa := ic.vec(0)
		m, pm := ic.vec(1)
		ptr := ic.ptrArg(2)
		for i := range a.n {
			yes, join := fb.CreateBlock(), fb.CreateBlock()
			fb.Brif(fx.msb(fx.loadLane(m, pm, lane{c: i})), yes, join)
			fb.SwitchToBlock(yes)
			fx.storeLane(a, ptr, lane{c: i}, fx.loadLane(a, pa, lane{c: i}))
			fb.Jump(join)
			fb.SwitchToBlock(join)
		}
		return zstOperand(ic.dest)
	}
	if strings.HasPrefix(n, "sse.comi") || strings.HasPrefix(n, "sse.ucomi") ||
		strings.HasPrefix(n, "sse2.comi") || strings.HasPrefix(n, "sse2.ucomi") {
		pred := n[strings.Index(n, "comi")+4 : strings.LastIndexByte(n, '.')]
		cc, known := comiCC[pred]
		if known {
			va, pa := ic.vec(0)
			vb, pb := ic.vec(1)
			c := fb.Fcmp(cc, fx.loadLane(va, pa, lane{c: 0}), fx.loadLane(vb, pb, lane{c: 0}))
			return immOperand(single(fb.Uextend(backend.I32, c)), ic.dest)
		}
	}
	base.Unsupportedf(fx.span, "codegen: LLVM intrinsic %s", name)
	return operandRef{}
}

// comiCC maps the (U)COMISS/(U)COMISD predicates to float conditions as
// LLVM lowers them: eq/lt/le/gt/ge are false for unordered operands, neq
// is true.
var comiCC = map[string]backend.FloatCC{
	"eq": backend.FloatEq, "lt": backend.FloatLt, "le": backend.FloatLe,
	"gt": backend.FloatGt, "ge": backend.FloatGe, "neq": backend.FloatUne,
}

// constArg returns the value of the constant integer argument i.
func (ic *intrCall) constArg(i int) int64 {
	if c := ic.args[i].Node.Constant(); c != nil {
		if b, ok := mirutil.TryEvalBits(ic.fx.tcx, ic.fx.monoConst(c.Const), codegenEnv); ok {
			return int64(b.Lo)
		}
	}
	base.Unsupportedf(ic.fx.span, "codegen: %s with a non-constant immediate", ic.name)
	return 0
}

// lane0 computes lane 0 from lane 0 of the first nargs arguments and
// takes the other lanes from argument 0 (the scalar `ss`/`sd` forms).
func (ic *intrCall) lane0(nargs int, f func(xs []backend.Value) backend.Value) operandRef {
	fx := ic.fx
	xs := make([]backend.Value, nargs)
	var v0 simdVec
	var p0 backend.Value
	for j := range nargs {
		v, p := ic.vec(j)
		if j == 0 {
			v0, p0 = v, p
		}
		xs[j] = fx.loadLane(v, p, lane{c: 0})
	}
	out := fx.newSlot(ic.dest)
	fx.fb.Memcpy(out.ptr, p0, int64(v0.l.Size))
	fx.storeLane(v0, out.ptr, lane{c: 0}, f(xs))
	return fx.loadOperand(out)
}

// recip computes 1/x, or 1/sqrt(x) for rsqrt, exactly (RCPPS/RSQRTPS
// return 12-bit approximations).
func (fx *fnCx) recip(x backend.Value, sqrt bool) backend.Value {
	fb := fx.fb
	if sqrt {
		x = fb.Sqrt(x)
	}
	return fb.Fdiv(fx.fconst(x.Type(), 1), x)
}

// fconst returns the float constant c of type t.
func (fx *fnCx) fconst(t backend.Type, c float64) backend.Value {
	if t == backend.F32 {
		return fx.fb.Fconst32(float32(c))
	}
	return fx.fb.Fconst64(c)
}

// x86MinMax computes MINPS/MAXPS lanes: a < b ? a : b (a > b for max),
// so the second operand wins for NaN and equal operands.
func (fx *fnCx) x86MinMax(a, b backend.Value, isMax bool) backend.Value {
	cc := backend.FloatLt
	if isMax {
		cc = backend.FloatGt
	}
	return fx.fb.Select(fx.fb.Fcmp(cc, a, b), a, b)
}

// x86CmpCC are the CMPPS/CMPPD predicates 0-15 (bit 4 only selects the
// signaling variant, which is unobservable without FP exceptions); false
// and true are FloatUno&&FloatOrd and FloatUno||FloatOrd.
var x86CmpCC = [16]backend.FloatCC{
	backend.FloatEq, backend.FloatLt, backend.FloatLe, backend.FloatUno,
	backend.FloatUne, backend.FloatUge, backend.FloatUgt, backend.FloatOrd,
	backend.FloatUeq, backend.FloatUlt, backend.FloatUle, backend.FloatOrd, // 11: FALSE
	backend.FloatNe, backend.FloatGe, backend.FloatGt, backend.FloatOrd, // 15: TRUE
}

// x86Cmp computes a CMPPS/CMPPD lane: all ones or zero, as a float.
func (fx *fnCx) x86Cmp(a, b backend.Value, pred int64) backend.Value {
	fb := fx.fb
	p := pred & 15
	c := fb.Fcmp(x86CmpCC[p], a, b)
	switch p {
	case 11:
		c = fb.Iconst(backend.I8, 0)
	case 15:
		c = fb.Iconst(backend.I8, 1)
	}
	it := backend.I64
	if a.Type() == backend.F32 {
		it = backend.I32
	}
	return fb.Bitcast(a.Type(), fx.allOnes(c, it))
}

// cvtIndefinite converts the float x to the integer type t (I32 or I64)
// as CVTSS2SI & co. do: rounded by the current MXCSR mode (round) or
// truncated, with the integer indefinite value (the minimum) for NaN and
// out-of-range inputs.
func (fx *fnCx) cvtIndefinite(x backend.Value, t backend.Type, round bool) backend.Value {
	fb := fx.fb
	if round {
		x = fx.libmCall("rint", "rintf", x)
	}
	d := x
	if d.Type() == backend.F32 {
		d = fb.Fpromote(d)
	}
	var lo, hi float64
	loCC := backend.FloatGt
	if t == backend.I32 {
		lo, hi = -2147483649, 2147483648
	} else {
		lo, hi = -9223372036854775808, 9223372036854775808
		loCC = backend.FloatGe
	}
	in := fb.Band(fb.Fcmp(loCC, d, fb.Fconst64(lo)), fb.Fcmp(backend.FloatLt, d, fb.Fconst64(hi)))
	minC := int64(math.MinInt64)
	if t == backend.I32 {
		minC = math.MinInt32
	}
	return fb.Select(in, fb.FcvtToSintSat(t, x), fb.Iconst(t, minC))
}

// pairwise computes the destination lanes from adjacent pairs of lanes
// of the two arguments: out[i] = f(a[2i], a[2i+1], b[2i], b[2i+1]).
func (ic *intrCall) pairwise(f func(a0, a1, b0, b1 backend.Value) backend.Value) operandRef {
	fx := ic.fx
	a, pa := ic.vec(0)
	b, pb := ic.vec(1)
	ov := fx.simdVecOf(ic.dest)
	out := fx.newSlot(ic.dest)
	l := func(v simdVec, p backend.Value, i int64) backend.Value { return fx.loadLane(v, p, lane{c: i}) }
	for i := range ov.n {
		fx.storeLane(ov, out.ptr, lane{c: i}, f(l(a, pa, 2*i), l(a, pa, 2*i+1), l(b, pb, 2*i), l(b, pb, 2*i+1)))
	}
	return fx.loadOperand(out)
}

// psadbw sums the absolute differences of each group of 8 unsigned bytes
// into a 64-bit lane.
func (ic *intrCall) psadbw() operandRef {
	fx, fb := ic.fx, ic.fx.fb
	a, pa := ic.vec(0)
	b, pb := ic.vec(1)
	ov := fx.simdVecOf(ic.dest)
	out := fx.newSlot(ic.dest)
	for g := range ov.n {
		sum := fx.i64c(0)
		for k := range int64(8) {
			x := fb.Uextend(backend.I64, fx.loadLane(a, pa, lane{c: 8*g + k}))
			y := fb.Uextend(backend.I64, fx.loadLane(b, pb, lane{c: 8*g + k}))
			d := fb.Select(fb.Icmp(backend.IntUGt, x, y), fb.Isub(x, y), fb.Isub(y, x))
			sum = fb.Iadd(sum, d)
		}
		fx.storeLane(ov, out.ptr, lane{c: g}, sum)
	}
	return fx.loadOperand(out)
}

// shiftByVector computes PSLL/PSRL/PSRA with the shift count in the low
// 64 bits of the second vector; kind is "psll", "psrl" or "psra".
func (ic *intrCall) shiftByVector(kind string) operandRef {
	fx, fb := ic.fx, ic.fx.fb
	a, _ := ic.vec(0)
	_, pc := ic.vec(1)
	count := fb.Load(backend.I64, pc, 0)
	w := a.t.Bits()
	over := fb.Icmp(backend.IntUGt, count, fx.i64c(w-1))
	amt := fx.fitInt(fb.Select(over, fx.i64c(w-1), count), a.t)
	zero := fb.Iconst(a.t, 0)
	op, _ := ic.simdMap(1, func(xs []backend.Value) backend.Value {
		switch kind {
		case "psll":
			return fb.Select(over, zero, fb.Ishl(xs[0], amt))
		case "psrl":
			return fb.Select(over, zero, fb.Ushr(xs[0], amt))
		}
		return fb.Sshr(xs[0], amt)
	})
	return op
}

// pack narrows the lanes of a then b with signed saturation (or unsigned
// saturation of signed lanes for packuswb).
func (ic *intrCall) pack(unsigned bool) operandRef {
	fx, fb := ic.fx, ic.fx.fb
	a, pa := ic.vec(0)
	_, pb := ic.vec(1)
	ov := fx.simdVecOf(ic.dest)
	bits := ov.t.Bits()
	lo, hi := int64(-1)<<(bits-1), int64(1)<<(bits-1)-1
	if unsigned {
		lo, hi = 0, int64(1)<<bits-1
	}
	out := fx.newSlot(ic.dest)
	for i := range ov.n {
		src, k := pa, i
		if i >= a.n {
			src, k = pb, i-a.n
		}
		x := fx.loadLane(a, src, lane{c: k})
		l, h := fb.Iconst(a.t, lo), fb.Iconst(a.t, hi)
		x = fb.Select(fb.Icmp(backend.IntSLt, x, l), l, fb.Select(fb.Icmp(backend.IntSGt, x, h), h, x))
		fx.storeLane(ov, out.ptr, lane{c: i}, fb.Ireduce(ov.t, x))
	}
	return fx.loadOperand(out)
}

// memStub calls the one-instruction stub name with the pointer argument
// 0 in RDI.
func (ic *intrCall) memStub(name, body string) {
	fx := ic.fx
	fx.fb.CallRegs(fx.x86Stub(name, body), []backend.RegIn{{Reg: backend.RDI, Value: ic.ptrArg(0)}}, nil)
}

// x86Stub returns the module-assembly function __gorustc_x86_<name>
// running body (Intel syntax) and returning, defining it on first use.
// Callers pass inputs and read outputs in registers (CallRegs).
func (fx *fnCx) x86Stub(name, body string) *backend.Symbol {
	cx := fx.cx
	sym := "__gorustc_x86_" + name
	cx.asmMu.Lock()
	defer cx.asmMu.Unlock()
	if s := cx.m.Lookup(sym); s != nil {
		return s
	}
	if cx.isImported(sym) {
		return cx.m.DeclareFunc(sym, backend.NewSignature(backend.CCall, nil, nil, false), backend.Global, backend.Hidden)
	}
	cx.asm = append(cx.asm, asmChunk{unit: sym, key: symbolAsmKey(sym), text: asmStubText(sym, "\t"+body, false, false), att: false})
	return cx.m.DeclareFunc(sym, backend.NewSignature(backend.CCall, nil, nil, false), backend.Global, backend.Hidden)
}
