package linker

import (
	"bytes"
	"debug/elf"
	"fmt"
	"sort"
	"strings"
)

// ELF constants not (or not usefully) named by debug/elf.
const (
	shnUndef  = 0
	shnXindex = 0xffff
	// Reserved section indexes as returned by objFile.symShndx, outside the
	// range of real (extended) section indexes.
	shnReserved = 1 << 31
	shnAbs      = shnReserved | 0xfff1
	shnCommon   = shnReserved | 0xfff2

	shfGNURetain = 0x200000
	shfExclude   = 0x80000000

	shtLLVMAddrsig  = 0x6fff4c03
	shtX86_64Unwind = elf.SectionType(0x70000001)

	grpComdat = 1
)

// section is one input section of a relocatable object.
type section struct {
	file   *objFile
	shndx  uint32
	name   string
	typ    uint32
	flags  uint64
	align  uint64
	data   []byte // nil for NOBITS
	size   uint64
	relocs []byte // raw Elf64_Rela entries, 24 bytes each
	fdes   []int32

	out    *outSection
	offset uint64 // offset within out
	live   bool

	key     string // identity within its object across builds (incremental links)
	pid     int32  // 1 + id in the link state of a section of a command-line object; 0: none
	movable bool   // a patch may rewrite or move it
	// uhash is the content hash of the unit whose main section this is
	// (hasUHash): units are compared by it across links.
	uhash    [16]byte
	hasUHash bool

	// dynRelocs is the number of dynamic relocations applying to this
	// section; dynRelocBase its first index in .rela.dyn.
	dynRelocs    uint32
	dynRelocBase uint32
}

func (s *section) nrelocs() int { return len(s.relocs) / 24 }

// rela returns relocation i: offset, symbol index, type, addend.
func (s *section) rela(i int) (off uint64, sym uint32, typ uint32, add int64) {
	r := s.relocs[i*24:]
	info := le.Uint64(r[8:])
	return le.Uint64(r), uint32(info >> 32), uint32(info), int64(le.Uint64(r[16:]))
}

func (s *section) addr() uint64 { return s.out.addr + s.offset }

// objFile is a parsed ELF relocatable object.
type objFile struct {
	name     string // for diagnostics: path or archive(member)
	data     []byte
	priority int
	alive    bool
	inLib    bool // archive member (lazy until extracted)
	ordinal  int  // position among the command-line objects, -1 for others

	sections    []*section // by section index; nil: not loaded
	symtab      []byte
	strtab      []byte
	strtabS     string // strtab as one string: symbol names are substrings of it
	shndxTab    []byte // SHT_SYMTAB_SHNDX contents
	firstGlobal int
	nsyms       int
	syms        []*Symbol // by symbol index; locals point into locals
	locals      []Symbol

	comdats   []comdatGroup
	ehFrame   *section
	cies      []cieRecord
	fdeList   []fdeRecord
	hasCommon bool
}

// comdatGroup is a SHT_GROUP section with the COMDAT flag.
type comdatGroup struct {
	signature string
	shndx     int // the SHT_GROUP section
	members   []uint32
}

// cieRecord is a CIE of an input .eh_frame.
type cieRecord struct {
	off, size uint32 // within the input .eh_frame (size includes length field)
	relBegin  int32  // relocation index range within the .eh_frame section
	relEnd    int32
	outOff    uint32 // offset in the output .eh_frame
	leader    *cieRecord
	used      bool
}

// fdeRecord is an FDE of an input .eh_frame.
type fdeRecord struct {
	off, size uint32
	cie       int32 // index into cies
	relBegin  int32
	relEnd    int32
	target    *section // the function's section
	outOff    uint32
}

func (f *objFile) shdr(i int) []byte {
	shoff := le.Uint64(f.data[0x28:])
	return f.data[shoff+uint64(i)*64 : shoff+uint64(i+1)*64]
}

// sym returns the raw Elf64_Sym i.
func (f *objFile) sym(i int) []byte { return f.symtab[i*24 : i*24+24] }

func (f *objFile) symName(raw []byte) string { return substr(f.strtabS, le.Uint32(raw)) }

// substr returns the NUL-terminated string at off of tab without
// allocating.
func substr(tab string, off uint32) string {
	if int(off) >= len(tab) {
		return ""
	}
	t := tab[off:]
	if n := strings.IndexByte(t, 0); n >= 0 {
		return t[:n]
	}
	return t
}

// symShndx returns the section index of symbol i, resolving SHN_XINDEX.
func (f *objFile) symShndx(i int, raw []byte) uint32 {
	x := uint32(le.Uint16(raw[6:]))
	switch {
	case x == shnXindex:
		if f.shndxTab != nil {
			return le.Uint32(f.shndxTab[i*4:])
		}
		return shnReserved | x
	case x >= 0xff00:
		return shnReserved | x
	}
	return x
}

func cstring(tab []byte, off uint32) string {
	if int(off) >= len(tab) {
		return ""
	}
	b := tab[off:]
	if n := bytes.IndexByte(b, 0); n >= 0 {
		b = b[:n]
	}
	return string(b)
}

func cbytes(tab []byte, off uint32) []byte {
	if int(off) >= len(tab) {
		return nil
	}
	b := tab[off:]
	if n := bytes.IndexByte(b, 0); n >= 0 {
		b = b[:n]
	}
	return b
}

// parseObject parses the section and symbol tables of a relocatable
// object. Sections that are never part of the output (non-alloc metadata,
// SHF_EXCLUDE, groups) are not loaded.
func parseObject(name string, data []byte, priority int) (*objFile, error) {
	f := &objFile{name: name, data: data, priority: priority}
	if len(data) < 64 || data[4] != 2 || data[5] != 1 {
		return nil, &UnsupportedError{Input: name, Feature: "not a 64-bit little-endian ELF object"}
	}
	if m := le.Uint16(data[18:]); m != uint16(elf.EM_X86_64) {
		return nil, &UnsupportedError{Input: name, Feature: fmt.Sprintf("machine %v", elf.Machine(m))}
	}
	shoff := le.Uint64(data[0x28:])
	if shoff == 0 || shoff+64 > uint64(len(data)) {
		return nil, fmt.Errorf("%s: no section headers", name)
	}
	shnum := int(le.Uint16(data[0x3c:]))
	shstrndx := int(le.Uint16(data[0x3e:]))
	if shnum == 0 {
		shnum = int(le.Uint64(f.shdr(0)[32:]))
	}
	if shstrndx == shnXindex {
		shstrndx = int(le.Uint32(f.shdr(0)[40:]))
	}
	if shoff+uint64(shnum)*64 > uint64(len(data)) {
		return nil, fmt.Errorf("%s: truncated section headers", name)
	}
	body := func(h []byte) ([]byte, error) {
		off, size := le.Uint64(h[24:]), le.Uint64(h[32:])
		if off+size > uint64(len(data)) || off+size < off {
			return nil, fmt.Errorf("%s: section data out of range", name)
		}
		return data[off : off+size], nil
	}
	shstrB, err := body(f.shdr(shstrndx))
	if err != nil {
		return nil, err
	}
	shstr := string(shstrB)
	f.sections = make([]*section, shnum)
	secs := make([]section, shnum)
	symtabIdx := -1
	var relaIdx []int
	for i := 1; i < shnum; i++ {
		h := f.shdr(i)
		typ := le.Uint32(h[4:])
		flags := le.Uint64(h[8:])
		switch typ {
		case uint32(elf.SHT_SYMTAB):
			symtabIdx = i
			continue
		case uint32(elf.SHT_SYMTAB_SHNDX):
			if f.shndxTab, err = body(h); err != nil {
				return nil, err
			}
			continue
		case uint32(elf.SHT_RELA):
			relaIdx = append(relaIdx, i)
			continue
		case uint32(elf.SHT_REL):
			return nil, &UnsupportedError{Input: name, Feature: "SHT_REL relocations"}
		case uint32(elf.SHT_GROUP):
			g, err := body(h)
			if err != nil {
				return nil, err
			}
			if len(g) >= 4 && le.Uint32(g)&grpComdat != 0 {
				cg := comdatGroup{shndx: i}
				for j := 4; j+4 <= len(g); j += 4 {
					cg.members = append(cg.members, le.Uint32(g[j:]))
				}
				f.comdats = append(f.comdats, cg)
			}
			continue
		case uint32(elf.SHT_STRTAB), uint32(elf.SHT_NULL), shtLLVMAddrsig:
			continue
		}
		if flags&uint64(elf.SHF_ALLOC) == 0 || flags&shfExclude != 0 {
			continue
		}
		sname := substr(shstr, le.Uint32(h))
		if sname == ".note.gnu.property" || sname == ".note.GNU-stack" {
			continue
		}
		s := &secs[i]
		s.file = f
		s.shndx = uint32(i)
		s.name = sname
		s.typ = typ
		s.flags = flags
		s.align = max(le.Uint64(h[48:]), 1)
		s.size = le.Uint64(h[32:])
		if typ != uint32(elf.SHT_NOBITS) {
			if s.data, err = body(h); err != nil {
				return nil, err
			}
		}
		if typ == uint32(shtX86_64Unwind) || sname == ".eh_frame" {
			f.ehFrame = s
			continue
		}
		f.sections[i] = s
	}
	for _, i := range relaIdx {
		h := f.shdr(i)
		target := int(le.Uint32(h[44:]))
		if target <= 0 || target >= shnum {
			continue
		}
		var s *section
		if f.ehFrame != nil && int(f.ehFrame.shndx) == target {
			s = f.ehFrame
		} else {
			s = f.sections[target]
		}
		if s == nil {
			continue
		}
		if s.relocs, err = body(h); err != nil {
			return nil, err
		}
	}
	if symtabIdx >= 0 {
		h := f.shdr(symtabIdx)
		if f.symtab, err = body(h); err != nil {
			return nil, err
		}
		strIdx := int(le.Uint32(h[40:]))
		if strIdx <= 0 || strIdx >= shnum {
			return nil, fmt.Errorf("%s: bad symbol string table", name)
		}
		if f.strtab, err = body(f.shdr(strIdx)); err != nil {
			return nil, err
		}
		f.strtabS = string(f.strtab)
		f.firstGlobal = int(le.Uint32(h[44:]))
		f.nsyms = len(f.symtab) / 24
	}
	for gi := range f.comdats {
		g := &f.comdats[gi]
		h := f.shdr(g.shndx)
		symIdx := int(le.Uint32(h[44:]))
		if symIdx >= f.nsyms {
			return nil, fmt.Errorf("%s: bad COMDAT signature symbol", name)
		}
		g.signature = f.symName(f.sym(symIdx))
	}
	return f, nil
}

// initLocals creates the Symbols of the object's local symbols.
func (f *objFile) initLocals() {
	f.syms = make([]*Symbol, f.nsyms)
	f.locals = make([]Symbol, f.firstGlobal)
	for i := 1; i < f.firstGlobal; i++ {
		raw := f.sym(i)
		s := &f.locals[i]
		f.syms[i] = s
		s.file = f
		s.esym = int32(i)
		s.local = true
		s.typ = elf.ST_TYPE(raw[4])
		s.bind = uint8(elf.STB_LOCAL)
		s.value = le.Uint64(raw[8:])
		s.size = le.Uint64(raw[16:])
		x := f.symShndx(i, raw)
		switch {
		case x == shnAbs:
			s.abs = true
		case x != shnUndef && x < uint32(len(f.sections)):
			s.sec = f.sections[x]
			if s.sec == nil {
				s.discarded = true
			}
		}
	}
}

// parseEhFrame splits the object's .eh_frame into CIEs and FDEs and
// attaches each FDE to the section of the function it describes.
func (f *objFile) parseEhFrame() error {
	eh := f.ehFrame
	if eh == nil {
		return nil
	}
	n := eh.nrelocs()
	sorted := true
	for i := 1; i < n; i++ {
		a, _, _, _ := eh.rela(i - 1)
		b, _, _, _ := eh.rela(i)
		if b < a {
			sorted = false
			break
		}
	}
	if !sorted {
		rs := make([]byte, len(eh.relocs))
		copy(rs, eh.relocs)
		recs := make([][]byte, n)
		for i := range n {
			recs[i] = rs[i*24 : i*24+24]
		}
		sort.SliceStable(recs, func(a, b int) bool { return le.Uint64(recs[a]) < le.Uint64(recs[b]) })
		out := make([]byte, 0, len(rs))
		for _, r := range recs {
			out = append(out, r...)
		}
		eh.relocs = out
	}
	d := eh.data
	ri := 0
	for off := 0; off+4 <= len(d); {
		length := le.Uint32(d[off:])
		if length == 0 {
			break
		}
		if length == 0xffffffff {
			return &UnsupportedError{Input: f.name, Feature: "64-bit .eh_frame records"}
		}
		size := 4 + int(length)
		if off+size > len(d) || length < 4 {
			return fmt.Errorf("%s: truncated .eh_frame record", f.name)
		}
		rb := ri
		for ri < n {
			o, _, _, _ := eh.rela(ri)
			if o >= uint64(off+size) {
				break
			}
			ri++
		}
		id := le.Uint32(d[off+4:])
		if id == 0 {
			f.cies = append(f.cies, cieRecord{off: uint32(off), size: uint32(size), relBegin: int32(rb), relEnd: int32(ri)})
		} else {
			cieOff := uint32(off+4) - id
			ci := int32(-1)
			for j := len(f.cies) - 1; j >= 0; j-- {
				if f.cies[j].off == cieOff {
					ci = int32(j)
					break
				}
			}
			if ci < 0 {
				return fmt.Errorf("%s: FDE at %#x refers to unknown CIE", f.name, off)
			}
			fr := fdeRecord{off: uint32(off), size: uint32(size), cie: ci, relBegin: int32(rb), relEnd: int32(ri)}
			if rb < ri {
				o, symIdx, _, _ := eh.rela(rb)
				if o == uint64(off+8) && int(symIdx) < f.nsyms {
					raw := f.sym(int(symIdx))
					x := f.symShndx(int(symIdx), raw)
					if x < uint32(len(f.sections)) {
						fr.target = f.sections[x]
					}
				}
			}
			if fr.target != nil {
				fi := int32(len(f.fdeList))
				f.fdeList = append(f.fdeList, fr)
				fr.target.fdes = append(fr.target.fdes, fi)
			}
		}
		off += size
	}
	return nil
}

// isCIdent reports whether name can be used in __start_/__stop_ symbols.
func isCIdent(name string) bool {
	if name == "" {
		return false
	}
	for i, c := range name {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// keptSection reports whether the section is a GC root by its kind.
func keptSection(s *section) bool {
	switch elf.SectionType(s.typ) {
	case elf.SHT_INIT_ARRAY, elf.SHT_FINI_ARRAY, elf.SHT_PREINIT_ARRAY, elf.SHT_NOTE:
		return true
	}
	if s.flags&shfGNURetain != 0 {
		return true
	}
	n := s.name
	return n == ".init" || n == ".fini" || strings.HasPrefix(n, ".ctors") || strings.HasPrefix(n, ".dtors") ||
		strings.HasPrefix(n, ".init_array") || strings.HasPrefix(n, ".fini_array") || strings.HasPrefix(n, ".preinit_array") ||
		n == ".jcr"
}
