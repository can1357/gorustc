package codegen

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// crateCx is the state shared by all functions of one codegen run (rustc
// CodegenCx, minus everything LLVM-specific). It is safe for concurrent
// use: the module serializes declarations, the caches are sync.Maps.
type crateCx struct {
	m *backend.Module
	// unwind is panic=unwind: unwind edges become invokes.
	unwind bool
	// trace selects functions whose codegen is traced (see trace.go).
	trace traceSet
	// keepStacks records the Go stack of item failures (library images).
	keepStacks bool

	tlsMu sync.Mutex // serializes the creation of TLS accessors

	// personality is the program's own definition of the EH personality
	// routine (std's rust_eh_personality), set after declarations; nil
	// when the program does not define it.
	personality *backend.Symbol

	sigs sync.Map // *layout.FnAbi -> *backend.Signature
	// fileNames caches locationFileName.
	fileNames sync.Map // fileNameKey -> string
	allocs    sync.Map // *mir.Allocation -> *allocSym (immutable memory)
	// mutAllocs maps mutable allocations to their symbols by id;
	// mutNames (under defMu) are the names given out.
	mutAllocs sync.Map // mir.AllocId -> *allocSym
	mutNames  map[string]bool

	defMu   sync.Mutex
	defined map[string]bool // data symbols defined so far (dedup by name)

	// Module assembly is buffered and appended sorted by key at the end,
	// so that the assembly object does not depend on worker scheduling.
	asmMu  sync.Mutex
	asm    []asmChunk
	asmSeq map[base.DefId]int // global_asm items in definition order
}

// asmChunk is one buffered piece of module assembly.
type asmChunk struct {
	unit string
	key  string
	text string
	att  bool
}

// appendAsm buffers module assembly under a deterministic key.
// unit names the item the assembly belongs to (backend.Module.AppendAsm):
// the owning symbol for per-item assembly, a stable key for global_asm!.
func (cx *crateCx) appendAsm(unit, key, text string, att bool) {
	text = stripLineComments(text)
	cx.asmMu.Lock()
	cx.asm = append(cx.asm, asmChunk{unit: unit, key: key, text: text, att: att})
	cx.asmMu.Unlock()
}

// stripLineComments removes `//` comments (outside string literals) from
// assembly text: LLVM's assembler, which Rust's asm! templates are written
// for, accepts them, but GNU as on x86 does not.
func stripLineComments(text string) string {
	if !strings.Contains(text, "//") {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	inStr, esc, skip := false, false, false
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case c == '\n':
			skip, inStr, esc = false, false, false
		case skip:
			continue
		case inStr:
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
		case c == '"':
			inStr = true
		case c == '/' && i+1 < len(text) && text[i+1] == '/':
			skip = true
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// globalAsmKey orders global_asm! items first, in definition order.
func (cx *crateCx) globalAsmKey(def base.DefId) string {
	return fmt.Sprintf("0:%09d", cx.asmSeq[def])
}

// symbolAsmKey orders assembly belonging to a symbol (asm stubs, naked
// functions) after global_asm!, by name.
func symbolAsmKey(name string) string { return "1:" + name }

// flushAsm appends the buffered assembly to the module in key order.
func (cx *crateCx) flushAsm() {
	sort.Slice(cx.asm, func(i, j int) bool { return cx.asm[i].key < cx.asm[j].key })
	for _, c := range cx.asm {
		cx.m.AppendAsm(c.unit, c.text, c.att)
	}
	cx.asm = nil
}

// allocSym is the data symbol of one interned allocation.
type allocSym struct {
	once sync.Once
	sym  *backend.Symbol
}

func newCrateCx(m *backend.Module, unwind bool) *crateCx {
	return &crateCx{m: m, unwind: unwind, asmSeq: map[base.DefId]int{}, mutNames: map[string]bool{}, defined: map[string]bool{}, trace: newTraceSet()}
}

// signature returns the backend signature of fa (cached per FnAbi; FnAbi
// query results are memoized, so the pointer identifies the ABI).
func (cx *crateCx) signature(fa *layout.FnAbi, span base.Span) *backend.Signature {
	if s, ok := cx.sigs.Load(fa); ok {
		return s.(*backend.Signature)
	}
	s, _ := cx.sigs.LoadOrStore(fa, newSignature(fa, span))
	return s.(*backend.Signature)
}

// fnAbiOfInstance returns the ABI of a monomorphic instance.
func fnAbiOfInstance(tcx *middle.Ctxt, inst ty.Instance, span base.Span, extra ...*ty.Ty) *layout.FnAbi {
	fa, err := tcx.FnAbiOfInstance(codegenEnv, inst, extra...)
	if err != nil {
		base.Unsupportedf(span, "codegen: ABI of %v: %v", inst, err)
	}
	return fa
}

// linkageOf maps a mono-item linkage to the backend's.
func linkageOf(l mir.Linkage) backend.Linkage {
	switch l {
	case mir.LinkageInternal:
		return backend.Local
	case mir.LinkageExternal, mir.LinkageAvailableExternally, mir.LinkageCommon:
		return backend.Global
	}
	return backend.Weak
}

// visibilityOf maps a mono-item visibility to the backend's.
func visibilityOf(v mir.Visibility) backend.Visibility {
	switch v {
	case mir.VisibilityHidden:
		return backend.Hidden
	case mir.VisibilityProtected:
		return backend.Protected
	}
	return backend.Default
}

// declareMonoFn declares the symbol of a function mono item before any
// function body refers to it, so that the definition's linkage wins.
func (cx *crateCx) declareMonoFn(tcx *middle.Ctxt, inst ty.Instance, data mir.MonoItemData) *backend.Symbol {
	name := tcx.SymbolName(inst)
	sig, _ := cx.instanceSignature(tcx, inst, tcx.DefSpan(inst.DefId()))
	vis := visibilityOf(data.Visibility)
	link := linkageOf(data.Linkage)
	if link == backend.Local {
		vis = backend.Default
	}
	return cx.m.DeclareFunc(name, sig, link, vis)
}

// customSig is the backend signature of `extern "custom"` functions: they
// have no Rust-visible calling convention (naked asm bodies only, never
// called from Rust code), so they are declared as void C functions whose
// address may be taken.
var customSig = backend.NewSignature(backend.CCall, nil, nil, false)

// isCustomAbi reports whether inst is an `extern "custom"` function.
func isCustomAbi(tcx *middle.Ctxt, inst ty.Instance) bool {
	if inst.Def.Tag != ty.InstItem && inst.Def.Tag != ty.InstReifyShim {
		return false
	}
	switch tcx.DefKind(inst.Def.Def) {
	case base.DefFn, base.DefAssocFn:
		return tcx.FnSig(inst.Def.Def).Abi() == ty.AbiCustom
	}
	return false
}

// instanceSignature returns the backend signature of inst and its FnAbi
// (nil for `extern "custom"` functions, which have none).
func (cx *crateCx) instanceSignature(tcx *middle.Ctxt, inst ty.Instance, span base.Span) (*backend.Signature, *layout.FnAbi) {
	if isCustomAbi(tcx, inst) {
		return customSig, nil
	}
	fa := fnAbiOfInstance(tcx, inst, span)
	return cx.signature(fa, span), fa
}

// fnSym returns the symbol of a function instance referenced from code or
// data: the predeclared definition of a mono item, or an import (foreign
// functions; weak imports for `#[linkage = "extern_weak"]`).
func (cx *crateCx) fnSym(tcx *middle.Ctxt, inst ty.Instance, span base.Span) *backend.Symbol {
	name := tcx.SymbolName(inst)
	if s := cx.m.Lookup(name); s != nil && s.IsFunc() {
		return s
	}
	switch inst.Def.Tag {
	case ty.InstIntrinsic, ty.InstLlvmIntrinsic, ty.InstVirtual:
		base.Bugf("codegen: taking the address of %v", inst)
	}
	sig, _ := cx.instanceSignature(tcx, inst, span)
	link := backend.Global
	if inst.Def.Tag == ty.InstItem {
		if a := tcx.CodegenFnAttrs(inst.Def.Def); a.ImportLinkage == middle.LinkageExternalWeak || a.Linkage == middle.LinkageExternalWeak {
			link = backend.Weak
		}
	}
	return cx.m.DeclareFunc(name, sig, link, backend.Default)
}

// cFunc returns the C-ABI function symbol name: the module's own
// definition when the program defines it (compiler_builtins and libm
// routines are weak, hidden mono items when compiler_builtins is linked),
// else an import.
func (cx *crateCx) cFunc(name string, sig *backend.Signature) *backend.Symbol {
	if s := cx.m.Lookup(name); s != nil && s.IsFunc() {
		if s.Signature().Conv != backend.CCall {
			base.Bugf("codegen: runtime routine %s is defined with the %v convention", name, s.Signature().Conv)
		}
		return s
	}
	return cx.m.DeclareFunc(name, sig, backend.Global, backend.Default)
}

// staticSym returns the data symbol of a static: the module's definition
// for statics of the program, an import for foreign statics, and for
// `#[linkage = "extern_weak"]` foreign statics the internal pointer cell
// holding the (possibly null) address of the weak symbol (rustc
// check_and_apply_linkage).
func (cx *crateCx) staticSym(tcx *middle.Ctxt, def base.DefId) *backend.Symbol {
	if tcx.IsThreadLocalStatic(def) {
		base.Unsupportedf(tcx.DefSpan(def), "codegen: the address of a #[thread_local] static used as a link-time constant")
	}
	attrs := tcx.CodegenFnAttrs(def)
	if !tcx.IsForeignItem(def) {
		name := tcx.SymbolName(ty.Instance{Def: ty.Item(def)})
		if s := cx.m.Lookup(name); s != nil {
			return s
		}
		// Not a mono item of this run: an import (defined elsewhere).
		return cx.m.DeclareData(name, backend.Global, backend.Default)
	}
	name := attrs.SymbolName
	if name == "" {
		name = tcx.ItemName(def)
	}
	switch attrs.ImportLinkage {
	case middle.LinkageNone, middle.LinkageExternal:
		return cx.m.DeclareData(name, backend.Global, backend.Default)
	case middle.LinkageExternalWeak:
		target := cx.m.DeclareData(name, backend.Weak, backend.Default)
		cell := cx.m.DeclareData("_rust_extern_with_linkage_"+name, backend.Global, backend.Hidden)
		cx.defineOnce(cell, backend.DataDef{Size: 8, Align: 8, Relocs: []backend.DataReloc{{Offset: 0, Target: target}}})
		return cell
	}
	base.Unsupportedf(tcx.DefSpan(def), "codegen: #[linkage] %d on foreign static %s", attrs.ImportLinkage, name)
	return nil
}

// defineOnce defines a data symbol unless it already is.
func (cx *crateCx) defineOnce(sym *backend.Symbol, d backend.DataDef) {
	cx.defMu.Lock()
	if cx.defined[sym.Name()] {
		cx.defMu.Unlock()
		return
	}
	cx.defined[sym.Name()] = true
	cx.defMu.Unlock()
	if err := cx.m.DefineData(sym, d); err != nil {
		base.Bugf("codegen: %v", err)
	}
}

// globalAllocTarget returns the symbol a pointer with provenance id points
// into; ok is false for TypeId pseudo-allocations, whose pointers carry
// the hash bytes in their offset and are emitted as plain integers.
//
// hint names the referrer (the referencing symbol and offset); it names
// mutable allocations, which are never shared (rustc emits them as
// distinct globals: nested statics, `&mut` in static initializers). It is
// called only when such an allocation is first named.
//
// owner is the item whose data references the allocation (nil when none
// is known); a mutable allocation is emitted inside its unit.
func (cx *crateCx) globalAllocTarget(tcx *middle.Ctxt, id mir.AllocId, owner *backend.Symbol, hint func() string) (*backend.Symbol, bool) {
	a := tcx.GlobalAlloc(id)
	switch a.Kind {
	case mir.GlobalFunction:
		return cx.fnSym(tcx, a.Instance, base.Span{}), true
	case mir.GlobalStatic:
		return cx.staticSym(tcx, a.Def), true
	case mir.GlobalVTable:
		p, has := a.Preds.Principal()
		vid := tcx.VtableAllocation(a.Ty, p, has)
		return cx.allocSymbol(tcx, tcx.GlobalAlloc(vid).Memory), true
	case mir.GlobalMemory:
		if a.Memory.Mutability == ty.Mut {
			return cx.mutAllocSymbol(tcx, id, a.Memory, owner, hint), true
		}
		return cx.allocSymbol(tcx, a.Memory), true
	}
	return nil, false
}

// zstAllocBase returns, for a zero-sized memory allocation, the dangling
// address its pointers use (its alignment): rustc gives zero-sized
// allocations no storage (scalar_to_backend).
func zstAllocBase(tcx *middle.Ctxt, id mir.AllocId) (uint64, bool) {
	a := tcx.GlobalAlloc(id)
	if a.Kind == mir.GlobalMemory && a.Memory.Size() == 0 {
		return a.Memory.Align, true
	}
	return 0, false
}

// mutAllocSymbol returns the data symbol of a mutable allocation, one per
// AllocId (interning makes equal mutable allocations share one
// *Allocation, so they cannot be keyed by contents). The name is derived
// from the first referrer, which keeps it deterministic.
func (cx *crateCx) mutAllocSymbol(tcx *middle.Ctxt, id mir.AllocId, a *mir.Allocation, owner *backend.Symbol, hintFn func() string) *backend.Symbol {
	e, ok := cx.mutAllocs.Load(id)
	if !ok {
		e, _ = cx.mutAllocs.LoadOrStore(id, new(allocSym))
	}
	as := e.(*allocSym)
	as.once.Do(func() {
		hint := hintFn()
		cx.defMu.Lock()
		name := "mut." + hint
		for i := 1; cx.mutNames[name]; i++ {
			name = fmt.Sprintf("mut.%s.%d", hint, i)
		}
		cx.mutNames[name] = true
		cx.defMu.Unlock()
		sym := cx.m.DeclareData(name, backend.Global, backend.Hidden)
		if owner != nil {
			cx.m.SetOwner(sym, owner)
		}
		b, relocs := cx.allocData(tcx, a, name, owner)
		cx.defineOnce(sym, backend.DataDef{
			Bytes:    b,
			Size:     max(int64(len(b)), 1),
			Align:    int64(max(a.Align, 1)),
			Writable: true,
			Relocs:   relocs,
		})
		as.sym = sym
	})
	return as.sym
}

// allocData converts an allocation to data contents: bytes (uninitialized
// bytes are zero) and relocations for its pointers (rustc
// const_alloc_to_llvm).
// owner names the allocation's own symbol (the hint of what it points to).
func (cx *crateCx) allocData(tcx *middle.Ctxt, a *mir.Allocation, owner string, ownerSym *backend.Symbol) ([]byte, []backend.DataReloc) {
	if len(a.Provenance.Bytes) != 0 {
		base.Unsupportedf(base.Span{}, "codegen: allocation with byte-wise pointer fragments")
	}
	b := append([]byte(nil), a.Bytes...)
	a.Init.Runs(0, a.Size(), func(s, e uint64, init bool) bool {
		if !init {
			clear(b[s:e])
		}
		return true
	})
	var relocs []backend.DataReloc
	a.RelocationIter(func(off uint64, prov mir.CtfeProvenance, addend uint64) {
		if base, ok := zstAllocBase(tcx, prov.AllocId()); ok {
			binary.LittleEndian.PutUint64(b[off:], base+addend)
			return
		}
		sym, ok := cx.globalAllocTarget(tcx, prov.AllocId(), ownerSym, func() string { return owner + "." + strconv.FormatUint(off, 10) })
		if !ok {
			return // TypeId: the bytes already hold the value
		}
		clear(b[off : off+8])
		relocs = append(relocs, backend.DataReloc{Offset: int64(off), Target: sym, Addend: int64(addend)})
	})
	return b, relocs
}

// allocSymbol returns the data symbol of an interned allocation, defining
// it on first use. Identical read-only allocations share one symbol: the
// name is a hash of the contents and relocation targets.
func (cx *crateCx) allocSymbol(tcx *middle.Ctxt, a *mir.Allocation) *backend.Symbol {
	e, ok := cx.allocs.Load(a)
	if !ok {
		e, _ = cx.allocs.LoadOrStore(a, new(allocSym))
	}
	as := e.(*allocSym)
	as.once.Do(func() {
		raw := sha256.Sum256(a.Bytes)
		b, relocs := cx.allocData(tcx, a, "anon"+hex.EncodeToString(raw[:8]), nil)
		h := sha256.New()
		var hdr [17]byte
		binary.LittleEndian.PutUint64(hdr[:], a.Align)
		binary.LittleEndian.PutUint64(hdr[8:], uint64(len(b)))
		hdr[16] = byte(a.Mutability)
		h.Write(hdr[:])
		h.Write(b)
		for _, r := range relocs {
			var rb [16]byte
			binary.LittleEndian.PutUint64(rb[:], uint64(r.Offset))
			binary.LittleEndian.PutUint64(rb[8:], uint64(r.Addend))
			h.Write(rb[:])
			h.Write([]byte(r.Target.Name()))
			h.Write([]byte{0})
		}
		name := "anon." + hex.EncodeToString(h.Sum(nil)[:16])
		sym := cx.m.DeclareData(name, backend.Global, backend.Hidden)
		cx.defineOnce(sym, backend.DataDef{
			Bytes:    b,
			Size:     max(int64(len(b)), 1),
			Align:    int64(max(a.Align, 1)),
			Writable: a.Mutability == ty.Mut,
			Relocs:   relocs,
		})
		as.sym = sym
	})
	return as.sym
}
