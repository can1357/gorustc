package linker

import (
	"debug/elf"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/backend"
)

// Symbol is a symbol of the link: a global name resolved across inputs,
// or a local symbol of one object.
type Symbol struct {
	name string
	id   int32 // index in linker.symList (globals)

	// Definition in an object (file != nil), a shared library (dso != nil)
	// or by the linker (synth != synthNone).
	file    *objFile
	esym    int32
	sec     *section
	value   uint64
	size    uint64
	typ     elf.SymType
	bind    uint8
	vis     uint8 // most constraining visibility seen
	rank    uint8 // definition strength: rankStrong < rankWeak < rankCommon < rankNone
	align   uint64
	dso     *dsoFile
	dsoSym  int32
	synth   synthKind
	synthOS *outSection // section of __start_/__stop_ symbols

	local     bool
	abs       bool
	discarded bool // defined in a section that is not part of the output

	refStrong bool // a strong undefined reference exists in a live object
	refWeak   bool
	queued    bool

	exported bool // in .dynsym as a definition
	needs    atomic.Uint32

	gotIdx     int32 // -1: none
	pltIdx     int32
	tlsgdIdx   int32
	tlsdescIdx int32
	gottpIdx   int32
	dynIdx     int32
	verIdx     uint16
	copyAddr   uint64
	copyRel    bool
	copyAlias  bool // shares the copy of another symbol
	symtabIdx  int32

	// A symbol of a patch that the previous link resolved: its flags
	// (sf*) and address come from the link state.
	patched bool
	pFlags  uint16
	pAddr   uint64
	pSec    int32 // defining movable section in the state, -1
}

const (
	rankStrong uint8 = iota
	rankWeak
	rankCommon
	rankNone
)

// Relocation-driven needs of a symbol.
const (
	needGOT uint32 = 1 << iota
	needPLT
	needTLSGD
	needGOTTP
	needCopy
	needDynsym    // referenced by a dynamic relocation
	needTLSDESC   // a TLS descriptor
	needCanonical // an executable takes the address of an imported function: its PLT slot is its address
)

type synthKind uint8

const (
	synthNone synthKind = iota
	synthGOT
	synthDynamic
	synthEhdr
	synthStart // __start_<sec>
	synthStop
	synthInitArrayStart
	synthInitArrayEnd
	synthFiniArrayStart
	synthFiniArrayEnd
	synthPreinitArrayStart
	synthPreinitArrayEnd
	synthEnd
	synthEdata
	synthEtext
	synthBssStart
	synthEhFrameHdr
	synthZero // __rela_iplt_start/end (no IRELATIVE relocations), weak undefined resolved to 0
	synthDSOHandle
	synthTLSModuleBase
)

// dynName is the name of s in .dynsym: without a `@version` suffix.
func (s *Symbol) dynName() string {
	if i := strings.IndexByte(s.name, '@'); i > 0 {
		return s.name[:i]
	}
	return s.name
}

func (s *Symbol) isUndefined() bool {
	if s.patched {
		return s.pFlags&sfUndef != 0
	}
	return s.file == nil && s.dso == nil && s.synth == synthNone && !s.local
}

// isImported reports whether references to s are resolved at run time by
// the dynamic loader.
func (l *linker) isImported(s *Symbol) bool {
	if s.patched {
		return s.pFlags&sfImported != 0
	}
	if s.local || s.file != nil || s.synth != synthNone || s.copyRel {
		return false
	}
	if s.dso != nil {
		return true
	}
	// Undefined: weak references stay dynamic so the loader can bind them;
	// in a shared object every undefined symbol is imported.
	return s.vis == uint8(elf.STV_DEFAULT)
}

// isPreemptible reports whether references to s must go through the
// dynamic symbol table.
func (l *linker) isPreemptible(s *Symbol) bool {
	if s.patched {
		return s.pFlags&sfPreemptible != 0
	}
	if l.isImported(s) {
		return true
	}
	return l.o.mode == modeShared && s.file != nil && s.exported && !s.local &&
		s.vis == uint8(elf.STV_DEFAULT) && !l.o.bsymbolic
}

// lazyRef is an archive member that defines a symbol.
type lazyRef struct {
	ar       *archiveInput
	member   int
	priority int
}

// archiveInput is an archive of the link line.
type archiveInput struct {
	a        *archive
	priority int
	files    []*objFile // extracted members by member index
}

type linker struct {
	o      *options
	mapped []*mappedFile

	objs     []*objFile // live objects in priority order of loading
	dsos     []*dsoFile
	dsoPaths map[string]*dsoFile
	arPaths  map[string]*archiveInput
	symtab   map[string]*Symbol
	symList  []*Symbol
	lazy     map[string]lazyRef
	comdats  map[string]*objFile
	queue    []*Symbol
	priority int

	vscript *versionScript

	localNeedsMu sync.Mutex
	localNeeds   []*Symbol // local symbols with GOT/TLS needs

	out outputState

	liveRelocSecs []*section

	direct        []*objFile // command-line objects, in order
	gotRec        *recorder  // sites in synthesized sections (GOT, .dynsym, .symtab)
	sites         []site
	unpatchable   string // why this output cannot be patched (incremental links)
	optsHash      [32]byte
	args          []string
	dir           string
	units         []*backend.Unit
	delta         *Delta
	patchTimings  []Timing
	allowUndef    []string
	tempDir       string // Config.TempDir
	patching      bool
	undefMu       sync.Mutex
	undefs        map[UndefinedRef]bool
	stampPaths    []string // inputs other than command-line objects
	slab          []Symbol // allocation of interned symbols
	symtabLocals  []*Symbol
	symtabGlobals []*Symbol
}

func (l *linker) intern(name string) *Symbol {
	if s := l.symtab[name]; s != nil {
		return s
	}
	if len(l.slab) == 0 {
		l.slab = make([]Symbol, 1024)
	}
	s := &l.slab[0]
	l.slab = l.slab[1:]
	*s = Symbol{name: name, rank: rankNone, esym: -1, gotIdx: -1, pltIdx: -1, tlsgdIdx: -1, gottpIdx: -1, tlsdescIdx: -1, dynIdx: -1}
	l.symtab[name] = s
	s.id = int32(len(l.symList))
	l.symList = append(l.symList, s)
	return s
}

// load opens every input of the command line in order.
func (l *linker) load() error {
	l.symtab = make(map[string]*Symbol, 1<<14)
	l.lazy = map[string]lazyRef{}
	l.comdats = map[string]*objFile{}
	l.dsoPaths = map[string]*dsoFile{}
	l.arPaths = map[string]*archiveInput{}
	var objs []*objFile
	var pending []*pendingObj
	var unitObj *objFile
	if l.units != nil {
		f, err := unitObject(l.units, l.nextPriority())
		if err != nil {
			return err
		}
		unitObj = f
	}
	for _, in := range l.o.inputs {
		if err := l.loadInput(in, &pending, 0); err != nil {
			return err
		}
	}
	// Parse command-line objects in parallel.
	var wg sync.WaitGroup
	errs := make([]error, len(pending))
	sem := make(chan struct{}, runtime.GOMAXPROCS(0))
	for i, p := range pending {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			p.f, errs[i] = parseObject(p.name, p.data, p.priority)
		}()
	}
	wg.Wait()
	if err := firstErr(errs); err != nil {
		return err
	}
	if unitObj != nil {
		unitObj.ordinal = 0
		objs = append(objs, unitObj)
		l.direct = append(l.direct, unitObj)
	}
	for _, p := range pending {
		objs = append(objs, p.f)
		if p.direct {
			p.f.ordinal = len(l.direct)
			l.direct = append(l.direct, p.f)
		} else {
			p.f.ordinal = -1
		}
	}
	l.objs = objs
	if l.o.incremental {
		direct := map[string]bool{}
		for _, f := range l.direct {
			direct[f.name] = true
		}
		for _, m := range l.mapped {
			if !direct[m.path] {
				l.stampPaths = append(l.stampPaths, m.path)
			}
		}
		l.optsHash = optionsHash(l.args, l.dir, l.tempDir, direct)
	}
	if l.o.versionScript != "" {
		data, err := os.ReadFile(l.o.versionScript)
		if err != nil {
			return err
		}
		if l.vscript, err = parseVersionScript(l.o.versionScript, data); err != nil {
			return err
		}
	}
	return nil
}

func firstErr(errs []error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

type pendingObj struct {
	name     string
	data     []byte
	priority int
	direct   bool // named on the command line (not an archive member)
	f        *objFile
}

func (l *linker) nextPriority() int {
	l.priority += 1 << 20
	return l.priority
}

func (l *linker) loadInput(in inputSpec, pending *[]*pendingObj, depth int) error {
	if depth > 8 {
		return linkErrorf("linker scripts nested too deeply at %s", in.path)
	}
	path := in.path
	if in.lib {
		p, ok := findLib(l.o.searchDirs, in.path, in.verbatim, in.static)
		if !ok {
			return linkErrorf("unable to find library -l%s", in.path)
		}
		path = p
	}
	if d := l.dsoPaths[path]; d != nil {
		if !in.asNeeded {
			d.asNeeded = false
		}
		return nil
	}
	if l.arPaths[path] != nil {
		return nil
	}
	m, err := openFile(path)
	if err != nil {
		return err
	}
	l.mapped = append(l.mapped, m)
	switch classify(m.data) {
	case kindObject:
		*pending = append(*pending, &pendingObj{name: path, data: m.data, priority: l.nextPriority(), direct: true})
	case kindDSO:
		d, err := parseDSO(path, m.data, l.nextPriority())
		if err != nil {
			return err
		}
		d.asNeeded = in.asNeeded
		l.dsoPaths[path] = d
		l.dsos = append(l.dsos, d)
	case kindArchive:
		a, err := parseArchive(path, m.data)
		if err != nil {
			return err
		}
		ai := &archiveInput{a: a, priority: l.nextPriority(), files: make([]*objFile, len(a.members))}
		l.arPaths[path] = ai
		if in.wholeArchive {
			for i, mem := range a.members {
				if classify(mem.data) != kindObject {
					continue
				}
				*pending = append(*pending, &pendingObj{name: path + "(" + mem.name + ")", data: mem.data, priority: ai.priority + i + 1})
			}
			return nil
		}
		for _, s := range a.symbols {
			if _, ok := l.lazy[s.name]; !ok {
				l.lazy[s.name] = lazyRef{ar: ai, member: s.member, priority: ai.priority + s.member + 1}
			}
		}
	case kindThinArchive:
		return &UnsupportedError{Input: path, Feature: "thin archives"}
	case kindScript:
		items, err := parseScript(path, m.data)
		if err != nil {
			return err
		}
		for _, it := range items {
			sub := inputSpec{path: it.path, lib: it.lib, static: in.static, asNeeded: in.asNeeded || it.asNeeded, wholeArchive: in.wholeArchive}
			if !it.lib && !filepath.IsAbs(it.path) {
				if p, ok := findLib(l.o.searchDirs, it.path, true, false); ok {
					sub.path = p
				} else {
					sub.path = filepath.Join(filepath.Dir(path), it.path)
				}
			}
			if err := l.loadInput(sub, pending, depth+1); err != nil {
				return err
			}
		}
	default:
		return &UnsupportedError{Input: path, Feature: "unrecognized file format"}
	}
	return nil
}

// resolve binds every symbol name to one definition, extracting archive
// members as needed.
func (l *linker) resolve() error {
	sort.SliceStable(l.dsos, func(i, j int) bool { return l.dsos[i].priority < l.dsos[j].priority })
	initial := l.objs
	l.objs = nil
	for _, f := range initial {
		if err := l.addObject(f); err != nil {
			return err
		}
	}
	for _, name := range l.o.undefined {
		s := l.intern(name)
		if !s.refStrong {
			s.refStrong = true
			l.enqueue(s)
		}
	}
	if l.o.mode != modeShared {
		s := l.intern(l.o.entry)
		if !s.refStrong {
			s.refStrong = true
			l.enqueue(s)
		}
	}
	for len(l.queue) > 0 {
		s := l.queue[len(l.queue)-1]
		l.queue = l.queue[:len(l.queue)-1]
		s.queued = false
		if s.file != nil {
			continue
		}
		var dso *dsoFile
		var dsoIdx int
		base, ver, versioned := strings.Cut(s.name, "@")
		for _, d := range l.dsos {
			i := 0
			if versioned {
				i = d.lookupVersioned(base, strings.TrimPrefix(ver, "@"))
			} else {
				i = d.lookup(s.name)
			}
			if i != 0 {
				dso, dsoIdx = d, i
				break
			}
		}
		lz, hasLazy := l.lazy[s.name]
		if hasLazy && s.refStrong && (dso == nil || lz.priority < dso.priority) {
			delete(l.lazy, s.name)
			if lz.ar.files[lz.member] == nil {
				mem := lz.ar.a.members[lz.member]
				if classify(mem.data) != kindObject {
					return &UnsupportedError{Input: lz.ar.a.path + "(" + mem.name + ")", Feature: "non-object archive member"}
				}
				f, err := parseObject(lz.ar.a.path+"("+mem.name+")", mem.data, lz.priority)
				if err != nil {
					return err
				}
				f.inLib = true
				lz.ar.files[lz.member] = f
				if err := l.addObject(f); err != nil {
					return err
				}
			}
			if s.file == nil {
				l.enqueue(s)
			}
			continue
		}
		if dso != nil {
			s.dso, s.dsoSym = dso, int32(dsoIdx)
			raw := dso.dynsym[dsoIdx*24:]
			s.typ = elf.ST_TYPE(raw[4])
			s.size = le.Uint64(raw[16:])
		}
	}
	// --as-needed: a library is needed if it defines a symbol that a live
	// object references strongly.
	for _, d := range l.dsos {
		d.needed = !d.asNeeded
	}
	for _, s := range l.symList {
		if s.file == nil && s.dso != nil && s.refStrong {
			s.dso.needed = true
		}
	}
	for _, s := range l.symList {
		if s.file == nil && s.dso != nil && !s.dso.needed {
			s.dso, s.dsoSym = nil, 0
		}
		if s.file != nil && s.rank == rankCommon {
			// Allocate the common symbol in .bss of its defining object.
			sec := &section{file: s.file, shndx: uint32(len(s.file.sections)), name: ".bss", typ: uint32(elf.SHT_NOBITS),
				flags: uint64(elf.SHF_ALLOC | elf.SHF_WRITE), align: max(s.align, 1), size: s.size}
			s.file.sections = append(s.file.sections, sec)
			s.sec, s.value = sec, 0
		}
	}
	return l.defineSynthetic()
}

func (l *linker) enqueue(s *Symbol) {
	if !s.queued {
		s.queued = true
		l.queue = append(l.queue, s)
	}
}

// addObject makes f part of the link and merges its global symbols.
func (l *linker) addObject(f *objFile) error {
	f.alive = true
	l.objs = append(l.objs, f)
	for _, g := range f.comdats {
		if owner := l.comdats[g.signature]; owner != nil && owner != f {
			for _, m := range g.members {
				if int(m) < len(f.sections) {
					f.sections[m] = nil
				}
			}
			continue
		}
		l.comdats[g.signature] = f
	}
	f.initLocals()
	if err := f.parseEhFrame(); err != nil {
		return err
	}
	for i := max(f.firstGlobal, 1); i < f.nsyms; i++ {
		raw := f.sym(i)
		name := f.symName(raw)
		s := l.intern(name)
		f.syms[i] = s
		bind := elf.ST_BIND(raw[4])
		vis := raw[5] & 3
		if vis != 0 && (s.vis == 0 || visRank(vis) > visRank(s.vis)) {
			s.vis = vis
		}
		x := f.symShndx(i, raw)
		undef := x == shnUndef
		discardedDef := false
		if !undef && x != shnAbs && x != shnCommon && (x >= uint32(len(f.sections)) || f.sections[x] == nil) {
			if x < uint32(len(f.sections)) && f.isComdatDiscarded(x) {
				undef = true // the group's winner defines it
			} else if x >= uint32(len(f.sections)) {
				return linkErrorf("%s: symbol %s has bad section index %d", f.name, name, x)
			} else {
				discardedDef = true // defined in a section that is never output
			}
		}
		if undef {
			if bind == elf.STB_WEAK {
				s.refWeak = true
			} else if !s.refStrong {
				s.refStrong = true
				if s.file == nil {
					l.enqueue(s)
				}
			}
			if s.file == nil && s.dso == nil {
				l.enqueue(s)
			}
			continue
		}
		rank := rankStrong
		switch {
		case x == shnCommon:
			rank = rankCommon
		case bind == elf.STB_WEAK:
			rank = rankWeak
		}
		if s.file != nil && rank == rankStrong && s.rank == rankStrong {
			return linkErrorf("duplicate symbol: %s\n>>> defined in %s\n>>> defined in %s", name, s.file.name, f.name)
		}
		if s.file != nil && rank == rankCommon && s.rank == rankCommon {
			// Common symbols merge: the largest size and alignment win.
			s.size = max(s.size, le.Uint64(raw[16:]))
			s.align = max(s.align, le.Uint64(raw[8:]))
			continue
		}
		if s.file != nil && rank >= s.rank {
			continue
		}
		s.file, s.esym, s.rank = f, int32(i), rank
		s.dso, s.dsoSym = nil, 0
		s.bind = uint8(bind)
		s.typ = elf.ST_TYPE(raw[4])
		s.size = le.Uint64(raw[16:])
		s.value = le.Uint64(raw[8:])
		s.abs = x == shnAbs
		s.sec = nil
		s.discarded = discardedDef
		if rank == rankCommon {
			s.align = s.value
			s.value = 0
			f.hasCommon = true
		} else if !s.abs {
			s.sec = f.sections[x]
		}
		if strings.IndexByte(name, '@') >= 0 {
			return &UnsupportedError{Input: f.name, Feature: "versioned symbol definition " + name}
		}
		if s.typ == elf.STT_GNU_IFUNC {
			return &UnsupportedError{Input: f.name, Feature: "STT_GNU_IFUNC symbol " + name}
		}
	}
	return nil
}

// isComdatDiscarded reports whether section x was dropped because another
// object's COMDAT group of the same signature won.
func (f *objFile) isComdatDiscarded(x uint32) bool {
	for _, g := range f.comdats {
		for _, m := range g.members {
			if m == x {
				return true
			}
		}
	}
	return false
}

func visRank(v uint8) int {
	switch elf.SymVis(v) {
	case elf.STV_INTERNAL:
		return 3
	case elf.STV_HIDDEN:
		return 2
	case elf.STV_PROTECTED:
		return 1
	}
	return 0
}

// defineSynthetic defines the linker-provided symbols that are referenced
// but not defined by any input.
func (l *linker) defineSynthetic() error {
	for _, s := range l.symList {
		if s.file != nil || s.dso != nil {
			continue
		}
		if !s.refStrong && !s.refWeak {
			continue
		}
		k := synthNone
		switch s.name {
		case "_GLOBAL_OFFSET_TABLE_":
			k = synthGOT
		case "_DYNAMIC":
			k = synthDynamic
		case "__ehdr_start", "__executable_start":
			k = synthEhdr
		case "__init_array_start":
			k = synthInitArrayStart
		case "__init_array_end":
			k = synthInitArrayEnd
		case "__fini_array_start":
			k = synthFiniArrayStart
		case "__fini_array_end":
			k = synthFiniArrayEnd
		case "__preinit_array_start":
			k = synthPreinitArrayStart
		case "__preinit_array_end":
			k = synthPreinitArrayEnd
		case "_end", "end":
			k = synthEnd
		case "_edata", "edata":
			k = synthEdata
		case "_etext", "etext", "__etext":
			k = synthEtext
		case "__bss_start":
			k = synthBssStart
		case "__GNU_EH_FRAME_HDR":
			k = synthEhFrameHdr
		case "__rela_iplt_start", "__rela_iplt_end":
			k = synthZero
		case "__dso_handle":
			k = synthDSOHandle
		case "_TLS_MODULE_BASE_":
			k = synthTLSModuleBase
		default:
			if n, ok := strings.CutPrefix(s.name, "__start_"); ok && isCIdent(n) {
				k = synthStart
			} else if n, ok := strings.CutPrefix(s.name, "__stop_"); ok && isCIdent(n) {
				k = synthStop
			}
		}
		if k == synthNone {
			continue
		}
		if k == synthStart || k == synthStop {
			sec := strings.TrimPrefix(strings.TrimPrefix(s.name, "__start_"), "__stop_")
			if !l.hasSectionNamed(sec) {
				continue
			}
		}
		s.synth = k
		s.vis = uint8(elf.STV_HIDDEN)
	}
	return nil
}

func (l *linker) hasSectionNamed(name string) bool {
	for _, f := range l.objs {
		for _, s := range f.sections {
			if s != nil && s.name == name {
				return true
			}
		}
	}
	return false
}

// computeExports marks the symbols that the output's .dynsym defines.
func (l *linker) computeExports() error {
	switch l.o.mode {
	case modeShared:
		for _, s := range l.symList {
			if s.file == nil || s.vis == uint8(elf.STV_HIDDEN) || s.vis == uint8(elf.STV_INTERNAL) {
				continue
			}
			if l.vscript != nil && !l.vscript.exported(s.name) {
				continue
			}
			s.exported = true
		}
		if l.vscript != nil && !l.o.undefVersionOK {
			for _, name := range sortedKeys(l.vscript.global) {
				s := l.symtab[name]
				if s == nil || s.file == nil {
					return linkErrorf("version script assignment of 'global' to symbol '%s' failed: symbol not defined", name)
				}
			}
		}
	default:
		for _, s := range l.symList {
			if s.file == nil || s.vis == uint8(elf.STV_HIDDEN) || s.vis == uint8(elf.STV_INTERNAL) {
				continue
			}
			if l.o.exportDynamic || l.matchesExportSym(s.name) {
				s.exported = true
			}
		}
		// Definitions that a shared library refers to are exported so the
		// library binds to them.
		for _, d := range l.dsos {
			if !d.needed {
				continue
			}
			for _, i := range d.undefs {
				s := l.symtab[string(d.symName(int(i)))]
				if s != nil && s.file != nil && s.vis != uint8(elf.STV_HIDDEN) && s.vis != uint8(elf.STV_INTERNAL) {
					s.exported = true
				}
			}
		}
	}
	return nil
}

// undefinedAllowed reports whether name matches Config.AllowUndefined.
func (l *linker) undefinedAllowed(name string) bool {
	for _, p := range l.allowUndef {
		if ok, _ := filepath.Match(p, name); ok {
			return true
		}
	}
	return false
}

// noteUndefined records an undefined reference from section s.
func (l *linker) noteUndefined(name string, s *section) {
	r := UndefinedRef{Symbol: name, Input: s.file.name}
	if s.file.name == unitsObjectName {
		r.Unit = unitOfKey(s.key)
		if r.Unit == "" {
			r.Unit = unitOfKey(s.name)
		}
	}
	l.undefMu.Lock()
	if l.undefs == nil {
		l.undefs = map[UndefinedRef]bool{}
	}
	l.undefs[r] = true
	l.undefMu.Unlock()
}

// undefinedError reports every recorded undefined reference.
func (l *linker) undefinedError() error {
	if len(l.undefs) == 0 {
		return nil
	}
	refs := make([]UndefinedRef, 0, len(l.undefs))
	for r := range l.undefs {
		refs = append(refs, r)
	}
	sort.Slice(refs, func(i, j int) bool {
		a, b := refs[i], refs[j]
		if a.Symbol != b.Symbol {
			return a.Symbol < b.Symbol
		}
		if a.Unit != b.Unit {
			return a.Unit < b.Unit
		}
		return a.Input < b.Input
	})
	var b strings.Builder
	for i, r := range refs {
		if i == 20 {
			fmt.Fprintf(&b, "\n>>> and %d more", len(refs)-i)
			break
		}
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "undefined symbol: %s\n>>> referenced by %s", r.Symbol, r.Input)
		if r.Unit != "" {
			fmt.Fprintf(&b, " (unit %s)", r.Unit)
		}
	}
	return &LinkError{Msg: b.String(), Undefined: refs}
}

// checkSharedUndefined reports the undefined symbols of the project's
// shared libraries (those outside the system library directories) that
// neither the executable nor another linked library defines, as
// `ld --no-allow-shlib-undefined` does: such an executable would fail to
// start.
func (l *linker) checkSharedUndefined() error {
	if l.o.mode == modeShared {
		return nil
	}
	for _, d := range l.dsos {
		if !d.needed || systemLib(d.path) {
			continue
		}
		for _, i := range d.undefs {
			raw := d.dynsym[int(i)*24:]
			if elf.ST_BIND(raw[4]) == elf.STB_WEAK {
				continue
			}
			name := string(d.symName(int(i)))
			if s := l.symtab[name]; s != nil && s.file != nil {
				continue
			}
			found := false
			for _, o := range l.dsos {
				if o != d && o.lookup(name) != 0 {
					found = true
					break
				}
			}
			if !found {
				l.undefs = mapPut(l.undefs, UndefinedRef{Symbol: name, Input: d.path})
			}
		}
	}
	return l.undefinedError()
}

func mapPut(m map[UndefinedRef]bool, r UndefinedRef) map[UndefinedRef]bool {
	if m == nil {
		m = map[UndefinedRef]bool{}
	}
	m[r] = true
	return m
}

// systemLib reports whether a shared library lives in a system library
// directory (and so is trusted to be complete with its own dependencies).
func systemLib(path string) bool {
	for _, d := range []string{"/lib/", "/lib64/", "/usr/lib/", "/usr/lib64/", "/usr/local/lib/"} {
		if strings.HasPrefix(path, d) {
			return true
		}
	}
	return false
}

// matchesExportSym reports whether --export-dynamic-symbol names name.
func (l *linker) matchesExportSym(name string) bool {
	for _, p := range l.o.exportSyms {
		if ok, _ := filepath.Match(p, name); ok {
			return true
		}
	}
	return false
}

// gc computes section liveness from the roots (--gc-sections) or marks
// every section of every live object live.
func (l *linker) gc() error {
	if err := l.computeExports(); err != nil {
		return err
	}
	if err := l.checkSharedUndefined(); err != nil {
		return err
	}
	var work []*section
	mark := func(s *section) {
		if s != nil && !s.live {
			s.live = true
			work = append(work, s)
		}
	}
	markSym := func(s *Symbol) {
		if s != nil && s.sec != nil {
			mark(s.sec)
		}
	}
	if !l.o.gcSections {
		for _, f := range l.objs {
			for _, s := range f.sections {
				mark(s)
			}
		}
	} else {
		for _, f := range l.objs {
			for _, s := range f.sections {
				if s != nil && keptSection(s) {
					mark(s)
				}
			}
		}
		markSym(l.symtab[l.o.entry])
		for _, n := range l.o.undefined {
			markSym(l.symtab[n])
		}
		for _, s := range l.symList {
			if s.exported {
				markSym(s)
			}
		}
		for _, n := range []string{"_init", "_fini"} {
			markSym(l.symtab[n])
		}
	}
	startStop := map[string]bool{}
	for len(work) > 0 {
		s := work[len(work)-1]
		work = work[:len(work)-1]
		f := s.file
		visit := func(relocs *section, from, to int) {
			for i := from; i < to; i++ {
				_, si, _, _ := relocs.rela(i)
				if si == 0 || int(si) >= len(f.syms) {
					continue
				}
				t := f.syms[si]
				if t == nil {
					continue
				}
				if t.sec != nil {
					mark(t.sec)
				} else if (t.synth == synthStart || t.synth == synthStop) && l.o.gcSections {
					name := strings.TrimPrefix(strings.TrimPrefix(t.name, "__start_"), "__stop_")
					if !startStop[name] {
						startStop[name] = true
						for _, g := range l.objs {
							for _, x := range g.sections {
								if x != nil && x.name == name {
									mark(x)
								}
							}
						}
					}
				}
			}
		}
		visit(s, 0, s.nrelocs())
		for _, fi := range s.fdes {
			fd := &f.fdeList[fi]
			visit(f.ehFrame, int(fd.relBegin)+1, int(fd.relEnd))
			c := &f.cies[fd.cie]
			visit(f.ehFrame, int(c.relBegin), int(c.relEnd))
		}
	}
	return nil
}

// symAt returns the symbol of relocation target index i of f.
func (f *objFile) symAt(i uint32) *Symbol {
	if int(i) >= len(f.syms) {
		return nil
	}
	return f.syms[i]
}

func atoiPrio(name, prefix string) (int, bool) {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil
}
