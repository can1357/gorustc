package linker

import (
	"debug/elf"
	"fmt"
	"runtime"
	"sync"
)

// x86-64 relocation types.
const (
	rNone           = uint32(elf.R_X86_64_NONE)
	r64             = uint32(elf.R_X86_64_64)
	rPC32           = uint32(elf.R_X86_64_PC32)
	rGOT32          = uint32(elf.R_X86_64_GOT32)
	rPLT32          = uint32(elf.R_X86_64_PLT32)
	rGOTPCREL       = uint32(elf.R_X86_64_GOTPCREL)
	r32             = uint32(elf.R_X86_64_32)
	r32S            = uint32(elf.R_X86_64_32S)
	r16             = uint32(elf.R_X86_64_16)
	rPC16           = uint32(elf.R_X86_64_PC16)
	r8              = uint32(elf.R_X86_64_8)
	rPC8            = uint32(elf.R_X86_64_PC8)
	rDTPMOD64       = uint32(elf.R_X86_64_DTPMOD64)
	rDTPOFF64       = uint32(elf.R_X86_64_DTPOFF64)
	rTPOFF64        = uint32(elf.R_X86_64_TPOFF64)
	rTLSGD          = uint32(elf.R_X86_64_TLSGD)
	rTLSLD          = uint32(elf.R_X86_64_TLSLD)
	rDTPOFF32       = uint32(elf.R_X86_64_DTPOFF32)
	rGOTTPOFF       = uint32(elf.R_X86_64_GOTTPOFF)
	rTPOFF32        = uint32(elf.R_X86_64_TPOFF32)
	rPC64           = uint32(elf.R_X86_64_PC64)
	rGOTOFF64       = uint32(elf.R_X86_64_GOTOFF64)
	rGOTPC32        = uint32(elf.R_X86_64_GOTPC32)
	rGOTPC64        = uint32(elf.R_X86_64_GOTPC64)
	rGOTPCREL64     = uint32(elf.R_X86_64_GOTPCREL64)
	rSIZE32         = uint32(elf.R_X86_64_SIZE32)
	rSIZE64         = uint32(elf.R_X86_64_SIZE64)
	rGOTPCRELX      = uint32(elf.R_X86_64_GOTPCRELX)
	rREXGOTPCRELX   = uint32(elf.R_X86_64_REX_GOTPCRELX)
	rGLOB_DAT       = uint32(elf.R_X86_64_GLOB_DAT)
	rJUMP_SLOT      = uint32(elf.R_X86_64_JMP_SLOT)
	rRELATIVE       = uint32(elf.R_X86_64_RELATIVE)
	rCOPY           = uint32(elf.R_X86_64_COPY)
	rGOTPC32TLSDESC = uint32(elf.R_X86_64_GOTPC32_TLSDESC)
	rTLSDESCCALL    = uint32(elf.R_X86_64_TLSDESC_CALL)
	rTLSDESC        = uint32(elf.R_X86_64_TLSDESC)
)

// relocName names an x86-64 relocation type for diagnostics.
func relocName(t uint32) string { return elf.R_X86_64(t).String() }

// canRelaxGOT reports whether a GOTPCRELX-family reference to t at off of
// sec can be rewritten to address t directly: `mov foo@GOTPCREL(%rip)` to
// `lea foo(%rip)`, `call/jmp *foo@GOTPCREL(%rip)` to a direct call/jmp.
func (l *linker) canRelaxGOT(t *Symbol, typ uint32, sec *section, off uint64) bool {
	if typ != rGOTPCRELX && typ != rREXGOTPCRELX {
		return false
	}
	if t == nil || t.abs || l.isPreemptible(t) || t.isUndefined() || t.typ == elf.STT_GNU_IFUNC {
		return false
	}
	if t.file == nil && !t.local && t.synth == synthNone && !t.copyRel && !(t.patched && t.pFlags&sfDefined != 0) {
		return false
	}
	if off < 2 || off > uint64(len(sec.data)) {
		return false
	}
	op, modrm := sec.data[off-2], sec.data[off-1]
	switch {
	case op == 0x8b:
		return true
	case op == 0xff && (modrm == 0x15 || modrm == 0x25):
		return true
	}
	return false
}

// isFuncLike reports whether an imported symbol is code.
func isFuncLike(s *Symbol) bool {
	return s.typ == elf.STT_FUNC || s.typ == elf.STT_GNU_IFUNC
}

// scan walks the relocations of every live section and records what each
// target needs: GOT and PLT slots, TLS slots, copy relocations, dynamic
// relocations.
func (l *linker) scan() error {
	var secs []*section
	for _, f := range l.objs {
		for _, s := range f.sections {
			if s != nil && s.live && s.relocs != nil {
				secs = append(secs, s)
			}
		}
	}
	n := runtime.GOMAXPROCS(0)
	chunk := (len(secs) + n - 1) / max(n, 1)
	chunk = max(chunk, 64)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	for start := 0; start < len(secs); start += chunk {
		end := min(start+chunk, len(secs))
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, s := range secs[start:end] {
				if err := l.scanSection(s); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if err := l.undefinedError(); err != nil {
		return err
	}
	if err := l.decideCopyRelocs(); err != nil {
		return err
	}
	l.countDynRelocs(secs)
	l.liveRelocSecs = secs
	return nil
}

func (l *linker) addNeed(t *Symbol, bits uint32) {
	old := t.needs.Or(bits)
	if t.local && old == 0 {
		l.localNeedsMu.Lock()
		l.localNeeds = append(l.localNeeds, t)
		l.localNeedsMu.Unlock()
	}
}

func (l *linker) scanSection(s *section) error {
	f := s.file
	pic := l.o.mode != modeExec
	writable := s.flags&uint64(elf.SHF_WRITE) != 0
	n := s.nrelocs()
	for i := range n {
		off, si, typ, _ := s.rela(i)
		if typ == rNone {
			continue
		}
		var t *Symbol
		if si != 0 {
			t = f.symAt(si)
			if t == nil {
				return linkErrorf("%s: relocation against bad symbol index %d", f.name, si)
			}
		}
		if t != nil && t.isUndefined() && !l.isWeakUndef(t) &&
			(l.o.mode != modeShared || l.o.zDefs && !l.undefinedAllowed(t.name) || t.vis != uint8(elf.STV_DEFAULT)) {
			if l.patching {
				return linkErrorf("undefined symbol: %s", t.name)
			}
			l.noteUndefined(t.name, s)
			continue
		}
		textRel := func() error {
			return &UnsupportedError{Input: f.name, Feature: fmt.Sprintf("text relocation %s against %s in read-only section %s", relocName(typ), symName(t), s.name)}
		}
		switch typ {
		case r64:
			switch l.r64Action(t, writable) {
			case actTextRel:
				return textRel()
			case actCopy:
				l.addNeed(t, needCopy|needDynsym)
			case actCanonical:
				l.addNeed(t, needPLT|needDynsym|needCanonical)
			case actDynSym:
				l.addNeed(t, needDynsym)
			}
		case rPC32, rPC64, r32, r32S, rPC16, rPC8, r16, r8:
			if t == nil {
				break
			}
			absolute := typ == r32 || typ == r32S || typ == r16 || typ == r8
			if absolute && pic && !t.abs && !t.isUndefined() {
				return &UnsupportedError{Input: f.name, Feature: fmt.Sprintf("relocation %s against %s in a position-independent output (object not compiled with -fPIC)", relocName(typ), symName(t))}
			}
			if l.isImported(t) {
				if l.o.mode == modeShared {
					return linkErrorf("%s: relocation %s against imported symbol %s can not be used when making a shared object; recompile with -fPIC", f.name, relocName(typ), t.name)
				}
				if t.dso == nil {
					break // undefined weak: resolves to 0
				}
				if isFuncLike(t) {
					l.addNeed(t, needPLT|needDynsym|needCanonical)
				} else {
					l.addNeed(t, needCopy|needDynsym)
				}
			} else if l.isPreemptible(t) {
				return linkErrorf("%s: relocation %s against symbol %s can not be used when making a shared object; recompile with -fPIC", f.name, relocName(typ), t.name)
			}
		case rPLT32:
			if t != nil && l.isPreemptible(t) {
				l.addNeed(t, needPLT|needDynsym)
			}
		case rGOTPCREL, rGOTPCRELX, rREXGOTPCRELX, rGOTPCREL64, rGOT32:
			if t == nil {
				return linkErrorf("%s: GOT relocation without symbol", f.name)
			}
			if l.canRelaxGOT(t, typ, s, off) {
				break
			}
			bits := needGOT
			if l.isPreemptible(t) {
				bits |= needDynsym
			}
			l.addNeed(t, bits)
		case rGOTPC32, rGOTPC64, rGOTOFF64:
			l.out.needGOTSym.Store(true)
		case rTLSGD:
			bits := needTLSGD
			if l.isPreemptible(t) {
				bits |= needDynsym
			}
			l.addNeed(t, bits)
		case rGOTPC32TLSDESC:
			bits := needTLSDESC
			if l.isPreemptible(t) {
				bits |= needDynsym
			}
			l.addNeed(t, bits)
		case rTLSDESCCALL:
		case rTLSLD:
			l.out.needTLSLD.Store(true)
		case rDTPOFF32, rDTPOFF64:
		case rGOTTPOFF:
			bits := needGOTTP
			if l.isPreemptible(t) {
				bits |= needDynsym
			}
			l.addNeed(t, bits)
		case rTPOFF32, rTPOFF64:
			if l.o.mode == modeShared {
				return linkErrorf("%s: relocation %s against %s can not be used when making a shared object; recompile with -fPIC", f.name, relocName(typ), symName(t))
			}
		case rSIZE32, rSIZE64:
		default:
			return &UnsupportedError{Input: f.name, Feature: fmt.Sprintf("relocation %s in section %s", relocName(typ), s.name)}
		}
	}
	return nil
}

// r64Action is what an R_X86_64_64 relocation against t needs.
type r64Kind uint8

const (
	actStatic    r64Kind = iota // the value is known at link time
	actRelative                 // R_X86_64_RELATIVE
	actDynSym                   // R_X86_64_64 against the dynamic symbol
	actCopy                     // copy relocation of imported data, then static
	actCanonical                // canonical PLT entry of an imported function, then static
	actTextRel                  // needs a dynamic relocation in a read-only section
)

func (l *linker) r64Action(t *Symbol, writable bool) r64Kind {
	if t == nil || t.abs || t.isUndefined() && !l.isImported(t) {
		return actStatic
	}
	if l.o.mode == modeExec {
		if !l.isImported(t) {
			return actStatic
		}
		switch {
		case writable:
			return actDynSym
		case isFuncLike(t):
			return actCanonical
		case t.dso != nil:
			return actCopy
		}
		return actTextRel
	}
	if !writable {
		return actTextRel
	}
	if l.isPreemptible(t) {
		return actDynSym
	}
	return actRelative
}

// countDynRelocs counts the dynamic relocations each live section needs,
// once copy relocations and canonical PLT entries are decided.
func (l *linker) countDynRelocs(secs []*section) {
	parallelFor(len(secs), func(i int) {
		s := secs[i]
		writable := s.flags&uint64(elf.SHF_WRITE) != 0
		var n uint32
		for j := range s.nrelocs() {
			_, si, typ, _ := s.rela(j)
			if typ != r64 || si == 0 {
				continue
			}
			switch l.r64Action(s.file.symAt(si), writable) {
			case actRelative, actDynSym:
				n++
			}
		}
		s.dynRelocs = n
	})
}

// parallelFor runs fn(0..n-1) on all CPUs in contiguous chunks.
func parallelFor(n int, fn func(i int)) {
	w := runtime.GOMAXPROCS(0)
	if n < 64 || w == 1 {
		for i := range n {
			fn(i)
		}
		return
	}
	chunk := (n + w*4 - 1) / (w * 4)
	var wg sync.WaitGroup
	for start := 0; start < n; start += chunk {
		end := min(start+chunk, n)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := start; i < end; i++ {
				fn(i)
			}
		}()
	}
	wg.Wait()
}

func (l *linker) isWeakUndef(t *Symbol) bool { return t.refWeak && !t.refStrong }

func symName(t *Symbol) string {
	if t == nil {
		return "(none)"
	}
	if t.name == "" && t.sec != nil {
		return t.sec.name
	}
	return t.name
}
