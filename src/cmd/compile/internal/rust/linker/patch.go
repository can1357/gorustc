package linker

import (
	"bytes"

	"cmd/compile/internal/rust/backend"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"syscall"
	"time"
)

// This file implements incremental relinking: given the state of the
// previous link of the same command line, only the sections of the
// command-line objects whose contents changed (or that are new or gone)
// are written, into their old place when they fit and into the reserved
// slack otherwise, and every recorded relocation site that refers to a
// moved symbol is re-applied. The output and the state are updated in
// place. Anything the state cannot describe makes the link fall back to a
// full one.

// fdeOwner marks the sites of a section's FDEs (as opposed to its
// contents) in site.owner.
const fdeOwner = 1 << 30

// patcher is one patch attempt.
type patcher struct {
	l  *linker
	sm *stateMap

	objs     []*objFile
	stubs    []*outSection // by state output section index
	newSecs  []*section    // sections becoming live
	changed  map[int32]*section
	removed  map[int32]bool
	fdeDirty map[*section]bool
	syms     map[string]*Symbol
	defs     map[string]defRef // globals defined in changed or new sections
	moved    map[int32]bool    // symbols whose address changed
	prevOff  map[int32]uint64  // offsets of moved sections before the patch
	fresh    map[int32]bool    // symbols this patch adds
	byID     map[int32]*section

	secC  map[int32]*stSec // decoded section records, written back at the end
	symC  map[int32]*stSym
	sites []site // sites recorded by this patch
}

type defRef struct {
	f *objFile
	i int
}

// errNoPatch reports why a patch is not possible; the link falls back to
// a full link.
type errNoPatch struct{ why string }

func (e *errNoPatch) Error() string { return "cannot patch: " + e.why }

func noPatch(format string, args ...any) error { return &errNoPatch{why: fmt.Sprintf(format, args...)} }

func newPatcher(l *linker, sm *stateMap) *patcher {
	return &patcher{l: l, sm: sm, changed: map[int32]*section{}, removed: map[int32]bool{},
		fdeDirty: map[*section]bool{}, syms: map[string]*Symbol{}, defs: map[string]defRef{}, moved: map[int32]bool{},
		prevOff: map[int32]uint64{}, byID: map[int32]*section{}, fresh: map[int32]bool{},
		secC: map[int32]*stSec{}, symC: map[int32]*stSym{}}
}

// tryPatch patches the previous output in place. It returns an
// *errNoPatch when a full link is needed instead.
func (l *linker) tryPatch(args []string, dir string) error {
	o := l.o
	t := time.Now()
	phase := func(name string) {
		now := time.Now()
		l.patchTimings = append(l.patchTimings, Timing{"patch " + name, now.Sub(t)})
		t = now
	}
	sm, err := openState(statePath(o.output))
	if err != nil {
		return noPatch("no valid state: %v", err)
	}
	defer sm.close()
	if cur, ok := stampOf(o.output); !ok || !cur.same(sm.h.output) {
		return noPatch("output changed since the last link")
	}
	for _, s := range sm.stamps {
		if cur, ok := stampOf(s.path); !ok || !cur.same(s) {
			return noPatch("input %s changed", s.path)
		}
	}
	p := newPatcher(l, sm)
	l.patching = true
	phase("state")
	if err := p.loadObjects(args, dir); err != nil {
		return err
	}
	phase("inputs")
	if err := p.diff(); err != nil {
		return err
	}
	phase("diff")
	if len(p.changed) == 0 && len(p.newSecs) == 0 && len(p.removed) == 0 && len(p.fdeDirty) == 0 {
		return nil // nothing to do: the output is up to date
	}
	if err := p.resolve(); err != nil {
		return err
	}
	if err := p.place(); err != nil {
		return err
	}
	phase("resolve")
	defer phase("write")
	if err := p.write(); err != nil {
		// The output or the state may be half updated: the full link
		// that follows rewrites both.
		sm.invalidate()
		var np *errNoPatch
		if errors.As(err, &np) {
			return err
		}
		if errors.Is(err, errStateFull) {
			return noPatch("link state tables are full")
		}
		return noPatch("%v", err)
	}
	return nil
}

// sec returns the decoded record of state section id, cached for update.
func (p *patcher) sec(id int32) *stSec {
	if s := p.secC[id]; s != nil {
		return s
	}
	s := p.sm.sec(int(id))
	p.secC[id] = &s
	return &s
}

// sym returns the decoded record of state symbol id, cached for update.
func (p *patcher) sym(id int32) *stSym {
	if s := p.symC[id]; s != nil {
		return s
	}
	s := p.sm.sym(int(id))
	p.symC[id] = &s
	return &s
}

// secOut and secOff read a section's placement, preferring the cache.
func (p *patcher) secOut(id int32) int32 {
	if s := p.secC[id]; s != nil {
		return s.out
	}
	return p.sm.secOut(int(id))
}

// autoDelta turns a complete unit set into a delta against the state, by
// unit hash, so that only new and changed units are built and compared.
func (p *patcher) autoDelta() {
	l, sm := p.l, p.sm
	units := l.units
	hashes := make([][16]byte, len(units))
	parallelChunks(len(units), func(from, to int) {
		for i := from; i < to; i++ {
			if u := units[i]; u.Kind == backend.UnitFunc || u.Kind == backend.UnitData {
				hashes[i] = unitHash(u)
			}
		}
	})
	state := map[string]int32{}
	for i := range sm.nSecs() {
		if sm.secObj(i) != 0 || sm.secDead(i) {
			continue
		}
		k := sm.secKey(i)
		if bytes.IndexByte(k, 0) >= 0 {
			continue
		}
		state[string(k)] = int32(i)
	}
	d := &Delta{}
	for i, u := range units {
		if u.Kind != backend.UnitFunc && u.Kind != backend.UnitData {
			continue
		}
		id, ok := state[u.Name]
		if ok {
			delete(state, u.Name)
			if bytes.Equal(sm.secHash(int(id)), hashes[i][:]) {
				continue
			}
		}
		d.Upsert = append(d.Upsert, u)
	}
	for name := range state {
		d.Remove = append(d.Remove, name)
	}
	sort.Strings(d.Remove)
	l.delta, l.units = d, d.Upsert
}

// loadObjects maps and parses the command-line objects.
func (p *patcher) loadObjects(args []string, dir string) error {
	l := p.l
	var pend []*pendingObj
	paths := map[string]bool{}
	for _, in := range l.o.inputs {
		if in.lib {
			continue
		}
		m, err := openFile(in.path)
		if err != nil {
			return noPatch("%v", err)
		}
		l.mapped = append(l.mapped, m)
		if classify(m.data) == kindObject {
			pend = append(pend, &pendingObj{name: in.path, data: m.data, direct: true})
			paths[in.path] = true
		}
	}
	nUnits := 0
	if l.units != nil || l.delta != nil {
		nUnits = 1
	}
	if l.units != nil && l.delta == nil {
		p.autoDelta()
	}
	if uint32(len(pend)+nUnits) != p.sm.h.nObjs {
		return noPatch("the set of objects changed")
	}
	if optionsHash(args, dir, l.tempDir, paths) != p.sm.h.optsHash {
		return noPatch("the command line changed")
	}
	p.objs = make([]*objFile, len(pend)+nUnits)
	errs := make([]error, len(pend)+nUnits)
	parallelFor(len(pend)+nUnits, func(i int) {
		var f *objFile
		var err error
		if i < nUnits {
			f, err = unitObject(l.units, 0)
		} else {
			f, err = parseObject(pend[i-nUnits].name, pend[i-nUnits].data, i)
		}
		if err == nil && len(f.comdats) > 0 {
			err = noPatch("%s has COMDAT groups", f.name)
		}
		if err == nil {
			f.ordinal = i
			f.assignKeys()
			err = f.parseEhFrame()
		}
		p.objs[i], errs[i] = f, err
	})
	if err := firstErr(errs); err != nil {
		if _, ok := err.(*errNoPatch); ok {
			return err
		}
		return noPatch("%v", err)
	}
	p.stubs = make([]*outSection, len(p.sm.outs))
	for i, so := range p.sm.outs {
		p.stubs[i] = &outSection{name: so.name, addr: so.addr, offset: so.off, size: so.size, capacity: so.capa, shndx: so.shndx, nobits: so.nobits}
	}
	return nil
}

func (p *patcher) movableOut(o int32) bool {
	h := p.sm.h
	return o >= 0 && p.sm.outs[o].capa > 0 && o != h.relaOut && o != h.ehOut && o != h.hdrOut && o != h.symtabOut && o != h.strtabOut
}

// diff matches the sections of the objects with the state and classifies
// them as unchanged, changed, new or removed.
func (p *patcher) diff() error {
	sm := p.sm
	nsec := sm.nSecs()
	// State sections per object, in state order (which is section order).
	byObj := make([][]int32, len(p.objs))
	for i := range nsec {
		if !sm.secDead(i) {
			o := sm.secObj(i)
			if int(o) >= len(byObj) {
				return noPatch("state names object %d of %d", o, len(byObj))
			}
			byObj[o] = append(byObj[o], int32(i))
		}
	}
	seen := make([]bool, nsec)
	type job struct {
		s  *section
		id int32
	}
	var jobs []job
	for k, f := range p.objs {
		ids := byObj[k]
		var byKey map[string]int32
		j := 0
		for _, s := range f.sections {
			if s == nil {
				continue
			}
			id := int32(-1)
			if j < len(ids) && string(sm.secKey(int(ids[j]))) == s.key {
				id = ids[j]
				j++
			} else {
				if byKey == nil {
					// Only the keys this object has are looked up: index
					// those, scanning the state's keys without copying.
					byKey = make(map[string]int32, len(f.sections))
					for _, x := range f.sections {
						if x != nil {
							byKey[x.key] = -1
						}
					}
					for _, i := range ids {
						k := sm.secKey(int(i))
						if v, ok := byKey[string(k)]; ok && v < 0 {
							byKey[string(k)] = i
						}
					}
				}
				if i, ok := byKey[s.key]; ok {
					id = i
				}
			}
			if id < 0 || seen[id] {
				continue
			}
			seen[id] = true
			s.pid = id + 1
			p.byID[id] = s
			out := sm.secOut(int(id))
			s.live = true
			s.out = p.stubs[out]
			s.offset = sm.secOff(int(id))
			s.movable = p.movableOut(out)
			jobs = append(jobs, job{s, id})
		}
	}
	var removeUnit map[string]bool
	if p.l.delta != nil {
		removeUnit = map[string]bool{}
		for _, n := range p.l.delta.Remove {
			removeUnit[n] = true
		}
	}
	for i := range nsec {
		if sm.secDead(i) || seen[i] {
			continue
		}
		if removeUnit != nil && sm.secObj(i) == 0 && !removeUnit[string(keyUnit(sm.secKey(i)))] {
			continue // a unit the delta does not mention: unchanged
		}
		if !p.movableOut(sm.secOut(i)) {
			return noPatch("section %s of object %d disappeared", sm.secKey(i), sm.secObj(i))
		}
		p.removed[int32(i)] = true
	}
	changed := make([]bool, len(jobs))
	fdeChanged := make([]bool, len(jobs))
	parallelChunks(len(jobs), func(from, to int) {
		ih := newIdentityHasher()
		for i := from; i < to; i++ {
			s, id := jobs[i].s, int(jobs[i].id)
			h := ih.stateHash(s)
			changed[i] = !bytes.Equal(h[:], sm.secHash(id))
			var fh [16]byte
			if len(s.fdes) > 0 {
				fh = ih.fdeHash(s)
			}
			fdeChanged[i] = !bytes.Equal(fh[:], sm.secFDEHash(id))
		}
	})
	for i, jb := range jobs {
		if changed[i] {
			if !jb.s.movable {
				return noPatch("section %s of %s changed and cannot move", jb.s.name, jb.s.file.name)
			}
			p.changed[jb.id] = jb.s
		}
		if changed[i] || fdeChanged[i] {
			p.fdeDirty[jb.s] = true
		}
	}
	return p.growLive()
}

// growLive makes live the sections that changed sections newly reference,
// recording the globals that changed and new sections define.
func (p *patcher) growLive() error {
	var work []*section
	for _, s := range p.changed {
		work = append(work, s)
	}
	sort.Slice(work, func(i, j int) bool { return work[i].pid < work[j].pid })
	// Globals defined by sections that are not (yet) known to the state.
	unknownDefs := map[string]defRef{}
	for _, f := range p.objs {
		for i := max(f.firstGlobal, 1); i < f.nsyms; i++ {
			raw := f.sym(i)
			x := f.symShndx(i, raw)
			if x == shnUndef || x >= uint32(len(f.sections)) || f.sections[x] == nil {
				continue
			}
			s := f.sections[x]
			if s.pid == 0 {
				unknownDefs[f.symName(raw)] = defRef{f, i}
			} else if p.changed[s.pid-1] != nil {
				p.defs[f.symName(raw)] = defRef{f, i}
			}
		}
	}
	mark := func(s *section) {
		if s.pid != 0 || s.live {
			return
		}
		s.live = true
		p.newSecs = append(p.newSecs, s)
		work = append(work, s)
	}
	for len(work) > 0 {
		s := work[len(work)-1]
		work = work[:len(work)-1]
		f := s.file
		visit := func(rs *section, from, to int) {
			for i := from; i < to; i++ {
				_, si, _, _ := rs.rela(i)
				if si == 0 || int(si) >= f.nsyms {
					continue
				}
				raw := f.sym(int(si))
				if int(si) >= f.firstGlobal {
					if d, ok := unknownDefs[f.symName(raw)]; ok {
						x := d.f.symShndx(d.i, d.f.sym(d.i))
						mark(d.f.sections[x])
					}
					continue
				}
				x := f.symShndx(int(si), raw)
				if x < uint32(len(f.sections)) && f.sections[x] != nil {
					mark(f.sections[x])
				}
			}
		}
		visit(s, 0, s.nrelocs())
		for _, fi := range s.fdes {
			fd := &f.fdeList[fi]
			visit(f.ehFrame, int(fd.relBegin)+1, int(fd.relEnd))
		}
	}
	for _, s := range p.newSecs {
		f := s.file
		for i := max(f.firstGlobal, 1); i < f.nsyms; i++ {
			raw := f.sym(i)
			if x := f.symShndx(i, raw); x < uint32(len(f.sections)) && f.sections[x] == s {
				p.defs[f.symName(raw)] = defRef{f, i}
			}
		}
		if keptSection(s) {
			return noPatch("new section %s needs to be a GC root", s.name)
		}
		p.fdeDirty[s] = true
	}
	return nil
}

// secAddrOf is the current address of state section id.
func (p *patcher) secAddrOf(id int32) uint64 {
	if s := p.secC[id]; s != nil {
		return p.sm.outs[s.out].addr + s.off
	}
	return p.sm.outs[p.sm.secOut(int(id))].addr + p.sm.secOff(int(id))
}

// resolve builds the symbols the changed and new sections refer to and
// checks that the previous link's slots cover their needs.
func (p *patcher) resolve() error {
	l := p.l
	sm := p.sm
	// Definitions in changed and new sections.
	for name, d := range p.defs {
		raw := d.f.sym(d.i)
		bind := elf.ST_BIND(raw[4])
		vis := raw[5] & 3
		id := sm.lookupSym(name)
		var ss *stSym
		if id >= 0 {
			ss = p.sym(id)
			switch {
			case ss.flags&sfUndef != 0 && ss.flags&sfImported == 0 && ss.dyn < 0 && ss.got < 0 && ss.plt < 0 &&
				ss.tlsgd < 0 && ss.gottp < 0 && ss.tlsdesc < 0:
				// Removed by an earlier patch, defined again.
				p.fresh[id] = true
			case ss.flags&sfDefined == 0 || ss.sec < 0:
				return noPatch("symbol %s changes from imported or fixed to defined", name)
			case p.changed[ss.sec] == nil && !p.removed[ss.sec]:
				return noPatch("duplicate definition of %s", name)
			}
		} else if l.o.mode == modeShared && vis == uint8(elf.STV_DEFAULT) && bind != elf.STB_LOCAL {
			return noPatch("new exported symbol %s", name)
		}
		x := d.f.symShndx(d.i, raw)
		s := &Symbol{name: name, id: id, file: d.f, esym: int32(d.i), sec: d.f.sections[x], value: le.Uint64(raw[8:]),
			size: le.Uint64(raw[16:]), typ: elf.ST_TYPE(raw[4]), bind: uint8(bind), vis: vis, rank: rankStrong,
			gotIdx: -1, pltIdx: -1, tlsgdIdx: -1, gottpIdx: -1, tlsdescIdx: -1, dynIdx: -1, symtabIdx: -1, refStrong: true}
		if bind == elf.STB_WEAK {
			s.rank = rankWeak
		}
		if id < 0 {
			// A new symbol: give it its state id now, so that sites
			// recorded against it can be found.
			nid, err := sm.appendSym(&stSym{name: name, sec: -1, got: -1, plt: -1, tlsgd: -1, gottp: -1, tlsdesc: -1, dyn: -1, symtab: -1})
			if err != nil {
				return noPatch("link state tables are full")
			}
			s.id = nid
			p.fresh[nid] = true
		}
		if ss != nil {
			s.gotIdx, s.pltIdx, s.tlsgdIdx, s.gottpIdx, s.tlsdescIdx, s.dynIdx, s.symtabIdx = ss.got, ss.plt, ss.tlsgd, ss.gottp, ss.tlsdesc, ss.dyn, ss.symtab
			s.exported = ss.flags&sfExported != 0
			if s.dynIdx >= 0 && !s.exported {
				return noPatch("symbol %s changes from imported to defined", name)
			}
		}
		p.syms[name] = s
	}
	// Globals defined in removed sections must not stay referenced or exported.
	if len(p.removed) > 0 {
		for id := range sm.nSyms() {
			sec, _, _, _ := sm.symSecValue(id)
			if sec < 0 || !p.removed[sec] {
				continue
			}
			ss := p.sym(int32(id))
			if _, ok := p.defs[ss.name]; !ok {
				if ss.dyn >= 0 || ss.got >= 0 || ss.plt >= 0 || ss.tlsgd >= 0 || ss.gottp >= 0 || ss.tlsdesc >= 0 {
					return noPatch("removed symbol %s has dynamic or GOT entries", ss.name)
				}
			}
		}
	}
	// Symbols of every object for the sections that will be relocated.
	var todo []*section
	for _, s := range p.changed {
		todo = append(todo, s)
	}
	todo = append(todo, p.newSecs...)
	for s := range p.fdeDirty {
		if s.pid != 0 && p.changed[s.pid-1] == nil {
			todo = append(todo, s)
		}
	}
	for _, s := range todo {
		f := s.file
		if f.syms == nil {
			f.syms = make([]*Symbol, f.nsyms)
		}
		bind := func(rs *section, from, to int) error {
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
		if err := bind(s, 0, s.nrelocs()); err != nil {
			return err
		}
		for _, fi := range s.fdes {
			fd := &f.fdeList[fi]
			if err := bind(f.ehFrame, int(fd.relBegin), int(fd.relEnd)); err != nil {
				return err
			}
			c := &f.cies[fd.cie]
			if err := bind(f.ehFrame, int(c.relBegin), int(c.relEnd)); err != nil {
				return err
			}
		}
	}
	// Slot needs of the rewritten sections must be met by the existing
	// GOT, PLT and dynamic symbol table.
	p.setupOut()
	for _, s := range p.changed {
		if err := p.scan(s); err != nil {
			return err
		}
	}
	for _, s := range p.newSecs {
		if err := p.scan(s); err != nil {
			return err
		}
	}
	return nil
}

// setupOut gives relocate the synthesized addresses it uses.
func (p *patcher) setupOut() {
	h := p.sm.h
	l := p.l
	l.out.gotSec = &outSection{addr: h.gotAddr}
	l.out.plt = &outSection{addr: h.pltAddr}
	if h.gotBase != 0 {
		l.out.gotPlt = &outSection{addr: h.gotBase}
	}
	l.out.tlsStart, l.out.tp, l.out.tlsldIdx = h.tlsStart, h.tp, int(h.tlsldIdx)
}

func (p *patcher) scan(s *section) error {
	l := p.l
	if err := l.scanSection(s); err != nil {
		return noPatch("%v", err)
	}
	if l.out.needTLSLD.Load() && p.sm.h.tlsldIdx < 0 {
		return noPatch("new local-dynamic TLS access")
	}
	if l.out.needGOTSym.Load() && p.sm.h.gotBase == 0 {
		return noPatch("new _GLOBAL_OFFSET_TABLE_ reference")
	}
	f := s.file
	for i := range s.nrelocs() {
		_, si, _, _ := s.rela(i)
		t := f.symAt(si)
		if t == nil {
			continue
		}
		n := t.needs.Load()
		switch {
		case n&needCopy != 0 && !t.copyRel, n&needCanonical != 0 && t.pltIdx < 0:
			return noPatch("%s needs a new copy relocation or canonical PLT entry", t.name)
		case n&needGOT != 0 && t.gotIdx < 0, n&needTLSGD != 0 && t.tlsgdIdx < 0,
			n&needGOTTP != 0 && t.gottpIdx < 0, n&needTLSDESC != 0 && t.tlsdescIdx < 0:
			return noPatch("%s needs a new GOT entry", t.name)
		case n&needPLT != 0 && t.pltIdx < 0:
			return noPatch("%s needs a new PLT entry", t.name)
		case n&needDynsym != 0 && l.isPreemptible(t) && t.dynIdx < 0:
			return noPatch("%s needs a new dynamic symbol", t.name)
		}
	}
	l.countDynRelocs([]*section{s})
	return nil
}

// symbolFor materializes symbol index si of f for relocation.
func (p *patcher) symbolFor(f *objFile, si int) (*Symbol, error) {
	raw := f.sym(si)
	if si >= f.firstGlobal {
		name := f.symName(raw)
		if s := p.syms[name]; s != nil {
			return s, nil
		}
		id := p.sm.lookupSym(name)
		if id < 0 {
			return nil, noPatch("new symbol reference %s", name)
		}
		ss := p.sym(id)
		if ss.sec >= 0 && p.removed[ss.sec] {
			return nil, noPatch("%s was defined in a removed section", name)
		}
		s := &Symbol{name: name, id: id, patched: true, pFlags: ss.flags, typ: elf.SymType(ss.typ), size: ss.size,
			gotIdx: ss.got, pltIdx: ss.plt, tlsgdIdx: ss.tlsgd, gottpIdx: ss.gottp, tlsdescIdx: ss.tlsdesc, dynIdx: ss.dyn, symtabIdx: ss.symtab,
			abs: ss.flags&sfAbs != 0, copyRel: ss.flags&sfCopy != 0, exported: ss.flags&sfExported != 0, rank: rankNone}
		if ss.flags&sfWeakUndef != 0 {
			s.refWeak = true
		} else {
			s.refStrong = true
		}
		if ss.flags&sfHidden != 0 {
			s.vis = uint8(elf.STV_HIDDEN)
		}
		s.pSec = ss.sec
		if ss.sec >= 0 {
			s.pAddr = p.secAddrOf(ss.sec) + ss.value
		} else {
			s.pAddr = ss.addr
		}
		p.syms[name] = s
		return s, nil
	}
	x := f.symShndx(si, raw)
	s := &Symbol{local: true, file: f, esym: int32(si), typ: elf.ST_TYPE(raw[4]), bind: uint8(elf.STB_LOCAL),
		value: le.Uint64(raw[8:]), size: le.Uint64(raw[16:]), gotIdx: -1, pltIdx: -1, tlsgdIdx: -1, gottpIdx: -1, tlsdescIdx: -1, dynIdx: -1}
	switch {
	case x == shnAbs:
		s.abs = true
	case x < uint32(len(f.sections)) && f.sections[x] != nil && f.sections[x].live:
		s.sec = f.sections[x]
	default:
		return nil, noPatch("%s: local symbol %d in a section that is not part of the output", f.name, si)
	}
	return s, nil
}

// alloc takes size bytes aligned to align from the free space of output
// section out.
func (p *patcher) alloc(out int32, size, align uint64) (uint64, bool) {
	size = max(size, 1)
	free := p.sm.free
	for i := range free {
		fs := &p.sm.free[i]
		if fs.out != out {
			continue
		}
		a := alignUp(p.sm.outs[out].addr+fs.off, align) - p.sm.outs[out].addr
		if a+size > fs.off+fs.size {
			continue
		}
		// Split: [fs.off, a) stays free, [a+size, end) stays free.
		end := fs.off + fs.size
		fs.size = a - fs.off
		if end > a+size {
			p.sm.free = append(p.sm.free, stSpan{out: out, off: a + size, size: end - (a + size)})
		}
		return a, true
	}
	return 0, false
}

func (p *patcher) free(out int32, off, size uint64) {
	if size > 0 {
		p.sm.free = append(p.sm.free, stSpan{out: out, off: off, size: size})
	}
}

// place assigns the changed and new sections their place.
func (p *patcher) place() error {
	for _, id := range p.sortedRemoved() {
		ss := p.sec(id)
		p.free(ss.out, ss.off, ss.slot)
	}
	for _, id := range p.sortedChanged() {
		s := p.changed[id]
		ss := p.sec(id)
		if s.size <= ss.slot {
			continue
		}
		p.free(ss.out, ss.off, ss.slot)
		p.prevOff[id] = ss.off
		off, ok := p.alloc(ss.out, s.size, s.align)
		if !ok {
			return noPatch("no slack left in %s", p.sm.outs[ss.out].name)
		}
		ss.off, ss.slot = off, s.size
		s.offset = off
	}
	for _, s := range p.newSecs {
		name := outName(s)
		out := int32(-1)
		for i, o := range p.sm.outs {
			if o.name == name && o.nobits == (s.typ == uint32(elf.SHT_NOBITS)) && p.movableOut(int32(i)) {
				out = int32(i)
				break
			}
		}
		if out < 0 || s.flags&uint64(elf.SHF_TLS) != 0 {
			return noPatch("new section %s has no movable output section", s.name)
		}
		off, ok := p.alloc(out, s.size, s.align)
		if !ok {
			return noPatch("no slack left in %s", name)
		}
		rec := &stSec{obj: uint32(s.file.ordinal), key: s.key, out: out, off: off, size: s.size, slot: max(s.size, 1)}
		id, err := p.sm.appendSec(rec)
		if err != nil {
			return noPatch("link state tables are full")
		}
		p.secC[id] = rec
		s.pid = id + 1
		s.out = p.stubs[out]
		s.offset = off
		s.movable = true
		p.changed[id] = s
	}
	return nil
}

func (p *patcher) sortedRemoved() []int32 {
	ids := make([]int32, 0, len(p.removed))
	for id := range p.removed {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

func (p *patcher) sortedChanged() []int32 {
	ids := make([]int32, 0, len(p.changed))
	for id := range p.changed {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// write patches the output file in place (or, while the output is being
// executed, a copy renamed into place) and commits the state.
func (p *patcher) write() error {
	o := p.l.o
	target := o.output
	fh, err := os.OpenFile(target, os.O_RDWR, 0)
	renamed := false
	if errors.Is(err, syscall.ETXTBSY) {
		target = o.output + ".gorustc-link-tmp"
		if err := copyFile(o.output, target); err != nil {
			return err
		}
		renamed = true
		fh, err = os.OpenFile(target, os.O_RDWR, 0)
	}
	if err != nil {
		return err
	}
	defer fh.Close()
	fi, err := fh.Stat()
	if err != nil {
		return err
	}
	buf, err := syscall.Mmap(int(fh.Fd()), 0, int(fi.Size()), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return err
	}
	werr := p.apply(buf)
	if err := syscall.Munmap(buf); err != nil && werr == nil {
		werr = err
	}
	if werr != nil {
		if renamed {
			os.Remove(target)
		}
		return werr
	}
	if err := fh.Close(); err != nil {
		return err
	}
	if renamed {
		if err := os.Rename(target, o.output); err != nil {
			return err
		}
	}
	// Touch the output so its stamp changes even within one mtime tick.
	stamp, ok := stampOf(o.output)
	if !ok {
		return linkErrorf("cannot stat %s", o.output)
	}
	p.sm.h.output = stamp
	return p.commit()
}

// commit writes the touched records and the header back into the state.
func (p *patcher) commit() error {
	sm := p.sm
	for id, s := range p.secC {
		if err := sm.setSec(int(id), s); err != nil {
			return err
		}
	}
	for id, s := range p.symC {
		sm.setSym(int(id), s)
	}
	if err := sm.appendSites(p.sites); err != nil {
		return err
	}
	return sm.commit()
}

func copyFile(from, to string) error {
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	os.Remove(to)
	dst, err := os.OpenFile(to, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o777)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}

// apply writes the changes into buf, the mapped output.
func (p *patcher) apply(buf []byte) error {
	l := p.l
	sm := p.sm
	h := sm.h
	relaOff := uint64(0)
	relaCap := uint32(0)
	if h.relaOut >= 0 {
		ro := &sm.outs[h.relaOut]
		relaOff = ro.off
		relaCap = uint32(ro.capa / 24)
	}
	ids := p.sortedChanged()
	// Removed sections: free their dynamic relocations.
	for _, id := range p.sortedRemoved() {
		ss := p.sec(id)
		clear(buf[relaOff+uint64(ss.relaBase)*24 : relaOff+uint64(ss.relaBase+ss.relaCap)*24])
		ss.dead = true
		ss.relaCount = 0
	}
	// Dynamic relocation ranges, decided before anything is written.
	for _, id := range ids {
		s, ss := p.changed[id], p.sec(id)
		if s.dynRelocs > ss.relaCap {
			if h.relaUsed+s.dynRelocs > relaCap {
				return noPatch("no slack left in .rela.dyn")
			}
			clear(buf[relaOff+uint64(ss.relaBase)*24 : relaOff+uint64(ss.relaBase+ss.relaCap)*24])
			ss.relaBase, ss.relaCap = h.relaUsed, s.dynRelocs
			h.relaUsed += s.dynRelocs
		}
		ss.relaCount = s.dynRelocs
	}
	// Symbol addresses before the move, for the sites.
	oldAddr := map[int32]uint64{}
	for _, s := range p.syms {
		if s.patched || p.fresh[s.id] {
			continue
		}
		ss := p.sym(s.id)
		old := ss.addr
		if ss.sec >= 0 {
			old = p.secAddrOf0(ss.sec) + ss.value
		}
		oldAddr[s.id] = old
	}
	// Contents and relocations of the rewritten sections.
	ih := newIdentityHasher()
	for _, id := range ids {
		s, ss := p.changed[id], p.sec(id)
		ss.size = s.size
		ss.slot = max(ss.slot, s.size)
		ss.hash = ih.stateHash(s)
		if s.typ == uint32(elf.SHT_NOBITS) {
			continue
		}
		fo := s.out.offset + s.offset
		dst := buf[fo : fo+s.size]
		copy(dst, s.data)
		if tail := buf[fo+s.size : fo+ss.slot]; len(tail) > 0 {
			fill := byte(0)
			if s.flags&uint64(elf.SHF_EXECINSTR) != 0 {
				fill = 0xcc
			}
			for i := range tail {
				tail[i] = fill
			}
		}
		rela := buf[relaOff+uint64(ss.relaBase)*24 : relaOff+uint64(ss.relaBase+ss.relaCap)*24]
		clear(rela)
		rec := &recorder{owner: id}
		if err := l.relocate(s, dst, s.addr(), 0, s.nrelocs(), 0, rela, &relocCtx{rec: rec, fileBase: fo, relaBase: int32(ss.relaBase)}); err != nil {
			return err
		}
		if rec.unpatchable != "" {
			return noPatch("%s", rec.unpatchable)
		}
		p.sites = append(p.sites, rec.sites...)
	}
	// Units with local linkage are found by name in later patches.
	for _, id := range ids {
		s := p.changed[id]
		if !s.hasUHash || s.file.f0LocalUnit(s) < 0 {
			continue
		}
		if sid := sm.lookupSym(s.key); sid >= 0 {
			rec := p.sym(sid)
			rec.flags, rec.sec, rec.value, rec.size = sfDefined|sfHidden, id, 0, s.size
		} else if _, err := sm.appendSym(&stSym{name: s.key, flags: sfDefined | sfHidden, sec: id, size: s.size,
			got: -1, plt: -1, tlsgd: -1, gottp: -1, tlsdesc: -1, dyn: -1, symtab: -1}); err != nil {
			return err
		}
	}
	// Symbols defined by the rewritten sections.
	for _, s := range p.syms {
		if s.patched {
			continue
		}
		if !p.fresh[s.id] && oldAddr[s.id] != l.symAddr(s) {
			p.moved[s.id] = true
		}
		ss := p.sym(s.id)
		ss.flags = sfDefined
		if s.vis == uint8(elf.STV_HIDDEN) || s.vis == uint8(elf.STV_INTERNAL) {
			ss.flags |= sfHidden
		}
		if s.exported {
			ss.flags |= sfExported
		}
		ss.typ, ss.sec, ss.value, ss.size = uint8(s.typ), s.sec.pid-1, s.value, s.size
	}
	// Recorded sites: drop those of rewritten owners, re-apply those whose
	// target moved. Per-section and per-symbol flags keep the scan to a
	// few loads per site.
	const (
		fChanged = 1 << iota
		fRemoved
		fFDEDirty
	)
	secFlags := make([]uint8, sm.nSecs())
	for _, id := range ids {
		secFlags[id] |= fChanged
	}
	for id := range p.removed {
		secFlags[id] |= fRemoved
	}
	for s := range p.fdeDirty {
		if s.pid > 0 {
			secFlags[s.pid-1] |= fFDEDirty
		}
	}
	symMoved := make([]bool, sm.nSyms())
	for id := range p.moved {
		symMoved[id] = true
	}
	symSec := func(id int32) int32 {
		if s := p.symC[id]; s != nil {
			return s.sec
		}
		return int32(le.Uint32(sm.rec(tSyms, int(id))[12:]))
	}
	for i := range sm.nSites() {
		r := sm.rec(tSites, i)
		if r[4] == 0 {
			continue
		}
		rawOwner := int32(le.Uint32(r))
		if rawOwner >= 0 {
			of := secFlags[rawOwner&^fdeOwner]
			if rawOwner&fdeOwner == 0 && of&(fChanged|fRemoved) != 0 || rawOwner&fdeOwner != 0 && of&(fFDEDirty|fRemoved) != 0 {
				sm.dropSite(i)
				continue
			}
		}
		tgtSym := int32(le.Uint32(r[8:]))
		tsec := int32(le.Uint32(r[12:]))
		if tgtSym >= 0 {
			tsec = symSec(tgtSym)
		}
		var tf uint8
		if tsec >= 0 {
			tf = secFlags[tsec]
		}
		if tf == 0 && (tgtSym < 0 || !symMoved[tgtSym]) {
			continue
		}
		x := sm.site(i)
		if tf&fRemoved != 0 && (x.tgtSym < 0 || p.syms[p.sym(x.tgtSym).name] == nil) {
			if x.kind == siteSymtab {
				// The symbol is gone: its .symtab entry becomes 0.
				le.PutUint64(buf[x.fileOff:], 0)
				sm.dropSite(i)
				continue
			}
			return noPatch("a kept reference targets a removed section")
		}
		if tf&fChanged != 0 || x.tgtSym >= 0 && symMoved[x.tgtSym] {
			S, Z := p.siteTarget(&x)
			applySite(buf, &x, S, Z, h.gotBase, relaOff)
		}
	}
	if err := p.patchEhFrame(buf); err != nil {
		return err
	}
	// Symbols of removed sections that nothing defines any more.
	if len(p.removed) > 0 {
		for id := range sm.nSyms() {
			sec, _, _, _ := sm.symSecValue(id)
			if sec >= 0 && p.removed[sec] {
				ss := p.sym(int32(id))
				if _, ok := p.defs[ss.name]; !ok {
					ss.flags &^= sfDefined
					ss.flags |= sfUndef
					ss.sec = -1
				}
			}
		}
	}
	return nil
}

// secAddrOf0 is the address state section id had before this patch.
func (p *patcher) secAddrOf0(id int32) uint64 {
	if off, ok := p.prevOff[id]; ok {
		return p.sm.outs[p.secOut(id)].addr + off
	}
	return p.secAddrOf(id)
}

func (p *patcher) secByID(id int32) *section {
	if s := p.changed[id]; s != nil {
		return s
	}
	return p.byID[id]
}

// siteTarget returns the current address and size of a site's target.
func (p *patcher) siteTarget(x *site) (uint64, uint64) {
	if x.tgtSym >= 0 {
		var sec int32
		var value, addr, size uint64
		if s := p.symC[x.tgtSym]; s != nil {
			sec, value, addr, size = s.sec, s.value, s.addr, s.size
		} else {
			sec, value, addr, size = p.sm.symSecValue(int(x.tgtSym))
		}
		if sec >= 0 {
			return p.secAddrOf(sec) + value, size
		}
		return addr, size
	}
	return p.secAddrOf(x.tgtSec) + x.tgtOff, 0
}

// patchEhFrame rewrites the FDEs of rewritten sections (and of sections
// whose unwind information changed), tombstones those of removed
// sections and rebuilds the .eh_frame_hdr search table.
func (p *patcher) patchEhFrame(buf []byte) error {
	l := p.l
	sm := p.sm
	h := sm.h
	if len(p.fdeDirty) == 0 && len(p.removed) == 0 {
		return nil
	}
	if h.ehOut < 0 || h.hdrOut < 0 {
		for s := range p.fdeDirty {
			if len(s.fdes) > 0 {
				return noPatch("output has no .eh_frame")
			}
		}
		return nil
	}
	eo, ho := &sm.outs[h.ehOut], &sm.outs[h.hdrOut]
	eh := buf[eo.off : eo.off+eo.capa]
	hdr := buf[ho.off : ho.off+ho.capa]
	gone := map[uint64]bool{} // addresses of FDEs that no longer describe anything
	tomb := func(f stFDE) {
		le.PutUint32(eh[f.off+12:], 0) // empty address range
		gone[eo.addr+uint64(f.off)] = true
	}
	for _, id := range p.sortedRemoved() {
		ss := p.sec(id)
		for _, f := range ss.fdes {
			tomb(f)
		}
		ss.fdes = nil
	}
	type entry struct{ pc, fde uint64 }
	var added []entry
	dirty := make([]*section, 0, len(p.fdeDirty))
	for s := range p.fdeDirty {
		dirty = append(dirty, s)
	}
	sort.Slice(dirty, func(i, j int) bool { return dirty[i].pid < dirty[j].pid })
	ih := newIdentityHasher()
	for _, s := range dirty {
		f := s.file
		ss := p.sec(s.pid - 1)
		var need uint32
		for _, fi := range s.fdes {
			need += f.fdeList[fi].size
		}
		var oldSize uint32
		for _, fd := range ss.fdes {
			oldSize += fd.size
		}
		base := uint32(0)
		if len(ss.fdes) > 0 && need == oldSize && contiguous(ss.fdes) {
			base = ss.fdes[0].off
			for _, fd := range ss.fdes {
				gone[eo.addr+uint64(fd.off)] = true
			}
		} else {
			for _, fd := range ss.fdes {
				tomb(fd)
			}
			if uint64(h.ehUsed)+uint64(need)+4 > eo.capa {
				return noPatch("no slack left in .eh_frame")
			}
			base = h.ehUsed
			h.ehUsed += need
		}
		ss.fdes = ss.fdes[:0]
		rec := &recorder{owner: (s.pid - 1) | fdeOwner}
		off := base
		for _, fi := range s.fdes {
			fd := &f.fdeList[fi]
			c := &f.cies[fd.cie]
			coff, err := p.cieFor(eh, f, c, ih)
			if err != nil {
				return err
			}
			dst := eh[off : off+fd.size]
			copy(dst, f.ehFrame.data[fd.off:fd.off+fd.size])
			le.PutUint32(dst[4:], off+4-coff)
			if err := l.relocate(f.ehFrame, dst, eo.addr+uint64(off), int(fd.relBegin), int(fd.relEnd), uint64(fd.off), nil,
				&relocCtx{rec: rec, fileBase: eo.off + uint64(off)}); err != nil {
				return err
			}
			_, si, _, add := f.ehFrame.rela(int(fd.relBegin))
			added = append(added, entry{l.symAddr(f.symAt(si)) + uint64(add), eo.addr + uint64(off)})
			ss.fdes = append(ss.fdes, stFDE{off: off, size: fd.size})
			off += fd.size
		}
		p.sites = append(p.sites, rec.sites...)
		if len(s.fdes) > 0 {
			ss.fdeHash = ih.fdeHash(s)
		} else {
			ss.fdeHash = [16]byte{}
		}
	}
	// Keep the terminator after the used part.
	le.PutUint32(eh[h.ehUsed:], 0)
	sm.outs[h.ehOut].size = uint64(h.ehUsed) + 4
	// Search table: drop replaced entries, merge the new ones in order.
	sort.Slice(added, func(i, j int) bool { return added[i].pc < added[j].pc })
	n := int(le.Uint32(hdr[8:]))
	if uint64(12+(n+len(added))*8) > ho.capa {
		return noPatch("no slack left in .eh_frame_hdr")
	}
	old := make([]entry, 0, n)
	for i := range n {
		e := entry{ho.addr + uint64(int64(int32(le.Uint32(hdr[12+i*8:])))), ho.addr + uint64(int64(int32(le.Uint32(hdr[16+i*8:]))))}
		if !gone[e.fde] {
			old = append(old, e)
		}
	}
	k, a := 0, 0
	for k < len(old) || a < len(added) {
		var e entry
		if a >= len(added) || k < len(old) && old[k].pc <= added[a].pc {
			e = old[k]
			k++
		} else {
			e = added[a]
			a++
		}
		i := k + a - 1
		le.PutUint32(hdr[12+i*8:], uint32(e.pc-ho.addr))
		le.PutUint32(hdr[16+i*8:], uint32(e.fde-ho.addr))
	}
	le.PutUint32(hdr[8:], uint32(len(old)+len(added)))
	return nil
}

func contiguous(fs []stFDE) bool {
	for i := 1; i < len(fs); i++ {
		if fs[i].off != fs[i-1].off+fs[i-1].size {
			return false
		}
	}
	return true
}

// cieFor returns the offset in .eh_frame of a CIE equal to c, appending
// it if the output has none.
func (p *patcher) cieFor(eh []byte, f *objFile, c *cieRecord, ih *identityHasher) (uint32, error) {
	sm := p.sm
	h := ih.cieHash(f, c)
	for _, x := range sm.cies {
		if x.hash == h {
			return x.off, nil
		}
	}
	eo := &sm.outs[sm.h.ehOut]
	if uint64(sm.h.ehUsed)+uint64(c.size)+4 > eo.capa {
		return 0, noPatch("no slack left in .eh_frame")
	}
	off := sm.h.ehUsed
	dst := eh[off : off+c.size]
	copy(dst, f.ehFrame.data[c.off:c.off+c.size])
	rec := &recorder{owner: -1}
	if err := p.l.relocate(f.ehFrame, dst, eo.addr+uint64(off), int(c.relBegin), int(c.relEnd), uint64(c.off), nil,
		&relocCtx{rec: rec, fileBase: eo.off + uint64(off)}); err != nil {
		return 0, err
	}
	p.sites = append(p.sites, rec.sites...)
	sm.h.ehUsed += c.size
	sm.cies = append(sm.cies, stCIE{hash: h, off: off})
	return off, nil
}

// keyUnit is unitOfKey on the bytes of a key.
func keyUnit(k []byte) []byte {
	if i := bytes.IndexByte(k, 0); i >= 0 {
		return k[:i]
	}
	return k
}
