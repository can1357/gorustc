package linker

import (
	"debug/elf"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/backend"
)

// This file turns backend units (code and data of mono items, handed over
// in memory) into an object the linker treats like a parsed relocatable
// object: one section per unit and per unit-owned datum, a symbol table,
// relocations, an .eh_frame built from each function's call-frame
// instructions and one LSDA section per function with landing pads. No ELF
// file is written or parsed for them.

// unitOfKey returns the unit owning a section of the units object, from
// the section's key ("" for sections shared by several units).
func unitOfKey(key string) string {
	if i := strings.IndexByte(key, 0); i >= 0 {
		return key[:i]
	}
	return key
}

// unitsObjectName names the in-memory object in diagnostics.
const unitsObjectName = "<gorustc units>"

// unitObject builds the in-memory object of units.
func unitObject(units []*backend.Unit, priority int) (*objFile, error) {
	b := &unitBuilder{f: &objFile{name: unitsObjectName, priority: priority}}
	return b.build(units)
}

type unitBuilder struct {
	f       *objFile
	hashes  [][16]byte
	slab    []section
	secs    []*section
	strtab  []byte
	locals  []unitSym
	globals []unitSym
}

type unitSym struct {
	name  string
	info  byte
	other byte
	shndx uint32
	size  uint64
}

func (b *unitBuilder) str(s string) uint32 {
	off := uint32(len(b.strtab))
	b.strtab = append(b.strtab, s...)
	b.strtab = append(b.strtab, 0)
	return off
}

func (b *unitBuilder) addSection(name string, typ elf.SectionType, flags elf.SectionFlag, align uint64, data []byte, size uint64) *section {
	if len(b.slab) == cap(b.slab) {
		b.slab = make([]section, 0, 64) // keep earlier sections where they are
	}
	b.slab = append(b.slab, section{file: b.f, shndx: uint32(len(b.secs) + 1), name: name, typ: uint32(typ), flags: uint64(flags),
		align: max(align, 1), data: data, size: size})
	s := &b.slab[len(b.slab)-1]
	if typ == elf.SHT_NOBITS {
		s.data = nil
	}
	b.secs = append(b.secs, s)
	return s
}

// unitSection returns the section name, type and flags of a unit, as the
// backend's ELF writer chooses them.
func unitSection(u *backend.Unit) (string, elf.SectionType, elf.SectionFlag) {
	if u.Kind == backend.UnitFunc {
		name := u.Section
		if name == "" {
			name = ".text"
		}
		return name, elf.SHT_PROGBITS, elf.SHF_ALLOC | elf.SHF_EXECINSTR
	}
	name := u.Section
	nobits := false
	if name == "" {
		switch {
		case u.ZeroInit && u.Writable:
			name, nobits = ".bss", true
		case u.Writable:
			name = ".data"
		case len(u.Relocs) > 0:
			name = ".data.rel.ro"
		default:
			name = ".rodata"
		}
	} else {
		nobits = u.ZeroInit
	}
	typ := elf.SHT_PROGBITS
	switch {
	case nobits || strings.HasPrefix(name, ".bss") || strings.HasPrefix(name, ".tbss"):
		typ = elf.SHT_NOBITS
	case strings.HasPrefix(name, ".init_array"):
		typ = elf.SHT_INIT_ARRAY
	case strings.HasPrefix(name, ".fini_array"):
		typ = elf.SHT_FINI_ARRAY
	case strings.HasPrefix(name, ".preinit_array"):
		typ = elf.SHT_PREINIT_ARRAY
	case strings.HasPrefix(name, ".note"):
		typ = elf.SHT_NOTE
	}
	flags := elf.SHF_ALLOC
	if u.Writable || len(u.Relocs) > 0 || typ != elf.SHT_PROGBITS && typ != elf.SHT_NOTE {
		flags |= elf.SHF_WRITE
	}
	return name, typ, flags
}

func unitBind(u *backend.Unit) elf.SymBind {
	switch u.Linkage {
	case backend.Local:
		return elf.STB_LOCAL
	case backend.Weak:
		return elf.STB_WEAK
	}
	return elf.STB_GLOBAL
}

func unitVis(u *backend.Unit) byte {
	switch u.Visibility {
	case backend.Hidden:
		return byte(elf.STV_HIDDEN)
	case backend.Protected:
		return byte(elf.STV_PROTECTED)
	}
	return byte(elf.STV_DEFAULT)
}

func (b *unitBuilder) build(units []*backend.Unit) (*objFile, error) {
	f := b.f
	b.hashes = make([][16]byte, len(units))
	parallelChunks(len(units), func(from, to int) {
		for i := from; i < to; i++ {
			if u := units[i]; u.Kind == backend.UnitFunc || u.Kind == backend.UnitData {
				b.hashes[i] = unitHash(u)
			}
		}
	})
	// Symbols are referred to by position until numbered.
	type ref struct {
		local bool
		i     int
	}
	type placed struct {
		u         *backend.Unit
		sec       *section
		self      ref
		localBase int // index in b.locals of the first of u.Locals
		lsda      int // index in b.locals of the LSDA section symbol, or -1
	}
	nsec, nrel := 0, 0
	for _, u := range units {
		nsec += 1 + len(u.Locals)
		if u.LSDA != nil {
			nsec++
		}
		nrel += len(u.Relocs)
		for li := range u.Locals {
			nrel += len(u.Locals[li].Relocs)
		}
	}
	b.slab = make([]section, 0, nsec+16)
	b.secs = make([]*section, 0, nsec+16)
	b.locals = make([]unitSym, 0, nsec)
	ps := make([]placed, len(units))
	defined := make(map[string]ref, len(units))
	for k, u := range units {
		p := &ps[k]
		p.u, p.lsda = u, -1
		if u.Kind != backend.UnitFunc && u.Kind != backend.UnitData {
			continue
		}
		name, typ, flags := unitSection(u)
		align := uint64(max(u.Align, 1))
		if u.Kind == backend.UnitFunc {
			align = max(align, 16)
		}
		sec := b.addSection(name, typ, flags, align, u.Bytes, u.Size)
		sec.key = u.Name
		sec.uhash, sec.hasUHash = b.hashes[k], true
		if typ != elf.SHT_NOBITS && uint64(len(u.Bytes)) < u.Size {
			buf := make([]byte, u.Size)
			copy(buf, u.Bytes)
			sec.data = buf
		}
		st := elf.STT_OBJECT
		if u.Kind == backend.UnitFunc {
			st = elf.STT_FUNC
		}
		bind := unitBind(u)
		sym := unitSym{name: u.Name, info: byte(bind)<<4 | byte(st), other: unitVis(u), shndx: sec.shndx, size: u.Size}
		if bind == elf.STB_LOCAL {
			b.locals = append(b.locals, sym)
			p.self = ref{true, len(b.locals) - 1}
		} else {
			b.globals = append(b.globals, sym)
			p.self = ref{false, len(b.globals) - 1}
		}
		defined[u.Name] = p.self
		p.localBase = len(b.locals)
		for li := range u.Locals {
			lu := &u.Locals[li]
			lname, ltyp, lflags := unitSection(lu)
			lsec := b.addSection(lname, ltyp, lflags, uint64(max(lu.Align, 1)), lu.Bytes, lu.Size)
			lsec.key = u.Name + "\x00" + lu.Name
			if ltyp != elf.SHT_NOBITS && uint64(len(lu.Bytes)) < lu.Size {
				buf := make([]byte, lu.Size)
				copy(buf, lu.Bytes)
				lsec.data = buf
			}
			b.locals = append(b.locals, unitSym{info: byte(elf.STB_LOCAL)<<4 | byte(elf.STT_OBJECT), shndx: lsec.shndx, size: lu.Size})
		}
		if u.LSDA != nil {
			lsec := b.addSection(".gcc_except_table", elf.SHT_PROGBITS, elf.SHF_ALLOC, 4, u.LSDA, uint64(len(u.LSDA)))
			lsec.key = u.Name + "\x00lsda"
			b.locals = append(b.locals, unitSym{info: byte(elf.STB_LOCAL)<<4 | byte(elf.STT_SECTION), shndx: lsec.shndx})
			p.lsda = len(b.locals) - 1
		}
		p.sec = sec
	}
	// Personality cells: one hidden data word per personality routine.
	persCell := map[string]int{} // personality → local index
	var persOrder []string
	for k := range ps {
		u := ps[k].u
		if u.LSDA == nil || u.Personality == "" {
			continue
		}
		if _, ok := persCell[u.Personality]; ok {
			continue
		}
		sec := b.addSection(".data.rel.ro", elf.SHT_PROGBITS, elf.SHF_ALLOC|elf.SHF_WRITE, 8, make([]byte, 8), 8)
		sec.key = "\x00DW.ref." + u.Personality
		b.locals = append(b.locals, unitSym{name: "DW.ref." + u.Personality, info: byte(elf.STB_LOCAL)<<4 | byte(elf.STT_OBJECT), shndx: sec.shndx, size: 8})
		persCell[u.Personality] = len(b.locals) - 1
		persOrder = append(persOrder, u.Personality)
	}
	// Undefined references become globals after the defined ones.
	nl := 1 + len(b.locals)
	index := func(r ref) uint32 {
		if r.local {
			return uint32(1 + r.i)
		}
		return uint32(nl + r.i)
	}
	undef := map[string]int{}
	var weak map[string]bool
	for k := range ps {
		for _, w := range ps[k].u.WeakRefs {
			if weak == nil {
				weak = map[string]bool{}
			}
			weak[w] = true
		}
	}
	needUndef := func(name string) ref {
		if i, ok := undef[name]; ok {
			return ref{false, i}
		}
		bind := elf.STB_GLOBAL
		if weak[name] {
			bind = elf.STB_WEAK
		}
		b.globals = append(b.globals, unitSym{name: name, info: byte(bind)<<4 | byte(elf.STT_NOTYPE)})
		undef[name] = len(b.globals) - 1
		return ref{false, len(b.globals) - 1}
	}
	resolve := func(p *placed, name string) ref {
		for li := range p.u.Locals {
			if p.u.Locals[li].Name == name {
				return ref{true, p.localBase + li}
			}
		}
		if r, ok := defined[name]; ok {
			return r
		}
		return needUndef(name)
	}
	// Relocations, encoded into one buffer.
	relBuf := make([]byte, 0, 24*(nrel+len(persOrder)))
	encode := func(p *placed, sec *section, rs []backend.Reloc) {
		start := len(relBuf)
		for _, r := range rs {
			relBuf = binary.LittleEndian.AppendUint64(relBuf, uint64(r.Off))
			relBuf = binary.LittleEndian.AppendUint64(relBuf, uint64(index(resolve(p, r.Target)))<<32|uint64(r.Type))
			relBuf = binary.LittleEndian.AppendUint64(relBuf, uint64(r.Addend))
		}
		sec.relocs = relBuf[start:len(relBuf):len(relBuf)]
	}
	for k := range ps {
		p := &ps[k]
		if p.sec == nil {
			continue
		}
		if len(p.u.Relocs) > 0 {
			encode(p, p.sec, p.u.Relocs)
		}
		for li := range p.u.Locals {
			if lu := &p.u.Locals[li]; len(lu.Relocs) > 0 {
				encode(p, b.secs[p.sec.shndx+uint32(li)], lu.Relocs)
			}
		}
	}
	// Personality cells hold the routine's address.
	for _, name := range persOrder {
		r, ok := defined[name]
		if !ok {
			r = needUndef(name)
		}
		sec := b.secs[b.locals[persCell[name]].shndx-1]
		start := len(relBuf)
		relBuf = binary.LittleEndian.AppendUint64(relBuf, 0)
		relBuf = binary.LittleEndian.AppendUint64(relBuf, uint64(index(r))<<32|uint64(elf.R_X86_64_64))
		relBuf = binary.LittleEndian.AppendUint64(relBuf, 0)
		sec.relocs = relBuf[start:len(relBuf):len(relBuf)]
	}
	// Symbol table: null, locals, globals.
	b.strtab = make([]byte, 1, 1+16*len(b.globals))
	symtab := make([]byte, 24*(nl+len(b.globals)))
	put := func(i int, s *unitSym) {
		e := symtab[i*24:]
		if s.name != "" {
			binary.LittleEndian.PutUint32(e, b.str(s.name))
		}
		e[4], e[5] = s.info, s.other
		binary.LittleEndian.PutUint16(e[6:], uint16(s.shndx))
		binary.LittleEndian.PutUint64(e[16:], s.size)
	}
	if len(b.secs) >= 0xff00 {
		f.shndxTab = make([]byte, 4*(nl+len(b.globals)))
	}
	for i := range b.locals {
		put(1+i, &b.locals[i])
	}
	for i := range b.globals {
		put(nl+i, &b.globals[i])
	}
	if f.shndxTab != nil {
		for i := 1; i < nl+len(b.globals); i++ {
			var x uint32
			if i < nl {
				x = b.locals[i-1].shndx
			} else {
				x = b.globals[i-nl].shndx
			}
			binary.LittleEndian.PutUint32(f.shndxTab[i*4:], x)
			if x >= 0xff00 {
				binary.LittleEndian.PutUint16(symtab[i*24+6:], shnXindex)
			}
		}
	}
	// .eh_frame: a plain CIE, a CIE per personality, an FDE per function.
	eh, _ := backend.AppendCIE(nil, false)
	var ehRel []byte
	addRel := func(off int, sym uint32, add int64) {
		ehRel = binary.LittleEndian.AppendUint64(ehRel, uint64(off))
		ehRel = binary.LittleEndian.AppendUint64(ehRel, uint64(sym)<<32|uint64(elf.R_X86_64_PC32))
		ehRel = binary.LittleEndian.AppendUint64(ehRel, uint64(add))
	}
	persCIE := map[string]int{}
	for k := range ps {
		p := &ps[k]
		if p.sec == nil || p.u.Kind != backend.UnitFunc || p.u.CFI == nil {
			continue
		}
		cie := 0
		hasLSDA := p.u.LSDA != nil
		if hasLSDA {
			off, ok := persCIE[p.u.Personality]
			if !ok {
				off = len(eh)
				var persOff int
				eh, persOff = backend.AppendCIE(eh, true)
				persCIE[p.u.Personality] = off
				addRel(persOff, index(ref{true, persCell[p.u.Personality]}), 0)
			}
			cie = off
		}
		start := len(eh)
		eh = append(eh, 0, 0, 0, 0)
		eh = binary.LittleEndian.AppendUint32(eh, uint32(start+4-cie))
		addRel(len(eh), index(p.self), 0)
		eh = append(eh, 0, 0, 0, 0)
		eh = binary.LittleEndian.AppendUint32(eh, uint32(len(p.u.Bytes)))
		if hasLSDA {
			eh = append(eh, 4)
			addRel(len(eh), index(ref{true, p.lsda}), 0)
			eh = append(eh, 0, 0, 0, 0)
		} else {
			eh = append(eh, 0)
		}
		eh = append(eh, p.u.CFI...)
		for (len(eh)-start)%8 != 0 {
			eh = append(eh, 0) // DW_CFA_nop
		}
		binary.LittleEndian.PutUint32(eh[start:], uint32(len(eh)-start-4))
	}
	if len(eh) > 0 {
		ehs := &section{file: f, shndx: uint32(len(b.secs) + 1), name: ".eh_frame", typ: uint32(shtX86_64Unwind),
			flags: uint64(elf.SHF_ALLOC), align: 8, data: eh, size: uint64(len(eh)), relocs: ehRel}
		f.ehFrame = ehs
	}
	f.sections = make([]*section, len(b.secs)+1)
	for _, s := range b.secs {
		f.sections[s.shndx] = s
	}
	f.symtab = symtab
	f.strtab = b.strtab
	f.strtabS = string(b.strtab)
	f.firstGlobal = nl
	f.nsyms = nl + len(b.globals)
	if len(b.secs)+1 >= shnReserved {
		return nil, fmt.Errorf("too many units")
	}
	return f, nil
}

// unitHash hashes everything about a unit that the link depends on.
func unitHash(u *backend.Unit) [16]byte {
	var h contentHash
	h.reset()
	unitHashInto(&h, u)
	return h.sum()
}

func unitHashInto(h *contentHash, u *backend.Unit) {
	var b [8]byte
	num := func(v uint64) {
		binary.LittleEndian.PutUint64(b[:], v)
		h.write(b[:])
	}
	str := func(s string) {
		num(uint64(len(s)))
		h.writeString(s)
	}
	flags := uint64(u.Kind) | uint64(u.Linkage)<<8 | uint64(u.Visibility)<<16 | uint64(u.Align)<<24
	if u.Writable {
		flags |= 1 << 56
	}
	if u.ZeroInit {
		flags |= 1 << 57
	}
	num(flags)
	str(u.Name)
	str(u.Section)
	num(u.Size)
	num(uint64(len(u.Bytes)))
	h.write(u.Bytes)
	num(uint64(len(u.Relocs)))
	for _, r := range u.Relocs {
		num(uint64(r.Off) | uint64(r.Type)<<32)
		num(uint64(r.Addend))
		str(r.Target)
	}
	num(uint64(len(u.CFI)))
	h.write(u.CFI)
	num(uint64(len(u.LSDA)))
	h.write(u.LSDA)
	if u.LSDA == nil {
		num(1)
	}
	str(u.Personality)
	num(uint64(len(u.WeakRefs)))
	for _, w := range u.WeakRefs {
		str(w)
	}
	num(uint64(len(u.Locals)))
	for i := range u.Locals {
		unitHashInto(h, &u.Locals[i])
	}
}

// dumpUnits writes the units and command line of a link to path
// (GORUSTC_LINK_DUMP_UNITS), for replaying links of real gorustc units in
// tests: the directory, the arguments, the contents of the object files
// the arguments name (they are usually temporary) and the units, each
// record a 4-byte length followed by the bytes (units in
// backend.EncodeUnit form).
func dumpUnits(path string, cfg Config) error {
	var b []byte
	put := func(p []byte) {
		b = binary.LittleEndian.AppendUint32(b, uint32(len(p)))
		b = append(b, p...)
	}
	put([]byte(cfg.Dir))
	put([]byte(strings.Join(cfg.Args, "\x00")))
	var objs []string
	for _, a := range cfg.Args {
		if strings.HasSuffix(a, ".o") {
			objs = append(objs, a)
		}
	}
	put([]byte(strconv.Itoa(len(objs))))
	for _, o := range objs {
		data, err := os.ReadFile(absPath(cfg.Dir, o))
		if err != nil {
			return err
		}
		put([]byte(o))
		put(data)
	}
	for _, u := range cfg.Units {
		put(backend.EncodeUnit(nil, u))
	}
	return os.WriteFile(path, b, 0o644)
}

// loadUnitDump reads a dump written by dumpUnits, recreating its object
// files in tmp.
func loadUnitDump(path, tmp string) (dir string, args []string, units []*backend.Unit, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", nil, nil, err
	}
	next := func() []byte {
		if len(b) < 4 {
			return nil
		}
		n := binary.LittleEndian.Uint32(b)
		if int(n) > len(b)-4 {
			return nil
		}
		p := b[4 : 4+n]
		b = b[4+n:]
		return p
	}
	dir = string(next())
	args = strings.Split(string(next()), "\x00")
	nobj, err := strconv.Atoi(string(next()))
	if err != nil {
		return "", nil, nil, fmt.Errorf("%s: bad unit dump", path)
	}
	for k := range nobj {
		name := string(next())
		data := next()
		local := filepath.Join(tmp, fmt.Sprintf("obj%d-%s", k, filepath.Base(name)))
		if err := os.WriteFile(local, data, 0o644); err != nil {
			return "", nil, nil, err
		}
		for i := range args {
			if args[i] == name {
				args[i] = local
			}
		}
	}
	for len(b) > 0 {
		p := next()
		if p == nil {
			return "", nil, nil, fmt.Errorf("%s: truncated unit dump", path)
		}
		u, err := backend.DecodeUnit(p)
		if err != nil {
			return "", nil, nil, err
		}
		units = append(units, u)
	}
	return dir, args, units, nil
}

// f0LocalUnit returns the symbol index of the local-linkage unit whose
// main section is s, or -1.
func (f *objFile) f0LocalUnit(s *section) int {
	for i := 1; i < f.firstGlobal; i++ {
		raw := f.sym(i)
		if f.symShndx(i, raw) == s.shndx && elf.ST_TYPE(raw[4]) != elf.STT_SECTION && f.symName(raw) == s.key {
			return i
		}
	}
	return -1
}
