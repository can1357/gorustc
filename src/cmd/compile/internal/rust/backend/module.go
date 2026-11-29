package backend

import (
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"

	"cmd/internal/obj"
	"cmd/internal/objabi"
)

// Options configures a Module.
type Options struct {
	// DumpSSA is a comma-separated list of function names ("*" for all)
	// whose SSA is printed before and after compilation, followed by the
	// generated assembly. The GORUSTC_SSADUMP environment variable has the
	// same effect.
	DumpSSA string
	// DumpWriter receives dumps (default os.Stderr).
	DumpWriter io.Writer
	// SharedSections puts all functions in .text and all data in .data,
	// .rodata, .data.rel.ro and .bss. By default, as with rustc, every
	// function and data symbol (and every compiler-generated constant or
	// jump table) gets its own section (.text.<name>, .rodata.<name>, ...)
	// so that the linker can drop unreferenced ones with --gc-sections.
	// Symbols with an explicit section are not affected.
	SharedSections bool
	// Personality is the name of the default personality routine of
	// functions with landing pads (for Rust, "rust_eh_personality").
	Personality string
	// OptimizeSSA runs Go's optimizing SSA passes (CSE, prove, nil-check,
	// branch and phi optimizations, fusing, dead-store and dead-auto
	// elimination, memory combining, phi tightening, likely-branch layout,
	// loop rotation, empty-block trimming). By default only the passes
	// needed for correct code run (those Go runs at -N): gorustc optimizes
	// for compile speed, not for the speed of the code.
	OptimizeSSA bool
	// Assembler is the command assembling module-level assembly (default
	// "cc", run as "cc -c -x assembler -o out.o in.s").
	Assembler string
}

// personalitySig is the signature personality routines are declared with
// when only named in Options (the backend only takes their address).
var personalitySig = &Signature{Conv: CCall, Params: []Param{Scalar(I32), Scalar(I32), Scalar(I64), Scalar(Ptr), Scalar(Ptr)}, Results: []Type{I32}}

// Module is one compilation unit: a set of declared symbols, the function
// and data definitions among them, emitted as one ELF relocatable object.
// Declarations, definitions and FunctionBuilders may be used from many
// goroutines concurrently; WriteObject must run after all of them finished.
type Module struct {
	opts Options

	mu        sync.Mutex
	syms      map[string]*Symbol
	order     []*Symbol // declaration order
	byLSym    map[*obj.LSym]*Symbol
	funcUnits map[*Symbol]*Unit // finished functions (attributes filled in by Units)
	imported  map[string]*Unit  // units added by ImportItem
	nextAux   int

	asmMu sync.Mutex
	asm   []asmChunk // module-level assembly (AppendAsm)
}

// testOptimizeSSA makes every module use Options.OptimizeSSA (set by
// tests of the optimizing pipeline).
var testOptimizeSSA bool

// NewModule returns an empty module.
func NewModule(opts Options) *Module {
	initGo()
	if testOptimizeSSA {
		opts.OptimizeSSA = true
	}
	return &Module{opts: opts, syms: make(map[string]*Symbol), byLSym: make(map[*obj.LSym]*Symbol)}
}

type symKind uint8

const (
	symFunc symKind = iota + 1
	symData
)

// Symbol is a function or data symbol declared in a Module. A declared but
// undefined symbol is an import resolved by the linker.
type Symbol struct {
	m       *Module
	name    string
	kind    symKind
	sig     *Signature
	linkage Linkage
	vis     Visibility
	lsym    *obj.LSym

	defined atomic.Bool
	section atomic.Pointer[string]
	align   atomic.Int64 // minimum code alignment set by SetAlign
	data    *DataDef     // set by DefineData
	owner   *Symbol      // unit the data belongs to (SetOwner)
}

// Name returns the symbol's linker name.
func (s *Symbol) Name() string { return s.name }

// Signature returns the signature of a function symbol (nil for data).
func (s *Symbol) Signature() *Signature { return s.sig }

// IsFunc reports whether s is a function symbol.
func (s *Symbol) IsFunc() bool { return s.kind == symFunc }

// Linkage returns the symbol's linkage.
func (s *Symbol) Linkage() Linkage { return s.linkage }

// Visibility returns the symbol's visibility, merged over all its
// declarations so far.
func (s *Symbol) Visibility() Visibility {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.vis
}

// visRank orders visibilities from least to most constraining.
func visRank(v Visibility) int {
	switch v {
	case Hidden:
		return 2
	case Protected:
		return 1
	}
	return 0
}

// describeDecl describes a conflicting redeclaration for diagnostics.
func describeDecl(s *Symbol, kind symKind, sig *Signature, link Linkage) string {
	what := func(k symKind, sig *Signature, l Linkage) string {
		d := "data"
		if k == symFunc {
			d = "function " + sig.Conv.String()
		}
		if l == Local {
			d = "local " + d
		}
		return d
	}
	return fmt.Sprintf("declared as %s, redeclared as %s", what(s.kind, s.sig, s.linkage), what(kind, sig, link))
}

// SetSection places a function symbol's code in the named section (for
// example ".text.unlikely" or ".init" code). It must be called before the
// function is finished. Data symbols take their section from DataDef.
func (s *Symbol) SetSection(name string) { s.section.Store(&name) }

// SetAlign makes a function's code start at a multiple of n bytes, a power
// of two (rustc's #[rustc_align]). Functions are 16-byte aligned by
// default; smaller values have no effect. It must be called before the
// object is written.
func (s *Symbol) SetAlign(n int64) {
	if s.kind != symFunc {
		bugf("SetAlign on data symbol %s (data alignment comes from DataDef)", s.name)
	}
	if n <= 0 || n&(n-1) != 0 {
		bugf("SetAlign(%d) on %s: alignment must be a power of two", n, s.name)
	}
	for {
		old := s.align.Load()
		if n <= old || s.align.CompareAndSwap(old, n) {
			return
		}
	}
}

func (s *Symbol) sectionName() string {
	if p := s.section.Load(); p != nil {
		return *p
	}
	return ""
}

// DeclareFunc declares (or returns the existing declaration of) a function
// symbol.
//
// A name may be declared several times, for example once by its definition
// and once by an import of the same symbol (extern blocks naming a local
// #[no_mangle] item). Redeclarations must agree on the kind of symbol
// (function or data), on the calling convention, and on whether the symbol
// is Local. Visibilities merge to the most constraining one (Hidden, then
// Protected, then Default), as the linker would merge them across objects.
// Between Global and Weak the first declaration wins, so definitions
// should be declared before other references to them.
//
// A function may also be declared as data (an extern static naming it,
// used for its address): DeclareData then returns the function symbol, and
// a data symbol declared earlier and not defined is replaced by the
// function (references to it resolve to the function).
func (m *Module) DeclareFunc(name string, sig *Signature, link Linkage, vis Visibility) *Symbol {
	if sig == nil {
		bugf("DeclareFunc %s: nil signature", name)
	}
	return m.declare(name, symFunc, sig, link, vis)
}

// DeclareData declares (or returns the existing declaration of) a data
// symbol. Redeclarations follow the rules of DeclareFunc.
func (m *Module) DeclareData(name string, link Linkage, vis Visibility) *Symbol {
	return m.declare(name, symData, nil, link, vis)
}

// Lookup returns the symbol declared under name, or nil.
func (m *Module) Lookup(name string) *Symbol {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.syms[name]
}

func (m *Module) declare(name string, kind symKind, sig *Signature, link Linkage, vis Visibility) *Symbol {
	if name == "" {
		bugf("declaring a symbol with an empty name")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.syms[name]; s != nil {
		if (s.linkage == Local) != (link == Local) || (kind == symFunc && s.kind == symFunc && s.sig != nil && sig != nil && s.sig.Conv != sig.Conv) ||
			(s.kind != kind && link == Local) {
			bugf("conflicting redeclaration of %s (%s)", name, describeDecl(s, kind, sig, link))
		}
		if s.kind == symFunc && s.sig == nil && kind == symFunc && sig != nil {
			// An imported function (ImportItem) gets its signature.
			s.sig = sig
			s.lsym.SetABI(sig.Conv.objABI())
		}
		if s.kind == symData && kind == symFunc {
			// A data import of a function (an extern static naming
			// it, like std's weak! symbols) declared before the
			// function: the function replaces it.
			if s.defined.Load() {
				bugf("conflicting redeclaration of %s (%s)", name, describeDecl(s, kind, sig, link))
			}
			return m.replaceDataImport(s, sig, link, vis)
		}
		// A data declaration of a function symbol (kind == symData,
		// s.kind == symFunc) is an import of its address: it resolves
		// to the function, which cannot be defined as data.
		// Merge like the linker merges an import with a definition in
		// another object: the most constraining visibility wins; between
		// Global and Weak the first declaration's binding is kept.
		if visRank(vis) > visRank(s.vis) {
			s.vis = vis
		}
		return s
	}
	s := m.newSymbol(name, kind, sig, link, vis)
	m.syms[name] = s
	m.order = append(m.order, s)
	return s
}

// replaceDataImport replaces the undefined data symbol d by a function
// symbol of the same name. d's LSym, which code may already reference,
// resolves to the function from now on; d itself can no longer be defined.
// m.mu must be held.
func (m *Module) replaceDataImport(d *Symbol, sig *Signature, link Linkage, vis Visibility) *Symbol {
	if visRank(d.vis) > visRank(vis) {
		vis = d.vis
	}
	s := m.newSymbol(d.name, symFunc, sig, link, vis)
	m.syms[d.name] = s
	m.byLSym[d.lsym] = s
	for i, o := range m.order {
		if o == d {
			m.order[i] = s
		}
	}
	return s
}

// newSymbol creates a symbol and its LSym. m.mu must be held.
func (m *Module) newSymbol(name string, kind symKind, sig *Signature, link Linkage, vis Visibility) *Symbol {
	s := &Symbol{m: m, name: name, kind: kind, sig: sig, linkage: link, vis: vis}
	ls := &obj.LSym{Name: name}
	if kind == symFunc {
		ls.Type = objabi.STEXT
		if sig != nil {
			ls.SetABI(sig.Conv.objABI())
		}
		ls.Set(obj.AttrNoSplit, true)
	} else {
		// Never SRODATA: the SSA optimizer would fold loads from
		// read-only symbols using contents that may not be defined yet.
		ls.Type = objabi.SDATA
	}
	// Symbols are never marked local: code addresses every symbol through
	// the GOT (calls through the PLT), and the linker relaxes the
	// references to local definitions. That way code does not depend on
	// the linkage or visibility of what it references, nor on which unit
	// defines it (see Unit).
	s.lsym = ls
	m.byLSym[ls] = s
	return s
}

// DataDef is the definition of a data symbol.
type DataDef struct {
	// Bytes are the initial contents; the rest of Size is zero.
	Bytes []byte
	// Size is the total size; 0 means len(Bytes).
	Size int64
	// Align is the alignment (a power of two; 0 means 1).
	Align int64
	// Writable places the symbol in writable memory.
	Writable bool
	// ZeroInit places the symbol in a NOBITS section (.bss, or a custom
	// section); Bytes and Relocs must be empty.
	ZeroInit bool
	// Section overrides the section name (for example ".init_array").
	Section string
	// Relocs are 8-byte absolute addresses stored in the contents.
	Relocs []DataReloc
}

// DataReloc stores the address of Target plus Addend as an 8-byte value at
// Offset of the containing data symbol.
type DataReloc struct {
	Offset int64
	Target *Symbol
	Addend int64
}

// DefineData defines the contents of a data symbol declared in m.
func (m *Module) DefineData(sym *Symbol, d DataDef) error {
	if sym.m != m || sym.kind != symData {
		return fmt.Errorf("DefineData: %s is not a data symbol of this module", sym.name)
	}
	if d.Size == 0 {
		d.Size = int64(len(d.Bytes))
	}
	if d.Size < int64(len(d.Bytes)) {
		return fmt.Errorf("DefineData %s: size %d smaller than contents (%d bytes)", sym.name, d.Size, len(d.Bytes))
	}
	if d.Align == 0 {
		d.Align = 1
	}
	if d.Align&(d.Align-1) != 0 {
		return fmt.Errorf("DefineData %s: alignment %d is not a power of two", sym.name, d.Align)
	}
	if d.ZeroInit && (len(d.Relocs) > 0 || !allZero(d.Bytes)) {
		return fmt.Errorf("DefineData %s: zero-initialized data with contents", sym.name)
	}
	for _, r := range d.Relocs {
		if r.Offset < 0 || r.Offset+8 > d.Size {
			return fmt.Errorf("DefineData %s: relocation at %d out of range", sym.name, r.Offset)
		}
		if r.Target == nil || r.Target.m != m {
			return fmt.Errorf("DefineData %s: relocation target of another module", sym.name)
		}
	}
	dd := d
	dd.Bytes = append([]byte(nil), d.Bytes...)
	dd.Relocs = append([]DataReloc(nil), d.Relocs...)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.syms[sym.name] != sym {
		return fmt.Errorf("DefineData: %s was redeclared as a function", sym.name)
	}
	if !sym.defined.CompareAndSwap(false, true) {
		return fmt.Errorf("DefineData: %s defined twice", sym.name)
	}
	sym.data = &dd
	return nil
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// savedReg is the stack location (offset from the CFA) where a function
// keeps its caller's value of a callee-saved register (DWARF number dw).
type savedReg struct {
	dw     uint8
	cfaOff int64
}

// ehInfo describes the landing pads of a function for its LSDA.
type ehInfo struct {
	personality *Symbol
	sites       []callSite // invoke calls
}

// callSite is an invoke call at [start, end) whose landing pad is at pad;
// catch selects a catch-all clause instead of a cleanup.
type callSite struct {
	start, end, pad int64
	catch           bool
}

// addFunc records the unit of a finished function.
func (m *Module) addFunc(sym *Symbol, u *Unit) {
	m.mu.Lock()
	if m.funcUnits == nil {
		m.funcUnits = map[*Symbol]*Unit{}
	}
	m.funcUnits[sym] = u
	m.mu.Unlock()
}

// WriteObjectFile writes the module's object to the named file.
func (m *Module) WriteObjectFile(path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := m.WriteObject(f); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
