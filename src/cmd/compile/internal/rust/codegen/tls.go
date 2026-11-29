package codegen

import (
	"fmt"
	"strings"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// This file implements `#[thread_local]` statics with native ELF TLS
// (rustc: thread-local LLVM globals, `Rvalue::ThreadLocalRef`).
//
// The backend's object writer has no TLS sections, so thread-local
// statics are defined in module assembly (`.tdata`/`.tbss`, STT_TLS), and
// their addresses are computed by one hidden module-assembly accessor per
// symbol, called with the C convention, that contains the canonical
// x86-64 general-dynamic sequence (`__tls_get_addr`): correct in
// executables and shared objects alike, and relaxed by the linker to the
// local-exec / initial-exec forms in executables.

// tlsSymbolName returns the linker symbol of a thread-local static.
func tlsSymbolName(tcx *middle.Ctxt, def base.DefId) string {
	if tcx.IsForeignItem(def) {
		if n := tcx.CodegenFnAttrs(def).SymbolName; n != "" {
			return n
		}
		return tcx.ItemName(def)
	}
	return tcx.MonoItemSymbolName(mir.MonoStaticItem(def))
}

// tlsAccessorName returns the name of the address accessor of a TLS
// symbol.
func tlsAccessorName(sym string) string { return sym + ".tls_addr" }

// tlsAccessor returns the accessor function of the TLS symbol of def,
// emitting it on first use.
func (cx *crateCx) tlsAccessor(tcx *middle.Ctxt, def base.DefId) *backend.Symbol {
	sym := tlsSymbolName(tcx, def)
	name := tlsAccessorName(sym)
	if s := cx.m.Lookup(name); s != nil {
		return s
	}
	cx.tlsMu.Lock()
	defer cx.tlsMu.Unlock()
	if s := cx.m.Lookup(name); s != nil {
		return s
	}
	sig := backend.NewSignature(backend.CCall, nil, []backend.Type{backend.Ptr}, false)
	if cx.isImported(name) {
		// Imported from the instance cache with an entry using it.
		return cx.m.DeclareFunc(name, sig, backend.Global, backend.Hidden)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\t.globl %s\n\t.hidden %s\n\t.type %s, @function\n\t.p2align 4\n%s:\n", name, name, name, name)
	b.WriteString("\t.cfi_startproc\n\tsubq $8, %rsp\n\t.cfi_adjust_cfa_offset 8\n")
	fmt.Fprintf(&b, "\t.byte 0x66\n\tleaq %s@tlsgd(%%rip), %%rdi\n\t.value 0x6666\n\trex64\n\tcall __tls_get_addr@PLT\n", sym)
	b.WriteString("\taddq $8, %rsp\n\t.cfi_adjust_cfa_offset -8\n\tret\n\t.cfi_endproc\n")
	fmt.Fprintf(&b, "\t.size %s, .-%s\n", name, name)
	cx.appendAsm(name, symbolAsmKey(name), b.String(), true)
	return cx.m.DeclareFunc(name, sig, backend.Global, backend.Hidden)
}

// threadLocalAddr returns the address of the current thread's instance of
// the thread-local static def.
func (fx *fnCx) threadLocalAddr(def base.DefId) backend.Value {
	return fx.fb.Call(fx.cx.tlsAccessor(fx.tcx, def))[0]
}

// defineThreadLocalStatic emits a `#[thread_local]` static into the TLS
// sections of module assembly.
func (cx *crateCx) defineThreadLocalStatic(tcx *middle.Ctxt, def base.DefId, data mir.MonoItemData) {
	alloc, err := tcx.EvalStaticInitializer(def)
	if err != nil {
		base.Unsupportedf(tcx.DefSpan(def), "codegen: static initializer failed: %v", err)
	}
	attrs := tcx.CodegenFnAttrs(def)
	if attrs.LinkSection != "" {
		base.Unsupportedf(tcx.DefSpan(def), "codegen: #[link_section] on a #[thread_local] static")
	}
	sym := tlsSymbolName(tcx, def)
	b, relocs := cx.allocData(tcx, alloc, sym, nil)
	size := max(len(b), 1)
	align := max(alloc.Align, attrs.Alignment, 1)
	var out strings.Builder
	zero := len(relocs) == 0 && allZeroBytes(b)
	if zero {
		fmt.Fprintf(&out, "\t.section .tbss.%s,\"awT\",@nobits\n", sym)
	} else {
		fmt.Fprintf(&out, "\t.section .tdata.%s,\"awT\",@progbits\n", sym)
	}
	switch linkageOf(data.Linkage) {
	case backend.Local:
	case backend.Weak:
		fmt.Fprintf(&out, "\t.weak %s\n", sym)
	default:
		fmt.Fprintf(&out, "\t.globl %s\n", sym)
	}
	if linkageOf(data.Linkage) != backend.Local {
		switch visibilityOf(data.Visibility) {
		case backend.Hidden:
			fmt.Fprintf(&out, "\t.hidden %s\n", sym)
		case backend.Protected:
			fmt.Fprintf(&out, "\t.protected %s\n", sym)
		}
	}
	fmt.Fprintf(&out, "\t.type %s, @tls_object\n\t.size %s, %d\n\t.p2align %d\n%s:\n", sym, sym, size, log2(align), sym)
	if zero {
		fmt.Fprintf(&out, "\t.zero %d\n", size)
	} else {
		writeAsmData(&out, b, relocs)
		if len(b) == 0 {
			out.WriteString("\t.zero 1\n")
		}
	}
	cx.appendAsm(sym, symbolAsmKey(sym), out.String(), true)
}

// writeAsmData renders data bytes with 8-byte relocations as assembler
// directives.
func writeAsmData(out *strings.Builder, b []byte, relocs []backend.DataReloc) {
	off := 0
	flush := func(end int) {
		for off < end {
			n := min(end-off, 16)
			out.WriteString("\t.byte ")
			for i := range n {
				if i > 0 {
					out.WriteByte(',')
				}
				fmt.Fprintf(out, "%d", b[off+i])
			}
			out.WriteByte('\n')
			off += n
		}
	}
	for _, r := range relocs {
		flush(int(r.Offset))
		if r.Addend != 0 {
			fmt.Fprintf(out, "\t.quad %s%+d\n", r.Target.Name(), r.Addend)
		} else {
			fmt.Fprintf(out, "\t.quad %s\n", r.Target.Name())
		}
		off += 8
	}
	flush(len(b))
}

// log2 returns the base-2 logarithm of a power of two.
func log2(n uint64) int {
	k := 0
	for n > 1 {
		n >>= 1
		k++
	}
	return k
}

// threadLocalRefOperand evaluates `ThreadLocalRef(def)` to a pointer
// operand of type t.
func (fx *fnCx) threadLocalRefOperand(def base.DefId, t *ty.Ty) operandRef {
	return immOperand(single(fx.threadLocalAddr(def)), fx.layoutOf(t))
}
