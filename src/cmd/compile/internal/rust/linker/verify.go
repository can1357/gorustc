package linker

import (
	"bytes"
	"debug/elf"
	"fmt"
	"os"

	"cmd/compile/internal/rust/backend"
)

// verifyPatched checks an incremental output against its state: every
// section of the command-line objects and every FDE describing one,
// relocated from scratch against the symbol addresses the state records,
// must equal the bytes in the output. It is the structural half of the
// randomized differential test and of GORUSTC_LINK_VERIFY=1.
func verifyPatched(args []string, dir string) error { return verifyPatchedUnits(args, dir, nil) }

// verifyPatchedUnits is verifyPatched for a link with units.
func verifyPatchedUnits(args []string, dir string, units []*backend.Unit) error {
	o, err := parseArgs(args, dir)
	if err != nil {
		return err
	}
	o.incremental = true
	l := &linker{o: o, units: units}
	defer l.close()
	sm, err := openState(statePath(o.output))
	if err != nil {
		return err
	}
	defer sm.close()
	p := newPatcher(l, sm)
	if err := p.loadObjects(args, dir); err != nil {
		return err
	}
	if err := p.diff(); err != nil {
		return err
	}
	if len(p.changed) != 0 || len(p.newSecs) != 0 || len(p.removed) != 0 || len(p.fdeDirty) != 0 {
		return fmt.Errorf("verify: state does not describe the objects (%d changed, %d new, %d removed, %d FDE runs)",
			len(p.changed), len(p.newSecs), len(p.removed), len(p.fdeDirty))
	}
	p.setupOut()
	out, err := os.ReadFile(o.output)
	if err != nil {
		return err
	}
	bind := func(f *objFile, rs *section, from, to int) error {
		for i := from; i < to; i++ {
			_, si, _, _ := rs.rela(i)
			if si == 0 || int(si) >= f.nsyms || f.syms[si] != nil {
				continue
			}
			t, err := p.symbolFor(f, int(si))
			if err != nil {
				return err
			}
			f.syms[si] = t
		}
		return nil
	}
	var eo *stOut
	if sm.h.ehOut >= 0 {
		eo = &sm.outs[sm.h.ehOut]
	}
	for _, f := range p.objs {
		f.syms = make([]*Symbol, f.nsyms)
		for _, s := range f.sections {
			if s == nil || s.pid == 0 {
				continue
			}
			ss := p.sec(s.pid - 1)
			if err := bind(f, s, 0, s.nrelocs()); err != nil {
				return err
			}
			if s.typ != uint32(elf.SHT_NOBITS) {
				got := out[s.out.offset+ss.off : s.out.offset+ss.off+s.size]
				want := append([]byte(nil), s.data...)
				dyn := make([]byte, (s.nrelocs()+1)*24)
				if err := l.relocate(s, want, s.addr(), 0, s.nrelocs(), 0, dyn, nil); err != nil {
					return err
				}
				if i := firstDiff(got, want); i >= 0 {
					what := ""
					for r := range s.nrelocs() {
						off, si, typ, _ := s.rela(r)
						if off <= uint64(i) && uint64(i) < off+8 {
							t := f.symAt(si)
							what = fmt.Sprintf(" (relocation %s against %s at %#x)", relocName(typ), symName(t), l.symAddr(t))
						}
					}
					return fmt.Errorf("verify: %s: section %s differs at offset %#x%s: %x, relocated from scratch %x",
						f.name, s.name, i, what, got[i:min(i+8, len(got))], want[i:min(i+8, len(want))])
				}
			}
			if eo == nil {
				continue
			}
			for k, fi := range s.fdes {
				fd := &f.fdeList[fi]
				if err := bind(f, f.ehFrame, int(fd.relBegin), int(fd.relEnd)); err != nil {
					return err
				}
				if k >= len(ss.fdes) {
					return fmt.Errorf("verify: %s: section %s has more FDEs than recorded", f.name, s.name)
				}
				at := ss.fdes[k].off
				got := out[eo.off+uint64(at) : eo.off+uint64(at+fd.size)]
				want := append([]byte(nil), f.ehFrame.data[fd.off:fd.off+fd.size]...)
				copy(want[4:8], got[4:8]) // the CIE pointer depends on CIE placement
				if err := l.relocate(f.ehFrame, want, eo.addr+uint64(at), int(fd.relBegin), int(fd.relEnd), uint64(fd.off), nil, nil); err != nil {
					return err
				}
				if i := firstDiff(got, want); i >= 0 {
					return fmt.Errorf("verify: %s: FDE of %s differs at offset %d", f.name, s.name, i)
				}
			}
		}
	}
	return nil
}

func firstDiff(a, b []byte) int {
	if bytes.Equal(a, b) {
		return -1
	}
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}
