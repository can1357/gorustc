package backend

import (
	"strings"
	"testing"
)

// unwindC throws through generated frames. Cleanups are run by libgcc's C
// personality (__gcc_personality_v0) during a forced unwind; catch-all
// landing pads use a minimal personality routine that understands the
// LSDAs the backend emits.
const unwindC = `
#include <setjmp.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unwind.h>

static jmp_buf env;

static _Unwind_Reason_Code stop_fn(int version, _Unwind_Action actions, _Unwind_Exception_Class cls,
		struct _Unwind_Exception *exc, struct _Unwind_Context *ctx, void *arg) {
	if (actions & _UA_END_OF_STACK) {
		printf("end of stack\n");
		longjmp(env, 1);
	}
	return _URC_NO_REASON;
}

void force_unwind(long x) {
	if (x < 0) return;
	struct _Unwind_Exception *e = calloc(1, sizeof *e);
	e->exception_class = 0x4743430043000000ULL;
	_Unwind_ForcedUnwind(e, stop_fn, 0);
	printf("forced unwind returned\n");
}

static const unsigned char *uleb(const unsigned char *p, uint64_t *v) {
	uint64_t r = 0; int s = 0; unsigned char c;
	do { c = *p++; r |= (uint64_t)(c & 0x7f) << s; s += 7; } while (c & 0x80);
	*v = r; return p;
}

// test_personality handles the backend's LSDA format: catch-all sites
// (action != 0) are handlers, others are cleanups.
_Unwind_Reason_Code test_personality(int version, _Unwind_Action actions, uint64_t cls,
		struct _Unwind_Exception *exc, struct _Unwind_Context *ctx) {
	const unsigned char *p = _Unwind_GetLanguageSpecificData(ctx);
	if (!p) return _URC_CONTINUE_UNWIND;
	int before = 0;
	uintptr_t ip = _Unwind_GetIPInfo(ctx, &before);
	if (!before) ip--;
	uintptr_t start = _Unwind_GetRegionStart(ctx);
	uint64_t v, len;
	p++; // LPStart: omitted
	if (*p++ != 0xff) p = uleb(p, &v); // TType offset
	p++; // call-site encoding: uleb128
	p = uleb(p, &len);
	const unsigned char *end = p + len;
	while (p < end) {
		uint64_t cs, cl, lp, action;
		p = uleb(p, &cs); p = uleb(p, &cl); p = uleb(p, &lp); p = uleb(p, &action);
		if (ip < start + cs || ip >= start + cs + cl) continue;
		if (lp == 0) return _URC_CONTINUE_UNWIND;
		if (actions & _UA_SEARCH_PHASE) return action ? _URC_HANDLER_FOUND : _URC_CONTINUE_UNWIND;
		_Unwind_SetGR(ctx, __builtin_eh_return_data_regno(0), (uintptr_t)exc);
		_Unwind_SetGR(ctx, __builtin_eh_return_data_regno(1), action);
		_Unwind_SetIP(ctx, start + lp);
		return _URC_INSTALL_CONTEXT;
	}
	abort(); // not covered: the call was not expected to unwind
}

void raise_exc(long x) {
	if (x == 0) return;
	struct _Unwind_Exception *e = calloc(1, sizeof *e);
	e->exception_class = 0x5445535400000000ULL;
	_Unwind_Reason_Code r = _Unwind_RaiseException(e);
	printf("raise failed: %d\n", r);
	exit(3);
}

long gen_outer(long);
long gen_try(long);

int main(void) {
	printf("normal %ld\n", gen_outer(-1));
	if (setjmp(env) == 0) {
		printf("returned %ld\n", gen_outer(1));
	} else {
		printf("unwound to main\n");
	}
	printf("try %ld\n", gen_try(0));
	printf("try %ld\n", gen_try(7));
	return 0;
}
`

func TestUnwinding(t *testing.T) {
	m := NewModule(Options{Personality: "__gcc_personality_v0"})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	resume := m.DeclareFunc("_Unwind_Resume", NewSignature(CCall, []Param{Scalar(Ptr)}, nil, false), Global, Default)
	force := m.DeclareFunc("force_unwind", NewSignature(CCall, []Param{Scalar(I64)}, nil, false), Global, Default)
	raise := m.DeclareFunc("raise_exc", NewSignature(CCall, []Param{Scalar(I64)}, nil, false), Global, Default)
	fmtCleanup := cstring(t, m, "fmt_cleanup", "cleanup %s %ld %g\n")
	inner := cstring(t, m, "s_inner", "inner")
	outer := cstring(t, m, "s_outer", "outer")
	sigR := NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false)

	// gen_inner(x): keeps values live across an invoke of force_unwind.
	genInner := m.DeclareFunc("gen_inner", sigR, Local, Default)
	{
		fb := m.NewFunction(genInner)
		x := fb.Params()[0]
		y := fb.Imul(x, fb.Iconst(I64, 100))
		f := fb.FcvtFromSint(F64, fb.Iadd(x, fb.Iconst(I64, 2)))
		normal, pad := fb.CreateBlock(), fb.CreateBlock()
		fb.Invoke(force, []Value{x}, normal, pad)
		fb.SwitchToBlock(normal)
		fb.Return(fb.Iadd(y, fb.FcvtToSint(I64, f)))
		fb.SwitchToBlock(pad)
		exc := fb.ExceptionPointer()
		fb.Call(printf, fb.SymbolAddr(fmtCleanup, 0), fb.SymbolAddr(inner, 0), y, f)
		fb.Call(resume, exc)
		fb.Unreachable()
		finish(t, fb)
	}
	// gen_outer(x) (C convention): two invokes sharing one landing pad,
	// with a variable updated between them.
	genOuter := m.DeclareFunc("gen_outer", NewSignature(CCall, []Param{Scalar(I64)}, []Type{I64}, false), Global, Default)
	{
		fb := m.NewFunction(genOuter)
		x := fb.Params()[0]
		state := fb.DeclareVar(I64)
		fb.Def(state, fb.Iconst(I64, 1))
		n1, n2, pad := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
		r1 := fb.Invoke(genInner, []Value{fb.Ineg(fb.Iconst(I64, 5))}, n1, pad)
		fb.SwitchToBlock(n1)
		fb.Def(state, fb.Iadd(fb.Use(state), r1[0]))
		r2 := fb.Invoke(genInner, []Value{x}, n2, pad)
		fb.SwitchToBlock(n2)
		fb.Return(fb.Iadd(fb.Use(state), r2[0]))
		fb.SwitchToBlock(pad)
		exc := fb.ExceptionPointer()
		fb.Call(printf, fb.SymbolAddr(fmtCleanup, 0), fb.SymbolAddr(outer, 0), fb.Use(state), fb.Fconst64(0.5))
		fb.Call(resume, exc)
		fb.Unreachable()
		finish(t, fb)
	}
	// gen_try(x): catch-all landing pad (catch_unwind) with a custom
	// personality; returns 1000 + x when an exception was caught.
	pers := m.DeclareFunc("test_personality", personalitySig, Global, Default)
	genTry := m.DeclareFunc("gen_try", NewSignature(CCall, []Param{Scalar(I64)}, []Type{I64}, false), Global, Default)
	{
		fb := m.NewFunction(genTry)
		fb.SetPersonality(pers)
		x := fb.Params()[0]
		normal, catch := fb.CreateBlock(), fb.CreateBlock()
		fb.SetCatchAll(catch)
		fb.Invoke(raise, []Value{x}, normal, catch)
		fb.SwitchToBlock(normal)
		fb.Return(x)
		fb.SwitchToBlock(catch)
		exc := fb.ExceptionPointer()
		ok := fb.Uextend(I64, fb.Icmp(IntNe, exc, fb.Iconst(Ptr, 0)))
		fb.Return(fb.Iadd(fb.Iadd(x, fb.Iconst(I64, 999)), ok))
		finish(t, fb)
	}
	p := newProgram(t)
	p.addModule(m)
	p.addC(unwindC)
	// gen_outer(-1): inner(-5) returns -500 + -3 = -503, state = -502;
	// inner(-1) returns -100 + 1 = -99: total -601.
	p.expect("normal -601\n"+
		"cleanup inner 100 3\n"+
		"cleanup outer -502 0.5\n"+
		"end of stack\n"+
		"unwound to main\n"+
		"try 0\n"+
		"try 1007\n", 0)
}

// TestUnwindDeadInvoke compiles invokes in blocks the optimizer proves
// dead, alone and next to a live invoke whose cleanup must still run.
func TestUnwindDeadInvoke(t *testing.T) {
	m := NewModule(Options{Personality: "__gcc_personality_v0"})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	resume := m.DeclareFunc("_Unwind_Resume", NewSignature(CCall, []Param{Scalar(Ptr)}, nil, false), Global, Default)
	force := m.DeclareFunc("force_unwind", NewSignature(CCall, []Param{Scalar(I64)}, nil, false), Global, Default)
	sigV := NewSignature(CCall, nil, nil, false)
	callee := m.DeclareFunc("noop", sigV, Local, Default)
	{
		fb := m.NewFunction(callee)
		fb.Return()
		finish(t, fb)
	}
	msg := cstring(t, m, "msg", "cleanup live\n")
	// deadInvoke builds: if 0 < 12 { return 3 } else { invoke noop() }.
	// The condition goes through an I8 variable, so the branch is only
	// folded late in the SSA pipeline.
	deadInvoke := func(fb *FunctionBuilder) {
		cont, dead, after, pad := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
		c := fb.DeclareVar(I8)
		fb.Def(c, fb.Icmp(IntULt, fb.Iconst(I64, 0), fb.Iconst(I64, 12)))
		fb.Brif(fb.Use(c), cont, dead)
		fb.SwitchToBlock(dead)
		fb.Invoke(callee, nil, after, pad)
		fb.SwitchToBlock(after)
		fb.Trap()
		fb.SwitchToBlock(pad)
		fb.Call(resume, fb.ExceptionPointer())
		fb.Trap()
		fb.SwitchToBlock(cont)
	}
	onlyDead := m.DeclareFunc("only_dead", NewSignature(CCall, nil, []Type{I32}, false), Global, Default)
	{
		fb := m.NewFunction(onlyDead)
		deadInvoke(fb)
		fb.Return(fb.Iconst(I32, 3))
		finish(t, fb)
	}
	mixed := m.DeclareFunc("gen_outer", NewSignature(CCall, []Param{Scalar(I64)}, []Type{I64}, false), Global, Default)
	{
		fb := m.NewFunction(mixed)
		deadInvoke(fb)
		normal, pad := fb.CreateBlock(), fb.CreateBlock()
		fb.Invoke(force, []Value{fb.Params()[0]}, normal, pad)
		fb.SwitchToBlock(normal)
		fb.Return(fb.Iconst(I64, 7))
		fb.SwitchToBlock(pad)
		e := fb.ExceptionPointer()
		fb.Call(printf, fb.SymbolAddr(msg, 0))
		fb.Call(resume, e)
		fb.Trap()
		finish(t, fb)
	}
	p := newProgram(t)
	p.addModule(m)
	p.addC(unwindC[:strings.Index(unwindC, "long gen_outer(long);")] + `
long gen_outer(long);
int only_dead(void);
int main(void) {
	printf("%d %ld\n", only_dead(), gen_outer(-1));
	if (setjmp(env) == 0) gen_outer(1);
	printf("unwound\n");
	return 0;
}
`)
	p.expect("3 7\ncleanup live\nend of stack\nunwound\n", 0)
}

// TestInvokeRegs unwinds through an assembly stub called with InvokeRegs
// (asm! with options(may_unwind)): the landing pad's cleanup runs, and on
// the normal path the stub's register output arrives.
func TestInvokeRegs(t *testing.T) {
	m := NewModule(Options{Personality: "__gcc_personality_v0"})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	resume := m.DeclareFunc("_Unwind_Resume", NewSignature(CCall, []Param{Scalar(Ptr)}, nil, false), Global, Default)
	stub := m.DeclareFunc("regs_force", NewSignature(CCall, nil, nil, false), Global, Hidden)
	m.AppendAsm("regs_force", `	.globl regs_force
	.hidden regs_force
	.type regs_force, @function
regs_force:
	.cfi_startproc
	push rbp
	.cfi_adjust_cfa_offset 8
	.cfi_rel_offset rbp, 0
	mov rdi, r12
	call force_unwind
	mov rax, 42
	pop rbp
	.cfi_adjust_cfa_offset -8
	.cfi_restore rbp
	ret
	.cfi_endproc
	.size regs_force, .-regs_force
`, false)
	msg := cstring(t, m, "msg", "cleanup regs\n")
	outer := m.DeclareFunc("gen_outer", NewSignature(CCall, []Param{Scalar(I64)}, []Type{I64}, false), Global, Default)
	{
		fb := m.NewFunction(outer)
		normal, pad := fb.CreateBlock(), fb.CreateBlock()
		res := fb.InvokeRegs(stub, []RegIn{{Reg: R12, Value: fb.Params()[0]}}, []RegOut{{Reg: RAX, Type: I64}}, normal, pad)
		fb.SwitchToBlock(normal)
		fb.Return(fb.Iadd(res[0], fb.Iconst(I64, 1)))
		fb.SwitchToBlock(pad)
		e := fb.ExceptionPointer()
		fb.Call(printf, fb.SymbolAddr(msg, 0))
		fb.Call(resume, e)
		fb.Trap()
		finish(t, fb)
	}
	p := newProgram(t)
	p.addModule(m)
	p.addC(unwindC[:strings.Index(unwindC, "long gen_outer(long);")] + `
long gen_outer(long);
int main(void) {
	printf("%ld\n", gen_outer(-1));
	if (setjmp(env) == 0) gen_outer(1);
	printf("unwound\n");
	return 0;
}
`)
	p.expect("43\ncleanup regs\nend of stack\nunwound\n", 0)
}
