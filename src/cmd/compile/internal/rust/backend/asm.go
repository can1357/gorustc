package backend

import (
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"slices"
	"strings"

	"cmd/compile/internal/abi"
	rbase "cmd/compile/internal/rust/base"
	"cmd/compile/internal/ssa"
	"cmd/compile/internal/types"
	"cmd/internal/obj"
)

// Inline and module-level assembly.
//
// The backend has no assembler front end. Module-level assembly
// (global_asm!, naked functions, and one stub per asm! block) is collected
// with AppendAsm and assembled by the system assembler into an extra object
// when the module's objects are written. An asm! block becomes a stub
//
//	sym: <template with operands substituted>; ret
//
// called with CallRegs, which places each input in its named register and
// reads each output from its named register after the stub returns.

// Reg is an x86-64 machine register usable as a CallRegs operand.
type Reg uint8

// General purpose registers and XMM registers. The numbering matches the
// SSA backend's register numbers.
const (
	RAX Reg = iota
	RCX
	RDX
	RBX
	RSP
	RBP
	RSI
	RDI
	R8
	R9
	R10
	R11
	R12
	R13
	R14
	R15
	XMM0
	XMM1
	XMM2
	XMM3
	XMM4
	XMM5
	XMM6
	XMM7
	XMM8
	XMM9
	XMM10
	XMM11
	XMM12
	XMM13
	XMM14
	XMM15
	numRegs
)

// IsXMM reports whether r is an XMM register.
func (r Reg) IsXMM() bool { return r >= XMM0 && r <= XMM15 }

// IsGPR reports whether r is a general purpose register.
func (r Reg) IsGPR() bool { return r <= R15 }

var gpr64Names = [16]string{"rax", "rcx", "rdx", "rbx", "rsp", "rbp", "rsi", "rdi", "r8", "r9", "r10", "r11", "r12", "r13", "r14", "r15"}

// Name returns the register's name for an operand of the given width in
// bits (Intel/AT&T spelling without the % prefix): for example rax, eax,
// ax, al for RAX and r8, r8d, r8w, r8b for R8. XMM registers ignore the
// width.
func (r Reg) Name(bits int) string {
	if r.IsXMM() {
		return fmt.Sprintf("xmm%d", r-XMM0)
	}
	if r >= numRegs {
		return fmt.Sprintf("reg(%d)", uint8(r))
	}
	n := gpr64Names[r]
	if r >= R8 {
		switch bits {
		case 32:
			return n + "d"
		case 16:
			return n + "w"
		case 8:
			return n + "b"
		}
		return n
	}
	switch bits {
	case 32:
		return "e" + n[1:]
	case 16:
		return n[1:]
	case 8:
		switch r {
		case RAX, RCX, RDX, RBX:
			return n[1:2] + "l"
		default: // rsp, rbp, rsi, rdi
			return n[1:] + "l"
		}
	}
	return n
}

// String returns the 64-bit register name.
func (r Reg) String() string { return r.Name(64) }

// AsmGPRs returns, in a fixed order, the general purpose registers a
// frontend should use for reg-class asm operands: all GPRs except rsp,
// rbp and rbx (reserved, as in LLVM) and r14/r15 (usable as explicit
// operands, but they make CallRegs go through an adapter).
func AsmGPRs() []Reg {
	return []Reg{RAX, RCX, RDX, RSI, RDI, R8, R9, R10, R11, R12, R13}
}

// AsmXMMs returns, in a fixed order, the XMM registers for xmm_reg-class
// asm operands: xmm0-xmm14 (xmm15 is the backend's zero register; it is
// usable as an explicit operand through an adapter).
func AsmXMMs() []Reg {
	out := make([]Reg, 0, 15)
	for r := XMM0; r < XMM15; r++ {
		out = append(out, r)
	}
	return out
}

// AppendAsm adds module-level assembly belonging to the unit named unit:
// the symbol whose code or data it implements (asm! stubs, naked
// functions, thread-local accessors), or a name of its own for an
// assembly-only unit (global_asm!). Each block starts in .text (it may
// switch sections; the section is restored afterwards) and uses Intel
// syntax (.intel_syntax noprefix, as in Rust's asm! and global_asm!)
// unless att is set. Blocks are emitted by unit name, and in append order
// within a unit; AppendAsm may be called from many goroutines.
func (m *Module) AppendAsm(unit, text string, att bool) {
	m.appendAsm(unit, false, text, att)
}

// appendAsm appends a block of unit; a shared block (a regs adapter, named
// by its contents) may also belong to other units and is emitted once.
func (m *Module) appendAsm(unit string, shared bool, text string, att bool) {
	m.asmMu.Lock()
	m.asm = append(m.asm, asmChunk{unit, AsmBlock{Text: text, ATT: att, Shared: shared}})
	m.asmMu.Unlock()
}

type asmChunk struct {
	unit string
	AsmBlock
}

// sortedAsm returns the module's assembly in emission order. m.asmMu
// must be held.
func (m *Module) sortedAsm() []asmChunk {
	out := slices.Clone(m.asm)
	slices.SortStableFunc(out, func(a, b asmChunk) int { return strings.Compare(a.unit, b.unit) })
	return out
}

// HasAsm reports whether the module has module-level assembly.
func (m *Module) HasAsm() bool {
	m.asmMu.Lock()
	defer m.asmMu.Unlock()
	return len(m.asm) > 0
}

// AsmSource returns the assembly file AssembleAsm assembles.
func (m *Module) AsmSource() string {
	m.asmMu.Lock()
	defer m.asmMu.Unlock()
	var b strings.Builder
	b.WriteString("\t.section .note.GNU-stack,\"\",@progbits\n")
	emitted := map[string]bool{}
	for _, c := range m.sortedAsm() {
		if c.Shared {
			if emitted[c.Text] {
				continue
			}
			emitted[c.Text] = true
		}
		b.WriteString("\t.pushsection .text\n")
		if !c.ATT {
			b.WriteString("\t.intel_syntax noprefix\n")
		}
		b.WriteString(c.Text)
		b.WriteString("\n")
		if !c.ATT {
			b.WriteString("\t.att_syntax prefix\n")
		}
		b.WriteString("\t.popsection\n")
	}
	return b.String()
}

// AssembleAsm assembles the module-level assembly into the ELF object
// path with the system assembler (Options.Assembler, default "cc").
func (m *Module) AssembleAsm(path string) error {
	src := path + ".s"
	if err := os.WriteFile(src, []byte(m.AsmSource()), 0o644); err != nil {
		return err
	}
	defer os.Remove(src)
	as := m.opts.Assembler
	if as == "" {
		as = "cc"
	}
	if out, err := exec.Command(as, "-c", "-x", "assembler", "-o", path, src).CombinedOutput(); err != nil {
		return fmt.Errorf("assembling module assembly: %v\n%s", err, out)
	}
	return nil
}

// WriteObjectFiles writes the module's object to path and, if the module
// has module-level assembly, assembles it into a second object next to it
// (path with ".o" replaced by ".asm.o"). It returns the objects to link.
func (m *Module) WriteObjectFiles(path string) ([]string, error) {
	if err := m.WriteObjectFile(path); err != nil {
		return nil, err
	}
	objs := []string{path}
	if m.HasAsm() {
		ap := strings.TrimSuffix(path, ".o") + ".asm.o"
		if err := m.AssembleAsm(ap); err != nil {
			return nil, err
		}
		objs = append(objs, ap)
	}
	return objs, nil
}

// RegIn is a CallRegs input: Value is placed in Reg.
type RegIn struct {
	Reg   Reg
	Value Value
}

// RegOut is a CallRegs output: a value of Type is read from Reg after the
// call. Type InvalidType declares Reg clobbered without reading it.
type RegOut struct {
	Reg  Reg
	Type Type
}

// specialRegs are registers the register allocator never assigns: the
// frame pointer, R14 (the Go g register, callee-saved for C), R15 and X15
// (the zero register). Operands in them go through an adapter.
func isSpecialReg(r Reg) bool { return r == RBP || r == R14 || r == R15 || r == XMM15 }

// CallRegs calls target (a function symbol declared with a CCall
// signature, typically an asm stub appended with AppendAsm) with each input
// value in its named register, and returns the values of the outputs read
// from their registers after the call, in order (the zero Value for
// clobber-only outputs).
//
// Register contract: every general purpose register except rsp, rbp, r14
// and r15, every XMM register and the flags may be clobbered by target;
// rsp, rbp, r14 and r15 must be preserved unless they appear among the
// inputs or outputs (including clobber-only outputs), in which case the
// backend saves and restores them around the call. The backend
// re-establishes its own invariants after the call (X15 = 0; callee-saved
// registers of C-convention functions are kept in stack slots across it).
//
// Integer values may be passed in XMM registers and floats in GPRs; they
// are moved bit for bit (movq/movd).
//
// Stack: target runs with RSP 8 bytes below its value at the call site
// (the return address), or 40 bytes below when an adapter is needed (any
// rbp, r14, r15 or xmm15 operand); in both cases RSP is 8 modulo 16. At
// the call site RSP is 16-byte aligned. An asm block with options(noreturn)
// is CallRegs followed by Trap.
func (fb *FunctionBuilder) CallRegs(target *Symbol, ins []RegIn, outs []RegOut) []Value {
	return fb.callRegs(target, ins, outs)
}

// InvokeRegs is CallRegs ending the current block like Invoke: execution
// continues at normal when target returns, and at the landing pad unwind
// when an exception unwinds through it (asm! with options(may_unwind)).
// target must describe its frame with CFI (.cfi_startproc ...). The
// results are valid in normal.
func (fb *FunctionBuilder) InvokeRegs(target *Symbol, ins []RegIn, outs []RegOut, normal, unwind *Block) []Value {
	fb.checkTarget(normal)
	fb.checkTarget(unwind)
	res := fb.callRegs(target, ins, outs)
	fb.endInvoke(normal, unwind)
	return res
}

func (fb *FunctionBuilder) callRegs(target *Symbol, ins []RegIn, outs []RegOut) []Value {
	if target.m != fb.m || target.kind != symFunc || target.sig == nil || target.sig.Conv != CCall {
		bugf("CallRegs: %s must be a CCall function symbol of this module", target.name)
	}
	used := map[Reg]bool{}
	special := false
	for _, in := range ins {
		if in.Reg >= numRegs || in.Reg == RSP {
			bugf("CallRegs %s: invalid input register %v", target.name, in.Reg)
		}
		if used[in.Reg] {
			bugf("CallRegs %s: register %v used by two inputs", target.name, in.Reg)
		}
		if !in.Value.IsValid() {
			bugf("CallRegs %s: invalid input value", target.name)
		}
		used[in.Reg] = true
		special = special || isSpecialReg(in.Reg)
	}
	usedOut := map[Reg]bool{}
	for _, o := range outs {
		if o.Reg >= numRegs || o.Reg == RSP {
			bugf("CallRegs %s: invalid output register %v", target.name, o.Reg)
		}
		if usedOut[o.Reg] {
			bugf("CallRegs %s: register %v used by two outputs", target.name, o.Reg)
		}
		usedOut[o.Reg] = true
		special = special || isSpecialReg(o.Reg)
	}

	// Registers the call itself uses (adapter proxies replace specials).
	callIns := make([]RegIn, len(ins))
	copy(callIns, ins)
	callOuts := make([]RegOut, len(outs))
	copy(callOuts, outs)
	callee := target
	if special {
		callee = fb.regsAdapter(target, callIns, callOuts, used, usedOut)
	}

	var intParams, floatParams, intResults, floatResults []int8
	for _, in := range callIns {
		if in.Reg.IsXMM() {
			floatParams = append(floatParams, int8(regX0+(in.Reg-XMM0)))
		} else {
			intParams = append(intParams, int8(in.Reg))
		}
	}
	nIntIns := len(intParams)
	for _, o := range callOuts {
		if o.Type == InvalidType {
			continue
		}
		if o.Reg.IsXMM() {
			floatResults = append(floatResults, int8(regX0+(o.Reg-XMM0)))
		} else {
			intResults = append(intResults, int8(o.Reg))
		}
	}
	for len(intParams) < len(intResults) {
		intParams = append(intParams, regAX) // unused padding (see abi.RegMap)
	}
	conf := abi.NewForeignABIConfig(&abi.RegMap{IntParams: intParams, FloatParams: floatParams, IntResults: intResults, FloatResults: floatResults}, 0, obj.ABI0)
	nInt := len(intParams)

	var inAssign []abi.ABIParamAssignment
	ssaArgs := make([]*ssa.Value, 0, len(callIns)+1)
	ii, fi := 0, 0
	for _, in := range callIns {
		var r abi.RegIndex
		var x *ssa.Value
		if in.Reg.IsXMM() {
			r = abi.RegIndex(nInt + fi)
			fi++
			x = fb.toFloatReg(in.Value)
		} else {
			r = abi.RegIndex(ii)
			ii++
			x = fb.toIntReg(in.Value)
		}
		inAssign = append(inAssign, abi.NewABIParamAssignment(x.Type, nil, []abi.RegIndex{r}, 0))
		ssaArgs = append(ssaArgs, x)
	}
	_ = nIntIns
	var outAssign []abi.ABIParamAssignment
	var outTypes []*types.Type
	ri, rf := 0, 0
	for _, o := range callOuts {
		if o.Type == InvalidType {
			continue
		}
		var r abi.RegIndex
		var t *types.Type
		if o.Reg.IsXMM() {
			r = abi.RegIndex(nInt + rf)
			rf++
			t = goTypes[floatOf(o.Type)]
		} else {
			r = abi.RegIndex(ri)
			ri++
			t = goTypes[intOf(o.Type)]
		}
		outAssign = append(outAssign, abi.NewABIParamAssignment(t, nil, []abi.RegIndex{r}, 0))
		outTypes = append(outTypes, t)
	}
	info := abi.NewABIParamResultInfo(conf, inAssign, outAssign, 0)
	ssaArgs = append(ssaArgs, fb.mem())
	aux := ssa.StaticAuxCall(callee.lsym, info)
	c := fb.blk().NewValue0A(fb.pos, ssa.OpStaticLECall, aux.LateExpansionResultType(), aux)
	c.AddArgs(ssaArgs...)
	fb.lastCall = c
	fb.setMem(fb.blk().NewValue1I(fb.pos, ssa.OpSelectN, types.TypeMem, int64(len(outAssign)), c))
	res := make([]Value, len(outs))
	k := 0
	for i, o := range callOuts {
		if o.Type == InvalidType {
			continue
		}
		v := fb.blk().NewValue1I(fb.pos, ssa.OpSelectN, outTypes[k], int64(k), c)
		k++
		res[i] = fb.fromReg(v, o.Reg.IsXMM(), o.Type)
	}
	return res
}

// intOf returns the integer type that carries a value of type t in a GPR.
func intOf(t Type) Type {
	switch t {
	case F32:
		return I32
	case F64:
		return I64
	}
	return t
}

// floatOf returns the float type that carries a value of type t in an XMM
// register.
func floatOf(t Type) Type {
	switch t {
	case F32, F64:
		return t
	case I64, Ptr:
		return F64
	}
	return F32
}

// toIntReg returns v as an SSA value of integer class.
func (fb *FunctionBuilder) toIntReg(v Value) *ssa.Value {
	if v.t.IsFloat() {
		return fb.bitcast(intOf(v.t), v)
	}
	return fb.asInt(v)
}

// toFloatReg returns v as an SSA value of float class (integers move bit
// for bit, narrow ones zero-extended to 32 bits).
func (fb *FunctionBuilder) toFloatReg(v Value) *ssa.Value {
	if v.t.IsFloat() {
		return v.v
	}
	switch widx(v.t) {
	case 3:
		return fb.bitcast(F64, Value{fb.retype(fb.asInt(v), v.t, I64), I64})
	case 2:
		return fb.bitcast(F32, Value{fb.asInt(v), I32})
	}
	return fb.bitcast(F32, fb.Uextend(I32, v))
}

// fromReg converts an output read from a register of the given class to t.
func (fb *FunctionBuilder) fromReg(v *ssa.Value, xmm bool, t Type) Value {
	switch {
	case xmm && t.IsFloat(), !xmm && !t.IsFloat():
		return Value{v, t}
	case xmm:
		ft := floatOf(t)
		it := intOf(ft)
		x := Value{fb.bitcast(it, Value{v, ft}), it}
		if t == Ptr {
			return fb.IntToPtr(x)
		}
		if t.Size() < it.Size() {
			return fb.Ireduce(t, x)
		}
		return x
	}
	return Value{fb.bitcast(t, Value{v, intOf(t)}), t}
}

// regsAdapter creates an assembly adapter for a CallRegs with operands in
// registers the allocator never assigns. The adapter saves rbp, r14 and
// r15, moves inputs from proxy registers into their real registers, calls
// target, moves outputs into proxy registers and restores the saved
// registers. callIns and callOuts are rewritten to use the proxies.
func (fb *FunctionBuilder) regsAdapter(target *Symbol, callIns []RegIn, callOuts []RegOut, used, usedOut map[Reg]bool) *Symbol {
	busy := map[Reg]bool{}
	for r := range used {
		busy[r] = true
	}
	for r := range usedOut {
		busy[r] = true
	}
	pick := func(xmm bool) Reg {
		cands := AsmGPRs()
		if xmm {
			cands = AsmXMMs()
		} else {
			cands = append(cands, RBX)
		}
		for _, r := range cands {
			if !busy[r] {
				busy[r] = true
				return r
			}
		}
		rbaseUnsupported("CallRegs %s: too many operands to proxy registers rbp/r14/r15/xmm15", target.name)
		return 0
	}
	var pre, post strings.Builder
	mov := func(b *strings.Builder, dst, src Reg) {
		switch {
		case dst.IsXMM() && src.IsXMM():
			fmt.Fprintf(b, "\tmovaps %s, %s\n", dst, src)
		case dst.IsXMM() || src.IsXMM():
			fmt.Fprintf(b, "\tmovq %s, %s\n", dst, src)
		default:
			fmt.Fprintf(b, "\tmov %s, %s\n", dst, src)
		}
	}
	for i, in := range callIns {
		if isSpecialReg(in.Reg) {
			p := pick(in.Reg.IsXMM())
			mov(&pre, in.Reg, p)
			callIns[i].Reg = p
		}
	}
	for i, o := range callOuts {
		if !isSpecialReg(o.Reg) {
			continue
		}
		if o.Type == InvalidType {
			callOuts[i].Reg = RAX // saved/restored by the adapter; nothing to read
			continue
		}
		p := pick(o.Reg.IsXMM())
		mov(&post, p, o.Reg)
		callOuts[i].Reg = p
	}
	// Drop clobber-only entries rewritten above (RAX is clobbered anyway).
	// The adapter is named by a hash of what it does, so that equal
	// adapters of different functions are one symbol and names do not
	// depend on compilation order.
	h := fnv.New128a()
	fmt.Fprintf(h, "%s\x00%s\x00%s", target.name, pre.String(), post.String())
	name := fmt.Sprintf("__gorustc_regs_adapter_%x", h.Sum(nil))
	fb.m.appendAsm(fb.sym.name, true, fmt.Sprintf(`	.p2align 4
	.globl %[1]s
	.hidden %[1]s
	.type %[1]s, @function
%[1]s:
	.cfi_startproc
	push rbp
	.cfi_adjust_cfa_offset 8
	.cfi_rel_offset rbp, 0
	push r14
	.cfi_adjust_cfa_offset 8
	.cfi_rel_offset r14, 0
	push r15
	.cfi_adjust_cfa_offset 8
	.cfi_rel_offset r15, 0
%[2]s	call %[3]s
%[4]s	pop r15
	.cfi_adjust_cfa_offset -8
	.cfi_restore r15
	pop r14
	.cfi_adjust_cfa_offset -8
	.cfi_restore r14
	pop rbp
	.cfi_adjust_cfa_offset -8
	.cfi_restore rbp
	ret
	.cfi_endproc
	.size %[1]s, .-%[1]s
`, name, pre.String(), target.name, post.String()), false)
	return fb.m.DeclareFunc(name, voidCSig, Global, Hidden)
}

var voidCSig = &Signature{Conv: CCall}

func rbaseUnsupported(format string, args ...any) {
	rbase.Unsupportedf(rbase.Span{}, "backend: "+format, args...)
}
