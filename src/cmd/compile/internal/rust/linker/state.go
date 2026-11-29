package linker

import (
	"errors"
	"os"
	"syscall"
)

// The link state file (`<output>.gorustc-link`) describes an incremental
// output well enough to patch it: its sections, the placement of every
// section of the command-line objects, the global symbols, the relocation
// sites that depend on movable symbols, the free space and the unwind
// tables. A patch maps it read-write and updates it in place, touching
// only the records of what changed; tables have spare capacity, and a
// patch that would exceed it falls back to a full link, which rewrites
// the file.
//
// Layout (little-endian): a fixed header (stateHdrSize bytes: magic,
// version, scalars and one {offset, count, capacity} descriptor per table)
// followed by the tables, each an array of fixed-size records, and a
// string blob addressed by {offset, length} pairs from the records.

// linkState is the in-memory form a full link builds and encodes.
type linkState struct {
	optsHash [32]byte
	output   fileStamp
	stamps   []fileStamp
	nObjs    uint32
	mode     uint8

	outs  []stOut
	secs  []stSec
	syms  []stSym
	sites []site
	cies  []stCIE
	free  []stSpan

	relaOut, ehOut, hdrOut, symtabOut, strtabOut int32
	relaUsed                                     uint32
	ehUsed                                       uint32
	symtabUsed, strtabUsed                       uint64
	tlsStart, tp, gotBase, gotAddr, pltAddr      uint64
	tlsldIdx                                     int32
}

// stOut is an output section.
type stOut struct {
	name                  string
	addr, off, size, capa uint64
	shndx                 uint32
	nobits                bool
}

// stSec is a live section of a command-line object.
type stSec struct {
	obj       uint32
	key       string
	hash      [16]byte
	fdeHash   [16]byte
	out       int32
	off       uint64 // within the output section
	size      uint64
	slot      uint64 // bytes reserved at off (≥ size)
	relaBase  uint32
	relaCount uint32
	relaCap   uint32
	fdes      []stFDE
	dead      bool // removed by a patch; kept so section ids stay stable
}

// stFDE is an FDE in the output .eh_frame.
type stFDE struct {
	off, size uint32 // within .eh_frame
}

// stCIE is a CIE in the output .eh_frame.
type stCIE struct {
	hash [16]byte
	off  uint32
}

// stSpan is free space [off, off+size) in output section out.
type stSpan struct {
	out       int32
	off, size uint64
}

// stSym is a global symbol (or a unit with local linkage).
type stSym struct {
	name    string
	flags   uint16
	typ     uint8
	sec     int32 // defining movable section, or -1
	value   uint64
	addr    uint64 // address when sec < 0
	size    uint64
	got     int32
	plt     int32
	tlsgd   int32
	gottp   int32
	tlsdesc int32
	dyn     int32
	symtab  int32
}

// Symbol flags in stSym.
const (
	sfImported uint16 = 1 << iota
	sfPreemptible
	sfAbs
	sfUndef
	sfWeakUndef
	sfCopy
	sfExported
	sfDefined // defined in an object
	sfHidden
)

const (
	stateMagic   = "GRLNKST\x00"
	stateHdrSize = 512

	recOut   = 48
	recStamp = 40
	recSec   = 96
	recFDE   = 8
	recSym   = 72
	recSite  = 56
	recCIE   = 24
	recSpan  = 24
)

// State tables.
const (
	tOuts = iota
	tStamps
	tSecs
	tFDEs
	tSyms
	tSymHash
	tSites
	tCIEs
	tFree
	tBlob
	nTables
)

var recSize = [nTables]int{recOut, recStamp, recSec, recFDE, recSym, 4, recSite, recCIE, recSpan, 1}

// stateHdr holds the scalars of the header.
type stateHdr struct {
	optsHash                                     [32]byte
	output                                       fileStamp
	nObjs                                        uint32
	mode                                         uint8
	relaOut, ehOut, hdrOut, symtabOut, strtabOut int32
	relaUsed                                     uint32
	ehUsed                                       uint32
	symtabUsed, strtabUsed                       uint64
	tlsStart, tp, gotBase, gotAddr, pltAddr      uint64
	tlsldIdx                                     int32
	tables                                       [nTables]struct{ off, n, capa uint64 }
}

func (h *stateHdr) put(b []byte) {
	copy(b, stateMagic)
	le.PutUint32(b[8:], stateVersion)
	copy(b[16:48], h.optsHash[:])
	le.PutUint64(b[48:], h.output.dev)
	le.PutUint64(b[56:], h.output.ino)
	le.PutUint64(b[64:], uint64(h.output.size))
	le.PutUint64(b[72:], uint64(h.output.mtime))
	le.PutUint32(b[80:], h.nObjs)
	b[84] = h.mode
	for i, v := range [...]int32{h.relaOut, h.ehOut, h.hdrOut, h.symtabOut, h.strtabOut, h.tlsldIdx} {
		le.PutUint32(b[88+i*4:], uint32(v))
	}
	le.PutUint32(b[112:], h.relaUsed)
	le.PutUint32(b[116:], h.ehUsed)
	for i, v := range [...]uint64{h.symtabUsed, h.strtabUsed, h.tlsStart, h.tp, h.gotBase, h.gotAddr, h.pltAddr} {
		le.PutUint64(b[120+i*8:], v)
	}
	for i, t := range h.tables {
		le.PutUint64(b[200+i*24:], t.off)
		le.PutUint64(b[208+i*24:], t.n)
		le.PutUint64(b[216+i*24:], t.capa)
	}
}

var errBadState = errors.New("invalid link state")

func (h *stateHdr) get(b []byte) error {
	if len(b) < stateHdrSize || string(b[:8]) != stateMagic || le.Uint32(b[8:]) != stateVersion {
		return errBadState
	}
	copy(h.optsHash[:], b[16:48])
	h.output = fileStamp{dev: le.Uint64(b[48:]), ino: le.Uint64(b[56:]), size: int64(le.Uint64(b[64:])), mtime: int64(le.Uint64(b[72:]))}
	h.nObjs = le.Uint32(b[80:])
	h.mode = b[84]
	v := func(i int) int32 { return int32(le.Uint32(b[88+i*4:])) }
	h.relaOut, h.ehOut, h.hdrOut, h.symtabOut, h.strtabOut, h.tlsldIdx = v(0), v(1), v(2), v(3), v(4), v(5)
	h.relaUsed = le.Uint32(b[112:])
	h.ehUsed = le.Uint32(b[116:])
	u := func(i int) uint64 { return le.Uint64(b[120+i*8:]) }
	h.symtabUsed, h.strtabUsed, h.tlsStart, h.tp, h.gotBase, h.gotAddr, h.pltAddr = u(0), u(1), u(2), u(3), u(4), u(5), u(6)
	for i := range h.tables {
		t := &h.tables[i]
		t.off, t.n, t.capa = le.Uint64(b[200+i*24:]), le.Uint64(b[208+i*24:]), le.Uint64(b[216+i*24:])
		if t.n > t.capa || t.off+t.capa*uint64(recSize[i]) > uint64(len(b)) || t.off < stateHdrSize && t.capa > 0 {
			return errBadState
		}
	}
	return nil
}

func spare(n int) int { return n + max(n/4, 64) }

// encode lays the state out with spare capacity in every table.
func (st *linkState) encode() []byte {
	var blob []byte
	str := func(s string) (uint32, uint32) {
		off := uint32(len(blob))
		blob = append(blob, s...)
		return off, uint32(len(s))
	}
	var h stateHdr
	h.optsHash, h.output, h.nObjs, h.mode = st.optsHash, st.output, st.nObjs, st.mode
	h.relaOut, h.ehOut, h.hdrOut, h.symtabOut, h.strtabOut, h.tlsldIdx = st.relaOut, st.ehOut, st.hdrOut, st.symtabOut, st.strtabOut, st.tlsldIdx
	h.relaUsed, h.ehUsed, h.symtabUsed, h.strtabUsed = st.relaUsed, st.ehUsed, st.symtabUsed, st.strtabUsed
	h.tlsStart, h.tp, h.gotBase, h.gotAddr, h.pltAddr = st.tlsStart, st.tp, st.gotBase, st.gotAddr, st.pltAddr
	nfde := 0
	for i := range st.secs {
		nfde += len(st.secs[i].fdes)
	}
	counts := [nTables]int{len(st.outs), len(st.stamps), len(st.secs), nfde, len(st.syms), 0, len(st.sites), len(st.cies), len(st.free), 0}
	caps := [nTables]int{}
	for i, n := range counts {
		caps[i] = spare(n)
	}
	caps[tOuts], caps[tStamps] = counts[tOuts], counts[tStamps]
	caps[tSymHash] = hashSlots(caps[tSyms])
	caps[tFree] = spare(counts[tFree]) + 2*caps[tSecs]
	// The blob is filled below; reserve room for new keys and names.
	off := uint64(stateHdrSize)
	for i := range nTables - 1 {
		h.tables[i].off = off
		h.tables[i].n = uint64(counts[i])
		h.tables[i].capa = uint64(caps[i])
		off += uint64(caps[i] * recSize[i])
		off = alignUp(off, 8)
	}
	b := make([]byte, off)
	sm := &stateMap{b: b, h: &h}
	for i, o := range st.outs {
		r := b[h.tables[tOuts].off+uint64(i*recOut):]
		no, nl := str(o.name)
		le.PutUint32(r, no)
		le.PutUint32(r[4:], nl)
		le.PutUint64(r[8:], o.addr)
		le.PutUint64(r[16:], o.off)
		le.PutUint64(r[24:], o.size)
		le.PutUint64(r[32:], o.capa)
		le.PutUint32(r[40:], o.shndx)
		if o.nobits {
			r[44] = 1
		}
	}
	for i, s := range st.stamps {
		r := b[h.tables[tStamps].off+uint64(i*recStamp):]
		po, pl := str(s.path)
		le.PutUint32(r, po)
		le.PutUint32(r[4:], pl)
		le.PutUint64(r[8:], s.dev)
		le.PutUint64(r[16:], s.ino)
		le.PutUint64(r[24:], uint64(s.size))
		le.PutUint64(r[32:], uint64(s.mtime))
	}
	fdeN := 0
	for i := range st.secs {
		s := &st.secs[i]
		ko, kl := str(s.key)
		sm.putSec(i, s, ko, kl, uint32(fdeN))
		for _, f := range s.fdes {
			r := b[h.tables[tFDEs].off+uint64(fdeN*recFDE):]
			le.PutUint32(r, f.off)
			le.PutUint32(r[4:], f.size)
			fdeN++
		}
	}
	for i := range st.syms {
		s := &st.syms[i]
		no, nl := str(s.name)
		sm.putSym(i, s, no, nl)
		sm.hashInsert(s.name, int32(i))
	}
	for i := range st.sites {
		sm.putSite(i, &st.sites[i])
	}
	for i, c := range st.cies {
		r := b[h.tables[tCIEs].off+uint64(i*recCIE):]
		copy(r, c.hash[:])
		le.PutUint32(r[16:], c.off)
	}
	for i, f := range st.free {
		sm.putSpan(i, f)
	}
	h.tables[tBlob].off = off
	h.tables[tBlob].n = uint64(len(blob))
	h.tables[tBlob].capa = uint64(len(blob) + max(len(blob)/4, 4096))
	b = append(b, blob...)
	b = append(b, make([]byte, h.tables[tBlob].capa-uint64(len(blob)))...)
	h.put(b)
	return b
}

// hashSlots is the size of the open-addressing name index for n symbols.
func hashSlots(n int) int {
	s := 64
	for s < 2*n {
		s *= 2
	}
	return s
}

// stateMap is a state file mapped for patching.
type stateMap struct {
	f *os.File
	b []byte
	h *stateHdr
	// out and the small tables, decoded.
	outs   []stOut
	stamps []fileStamp
	cies   []stCIE
	free   []stSpan
}

// openState maps the state file at path read-write.
func openState(path string) (*stateMap, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || fi.Size() < stateHdrSize {
		f.Close()
		return nil, errBadState
	}
	b, err := syscall.Mmap(int(f.Fd()), 0, int(fi.Size()), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		f.Close()
		return nil, err
	}
	sm := &stateMap{f: f, b: b, h: &stateHdr{}}
	if err := sm.h.get(b); err != nil {
		sm.close()
		return nil, err
	}
	if sm.h.tables[tBlob].off+sm.h.tables[tBlob].capa > uint64(len(b)) {
		sm.close()
		return nil, errBadState
	}
	for i := range sm.h.tables[tOuts].n {
		r := sm.rec(tOuts, int(i))
		sm.outs = append(sm.outs, stOut{name: string(sm.blob(le.Uint32(r), le.Uint32(r[4:]))), addr: le.Uint64(r[8:]), off: le.Uint64(r[16:]),
			size: le.Uint64(r[24:]), capa: le.Uint64(r[32:]), shndx: le.Uint32(r[40:]), nobits: r[44] != 0})
	}
	for i := range sm.h.tables[tStamps].n {
		r := sm.rec(tStamps, int(i))
		sm.stamps = append(sm.stamps, fileStamp{path: string(sm.blob(le.Uint32(r), le.Uint32(r[4:]))), dev: le.Uint64(r[8:]), ino: le.Uint64(r[16:]),
			size: int64(le.Uint64(r[24:])), mtime: int64(le.Uint64(r[32:]))})
	}
	for i := range sm.h.tables[tCIEs].n {
		r := sm.rec(tCIEs, int(i))
		var c stCIE
		copy(c.hash[:], r)
		c.off = le.Uint32(r[16:])
		sm.cies = append(sm.cies, c)
	}
	for i := range sm.h.tables[tFree].n {
		r := sm.rec(tFree, int(i))
		sm.free = append(sm.free, stSpan{out: int32(le.Uint32(r)), off: le.Uint64(r[8:]), size: le.Uint64(r[16:])})
	}
	return sm, nil
}

func (sm *stateMap) close() {
	if sm.b != nil {
		syscall.Munmap(sm.b)
		sm.b = nil
	}
	if sm.f != nil {
		sm.f.Close()
		sm.f = nil
	}
}

// invalidate makes the state unusable (after a failed patch).
func (sm *stateMap) invalidate() {
	if sm.b != nil {
		sm.b[0] = 0
	}
}

// commit writes back the header and the small tables.
func (sm *stateMap) commit() error {
	t := &sm.h.tables[tCIEs]
	if uint64(len(sm.cies)) > t.capa {
		return errStateFull
	}
	for i, c := range sm.cies {
		r := sm.rec(tCIEs, i)
		copy(r, c.hash[:])
		le.PutUint32(r[16:], c.off)
	}
	t.n = uint64(len(sm.cies))
	// Drop empty spans before writing the free list.
	free := sm.free[:0]
	for _, f := range sm.free {
		if f.size > 0 {
			free = append(free, f)
		}
	}
	sm.free = free
	t = &sm.h.tables[tFree]
	if uint64(len(sm.free)) > t.capa {
		return errStateFull
	}
	for i, f := range sm.free {
		sm.putSpan(i, f)
	}
	t.n = uint64(len(sm.free))
	for i, o := range sm.outs {
		r := sm.rec(tOuts, i)
		le.PutUint64(r[24:], o.size)
	}
	sm.h.put(sm.b)
	return nil
}

var errStateFull = errors.New("link state tables are full")

func (sm *stateMap) rec(t, i int) []byte {
	return sm.b[sm.h.tables[t].off+uint64(i*recSize[t]):]
}

func (sm *stateMap) blob(off, n uint32) []byte {
	base := sm.h.tables[tBlob].off
	return sm.b[base+uint64(off) : base+uint64(off)+uint64(n)]
}

// addString appends s to the blob.
func (sm *stateMap) addString(s string) (uint32, uint32, error) {
	t := &sm.h.tables[tBlob]
	if t.n+uint64(len(s)) > t.capa {
		return 0, 0, errStateFull
	}
	off := uint32(t.n)
	copy(sm.b[t.off+t.n:], s)
	t.n += uint64(len(s))
	return off, uint32(len(s)), nil
}

func (sm *stateMap) nSecs() int { return int(sm.h.tables[tSecs].n) }
func (sm *stateMap) nSyms() int { return int(sm.h.tables[tSyms].n) }

// Section records: obj u32, key {off, len}, out i32, hash, fdeHash, off,
// size, slot, relaBase, relaCount, relaCap, fdeFirst, fdeCount, dead.
func (sm *stateMap) putSec(i int, s *stSec, keyOff, keyLen, fdeFirst uint32) {
	r := sm.rec(tSecs, i)
	le.PutUint32(r, s.obj)
	le.PutUint32(r[4:], keyOff)
	le.PutUint32(r[8:], keyLen)
	le.PutUint32(r[12:], uint32(s.out))
	copy(r[16:32], s.hash[:])
	copy(r[32:48], s.fdeHash[:])
	le.PutUint64(r[48:], s.off)
	le.PutUint64(r[56:], s.size)
	le.PutUint64(r[64:], s.slot)
	le.PutUint32(r[72:], s.relaBase)
	le.PutUint32(r[76:], s.relaCount)
	le.PutUint32(r[80:], s.relaCap)
	le.PutUint32(r[84:], fdeFirst)
	le.PutUint32(r[88:], uint32(len(s.fdes)))
	r[92] = 0
	if s.dead {
		r[92] = 1
	}
}

func (sm *stateMap) secObj(i int) uint32 { return le.Uint32(sm.rec(tSecs, i)) }
func (sm *stateMap) secDead(i int) bool  { return sm.rec(tSecs, i)[92] != 0 }
func (sm *stateMap) secKey(i int) []byte {
	r := sm.rec(tSecs, i)
	return sm.blob(le.Uint32(r[4:]), le.Uint32(r[8:]))
}
func (sm *stateMap) secOut(i int) int32   { return int32(le.Uint32(sm.rec(tSecs, i)[12:])) }
func (sm *stateMap) secOff(i int) uint64  { return le.Uint64(sm.rec(tSecs, i)[48:]) }
func (sm *stateMap) secHash(i int) []byte { return sm.rec(tSecs, i)[16:32] }
func (sm *stateMap) secFDEHash(i int) []byte {
	return sm.rec(tSecs, i)[32:48]
}

// sec decodes section record i (with its key and FDEs).
func (sm *stateMap) sec(i int) stSec {
	r := sm.rec(tSecs, i)
	s := stSec{obj: le.Uint32(r), key: string(sm.secKey(i)), out: int32(le.Uint32(r[12:])), off: le.Uint64(r[48:]),
		size: le.Uint64(r[56:]), slot: le.Uint64(r[64:]), relaBase: le.Uint32(r[72:]), relaCount: le.Uint32(r[76:]),
		relaCap: le.Uint32(r[80:]), dead: r[92] != 0}
	copy(s.hash[:], r[16:32])
	copy(s.fdeHash[:], r[32:48])
	first, n := le.Uint32(r[84:]), le.Uint32(r[88:])
	for k := range n {
		fr := sm.rec(tFDEs, int(first+k))
		s.fdes = append(s.fdes, stFDE{off: le.Uint32(fr), size: le.Uint32(fr[4:])})
	}
	return s
}

// setSec writes back section record i, keeping its key; FDE lists that
// grow move to the end of the FDE table.
func (sm *stateMap) setSec(i int, s *stSec) error {
	r := sm.rec(tSecs, i)
	ko, kl := le.Uint32(r[4:]), le.Uint32(r[8:])
	first, n := le.Uint32(r[84:]), le.Uint32(r[88:])
	if uint32(len(s.fdes)) > n {
		t := &sm.h.tables[tFDEs]
		if t.n+uint64(len(s.fdes)) > t.capa {
			return errStateFull
		}
		first = uint32(t.n)
		t.n += uint64(len(s.fdes))
	}
	for k, f := range s.fdes {
		fr := sm.rec(tFDEs, int(first)+k)
		le.PutUint32(fr, f.off)
		le.PutUint32(fr[4:], f.size)
	}
	sm.putSec(i, s, ko, kl, first)
	return nil
}

// appendSec adds a section record.
func (sm *stateMap) appendSec(s *stSec) (int32, error) {
	t := &sm.h.tables[tSecs]
	if t.n >= t.capa {
		return 0, errStateFull
	}
	ko, kl, err := sm.addString(s.key)
	if err != nil {
		return 0, err
	}
	i := int(t.n)
	t.n++
	fdes := s.fdes
	s.fdes = nil
	sm.putSec(i, s, ko, kl, 0)
	s.fdes = fdes
	return int32(i), sm.setSec(i, s)
}

// Symbol records: name {off, len}, flags u16, typ u8, sec i32, value,
// addr, size, got, plt, tlsgd, gottp, tlsdesc, dyn, symtab.
func (sm *stateMap) putSym(i int, s *stSym, nameOff, nameLen uint32) {
	r := sm.rec(tSyms, i)
	le.PutUint32(r, nameOff)
	le.PutUint32(r[4:], nameLen)
	le.PutUint16(r[8:], s.flags)
	r[10] = s.typ
	le.PutUint32(r[12:], uint32(s.sec))
	le.PutUint64(r[16:], s.value)
	le.PutUint64(r[24:], s.addr)
	le.PutUint64(r[32:], s.size)
	for k, v := range [...]int32{s.got, s.plt, s.tlsgd, s.gottp, s.tlsdesc, s.dyn, s.symtab} {
		le.PutUint32(r[40+k*4:], uint32(v))
	}
}

func (sm *stateMap) symName(i int) []byte {
	r := sm.rec(tSyms, i)
	return sm.blob(le.Uint32(r), le.Uint32(r[4:]))
}

func (sm *stateMap) sym(i int) stSym {
	r := sm.rec(tSyms, i)
	s := stSym{name: string(sm.symName(i)), flags: le.Uint16(r[8:]), typ: r[10], sec: int32(le.Uint32(r[12:])),
		value: le.Uint64(r[16:]), addr: le.Uint64(r[24:]), size: le.Uint64(r[32:])}
	v := func(k int) int32 { return int32(le.Uint32(r[40+k*4:])) }
	s.got, s.plt, s.tlsgd, s.gottp, s.tlsdesc, s.dyn, s.symtab = v(0), v(1), v(2), v(3), v(4), v(5), v(6)
	return s
}

// symSecValue returns the defining section and value of symbol i.
func (sm *stateMap) symSecValue(i int) (int32, uint64, uint64, uint64) {
	r := sm.rec(tSyms, i)
	return int32(le.Uint32(r[12:])), le.Uint64(r[16:]), le.Uint64(r[24:]), le.Uint64(r[32:])
}

func (sm *stateMap) setSym(i int, s *stSym) {
	r := sm.rec(tSyms, i)
	sm.putSym(i, s, le.Uint32(r), le.Uint32(r[4:]))
}

func (sm *stateMap) appendSym(s *stSym) (int32, error) {
	t := &sm.h.tables[tSyms]
	if t.n >= t.capa {
		return 0, errStateFull
	}
	no, nl, err := sm.addString(s.name)
	if err != nil {
		return 0, err
	}
	i := int32(t.n)
	t.n++
	sm.putSym(int(i), s, no, nl)
	sm.hashInsert(s.name, i)
	return i, nil
}

func (sm *stateMap) hashInsert(name string, id int32) {
	t := &sm.h.tables[tSymHash]
	mask := t.capa - 1
	h := uint64(gnuHashOf(name)) * 0x9e3779b97f4a7c15
	for i := h >> 20 & mask; ; i = (i + 1) & mask {
		r := sm.b[t.off+i*4:]
		if le.Uint32(r) == 0 {
			le.PutUint32(r, uint32(id+1))
			return
		}
	}
}

// lookupSym returns the id of the symbol named name, or -1.
func (sm *stateMap) lookupSym(name string) int32 {
	t := &sm.h.tables[tSymHash]
	mask := t.capa - 1
	h := uint64(gnuHashOf(name)) * 0x9e3779b97f4a7c15
	for i := h >> 20 & mask; ; i = (i + 1) & mask {
		v := le.Uint32(sm.b[t.off+i*4:])
		if v == 0 {
			return -1
		}
		if string(sm.symName(int(v-1))) == name {
			return int32(v - 1)
		}
	}
}

// Site records: owner i32, kind u8, tgtSym i32, tgtSec i32, tgtOff, add,
// fileOff, addr, rela i32. A zero kind marks a dropped site.
func (sm *stateMap) putSite(i int, s *site) {
	r := sm.rec(tSites, i)
	le.PutUint32(r, uint32(s.owner))
	r[4] = byte(s.kind)
	le.PutUint32(r[8:], uint32(s.tgtSym))
	le.PutUint32(r[12:], uint32(s.tgtSec))
	le.PutUint64(r[16:], s.tgtOff)
	le.PutUint64(r[24:], uint64(s.add))
	le.PutUint64(r[32:], s.fileOff)
	le.PutUint64(r[40:], s.addr)
	le.PutUint32(r[48:], uint32(s.rela))
}

func (sm *stateMap) nSites() int { return int(sm.h.tables[tSites].n) }

func (sm *stateMap) site(i int) site {
	r := sm.rec(tSites, i)
	return site{owner: int32(le.Uint32(r)), kind: siteKind(r[4]), tgtSym: int32(le.Uint32(r[8:])), tgtSec: int32(le.Uint32(r[12:])),
		tgtOff: le.Uint64(r[16:]), add: int64(le.Uint64(r[24:])), fileOff: le.Uint64(r[32:]), addr: le.Uint64(r[40:]), rela: int32(le.Uint32(r[48:]))}
}

func (sm *stateMap) dropSite(i int) { sm.rec(tSites, i)[4] = 0 }

// appendSites adds sites, reusing the slots of dropped ones first.
func (sm *stateMap) appendSites(ss []site) error {
	t := &sm.h.tables[tSites]
	if t.n+uint64(len(ss)) > t.capa {
		// Compact dropped sites away.
		j := 0
		for i := range int(t.n) {
			if sm.rec(tSites, i)[4] != 0 {
				if i != j {
					copy(sm.rec(tSites, j)[:recSite], sm.rec(tSites, i)[:recSite])
				}
				j++
			}
		}
		t.n = uint64(j)
		if t.n+uint64(len(ss)) > t.capa {
			return errStateFull
		}
	}
	for k := range ss {
		sm.putSite(int(t.n), &ss[k])
		t.n++
	}
	return nil
}

func (sm *stateMap) putSpan(i int, f stSpan) {
	r := sm.rec(tFree, i)
	le.PutUint32(r, uint32(f.out))
	le.PutUint64(r[8:], f.off)
	le.PutUint64(r[16:], f.size)
}
