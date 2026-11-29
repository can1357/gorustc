package backend

import (
	"fmt"
	"math/bits"
	"strings"
	"testing"
)

// asmTestC verifies asm stubs against C and checks callee-saved register
// preservation from a C caller written in assembly.
const asmTestC = `
#include <cpuid.h>
#include <stdio.h>
#include <stdint.h>
#include <unistd.h>

void c_cpuid(unsigned leaf) {
	unsigned a, b, c, d;
	__cpuid_count(leaf, 0, a, b, c, d);
	printf("cpuid %u: %08x %08x %08x %08x\n", leaf, a, b, c, d);
}
long c_getpid(void) { return getpid(); }

long saved_result;
long check_saved(long x);
__asm__(
	".text\n.globl check_saved\n"
	".type check_saved, @function\n"
	"check_saved:\n"
	"	push %rbx\n	push %rbp\n	push %r12\n	push %r13\n	push %r14\n	push %r15\n	sub $8, %rsp\n"
	"	movabs $0x1111111111111111, %rbx\n"
	"	movabs $0x2222222222222222, %rbp\n"
	"	movabs $0x3333333333333333, %r12\n"
	"	movabs $0x4444444444444444, %r13\n"
	"	movabs $0x5555555555555555, %r14\n"
	"	movabs $0x6666666666666666, %r15\n"
	"	call gen_clob_c\n"
	"	mov %rax, saved_result(%rip)\n"
	"	xor %eax, %eax\n"
	"	movabs $0x1111111111111111, %rcx\n	cmp %rcx, %rbx\n	je 1f\n	or $1, %eax\n1:\n"
	"	movabs $0x2222222222222222, %rcx\n	cmp %rcx, %rbp\n	je 1f\n	or $2, %eax\n1:\n"
	"	movabs $0x3333333333333333, %rcx\n	cmp %rcx, %r12\n	je 1f\n	or $4, %eax\n1:\n"
	"	movabs $0x4444444444444444, %rcx\n	cmp %rcx, %r13\n	je 1f\n	or $8, %eax\n1:\n"
	"	movabs $0x5555555555555555, %rcx\n	cmp %rcx, %r14\n	je 1f\n	or $16, %eax\n1:\n"
	"	movabs $0x6666666666666666, %rcx\n	cmp %rcx, %r15\n	je 1f\n	or $32, %eax\n1:\n"
	"	add $8, %rsp\n	pop %r15\n	pop %r14\n	pop %r13\n	pop %r12\n	pop %rbp\n	pop %rbx\n	ret\n");
`

// stub appends an Intel-syntax stub "name: body; ret" and declares it.
func stub(m *Module, name, body string) *Symbol {
	m.AppendAsm(name, fmt.Sprintf("\t.globl %[1]s\n\t.hidden %[1]s\n\t.type %[1]s, @function\n%[1]s:\n%[2]s\n\tret\n\t.size %[1]s, .-%[1]s\n", name, body), false)
	return m.DeclareFunc(name, voidCSig, Global, Hidden)
}

func TestInlineAsm(t *testing.T) {
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtCpuid := cstring(t, m, "fmt_cpuid", "cpuid %u: %08x %08x %08x %08x\n")
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	fmtG := cstring(t, m, "fmt_g", "%g\n")
	cCpuid := m.DeclareFunc("c_cpuid", NewSignature(CCall, []Param{Scalar(I32)}, nil, false), Global, Default)
	cGetpid := m.DeclareFunc("c_getpid", NewSignature(CCall, nil, []Type{I64}, false), Global, Default)
	checkSaved := m.DeclareFunc("check_saved", NewSignature(CCall, []Param{Scalar(I64)}, []Type{I64}, false), Global, Default)
	savedResult := m.DeclareData("saved_result", Global, Default)

	cpuidSaving := stub(m, "stub_cpuid", "\tmov rsi, rbx\n\tcpuid\n\txchg rsi, rbx")
	cpuidRBX := stub(m, "stub_cpuid_rbx", "\tcpuid")
	div := stub(m, "stub_div", "\tdiv r8")
	sys := stub(m, "stub_syscall", "\tsyscall")
	addsd := stub(m, "stub_addsd", "\taddsd xmm0, xmm1")
	paddq := stub(m, "stub_paddq", "\tpaddq xmm2, xmm3")
	lockNot := stub(m, "stub_lock_not", "\tlock not qword ptr [rdi]")
	special := stub(m, "stub_special", "\tmov rax, rbp\n\tadd rax, r14\n\tmovq rcx, xmm15\n\tadd rax, rcx\n\tlea r15, [rax + 1]")
	var clob strings.Builder
	for _, r := range []string{"rax", "rbx", "rcx", "rdx", "rsi", "rdi", "rbp", "r8", "r9", "r10", "r11", "r12", "r13", "r14", "r15"} {
		fmt.Fprintf(&clob, "\tmov %s, -1\n", r)
	}
	for i := range 16 {
		fmt.Fprintf(&clob, "\tpcmpeqd xmm%d, xmm%d\n", i, i)
	}
	clobber := stub(m, "stub_clobber", clob.String())
	clobberOuts := []RegOut{{RBX, InvalidType}, {RBP, InvalidType}, {R12, InvalidType}, {R13, InvalidType}, {R14, InvalidType}, {R15, InvalidType}, {XMM15, InvalidType}}
	// AT&T syntax.
	m.AppendAsm("stub_att", "\t.globl stub_att\n\t.hidden stub_att\nstub_att:\n\tleaq 7(%rdi,%rsi,2), %rax\n\tret\n", true)
	att := m.DeclareFunc("stub_att", voidCSig, Global, Hidden)
	// A global_asm function calling back into generated code.
	m.AppendAsm("global_asm.0", `	.globl ga_twice
	.hidden ga_twice
	.type ga_twice, @function
ga_twice:
	push rbx
	mov rbx, rdi
	call gen_callback
	add rax, rbx
	add rax, rax
	pop rbx
	ret
	.size ga_twice, .-ga_twice`, false)
	sigI := NewSignature(CCall, []Param{Scalar(I64)}, []Type{I64}, false)
	gaTwice := m.DeclareFunc("ga_twice", sigI, Global, Hidden)
	cb := m.DeclareFunc("gen_callback", sigI, Global, Hidden)
	{
		fb := m.NewFunction(cb)
		fb.Return(fb.Imul(fb.Params()[0], fb.Iconst(I64, 10)))
		finish(t, fb)
	}

	// Functions whose live values must survive the clobbering stub.
	live := func(fb *FunctionBuilder, x Value) Value {
		var vs []Value
		for i := range 14 {
			vs = append(vs, fb.Iadd(fb.Imul(x, fb.Iconst(I64, int64(i+2))), fb.Iconst(I64, int64(i))))
		}
		fv := fb.FcvtFromSint(F64, x)
		fb.CallRegs(clobber, nil, clobberOuts)
		// Zeroing memory uses X15, which the stub set to all ones.
		s := fb.CreateStackSlot(64, 16)
		fb.Memset(fb.StackAddr(s, 0), fb.Iconst(I8, 0), 64)
		acc := fb.Iadd(fb.Load(I64, fb.StackAddr(s, 0), 8), fb.Load(I64, fb.StackAddr(s, 0), 56))
		for _, v := range vs {
			acc = fb.Iadd(acc, v)
		}
		return fb.Iadd(acc, fb.FcvtToSint(I64, fb.Fmul(fv, fb.Fconst64(0.5))))
	}
	liveRef := func(x int64) int64 {
		var acc int64
		for i := range 14 {
			acc += x*int64(i+2) + int64(i)
		}
		return acc + x/2
	}
	clobR := m.DeclareFunc("gen_clob_r", NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false), Local, Default)
	{
		fb := m.NewFunction(clobR)
		fb.Return(live(fb, fb.Params()[0]))
		finish(t, fb)
	}
	clobC := m.DeclareFunc("gen_clob_c", sigI, Global, Default)
	{
		fb := m.NewFunction(clobC)
		fb.Return(live(fb, fb.Params()[0]))
		finish(t, fb)
	}

	write := func(fb *FunctionBuilder, v Value) { fb.Call(printf, fb.SymbolAddr(fmtD, 0), v) }
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	var want strings.Builder
	for _, leaf := range []int64{0, 1} {
		r := fb.CallRegs(cpuidSaving, []RegIn{{RAX, fb.Iconst(I32, leaf)}, {RCX, fb.Iconst(I32, 0)}},
			[]RegOut{{RAX, I32}, {RSI, I32}, {RCX, I32}, {RDX, I32}})
		if leaf == 1 {
			// The APIC id (ebx[31:24]) differs between CPUs; mask it.
			r[1] = fb.Band(r[1], fb.Iconst(I32, 0x00ffffff))
		}
		fb.Call(printf, fb.SymbolAddr(fmtCpuid, 0), fb.Iconst(I32, leaf), r[0], r[1], r[2], r[3])
		r2 := fb.CallRegs(cpuidRBX, []RegIn{{RAX, fb.Iconst(I32, leaf)}, {RCX, fb.Iconst(I32, 0)}},
			[]RegOut{{RAX, I32}, {RBX, I32}, {RCX, I32}, {RDX, I32}})
		if leaf == 1 {
			r2[1] = fb.Band(r2[1], fb.Iconst(I32, 0x00ffffff))
		}
		fb.Call(printf, fb.SymbolAddr(fmtCpuid, 0), fb.Iconst(I32, leaf), r2[0], r2[1], r2[2], r2[3])
	}
	// div: (hi:lo) / d with values loaded at run time.
	vals := m.DeclareData("divvals", Local, Default)
	hi, lo, d := uint64(0x1234), uint64(0x56789abcdef01234), uint64(0xfedcba987)
	var vb []byte
	for _, v := range []uint64{hi, lo, d} {
		for k := range 8 {
			vb = append(vb, byte(v>>(8*k)))
		}
	}
	m.DefineData(vals, DataDef{Bytes: vb, Align: 8, Writable: true})
	va := fb.SymbolAddr(vals, 0)
	q := fb.CallRegs(div, []RegIn{{RDX, fb.Load(I64, va, 0)}, {RAX, fb.Load(I64, va, 8)}, {R8, fb.Load(I64, va, 16)}},
		[]RegOut{{RAX, I64}, {RDX, I64}})
	write(fb, q[0])
	write(fb, q[1])
	wq, wr := bits.Div64(hi, lo, d)
	// syscall write(1, msg, len) and getpid.
	msg := cstring(t, m, "sysmsg", "via syscall\n")
	fflush := m.DeclareFunc("fflush", NewSignature(CCall, []Param{Scalar(Ptr)}, []Type{I32}, false), Global, Default)
	fb.Call(fflush, fb.Iconst(Ptr, 0)) // the raw write bypasses stdio buffering
	n := fb.CallRegs(sys, []RegIn{{RAX, fb.Iconst(I64, 1)}, {RDI, fb.Iconst(I64, 1)}, {RSI, fb.SymbolAddr(msg, 0)}, {RDX, fb.Iconst(I64, 12)}},
		[]RegOut{{RAX, I64}, {RCX, InvalidType}, {R11, InvalidType}})
	write(fb, n[0])
	pid := fb.CallRegs(sys, []RegIn{{RAX, fb.Iconst(I64, 39)}}, []RegOut{{RAX, I64}, {RCX, InvalidType}, {R11, InvalidType}})
	write(fb, fb.Isub(pid[0], fb.Call(cGetpid)[0]))
	// XMM operands, floats and integer payloads.
	s := fb.CallRegs(addsd, []RegIn{{XMM0, fb.Fconst64(1.25)}, {XMM1, fb.Fconst64(2.5)}}, []RegOut{{XMM0, F64}})
	fb.Call(printf, fb.SymbolAddr(fmtG, 0), s[0])
	pq := fb.CallRegs(paddq, []RegIn{{XMM2, fb.Load(I64, va, 0)}, {XMM3, fb.Load(I64, va, 16)}}, []RegOut{{XMM2, I64}})
	write(fb, pq[0])
	// lock not on memory.
	cell := fb.CreateStackSlot(8, 8)
	fb.Store(fb.Iconst(I64, 0x0f0f), fb.StackAddr(cell, 0), 0)
	fb.CallRegs(lockNot, []RegIn{{RDI, fb.StackAddr(cell, 0)}}, nil)
	write(fb, fb.Load(I64, fb.StackAddr(cell, 0), 0))
	// rbp, r14, xmm15 inputs and an r15 output (through an adapter).
	sp := fb.CallRegs(special, []RegIn{{RBP, fb.Iconst(I64, 1000)}, {R14, fb.Iconst(I64, 200)}, {XMM15, fb.Iconst(I64, 30)}},
		[]RegOut{{R15, I64}, {RAX, InvalidType}, {RCX, InvalidType}})
	write(fb, sp[0])
	write(fb, fb.CallRegs(att, []RegIn{{RDI, fb.Iconst(I64, 100)}, {RSI, fb.Iconst(I64, 5)}}, []RegOut{{RAX, I64}})[0])
	write(fb, fb.Call(gaTwice, fb.Iconst(I64, 4))[0])
	write(fb, fb.Call(clobR, fb.Iconst(I64, 9))[0])
	write(fb, fb.Call(checkSaved, fb.Iconst(I64, 11))[0])
	write(fb, fb.Load(I64, fb.SymbolAddr(savedResult, 0), 0))
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)

	// cpuid lines: computed by the C helper first.
	p := newProgram(t)
	p.addModule(m)
	p.addC(asmTestC)
	// Reference cpuid output from C.
	ref := newProgram(t)
	ref.addC(asmTestC[:strings.Index(asmTestC, "long saved_result")] + `
int main(void) {
	unsigned a, b, c, d;
	for (unsigned leaf = 0; leaf < 2; leaf++) {
		__cpuid_count(leaf, 0, a, b, c, d);
		if (leaf == 1) b &= 0x00ffffff;
		for (int k = 0; k < 2; k++) printf("cpuid %u: %08x %08x %08x %08x\n", leaf, a, b, c, d);
	}
	return 0;
}`)
	cpuidOut, _ := ref.run()
	want.WriteString(cpuidOut)
	fmt.Fprintf(&want, "%d\n%d\n", int64(wq), int64(wr))
	want.WriteString("via syscall\n12\n0\n3.75\n")
	fmt.Fprintf(&want, "%d\n", int64(hi+d))
	fmt.Fprintf(&want, "%d\n", ^int64(0x0f0f))
	want.WriteString("1231\n117\n88\n")
	fmt.Fprintf(&want, "%d\n0\n%d\n", liveRef(9), liveRef(11))
	_ = cCpuid
	p.expect(want.String(), 0)
}

// TestSavedRegsCFI unwinds through a C-convention function that uses RBX,
// R12 and R13 internally and checks the caller's values the unwinder
// recovers from the generated CFI.
func TestSavedRegsCFI(t *testing.T) {
	m := NewModule(Options{})
	force := m.DeclareFunc("force_unwind", NewSignature(CCall, []Param{Scalar(I64)}, nil, false), Global, Default)
	g := m.DeclareFunc("gen_middle", NewSignature(CCall, []Param{Scalar(I64)}, []Type{I64}, false), Global, Default)
	{
		fb := m.NewFunction(g)
		x := fb.Params()[0]
		var vs []Value
		for i := range 12 { // occupy every allocatable register
			vs = append(vs, fb.Imul(x, fb.Iconst(I64, int64(i+3))))
		}
		acc := fb.Iconst(I64, 0)
		for i, v := range vs {
			acc = fb.Bxor(acc, fb.Iadd(v, vs[(i+5)%len(vs)]))
		}
		fb.Call(force, acc)
		fb.Return(acc)
		finish(t, fb)
	}
	p := newProgram(t)
	p.addModule(m)
	p.addC(`
#include <setjmp.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <unwind.h>
static jmp_buf env;
void c_caller(void);
static _Unwind_Reason_Code stop_fn(int version, _Unwind_Action actions, _Unwind_Exception_Class cls,
		struct _Unwind_Exception *exc, struct _Unwind_Context *ctx, void *arg) {
	if (_Unwind_GetRegionStart(ctx) == (uintptr_t)c_caller) {
		printf("%lx %lx %lx\n", (long)_Unwind_GetGR(ctx, 3), (long)_Unwind_GetGR(ctx, 12), (long)_Unwind_GetGR(ctx, 13));
		longjmp(env, 1);
	}
	if (actions & _UA_END_OF_STACK) { printf("end of stack\n"); longjmp(env, 1); }
	return _URC_NO_REASON;
}
void force_unwind(long x) {
	struct _Unwind_Exception *e = calloc(1, sizeof *e);
	e->exception_class = 1;
	_Unwind_ForcedUnwind(e, stop_fn, 0);
}
__asm__(
	".text\n.globl c_caller\n.type c_caller, @function\nc_caller:\n"
	".cfi_startproc\n"
	"	push %rbx\n.cfi_adjust_cfa_offset 8\n.cfi_rel_offset %rbx, 0\n"
	"	push %r12\n.cfi_adjust_cfa_offset 8\n.cfi_rel_offset %r12, 0\n"
	"	push %r13\n.cfi_adjust_cfa_offset 8\n.cfi_rel_offset %r13, 0\n"
	"	mov $0x1111, %ebx\n	mov $0x2222, %r12d\n	mov $0x3333, %r13d\n	mov $5, %edi\n"
	"	call gen_middle\n"
	"	pop %r13\n	pop %r12\n	pop %rbx\n	ret\n"
	".cfi_endproc\n.size c_caller, .-c_caller\n");
int main(void) {
	if (setjmp(env) == 0) c_caller();
	return 0;
}
`)
	p.expect("1111 2222 3333\n", 0)
}
