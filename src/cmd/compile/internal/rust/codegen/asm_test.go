package codegen

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// asmTmpl parses an asm! template string into pieces: `{N}` and `{N:m}`
// are placeholders, `{{` and `}}` literal braces.
func asmTmpl(s string) []hir.InlineAsmTemplatePiece {
	var out []hir.InlineAsmTemplatePiece
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			out = append(out, hir.InlineAsmTemplatePiece{String: lit.String()})
			lit.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		switch {
		case strings.HasPrefix(s[i:], "{{"), strings.HasPrefix(s[i:], "}}"):
			lit.WriteByte(s[i])
			i++
		case s[i] == '{':
			j := strings.IndexByte(s[i:], '}') + i
			spec := s[i+1 : j]
			var mod rune
			if k := strings.IndexByte(spec, ':'); k >= 0 {
				mod = rune(spec[k+1])
				spec = spec[:k]
			}
			n, err := strconv.Atoi(spec)
			if err != nil {
				panic("asmTmpl: bad placeholder in " + s)
			}
			flush()
			out = append(out, hir.InlineAsmTemplatePiece{IsPlaceholder: true, OperandIdx: n, Modifier: mod})
			i = j
		default:
			lit.WriteByte(s[i])
		}
	}
	flush()
	return out
}

// asmRegSpec returns a register class (reg, reg_abcd, reg_byte, xmm_reg)
// or an explicit register.
func asmRegSpec(name string) hir.InlineAsmRegOrRegClass {
	switch name {
	case "reg", "reg_abcd", "reg_byte", "xmm_reg":
		return hir.InlineAsmRegOrRegClass{IsClass: true, Name: name}
	}
	return hir.InlineAsmRegOrRegClass{Name: name}
}

func asmIn(reg string, v mir.Operand) mir.InlineAsmOperand {
	return mir.InlineAsmOperand{Kind: mir.AsmOpIn, Reg: asmRegSpec(reg), Value: v}
}

func asmOut(reg string, late bool, p mir.Place) mir.InlineAsmOperand {
	return mir.InlineAsmOperand{Kind: mir.AsmOpOut, Reg: asmRegSpec(reg), Late: late, Place: p, HasPlace: true}
}

func asmClobber(reg string, late bool) mir.InlineAsmOperand {
	return mir.InlineAsmOperand{Kind: mir.AsmOpOut, Reg: asmRegSpec(reg), Late: late}
}

func asmInOut(reg string, late bool, v mir.Operand, p mir.Place) mir.InlineAsmOperand {
	return mir.InlineAsmOperand{Kind: mir.AsmOpInOut, Reg: asmRegSpec(reg), Late: late, Value: v, Place: p, HasPlace: true}
}

func asmConst(c mir.Operand) mir.InlineAsmOperand {
	return mir.InlineAsmOperand{Kind: mir.AsmOpConst, Const: c.Const}
}

func (w *world) asmSymFn(d base.DefId) mir.InlineAsmOperand {
	return mir.InlineAsmOperand{Kind: mir.AsmOpSymFn, Const: w.fnOp(d).Const}
}

func asmSymStatic(d base.DefId) mir.InlineAsmOperand {
	return mir.InlineAsmOperand{Kind: mir.AsmOpSymStatic, Def: d}
}

// asmClobberAbiC returns the late clobbers lowering adds for
// clobber_abi("C") (rustc X86_64SysV clobbered registers), minus those used
// as outputs.
func asmClobberAbiC(usedOutputs ...string) []mir.InlineAsmOperand {
	used := map[string]bool{}
	for _, u := range usedOutputs {
		used[u] = true
	}
	var regs []string
	regs = append(regs, "ax", "cx", "dx", "si", "di", "r8", "r9", "r10", "r11")
	for i := range 16 {
		regs = append(regs, fmt.Sprintf("xmm%d", i))
	}
	for i := 16; i < 32; i++ {
		regs = append(regs, fmt.Sprintf("zmm%d", i))
	}
	for _, p := range []string{"k", "mm", "st", "tmm"} {
		for i := range 8 {
			regs = append(regs, fmt.Sprintf("%s%d", p, i))
		}
	}
	var out []mir.InlineAsmOperand
	for _, r := range regs {
		if !used[r] {
			out = append(out, asmClobber(r, true))
		}
	}
	return out
}

// asm terminates bb with an asm! block falling through to target
// (mir.NoBlock for a diverging block).
func (b *bodyB) asm(bb mir.BasicBlock, tmpl string, opts hir.InlineAsmOptions, target mir.BasicBlock, ops ...mir.InlineAsmOperand) {
	var targets []mir.BasicBlock
	if target != mir.NoBlock {
		targets = []mir.BasicBlock{target}
	}
	b.term(bb, &mir.InlineAsm{AsmMacro: mir.AsmMacroAsm, Template: asmTmpl(tmpl), Operands: ops, Options: opts,
		Targets: targets, Unwind: mir.UnwindActionUnreachable})
}

// asmCastI32 returns `x as i32`.
func asmCastI32(x mir.Operand) mir.Rvalue {
	return &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: x, Ty: ty.Types.I32}
}

// TestAsmCpuid: the std cpuid asm (rbx saved through a reg operand).
func TestAsmCpuid(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	u32 := ty.Types.U32
	main := w.cMain()
	{
		b := w.body(ty.Types.I32)
		bb0 := b.bb()
		ebx, eax, ecx, edx := b.tmp(u32), b.tmp(u32), b.tmp(u32), b.tmp(u32)
		bb1, zero, pos := b.bb(), b.bb(), b.bb()
		b.asm(bb0, "mov {0:r}, rbx\ncpuid\nxchg {0:r}, rbx", hir.AsmNostack|hir.AsmPreservesFlags, bb1,
			asmOut("reg", false, pl(ebx)),
			asmInOut("eax", false, ci(u32, 0), pl(eax)),
			asmInOut("ecx", false, ci(u32, 0), pl(ecx)),
			asmOut("edx", false, pl(edx)))
		b.term(bb1, &mir.SwitchInt{Discr: cp(eax), Targets: mir.NewSwitchTargets(u128s(0), []mir.BasicBlock{zero}, pos)})
		end := b.bb()
		pz := b.printer(printf, zero)
		pz.printf("zero\n")
		b.gotoBB(pz.cur, end)
		pp := b.printer(printf, pos)
		pp.printf("max>0\n")
		b.gotoBB(pp.cur, end)
		pe := b.printer(printf, end)
		pe.printf("%08x %08x %08x\n", cp(ebx), cp(edx), cp(ecx))
		b.assign(pe.cur, pl(0), use_(ci(ty.Types.I32, 0)))
		b.ret(pe.cur)
		w.define(main, b.finish(main))
	}
	got, code := w.run()
	lines := strings.Split(got, "\n")
	if code != 0 || len(lines) != 3 || lines[0] != "max>0" {
		t.Fatalf("got exit %d, stdout:\n%s", code, got)
	}
	cpuinfo, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return
	}
	m := regexp.MustCompile(`(?m)^vendor_id\s*:\s*(\S{12})$`).FindSubmatch(cpuinfo)
	if m == nil {
		return
	}
	v := m[1]
	want := fmt.Sprintf("%08x %08x %08x", binary.LittleEndian.Uint32(v[0:]), binary.LittleEndian.Uint32(v[4:]), binary.LittleEndian.Uint32(v[8:]))
	if lines[1] != want {
		t.Fatalf("vendor words %q, want %q (%s)", lines[1], want, v)
	}
}

// TestAsmSyscall: write(1, msg, len) through `syscall` with rcx/r11
// clobbers.
func TestAsmSyscall(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	i64 := ty.Types.I64
	msg := "hello from syscall\n"
	main := w.cMain()
	{
		b := w.body(ty.Types.I32)
		bb0 := b.bb()
		ret := b.tmp(i64)
		bb1 := b.bb()
		b.asm(bb0, "syscall", hir.AsmNostack, bb1,
			asmInOut("rax", true, ci(i64, 1), pl(ret)),
			asmIn("rdi", ci(i64, 1)),
			asmIn("rsi", w.cstr(msg)),
			asmIn("rdx", ci(i64, int64(len(msg)))),
			asmClobber("rcx", true),
			asmClobber("r11", true))
		p := b.printer(printf, bb1)
		p.printf("ret=%ld\n", cp(ret))
		b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
		b.ret(p.cur)
		w.define(main, b.finish(main))
	}
	w.expect(msg+"ret=19\n", 0)
}

// TestAsmDiv: `div {0}` with inlateout rax/rdx, and explicit r14/r15
// operands (backend adapter registers).
func TestAsmDiv(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	u64 := ty.Types.U64
	hi, lo, d := uint64(0x1234), uint64(0x56789abcdef01234), uint64(0xfedcba987)
	q, r := bits.Div64(hi, lo, d)
	main := w.cMain()
	{
		b := w.body(ty.Types.I32)
		bb0 := b.bb()
		qq, rr, s := b.tmp(u64), b.tmp(u64), b.tmp(u64)
		bb1, bb2 := b.bb(), b.bb()
		b.asm(bb0, "div {0}", hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb1,
			asmIn("reg", ci(u64, int64(d))),
			asmInOut("rax", true, ci(u64, int64(lo)), pl(qq)),
			asmInOut("rdx", true, ci(u64, int64(hi)), pl(rr)))
		b.asm(bb1, "lea {0}, [r14 + r15*2]\nmov r12, -1", 0, bb2,
			asmOut("reg", false, pl(s)),
			asmIn("r14", ci(u64, 5)),
			asmIn("r15", ci(u64, 6)),
			asmClobber("r12", false))
		p := b.printer(printf, bb2)
		p.printf("%lx %lx %ld\n", cp(qq), cp(rr), cp(s))
		b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
		b.ret(p.cur)
		w.define(main, b.finish(main))
	}
	w.expect(fmt.Sprintf("%x %x 17\n", q, r), 0)
}

// TestAsmAttSyntax: att_syntax blocks (pushfq/popq, leaq, $const).
func TestAsmAttSyntax(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	u64, i64 := ty.Types.U64, ty.Types.I64
	main := w.cMain()
	{
		b := w.body(ty.Types.I32)
		bb0 := b.bb()
		r, f, f2, x := b.tmp(u64), b.tmp(u64), b.tmp(u64), b.tmp(i64)
		bb1, bb2, bb3 := b.bb(), b.bb(), b.bb()
		b.asm(bb0, "leaq 7({1},{2},2), {0}", hir.AsmAttSyntax|hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb1,
			asmOut("reg", false, pl(r)), asmIn("reg", ci(u64, 100)), asmIn("reg", ci(u64, 20)))
		b.asm(bb1, "pushfq\npopq {0}", hir.AsmAttSyntax|hir.AsmNomem|hir.AsmPreservesFlags, bb2,
			asmOut("reg", false, pl(f)))
		b.asm(bb2, "movq ${1}, {0}", hir.AsmAttSyntax|hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb3,
			asmOut("reg", true, pl(x)), asmConst(ci(i64, -7)))
		b.assign(bb3, pl(f2), binop(mir.BinBitAnd, cp(f), ci(u64, 2)))
		p := b.printer(printf, bb3)
		p.printf("%ld %ld %ld\n", cp(r), cp(f2), cp(x))
		b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
		b.ret(p.cur)
		w.define(main, b.finish(main))
	}
	w.expect("147 2 -7\n", 0)
}

// TestAsmRegByte: reg_byte setc output, reg modifiers e/x/l and the
// reg_abcd h modifier.
func TestAsmRegByte(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	u8, u32, u64, i32 := ty.Types.U8, ty.Types.U32, ty.Types.U64, ty.Types.I32
	main := w.cMain()
	{
		b := w.body(i32)
		bb0 := b.bb()
		c1, c2, y, h := b.tmp(u8), b.tmp(u8), b.tmp(u32), b.tmp(u64)
		w1, w2, wx := b.tmp(i32), b.tmp(i32), b.tmp(u32)
		bb1, bb2, bb3, bb4 := b.bb(), b.bb(), b.bb(), b.bb()
		bt := "bt {1}, {2}\nsetc {0}"
		b.asm(bb0, bt, hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb1,
			asmOut("reg_byte", false, pl(c1)), asmIn("reg", ci(u64, 0b1010)), asmIn("reg", ci(u64, 1)))
		b.asm(bb1, bt, hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb2,
			asmOut("reg_byte", false, pl(c2)), asmIn("reg", ci(u64, 0b1010)), asmIn("reg", ci(u64, 2)))
		b.asm(bb2, "mov {0:e}, {1:e}\nmov {0:x}, {2:x}\nmov {0:l}, {2:l}", hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb3,
			asmOut("reg", false, pl(y)), asmIn("reg", ci(u32, int64(0xdeadbeef))), asmIn("reg", ci(u32, 0x1234)))
		b.asm(bb3, "mov {0:h}, 0x22", hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb4,
			asmInOut("reg_abcd", false, ci(u64, 0x1100), pl(h)))
		b.assign(bb4, pl(w1), asmCastI32(cp(c1)))
		b.assign(bb4, pl(w2), asmCastI32(cp(c2)))
		b.assign(bb4, pl(wx), use_(cp(y)))
		p := b.printer(printf, bb4)
		p.printf("%d %d %x %lx\n", cp(w1), cp(w2), cp(wx), cp(h))
		b.assign(p.cur, pl(0), use_(ci(i32, 0)))
		b.ret(p.cur)
		w.define(main, b.finish(main))
	}
	w.expect("1 0 dead1234 2200\n", 0)
}

// TestAsmXmm: xmm_reg inputs/outputs (addsd, movq from a GPR) and an
// explicit xmm register.
func TestAsmXmm(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	f64, u64 := ty.Types.F64, ty.Types.U64
	main := w.cMain()
	{
		b := w.body(ty.Types.I32)
		bb0 := b.bb()
		s, f, sq := b.tmp(f64), b.tmp(f64), b.tmp(f64)
		bb1, bb2, bb3 := b.bb(), b.bb(), b.bb()
		b.asm(bb0, "addsd {0}, {1}", hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb1,
			asmInOut("xmm_reg", false, cf64(1.5), pl(s)), asmIn("xmm_reg", cf64(2.25)))
		b.asm(bb1, "movq {0}, {1}", hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb2,
			asmOut("xmm_reg", true, pl(f)), asmIn("reg", ci(u64, int64(math.Float64bits(-0.5)))))
		b.asm(bb2, "mulsd xmm1, xmm1", hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb3,
			asmInOut("xmm1", true, cf64(3), pl(sq)))
		p := b.printer(printf, bb3)
		p.printf("%g %g %g\n", cp(s), cp(f), cp(sq))
		b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
		b.ret(p.cur)
		w.define(main, b.finish(main))
	}
	w.expect("3.75 -0.5 9\n", 0)
}

// asmI64Alloc returns an 8-byte allocation holding v.
func asmI64Alloc(v int64) *mir.Allocation {
	var buf [8]byte
	binary.LittleEndian.PutUint64(buf[:], uint64(v))
	return mir.AllocationFromBytes(buf[:], 8, ty.Immut)
}

// TestAsmConstSym: const operands and sym operands (a function called
// from the asm with clobber_abi("C"), a static addressed rip-relatively).
func TestAsmConstSym(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	i32, i64, u64 := ty.Types.I32, ty.Types.I64, ty.Types.U64
	st := w.static("ASM_ST", i64, false, asmI64Alloc(1234))
	callee := w.fnDecl("asm_callee", ty.AbiC, i64)
	{
		b := w.body(i64)
		bb := b.bb()
		b.assign(bb, pl(0), use_(ci(i64, 77)))
		b.ret(bb)
		w.define(callee, b.finish(callee))
	}
	main := w.cMain()
	{
		b := w.body(i32)
		bb0 := b.bb()
		x, y, r, p := b.tmp(u64), b.tmp(i32), b.tmp(i64), b.tmp(ty.NewImmPtr(i64))
		bb1, bb2, bb3, bb4 := b.bb(), b.bb(), b.bb(), b.bb()
		b.asm(bb0, "mov {0}, {1}", hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb1,
			asmOut("reg", true, pl(x)), asmConst(ci(u64, 42)))
		b.asm(bb1, "mov {0:e}, {1}", hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb2,
			asmOut("reg", true, pl(y)), asmConst(ci(i32, -5)))
		callOps := append([]mir.InlineAsmOperand{w.asmSymFn(callee), asmOut("rax", true, pl(r))}, asmClobberAbiC("ax")...)
		b.asm(bb2, "call {0}", 0, bb3, callOps...)
		b.asm(bb3, "lea {0}, [rip + {1}]", hir.AsmPure|hir.AsmNomem|hir.AsmNostack, bb4,
			asmOut("reg", false, pl(p)), asmSymStatic(st))
		pr := b.printer(printf, bb4)
		pr.printf("%ld %d %ld %ld\n", cp(x), cp(y), cp(r), cp(p, deref))
		b.assign(pr.cur, pl(0), use_(ci(i32, 0)))
		b.ret(pr.cur)
		w.define(main, b.finish(main))
	}
	w.expect("42 -5 77 1234\n", 0)
}

// TestAsmClobberAbiPressure: clobber_abi("C") with several inputs and late
// outputs; inputs must land in clobbered registers and early outputs in
// callee-saved ones.
func TestAsmClobberAbiPressure(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	i64 := ty.Types.I64
	main := w.cMain()
	{
		b := w.body(ty.Types.I32)
		bb0 := b.bb()
		e, l := b.tmp(i64), b.tmp(i64)
		bb1 := b.bb()
		ops := []mir.InlineAsmOperand{
			asmOut("reg", false, pl(e)),
			asmIn("reg", ci(i64, 1)), asmIn("reg", ci(i64, 10)), asmIn("reg", ci(i64, 100)), asmIn("reg", ci(i64, 1000)),
			asmOut("reg", true, pl(l)),
		}
		ops = append(ops, asmClobberAbiC()...)
		b.asm(bb0, "lea {0}, [{1} + {2}]\nlea {5}, [{3} + {4}]\nadd {5}, {0}", 0, bb1, ops...)
		p := b.printer(printf, bb1)
		p.printf("%ld %ld\n", cp(e), cp(l))
		b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
		b.ret(p.cur)
		w.define(main, b.finish(main))
	}
	w.expect("11 1111\n", 0)
}

// TestAsmNoreturn: a raw block, then exit_group(42) from a noreturn block.
func TestAsmNoreturn(t *testing.T) {
	w := newWorld(t)
	i64 := ty.Types.I64
	main := w.cMain()
	{
		b := w.body(ty.Types.I32)
		bb0, bb1 := b.bb(), b.bb()
		// A raw template is used verbatim: braces are not placeholders.
		b.term(bb0, &mir.InlineAsm{AsmMacro: mir.AsmMacroAsm, Template: []hir.InlineAsmTemplatePiece{{String: "nop # {raw}"}},
			Options: hir.AsmRaw | hir.AsmNostack, Targets: []mir.BasicBlock{bb1}, Unwind: mir.UnwindActionUnreachable})
		b.asm(bb1, "syscall", hir.AsmNoreturn|hir.AsmNostack, mir.NoBlock,
			asmIn("rax", ci(i64, 231)), asmIn("edi", ci(ty.Types.I32, 42)))
		w.define(main, b.finish(main))
	}
	w.expect("", 42)
}

// TestAsmNaked: naked functions in Intel and AT&T syntax with a const
// operand, called from Rust.
func TestAsmNaked(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	i64 := ty.Types.I64
	naked := func(name, tmpl string, opts hir.InlineAsmOptions, ops ...mir.InlineAsmOperand) base.DefId {
		d := w.fnDecl(name, ty.AbiC, i64, i64, i64)
		w.setAttrs(d, &middle.CodegenFnAttrs{Flags: middle.AttrNaked})
		b := w.body(i64, i64, i64)
		bb := b.bb()
		b.term(bb, &mir.InlineAsm{AsmMacro: mir.AsmMacroNakedAsm, Template: asmTmpl(tmpl), Operands: ops,
			Options: opts | hir.AsmNoreturn, Unwind: mir.UnwindActionUnreachable})
		w.define(d, b.finish(d))
		return d
	}
	add := naked("naked_add", "lea rax, [rdi + rsi + {0}]\nret", 0, asmConst(ci(i64, 1000)))
	sub := naked("naked_sub", "movq %rdi, %rax\nsubq %rsi, %rax\nret", hir.AsmAttSyntax)
	main := w.cMain()
	{
		b := w.body(ty.Types.I32)
		bb0 := b.bb()
		r1, r2 := b.tmp(i64), b.tmp(i64)
		bb1, bb2 := b.bb(), b.bb()
		b.call(bb0, w.fnOp(add), pl(r1), bb1, ci(i64, 1), ci(i64, 2))
		b.call(bb1, w.fnOp(sub), pl(r2), bb2, ci(i64, 10), ci(i64, 3))
		p := b.printer(printf, bb2)
		p.printf("%ld %ld\n", cp(r1), cp(r2))
		b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
		b.ret(p.cur)
		w.define(main, b.finish(main))
	}
	w.expect("1003 7\n", 0)
}

// TestAsmGlobalAsm: a global_asm! item defining two functions, with a
// const, a sym static and a sym fn operand, called from Rust.
func TestAsmGlobalAsm(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	i32, i64 := ty.Types.I32, ty.Types.I64
	st := w.static("ASM_GST", i64, false, asmI64Alloc(100))
	triple := w.fnDecl("asm_triple", ty.AbiC, i64, i64)
	{
		b := w.body(i64, i64)
		bb := b.bb()
		b.assign(bb, pl(0), binop(mir.BinMul, cp(b.arg(0)), ci(i64, 3)))
		b.ret(bb)
		w.define(triple, b.finish(triple))
	}

	// global_asm!(TEMPLATE, const 5, sym ASM_GST, sym asm_triple)
	ga := w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ty.DPGlobalAsm}, middle.DefData{Kind: base.DefGlobalAsm})
	cdef := w.tcx.CreateDef(ga, ty.DefPathData{Kind: ty.DPAnonConst}, middle.DefData{Kind: base.DefInlineConst})
	cblk := &hir.ConstBlock{HirId: hir.HirId{Owner: ga, Local: 1}, DefId: cdef}
	symExpr := &hir.Expr{HirId: hir.HirId{Owner: ga, Local: 2}, Kind: &hir.ExprPath{}}
	item := &hir.Item{OwnerId: ga, Kind: &hir.ItemGlobalAsm{Asm: &hir.InlineAsm{
		AsmMacro: hir.AsmMacroGlobalAsm,
		Template: asmTmpl("\t.globl ga_add\n\t.type ga_add, @function\nga_add:\n\tlea rax, [rdi + {0}]\n" +
			"\tadd rax, qword ptr [rip + {1}]\n\tret\n\t.size ga_add, .-ga_add\n" +
			"\t.globl ga_tail\n\t.type ga_tail, @function\nga_tail:\n\tjmp {2:c}\n\t.size ga_tail, .-ga_tail\n"),
		Operands: []hir.AsmOperandSpan{
			{Op: &hir.AsmConst{AnonConst: cblk}},
			{Op: &hir.AsmSymStatic{DefId: st}},
			{Op: &hir.AsmSymFn{Expr: symExpr}},
		},
	}}}
	tr := ty.NewTypeckResults(ga)
	tr.NodeTypes().Insert(cblk.HirId, i32)
	tr.NodeTypes().Insert(symExpr.HirId, w.tcx.TypeOf(triple))
	tr.Freeze()
	middle.HirOwnerQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, d base.DefId) *hir.OwnerInfo {
		if d != ga {
			// Other owners have no source HIR: DefSpan falls back to
			// the recorded span.
			return &hir.OwnerInfo{Nodes: hir.NewSyntheticOwner(d)}
		}
		return &hir.OwnerInfo{Nodes: hir.NewOwnerNodes(ga, []hir.ParentedNode{{Parent: hir.InvalidLocalId, Node: item}},
			nil, map[base.DefId]hir.ItemLocalId{ga: 0, cdef: 1})}
	})
	middle.TypeckRootQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, d base.DefId) *ty.TypeckResults {
		if d != ga {
			base.Bugf("test: no typeck results for %v", d)
		}
		return tr
	})
	middle.EvalToConstValueRawQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, k mir.GlobalIdInEnv) mir.EvalToConstValueResult {
		if k.Id.Instance.DefId() != cdef {
			base.Bugf("test: no const value for %v", k.Id.Instance)
		}
		return mir.EvalToConstValueResult{Value: mir.ScalarValue(mir.ScalarFromUint(base.U128From64(5), 4))}
	})
	w.mu.Lock()
	w.items = append(w.items, mir.MonoGlobalAsmItem(ga))
	w.mu.Unlock()

	gaAdd := w.foreignFn("ga_add", false, i64, i64)
	gaTail := w.foreignFn("ga_tail", false, i64, i64)
	main := w.cMain()
	{
		b := w.body(i32)
		bb0 := b.bb()
		r1, r2 := b.tmp(i64), b.tmp(i64)
		bb1, bb2 := b.bb(), b.bb()
		b.call(bb0, w.fnOp(gaAdd), pl(r1), bb1, ci(i64, 10))
		b.call(bb1, w.fnOp(gaTail), pl(r2), bb2, ci(i64, 7))
		p := b.printer(printf, bb2)
		p.printf("%ld %ld\n", cp(r1), cp(r2))
		b.assign(p.cur, pl(0), use_(ci(i32, 0)))
		b.ret(p.cur)
		w.define(main, b.finish(main))
	}
	w.expect("115 21\n", 0)
}

// TestReplaceCpuid: core::arch's cpuid asm reports the x86-64 baseline
// even after the MIR inliner copies it out of __cpuid_count.
func TestReplaceCpuid(t *testing.T) {
	got := replaceCpuid("mov rsi, rbx\ncpuid\nxchg rsi, rbx", false)
	want := "mov rsi, rbx\n" + cpuidIntel + "\nxchg rsi, rbx"
	if got != want {
		t.Errorf("intel: got %q, want %q", got, want)
	}
	got = replaceCpuid("nop; CPUID ;nop", true)
	want = "nop\n" + cpuidAtt + "\nnop"
	if got != want {
		t.Errorf("att: got %q, want %q", got, want)
	}
	if s := "xor eax, eax; cpuidx"; replaceCpuid(s, false) != s {
		t.Errorf("non-cpuid template rewritten")
	}
}

// TestCpuidBaselineEmulation runs the cpuid emulation (Intel and AT&T)
// for the leaves feature detection reads.
func TestCpuidBaselineEmulation(t *testing.T) {
	for _, att := range []bool{false, true} {
		w := newWorld(t)
		printf := w.printfDecl()
		u32 := ty.Types.U32
		main := w.cMain()
		b := w.body(ty.Types.I32)
		cur := b.bb()
		tmpl := "mov {0:r}, rbx\ncpuid\nxchg {0:r}, rbx"
		var opts hir.InlineAsmOptions = hir.AsmNostack | hir.AsmPreservesFlags
		if att {
			tmpl = "movq %rbx, {0:r}\ncpuid\nxchgq %rbx, {0:r}"
			opts |= hir.AsmAttSyntax
		}
		tmpl = replaceCpuid(tmpl, att)
		for _, leaf := range []int64{0, 1, 7, 0x80000000, 0x80000001} {
			ebx, eax, ecx, edx := b.tmp(u32), b.tmp(u32), b.tmp(u32), b.tmp(u32)
			next := b.bb()
			b.asm(cur, tmpl, opts, next,
				asmOut("reg", false, pl(ebx)),
				asmInOut("eax", false, ci(u32, leaf), pl(eax)),
				asmInOut("ecx", false, ci(u32, 0), pl(ecx)),
				asmOut("edx", false, pl(edx)))
			p := b.printer(printf, next)
			p.printf("%x %x %x %x\n", cp(eax), cp(ebx), cp(ecx), cp(edx))
			cur = p.cur
		}
		b.assign(cur, pl(0), use_(ci(ty.Types.I32, 0)))
		b.ret(cur)
		w.define(main, b.finish(main))
		w.expect("1 756e6547 6c65746e 49656e69\n306a9 0 0 7808111\n0 0 0 0\n80000000 0 0 0\n0 0 0 0\n", 0)
	}
}

// TestAsmGoto: label operands (asm goto) with an output: the asm either
// falls through or jumps to one of two labels depending on its input.
func TestAsmGoto(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	u64 := ty.Types.U64
	main := w.cMain()
	b := w.body(ty.Types.I32)
	cur := b.bb()
	for _, x := range []int64{0, 1, 2} {
		out := b.tmp(u64)
		fall, l1, l2, join := b.bb(), b.bb(), b.bb(), b.bb()
		b.term(cur, &mir.InlineAsm{AsmMacro: mir.AsmMacroAsm,
			Template: asmTmpl("lea {0}, [{1} + 100]\ncmp {1}, 1\nje {2}\ncmp {1}, 2\nje {3}"),
			Operands: []mir.InlineAsmOperand{asmOut("reg", false, pl(out)), asmIn("reg", ci(u64, x)),
				{Kind: mir.AsmOpLabel, TargetIndex: 1}, {Kind: mir.AsmOpLabel, TargetIndex: 2}},
			Targets: []mir.BasicBlock{fall, l1, l2}, Unwind: mir.UnwindActionUnreachable})
		for i, bb := range []mir.BasicBlock{fall, l1, l2} {
			p := b.printer(printf, bb)
			p.printf("%d:%llu ", ci(ty.Types.I32, int64(i)), cp(out))
			b.gotoBB(p.cur, join)
		}
		cur = join
	}
	p := b.printer(printf, cur)
	p.printf("\n")
	b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
	b.ret(p.cur)
	w.define(main, b.finish(main))
	w.expect("0:100 1:101 2:102 \n", 0)
}
