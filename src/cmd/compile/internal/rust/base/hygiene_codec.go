package base

// Encoding of spans, syntax contexts and expansions into crate metadata and
// their lazy import into the process-wide hygiene tables (rustc_span's
// hygiene encode/decode, simplified: there is no cross-session ExpnHash
// lookup, everything shared between sessions goes through metadata files).
//
// A crate's metadata carries two blobs produced by [SpanEncoder.Finish]:
//
//	HYGIENE  u32 nexpn, u32 nctxt, nexpn × u32 offset, nctxt × u32 offset, records
//	         expn record: parent ExpnRef, kind, callSite span, defSite span,
//	                      edition, flags, [macroDef DefRef], [parentModule DefRef],
//	                      stable hash [16]
//	         ctxt record: parent ctxt (local), outer ExpnRef, transparency
//	SOURCES  u32 nfile, nfile × u32 offset, records
//	         file record: name, path, len, crate (dep index, 0 = this crate),
//	                      edition, sha256 [32], line starts, multi-byte chars,
//	                      non-narrow chars
//
// Offsets are from the start of the blob. Spans in other tables are a
// file index into SOURCES (which lists every file the crate's spans point
// into, upstream files included), file-relative lo/hi and a context index
// into HYGIENE. Contexts are structural, so a crate's table holds a copy of
// every context its data references and import re-interns them: equal
// contexts stay identical across crates. An expansion is defined by exactly
// one crate's table; every other crate refers to it as (dep, local).
//
// Which expansions a crate defines: an expansion created in this process
// (not imported) belongs to the first encoder that references it, unless
// another crate's encoder already did. In a library compile that is simply
// every expansion created while compiling the crate, including expansions of
// upstream macro bodies expanded in it. When several crates are encoded in
// one process (sysroot build, roundtrip mode), they must be encoded in
// dependency order; referencing an expansion that evidently belongs to
// another crate (its invocation lies in that crate) before that crate was
// encoded is a bug and panics.

import (
	"maps"
	"slices"
	"sort"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/codec"
)

// SpanRecord is the fixed-size form of a span in metadata tables, stored in
// place as four little-endian uint32 in field order File, Lo, Hi, Ctxt.
//
// File is 1 + the index of the span's file in the encoding crate's SOURCES
// table, or 0 for a span without a file (Lo and Hi are then 0); Lo and Hi
// are offsets from the start of the file; Ctxt is the 1-based index of the
// context in the crate's HYGIENE table, 0 for the root context. A dummy span
// in the root context is the zero record.
type SpanRecord struct{ File, Lo, Hi, Ctxt uint32 }

// encodeMu serializes claiming native expansions by encoders and the
// metadata of claimed expansions (expnMeta of non-imported expansions).
var encodeMu sync.Mutex

// defined lists, per crate of a session, the native expansions its
// encoders have claimed, in local order; guarded by encodeMu. A second
// encoder of the same crate starts from it, so locals stay consistent.
var defined = map[importKey][]ExpnId{}

type expnRef struct{ dep, local uint32 }

// SpanEncoder writes the spans, contexts and expansions of one crate's
// metadata and produces its HYGIENE and SOURCES tables. It is not safe for
// concurrent use; numbers are assigned in first-reference order, so the
// output is deterministic when the calls are.
type SpanEncoder struct {
	sm    *SourceMap
	krate CrateNum
	dep   func(CrateNum) (uint32, bool)

	files    []*SourceFile
	fileIdx  map[*SourceFile]uint32
	lastFile *SourceFile

	ctxts   []SyntaxCtxt
	ctxtIdx map[SyntaxCtxt]uint32

	expns   []ExpnId // defined by this crate, local = index+1
	expnRef map[ExpnId]expnRef

	scope    func(ExpnId) (DefId, bool)
	finished bool
}

// SetScopeModules makes [SpanEncoder.Finish] record, for every expansion
// the crate defines, the module it was invoked in when scope reports one
// (the resolver's AST-pass and derive scopes); downstream sessions read it
// with [ExpnScopeModule].
func (e *SpanEncoder) SetScopeModules(scope func(ExpnId) (DefId, bool)) { e.scope = scope }

// NewSpanEncoder returns an encoder for crate krate. dep maps another crate
// to its 1-based index in the encoding crate's dependency table; it reports
// false for a crate that is not a dependency, which is a bug if that crate's
// files or expansions are referenced.
func NewSpanEncoder(sm *SourceMap, krate CrateNum, dep func(CrateNum) (uint32, bool)) *SpanEncoder {
	encodeMu.Lock()
	prev := slices.Clone(defined[importKey{sm, krate}])
	encodeMu.Unlock()
	return &SpanEncoder{
		sm: sm, krate: krate, dep: dep,
		fileIdx: map[*SourceFile]uint32{},
		ctxtIdx: map[SyntaxCtxt]uint32{},
		expns:   prev,
		expnRef: map[ExpnId]expnRef{},
	}
}

// Record returns the fixed-size form of s.
func (e *SpanEncoder) Record(s Span) SpanRecord {
	r := SpanRecord{Ctxt: e.ctxt(s.Ctxt)}
	if s.IsDummy() {
		return r
	}
	f := e.lastFile
	if f == nil || s.Lo < f.Start || s.Lo > f.End() {
		f = e.sm.File(s.Lo)
		if f == nil {
			return r
		}
		e.lastFile = f
	}
	lo, hi := s.Lo, s.Hi
	if hi < lo {
		lo, hi = hi, lo // rustc's Span::new orders its bounds
		if lo < f.Start {
			f = e.sm.File(lo)
			if f == nil {
				return r
			}
			e.lastFile = f
		}
	}
	if hi > f.End() {
		hi = lo // a malformed span across files keeps its start (rustc's partial span)
	}
	r.File = e.file(f)
	r.Lo = uint32(lo - f.Start)
	r.Hi = uint32(hi - f.Start)
	return r
}

// Span writes s to a varint stream.
func (e *SpanEncoder) Span(w *codec.Writer, s Span) {
	r := e.Record(s)
	w.Uvarint(uint64(r.File))
	if r.File != 0 {
		w.Uvarint(uint64(r.Lo))
		w.Uvarint(uint64(r.Hi - r.Lo))
	}
	w.Uvarint(uint64(r.Ctxt))
}

// Ctxt writes a reference to context c.
func (e *SpanEncoder) Ctxt(w *codec.Writer, c SyntaxCtxt) { w.Uvarint(uint64(e.ctxt(c))) }

// Expn writes a reference to expansion x.
func (e *SpanEncoder) Expn(w *codec.Writer, x ExpnId) {
	r := e.expn(x)
	w.Uvarint(uint64(r.local))
	if r.local != 0 {
		w.Uvarint(uint64(r.dep))
	}
}

func (e *SpanEncoder) file(f *SourceFile) uint32 {
	if i, ok := e.fileIdx[f]; ok {
		return i
	}
	e.files = append(e.files, f)
	i := uint32(len(e.files))
	e.fileIdx[f] = i
	return i
}

func (e *SpanEncoder) ctxt(c SyntaxCtxt) uint32 {
	if c == RootCtxt {
		return 0
	}
	if i, ok := e.ctxtIdx[c]; ok {
		return i
	}
	c.data() // validates c
	e.ctxts = append(e.ctxts, c)
	i := uint32(len(e.ctxts))
	e.ctxtIdx[c] = i
	return i
}

func (e *SpanEncoder) depOf(c CrateNum, what string) uint32 {
	d, ok := e.dep(c)
	if !ok || d == 0 {
		Bugf("encoding crate %d: %s of crate %d, which is not a dependency", e.krate, what, c)
	}
	return d
}

func (e *SpanEncoder) expn(x ExpnId) expnRef {
	if x == RootExpn {
		return expnRef{}
	}
	if r, ok := e.expnRef[x]; ok {
		return r
	}
	encodeMu.Lock()
	m := metaOf(x)
	var r expnRef
	switch {
	case m.local != 0 && m.krate == e.krate:
		r = expnRef{0, m.local}
	case m.local != 0:
		encodeMu.Unlock()
		r = expnRef{e.depOf(m.krate, "expansion "+x.String()), m.local}
		encodeMu.Lock()
	default:
		if e.finished {
			encodeMu.Unlock()
			Bugf("encoding crate %d: expansion %v referenced after Finish", e.krate, x)
		}
		if o, ok := e.deriveOwner(x); ok && o != e.krate {
			encodeMu.Unlock()
			Bugf("encoding crate %d: expansion %v belongs to crate %d, which has not been encoded", e.krate, x, o)
		}
		k := importKey{e.sm, e.krate}
		defined[k] = append(defined[k], x)
		if len(defined[k]) != len(e.expns)+1 {
			encodeMu.Unlock()
			Bugf("encoding crate %d: two encoders of the crate are running", e.krate)
		}
		e.expns = append(e.expns, x)
		m.local, m.krate = uint32(len(e.expns)), e.krate
		r = expnRef{0, m.local}
	}
	encodeMu.Unlock()
	e.expnRef[x] = r
	return r
}

// deriveOwner returns the crate whose compilation created native expansion
// x, as far as its data shows: the crate of the AST pass's module, else the
// owner of the expansion containing the invocation, else of the call site.
// encodeMu is held.
func (e *SpanEncoder) deriveOwner(x ExpnId) (CrateNum, bool) {
	for x != RootExpn {
		if m := metaOf(x); m.local != 0 {
			return m.krate, true
		}
		d := expnSlot(x).Load()
		if d == nil {
			return 0, false
		}
		switch {
		case d.Kind.Tag == ExpnAstPass && d.ParentModule.IsValid():
			return d.ParentModule.Krate, true
		case d.Parent != RootExpn:
			x = d.Parent
		case d.CallSite.Ctxt != RootCtxt:
			x = d.CallSite.Ctxt.OuterExpn()
		default:
			if d.CallSite.IsDummy() {
				return 0, false
			}
			f := e.sm.File(d.CallSite.Lo)
			if f == nil {
				return 0, false
			}
			return f.Krate, true
		}
	}
	return 0, false
}

const (
	expnFlagLocalInnerMacros = 1 << iota
	expnFlagMacroDef
	expnFlagParentModule
	expnFlagScopeModule
)

// ImportedExpn is one decoded expansion record.
type ImportedExpn struct {
	// Data has every reference (parent, call/def-site contexts, DefIds)
	// mapped into this session.
	Data ExpnData
	// Hash is the expansion's stable hash.
	Hash [16]byte
	// ScopeModule is the module an AST-pass or derive expansion was invoked
	// in (rustc's ast_transform_scopes; see [ExpnScopeModule]), or NoDef.
	ScopeModule DefId
}

// Finish writes the HYGIENE and SOURCES tables. It must be called after
// every other span, context and expansion of the crate has been encoded;
// def writes a DefId reference (never [NoDef]); h supplies the stable
// expansion hashes stored with each expansion.
func (e *SpanEncoder) Finish(def func(*codec.Writer, DefId), h *StableHasher) (hygiene, sources []byte) {
	scope := e.scope
	if e.finished {
		Bugf("SpanEncoder.Finish called twice")
	}
	var recs codec.Writer
	var expnOff, ctxtOff []uint32
	for i, j := 0, 0; i < len(e.expns) || j < len(e.ctxts); {
		for ; i < len(e.expns); i++ {
			expnOff = append(expnOff, uint32(recs.Len()))
			e.expnRecord(&recs, e.expns[i], def, h, scope)
		}
		for ; j < len(e.ctxts); j++ {
			ctxtOff = append(ctxtOff, uint32(recs.Len()))
			d := e.ctxts[j].data()
			e.Ctxt(&recs, d.parent)
			e.Expn(&recs, d.outerExpn)
			recs.Byte(byte(d.outerTransparency))
		}
	}
	e.finished = true
	hygiene = table(recs.Bytes(), expnOff, ctxtOff)

	recs.Reset()
	var fileOff []uint32
	for _, f := range e.files {
		fileOff = append(fileOff, uint32(recs.Len()))
		e.fileRecord(&recs, f)
	}
	sources = table(recs.Bytes(), fileOff)
	return hygiene, sources
}

func (e *SpanEncoder) expnRecord(w *codec.Writer, x ExpnId, def func(*codec.Writer, DefId), h *StableHasher, scope func(ExpnId) (DefId, bool)) {
	d := x.ExpnData()
	e.Expn(w, d.Parent)
	w.Byte(byte(d.Kind.Tag))
	switch d.Kind.Tag {
	case ExpnMacro:
		w.Byte(byte(d.Kind.Macro))
		w.String(d.Kind.Name)
	case ExpnAstPass:
		w.Byte(byte(d.Kind.AstPass))
	case ExpnDesugaring:
		w.Byte(byte(d.Kind.Desugaring))
	}
	e.Span(w, d.CallSite)
	e.Span(w, d.DefSite)
	w.Byte(byte(d.Edition))
	var flags byte
	if d.LocalInnerMacros {
		flags |= expnFlagLocalInnerMacros
	}
	if d.MacroDefId.IsValid() {
		flags |= expnFlagMacroDef
	}
	if d.ParentModule.IsValid() {
		flags |= expnFlagParentModule
	}
	sm := NoDef
	if scope != nil {
		if m, ok := scope(x); ok && m.IsValid() {
			sm = m
			flags |= expnFlagScopeModule
		}
	}
	w.Byte(flags)
	if d.MacroDefId.IsValid() {
		def(w, d.MacroDefId)
	}
	if d.ParentModule.IsValid() {
		def(w, d.ParentModule)
	}
	if sm.IsValid() {
		def(w, sm)
	}
	hash := h.ExpnStableHash(x)
	w.Raw(hash[:])
	encodeMu.Lock()
	m := metaOf(x)
	m.hash, m.hasHash = hash, true
	encodeMu.Unlock()
}

// WriteFile writes the file record of f (the format of a SOURCES row, its
// crate as a dependency index of the encoding crate), for tables that carry
// replacement rows; read it back with [SpanDecoder.ReadFile].
func (e *SpanEncoder) WriteFile(w *codec.Writer, f *SourceFile) { e.fileRecord(w, f) }

func (e *SpanEncoder) fileRecord(w *codec.Writer, f *SourceFile) {
	w.String(f.Name)
	w.String(f.Path)
	w.Uvarint(uint64(f.Len()))
	if f.Krate == e.krate {
		w.Uvarint(0)
	} else {
		w.Uvarint(uint64(e.depOf(f.Krate, "file "+f.Path)))
	}
	w.Byte(byte(f.Edition))
	hash := f.ContentHash()
	w.Raw(hash[:])
	ls := f.lineStarts()
	w.Int(len(ls))
	prev := f.Start
	for _, p := range ls {
		w.Uvarint(uint64(p - prev))
		prev = p
	}
	mbc := f.MultiByteChars()
	w.Int(len(mbc))
	var last uint32
	for _, c := range mbc {
		w.Uvarint(uint64(c.Pos - last))
		w.Byte(c.Bytes)
		last = c.Pos
	}
	nnc := f.NonNarrowChars()
	w.Int(len(nnc))
	last = 0
	for _, c := range nnc {
		w.Uvarint(uint64(c.Pos - last))
		w.Byte(c.Width)
		last = c.Pos
	}
}

// table assembles a table: the count of each offset array, the arrays,
// then the records. Offsets are made relative to the start of the table.
func table(recs []byte, offs ...[]uint32) []byte {
	hdr := 4 * len(offs)
	for _, o := range offs {
		hdr += 4 * len(o)
	}
	var w codec.Writer
	w.Grow(hdr + len(recs))
	for _, o := range offs {
		w.U32(uint32(len(o)))
	}
	for _, o := range offs {
		for _, x := range o {
			w.U32(uint32(hdr) + x)
		}
	}
	w.Raw(recs)
	return w.Bytes()
}

// ExpnDecoder decodes the expansion records of one crate's metadata for
// [ImportExpn].
type ExpnDecoder interface {
	// NumExpns returns the number of expansion records (locals are 1-based).
	NumExpns() uint32
	// DecodeExpn returns record local.
	DecodeExpn(local uint32) ImportedExpn
}

// CtxtDecoder decodes the context records of one crate's metadata for
// [ImportCtxt].
type CtxtDecoder interface {
	// NumCtxts returns the number of context records (locals are 1-based).
	NumCtxts() uint32
	// DecodeCtxt returns record local: the imported parent context, outer
	// expansion and transparency.
	DecodeCtxt(local uint32) (parent SyntaxCtxt, outer ExpnId, t Transparency)
}

// importMap maps one crate's metadata locals to session ids. A zero entry
// is not imported yet.
type importMap struct {
	expns lazyIDs
	ctxts lazyIDs
}

// lazyIDChunk is the number of ids per lazily allocated chunk.
const lazyIDChunk = 256

// lazyIDs is a fixed-length array of uint32 (0 = absent) whose storage is
// allocated in chunks on first store, so that loading a crate's tables
// costs nothing proportional to their size.
type lazyIDs struct {
	sized  bool
	n      uint32
	chunks []atomic.Pointer[[lazyIDChunk]atomic.Uint32]
}

func (l *lazyIDs) init(n uint32) {
	l.sized, l.n = true, n
	l.chunks = make([]atomic.Pointer[[lazyIDChunk]atomic.Uint32], (n+lazyIDChunk-1)/lazyIDChunk)
}

// load returns the id stored for 1-based local i, or 0.
func (l *lazyIDs) load(i uint32) uint32 {
	i--
	if i >= l.n {
		return 0
	}
	c := l.chunks[i/lazyIDChunk].Load()
	if c == nil {
		return 0
	}
	return c[i%lazyIDChunk].Load()
}

// store records v for 1-based local i, which must be in range.
func (l *lazyIDs) store(i, v uint32) {
	i--
	p := &l.chunks[i/lazyIDChunk]
	c := p.Load()
	if c == nil {
		nc := new([lazyIDChunk]atomic.Uint32)
		if p.CompareAndSwap(nil, nc) {
			c = nc
		} else {
			c = p.Load()
		}
	}
	c[i%lazyIDChunk].Store(v)
}

// importKey identifies a crate of one session: crate numbers are
// session-local, and a process may hold several sessions.
type importKey struct {
	sm    *SourceMap
	krate CrateNum
}

var imports struct {
	mu     sync.Mutex
	crates map[importKey]*importMap
}

// importMu makes importing an expansion single-flight.
var importMu sync.Mutex

func importMapFor(sm *SourceMap, c CrateNum, nexpn, nctxt uint32) *importMap {
	imports.mu.Lock()
	defer imports.mu.Unlock()
	if imports.crates == nil {
		imports.crates = map[importKey]*importMap{}
	}
	m := imports.crates[importKey{sm, c}]
	if m == nil {
		m = &importMap{}
		imports.crates[importKey{sm, c}] = m
	}
	if !m.expns.sized && nexpn != ^uint32(0) {
		m.expns.init(nexpn)
	}
	if !m.ctxts.sized && nctxt != ^uint32(0) {
		m.ctxts.init(nctxt)
	}
	if (nexpn != ^uint32(0) && m.expns.n != nexpn) || (nctxt != ^uint32(0) && m.ctxts.n != nctxt) {
		Bugf("hygiene tables of crate %d imported twice with different sizes", c)
	}
	return m
}

// ImportExpn returns the session id of expansion local (1-based; 0 is the
// root expansion) of crate c's metadata in the session whose source map is
// sm, importing it (and, through dec, what it references) on first use.
// Concurrent calls for the same expansion return the same id.
func ImportExpn(sm *SourceMap, c CrateNum, local uint32, dec ExpnDecoder) ExpnId {
	if local == 0 {
		return RootExpn
	}
	return importExpn(importMapFor(sm, c, dec.NumExpns(), ^uint32(0)), c, local, dec)
}

func importExpn(m *importMap, c CrateNum, local uint32, dec ExpnDecoder) ExpnId {
	if local == 0 {
		return RootExpn
	}
	if local > m.expns.n {
		Bugf("crate %d: expansion %d out of range", c, local)
	}
	if v := m.expns.load(local); v != 0 {
		return ExpnId(v)
	}
	imp := dec.DecodeExpn(local)
	checkExpnData(&imp.Data)
	importMu.Lock()
	defer importMu.Unlock()
	if v := m.expns.load(local); v != 0 {
		return ExpnId(v)
	}
	d := new(ExpnData)
	*d = imp.Data
	id := newExpn(d, &expnMeta{local: local, krate: c, imported: true, hasHash: true, hash: imp.Hash, scope: imp.ScopeModule})
	m.expns.store(local, uint32(id))
	return id
}

// ImportCtxt returns the context of context local (1-based; 0 is the root
// context) of crate c's metadata in the session whose source map is sm,
// importing it on first use. A context equal to one already in the process
// (same parent, outer expansion and transparency) is that context.
func ImportCtxt(sm *SourceMap, c CrateNum, local uint32, dec CtxtDecoder) SyntaxCtxt {
	if local == 0 {
		return RootCtxt
	}
	return importCtxt(importMapFor(sm, c, ^uint32(0), dec.NumCtxts()), c, local, dec)
}

func importCtxt(m *importMap, c CrateNum, local uint32, dec CtxtDecoder) SyntaxCtxt {
	if local == 0 {
		return RootCtxt
	}
	if local > m.ctxts.n {
		Bugf("crate %d: context %d out of range", c, local)
	}
	if v := m.ctxts.load(local); v != 0 {
		return SyntaxCtxt(v)
	}
	parent, outer, t := dec.DecodeCtxt(local)
	if outer == RootExpn || t > Opaque {
		Bugf("crate %d: corrupt context record %d", c, local)
	}
	ctxt := allocCtxt(parent, outer, t)
	m.ctxts.store(local, uint32(ctxt))
	return ctxt
}

// SpanDecoder reads the spans, contexts and expansions of one crate's
// metadata, importing files, contexts and expansions lazily. It is safe for
// concurrent use; once a file and context are imported, decoding a span
// only does atomic loads.
type SpanDecoder struct {
	krate   CrateNum
	sm      *SourceMap
	hygiene []byte
	sources []byte
	def     func(*codec.Reader) DefId
	dep     func(uint32) *SpanDecoder

	nexpn, nctxt uint32
	imp          *importMap
	files        []atomic.Pointer[SourceFile]

	remapMu sync.Mutex
	remap   atomic.Pointer[map[uint32][]RemapSeg] // copy-on-write; nil = no remaps
}

// NewSpanDecoder returns a decoder for the HYGIENE and SOURCES tables of
// crate krate (as produced by [SpanEncoder.Finish]). def reads a DefId
// reference written by the encoder's def callback; dep returns the decoder
// of the crate's dependency number k (1-based).
func NewSpanDecoder(krate CrateNum, sm *SourceMap, hygiene, sources []byte,
	def func(*codec.Reader) DefId, dep func(k uint32) *SpanDecoder) *SpanDecoder {
	d := &SpanDecoder{krate: krate, sm: sm, hygiene: hygiene, sources: sources, def: def, dep: dep}
	if len(hygiene) > 0 {
		r := codec.NewReader(hygiene)
		d.nexpn, d.nctxt = r.U32(), r.U32()
	}
	var nfile uint32
	if len(sources) > 0 {
		nfile = codec.NewReader(sources).U32()
	}
	d.files = make([]atomic.Pointer[SourceFile], nfile)
	d.imp = importMapFor(sm, krate, d.nexpn, d.nctxt)
	return d
}

// Krate returns the crate whose tables d decodes.
func (d *SpanDecoder) Krate() CrateNum { return d.krate }

// NumExpns implements [ExpnDecoder].
func (d *SpanDecoder) NumExpns() uint32 { return d.nexpn }

// NumCtxts implements [CtxtDecoder].
func (d *SpanDecoder) NumCtxts() uint32 { return d.nctxt }

func (d *SpanDecoder) record(table []byte, hdr int, i uint32) *codec.Reader {
	r := codec.NewReader(table)
	r.Seek(hdr + 4*int(i))
	return r.At(int(r.U32()))
}

// DecodeExpn implements [ExpnDecoder].
func (d *SpanDecoder) DecodeExpn(local uint32) ImportedExpn {
	r := d.record(d.hygiene, 8, local-1)
	var x ExpnData
	x.Parent = d.Expn(r)
	x.Kind.Tag = ExpnKindTag(r.Byte())
	switch x.Kind.Tag {
	case ExpnMacro:
		x.Kind.Macro = MacroKind(r.Byte())
		x.Kind.Name = r.String()
	case ExpnAstPass:
		x.Kind.AstPass = AstPass(r.Byte())
	case ExpnDesugaring:
		x.Kind.Desugaring = DesugaringKind(r.Byte())
	default:
		Bugf("crate %d: corrupt expansion record %d", d.krate, local)
	}
	x.CallSite = d.Span(r)
	x.DefSite = d.Span(r)
	x.Edition = Edition(r.Byte())
	flags := r.Byte()
	x.LocalInnerMacros = flags&expnFlagLocalInnerMacros != 0
	x.MacroDefId, x.ParentModule = NoDef, NoDef
	if flags&expnFlagMacroDef != 0 {
		x.MacroDefId = d.def(r)
	}
	if flags&expnFlagParentModule != 0 {
		x.ParentModule = d.def(r)
	}
	scope := NoDef
	if flags&expnFlagScopeModule != 0 {
		scope = d.def(r)
	}
	imp := ImportedExpn{Data: x, ScopeModule: scope}
	copy(imp.Hash[:], r.Raw(16))
	return imp
}

// ExpnScopeModule returns the module recorded by the defining crate's
// encoder for an imported expansion (see [SpanEncoder.Finish]); false for
// native expansions, whose scope the resolver knows, and for expansions
// without one.
func ExpnScopeModule(x ExpnId) (DefId, bool) {
	m := metaOf(x)
	if !m.imported || !m.scope.IsValid() {
		return NoDef, false
	}
	return m.scope, true
}

// DecodeCtxt implements [CtxtDecoder].
func (d *SpanDecoder) DecodeCtxt(local uint32) (SyntaxCtxt, ExpnId, Transparency) {
	r := d.record(d.hygiene, 8+4*int(d.nexpn), local-1)
	parent := d.ctxt(uint32(r.Uvarint()))
	outer := d.Expn(r)
	return parent, outer, Transparency(r.Byte())
}

func (d *SpanDecoder) ctxt(local uint32) SyntaxCtxt {
	if local == 0 {
		return RootCtxt
	}
	if v := d.imp.ctxts.load(local); v != 0 {
		return SyntaxCtxt(v)
	}
	return importCtxt(d.imp, d.krate, local, d)
}

func (d *SpanDecoder) file(i uint32) *SourceFile {
	if i == 0 || int(i) > len(d.files) {
		Bugf("crate %d: file %d out of range", d.krate, i)
	}
	p := &d.files[i-1]
	if f := p.Load(); f != nil {
		return f
	}
	f := d.sm.AddImportedFile(d.ReadFile(d.record(d.sources, 4, i-1)))
	p.Store(f)
	return f
}

// ReadFile reads a file record written by [SpanEncoder.WriteFile] (or a
// SOURCES row), with its crate mapped into this session.
func (d *SpanDecoder) ReadFile(r *codec.Reader) ImportedFile {
	imp := ImportedFile{Name: r.String(), Path: r.String(), Len: uint32(r.Uvarint())}
	imp.Krate = d.krate
	if k := uint32(r.Uvarint()); k != 0 {
		imp.Krate = d.dep(k).krate
	}
	imp.Edition = Edition(r.Byte())
	copy(imp.ContentHash[:], r.Raw(32))
	imp.LineStarts = make([]uint32, r.Int())
	var at uint32
	for j := range imp.LineStarts {
		at += uint32(r.Uvarint())
		imp.LineStarts[j] = at
	}
	if n := r.Int(); n > 0 {
		imp.MultiByteChars = make([]MultiByteChar, n)
		var pos uint32
		for j := range imp.MultiByteChars {
			pos += uint32(r.Uvarint())
			imp.MultiByteChars[j] = MultiByteChar{Pos: pos, Bytes: r.Byte()}
		}
	}
	if n := r.Int(); n > 0 {
		imp.NonNarrowChars = make([]NonNarrowChar, n)
		var pos uint32
		for j := range imp.NonNarrowChars {
			pos += uint32(r.Uvarint())
			imp.NonNarrowChars[j] = NonNarrowChar{Pos: pos, Width: r.Byte()}
		}
	}
	return imp
}

// ReplaceFile makes file (1-based SOURCES index) decode as imp instead of
// its SOURCES row: the way a front-end state whose file was edited supplies
// the new length, line starts and hash (together with [SpanDecoder.SetRemap]
// for the spans). It must be called before any span of that file is
// decoded, and returns the registered file.
func (d *SpanDecoder) ReplaceFile(file uint32, imp ImportedFile) *SourceFile {
	if file == 0 || int(file) > len(d.files) {
		Bugf("ReplaceFile: crate %d has no file %d", d.krate, file)
	}
	f := d.sm.AddImportedFile(imp)
	if !d.files[file-1].CompareAndSwap(nil, f) && d.files[file-1].Load() != f {
		Bugf("ReplaceFile: crate %d file %d was already decoded", d.krate, file)
	}
	return f
}

// FromRecord returns the span of a fixed-size record.
func (d *SpanDecoder) FromRecord(rec SpanRecord) Span {
	s := Span{Ctxt: d.ctxt(rec.Ctxt)}
	if rec.File != 0 {
		f := d.file(rec.File)
		lo, hi := rec.Lo, rec.Hi
		if m := d.remap.Load(); m != nil {
			if segs, ok := (*m)[rec.File]; ok {
				lo, hi = remapOff(segs, lo), remapOff(segs, hi)
			}
		}
		s.Lo, s.Hi = f.Start+Pos(lo), f.Start+Pos(hi)
	}
	return s
}

// RemapSeg is one segment of a file-offset remapping (see
// [SpanDecoder.SetRemap]): offsets from OldStart up to the next segment's
// OldStart move to NewStart + (off - OldStart).
type RemapSeg struct{ OldStart, NewStart uint32 }

// SetRemap makes d map the file-relative offsets of every span decoded in
// file (1-based index into the crate's SOURCES table, as in
// [SpanRecord].File) through segs, which must be sorted by OldStart and
// start at offset 0: offset off becomes NewStart + (off - OldStart) of the
// last segment with OldStart <= off. It is meant to be called before
// decoding spans of that file; files without a remapping keep the fast
// path.
func (d *SpanDecoder) SetRemap(file uint32, segs []RemapSeg) {
	if file == 0 || int(file) > len(d.files) {
		Bugf("SetRemap: crate %d has no file %d", d.krate, file)
	}
	if len(segs) == 0 || segs[0].OldStart != 0 {
		Bugf("SetRemap: crate %d file %d: segments must start at offset 0", d.krate, file)
	}
	for i := 1; i < len(segs); i++ {
		if segs[i].OldStart <= segs[i-1].OldStart {
			Bugf("SetRemap: crate %d file %d: segments not sorted", d.krate, file)
		}
	}
	d.remapMu.Lock()
	defer d.remapMu.Unlock()
	m := map[uint32][]RemapSeg{}
	if old := d.remap.Load(); old != nil {
		maps.Copy(m, *old)
	}
	m[file] = slices.Clone(segs)
	d.remap.Store(&m)
}

func remapOff(segs []RemapSeg, off uint32) uint32 {
	i := sort.Search(len(segs), func(i int) bool { return segs[i].OldStart > off }) - 1
	return segs[i].NewStart + (off - segs[i].OldStart)
}

// Span reads a span written by [SpanEncoder.Span].
func (d *SpanDecoder) Span(r *codec.Reader) Span {
	var rec SpanRecord
	rec.File = uint32(r.Uvarint())
	if rec.File != 0 {
		rec.Lo = uint32(r.Uvarint())
		rec.Hi = rec.Lo + uint32(r.Uvarint())
	}
	rec.Ctxt = uint32(r.Uvarint())
	return d.FromRecord(rec)
}

// Ctxt reads a context reference written by [SpanEncoder.Ctxt].
func (d *SpanDecoder) Ctxt(r *codec.Reader) SyntaxCtxt { return d.ctxt(uint32(r.Uvarint())) }

// Expn reads an expansion reference written by [SpanEncoder.Expn].
func (d *SpanDecoder) Expn(r *codec.Reader) ExpnId {
	local := uint32(r.Uvarint())
	if local == 0 {
		return RootExpn
	}
	return d.expn(uint32(r.Uvarint()), local)
}

func (d *SpanDecoder) expn(dep, local uint32) ExpnId {
	if dep != 0 {
		return d.dep(dep).expn(0, local)
	}
	if v := d.imp.expns.load(local); v != 0 {
		return ExpnId(v)
	}
	return importExpn(d.imp, d.krate, local, d)
}
