package codegen

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// This file is a port of the inline assembly parts of rustc_codegen_ssa
// (mir/block.rs codegen_asm_terminator, mir/naked_asm.rs, base.rs
// codegen_global_asm, common.rs asm_const_to_str and asm_const_ptr_clean)
// and of rustc_codegen_llvm/src/asm.rs for x86-64, targeting the backend's
// module assembly instead of LLVM inline asm.
//
// An asm! block becomes a stub function in module assembly
//
//	stub: [sub rsp, 8] <template> [add rsp, 8]; ret
//
// called with FunctionBuilder.CallRegs: the register allocation LLVM does
// for the operand constraints is done here (allocAsmRegs), the template is
// rendered with the chosen registers, and CallRegs moves inputs into and
// outputs out of their registers around the call. Inside the stub RSP is 8
// modulo 16; unless the block is `nostack`, the stub moves RSP down by 8 so
// the template runs with the stack aligned for a call as asm! guarantees.
// Module assembly is assembled into a separate object, so the symbols a
// template refers to (sym operands, pointer constants) must not be local
// to the module's main object.

// asmClass is the register class of an asm register operand.
type asmClass uint8

const (
	// asmExplicit: an explicit register (`"eax"`).
	asmExplicit asmClass = iota
	// asmReg: `reg`, any general purpose register.
	asmReg
	// asmRegAbcd: `reg_abcd`, rax/rbx/rcx/rdx.
	asmRegAbcd
	// asmRegByte: `reg_byte`, the low byte of a general purpose register.
	asmRegByte
	// asmXmmReg: `xmm_reg`, an SSE register.
	asmXmmReg
)

// asmNumRegs is the number of backend registers (GPRs and XMMs).
const asmNumRegs = int(backend.XMM15) + 1

// x86RegInfo describes an explicit x86-64 register name.
type x86RegInfo struct {
	reg backend.Reg
	// modeled: the backend models the register (GPRs, xmm0-xmm15). Other
	// registers (x87, MMX, mask, tile, xmm16-31) are only valid as
	// clobbers; the backend never keeps values in them.
	modeled bool
	// operand: the register may carry a value (high byte registers are
	// clobber-only on x86-64).
	operand bool
}

// x86Regs maps every spelling of an explicit register (rustc_target
// asm/x86.rs register names and aliases, including the canonical names
// lowering produces) to the register. It is read-only after
// initialization.
var x86Regs = func() map[string]x86RegInfo {
	m := map[string]x86RegInfo{}
	for r := backend.RAX; r <= backend.R15; r++ {
		for _, bits := range []int{64, 32, 16, 8} {
			m[r.Name(bits)] = x86RegInfo{reg: r, modeled: true, operand: true}
		}
	}
	for i, n := range []string{"ah", "ch", "dh", "bh"} {
		m[n] = x86RegInfo{reg: backend.RAX + backend.Reg(i), modeled: true}
	}
	for i := range 32 {
		info := x86RegInfo{}
		if i < 16 {
			info = x86RegInfo{reg: backend.XMM0 + backend.Reg(i), modeled: true, operand: true}
		}
		for _, p := range []string{"xmm", "ymm", "zmm"} {
			m[fmt.Sprintf("%s%d", p, i)] = info
		}
	}
	for i := range 8 {
		for _, p := range []string{"k", "mm", "st", "tmm"} {
			m[fmt.Sprintf("%s%d", p, i)] = x86RegInfo{}
		}
		m[fmt.Sprintf("st(%d)", i)] = x86RegInfo{}
	}
	return m
}()

// asmOperand is an evaluated operand of an asm! block (rustc
// InlineAsmOperandRef) with its register assignment.
type asmOperand struct {
	kind  mir.InlineAsmOperandKind
	class asmClass
	late  bool
	// reg is the register of a register operand; modeled is false for
	// clobbers of registers the backend does not model.
	reg     backend.Reg
	modeled bool
	// in is the input value (In, InOut).
	in    backend.Value
	hasIn bool
	// Outputs (Out, InOut with a place): the destination, its layout and
	// the backend type read from the register. dest is set when the place
	// is evaluated before the asm (memory places); otherwise the output is
	// written to the operand local of place.
	place   mir.Place
	hasOut  bool
	outL    layout.TyAndLayout
	outTy   backend.Type
	dest    placeRef
	hasDest bool
	// text is the rendering of a const or sym operand.
	text string
}

// codegenInlineAsm generates an InlineAsm terminator (rustc
// codegen_asm_terminator + codegen_inline_asm).
func (fx *fnCx) codegenInlineAsm(k *mir.InlineAsm) {
	if k.AsmMacro == mir.AsmMacroNakedAsm {
		base.Bugf("codegen: naked_asm! block in a function that is not #[naked]")
	}
	ops := make([]asmOperand, len(k.Operands))
	name := fmt.Sprintf("%s.asm.%s", fx.tcx.SymbolName(fx.inst), fx.fb.CurrentBlock())
	// labels are the Targets indices of label operands, in operand
	// order (asm goto).
	var labels []int
	uninhabitedInput := false
	for i := range k.Operands {
		o := &k.Operands[i]
		op := &ops[i]
		op.kind = o.Kind
		switch o.Kind {
		case mir.AsmOpIn, mir.AsmOpOut, mir.AsmOpInOut:
			fx.asmRegOperand(o, op)
			if o.Kind != mir.AsmOpOut {
				v := fx.codegenOperand(&o.Value)
				if v.layout.IsUninhabited() {
					uninhabitedInput = true
					continue
				}
				op.in, op.hasIn = fx.asmInputValue(v), true
			}
			if o.Kind != mir.AsmOpIn && o.HasPlace {
				fx.asmOutputPlace(o.Place, op)
			}
		case mir.AsmOpConst:
			mc := fx.monoConst(o.Const.Const)
			v, err := mirutil.ConstEval(fx.tcx, mc, codegenEnv, o.Const.Span)
			if err != nil {
				base.Bugf("codegen: asm const failed to evaluate after monomorphization: %v", err)
			}
			if v.Kind != mir.ConstValScalar {
				base.Bugf("codegen: expected a scalar asm const, got %v", v)
			}
			op.text = fx.cx.asmConstText(fx.tcx, o.Const.Span, v.Scalar, mc.Type())
		case mir.AsmOpSymFn:
			t := fx.monomorphize(o.Const.Ty())
			if t.Kind() != ty.FnDef {
				base.Bugf("codegen: invalid type %v for asm sym (fn)", t)
			}
			inst, ok := fx.tcx.ResolveInstanceForFnPtr(codegenEnv, t.DefId(), t.Args())
			if !ok {
				base.Bugf("codegen: cannot resolve asm sym %v", t)
			}
			op.text = asmSymbolName(o.Const.Span, fx.cx.fnSym(fx.tcx, inst, o.Const.Span))
		case mir.AsmOpSymStatic:
			op.text = asmSymbolName(fx.span, fx.cx.staticSym(fx.tcx, o.Def))
		case mir.AsmOpLabel:
			// The stub sets a selector register before returning and
			// the caller branches on it (see gotoEpilogue).
			op.text = gotoLabel(name, len(labels))
			labels = append(labels, o.TargetIndex)
		default:
			base.Bugf("codegen: asm operand kind %d", o.Kind)
		}
	}
	if uninhabitedInput {
		fx.fb.Unreachable()
		return
	}
	allocAsmRegs(ops, fx.span)

	att := k.Options&hir.AsmAttSyntax != 0
	var tmpl strings.Builder
	for _, p := range k.Template {
		if !p.IsPlaceholder {
			tmpl.WriteString(p.String)
			continue
		}
		op := &ops[p.OperandIdx]
		switch op.kind {
		case mir.AsmOpIn, mir.AsmOpOut, mir.AsmOpInOut:
			if op.class == asmExplicit {
				base.Bugf("codegen: explicit register operand %d used in the asm template", p.OperandIdx)
			}
			tmpl.WriteString(asmRegText(op.reg, op.class, p.Modifier, att, fx.span))
		default:
			tmpl.WriteString(op.text)
		}
	}

	text := tmpl.String()
	if fx.spanInCore(fx.span) {
		text = replaceCpuid(text, att)
	}
	var sel backend.Reg
	if len(labels) > 0 {
		sel = gotoSelector(ops, fx.span)
		text += "\n" + gotoEpilogue(name, len(labels), sel, att)
	}
	fx.cx.appendAsm(fx.tcx.SymbolName(fx.inst), symbolAsmKey(name), asmStubText(name, text, att, k.Options&hir.AsmNostack == 0), att)
	stub := fx.cx.m.DeclareFunc(name, backend.NewSignature(backend.CCall, nil, nil, false), backend.Global, backend.Hidden)

	var ins []backend.RegIn
	var outs []backend.RegOut
	var outOps []int
	clobbered := [asmNumRegs]bool{}
	for i := range ops {
		op := &ops[i]
		if op.hasIn {
			ins = append(ins, backend.RegIn{Reg: op.reg, Value: op.in})
		}
		if op.hasOut {
			outs = append(outs, backend.RegOut{Reg: op.reg, Type: op.outTy})
			outOps = append(outOps, i)
			clobbered[op.reg] = true
		}
	}
	// Clobbers: CallRegs assumes every register but rsp, rbp, r14 and r15
	// clobbered, so only those need declaring.
	for i := range ops {
		op := &ops[i]
		if op.kind == mir.AsmOpIn || op.hasOut || !op.modeled || clobbered[op.reg] {
			continue
		}
		if op.reg == backend.RBP || op.reg == backend.R14 || op.reg == backend.R15 {
			outs = append(outs, backend.RegOut{Reg: op.reg, Type: backend.InvalidType})
			outOps = append(outOps, -1)
			clobbered[op.reg] = true
		}
	}
	if len(labels) > 0 {
		outs = append(outs, backend.RegOut{Reg: sel, Type: backend.I32})
		outOps = append(outOps, -1)
	}
	var res []backend.Value
	if unwind := fx.asmUnwindTarget(k); unwind != nil {
		// options(may_unwind): the stub's CFI lets the unwinder pass
		// through it into this call site's landing pad.
		normal := fx.fb.CreateBlock()
		res = fx.fb.InvokeRegs(stub, ins, outs, normal, unwind)
		fx.fb.SwitchToBlock(normal)
	} else {
		res = fx.fb.CallRegs(stub, ins, outs)
	}
	if len(labels) == 0 && mir.AsmMacroAsm.Diverges(k.Options) {
		fx.fb.Trap()
		return
	}
	for j, i := range outOps {
		if i < 0 {
			continue
		}
		op := &ops[i]
		v := immOperand(single(res[j]), op.outL)
		if op.hasDest {
			fx.storeOperand(v, op.dest)
		} else {
			fx.storeToPlace(op.place, v)
		}
	}
	if len(labels) > 0 {
		// Selector 0: the asm fell through; j+1: it jumped to label j.
		cases := make([]backend.SwitchCase, len(labels))
		for j, t := range labels {
			cases[j] = backend.SwitchCase{Value: uint64(j + 1), Target: fx.llbb(k.Targets[t])}
		}
		var fall *backend.Block
		if k.Options&hir.AsmNoreturn != 0 {
			fall = fx.fb.CreateBlock()
		} else {
			fall = fx.llbb(k.Targets[0])
		}
		fx.fb.Switch(res[len(res)-1], cases, fall)
		if k.Options&hir.AsmNoreturn != 0 {
			fx.fb.SwitchToBlock(fall)
			fx.fb.Trap()
		}
		return
	}
	if len(k.Targets) == 0 {
		base.Bugf("codegen: returning asm! block without a target")
	}
	fx.fb.Jump(fx.llbb(k.Targets[0]))
}

// gotoLabel is the assembler-local label of label operand j of the asm!
// stub name.
func gotoLabel(name string, j int) string {
	h := fnv.New64a()
	h.Write([]byte(name))
	return fmt.Sprintf(".Lgoto_%016x_%d", h.Sum64(), j)
}

// gotoEpilogue is the code appended to an asm goto template: falling
// through sets the selector register sel to 0, label j sets it to j+1;
// both continue at the stub's return. Only movs and jmps, so the flags
// are preserved.
func gotoEpilogue(name string, n int, sel backend.Reg, att bool) string {
	r := asmRegText(sel, asmReg, 'e', att, base.Span{})
	set := func(v int) string {
		if att {
			return fmt.Sprintf("movl $%d, %s", v, r)
		}
		return fmt.Sprintf("mov %s, %d", r, v)
	}
	end := gotoLabel(name, n)
	var b strings.Builder
	b.WriteString(set(0) + "\njmp " + end + "\n")
	for j := range n {
		b.WriteString(gotoLabel(name, j) + ":\n" + set(j+1) + "\n")
		if j < n-1 {
			b.WriteString("jmp " + end + "\n")
		}
	}
	b.WriteString(end + ":")
	return b.String()
}

// gotoSelector picks the selector register of an asm goto block: a
// general-purpose register no operand uses (it is written only after the
// asm's own code has finished).
func gotoSelector(ops []asmOperand, span base.Span) backend.Reg {
	var used [asmNumRegs]bool
	for i := range ops {
		op := &ops[i]
		switch op.kind {
		case mir.AsmOpIn, mir.AsmOpOut, mir.AsmOpInOut:
			if op.modeled {
				used[op.reg] = true
			}
		}
	}
	for _, r := range []backend.Reg{backend.R11, backend.R10, backend.R9, backend.R8, backend.RSI, backend.RDI, backend.RDX, backend.RCX, backend.RAX} {
		if !used[r] {
			return r
		}
	}
	base.Unsupportedf(span, "codegen: asm goto block uses every general-purpose register")
	return 0
}

// asmRegOperand resolves the register or register class of an In, Out or
// InOut operand.
func (fx *fnCx) asmRegOperand(o *mir.InlineAsmOperand, op *asmOperand) {
	op.late = o.Late
	if o.Reg.IsClass {
		switch o.Reg.Name {
		case "reg":
			op.class = asmReg
		case "reg_abcd":
			op.class = asmRegAbcd
		case "reg_byte":
			op.class = asmRegByte
		case "xmm_reg":
			op.class = asmXmmReg
		case "ymm_reg", "zmm_reg", "kreg", "kreg0":
			base.Unsupportedf(fx.span, "codegen: asm register class %s (the target enables no AVX/AVX-512 features)", o.Reg.Name)
		default:
			base.Bugf("codegen: invalid asm register class %q", o.Reg.Name)
		}
		op.modeled = true
		return
	}
	info, ok := x86Regs[strings.ToLower(o.Reg.Name)]
	if !ok {
		base.Bugf("codegen: invalid asm register %q", o.Reg.Name)
	}
	isClobber := o.Kind == mir.AsmOpOut && !o.HasPlace
	if !isClobber && !info.operand {
		base.Bugf("codegen: register %q is clobber-only", o.Reg.Name)
	}
	op.class = asmExplicit
	op.reg, op.modeled = info.reg, info.modeled
}

// asmInputValue returns the scalar value of an asm input (rustc
// llvm_fixup_input is the identity for the x86 classes supported here).
func (fx *fnCx) asmInputValue(v operandRef) backend.Value {
	v = fx.loadIfRef(v)
	if v.kind != opImm {
		base.Unsupportedf(fx.span, "codegen: asm input of type %v (only integer, float and thin pointer values are supported)", v.layout.Ty)
	}
	x := v.immediate()
	if x.wide() {
		base.Unsupportedf(fx.span, "codegen: 128-bit asm input of type %v", v.layout.Ty)
	}
	return x.lo
}

// asmOutputPlace records the destination of an asm output, evaluating
// memory places before the asm as rustc does.
func (fx *fnCx) asmOutputPlace(p mir.Place, op *asmOperand) {
	l := fx.layoutOf(fx.placeTy(p))
	if l.BackendRepr.Kind != layout.ReprScalar {
		base.Unsupportedf(fx.span, "codegen: asm output of type %v (only integer, float and thin pointer values are supported)", l.Ty)
	}
	t, wide := scalarType(l.BackendRepr.A, fx.span)
	if wide {
		base.Unsupportedf(fx.span, "codegen: 128-bit asm output of type %v", l.Ty)
	}
	op.place, op.hasOut, op.outL, op.outTy = p, true, l, t
	if lc, ok := p.AsLocal(); ok && fx.locals[lc].kind == localOperand {
		return
	}
	op.dest, op.hasDest = fx.codegenPlace(p), true
}

// allocAsmRegs assigns registers to the register-class operands as LLVM
// does for the constraints rustc emits: an input occupies its register
// while the asm reads its inputs, a late output while it writes its
// outputs, and early outputs and tied in/out operands throughout.
func allocAsmRegs(ops []asmOperand, span base.Span) {
	var busyIn, busyOut [asmNumRegs]bool
	for i := range ops {
		op := &ops[i]
		if op.class != asmExplicit || !op.modeled {
			continue
		}
		switch op.kind {
		case mir.AsmOpIn:
			busyIn[op.reg] = true
		case mir.AsmOpOut:
			busyOut[op.reg] = true
			if !op.late {
				busyIn[op.reg] = true
			}
		case mir.AsmOpInOut:
			busyIn[op.reg], busyOut[op.reg] = true, true
		}
	}
	pick := func(op *asmOperand, free func(backend.Reg) bool) {
		for _, r := range asmClassRegs(op.class) {
			if free(r) {
				op.reg = r
				return
			}
		}
		base.Unsupportedf(span, "codegen: asm! block needs more registers than the backend can assign")
	}
	// Most constrained first: tied and early-clobber operands, then
	// inputs, then late outputs (which may share an input's register).
	for i := range ops {
		op := &ops[i]
		if op.class == asmExplicit || !(op.kind == mir.AsmOpInOut || op.kind == mir.AsmOpOut && !op.late) {
			continue
		}
		pick(op, func(r backend.Reg) bool { return !busyIn[r] && !busyOut[r] })
		busyIn[op.reg], busyOut[op.reg] = true, true
	}
	for i := range ops {
		op := &ops[i]
		if op.class == asmExplicit || op.kind != mir.AsmOpIn {
			continue
		}
		pick(op, func(r backend.Reg) bool { return !busyIn[r] })
		busyIn[op.reg] = true
	}
	for i := range ops {
		op := &ops[i]
		if op.class == asmExplicit || op.kind != mir.AsmOpOut || !op.late {
			continue
		}
		shared := true
		for _, r := range asmClassRegs(op.class) {
			if !busyIn[r] && !busyOut[r] {
				shared = false
				break
			}
		}
		if shared {
			pick(op, func(r backend.Reg) bool { return !busyOut[r] })
		} else {
			pick(op, func(r backend.Reg) bool { return !busyIn[r] && !busyOut[r] })
		}
		busyOut[op.reg] = true
	}
}

// asmClassRegs returns the registers of a register class in allocation
// order.
func asmClassRegs(c asmClass) []backend.Reg {
	switch c {
	case asmXmmReg:
		return backend.AsmXMMs()
	case asmRegAbcd:
		var out []backend.Reg
		for _, r := range backend.AsmGPRs() {
			switch r {
			case backend.RAX, backend.RBX, backend.RCX, backend.RDX:
				out = append(out, r)
			}
		}
		return out
	}
	return backend.AsmGPRs()
}

// asmRegText renders a register operand in the template with its template
// modifier (rustc modifier_to_llvm for x86-64: `reg` and `reg_abcd`
// default to the 64-bit name, `reg_byte` is the low byte, `xmm_reg`
// defaults to the xmm name).
func asmRegText(r backend.Reg, c asmClass, mod rune, att bool, span base.Span) string {
	var s string
	switch c {
	case asmReg, asmRegAbcd:
		switch mod {
		case 0, 'r':
			s = r.Name(64)
		case 'e':
			s = r.Name(32)
		case 'x':
			s = r.Name(16)
		case 'l':
			s = r.Name(8)
		case 'h':
			if c != asmRegAbcd {
				base.Bugf("codegen: asm modifier h on a reg operand")
			}
			s = r.Name(16)[:1] + "h"
		default:
			base.Bugf("codegen: invalid asm modifier %q for a reg operand", mod)
		}
	case asmRegByte:
		if mod != 0 {
			base.Bugf("codegen: invalid asm modifier %q for a reg_byte operand", mod)
		}
		s = r.Name(8)
	case asmXmmReg:
		n := int(r - backend.XMM0)
		switch mod {
		case 0, 'x':
			s = fmt.Sprintf("xmm%d", n)
		case 'y':
			s = fmt.Sprintf("ymm%d", n)
		case 'z':
			s = fmt.Sprintf("zmm%d", n)
		default:
			base.Bugf("codegen: invalid asm modifier %q for an xmm_reg operand", mod)
		}
	default:
		base.Bugf("codegen: register text of class %d", c)
	}
	if att {
		return "%" + s
	}
	return s
}

// asmStubText returns the module assembly of an asm! stub: a hidden
// global function whose body is the rendered template. With alignStack the
// stub moves RSP down by 8 around the template so that it runs with the
// stack 16-byte aligned (RSP is 8 modulo 16 after the call).
func asmStubText(name, body string, att, alignStack bool) string {
	n := escapeSymbolName(name)
	var b strings.Builder
	fmt.Fprintf(&b, "\t.p2align 4\n\t.globl %[1]s\n\t.hidden %[1]s\n\t.type %[1]s, @function\n%[1]s:\n\t.cfi_startproc\n", n)
	if alignStack {
		if att {
			b.WriteString("\tsubq $8, %rsp\n")
		} else {
			b.WriteString("\tsub rsp, 8\n")
		}
		b.WriteString("\t.cfi_adjust_cfa_offset 8\n")
	}
	b.WriteString(body)
	b.WriteString("\n")
	if alignStack {
		if att {
			b.WriteString("\taddq $8, %rsp\n")
		} else {
			b.WriteString("\tadd rsp, 8\n")
		}
		b.WriteString("\t.cfi_adjust_cfa_offset -8\n")
	}
	fmt.Fprintf(&b, "\tret\n\t.cfi_endproc\n\t.size %[1]s, .-%[1]s\n", n)
	return b.String()
}

// asmConstText renders an evaluated const operand (rustc
// asm_const_ptr_clean + asm_const_to_str, and the symbol+offset rendering
// of pointer constants).
func (cx *crateCx) asmConstText(tcx *middle.Ctxt, span base.Span, sc mir.Scalar, t *ty.Ty) string {
	if !sc.IsPtr {
		return asmConstToStr(span, sc.Int, t)
	}
	id := sc.Ptr.Prov.AllocId()
	a := tcx.GlobalAlloc(id)
	switch {
	case a.Kind == mir.GlobalTypeId:
		return strconv.FormatUint(sc.Ptr.Offset, 10)
	case a.Kind == mir.GlobalMemory && a.Memory.Size() == 0:
		return strconv.FormatUint(a.Memory.Align+sc.Ptr.Offset, 10)
	}
	sym, ok := cx.globalAllocTarget(tcx, id, nil, func() string { return "asmconst" })
	if !ok {
		base.Bugf("codegen: asm const pointer without a symbol")
	}
	s := asmSymbolName(span, sym)
	if sc.Ptr.Offset != 0 {
		s += fmt.Sprintf("%+d", int64(sc.Ptr.Offset))
	}
	return s
}

// asmConstToStr formats an integer const operand (rustc asm_const_to_str).
func asmConstToStr(span base.Span, s ty.ScalarInt, t *ty.Ty) string {
	switch t.Kind() {
	case ty.Uint, ty.Ref, ty.RawPtr, ty.FnPtr:
		return s.Data().String()
	case ty.Int:
		return s.Signed().BigSigned().String()
	}
	base.Bugf("codegen: asm const has bad type %v", t)
	return ""
}

// asmSymbolName returns the assembly spelling of a symbol referenced from
// module assembly. Module assembly is a separate object, so the symbol must
// be visible to the linker.
func asmSymbolName(span base.Span, sym *backend.Symbol) string {
	if sym.Linkage() == backend.Local {
		base.Unsupportedf(span, "codegen: assembly referring to the internal symbol %s (module assembly is assembled into a separate object)", sym.Name())
	}
	return escapeSymbolName(sym.Name())
}

// escapeSymbolName quotes a symbol name the assembler would not accept bare
// (rustc escape_symbol_name).
func escapeSymbolName(s string) string {
	plain := s != ""
	for _, c := range []byte(s) {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_' || c == '$' || c == '.') {
			plain = false
			break
		}
	}
	if plain {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range s {
		switch c {
		case '\n':
			b.WriteString("\\\n")
		case '"':
			b.WriteString("\\\"")
		case '\\':
			b.WriteString("\\\\")
		default:
			b.WriteRune(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// renderGlobalTemplate renders the template of module-level assembly:
// placeholders name const and sym operands, whose modifiers are ignored
// (rustc codegen_global_asm).
func renderGlobalTemplate(b *strings.Builder, tmpl []hir.InlineAsmTemplatePiece, ops []string) {
	for _, p := range tmpl {
		if p.IsPlaceholder {
			b.WriteString(ops[p.OperandIdx])
		} else {
			b.WriteString(p.String)
		}
	}
}

// codegenNakedFn emits a naked function as module assembly (rustc
// codegen_naked_asm). The function's symbol was declared by the caller and
// is never defined by the backend: the assembly defines it.
func (cx *crateCx) codegenNakedFn(tcx *middle.Ctxt, inst ty.Instance, sym *backend.Symbol) error {
	span := tcx.DefSpan(inst.DefId())
	body := monoBody(tcx, inst)
	k, ok := body.Block(0).Term().Kind.(*mir.InlineAsm)
	if !ok {
		base.Bugf("codegen: #[naked] function %v does not consist of an asm block", inst)
	}
	ops := make([]string, len(k.Operands))
	for i := range k.Operands {
		ops[i] = cx.nakedOperandText(tcx, &k.Operands[i], span)
	}
	begin, end := nakedPrefixAndSuffix(tcx, inst, sym, span)
	var b strings.Builder
	b.WriteString(begin)
	renderGlobalTemplate(&b, k.Template, ops)
	b.WriteString(end)
	cx.appendAsm(sym.Name(), symbolAsmKey(sym.Name()), b.String(), k.Options&hir.AsmAttSyntax != 0)
	return nil
}

// nakedOperandText renders an operand of a naked function's asm block
// (rustc inline_to_global_operand).
func (cx *crateCx) nakedOperandText(tcx *middle.Ctxt, o *mir.InlineAsmOperand, span base.Span) string {
	switch o.Kind {
	case mir.AsmOpConst:
		v, err := mirutil.ConstEval(tcx, o.Const.Const, codegenEnv, o.Const.Span)
		if err != nil {
			base.Bugf("codegen: naked_asm! const failed to evaluate: %v", err)
		}
		if v.Kind != mir.ConstValScalar {
			base.Bugf("codegen: expected a scalar asm const, got %v", v)
		}
		return cx.asmConstText(tcx, o.Const.Span, v.Scalar, o.Const.Ty())
	case mir.AsmOpSymFn:
		t := o.Const.Ty()
		if t.Kind() != ty.FnDef {
			base.Bugf("codegen: asm sym is not a function: %v", t)
		}
		inst := tcx.ExpectResolveInstance(codegenEnv, t.DefId(), t.Args(), o.Const.Span)
		return asmSymbolName(o.Const.Span, cx.fnSym(tcx, inst, o.Const.Span))
	case mir.AsmOpSymStatic:
		return asmSymbolName(span, cx.staticSym(tcx, o.Def))
	}
	base.Bugf("codegen: invalid operand kind %d for naked_asm!", o.Kind)
	return ""
}

// nakedPrefixAndSuffix returns the directives around a naked function's
// template (rustc prefix_and_suffix for ELF; function sections are on, as
// for rustc's Linux targets).
func nakedPrefixAndSuffix(tcx *middle.Ctxt, inst ty.Instance, sym *backend.Symbol, span base.Span) (string, string) {
	name := sym.Name()
	attrs := tcx.CodegenInstanceAttrs(inst.Def)
	align := attrs.Alignment
	if align == 0 {
		align = 4
	}
	var begin, end strings.Builder
	if attrs.LinkSection != "" {
		fmt.Fprintf(&begin, ".pushsection %s,\"ax\", @progbits\n", attrs.LinkSection)
	} else {
		fmt.Fprintf(&begin, ".pushsection .text.%s,\"ax\", @progbits\n", name)
	}
	fmt.Fprintf(&begin, ".balign %d\n", align)
	switch sym.Linkage() {
	case backend.Global:
		fmt.Fprintf(&begin, ".globl %s\n", name)
	case backend.Weak:
		fmt.Fprintf(&begin, ".weak %s\n", name)
	default:
		base.Unsupportedf(span, "codegen: naked functions may not have internal linkage")
	}
	switch sym.Visibility() {
	case backend.Hidden:
		fmt.Fprintf(&begin, ".hidden %s\n", name)
	case backend.Protected:
		fmt.Fprintf(&begin, ".protected %s\n", name)
	}
	fmt.Fprintf(&begin, ".type %s, @function\n", name)
	fmt.Fprintf(&begin, "%s:\n", name)

	end.WriteString("\n")
	fmt.Fprintf(&end, ".Lfunc_end_%s:\n", name)
	fmt.Fprintf(&end, ".size %s, . - %s\n", name, name)
	end.WriteString(".popsection\n")
	return begin.String(), end.String()
}

// codegenGlobalAsm emits a global_asm! item (rustc base::codegen_global_asm
// + codegen_global_asm of the LLVM backend).
func (cx *crateCx) codegenGlobalAsm(tcx *middle.Ctxt, def base.DefId) {
	item := tcx.HirExpectItem(def)
	ga, ok := item.Kind.(*hir.ItemGlobalAsm)
	if !ok {
		base.Bugf("codegen: global_asm mono item %s is not a global_asm! item", tcx.DefPathDebugStr(def))
	}
	asm := ga.Asm
	ops := make([]string, len(asm.Operands))
	for i, op := range asm.Operands {
		switch o := op.Op.(type) {
		case *hir.AsmConst:
			v, err := tcx.ConstEvalPoly(o.AnonConst.DefId)
			if err != nil {
				base.Bugf("codegen: global_asm! const failed to evaluate: %v", err)
			}
			if v.Kind != mir.ConstValScalar {
				base.Bugf("codegen: expected a scalar asm const, got %v", v)
			}
			t := tcx.Typeck(o.AnonConst.DefId).NodeType(o.AnonConst.HirId)
			ops[i] = cx.asmConstText(tcx, op.Span, v.Scalar, t)
		case *hir.AsmSymFn:
			t := tcx.Typeck(def).ExprTy(o.Expr)
			if t.Kind() != ty.FnDef {
				base.Bugf("codegen: asm sym is not a function: %v", t)
			}
			inst := tcx.ExpectResolveInstance(codegenEnv, t.DefId(), t.Args(), o.Expr.Span)
			ops[i] = asmSymbolName(op.Span, cx.fnSym(tcx, inst, op.Span))
		case *hir.AsmSymStatic:
			ops[i] = asmSymbolName(op.Span, cx.staticSym(tcx, o.DefId))
		default:
			base.Bugf("codegen: invalid operand type %T for global_asm!", op.Op)
		}
	}
	var b strings.Builder
	renderGlobalTemplate(&b, asm.Template, ops)
	cx.appendAsm(fmt.Sprintf("global_asm.%016x", tcx.DefPathHash(def)), cx.globalAsmKey(def), b.String(), asm.Options&hir.AsmAttSyntax != 0)
}

// spanInCore reports whether span lies in a source file of `core`: the
// core::arch cpuid functions keep their asm! spans when the MIR inliner
// copies them into callers such as std_detect.
func (fx *fnCx) spanInCore(span base.Span) bool {
	sm := fx.tcx.Sess().Sources
	if sm == nil || span.IsDummy() {
		return false
	}
	f := sm.File(span.Lo)
	return f != nil && fx.tcx.CrateName(f.Krate) == "core"
}

// cpuidIntel and cpuidAtt emulate `cpuid` as an x86-64 baseline CPU
// (design §3): leaf 0 reports maximum basic leaf 1 and vendor
// "GenuineIntel"; leaf 1 reports EDX = fpu, tsc, cx8, cmov, mmx, fxsr, sse,
// sse2 and ECX = 0 (no sse3 and up, no xsave/osxsave); leaf 0x80000000
// reports no extended leaves; every other leaf reads as zeros. Dispatch
// uses jecxz and lea only, which leave the flags alone, so
// options(preserves_flags) still holds; ECX is an output of cpuid and
// serves as scratch.
const (
	cpuidIntel = `mov ecx, eax
jecxz 7770f
lea ecx, [rax - 1]
jecxz 7771f
lea ecx, [rax - 0x80000000]
jecxz 7772f
mov eax, 0
mov ebx, 0
mov ecx, 0
mov edx, 0
jmp 7779f
7770:
mov eax, 1
mov ebx, 0x756e6547
mov edx, 0x49656e69
mov ecx, 0x6c65746e
jmp 7779f
7771:
mov eax, 0x000306a9
mov ebx, 0
mov ecx, 0
mov edx, 0x07808111
jmp 7779f
7772:
mov eax, 0x80000000
mov ebx, 0
mov ecx, 0
mov edx, 0
7779:`
	cpuidAtt = `movl %eax, %ecx
jecxz 7770f
leal -1(%rax), %ecx
jecxz 7771f
leal -0x80000000(%rax), %ecx
jecxz 7772f
movl $0, %eax
movl $0, %ebx
movl $0, %ecx
movl $0, %edx
jmp 7779f
7770:
movl $1, %eax
movl $0x756e6547, %ebx
movl $0x49656e69, %edx
movl $0x6c65746e, %ecx
jmp 7779f
7771:
movl $0x000306a9, %eax
movl $0, %ebx
movl $0, %ecx
movl $0x07808111, %edx
jmp 7779f
7772:
movl $0x80000000, %eax
movl $0, %ebx
movl $0, %ecx
movl $0, %edx
7779:`
)

// replaceCpuid replaces each `cpuid` instruction of a core::arch asm!
// template by the baseline emulation above, so runtime feature detection
// sees exactly the x86-64 baseline (consistent with the empty
// cfg!(target_feature) set and the trap stubs of beyond-baseline
// #[target_feature] functions), whether or not the cpuid functions were
// inlined.
func replaceCpuid(text string, att bool) string {
	emu := cpuidIntel
	if att {
		emu = cpuidAtt
	}
	lines := strings.Split(text, "\n")
	changed := false
	for i, l := range lines {
		stmts := strings.Split(l, ";")
		for j, st := range stmts {
			if strings.EqualFold(strings.TrimSpace(st), "cpuid") {
				stmts[j] = emu
				changed = true
			}
		}
		lines[i] = strings.Join(stmts, "\n")
	}
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}

// asmUnwindTarget returns the landing pad of an asm! block that may unwind
// (options(may_unwind) under panic=unwind), nil otherwise.
func (fx *fnCx) asmUnwindTarget(k *mir.InlineAsm) *backend.Block {
	if k.Options&hir.AsmMayUnwind == 0 {
		return nil
	}
	return fx.unwindTarget(k.Unwind, true)
}
