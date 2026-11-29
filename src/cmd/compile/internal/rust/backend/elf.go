package backend

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
)

// This file writes the module as an x86-64 ELF relocatable object.

const funcAlign = 16

type elfSection struct {
	name    string
	typ     elfSectionType
	flags   elfSectionFlag
	align   int64
	data    bytes.Buffer // contents (see put)
	ref     []byte       // contents referenced instead of copied (see put)
	size    int64        // for NOBITS
	relocs  []elfReloc
	index   int // section header index
	relaIdx int
	sym     *elfSym // section symbol, if referenced
}

// sectionSym returns the STT_SECTION symbol of s.
func (ow *objWriter) sectionSym(s *elfSection) *elfSym {
	if s.sym == nil {
		s.sym = ow.newSym(elfSym{bind: elfSTB_LOCAL, typ: elfSTT_SECTION, sec: s, defined: true, used: true, section: true})
	}
	return s.sym
}

type elfReloc struct {
	off    int64
	sym    *elfSym
	typ    elfR_X86_64
	addend int64
}

type elfSym struct {
	name    string
	section bool // STT_SECTION symbol of sec
	bind    elfSymBind
	typ     elfSymType
	vis     elfSymVis
	sec     *elfSection // nil: undefined
	value   int64
	size    int64
	index   int
	defined bool
	used    bool
}

type objWriter struct {
	m        *Module
	sections []*elfSection
	byName   map[string]*elfSection
	syms     map[string]*elfSym // symbols by name (units and undefined references)
	order    []*elfSym

	secSlab []elfSection // allocation chunks
	symSlab []elfSym
}

// writerSlab is the number of sections or symbols allocated at a time.
const writerSlab = 256

func (ow *objWriter) newSection() *elfSection {
	if len(ow.secSlab) == 0 {
		ow.secSlab = make([]elfSection, writerSlab)
	}
	s := &ow.secSlab[0]
	ow.secSlab = ow.secSlab[1:]
	return s
}

func (ow *objWriter) newSym(es elfSym) *elfSym {
	if len(ow.symSlab) == 0 {
		ow.symSlab = make([]elfSym, writerSlab)
	}
	p := &ow.symSlab[0]
	ow.symSlab = ow.symSlab[1:]
	*p = es
	ow.order = append(ow.order, p)
	return p
}

// WriteObject writes the module as an ELF relocatable object to w. All
// FunctionBuilders of the module must have finished.
func (m *Module) WriteObject(w io.Writer) error {
	units, err := m.Units()
	if err != nil {
		return err
	}
	if unitVerify {
		if err := m.verifyUnits(units); err != nil {
			return err
		}
	}
	return m.writeUnits(w, units)
}

// writeUnits writes units as an ELF relocatable object to w.
func (m *Module) writeUnits(w io.Writer, units []*Unit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ow := &objWriter{m: m, byName: map[string]*elfSection{}, syms: make(map[string]*elfSym, len(units))}
	if err := ow.layout(units); err != nil {
		return err
	}
	bw := bufio.NewWriter(w)
	if err := ow.write(bw); err != nil {
		return err
	}
	return bw.Flush()
}

func (ow *objWriter) section(name string, typ elfSectionType, flags elfSectionFlag) (*elfSection, error) {
	if s := ow.byName[name]; s != nil {
		if s.typ != typ || s.flags != flags {
			return nil, fmt.Errorf("section %s used with conflicting types or flags", name)
		}
		return s, nil
	}
	s := ow.newSection()
	s.name, s.typ, s.flags, s.align = name, typ, flags, 1
	ow.byName[name] = s
	ow.sections = append(ow.sections, s)
	return s, nil
}

// sectionKind derives the ELF type of a section from its name.
func sectionType(name string, nobits bool) elfSectionType {
	switch {
	case nobits || strings.HasPrefix(name, ".bss") || strings.HasPrefix(name, ".tbss"):
		return elfSHT_NOBITS
	case strings.HasPrefix(name, ".init_array"):
		return elfSHT_INIT_ARRAY
	case strings.HasPrefix(name, ".fini_array"):
		return elfSHT_FINI_ARRAY
	case strings.HasPrefix(name, ".preinit_array"):
		return elfSHT_PREINIT_ARRAY
	case strings.HasPrefix(name, ".note"):
		return elfSHT_NOTE
	}
	return elfSHT_PROGBITS
}

// Section contents live in data, except that while a section holds a
// single chunk (as most do, with one function or datum per section), the
// chunk is referenced from ref instead of being copied.

// len returns the size of s's contents.
func (s *elfSection) len() int64 { return int64(len(s.ref) + s.data.Len()) }

// bytes returns s's contents.
func (s *elfSection) bytes() []byte {
	if s.ref != nil {
		return s.ref
	}
	return s.data.Bytes()
}

// put appends b, which must not change until the object is written.
func (s *elfSection) put(b []byte) {
	if s.ref == nil && s.data.Len() == 0 {
		s.ref = b
		return
	}
	s.spill()
	s.data.Write(b)
}

// spill moves a referenced chunk into the buffer before further appends.
func (s *elfSection) spill() {
	if s.ref != nil {
		s.data.Write(s.ref)
		s.ref = nil
	}
}

var zeroBytes [256]byte

// zeros appends n zero bytes.
func (s *elfSection) zeros(n int64) {
	if n == 0 {
		return
	}
	s.spill()
	for n > 0 {
		k := min(n, int64(len(zeroBytes)))
		s.data.Write(zeroBytes[:k])
		n -= k
	}
}

// pad appends fill bytes up to a multiple of align.
func (s *elfSection) pad(align int64, fill byte) {
	for s.len()%align != 0 {
		s.spill()
		s.data.WriteByte(fill)
	}
}

func (ow *objWriter) layout(units []*Unit) error {
	// Define every unit's symbol first, so that references resolve to
	// definitions regardless of order.
	for _, u := range units {
		if u.Kind == UnitAsm {
			continue
		}
		ow.syms[u.Name] = ow.newSym(unitSym(u))
	}
	var fdes []fdeInfo
	for _, u := range units {
		switch u.Kind {
		case UnitFunc:
			scope, err := ow.emitLocals(u)
			if err != nil {
				return err
			}
			name := u.Section
			if name == "" {
				name = ".text"
				if !ow.m.opts.SharedSections {
					name = ".text." + u.Name
				}
			}
			sec, err := ow.section(name, elfSHT_PROGBITS, elfSHF_ALLOC|elfSHF_EXECINSTR)
			if err != nil {
				return err
			}
			align := int64(max(u.Align, 1))
			sec.align = max(sec.align, align)
			sec.pad(align, 0xcc)
			base := sec.len()
			sec.put(u.Bytes)
			es := ow.syms[u.Name]
			es.sec, es.value, es.size, es.defined = sec, base, int64(len(u.Bytes)), true
			ow.addRelocs(sec, base, u, u.Relocs, scope)
			fdes = append(fdes, fdeInfo{sec, base, u})
		case UnitData:
			scope, err := ow.emitLocals(u)
			if err != nil {
				return err
			}
			if err := ow.emitData(u, ow.syms[u.Name], u, scope); err != nil {
				return err
			}
		}
	}
	if err := ow.ehFrame(fdes); err != nil {
		return err
	}
	for _, es := range ow.order {
		if es.defined || !es.used {
			continue
		}
		if s := ow.m.syms[es.name]; s != nil && s.linkage == Local {
			return fmt.Errorf("local symbol %s is referenced but not defined", es.name)
		}
	}
	return nil
}

// unitSym returns the ELF symbol of a unit (before placement).
func unitSym(u *Unit) elfSym {
	es := elfSym{name: u.Name, typ: elfSTT_OBJECT}
	if u.Kind == UnitFunc {
		es.typ = elfSTT_FUNC
	}
	switch u.Linkage {
	case Local:
		es.bind = elfSTB_LOCAL
	case Global:
		es.bind = elfSTB_GLOBAL
	case Weak:
		es.bind = elfSTB_WEAK
	}
	switch u.Visibility {
	case Hidden:
		es.vis = elfSTV_HIDDEN
	case Protected:
		es.vis = elfSTV_PROTECTED
	}
	return es
}

// emitLocals places the data owned by u and returns the scope u's
// relocations resolve in first.
func (ow *objWriter) emitLocals(u *Unit) (map[string]*elfSym, error) {
	if len(u.Locals) == 0 {
		return nil, nil
	}
	scope := make(map[string]*elfSym, len(u.Locals))
	for i := range u.Locals {
		l := &u.Locals[i]
		es := ow.newSym(unitSym(l))
		scope[l.Name] = es
		if l.Linkage != Local {
			ow.syms[l.Name] = es
		}
	}
	for i := range u.Locals {
		l := &u.Locals[i]
		if err := ow.emitData(l, scope[l.Name], u, scope); err != nil {
			return nil, err
		}
	}
	return scope, nil
}

// emitData places datum d, whose ELF symbol is es, as part of unit u.
func (ow *objWriter) emitData(d *Unit, es *elfSym, u *Unit, scope map[string]*elfSym) error {
	name := d.Section
	nobits := false
	if name == "" {
		switch {
		case d.ZeroInit && d.Writable:
			name, nobits = ".bss", true
		case d.Writable:
			name = ".data"
		case len(d.Relocs) > 0:
			name = ".data.rel.ro"
		default:
			name = ".rodata"
		}
		if !ow.m.opts.SharedSections {
			name += "." + d.Name
		}
	} else {
		nobits = d.ZeroInit
	}
	typ := sectionType(name, nobits)
	flags := elfSHF_ALLOC
	if d.Writable || len(d.Relocs) > 0 && name != ".data.rel.ro" && !strings.HasPrefix(name, ".data.rel.ro.") ||
		typ == elfSHT_INIT_ARRAY || typ == elfSHT_FINI_ARRAY || typ == elfSHT_PREINIT_ARRAY || typ == elfSHT_NOBITS {
		flags |= elfSHF_WRITE
	}
	if strings.HasPrefix(name, ".data.rel.ro") {
		flags |= elfSHF_WRITE // relocated at load time, then made read-only (RELRO)
	}
	sec, err := ow.section(name, typ, flags)
	if err != nil {
		return fmt.Errorf("data %s: %v", d.Name, err)
	}
	align := int64(max(d.Align, 1))
	sec.align = max(sec.align, align)
	es.sec, es.size, es.defined = sec, int64(d.Size), true
	if typ == elfSHT_NOBITS {
		sec.size = (sec.size + align - 1) &^ (align - 1)
		es.value = sec.size
		sec.size += int64(d.Size)
		return nil
	}
	sec.pad(align, 0)
	es.value = sec.len()
	sec.put(d.Bytes)
	sec.zeros(int64(d.Size) - int64(len(d.Bytes)))
	ow.addRelocs(sec, es.value, u, d.Relocs, scope)
	return nil
}

// addRelocs adds the relocations rs of unit u's contents placed at base in
// sec.
func (ow *objWriter) addRelocs(sec *elfSection, base int64, u *Unit, rs []Reloc, scope map[string]*elfSym) {
	for _, r := range rs {
		ts := ow.ref(r.Target, u, scope)
		sec.relocs = append(sec.relocs, elfReloc{off: base + int64(r.Off), sym: ts, typ: elfR_X86_64(r.Type), addend: r.Addend})
	}
}

// ref returns the ELF symbol a relocation of unit u to name refers to:
// one of u's locals, a unit of the object, or an undefined symbol.
func (ow *objWriter) ref(name string, u *Unit, scope map[string]*elfSym) *elfSym {
	es := scope[name]
	if es == nil {
		es = ow.syms[name]
	}
	if es == nil {
		es = ow.newSym(elfSym{name: name, bind: elfSTB_GLOBAL})
		ow.syms[name] = es
	}
	if !es.defined && es.sec == nil && slices.Contains(u.WeakRefs, name) {
		es.bind = elfSTB_WEAK
	}
	es.used = true
	return es
}

type fdeInfo struct {
	sec  *elfSection
	base int64
	u    *Unit
}

// ehFrame emits the .eh_frame section describing every function's frame
// and, for functions with landing pads, their LSDAs in .gcc_except_table.
func (ow *objWriter) ehFrame(fdes []fdeInfo) error {
	if len(fdes) == 0 {
		return nil
	}
	eh, err := ow.section(".eh_frame", shtX86_64Unwind, elfSHF_ALLOC)
	if err != nil {
		return err
	}
	eh.align = 8
	var b, except []byte
	b, _ = AppendCIE(b, false)
	plainCIE := 0
	persCIE := map[string]int{}
	var exceptSec *elfSection
	for _, f := range fdes {
		cie := plainCIE
		u := f.u
		hasLSDA := u.LSDA != nil
		if hasLSDA {
			off, ok := persCIE[u.Personality]
			if !ok {
				off = len(b)
				var persOff int
				b, persOff = AppendCIE(b, true)
				persCIE[u.Personality] = off
				cell, err := ow.personalityCell(u.Personality, u)
				if err != nil {
					return err
				}
				eh.relocs = append(eh.relocs, elfReloc{off: int64(persOff), sym: cell, typ: elfR_X86_64_PC32})
			}
			cie = off
		}
		var pcOff, lsdaOff int
		b, pcOff, lsdaOff = appendFDE(b, cie, len(u.Bytes), u.CFI, hasLSDA)
		eh.relocs = append(eh.relocs, elfReloc{off: int64(pcOff), sym: ow.sectionSym(f.sec), typ: elfR_X86_64_PC32, addend: f.base})
		if hasLSDA {
			if exceptSec == nil {
				if exceptSec, err = ow.section(".gcc_except_table", elfSHT_PROGBITS, elfSHF_ALLOC); err != nil {
					return err
				}
				exceptSec.align = 4
			}
			at := int64(len(except))
			except = append(except, u.LSDA...)
			eh.relocs = append(eh.relocs, elfReloc{off: int64(lsdaOff), sym: ow.sectionSym(exceptSec), typ: elfR_X86_64_PC32, addend: at})
		}
	}
	eh.put(b)
	if exceptSec != nil {
		exceptSec.put(except)
	}
	return nil
}

// personalityCell returns a local data cell holding the address of the
// personality routine p, referenced indirectly from CIEs.
func (ow *objWriter) personalityCell(p string, u *Unit) (*elfSym, error) {
	name := ".data.rel.ro"
	if !ow.m.opts.SharedSections {
		name += ".DW.ref." + p
	}
	sec, err := ow.section(name, elfSHT_PROGBITS, elfSHF_ALLOC|elfSHF_WRITE)
	if err != nil {
		return nil, err
	}
	sec.align = max(sec.align, 8)
	sec.pad(8, 0)
	cell := ow.newSym(elfSym{name: "DW.ref." + p, bind: elfSTB_LOCAL, typ: elfSTT_OBJECT, sec: sec,
		value: sec.len(), size: 8, defined: true, used: true})
	sec.zeros(8)
	sec.relocs = append(sec.relocs, elfReloc{off: cell.value, sym: ow.ref(p, u, nil), typ: elfR_X86_64_64})
	return cell, nil
}

func (ow *objWriter) write(w *bufio.Writer) error {
	le := binary.LittleEndian
	// Symbol table: null, locals, then globals.
	var syms []*elfSym
	for _, es := range ow.order {
		if es.bind == elfSTB_LOCAL && es.defined {
			syms = append(syms, es)
		}
	}
	firstGlobal := len(syms) + 1
	var globals []*elfSym
	for _, es := range ow.order {
		if es.bind != elfSTB_LOCAL && (es.defined || es.used) {
			globals = append(globals, es)
		}
	}
	sort.SliceStable(globals, func(i, j int) bool { return globals[i].defined && !globals[j].defined })
	syms = append(syms, globals...)

	// Section header indices: content sections, their RELA sections, then
	// .symtab, .strtab, .note.GNU-stack, .shstrtab.
	idx := 1
	for _, s := range ow.sections {
		s.index = idx
		idx++
	}
	for _, s := range ow.sections {
		if len(s.relocs) > 0 {
			s.relaIdx = idx
			idx++
		}
	}
	symtabIdx, strtabIdx, noteIdx, shstrIdx := idx, idx+1, idx+2, idx+3
	nsec := idx + 4
	// Objects with SHN_LORESERVE or more sections use extended section
	// numbering: section indices of symbols live in .symtab_shndx, and
	// the section count and .shstrtab index in section header 0.
	extended := nsec >= int(elfSHN_LORESERVE)
	shndxIdx := 0
	if extended {
		shndxIdx = nsec
		nsec++
	}
	var shndx bytes.Buffer
	if extended {
		shndx.Write(make([]byte, 4))
	}

	strSize := 1
	for _, es := range syms {
		strSize += len(es.name) + 1
	}
	var strtab bytes.Buffer
	strtab.Grow(strSize)
	strtab.WriteByte(0)
	var symtab bytes.Buffer
	symtab.Grow(24 * (len(syms) + 1))
	symtab.Write(zeroBytes[:24])
	for i, es := range syms {
		es.index = i + 1
		nameOff := strtab.Len()
		strtab.WriteString(es.name)
		strtab.WriteByte(0)
		var e [24]byte
		le.PutUint32(e[0:], uint32(nameOff))
		e[4] = byte(es.bind)<<4 | byte(es.typ)
		e[5] = byte(es.vis)
		if es.section {
			le.PutUint32(e[0:], 0)
		}
		if extended {
			var x [4]byte
			if es.defined {
				le.PutUint32(x[:], uint32(es.sec.index))
			}
			shndx.Write(x[:])
		}
		if es.defined {
			secIdx := uint16(es.sec.index)
			if es.sec.index >= int(elfSHN_LORESERVE) {
				secIdx = uint16(elfSHN_XINDEX)
			}
			le.PutUint16(e[6:], secIdx)
			le.PutUint64(e[8:], uint64(es.value))
			le.PutUint64(e[16:], uint64(es.size))
		} else {
			e[4] = byte(es.bind)<<4 | byte(elfSTT_NOTYPE)
		}
		symtab.Write(e[:])
	}

	var shstr bytes.Buffer
	shstrSize, nrel := 64, 0
	for _, s := range ow.sections {
		shstrSize += len(s.name) + 1
		if len(s.relocs) > 0 {
			shstrSize += len(".rela") + len(s.name) + 1
			nrel += len(s.relocs)
		}
	}
	shstr.Grow(shstrSize)
	shstr.WriteByte(0)
	addName2 := func(prefix, n string) uint32 {
		off := shstr.Len()
		shstr.WriteString(prefix)
		shstr.WriteString(n)
		shstr.WriteByte(0)
		return uint32(off)
	}
	addName := func(n string) uint32 { return addName2("", n) }

	type shdr struct {
		name           uint32
		typ            elfSectionType
		flags          elfSectionFlag
		off, size      int64
		link, info     uint32
		align, entsize int64
		data           []byte
	}
	hdrs := make([]shdr, nsec)
	rela := make([]byte, 0, 24*nrel) // all relocation sections
	for _, s := range ow.sections {
		h := shdr{name: addName(s.name), typ: s.typ, flags: s.flags, align: s.align}
		if s.typ == elfSHT_NOBITS {
			h.size = s.size
		} else {
			h.data = s.bytes()
			h.size = int64(len(h.data))
		}
		if s.typ == elfSHT_INIT_ARRAY || s.typ == elfSHT_FINI_ARRAY || s.typ == elfSHT_PREINIT_ARRAY {
			h.entsize = 8
		}
		hdrs[s.index] = h
	}
	for _, s := range ow.sections {
		if len(s.relocs) == 0 {
			continue
		}
		start := len(rela)
		for _, r := range s.relocs {
			rela = le.AppendUint64(rela, uint64(r.off))
			rela = le.AppendUint64(rela, uint64(r.sym.index)<<32|uint64(r.typ))
			rela = le.AppendUint64(rela, uint64(r.addend))
		}
		rb := rela[start:]
		hdrs[s.relaIdx] = shdr{name: addName2(".rela", s.name), typ: elfSHT_RELA, flags: elfSHF_INFO_LINK,
			link: uint32(symtabIdx), info: uint32(s.index), align: 8, entsize: 24, data: rb, size: int64(len(rb))}
	}
	hdrs[symtabIdx] = shdr{name: addName(".symtab"), typ: elfSHT_SYMTAB, link: uint32(strtabIdx), info: uint32(firstGlobal),
		align: 8, entsize: 24, data: symtab.Bytes(), size: int64(symtab.Len())}
	hdrs[strtabIdx] = shdr{name: addName(".strtab"), typ: elfSHT_STRTAB, align: 1, data: strtab.Bytes(), size: int64(strtab.Len())}
	hdrs[noteIdx] = shdr{name: addName(".note.GNU-stack"), typ: elfSHT_PROGBITS, align: 1}
	shstrName := addName(".shstrtab")
	if extended {
		hdrs[shndxIdx] = shdr{name: addName(".symtab_shndx"), typ: elfSHT_SYMTAB_SHNDX, link: uint32(symtabIdx),
			align: 4, entsize: 4, data: shndx.Bytes(), size: int64(shndx.Len())}
		hdrs[0].size = int64(nsec)
		hdrs[0].link = uint32(shstrIdx)
	}
	hdrs[shstrIdx] = shdr{name: shstrName, typ: elfSHT_STRTAB, align: 1, data: shstr.Bytes(), size: int64(shstr.Len())}

	// File layout: ELF header, section contents, section headers.
	off := int64(64)
	for i := 1; i < nsec; i++ {
		h := &hdrs[i]
		if h.typ == elfSHT_NOBITS || len(h.data) == 0 {
			h.off = off
			continue
		}
		a := max(h.align, 1)
		off = (off + a - 1) &^ (a - 1)
		h.off = off
		off += int64(len(h.data))
	}
	shoff := (off + 7) &^ 7

	var eh [64]byte
	copy(eh[0:], elfELFMAG)
	eh[elfEI_CLASS] = byte(elfELFCLASS64)
	eh[elfEI_DATA] = byte(elfELFDATA2LSB)
	eh[elfEI_VERSION] = byte(elfEV_CURRENT)
	le.PutUint16(eh[16:], uint16(elfET_REL))
	le.PutUint16(eh[18:], uint16(elfEM_X86_64))
	le.PutUint32(eh[20:], uint32(elfEV_CURRENT))
	le.PutUint64(eh[40:], uint64(shoff))
	le.PutUint16(eh[52:], 64)
	le.PutUint16(eh[58:], 64)
	if extended {
		le.PutUint16(eh[60:], 0)
		le.PutUint16(eh[62:], uint16(elfSHN_XINDEX))
	} else {
		le.PutUint16(eh[60:], uint16(nsec))
		le.PutUint16(eh[62:], uint16(shstrIdx))
	}
	w.Write(eh[:])
	pos := int64(64)
	for i := 1; i < nsec; i++ {
		h := &hdrs[i]
		if h.typ == elfSHT_NOBITS || len(h.data) == 0 {
			continue
		}
		writeZeros(w, h.off-pos)
		w.Write(h.data)
		pos = h.off + int64(len(h.data))
	}
	writeZeros(w, shoff-pos)
	for i := range nsec {
		h := &hdrs[i]
		e := w.AvailableBuffer()
		e = le.AppendUint32(e, h.name)
		e = le.AppendUint32(e, uint32(h.typ))
		e = le.AppendUint64(e, uint64(h.flags))
		e = le.AppendUint64(e, 0) // address
		e = le.AppendUint64(e, uint64(h.off))
		e = le.AppendUint64(e, uint64(h.size))
		e = le.AppendUint32(e, h.link)
		e = le.AppendUint32(e, h.info)
		e = le.AppendUint64(e, uint64(h.align))
		e = le.AppendUint64(e, uint64(h.entsize))
		w.Write(e)
	}
	return nil
}

func writeZeros(w *bufio.Writer, n int64) {
	for n > 0 {
		k := min(n, int64(len(zeroBytes)))
		w.Write(zeroBytes[:k])
		n -= k
	}
}

// shtX86_64Unwind is SHT_X86_64_UNWIND, the section type of .eh_frame.
const shtX86_64Unwind = elfSectionType(0x70000001)
