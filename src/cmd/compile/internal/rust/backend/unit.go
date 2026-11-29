package backend

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"slices"

	"cmd/compile/internal/rust/codec"
	"cmd/internal/obj"
	"cmd/internal/objabi"
)

// This file defines per-item relocatable units: the form in which compiled
// functions and defined data leave the backend, for the in-process linker
// (Module.Units), for the instance cache (ExportItem, ImportItem) and for
// the module's own ELF object (WriteObject).

// Unit is one relocatable item: a function or a datum with the data it
// owns. Its contents depend neither on other units nor on the artifact:
// every reference to a symbol defined outside the unit is a relocation by
// name, and code addresses such symbols through the GOT or PLT (the linker
// relaxes references that turn out local).
type Unit struct {
	Name       string
	Kind       UnitKind
	Linkage    Linkage
	Visibility Visibility
	// Section is an explicit section name (link_section), or "" for the
	// default of the kind.
	Section  string
	Align    uint32
	Bytes    []byte // contents; functions: machine code
	Size     uint64 // ≥ len(Bytes); the rest is zero
	Writable bool   // data: written at run time
	ZeroInit bool   // data: all zero (no Bytes, no Relocs; .bss)
	Relocs   []Reloc

	// Functions: the call-frame instructions of the function's FDE (what
	// follows its augmentation data, unpadded, for a CIE as written by
	// AppendCIE) and, for functions with landing pads, the LSDA (call-site
	// offsets relative to the function start, no relocations) and the
	// personality routine.
	CFI         []byte
	LSDA        []byte
	Personality string

	// Locals are data owned by the unit, sorted by name: Go-generated
	// constants and jump tables, and data given an owner with SetOwner.
	// Their names are scoped to the unit, which resolves its relocations
	// against them first.
	Locals []Unit
	// WeakRefs are names the unit references that bind weakly when
	// undefined, sorted.
	WeakRefs []string
	// Asm is module-level assembly owned by the unit (see AppendAsm), in
	// append order.
	Asm []AsmBlock
}

// UnitKind distinguishes code, data and assembly-only units.
type UnitKind uint8

const (
	UnitFunc UnitKind = iota + 1
	UnitData
	UnitAsm // only Asm (global_asm! blocks)
)

// Reloc is a relocation in a unit's Bytes.
type Reloc struct {
	Off    uint32
	Type   RelocType
	Target string
	Addend int64
}

// RelocType is an R_X86_64 relocation type.
type RelocType uint32

// Relocation types the backend emits (R_X86_64 numbering).
const (
	RelocAbs64        RelocType = 1
	RelocPC32         RelocType = 2
	RelocPLT32        RelocType = 4
	RelocREXGOTPCRELX RelocType = 42
)

// AsmBlock is a block of module-level assembly.
type AsmBlock struct {
	Text string
	ATT  bool // AT&T syntax; Intel (as in asm!) otherwise
	// Shared blocks define symbols named by their contents (register
	// adapters); several units may carry the same one, and an artifact
	// assembles each distinct shared block once.
	Shared bool
}

// SetOwner makes data symbol s part of owner's unit: it is emitted,
// exported and imported with owner. It must be called before s is defined.
func (m *Module) SetOwner(s, owner *Symbol) {
	if s.m != m || owner.m != m || s.kind != symData {
		bugf("SetOwner: %s is not a data symbol of this module", s.name)
	}
	if s.defined.Load() {
		bugf("SetOwner: %s is already defined", s.name)
	}
	m.mu.Lock()
	s.owner = owner
	m.mu.Unlock()
}

// funcUnit converts the assembled code of fb's function into its unit,
// without the attributes that redeclarations may still change (filled in
// by Units).
func (fb *FunctionBuilder) funcUnit(eh *ehInfo, saved []savedReg) (*Unit, error) {
	m, ls := fb.m, fb.sym.lsym
	u := &Unit{Name: fb.sym.name, Kind: UnitFunc, Bytes: ls.P, Size: uint64(len(ls.P))}
	var sp []spRange
	if pcsp := ls.Func().Pcln.Pcsp; pcsp != nil {
		var err error
		if sp, err = decodePCSP(pcsp.P); err != nil {
			return nil, fmt.Errorf("%s: %v", u.Name, err)
		}
	}
	pushesBP := len(ls.P) > 0 && ls.P[0] == 0x55 // push %rbp
	u.CFI = appendCFI(nil, sp, pushesBP, saved)
	if eh != nil {
		u.LSDA = appendLSDA(nil, eh.sites, int64(len(ls.P)))
		u.Personality = eh.personality.name
	}
	locals := map[string]bool{}
	var err error
	m.mu.Lock()
	u.Relocs, err = m.convertRelocs(u, ls.R, locals)
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	slices.SortFunc(u.Locals, func(a, b Unit) int { return cmp.Compare(a.Name, b.Name) })
	ls.P, ls.R, ls.Extra = nil, nil, nil
	return u, nil
}

// convertRelocs converts Go relocations into unit relocations, adding the
// private symbols they reference (constants, jump tables) to u.Locals.
// m.mu must be held.
func (m *Module) convertRelocs(u *Unit, rs []obj.Reloc, locals map[string]bool) ([]Reloc, error) {
	var out []Reloc
	for i := range rs {
		r := &rs[i]
		if r.Siz == 0 {
			continue // marker relocations (R_CALLIND, ...)
		}
		if r.Sym == nil {
			return nil, fmt.Errorf("%s: relocation of type %v without symbol", u.Name, r.Type)
		}
		ur := Reloc{Off: uint32(r.Off)}
		switch {
		case r.Type == objabi.R_CALL && r.Siz == 4:
			ur.Type, ur.Addend = RelocPLT32, r.Add-4
		case r.Type == objabi.R_PCREL && r.Siz == 4:
			ur.Type, ur.Addend = RelocPC32, r.Add-4
		case r.Type == objabi.R_GOTPCREL && r.Siz == 4:
			ur.Type, ur.Addend = RelocREXGOTPCRELX, r.Add-4
		case r.Type == objabi.R_ADDR && r.Siz == 8:
			ur.Type, ur.Addend = RelocAbs64, r.Add
		default:
			return nil, fmt.Errorf("%s: unsupported relocation %v (size %d) to %s", u.Name, r.Type, r.Siz, r.Sym.Name)
		}
		if s := m.byLSym[r.Sym]; s != nil {
			ur.Target = s.name
		} else {
			if !r.Sym.Static() && !r.Sym.ContentAddressable() && !r.Sym.Local() {
				return nil, fmt.Errorf("%s: relocation to unknown symbol %s", u.Name, r.Sym.Name)
			}
			ur.Target = r.Sym.Name
			if !locals[r.Sym.Name] {
				locals[r.Sym.Name] = true
				if err := m.addAuxLocal(u, r.Sym, locals); err != nil {
					return nil, err
				}
			}
		}
		out = append(out, ur)
	}
	return out, nil
}

// addAuxLocal adds the private Go-generated symbol ls to u.Locals.
func (m *Module) addAuxLocal(u *Unit, ls *obj.LSym, locals map[string]bool) error {
	l := Unit{Name: ls.Name, Kind: UnitData, Linkage: Local, Align: 8, Bytes: ls.P,
		Size: uint64(max(ls.Size, int64(len(ls.P))))}
	// Locals are appended before their relocations are converted, which
	// may add further locals.
	u.Locals = append(u.Locals, l)
	i := len(u.Locals) - 1
	rs, err := m.convertRelocs(u, ls.R, locals)
	if err != nil {
		return err
	}
	u.Locals[i].Relocs = rs
	return nil
}

// dataUnit returns the unit of defined data symbol s. m.mu must be held.
func (m *Module) dataUnit(s *Symbol) Unit {
	d := s.data
	u := Unit{Name: s.name, Kind: UnitData, Linkage: s.linkage, Visibility: s.vis, Section: d.Section,
		Align: uint32(d.Align), Bytes: d.Bytes, Size: uint64(d.Size), Writable: d.Writable, ZeroInit: d.ZeroInit}
	for _, r := range d.Relocs {
		u.Relocs = append(u.Relocs, Reloc{Off: uint32(r.Offset), Type: RelocAbs64, Target: m.resolved(r.Target).name, Addend: r.Addend})
	}
	return u
}

// resolved returns the symbol s stands for (a data import replaced by a
// function resolves to the function). m.mu must be held.
func (m *Module) resolved(s *Symbol) *Symbol {
	if r := m.byLSym[s.lsym]; r != nil {
		return r
	}
	return s
}

// Units returns the module's units, sorted by name: every finished or
// imported function, every defined datum not owned by another unit, and
// assembly-only units. All FunctionBuilders must have finished.
func (m *Module) Units() ([]*Unit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.asmMu.Lock()
	defer m.asmMu.Unlock()
	byName := map[string]*Unit{}
	var out []*Unit
	add := func(u *Unit) {
		byName[u.Name] = u
		out = append(out, u)
	}
	owned := map[*Symbol][]*Symbol{}
	for _, s := range m.order {
		switch {
		case s.kind == symFunc && s.defined.Load():
			if imp := m.imported[s.name]; imp != nil {
				add(imp)
				continue
			}
			fu := m.funcUnits[s]
			if fu == nil {
				return nil, fmt.Errorf("function %s was started but not finished", s.name)
			}
			u := *fu
			u.Linkage, u.Visibility, u.Section = s.linkage, s.vis, s.sectionName()
			u.Align = uint32(max(int64(funcAlign), s.align.Load()))
			add(&u)
		case s.kind == symData && s.data != nil:
			if s.owner != nil {
				owned[s.owner] = append(owned[s.owner], s)
				continue
			}
			u := m.dataUnit(s)
			add(&u)
		case s.kind == symData && m.imported[s.name] != nil:
			add(m.imported[s.name])
		}
	}
	for owner, ss := range owned {
		u := byName[owner.name]
		if u == nil || m.imported[owner.name] != nil {
			return nil, fmt.Errorf("data %s is owned by %s, which is not defined in this module", ss[0].name, owner.name)
		}
		for _, s := range ss {
			u.Locals = append(u.Locals, m.dataUnit(s))
		}
		slices.SortFunc(u.Locals, func(a, b Unit) int { return cmp.Compare(a.Name, b.Name) })
	}
	for _, c := range m.asm {
		if m.imported[c.unit] != nil {
			continue // carried by the imported unit
		}
		u := byName[c.unit]
		if u == nil {
			u = &Unit{Name: c.unit, Kind: UnitAsm}
			add(u)
		}
		u.Asm = append(u.Asm, c.AsmBlock)
	}
	for _, u := range out {
		if m.imported[u.Name] == nil {
			u.WeakRefs = m.weakRefs(u)
		}
	}
	slices.SortFunc(out, func(a, b *Unit) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// weakRefs returns the names u references that are declared Weak and not
// defined in the module. m.mu must be held.
func (m *Module) weakRefs(u *Unit) []string {
	var out []string
	scan := func(rs []Reloc) {
		for _, r := range rs {
			if s := m.syms[r.Target]; s != nil && s.linkage == Weak && !s.defined.Load() && !slices.Contains(out, r.Target) {
				out = append(out, r.Target)
			}
		}
	}
	scan(u.Relocs)
	for i := range u.Locals {
		scan(u.Locals[i].Relocs)
	}
	slices.Sort(out)
	return out
}

// unitFormat is the version of ExportItem's encoding.
const unitFormat = 1

// ExportItem returns the encoded unit of function or data symbol s, which
// must be defined in the module (functions: finished) and not owned by
// another unit. All FunctionBuilders must have finished.
func (m *Module) ExportItem(s *Symbol) ([]byte, error) {
	units, err := m.Units()
	if err != nil {
		return nil, err
	}
	i, ok := slices.BinarySearchFunc(units, s.name, func(u *Unit, n string) int { return cmp.Compare(u.Name, n) })
	if !ok || units[i].Kind == UnitAsm {
		return nil, fmt.Errorf("ExportItem: %s is not a defined unit of the module", s.name)
	}
	return EncodeUnit(nil, units[i]), nil
}

// ImportItem decodes a unit encoded by ExportItem (or EncodeUnit) and adds
// it to the module as the definition of its symbol, which it declares and
// returns (nil for an assembly-only unit). The unit's contents refer into
// b, which must not change afterwards. Functions are declared without
// signature; a later DeclareFunc supplies it.
func (m *Module) ImportItem(b []byte) (*Symbol, error) {
	u, err := DecodeUnit(b)
	if err != nil {
		return nil, err
	}
	var s *Symbol
	switch u.Kind {
	case UnitAsm:
		for _, a := range u.Asm {
			m.appendAsm(u.Name, a.Shared, a.Text, a.ATT)
		}
		return nil, nil
	case UnitFunc:
		s = m.declare(u.Name, symFunc, nil, u.Linkage, u.Visibility)
	case UnitData:
		s = m.declare(u.Name, symData, nil, u.Linkage, u.Visibility)
	default:
		return nil, fmt.Errorf("ImportItem: %s: unit of kind %d", u.Name, u.Kind)
	}
	if !s.defined.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("ImportItem: %s is already defined", u.Name)
	}
	m.mu.Lock()
	if m.imported == nil {
		m.imported = map[string]*Unit{}
	}
	m.imported[u.Name] = u
	m.mu.Unlock()
	for _, a := range u.Asm {
		m.appendAsm(u.Name, a.Shared, a.Text, a.ATT)
	}
	return s, nil
}

// EncodeUnit appends the encoding of u to dst.
func EncodeUnit(dst []byte, u *Unit) []byte {
	var w codec.Writer
	w.Byte(unitFormat)
	encodeUnit(&w, u)
	if len(dst) == 0 {
		return w.Bytes()
	}
	return append(dst, w.Bytes()...)
}

func encodeUnit(w *codec.Writer, u *Unit) {
	w.String(u.Name)
	w.Byte(byte(u.Kind))
	w.Byte(byte(u.Linkage))
	w.Byte(byte(u.Visibility))
	w.String(u.Section)
	w.Uvarint(uint64(u.Align))
	w.Blob(u.Bytes)
	w.Uvarint(u.Size)
	w.Bool(u.Writable)
	w.Bool(u.ZeroInit)
	w.Int(len(u.Relocs))
	for _, r := range u.Relocs {
		w.Uvarint(uint64(r.Off))
		w.Uvarint(uint64(r.Type))
		w.String(r.Target)
		w.Varint(r.Addend)
	}
	w.Blob(u.CFI)
	w.Blob(u.LSDA)
	w.String(u.Personality)
	w.Int(len(u.Locals))
	for i := range u.Locals {
		encodeUnit(w, &u.Locals[i])
	}
	w.Int(len(u.WeakRefs))
	for _, n := range u.WeakRefs {
		w.String(n)
	}
	w.Int(len(u.Asm))
	for _, a := range u.Asm {
		w.String(a.Text)
		w.Bool(a.ATT)
		w.Bool(a.Shared)
	}
}

// DecodeUnit decodes a unit encoded by EncodeUnit. Its byte slices refer
// into b.
func DecodeUnit(b []byte) (u *Unit, err error) {
	defer func() {
		if e, ok := recover().(*codec.Error); ok {
			u, err = nil, fmt.Errorf("corrupt unit: %v", e)
		} else if e != nil {
			panic(e)
		}
	}()
	r := codec.NewReader(b)
	if v := r.Byte(); v != unitFormat {
		return nil, fmt.Errorf("unit format %d, want %d", v, unitFormat)
	}
	u = new(Unit)
	decodeUnit(r, u)
	if !r.Done() {
		return nil, fmt.Errorf("corrupt unit %s: %d trailing bytes", u.Name, len(b)-r.Pos())
	}
	return u, nil
}

func decodeUnit(r *codec.Reader, u *Unit) {
	u.Name = r.String()
	u.Kind = UnitKind(r.Byte())
	u.Linkage = Linkage(r.Byte())
	u.Visibility = Visibility(r.Byte())
	u.Section = r.String()
	u.Align = uint32(r.Uvarint())
	u.Bytes = nilIfEmpty(r.Blob())
	u.Size = r.Uvarint()
	u.Writable = r.Bool()
	u.ZeroInit = r.Bool()
	if n := r.Int(); n > 0 {
		u.Relocs = make([]Reloc, n)
		for i := range u.Relocs {
			rl := &u.Relocs[i]
			rl.Off = uint32(r.Uvarint())
			rl.Type = RelocType(r.Uvarint())
			rl.Target = r.String()
			rl.Addend = r.Varint()
		}
	}
	u.CFI = nilIfEmpty(r.Blob())
	u.LSDA = nilIfEmpty(r.Blob())
	u.Personality = r.String()
	if n := r.Int(); n > 0 {
		u.Locals = make([]Unit, n)
		for i := range u.Locals {
			decodeUnit(r, &u.Locals[i])
		}
	}
	if n := r.Int(); n > 0 {
		u.WeakRefs = make([]string, n)
		for i := range u.WeakRefs {
			u.WeakRefs[i] = r.String()
		}
	}
	if n := r.Int(); n > 0 {
		u.Asm = make([]AsmBlock, n)
		for i := range u.Asm {
			u.Asm[i] = AsmBlock{Text: r.String(), ATT: r.Bool(), Shared: r.Bool()}
		}
	}
}

func nilIfEmpty(b []byte) []byte {
	if len(b) == 0 {
		return nil
	}
	return b
}

// unitVerify (GORUSTC_UNIT_VERIFY=1) makes WriteObject check that every
// unit survives ExportItem/ImportItem: the object written from the
// imported units of a fresh module must be byte-identical.
var unitVerify = os.Getenv("GORUSTC_UNIT_VERIFY") == "1"

// verifyUnits checks that exporting and importing units gives the same
// object.
func (m *Module) verifyUnits(units []*Unit) error {
	_, err := m.reimport(units)
	return err
}

// reimport returns a fresh module holding units exported from m and
// imported again, after checking that it writes the same object as m.
func (m *Module) reimport(units []*Unit) (*Module, error) {
	m2 := NewModule(m.opts)
	for _, u := range units {
		if _, err := m2.ImportItem(EncodeUnit(nil, u)); err != nil {
			return nil, fmt.Errorf("unit verify: %v", err)
		}
	}
	var direct, imported bytes.Buffer
	if err := m.writeUnits(&direct, units); err != nil {
		return nil, err
	}
	units2, err := m2.Units()
	if err != nil {
		return nil, fmt.Errorf("unit verify: %v", err)
	}
	if err := m2.writeUnits(&imported, units2); err != nil {
		return nil, fmt.Errorf("unit verify: writing imported units: %v", err)
	}
	if !bytes.Equal(direct.Bytes(), imported.Bytes()) {
		return nil, fmt.Errorf("unit verify: object of imported units differs (%d vs %d bytes)", imported.Len(), direct.Len())
	}
	if m.AsmSource() != m2.AsmSource() {
		return nil, fmt.Errorf("unit verify: assembly of imported units differs")
	}
	return m2, nil
}
