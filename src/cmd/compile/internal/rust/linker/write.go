package linker

import (
	"debug/elf"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
)

// symAddr returns the link-time address (or value) of s.
func (l *linker) symAddr(s *Symbol) uint64 {
	switch {
	case s == nil:
		return 0
	case s.patched:
		return s.pAddr
	case s.copyRel:
		return l.out.dynbss.addr + s.copyAddr
	case s.synth != synthNone:
		return l.synthAddr(s)
	case s.file != nil || s.local:
		if s.abs {
			return s.value
		}
		if s.sec == nil || s.sec.out == nil {
			return 0
		}
		return s.sec.addr() + s.value
	case s.pltIdx >= 0:
		return l.pltAddr(s)
	}
	return 0
}

func (l *linker) pltAddr(s *Symbol) uint64 { return l.out.plt.addr + uint64(s.pltIdx)*16 }

func (l *linker) gotAddr(i int32) uint64 { return l.out.gotSec.addr + uint64(i)*8 }

func (l *linker) synthAddr(s *Symbol) uint64 {
	out := &l.out
	sec := func(name string, end bool) uint64 {
		o := out.byName[name]
		if o == nil {
			return 0
		}
		if end {
			return o.end()
		}
		return o.addr
	}
	switch s.synth {
	case synthGOT:
		if out.gotPlt != nil {
			return out.gotPlt.addr
		}
		if out.gotSec != nil {
			return out.gotSec.addr
		}
	case synthDynamic:
		return out.dynamic.addr
	case synthEhdr:
		return out.base
	case synthInitArrayStart:
		return sec(".init_array", false)
	case synthInitArrayEnd:
		return sec(".init_array", true)
	case synthFiniArrayStart:
		return sec(".fini_array", false)
	case synthFiniArrayEnd:
		return sec(".fini_array", true)
	case synthPreinitArrayStart:
		return sec(".preinit_array", false)
	case synthPreinitArrayEnd:
		return sec(".preinit_array", true)
	case synthEnd, synthEdata, synthBssStart, synthEtext:
		var edata, end, etext, bss uint64
		for _, o := range out.sections {
			if o.flags&uint64(elf.SHF_ALLOC) == 0 || o.flags&uint64(elf.SHF_TLS) != 0 {
				continue
			}
			end = max(end, o.end())
			if !o.nobits {
				edata = max(edata, o.end())
			} else if bss == 0 {
				bss = o.addr
			}
			if o.flags&uint64(elf.SHF_EXECINSTR) != 0 {
				etext = max(etext, o.end())
			}
		}
		switch s.synth {
		case synthEnd:
			return end
		case synthEdata:
			return edata
		case synthEtext:
			return etext
		}
		if bss == 0 {
			return edata
		}
		return bss
	case synthEhFrameHdr:
		if out.ehFrameHdr != nil {
			return out.ehFrameHdr.addr
		}
	case synthStart, synthStop:
		name := strings.TrimPrefix(strings.TrimPrefix(s.name, "__start_"), "__stop_")
		o := out.byName[name]
		if o == nil {
			o = out.byName[name+"\x00nobits"]
		}
		if o == nil {
			return 0
		}
		if s.synth == synthStop {
			return o.end()
		}
		return o.addr
	case synthDSOHandle:
		return out.base
	case synthTLSModuleBase:
		return out.tlsStart
	}
	return 0
}

// write creates the output file.
func (l *linker) write() error {
	out := &l.out
	o := l.o
	if o.incremental {
		l.assignPatchIDs()
	}
	if err := os.MkdirAll(filepath.Dir(o.output), 0o777); err != nil {
		return err
	}
	tmp := o.output + ".gorustc-link-tmp"
	os.Remove(tmp)
	fh, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o777)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			fh.Close()
			os.Remove(tmp)
		}
	}()
	if err := fh.Truncate(int64(out.fileSize)); err != nil {
		return err
	}
	buf, err := syscall.Mmap(int(fh.Fd()), 0, int(out.fileSize), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return err
	}
	werr := l.fill(buf)
	if err := syscall.Munmap(buf); err != nil && werr == nil {
		werr = err
	}
	if werr != nil {
		return werr
	}
	if err := fh.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, o.output); err != nil {
		return err
	}
	ok = true
	if o.incremental {
		return l.saveState()
	}
	return nil
}

func (l *linker) fill(buf []byte) error {
	out := &l.out
	l.writeHeaders(buf)
	// Input sections: copy and relocate in parallel.
	var secs []*section
	for _, o := range out.sections {
		if o.nobits || len(o.members) == 0 {
			continue
		}
		secs = append(secs, o.members...)
	}
	var mu sync.Mutex
	var firstErr error
	rela := []byte(nil)
	if out.relaDyn != nil {
		rela = buf[out.relaDyn.offset : out.relaDyn.offset+out.relaDyn.size]
	}
	var recs []*recorder
	if l.o.incremental {
		recs = make([]*recorder, len(secs))
	}
	parallelFor(len(secs), func(i int) {
		s := secs[i]
		if s.typ == uint32(elf.SHT_NOBITS) {
			return
		}
		dst := buf[s.out.offset+s.offset : s.out.offset+s.offset+s.size]
		copy(dst, s.data)
		if s.relocs == nil {
			return
		}
		dynOut := rela
		if dynOut != nil {
			dynOut = rela[uint64(s.dynRelocBase)*24:]
		}
		var rc *relocCtx
		if recs != nil {
			recs[i] = &recorder{owner: s.pid - 1}
			rc = &relocCtx{rec: recs[i], fileBase: s.out.offset + s.offset, relaBase: int32(s.dynRelocBase)}
		}
		if err := l.relocate(s, dst, s.addr(), 0, s.nrelocs(), 0, dynOut, rc); err != nil {
			mu.Lock()
			if firstErr == nil {
				firstErr = err
			}
			mu.Unlock()
		}
	})
	if firstErr != nil {
		return firstErr
	}
	l.collectSites(recs)
	for _, o := range out.sections {
		if o.content != nil {
			copy(buf[o.offset:], o.content)
		}
	}
	l.writeGOT(buf, rela)
	l.writePLT(buf)
	l.writeDynsym(buf)
	l.writeDynamic(buf)
	if err := l.writeEhFrame(buf); err != nil {
		return err
	}
	if out.symtab != nil {
		l.writeSymtab(buf)
	}
	l.writeSectionHeaders(buf)
	return nil
}

func (l *linker) writeHeaders(buf []byte) {
	out := &l.out
	h := buf[:64]
	copy(h, "\x7fELF")
	h[4], h[5], h[6] = 2, 1, 1
	typ := elf.ET_DYN
	if l.o.mode == modeExec {
		typ = elf.ET_EXEC
	}
	le.PutUint16(h[16:], uint16(typ))
	le.PutUint16(h[18:], uint16(elf.EM_X86_64))
	le.PutUint32(h[20:], 1)
	if l.o.mode != modeShared {
		if s := l.symtab[l.o.entry]; s != nil {
			le.PutUint64(h[24:], l.symAddr(s))
		}
	}
	le.PutUint64(h[32:], 64)
	le.PutUint64(h[40:], out.shoff)
	le.PutUint16(h[52:], 64)
	le.PutUint16(h[54:], 56)
	le.PutUint16(h[56:], uint16(len(out.segments)))
	le.PutUint16(h[58:], 64)
	le.PutUint16(h[60:], uint16(len(out.sections)+1))
	le.PutUint16(h[62:], uint16(out.shstrtab.shndx))
	for i, s := range out.segments {
		p := buf[64+i*56:]
		le.PutUint32(p, uint32(s.typ))
		le.PutUint32(p[4:], uint32(s.flags))
		le.PutUint64(p[8:], s.offset)
		le.PutUint64(p[16:], s.vaddr)
		le.PutUint64(p[24:], s.vaddr)
		le.PutUint64(p[32:], s.filesz)
		le.PutUint64(p[40:], s.memsz)
		le.PutUint64(p[48:], s.align)
	}
}

func putRela(b []byte, off uint64, sym uint32, typ uint32, add int64) {
	le.PutUint64(b, off)
	le.PutUint64(b[8:], uint64(sym)<<32|uint64(typ))
	le.PutUint64(b[16:], uint64(add))
}

// relocate applies relocations [from, to) of input section s to dst, the
// bytes of s (or of one .eh_frame record) in the output at address addr;
// shift is subtracted from relocation offsets to index dst. Dynamic
// relocations are written to dyn in order.
func (l *linker) relocate(s *section, dst []byte, addr uint64, from, to int, shift uint64, dyn []byte, rc *relocCtx) error {
	f := s.file
	var rec *recorder
	if rc != nil {
		rec = rc.rec
	}
	site := func(t *Symbol, k siteKind, off uint64, P uint64, A int64, rela int32) {
		if rec != nil {
			rec.add(l, t, k, rc.fileBase+off, P, A, rela)
		}
	}
	out := &l.out
	pic := l.o.mode != modeExec
	writable := s.flags&uint64(elf.SHF_WRITE) != 0
	nd := 0
	for i := from; i < to; i++ {
		off, si, typ, A := s.rela(i)
		if typ == rNone {
			continue
		}
		off -= shift
		if off >= uint64(len(dst)) {
			return linkErrorf("%s: relocation offset %#x outside section %s", f.name, off, s.name)
		}
		var t *Symbol
		if si != 0 {
			t = f.symAt(si)
		}
		loc := dst[off:]
		P := addr + off
		S := l.symAddr(t)
		var val int64
		check32 := func(v int64, signed bool) error {
			if signed && (v < math.MinInt32 || v > math.MaxInt32) || !signed && (v < 0 || v > math.MaxUint32) {
				return linkErrorf("%s:(%s+%#x): relocation %s out of range: %d against %s", f.name, s.name, off, relocName(typ), v, symName(t))
			}
			return nil
		}
		put32 := func(v int64, signed bool) error {
			if err := check32(v, signed); err != nil {
				return err
			}
			le.PutUint32(loc, uint32(v))
			return nil
		}
		var err error
		switch typ {
		case r64:
			v := S + uint64(A)
			switch l.r64Action(t, writable) {
			case actDynSym:
				putRela(dyn[nd*24:], P, uint32(t.dynIdx), r64, A)
				nd++
				v = uint64(A)
			case actRelative:
				putRela(dyn[nd*24:], P, 0, rRELATIVE, int64(v))
				if rc != nil {
					site(t, siteAbs64, off, P, A, rc.relaBase+int32(nd))
				}
				nd++
			default:
				site(t, siteAbs64, off, P, A, -1)
			}
			le.PutUint64(loc, v)
		case rPC32, rPLT32:
			if typ == rPLT32 && t != nil && t.pltIdx >= 0 {
				S = l.pltAddr(t)
			} else {
				site(t, sitePC32, off, P, A, -1)
			}
			err = put32(int64(S+uint64(A)-P), true)
		case rPC64:
			site(t, sitePC64, off, P, A, -1)
			le.PutUint64(loc, S+uint64(A)-P)
		case r32:
			site(t, siteAbs32, off, P, A, -1)
			err = put32(int64(S+uint64(A)), false)
		case r32S:
			site(t, siteAbs32S, off, P, A, -1)
			err = put32(int64(S+uint64(A)), true)
		case r16, rPC16, r8, rPC8:
			if rec != nil {
				if _, _, _, ok := l.movableTarget(t); ok {
					rec.unpatchable = "8/16-bit relocation against a movable symbol"
				}
			}
			switch typ {
			case r16:
				le.PutUint16(loc, uint16(S+uint64(A)))
			case rPC16:
				le.PutUint16(loc, uint16(S+uint64(A)-P))
			case r8:
				loc[0] = byte(S + uint64(A))
			default:
				loc[0] = byte(S + uint64(A) - P)
			}
		case rGOTPCREL, rGOTPCRELX, rREXGOTPCRELX:
			if l.canRelaxGOT(t, typ, s, off+shift) {
				op, modrm := dst[off-2], dst[off-1]
				switch {
				case op == 0x8b:
					dst[off-2] = 0x8d
					site(t, sitePC32, off, P, A, -1)
					err = put32(int64(S+uint64(A)-P), true)
				case op == 0xff && modrm == 0x15:
					dst[off-2], dst[off-1] = 0x67, 0xe8
					site(t, sitePC32, off, P, A, -1)
					err = put32(int64(S+uint64(A)-P), true)
				default: // jmp *
					dst[off-2] = 0xe9
					site(t, siteJmpRelax, off-1, P, A, -1)
					val = int64(S + uint64(A) - P + 1)
					if err = check32(val, true); err == nil {
						le.PutUint32(dst[off-1:], uint32(val))
						dst[off+3] = 0x90
					}
				}
				break
			}
			err = put32(int64(l.gotAddr(t.gotIdx)+uint64(A)-P), true)
		case rGOTPCREL64:
			le.PutUint64(loc, l.gotAddr(t.gotIdx)+uint64(A)-P)
		case rGOT32:
			err = put32(int64(l.gotAddr(t.gotIdx)+uint64(A)-l.gotBase()), true)
		case rGOTPC32:
			err = put32(int64(l.gotBase()+uint64(A)-P), true)
		case rGOTPC64:
			le.PutUint64(loc, l.gotBase()+uint64(A)-P)
		case rGOTOFF64:
			site(t, siteGOTOff64, off, P, A, -1)
			le.PutUint64(loc, S+uint64(A)-l.gotBase())
		case rTLSGD:
			err = put32(int64(l.gotAddr(t.tlsgdIdx)+uint64(A)-P), true)
		case rTLSLD:
			err = put32(int64(l.gotAddr(int32(out.tlsldIdx))+uint64(A)-P), true)
		case rDTPOFF32:
			err = put32(int64(S+uint64(A)-out.tlsStart), true)
		case rDTPOFF64:
			le.PutUint64(loc, S+uint64(A)-out.tlsStart)
		case rGOTPC32TLSDESC:
			err = put32(int64(l.gotAddr(t.tlsdescIdx)+uint64(A)-P), true)
		case rTLSDESCCALL:
		case rGOTTPOFF:
			err = put32(int64(l.gotAddr(t.gottpIdx)+uint64(A)-P), true)
		case rTPOFF32:
			err = put32(int64(S+uint64(A)-out.tp), true)
		case rTPOFF64:
			le.PutUint64(loc, S+uint64(A)-out.tp)
		case rSIZE32:
			site(t, siteSize32, off, P, A, -1)
			err = put32(int64(t.size)+A, false)
		case rSIZE64:
			site(t, siteSize64, off, P, A, -1)
			le.PutUint64(loc, t.size+uint64(A))
		default:
			return &UnsupportedError{Input: f.name, Feature: fmt.Sprintf("relocation %s", relocName(typ))}
		}
		if err != nil {
			return err
		}
		_ = pic
	}
	return nil
}

// relocCtx is what relocate needs to record sites: where dst lies in the
// output file and the .rela.dyn index of its first dynamic relocation.
type relocCtx struct {
	rec      *recorder
	fileBase uint64
	relaBase int32
}

// gotBase is the value of _GLOBAL_OFFSET_TABLE_.
func (l *linker) gotBase() uint64 {
	if l.out.gotPlt != nil {
		return l.out.gotPlt.addr
	}
	if l.out.gotSec != nil {
		return l.out.gotSec.addr
	}
	return 0
}

// gotSlotReloc is the dynamic relocation type a GOT slot needs.
func (l *linker) gotSlotReloc(g gotSlot) uint32 {
	pic := l.o.mode != modeExec
	switch g.kind {
	case slotGOT:
		s := g.sym
		if l.isPreemptible(s) {
			return rGLOB_DAT
		}
		if pic && !s.abs && !s.isUndefined() {
			return rRELATIVE
		}
	case slotTLSGDMod:
		return rDTPMOD64
	case slotTLSGDOff:
		if l.isPreemptible(g.sym) {
			return rDTPOFF64
		}
	case slotTLSLDMod:
		return rDTPMOD64
	case slotGOTTP:
		if l.isPreemptible(g.sym) || l.o.mode == modeShared {
			return rTPOFF64
		}
	case slotTLSDESC:
		return rTLSDESC
	}
	return rNone
}

func (l *linker) writeGOT(buf []byte, rela []byte) {
	out := &l.out
	nd := 0
	if out.gotSec != nil {
		got := buf[out.gotSec.offset:]
		for i, g := range out.gots {
			slot := got[i*8:]
			addr := out.gotSec.addr + uint64(i)*8
			rt := l.gotSlotReloc(g)
			s := g.sym
			var v uint64
			var symIdx uint32
			var add int64
			switch g.kind {
			case slotGOT:
				v = l.symAddr(s)
				if rt == rGLOB_DAT {
					symIdx, v = uint32(s.dynIdx), 0
				} else if rt == rRELATIVE {
					add = int64(v)
				}
			case slotTLSGDMod, slotTLSLDMod:
				if s != nil && l.isPreemptible(s) {
					symIdx = uint32(s.dynIdx)
				}
			case slotTLSGDOff:
				if rt == rDTPOFF64 {
					symIdx = uint32(s.dynIdx)
				} else {
					v = l.symAddr(s) - out.tlsStart
				}
			case slotTLSDESC:
				if l.isPreemptible(s) {
					symIdx = uint32(s.dynIdx)
				} else {
					add = int64(l.symAddr(s) - out.tlsStart)
				}
			case slotGOTTP:
				switch {
				case rt == rTPOFF64 && l.isPreemptible(s):
					symIdx = uint32(s.dynIdx)
				case rt == rTPOFF64:
					add = int64(l.symAddr(s) - out.tlsStart)
				default:
					v = l.symAddr(s) - out.tp
				}
			}
			le.PutUint64(slot, v)
			if g.kind == slotGOT && rt != rGLOB_DAT && l.o.incremental {
				r := int32(-1)
				if rt == rRELATIVE {
					r = int32(nd)
				}
				l.gotRec.add(l, s, siteGOTSlot, out.gotSec.offset+uint64(i)*8, addr, 0, r)
			}
			if rt != rNone {
				putRela(rela[nd*24:], addr, symIdx, rt, add)
				nd++
			}
		}
	}
	for _, s := range l.symList {
		if s.copyRel && s.copyAddrLeader() {
			putRela(rela[nd*24:], l.symAddr(s), uint32(s.dynIdx), rCOPY, 0)
			nd++
		}
	}
}

func (l *linker) writePLT(buf []byte) {
	out := &l.out
	if out.plt == nil {
		return
	}
	gp := buf[out.gotPlt.offset:]
	le.PutUint64(gp, out.dynamic.addr)
	rp := buf[out.relaPlt.offset:]
	for i, s := range out.plts {
		slotAddr := out.gotPlt.addr + uint64(3+i)*8
		e := buf[out.plt.offset+uint64(i)*16:]
		pc := out.plt.addr + uint64(i)*16
		// jmp *slot(%rip); padded with int3.
		e[0], e[1] = 0xff, 0x25
		le.PutUint32(e[2:], uint32(slotAddr-(pc+6)))
		for j := 6; j < 16; j++ {
			e[j] = 0xcc
		}
		putRela(rp[i*24:], slotAddr, uint32(s.dynIdx), rJUMP_SLOT, 0)
	}
}

func (l *linker) writeDynsym(buf []byte) {
	out := &l.out
	d := buf[out.dynsym.offset:]
	var vs []byte
	if out.versym != nil {
		vs = buf[out.versym.offset:]
	}
	for i, s := range out.dynSyms {
		e := d[(i+1)*24:]
		le.PutUint32(e, out.dynNames[s.dynName()])
		bind := elf.STB_GLOBAL
		if s.bind == uint8(elf.STB_WEAK) || s.file == nil && !s.copyRel && s.refWeak && !s.refStrong {
			bind = elf.STB_WEAK
		}
		typ := s.typ
		if s.copyRel {
			typ = elf.STT_OBJECT
		}
		if typ == elf.STT_GNU_IFUNC && s.file == nil {
			typ = elf.STT_FUNC
		}
		e[4] = byte(bind)<<4 | byte(typ)&0xf
		e[5] = 0
		if s.vis == uint8(elf.STV_PROTECTED) {
			e[5] = byte(elf.STV_PROTECTED)
		}
		switch {
		case s.copyRel:
			le.PutUint16(e[6:], uint16(out.dynbss.shndx))
			le.PutUint64(e[8:], l.symAddr(s))
			le.PutUint64(e[16:], s.size)
		case s.file != nil && s.exported:
			shndx := uint16(elf.SHN_ABS)
			if s.sec != nil && s.sec.out != nil {
				shndx = uint16(s.sec.out.shndx)
			}
			le.PutUint16(e[6:], shndx)
			le.PutUint64(e[8:], l.symAddr(s))
			if l.o.incremental {
				l.gotRec.add(l, s, siteDynsym, out.dynsym.offset+uint64(i+1)*24+8, 0, 0, -1)
			}
			le.PutUint64(e[16:], s.size)
		default:
			if s.needs.Load()&needCanonical != 0 && s.pltIdx >= 0 {
				le.PutUint64(e[8:], l.pltAddr(s))
			}
		}
		if vs != nil {
			le.PutUint16(vs[(i+1)*2:], s.verIdx)
		}
	}
}

func (l *linker) writeDynamic(buf []byte) {
	out := &l.out
	d := buf[out.dynamic.offset:]
	for i, e := range l.dynamicEntries() {
		le.PutUint64(d[i*16:], uint64(e.tag))
		le.PutUint64(d[i*16+8:], e.val())
	}
}

// writeEhFrame writes the live CIEs and FDEs, relocated, and the sorted
// .eh_frame_hdr search table.
func (l *linker) writeEhFrame(buf []byte) error {
	out := &l.out
	if out.ehFrame == nil {
		return nil
	}
	eh := buf[out.ehFrame.offset : out.ehFrame.offset+out.ehFrame.size]
	base := out.ehFrame.addr
	type entry struct{ pc, fde uint64 }
	entries := make([]entry, 0, out.nFDEs)
	var recs [][]*recorder
	if l.o.incremental {
		recs = make([][]*recorder, len(out.ehFiles))
	}
	var mu sync.Mutex
	var firstErr error
	parallelFor(len(out.ehFiles), func(i int) {
		f := out.ehFiles[i]
		src := f.ehFrame
		var local []entry
		fail := func(err error) {
			mu.Lock()
			if firstErr == nil {
				firstErr = err
			}
			mu.Unlock()
		}
		for ci := range f.cies {
			c := &f.cies[ci]
			if !c.used {
				continue
			}
			dst := eh[c.outOff : c.outOff+c.size]
			copy(dst, src.data[c.off:c.off+c.size])
			var rc *relocCtx
			if recs != nil {
				if recs[i] == nil {
					recs[i] = []*recorder{{}}
				}
				recs[i][0].owner = -1
				rc = &relocCtx{rec: recs[i][0], fileBase: out.ehFrame.offset + uint64(c.outOff)}
			}
			if err := l.relocate(src, dst, base+uint64(c.outOff), int(c.relBegin), int(c.relEnd), uint64(c.off), nil, rc); err != nil {
				fail(err)
				return
			}
		}
		for fi := range f.fdeList {
			fd := &f.fdeList[fi]
			if !fd.target.live {
				continue
			}
			dst := eh[fd.outOff : fd.outOff+fd.size]
			copy(dst, src.data[fd.off:fd.off+fd.size])
			c := &f.cies[fd.cie]
			le.PutUint32(dst[4:], fd.outOff+4-c.outOff)
			var rc *relocCtx
			if recs != nil {
				if recs[i] == nil {
					recs[i] = []*recorder{{}}
				}
				recs[i][0].owner = (fd.target.pid - 1) | fdeOwner
				rc = &relocCtx{rec: recs[i][0], fileBase: out.ehFrame.offset + uint64(fd.outOff)}
			}
			if err := l.relocate(src, dst, base+uint64(fd.outOff), int(fd.relBegin), int(fd.relEnd), uint64(fd.off), nil, rc); err != nil {
				fail(err)
				return
			}
			_, si, _, add := src.rela(int(fd.relBegin))
			pc := l.symAddr(f.symAt(si)) + uint64(add)
			local = append(local, entry{pc, base + uint64(fd.outOff)})
		}
		mu.Lock()
		entries = append(entries, local...)
		mu.Unlock()
	})
	if firstErr != nil {
		return firstErr
	}
	for _, r := range recs {
		l.collectSites(r)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].pc < entries[j].pc })
	h := buf[out.ehFrameHdr.offset:]
	ha := out.ehFrameHdr.addr
	h[0] = 1
	h[1] = 0x1b // eh_frame_ptr: pcrel sdata4
	h[2] = 0x03 // fde_count: udata4
	h[3] = 0x3b // table: datarel sdata4
	le.PutUint32(h[4:], uint32(base-(ha+4)))
	le.PutUint32(h[8:], uint32(len(entries)))
	for i, e := range entries {
		le.PutUint32(h[12+i*8:], uint32(e.pc-ha))
		le.PutUint32(h[16+i*8:], uint32(e.fde-ha))
	}
	return nil
}

// writeSymtab writes .symtab/.strtab: the defined symbols of live
// sections (hidden ones as locals) and the imports.
func (l *linker) writeSymtab(buf []byte) {
	out := &l.out
	st := buf[out.symtab.offset : out.symtab.offset+out.symtab.size]
	str := buf[out.strtab.offset : out.strtab.offset+out.strtab.size]
	i := 1
	so := 1
	put := func(name string, info byte, other byte, shndx uint16, value, size uint64) {
		e := st[i*24:]
		le.PutUint32(e, uint32(so))
		e[4], e[5] = info, other
		le.PutUint16(e[6:], shndx)
		le.PutUint64(e[8:], value)
		le.PutUint64(e[16:], size)
		copy(str[so:], name)
		so += len(name) + 1
		i++
	}
	for _, e := range l.symtabLocals {
		if l.o.incremental {
			l.gotRec.add(l, e, siteSymtab, out.symtab.offset+uint64(i)*24+8, 0, 0, -1)
			e.symtabIdx = int32(i)
		}
		put(e.name, byte(elf.STB_LOCAL)<<4|byte(e.typ)&0xf, 0, e.shndx(), l.symtabValue(e), e.size)
	}
	for _, e := range l.symtabGlobals {
		bind := elf.STB_GLOBAL
		if e.bind == uint8(elf.STB_WEAK) {
			bind = elf.STB_WEAK
		}
		var shndx uint16
		if e.file != nil || e.copyRel {
			shndx = e.shndx()
		}
		value := l.symtabValue(e)
		if shndx == 0 {
			value = 0
		}
		if l.o.incremental {
			l.gotRec.add(l, e, siteSymtab, out.symtab.offset+uint64(i)*24+8, 0, 0, -1)
			e.symtabIdx = int32(i)
		}
		put(e.name, byte(bind)<<4|byte(e.typ)&0xf, e.vis, shndx, value, e.size)
	}
}

func (l *linker) symtabValue(s *Symbol) uint64 {
	v := l.symAddr(s)
	if s.typ == elf.STT_TLS {
		v -= l.out.tlsStart
	}
	return v
}

func (s *Symbol) shndx() uint16 {
	switch {
	case s.abs:
		return uint16(elf.SHN_ABS)
	case s.copyRel:
		return 0
	case s.sec != nil && s.sec.out != nil:
		return uint16(s.sec.out.shndx)
	}
	return uint16(elf.SHN_ABS)
}

func (l *linker) writeSectionHeaders(buf []byte) {
	out := &l.out
	shstr := buf[out.shstrtab.offset:]
	so := 1
	sh := buf[out.shoff:]
	for i, o := range out.sections {
		e := sh[(i+1)*64:]
		le.PutUint32(e, uint32(so))
		copy(shstr[so:], o.name)
		so += len(o.name) + 1
		typ := o.typ
		if o.nobits {
			typ = uint32(elf.SHT_NOBITS)
		}
		le.PutUint32(e[4:], typ)
		le.PutUint64(e[8:], o.flags)
		le.PutUint64(e[16:], o.addr)
		le.PutUint64(e[24:], o.offset)
		le.PutUint64(e[32:], o.size)
		if o.link != nil {
			le.PutUint32(e[40:], o.link.shndx)
		}
		le.PutUint32(e[44:], o.info)
		le.PutUint64(e[48:], o.align)
		le.PutUint64(e[56:], o.entsize)
	}
}
