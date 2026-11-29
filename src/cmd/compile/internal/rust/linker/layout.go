package linker

import (
	"debug/elf"
	"math/bits"
	"sort"
	"strings"
	"sync/atomic"
)

const pageSize = 4096

// outSection is a section of the output file: merged input sections or
// linker-synthesized contents.
type outSection struct {
	name    string
	typ     uint32
	flags   uint64
	align   uint64
	entsize uint64
	link    *outSection
	info    uint32
	members []*section
	size    uint64
	addr    uint64
	offset  uint64
	shndx   uint32
	rank    int
	order   int
	content []byte // synthesized contents built before writing, if any
	nobits  bool
	// capacity is the space reserved for the section (≥ size): the slack of
	// incremental links that patches grow into.
	capacity uint64
}

func (o *outSection) end() uint64 { return o.addr + o.size }

// span is the address and file space the section occupies.
func (o *outSection) span() uint64 { return max(o.size, o.capacity) }

// segment is a program header.
type segment struct {
	typ    elf.ProgType
	flags  elf.ProgFlag
	offset uint64
	vaddr  uint64
	filesz uint64
	memsz  uint64
	align  uint64
}

// gotSlot is one 8-byte entry of .got.
type gotSlot struct {
	sym  *Symbol
	kind uint8
}

const (
	slotGOT uint8 = iota
	slotTLSGDMod
	slotTLSGDOff
	slotTLSLDMod
	slotTLSLDOff
	slotGOTTP
	slotTLSDESC // first of two slots
	slotTLSDESC2
)

// verneedEntry is one (library, version) pair of .gnu.version_r.
type verneedEntry struct {
	dso  *dsoFile
	ver  int
	idx  uint16
	name string
}

// outputState is the layout of the output file.
type outputState struct {
	needGOTSym atomic.Bool
	needTLSLD  atomic.Bool

	sections []*outSection
	byName   map[string]*outSection
	segments []segment
	fileSize uint64
	base     uint64
	shoff    uint64

	interp, dynsym, dynstr, gnuHash, versym, verneed, relaDyn, relaPlt *outSection
	plt, gotPlt, dynamic, dynbss, ehFrame, ehFrameHdr                  *outSection
	symtab, strtab, shstrtab                                           *outSection

	gots      []gotSlot
	gotSec    *outSection
	tlsldIdx  int
	plts      []*Symbol
	dynSyms   []*Symbol // .dynsym order, from index 1
	nImports  int       // dynSyms[:nImports] are undefined
	dynstrB   []byte
	dynNames  map[string]uint32
	needed    []string
	verneeds  []verneedEntry
	nRelaDyn  int
	gotRelocs int // dynamic relocations of GOT slots and copies, first in .rela.dyn

	tlsStart, tlsEnd, tlsAlign uint64
	ehUsed                     uint32
	tp                         uint64

	ehFiles    []*objFile
	nFDEs      int
	initSym    *Symbol
	finiSym    *Symbol
	staticTLS  bool
	verneedNum int
}

// outName maps an input section to its output section name.
func outName(s *section) string {
	n := s.name
	if s.flags&uint64(elf.SHF_TLS) != 0 {
		if s.typ == uint32(elf.SHT_NOBITS) {
			return ".tbss"
		}
		return ".tdata"
	}
	for _, p := range [...]struct{ prefix, out string }{
		{".text.", ".text"},
		{".rodata.", ".rodata"},
		{".data.rel.ro.", ".data.rel.ro"},
		{".data.", ".data"},
		{".bss.", ".bss"},
		{".gcc_except_table.", ".gcc_except_table"},
		{".init_array.", ".init_array"},
		{".fini_array.", ".fini_array"},
		{".lrodata.", ".lrodata"},
		{".ldata.", ".ldata"},
		{".lbss.", ".lbss"},
		{".sdata.", ".sdata"},
		{".sbss.", ".sbss"},
	} {
		if strings.HasPrefix(n, p.prefix) {
			return p.out
		}
	}
	switch elf.SectionType(s.typ) {
	case elf.SHT_INIT_ARRAY:
		return ".init_array"
	case elf.SHT_FINI_ARRAY:
		return ".fini_array"
	case elf.SHT_PREINIT_ARRAY:
		return ".preinit_array"
	}
	return n
}

// sectionRank orders output sections into segments.
func sectionRank(o *outSection) int {
	alloc := o.flags&uint64(elf.SHF_ALLOC) != 0
	write := o.flags&uint64(elf.SHF_WRITE) != 0
	exec := o.flags&uint64(elf.SHF_EXECINSTR) != 0
	tls := o.flags&uint64(elf.SHF_TLS) != 0
	switch {
	case !alloc:
		return 100
	case o.name == ".interp":
		return 0
	case o.typ == uint32(elf.SHT_NOTE):
		return 1
	case o.name == ".gnu.hash":
		return 2
	case o.name == ".dynsym":
		return 3
	case o.name == ".dynstr":
		return 4
	case o.name == ".gnu.version":
		return 5
	case o.name == ".gnu.version_r":
		return 6
	case o.name == ".rela.dyn":
		return 7
	case o.name == ".rela.plt":
		return 8
	case !write && !exec:
		switch o.name {
		case ".eh_frame_hdr":
			return 12
		case ".eh_frame":
			return 13
		}
		return 10
	case exec:
		switch o.name {
		case ".init":
			return 20
		case ".plt":
			return 21
		case ".fini":
			return 24
		}
		return 22
	case tls && o.typ != uint32(elf.SHT_NOBITS):
		return 30
	case tls:
		return 31
	case isRelro(o):
		switch o.name {
		case ".preinit_array":
			return 32
		case ".init_array":
			return 33
		case ".fini_array":
			return 34
		case ".dynamic":
			return 36
		case ".got":
			return 37
		case ".got.plt":
			return 38
		}
		return 35
	case o.typ != uint32(elf.SHT_NOBITS):
		return 40
	}
	if o.name == ".dynbss" {
		return 52
	}
	return 50
}

func isRelro(o *outSection) bool {
	switch elf.SectionType(o.typ) {
	case elf.SHT_INIT_ARRAY, elf.SHT_FINI_ARRAY, elf.SHT_PREINIT_ARRAY, elf.SHT_DYNAMIC:
		return true
	}
	n := o.name
	return n == ".data.rel.ro" || n == ".got" || n == ".got.plt" || n == ".dynamic" ||
		n == ".init_array" || n == ".fini_array" || n == ".preinit_array" || n == ".ctors" || n == ".dtors" ||
		n == ".jcr" || n == ".data.rel.ro.local"
}

func alignUp(v, a uint64) uint64 {
	if a <= 1 {
		return v
	}
	return (v + a - 1) &^ (a - 1)
}

func (l *linker) newOut(name string, typ elf.SectionType, flags elf.SectionFlag, align uint64) *outSection {
	o := &outSection{name: name, typ: uint32(typ), flags: uint64(flags), align: align, order: len(l.out.sections)}
	l.out.sections = append(l.out.sections, o)
	return o
}

// layout assigns every live input section to an output section, sizes
// the synthesized sections and assigns addresses and file offsets.
func (l *linker) layout() error {
	out := &l.out
	out.byName = map[string]*outSection{}
	if l.o.mode == modeExec {
		out.base = 0x400000
	}
	// Input sections in input order.
	for _, f := range l.objs {
		for _, s := range f.sections {
			if s == nil || !s.live {
				continue
			}
			if (strings.HasPrefix(s.name, ".ctors") || strings.HasPrefix(s.name, ".dtors")) && s.size > 0 {
				return &UnsupportedError{Input: f.name, Feature: "section " + s.name}
			}
			name := outName(s)
			nobits := s.typ == uint32(elf.SHT_NOBITS)
			key := name
			if nobits {
				key += "\x00nobits"
			}
			o := out.byName[key]
			if o == nil {
				typ := elf.SectionType(s.typ)
				if typ == shtX86_64Unwind {
					typ = elf.SHT_PROGBITS
				}
				o = l.newOut(name, typ, 0, 1)
				o.nobits = nobits
				out.byName[key] = o
			}
			o.flags |= s.flags &^ (uint64(elf.SHF_GROUP) | shfGNURetain | uint64(elf.SHF_MERGE) | uint64(elf.SHF_STRINGS) | uint64(elf.SHF_COMPRESSED))
			o.align = max(o.align, s.align)
			o.members = append(o.members, s)
			s.out = o
		}
	}
	for _, name := range []string{".init_array", ".fini_array"} {
		if o := out.byName[name]; o != nil {
			sort.SliceStable(o.members, func(i, j int) bool {
				return initPriority(o.members[i].name) < initPriority(o.members[j].name)
			})
		}
	}
	if err := l.assignSlots(); err != nil {
		return err
	}
	l.buildDynamic()
	l.sizeEhFrame()
	if !l.o.stripAll {
		out.symtab = l.newOut(".symtab", elf.SHT_SYMTAB, 0, 8)
		out.strtab = l.newOut(".strtab", elf.SHT_STRTAB, 0, 1)
		out.symtab.link = out.strtab
		out.symtab.entsize = 24
	}
	out.shstrtab = l.newOut(".shstrtab", elf.SHT_STRTAB, 0, 1)
	l.collectSymtab()
	n := 1
	for _, o := range out.sections {
		n += len(o.name) + 1
	}
	out.shstrtab.size = uint64(n)
	// Sizes of input-backed sections.
	for _, o := range out.sections {
		if len(o.members) == 0 {
			continue
		}
		var off uint64
		for _, s := range o.members {
			off = alignUp(off, s.align)
			s.offset = off
			off += s.size
		}
		o.size = off
	}
	if l.o.incremental {
		for _, o := range out.sections {
			if movableOut(o) {
				o.capacity = slackFor(o.size)
			}
		}
	}
	for _, o := range out.sections {
		o.rank = sectionRank(o)
	}
	sort.SliceStable(out.sections, func(i, j int) bool {
		a, b := out.sections[i], out.sections[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		return a.order < b.order
	})
	// TLS template: .tdata aligned to the whole block's alignment.
	var tdata, tbss []*outSection
	for _, o := range out.sections {
		if o.flags&uint64(elf.SHF_TLS) != 0 && o.flags&uint64(elf.SHF_ALLOC) != 0 {
			out.tlsAlign = max(out.tlsAlign, o.align)
			if o.nobits {
				tbss = append(tbss, o)
			} else {
				tdata = append(tdata, o)
			}
		}
	}
	if len(tdata) > 0 {
		tdata[0].align = out.tlsAlign
	} else if len(tbss) > 0 {
		tbss[0].align = out.tlsAlign
	}
	return l.assignAddresses()
}

func initPriority(name string) int {
	for _, p := range []string{".init_array.", ".fini_array.", ".ctors.", ".dtors."} {
		if n, ok := atoiPrio(name, p); ok {
			return n
		}
	}
	return 65536
}

// segKind groups output sections into PT_LOAD segments.
func segKind(o *outSection) int {
	switch {
	case o.rank < 20:
		return 0 // R
	case o.rank < 30:
		return 1 // RX
	case o.rank < 40:
		return 2 // RW, RELRO
	case o.rank < 100:
		return 3 // RW
	}
	return 4 // not loaded
}

func (l *linker) assignAddresses() error {
	out := &l.out
	o := l.o
	// Program headers.
	hasNote, hasTLS, hasRelro := false, out.tlsAlign > 0, false
	kinds := [4]bool{}
	for _, s := range out.sections {
		k := segKind(s)
		if k < 4 {
			kinds[k] = true
		}
		if s.typ == uint32(elf.SHT_NOTE) && s.flags&uint64(elf.SHF_ALLOC) != 0 {
			hasNote = true
		}
		if k == 2 {
			hasRelro = true
		}
	}
	kinds[0] = true // headers
	nph := 0
	if o.mode != modeShared {
		nph += 2 // PHDR, INTERP
	}
	for _, k := range kinds {
		if k {
			nph++
		}
	}
	nph += 2 // DYNAMIC, GNU_STACK
	if out.ehFrameHdr != nil {
		nph++
	}
	if hasNote {
		nph++
	}
	if hasTLS {
		nph++
	}
	if hasRelro && o.zRelro {
		nph++
	}
	off := uint64(64 + nph*56)
	va := out.base + off
	type loadSeg struct {
		start, startOff, end, endOff uint64
		used                         bool
	}
	var loads [4]loadSeg
	loads[0] = loadSeg{start: out.base, startOff: 0, used: true}
	cur := 0
	var tlsStart, tlsEnd uint64
	tlsSeen := false
	for _, s := range out.sections {
		k := segKind(s)
		if k == 4 {
			continue
		}
		newSeg := k != cur
		if newSeg {
			loads[cur].end, loads[cur].endOff = va, off
			va = alignUp(va, pageSize) + off%pageSize
			cur = k
		}
		if s.align > pageSize {
			d := alignUp(va, s.align) - va
			va += d
			off += d
		} else {
			va = alignUp(va, s.align)
			off = alignUp(off, s.align)
		}
		if newSeg {
			loads[cur] = loadSeg{start: va, startOff: off, used: true}
		}
		s.addr, s.offset = va, off
		isTLS := s.flags&uint64(elf.SHF_TLS) != 0
		if isTLS {
			if !tlsSeen {
				tlsStart, tlsSeen = va, true
			}
			tlsEnd = max(tlsEnd, va+s.size)
		}
		switch {
		case s.nobits && isTLS:
			// .tbss occupies no address space outside the TLS template.
		case s.nobits:
			va += s.span()
		default:
			va += s.span()
			off += s.span()
		}
	}
	loads[cur].end, loads[cur].endOff = va, off
	// Non-allocated sections.
	for _, s := range out.sections {
		if segKind(s) != 4 {
			continue
		}
		off = alignUp(off, s.align)
		s.offset = off
		off += s.span()
	}
	off = alignUp(off, 8)
	out.shoff = off
	out.fileSize = off + uint64(len(out.sections)+1)*64
	out.tlsStart, out.tlsEnd = tlsStart, tlsEnd
	if hasTLS {
		out.tp = alignUp(tlsEnd, out.tlsAlign)
	}

	// Program headers.
	var segs []segment
	if o.mode != modeShared {
		segs = append(segs, segment{typ: elf.PT_PHDR, flags: elf.PF_R, offset: 64, vaddr: out.base + 64, filesz: uint64(nph * 56), memsz: uint64(nph * 56), align: 8})
		segs = append(segs, l.segFor(elf.PT_INTERP, elf.PF_R, out.interp, out.interp))
	}
	flags := [4]elf.ProgFlag{elf.PF_R, elf.PF_R | elf.PF_X, elf.PF_R | elf.PF_W, elf.PF_R | elf.PF_W}
	for k, ld := range loads {
		if !ld.used {
			continue
		}
		fileEnd := ld.endOff
		// Trailing NOBITS sections occupy memory only.
		segs = append(segs, segment{typ: elf.PT_LOAD, flags: flags[k], offset: ld.startOff, vaddr: ld.start,
			filesz: fileEnd - ld.startOff, memsz: ld.end - ld.start, align: pageSize})
	}
	segs = append(segs, l.segFor(elf.PT_DYNAMIC, elf.PF_R|elf.PF_W, out.dynamic, out.dynamic))
	if hasNote {
		var first, last *outSection
		for _, s := range out.sections {
			if s.typ == uint32(elf.SHT_NOTE) && s.flags&uint64(elf.SHF_ALLOC) != 0 {
				if first == nil {
					first = s
				}
				last = s
			}
		}
		segs = append(segs, l.segFor(elf.PT_NOTE, elf.PF_R, first, last))
		segs[len(segs)-1].align = first.align
	}
	if hasTLS {
		var tdataEnd uint64 = tlsStart
		var tlsOff uint64
		for _, s := range out.sections {
			if s.flags&uint64(elf.SHF_TLS) != 0 && !s.nobits {
				tdataEnd = s.addr + s.size
			}
		}
		for _, s := range out.sections {
			if s.flags&uint64(elf.SHF_TLS) != 0 {
				tlsOff = s.offset
				break
			}
		}
		segs = append(segs, segment{typ: elf.PT_TLS, flags: elf.PF_R, offset: tlsOff, vaddr: tlsStart,
			filesz: tdataEnd - tlsStart, memsz: tlsEnd - tlsStart, align: out.tlsAlign})
	}
	if out.ehFrameHdr != nil {
		segs = append(segs, l.segFor(elf.PT_GNU_EH_FRAME, elf.PF_R, out.ehFrameHdr, out.ehFrameHdr))
	}
	stackFlags := elf.PF_R | elf.PF_W
	if o.execStack {
		stackFlags |= elf.PF_X
	}
	segs = append(segs, segment{typ: elf.PT_GNU_STACK, flags: stackFlags, align: 16})
	if hasRelro && o.zRelro {
		ld := loads[2]
		segs = append(segs, segment{typ: elf.PT_GNU_RELRO, flags: elf.PF_R, offset: ld.startOff, vaddr: ld.start,
			filesz: ld.endOff - ld.startOff, memsz: alignUp(ld.end, pageSize) - ld.start, align: 1})
	}
	if len(segs) != nph {
		return linkErrorf("internal error: %d program headers, %d planned", len(segs), nph)
	}
	out.segments = segs
	for i, s := range out.sections {
		s.shndx = uint32(i + 1)
	}
	return nil
}

func (l *linker) segFor(typ elf.ProgType, flags elf.ProgFlag, first, last *outSection) segment {
	if first == nil {
		return segment{typ: typ, flags: flags, align: 1}
	}
	return segment{typ: typ, flags: flags, offset: first.offset, vaddr: first.addr,
		filesz: last.offset + last.size - first.offset, memsz: last.addr + last.size - first.addr, align: max(first.align, 1)}
}

// assignSlots assigns GOT, PLT and TLS slots and the copy relocations'
// space.
func (l *linker) assignSlots() error {
	out := &l.out
	syms := make([]*Symbol, 0, len(l.symList)+len(l.localNeeds))
	syms = append(syms, l.symList...)
	sort.SliceStable(l.localNeeds, func(i, j int) bool {
		a, b := l.localNeeds[i], l.localNeeds[j]
		if a.file.priority != b.file.priority {
			return a.file.priority < b.file.priority
		}
		return a.esym < b.esym
	})
	syms = append(syms, l.localNeeds...)
	for _, s := range syms {
		n := s.needs.Load()
		if n&needGOT != 0 {
			s.gotIdx = int32(len(out.gots))
			out.gots = append(out.gots, gotSlot{s, slotGOT})
		}
		if n&needTLSGD != 0 {
			s.tlsgdIdx = int32(len(out.gots))
			out.gots = append(out.gots, gotSlot{s, slotTLSGDMod}, gotSlot{s, slotTLSGDOff})
		}
		if n&needTLSDESC != 0 {
			s.tlsdescIdx = int32(len(out.gots))
			out.gots = append(out.gots, gotSlot{s, slotTLSDESC}, gotSlot{s, slotTLSDESC2})
		}
		if n&needGOTTP != 0 {
			s.gottpIdx = int32(len(out.gots))
			out.gots = append(out.gots, gotSlot{s, slotGOTTP})
		}
		if n&needPLT != 0 && !s.copyRel && (l.isPreemptible(s) || n&needCanonical != 0) {
			s.pltIdx = int32(len(out.plts))
			out.plts = append(out.plts, s)
		}
	}
	out.tlsldIdx = -1
	if out.needTLSLD.Load() {
		out.tlsldIdx = len(out.gots)
		out.gots = append(out.gots, gotSlot{nil, slotTLSLDMod}, gotSlot{nil, slotTLSLDOff})
	}
	if len(out.gots) > 0 || out.needGOTSym.Load() || l.symtab["_GLOBAL_OFFSET_TABLE_"] != nil && l.symtab["_GLOBAL_OFFSET_TABLE_"].synth == synthGOT {
		g := l.newOut(".got", elf.SHT_PROGBITS, elf.SHF_ALLOC|elf.SHF_WRITE, 8)
		g.size = uint64(len(out.gots)) * 8
		g.entsize = 8
		out.gotSec = g
	}
	if len(out.plts) > 0 {
		p := l.newOut(".plt", elf.SHT_PROGBITS, elf.SHF_ALLOC|elf.SHF_EXECINSTR, 16)
		p.size = uint64(len(out.plts)) * 16
		p.entsize = 16
		out.plt = p
		gp := l.newOut(".got.plt", elf.SHT_PROGBITS, elf.SHF_ALLOC|elf.SHF_WRITE, 8)
		gp.size = uint64(3+len(out.plts)) * 8
		gp.entsize = 8
		out.gotPlt = gp
	}
	// Copy relocations.
	var copies []*Symbol
	for _, s := range l.symList {
		if s.copyRel {
			copies = append(copies, s)
		}
	}
	if len(copies) > 0 {
		b := l.newOut(".dynbss", elf.SHT_NOBITS, elf.SHF_ALLOC|elf.SHF_WRITE, 1)
		b.nobits = true
		var off uint64
		seen := map[[2]uint64]uint64{}
		for _, s := range copies {
			raw := s.dso.dynsym[int(s.dsoSym)*24:]
			v := le.Uint64(raw[8:])
			key := [2]uint64{uint64(s.dso.priority), v}
			if o, ok := seen[key]; ok {
				s.copyAddr = o
				continue
			}
			a := uint64(1) << min(bits.TrailingZeros64(v|64), 6)
			b.align = max(b.align, a)
			off = alignUp(off, a)
			seen[key] = off
			s.copyAddr = off
			off += max(s.size, 1)
		}
		b.size = off
		out.dynbss = b
	}
	return nil
}

// decideCopyRelocs turns imported data referenced as if it were local into
// copies in the executable, exporting every alias of each copy so the
// library binds to it too.
func (l *linker) decideCopyRelocs() error {
	var aliases []*Symbol
	for _, s := range l.symList {
		if s.needs.Load()&needCopy == 0 || s.dso == nil {
			continue
		}
		if l.o.mode == modeShared {
			return linkErrorf("copy relocation against %s in a shared object", s.name)
		}
		s.copyRel = true
		s.exported = true
		d := s.dso
		v := le.Uint64(d.dynsym[int(s.dsoSym)*24+8:])
		for i := 1; i < len(d.dynsym)/24; i++ {
			if i == int(s.dsoSym) {
				continue
			}
			raw := d.dynsym[i*24:]
			if le.Uint64(raw[8:]) != v || le.Uint16(raw[6:]) == shnUndef || elf.ST_TYPE(raw[4]) != elf.STT_OBJECT || !d.usable(i) {
				continue
			}
			a := l.intern(string(d.symName(i)))
			if a.file != nil || a.copyRel {
				continue
			}
			a.dso, a.dsoSym = d, int32(i)
			a.typ = elf.STT_OBJECT
			a.size = le.Uint64(raw[16:])
			aliases = append(aliases, a)
		}
	}
	for _, a := range aliases {
		a.copyRel = true
		a.exported = true
		a.needs.Or(needCopy | needDynsym)
	}
	return nil
}

// buildDynamic collects the dynamic symbols, version requirements and
// needed libraries, and sizes the dynamic-linking sections.
func (l *linker) buildDynamic() {
	out := &l.out
	o := l.o
	if o.mode != modeShared {
		out.interp = l.newOut(".interp", elf.SHT_PROGBITS, elf.SHF_ALLOC, 1)
		out.interp.content = append([]byte(o.dynLinker), 0)
		out.interp.size = uint64(len(out.interp.content))
	}
	var imports, exports []*Symbol
	for _, s := range l.symList {
		switch {
		case s.copyRel || s.exported && s.file != nil:
			exports = append(exports, s)
		case s.needs.Load()&needDynsym != 0 && l.isImported(s):
			imports = append(imports, s)
		case s.pltIdx >= 0 || s.needs.Load()&needDynsym != 0 && l.isPreemptible(s):
			imports = append(imports, s)
		}
	}
	// .dynstr
	out.dynNames = map[string]uint32{}
	out.dynstrB = []byte{0}
	str := func(s string) uint32 {
		if off, ok := out.dynNames[s]; ok {
			return off
		}
		off := uint32(len(out.dynstrB))
		out.dynstrB = append(out.dynstrB, s...)
		out.dynstrB = append(out.dynstrB, 0)
		out.dynNames[s] = off
		return off
	}
	seenSo := map[string]bool{}
	for _, d := range l.dsos {
		if d.needed && !seenSo[d.soname] {
			seenSo[d.soname] = true
			out.needed = append(out.needed, d.soname)
			str(d.soname)
		}
	}
	if o.soname != "" {
		str(o.soname)
	}
	rpath := strings.Join(o.rpaths, ":")
	if rpath != "" {
		str(rpath)
	}
	// Versions of imports.
	verIdx := uint16(2)
	assignVer := func(s *Symbol) {
		s.verIdx = 1
		if s.dso == nil || s.dso.versym == nil {
			return
		}
		v := int(s.dso.ver(int(s.dsoSym)) & 0x7fff)
		if v < 2 || v >= len(s.dso.verdefs) || s.dso.verdefs[v] == "" {
			return
		}
		if s.dso.verneedIdx[v] == 0 {
			s.dso.verneedIdx[v] = verIdx
			out.verneeds = append(out.verneeds, verneedEntry{dso: s.dso, ver: v, idx: verIdx, name: s.dso.verdefs[v]})
			verIdx++
		}
		s.verIdx = s.dso.verneedIdx[v]
	}
	for _, s := range imports {
		assignVer(s)
	}
	for _, s := range exports {
		if s.copyRel {
			assignVer(s)
		} else {
			s.verIdx = 1
		}
	}
	// GNU hash order for the exports.
	nb := uint32(len(exports)/4 + 1)
	hashes := make(map[*Symbol]uint32, len(exports))
	for _, s := range exports {
		hashes[s] = gnuHashOf(s.dynName())
	}
	sort.SliceStable(exports, func(i, j int) bool { return hashes[exports[i]]%nb < hashes[exports[j]]%nb })
	out.dynSyms = append(append(out.dynSyms, imports...), exports...)
	out.nImports = len(imports)
	for i, s := range out.dynSyms {
		s.dynIdx = int32(i + 1)
		str(s.dynName())
	}
	sort.SliceStable(out.verneeds, func(i, j int) bool { return out.verneeds[i].dso.priority < out.verneeds[j].dso.priority })
	for _, v := range out.verneeds {
		str(v.name)
		str(v.dso.soname)
		if !seenSo[v.dso.soname] {
			// A version needed from a library that is not DT_NEEDED cannot happen.
			seenSo[v.dso.soname] = true
			out.needed = append(out.needed, v.dso.soname)
		}
	}
	out.dynsym = l.newOut(".dynsym", elf.SHT_DYNSYM, elf.SHF_ALLOC, 8)
	out.dynsym.size = uint64(1+len(out.dynSyms)) * 24
	out.dynsym.entsize = 24
	out.dynsym.info = 1
	out.dynstr = l.newOut(".dynstr", elf.SHT_STRTAB, elf.SHF_ALLOC, 1)
	out.dynstr.content = out.dynstrB
	out.dynstr.size = uint64(len(out.dynstrB))
	out.dynsym.link = out.dynstr

	out.gnuHash = l.newOut(".gnu.hash", elf.SHT_GNU_HASH, elf.SHF_ALLOC, 8)
	out.gnuHash.content = l.buildGNUHash(exports, nb, hashes)
	out.gnuHash.size = uint64(len(out.gnuHash.content))
	out.gnuHash.link = out.dynsym

	if len(out.verneeds) > 0 {
		out.versym = l.newOut(".gnu.version", elf.SHT_GNU_VERSYM, elf.SHF_ALLOC, 2)
		out.versym.size = uint64(1+len(out.dynSyms)) * 2
		out.versym.entsize = 2
		out.versym.link = out.dynsym
		out.verneed = l.newOut(".gnu.version_r", elf.SHT_GNU_VERNEED, elf.SHF_ALLOC, 8)
		out.verneed.content = l.buildVerneed()
		out.verneed.size = uint64(len(out.verneed.content))
		out.verneed.info = uint32(out.verneedNum)
		out.verneed.link = out.dynstr
	}

	// Dynamic relocations.
	n := 0
	for _, g := range out.gots {
		if l.gotSlotReloc(g) != rNone {
			n++
		}
	}
	for _, s := range l.symList {
		if s.copyRel && s.copyAddrLeader() {
			n++
		}
	}
	out.gotRelocs = n
	for _, s := range l.liveRelocSecs {
		s.dynRelocBase = uint32(n)
		n += int(s.dynRelocs)
	}
	out.nRelaDyn = n
	if n > 0 || l.o.incremental {
		out.relaDyn = l.newOut(".rela.dyn", elf.SHT_RELA, elf.SHF_ALLOC, 8)
		out.relaDyn.size = uint64(n) * 24
		if l.o.incremental {
			// Slack entries stay R_X86_64_NONE until a patch uses them.
			out.relaDyn.size = uint64(n+max(n/4, 64)) * 24
		}
		out.relaDyn.entsize = 24
		out.relaDyn.link = out.dynsym
	}
	if len(out.plts) > 0 {
		out.relaPlt = l.newOut(".rela.plt", elf.SHT_RELA, elf.SHF_ALLOC, 8)
		out.relaPlt.size = uint64(len(out.plts)) * 24
		out.relaPlt.entsize = 24
		out.relaPlt.link = out.dynsym
	}
	if s := l.symtab["_init"]; s != nil && s.file != nil {
		out.initSym = s
	}
	if s := l.symtab["_fini"]; s != nil && s.file != nil {
		out.finiSym = s
	}
	out.dynamic = l.newOut(".dynamic", elf.SHT_DYNAMIC, elf.SHF_ALLOC|elf.SHF_WRITE, 8)
	out.dynamic.entsize = 16
	out.dynamic.link = out.dynstr
	out.dynamic.size = uint64(l.dynamicCount()) * 16
}

// copyAddrLeader reports whether s is the first of the symbols sharing its
// copy (aliases share one R_X86_64_COPY).
func (s *Symbol) copyAddrLeader() bool { return s.needs.Load()&needCopy != 0 && !s.copyAlias }

func (l *linker) buildGNUHash(exports []*Symbol, nb uint32, hashes map[*Symbol]uint32) []byte {
	out := &l.out
	n := len(exports)
	symoffset := uint32(1 + out.nImports)
	bloomWords := uint32(1)
	for bloomWords*64 < uint32(n)*12 {
		bloomWords *= 2
	}
	const shift = 26
	b := make([]byte, 16+bloomWords*8+nb*4+uint32(n)*4)
	le.PutUint32(b, nb)
	le.PutUint32(b[4:], symoffset)
	le.PutUint32(b[8:], bloomWords)
	le.PutUint32(b[12:], shift)
	bloom := b[16:]
	buckets := b[16+bloomWords*8:]
	chain := buckets[nb*4:]
	for i, s := range exports {
		h := hashes[s]
		w := (h / 64) % bloomWords
		v := le.Uint64(bloom[w*8:])
		v |= 1<<(h%64) | 1<<((h>>shift)%64)
		le.PutUint64(bloom[w*8:], v)
		bk := h % nb
		if le.Uint32(buckets[bk*4:]) == 0 {
			le.PutUint32(buckets[bk*4:], symoffset+uint32(i))
		}
		last := i == n-1 || hashes[exports[i+1]]%nb != bk
		c := h &^ 1
		if last {
			c |= 1
		}
		le.PutUint32(chain[i*4:], c)
	}
	return b
}

func (l *linker) buildVerneed() []byte {
	out := &l.out
	var b []byte
	type group struct {
		dso  *dsoFile
		vers []verneedEntry
	}
	var groups []*group
	for _, v := range out.verneeds {
		if len(groups) == 0 || groups[len(groups)-1].dso != v.dso {
			groups = append(groups, &group{dso: v.dso})
		}
		g := groups[len(groups)-1]
		g.vers = append(g.vers, v)
	}
	for gi, g := range groups {
		start := len(b)
		b = append(b, make([]byte, 16)...)
		h := b[start:]
		le.PutUint16(h, 1)
		le.PutUint16(h[2:], uint16(len(g.vers)))
		le.PutUint32(h[4:], out.dynNames[g.dso.soname])
		le.PutUint32(h[8:], 16)
		for i, v := range g.vers {
			a := len(b)
			b = append(b, make([]byte, 16)...)
			e := b[a:]
			le.PutUint32(e, sysvHashOf(v.name))
			le.PutUint16(e[6:], v.idx)
			le.PutUint32(e[8:], out.dynNames[v.name])
			if i < len(g.vers)-1 {
				le.PutUint32(e[12:], 16)
			}
		}
		if gi < len(groups)-1 {
			le.PutUint32(b[start+12:], uint32(len(b)-start))
		}
	}
	out.verneedNum = len(groups)
	return b
}

// dynamicCount is the number of .dynamic entries writeDynamic writes.
func (l *linker) dynamicCount() int {
	return len(l.dynamicEntries())
}

type dynEntry struct {
	tag elf.DynTag
	val func() uint64
}

func (l *linker) dynamicEntries() []dynEntry {
	out := &l.out
	o := l.o
	var e []dynEntry
	c := func(v uint64) func() uint64 { return func() uint64 { return v } }
	for _, n := range out.needed {
		e = append(e, dynEntry{elf.DT_NEEDED, c(uint64(out.dynNames[n]))})
	}
	if o.soname != "" {
		e = append(e, dynEntry{elf.DT_SONAME, c(uint64(out.dynNames[o.soname]))})
	}
	if len(o.rpaths) > 0 {
		e = append(e, dynEntry{elf.DT_RUNPATH, c(uint64(out.dynNames[strings.Join(o.rpaths, ":")]))})
	}
	if out.initSym != nil {
		e = append(e, dynEntry{elf.DT_INIT, func() uint64 { return l.symAddr(out.initSym) }})
	}
	if out.finiSym != nil {
		e = append(e, dynEntry{elf.DT_FINI, func() uint64 { return l.symAddr(out.finiSym) }})
	}
	for _, a := range []struct {
		name     string
		addr, sz elf.DynTag
	}{
		{".preinit_array", elf.DT_PREINIT_ARRAY, elf.DT_PREINIT_ARRAYSZ},
		{".init_array", elf.DT_INIT_ARRAY, elf.DT_INIT_ARRAYSZ},
		{".fini_array", elf.DT_FINI_ARRAY, elf.DT_FINI_ARRAYSZ},
	} {
		if s := out.byName[a.name]; s != nil {
			e = append(e, dynEntry{a.addr, func() uint64 { return s.addr }}, dynEntry{a.sz, func() uint64 { return s.size }})
		}
	}
	e = append(e,
		dynEntry{elf.DT_GNU_HASH, func() uint64 { return out.gnuHash.addr }},
		dynEntry{elf.DT_STRTAB, func() uint64 { return out.dynstr.addr }},
		dynEntry{elf.DT_SYMTAB, func() uint64 { return out.dynsym.addr }},
		dynEntry{elf.DT_STRSZ, func() uint64 { return out.dynstr.size }},
		dynEntry{elf.DT_SYMENT, c(24)})
	if o.mode != modeShared {
		e = append(e, dynEntry{elf.DT_DEBUG, c(0)})
	}
	if out.relaPlt != nil {
		e = append(e,
			dynEntry{elf.DT_PLTGOT, func() uint64 { return out.gotPlt.addr }},
			dynEntry{elf.DT_PLTRELSZ, func() uint64 { return out.relaPlt.size }},
			dynEntry{elf.DT_PLTREL, c(uint64(elf.DT_RELA))},
			dynEntry{elf.DT_JMPREL, func() uint64 { return out.relaPlt.addr }})
	}
	if out.relaDyn != nil {
		e = append(e,
			dynEntry{elf.DT_RELA, func() uint64 { return out.relaDyn.addr }},
			dynEntry{elf.DT_RELASZ, func() uint64 { return out.relaDyn.size }},
			dynEntry{elf.DT_RELAENT, c(24)})
	}
	if out.versym != nil {
		e = append(e,
			dynEntry{elf.DT_VERSYM, func() uint64 { return out.versym.addr }},
			dynEntry{elf.DT_VERNEED, func() uint64 { return out.verneed.addr }},
			dynEntry{elf.DT_VERNEEDNUM, func() uint64 { return uint64(out.verneedNum) }})
	}
	e = append(e, dynEntry{elf.DT_FLAGS, func() uint64 {
		f := uint64(elf.DF_BIND_NOW)
		if o.bsymbolic && o.mode == modeShared {
			f |= uint64(elf.DF_SYMBOLIC)
		}
		if o.zOrigin {
			f |= uint64(elf.DF_ORIGIN)
		}
		if out.staticTLS {
			f |= uint64(elf.DF_STATIC_TLS)
		}
		return f
	}})
	f1 := uint64(elf.DF_1_NOW) | uint64(o.zFlags1)
	if o.mode == modePIE {
		f1 |= uint64(elf.DF_1_PIE)
	}
	e = append(e, dynEntry{elf.DT_FLAGS_1, c(f1)})
	e = append(e, dynEntry{elf.DT_NULL, c(0)})
	return e
}

// sizeEhFrame selects the live FDEs and their CIEs and assigns their
// offsets in the output .eh_frame.
func (l *linker) sizeEhFrame() {
	out := &l.out
	var off uint32
	for _, f := range l.objs {
		if f.ehFrame == nil {
			continue
		}
		used := false
		for i := range f.fdeList {
			fd := &f.fdeList[i]
			if !fd.target.live {
				continue
			}
			c := &f.cies[fd.cie]
			if !c.used {
				c.used = true
				c.outOff = off
				off += c.size
			}
			fd.outOff = off
			off += fd.size
			out.nFDEs++
			used = true
		}
		if used {
			out.ehFiles = append(out.ehFiles, f)
		}
	}
	if off == 0 {
		return
	}
	eh := l.newOut(".eh_frame", elf.SHT_PROGBITS, elf.SHF_ALLOC, 8)
	eh.size = uint64(off) + 4 // zero terminator
	out.ehUsed = off
	out.ehFrame = eh
	hdr := l.newOut(".eh_frame_hdr", elf.SHT_PROGBITS, elf.SHF_ALLOC, 4)
	hdr.size = 12 + uint64(out.nFDEs)*8
	out.ehFrameHdr = hdr
	if l.o.incremental {
		eh.capacity = slackFor(eh.size)
		hdr.capacity = 12 + uint64(out.nFDEs+max(out.nFDEs/4, 256))*8
	}
}

// collectSymtab selects the .symtab entries and sizes .symtab/.strtab.
func (l *linker) collectSymtab() {
	out := &l.out
	if out.symtab == nil {
		return
	}
	strSize := 1
	for _, f := range l.objs {
		for i := 1; i < f.firstGlobal; i++ {
			s := &f.locals[i]
			if s.typ == elf.STT_SECTION || s.typ == elf.STT_FILE || s.sec == nil || !s.sec.live {
				continue
			}
			name := f.symName(f.sym(i))
			if len(name) == 0 || strings.HasPrefix(name, ".L") {
				continue
			}
			s.name = name
			l.symtabLocals = append(l.symtabLocals, s)
			strSize += len(name) + 1
		}
	}
	for _, s := range l.symList {
		switch {
		case s.file != nil && !s.discarded && (s.sec == nil && (s.abs || s.rank == rankCommon) || s.sec != nil && s.sec.live):
			if s.vis == uint8(elf.STV_HIDDEN) || s.vis == uint8(elf.STV_INTERNAL) {
				l.symtabLocals = append(l.symtabLocals, s)
			} else {
				l.symtabGlobals = append(l.symtabGlobals, s)
			}
		case s.copyRel || s.dynIdx > 0:
			l.symtabGlobals = append(l.symtabGlobals, s)
		default:
			continue
		}
		strSize += len(s.name) + 1
	}
	out.symtab.size = uint64(1+len(l.symtabLocals)+len(l.symtabGlobals)) * 24
	out.symtab.info = uint32(1 + len(l.symtabLocals))
	out.strtab.size = uint64(strSize)
	if l.o.incremental {
		out.symtab.capacity = slackFor(out.symtab.size)
		out.strtab.capacity = slackFor(out.strtab.size)
	}
}
