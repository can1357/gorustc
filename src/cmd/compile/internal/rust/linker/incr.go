package linker

import (
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// This file holds what full links record for incremental relinking: the
// identity and content hash of every input section that a patch may
// rewrite, the relocation sites whose values depend on where such
// sections are placed, and the link state file that carries both to the
// next link.

// statePath is the link state file of an output.
func statePath(output string) string { return output + ".gorustc-link" }

// stateVersion changes whenever the state format or the meaning of its
// contents changes.
const stateVersion = 3

// movableOut reports whether input sections of o may be rewritten, moved,
// added or removed by a patch: plain code and data, not TLS templates,
// init/fini arrays, notes or synthesized sections.
func movableOut(o *outSection) bool {
	if o.flags&uint64(elf.SHF_TLS) != 0 || o.flags&uint64(elf.SHF_ALLOC) == 0 || len(o.members) == 0 {
		return false
	}
	switch o.name {
	case ".text", ".rodata", ".data.rel.ro", ".data", ".bss", ".gcc_except_table",
		".lrodata", ".ldata", ".lbss", ".sdata", ".sbss":
		return true
	}
	return false
}

// slackFor is the capacity reserved for a section of n bytes in an
// incremental output.
func slackFor(n uint64) uint64 { return alignUp(n+max(n/4, 4096), 16) }

// sectionKey identifies a section within its object across builds: its
// name and, for repeated names, its occurrence number.
func sectionKey(name string, dup int) string {
	if dup == 0 {
		return name
	}
	return name + "\x00" + strconv.Itoa(dup)
}

// assignKeys gives every loaded section of f its key.
func (f *objFile) assignKeys() {
	seen := map[string]int{}
	for _, s := range f.sections {
		if s == nil || s.key != "" {
			continue
		}
		n := seen[s.name]
		seen[s.name] = n + 1
		s.key = sectionKey(s.name, n)
	}
	if f.ehFrame != nil {
		f.ehFrame.key = ".eh_frame"
	}
}

// identityHasher hashes sections by contents and by the identity of
// their relocation targets, so that equal hashes across builds mean equal
// bytes once relocated against the same symbols.
type identityHasher struct {
	h contentHash
}

func newIdentityHasher() *identityHasher {
	ih := &identityHasher{}
	ih.h.reset()
	return ih
}

func (ih *identityHasher) u64(v uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	ih.h.write(b[:])
}

func (ih *identityHasher) str(s string) {
	ih.u64(uint64(len(s)))
	ih.h.writeString(s)
}

// tagged hashes a one-byte tag and a string.
func (ih *identityHasher) tagged(tag byte, s string) {
	ih.u64(uint64(len(s))<<8 | uint64(tag))
	ih.h.writeString(s)
}

// target hashes the identity of symbol index si of f.
func (ih *identityHasher) target(f *objFile, si uint32) {
	if si == 0 || int(si) >= f.nsyms {
		ih.u64(0)
		return
	}
	raw := f.sym(int(si))
	if int(si) >= f.firstGlobal {
		ih.tagged('G', f.symName(raw))
		return
	}
	x := f.symShndx(int(si), raw)
	switch {
	case x == shnAbs:
		ih.str("A")
		ih.u64(le.Uint64(raw[8:]))
	case x < uint32(len(f.sections)) && f.sections[x] != nil:
		ih.tagged('S', f.sections[x].key)
		ih.u64(le.Uint64(raw[8:]))
		if elf.ST_TYPE(raw[4]) != elf.STT_SECTION {
			ih.str(f.symName(raw))
		}
	case f.ehFrame != nil && x == f.ehFrame.shndx:
		ih.str("E")
		ih.u64(le.Uint64(raw[8:]))
	default:
		ih.str("U")
	}
}

func (ih *identityHasher) relocs(f *objFile, s *section, from, to int, shift uint64) {
	for i := from; i < to; i++ {
		off, si, typ, add := s.rela(i)
		ih.u64(off - shift)
		ih.u64(uint64(typ))
		ih.u64(uint64(add))
		ih.target(f, si)
	}
}

func (ih *identityHasher) sum() [16]byte {
	d := ih.h.sum()
	ih.h.reset()
	return d
}

// sectionHash hashes s: its kind, size, contents and relocations.
func (ih *identityHasher) sectionHash(s *section) [16]byte {
	ih.str(s.name)
	ih.u64(uint64(s.typ))
	ih.u64(s.flags)
	ih.u64(s.align)
	ih.u64(s.size)
	ih.h.write(s.data)
	ih.relocs(s.file, s, 0, s.nrelocs(), 0)
	return ih.sum()
}

// stateHash is the hash the link state records for s: its unit's hash
// for the main section of a unit, its identity hash otherwise.
func (ih *identityHasher) stateHash(s *section) [16]byte {
	if s.hasUHash {
		return s.uhash
	}
	return ih.sectionHash(s)
}

// cieHash hashes a CIE of f.
func (ih *identityHasher) cieHash(f *objFile, c *cieRecord) [16]byte {
	ih.h.write(f.ehFrame.data[c.off : c.off+c.size])
	ih.relocs(f, f.ehFrame, int(c.relBegin), int(c.relEnd), uint64(c.off))
	return ih.sum()
}

// fdeHash hashes the FDEs describing section s (with their CIEs).
func (ih *identityHasher) fdeHash(s *section) [16]byte {
	f := s.file
	for _, fi := range s.fdes {
		fd := &f.fdeList[fi]
		b := f.ehFrame.data[fd.off : fd.off+fd.size]
		ih.h.write(b[:4])
		ih.h.write(b[8:])
		c := &f.cies[fd.cie]
		ih.h.write(f.ehFrame.data[c.off : c.off+c.size])
		ih.relocs(f, f.ehFrame, int(c.relBegin), int(c.relEnd), uint64(c.off))
		ih.relocs(f, f.ehFrame, int(fd.relBegin), int(fd.relEnd), uint64(fd.off))
	}
	return ih.sum()
}

// siteKind is how a recorded relocation site's value is computed from
// its target's address S, the site address P and the addend A.
type siteKind uint8

const (
	sitePC32     siteKind = iota + 1 // int32 S+A-P
	sitePC64                         // S+A-P
	siteAbs64                        // S+A
	siteAbs32                        // uint32 S+A
	siteAbs32S                       // int32 S+A
	siteJmpRelax                     // int32 S+A-P+1 at the site (a relaxed `jmp *GOT` displacement)
	siteGOTOff64                     // S+A-GOT
	siteSize32                       // uint32 size+A
	siteSize64                       // size+A
	siteGOTSlot                      // 8-byte S in .got (+ the RELATIVE addend)
	siteDynsym                       // st_value of a .dynsym entry
	siteSymtab                       // st_value of a .symtab entry
)

// site is a place in the output whose value depends on the address of a
// symbol or section that a patch may move.
type site struct {
	owner   int32 // patchable section whose contents hold the site (or whose FDE does); -1: fixed
	kind    siteKind
	tgtSym  int32 // global symbol id, or -1
	tgtSec  int32 // patchable section id of a local target
	tgtOff  uint64
	add     int64
	fileOff uint64
	addr    uint64
	rela    int32 // index in .rela.dyn of the R_X86_64_RELATIVE carrying the value, or -1
}

// recorder collects the sites of one relocation pass.
type recorder struct {
	owner       int32
	sites       []site
	unpatchable string // why the output cannot be patched, if it cannot
}

// movable reports whether t may change address in a patch; it returns the
// identity a site records for it.
func (l *linker) movableTarget(t *Symbol) (sym int32, sec int32, off uint64, ok bool) {
	if t != nil && t.patched {
		return t.id, -1, 0, t.pSec >= 0
	}
	if t == nil || t.sec == nil || !t.sec.movable {
		return -1, -1, 0, false
	}
	if t.local {
		return -1, t.sec.pid - 1, t.value, true
	}
	return t.id, -1, 0, true
}

func (r *recorder) add(l *linker, t *Symbol, k siteKind, fileOff, addr uint64, a int64, rela int32) {
	if r == nil {
		return
	}
	sym, sec, off, ok := l.movableTarget(t)
	if !ok {
		return
	}
	r.sites = append(r.sites, site{owner: r.owner, kind: k, tgtSym: sym, tgtSec: sec, tgtOff: off, add: a, fileOff: fileOff, addr: addr, rela: rela})
}

// applySite writes the value of site st into buf given its target's
// current address S and size Z.
func applySite(buf []byte, st *site, S, Z, gotBase uint64, relaOff uint64) {
	loc := buf[st.fileOff:]
	A := uint64(st.add)
	switch st.kind {
	case sitePC32:
		le.PutUint32(loc, uint32(S+A-st.addr))
	case sitePC64:
		le.PutUint64(loc, S+A-st.addr)
	case siteAbs64:
		le.PutUint64(loc, S+A)
	case siteAbs32, siteAbs32S:
		le.PutUint32(loc, uint32(S+A))
	case siteJmpRelax:
		le.PutUint32(loc, uint32(S+A-st.addr+1))
	case siteGOTOff64:
		le.PutUint64(loc, S+A-gotBase)
	case siteSize32:
		le.PutUint32(loc, uint32(Z+A))
	case siteSize64:
		le.PutUint64(loc, Z+A)
	case siteGOTSlot, siteDynsym, siteSymtab:
		le.PutUint64(loc, S+A)
	}
	if st.rela >= 0 {
		le.PutUint64(buf[relaOff+uint64(st.rela)*24+16:], S+A)
	}
}

// fileStamp identifies the version of an input file without reading it.
type fileStamp struct {
	path  string
	dev   uint64
	ino   uint64
	size  int64
	mtime int64
}

func stampOf(path string) (fileStamp, bool) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return fileStamp{}, false
	}
	return fileStamp{path: path, dev: uint64(st.Dev), ino: st.Ino, size: st.Size, mtime: st.Mtim.Sec*1e9 + st.Mtim.Nsec}, true
}

func (a fileStamp) same(b fileStamp) bool {
	return a.dev == b.dev && a.ino == b.ino && a.size == b.size && a.mtime == b.mtime
}

// optionsHash hashes everything about a link except the contents of the
// command-line objects: the command line with object paths replaced by a
// token and the temporary directory tmp (Config.TempDir) by another, the
// working directory and the linker's state version.
func optionsHash(args []string, dir, tmp string, objPaths map[string]bool) [32]byte {
	h := sha256.New()
	var b []byte
	b = binary.LittleEndian.AppendUint64(b, stateVersion)
	b = append(b, dir...)
	b = append(b, 0)
	for _, a := range args {
		if objPaths[a] || objPaths[absPath(dir, a)] {
			a = "\x00object"
		} else if tmp != "" && strings.Contains(a, tmp) {
			a = strings.ReplaceAll(a, tmp, "\x00tmp")
		}
		b = append(b, a...)
		b = append(b, 0)
	}
	h.Write(b)
	var d [32]byte
	h.Sum(d[:0])
	return d
}

func absPath(dir, p string) string {
	if filepath.IsAbs(p) || dir == "" {
		return p
	}
	return filepath.Join(dir, p)
}

// writeFileAtomic writes data to path through a temporary file.
func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// collectSites appends the sites of finished relocation passes.
func (l *linker) collectSites(recs []*recorder) {
	for _, r := range recs {
		if r == nil {
			continue
		}
		if r.unpatchable != "" && l.unpatchable == "" {
			l.unpatchable = r.unpatchable
		}
		l.sites = append(l.sites, r.sites...)
	}
}

// assignPatchIDs numbers the live sections of the command-line objects for
// the link state and decides which ones a patch may move.
func (l *linker) assignPatchIDs() {
	l.gotRec = &recorder{owner: -1}
	n := int32(0)
	for _, f := range l.direct {
		f.assignKeys()
		if len(f.comdats) > 0 {
			l.unpatchable = f.name + " has COMDAT groups"
		}
		if f.hasCommon {
			l.unpatchable = f.name + " has common symbols"
		}
		for ci := range f.cies {
			if enc, ok := cieFDEEncoding(f.ehFrame.data[f.cies[ci].off:]); !ok || enc&0x0f != 0x03 && enc&0x0f != 0x0b {
				l.unpatchable = f.name + ": FDE address encoding is not 4 bytes"
			}
		}
		for _, s := range f.sections {
			if s == nil || !s.live || s.out == nil {
				continue
			}
			n++
			s.pid = n
			s.movable = movableOut(s.out)
		}
	}
	for _, s := range l.symList {
		s.symtabIdx = -1
	}
}

// cieFDEEncoding returns the pointer encoding of FDE addresses declared
// by the CIE at the start of b.
func cieFDEEncoding(b []byte) (byte, bool) {
	if len(b) < 9 {
		return 0, false
	}
	p := 8
	version := b[p]
	p++
	end := p
	for end < len(b) && b[end] != 0 {
		end++
	}
	if end >= len(b) {
		return 0, false
	}
	aug := string(b[p:end])
	p = end + 1
	uleb := func() uint64 {
		var v uint64
		var shift uint
		for p < len(b) {
			c := b[p]
			p++
			v |= uint64(c&0x7f) << shift
			shift += 7
			if c&0x80 == 0 {
				break
			}
		}
		return v
	}
	uleb() // code alignment
	uleb() // data alignment (sign irrelevant here)
	if version == 1 {
		p++
	} else {
		uleb()
	}
	if len(aug) == 0 || aug[0] != 'z' {
		return 0, true
	}
	uleb()
	for _, c := range aug[1:] {
		if p >= len(b) {
			return 0, false
		}
		switch c {
		case 'R':
			return b[p], true
		case 'L':
			p++
		case 'P':
			enc := b[p]
			p++
			switch enc & 0x0f {
			case 0x00:
				p += 8
			case 0x02, 0x0a:
				p += 2
			case 0x03, 0x0b:
				p += 4
			case 0x04, 0x0c:
				p += 8
			default:
				return 0, false
			}
		case 'S', 'B':
		default:
			return 0, false
		}
	}
	return 0, true
}

// saveState writes the link state of the output just written. An output
// that cannot be patched gets no state (a stale one is removed).
func (l *linker) saveState() error {
	path := statePath(l.o.output)
	l.collectSites([]*recorder{l.gotRec})
	if l.unpatchable != "" {
		os.Remove(path)
		return nil
	}
	st, err := l.buildState()
	if err != nil {
		return err
	}
	return writeFileAtomic(path, st.encode())
}

func (l *linker) buildState() (*linkState, error) {
	out := &l.out
	st := &linkState{optsHash: l.optsHash, nObjs: uint32(len(l.direct)), mode: uint8(l.o.mode)}
	outIdx := map[*outSection]int32{}
	idx := func(o *outSection) int32 {
		if o == nil {
			return -1
		}
		return outIdx[o]
	}
	for i, o := range out.sections {
		outIdx[o] = int32(i)
		capa := uint64(0)
		if movableOut(o) || o == out.relaDyn || o == out.ehFrame || o == out.ehFrameHdr || o == out.symtab || o == out.strtab {
			capa = o.span()
		}
		st.outs = append(st.outs, stOut{name: o.name, addr: o.addr, off: o.offset, size: o.size, capa: capa, shndx: o.shndx, nobits: o.nobits})
		if movableOut(o) && o.span() > o.size {
			st.free = append(st.free, stSpan{out: int32(i), off: o.size, size: o.span() - o.size})
		}
	}
	st.relaOut, st.ehOut, st.hdrOut, st.symtabOut, st.strtabOut = idx(out.relaDyn), idx(out.ehFrame), idx(out.ehFrameHdr), idx(out.symtab), idx(out.strtab)
	st.relaUsed = uint32(out.nRelaDyn)
	st.ehUsed = out.ehUsed
	if out.symtab != nil {
		st.symtabUsed, st.strtabUsed = out.symtab.size, out.strtab.size
	}
	st.tlsStart, st.tp, st.gotBase = out.tlsStart, out.tp, l.gotBase()
	if out.gotSec != nil {
		st.gotAddr = out.gotSec.addr
	}
	if out.plt != nil {
		st.pltAddr = out.plt.addr
	}
	st.tlsldIdx = int32(out.tlsldIdx)
	// Sections of the command-line objects, hashed in parallel.
	var secs []*section
	for _, f := range l.direct {
		for _, s := range f.sections {
			if s != nil && s.pid > 0 {
				secs = append(secs, s)
			}
		}
	}
	st.secs = make([]stSec, len(secs))
	parallelChunks(len(secs), func(from, to int) {
		ih := newIdentityHasher()
		for i := from; i < to; i++ {
			s := secs[i]
			ss := &st.secs[s.pid-1]
			ss.obj = uint32(s.file.ordinal)
			ss.key = s.key
			ss.hash = ih.stateHash(s)
			if len(s.fdes) > 0 {
				ss.fdeHash = ih.fdeHash(s)
			}
			ss.out = idx(s.out)
			ss.off, ss.size, ss.slot = s.offset, s.size, s.size
			ss.relaBase, ss.relaCount, ss.relaCap = s.dynRelocBase, s.dynRelocs, s.dynRelocs
			for _, fi := range s.fdes {
				fd := &s.file.fdeList[fi]
				ss.fdes = append(ss.fdes, stFDE{off: fd.outOff, size: fd.size})
			}
		}
	})
	for _, f := range out.ehFiles {
		ih := newIdentityHasher()
		for ci := range f.cies {
			c := &f.cies[ci]
			if c.used {
				st.cies = append(st.cies, stCIE{hash: ih.cieHash(f, c), off: c.outOff})
			}
		}
	}
	st.syms = make([]stSym, len(l.symList))
	for i, s := range l.symList {
		st.syms[i] = l.stSymOf(s)
	}
	// Units with local linkage are named by other units' relocations too:
	// a patch that hands over only changed units resolves them by name.
	if l.units != nil && len(l.direct) > 0 {
		f := l.direct[0]
		for i := 1; i < f.firstGlobal; i++ {
			s := &f.locals[i]
			name := f.symName(f.sym(i))
			if s.sec == nil || s.sec.pid == 0 || !s.sec.movable || s.sec.key != name || name == "" {
				continue
			}
			st.syms = append(st.syms, stSym{name: name, flags: sfDefined | sfHidden, typ: uint8(s.typ), sec: s.sec.pid - 1,
				size: s.size, got: -1, plt: -1, tlsgd: -1, gottp: -1, tlsdesc: -1, dyn: -1, symtab: -1})
		}
	}
	st.sites = l.sites
	for _, path := range l.stampPaths {
		fs, ok := stampOf(path)
		if !ok {
			return nil, linkErrorf("cannot stat input %s", path)
		}
		st.stamps = append(st.stamps, fs)
	}
	var ok bool
	if st.output, ok = stampOf(l.o.output); !ok {
		return nil, linkErrorf("cannot stat output %s", l.o.output)
	}
	return st, nil
}

// stSymOf is the state record of global symbol s.
func (l *linker) stSymOf(s *Symbol) stSym {
	var fl uint16
	set := func(b bool, f uint16) {
		if b {
			fl |= f
		}
	}
	set(l.isImported(s), sfImported)
	set(l.isPreemptible(s), sfPreemptible)
	set(s.abs, sfAbs)
	set(s.isUndefined(), sfUndef)
	set(l.isWeakUndef(s), sfWeakUndef)
	set(s.copyRel, sfCopy)
	set(s.exported, sfExported)
	set(s.file != nil, sfDefined)
	set(s.vis == uint8(elf.STV_HIDDEN) || s.vis == uint8(elf.STV_INTERNAL), sfHidden)
	r := stSym{name: s.name, flags: fl, typ: uint8(s.typ), sec: -1, size: s.size,
		got: s.gotIdx, plt: s.pltIdx, tlsgd: s.tlsgdIdx, gottp: s.gottpIdx, tlsdesc: s.tlsdescIdx, dyn: s.dynIdx, symtab: s.symtabIdx}
	switch {
	case s.file != nil && s.sec != nil && !s.sec.live:
		// Defined in a section that is not part of the output: as if
		// removed, so that a patch which makes it live may define it.
		r.flags = sfUndef
	case s.sec != nil && s.sec.movable:
		r.sec, r.value = s.sec.pid-1, s.value
	default:
		r.addr = l.symAddr(s)
	}
	return r
}

// parallelChunks runs fn over [0,n) split into contiguous chunks.
func parallelChunks(n int, fn func(from, to int)) {
	w := runtime.GOMAXPROCS(0)
	if n < 256 || w == 1 {
		fn(0, n)
		return
	}
	chunk := (n + w - 1) / w
	var wg sync.WaitGroup
	for start := 0; start < n; start += chunk {
		end := min(start+chunk, n)
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(start, end)
		}()
	}
	wg.Wait()
}
