package base

// Macro hygiene: a port of rustc_span::hygiene (plus the thin Span and Ident
// wrappers of rustc_span's lib.rs and symbol.rs).
//
// A SyntaxCtxt is an interned chain of marks (ExpnId, Transparency). The
// whole program is compiled in one process, so there is a single
// process-wide table of expansions and one of syntax contexts, shared by all
// crates. Both tables are append-only. Lookups (by far the common operation)
// take no locks: entries live in chunked arrays whose chunks never move, and
// the (parent, expn, transparency) -> context interning map is an
// open-addressing table that readers probe with atomic loads. A mutex
// serializes insertions only.

import (
	"fmt"
	"math/bits"
	"strconv"
	"sync"
	"sync/atomic"
)

// Transparency says how identifiers produced by an expansion are resolved.
// Ordered as in rustc: Transparent < SemiOpaque < Opaque.
type Transparency uint8

const (
	// Transparent identifiers always resolve at the call site: proc-macro
	// call-site spans, hygiene opt-out in `macro`, compiler desugarings.
	Transparent Transparency = iota
	// SemiOpaque identifiers resolve at the definition site if they are
	// local variables, labels or `$crate`, and at the call site otherwise:
	// `macro_rules!` and built-in macros (mixed-site hygiene).
	SemiOpaque
	// Opaque identifiers always resolve at the definition site: `macro`
	// items (macros 2.0) and proc-macro def-site spans.
	Opaque
)

func (t Transparency) String() string {
	switch t {
	case Transparent:
		return "Transparent"
	case SemiOpaque:
		return "SemiOpaque"
	case Opaque:
		return "Opaque"
	}
	return "Transparency(" + strconv.Itoa(int(t)) + ")"
}

// TransparencyFallback is the default transparency of a macro definition
// without an explicit `#[rustc_macro_transparency]`: SemiOpaque for
// `macro_rules!`, Opaque for `macro`.
func TransparencyFallback(macroRules bool) Transparency {
	if macroRules {
		return SemiOpaque
	}
	return Opaque
}

// Mark is one link of a syntax context chain.
type Mark struct {
	Expn         ExpnId
	Transparency Transparency
}

// ExpnKindTag discriminates [ExpnKind].
type ExpnKindTag uint8

const (
	// ExpnRoot is the kind of [RootExpn] only.
	ExpnRoot ExpnKindTag = iota
	// ExpnMacro is an expansion produced by a macro invocation.
	ExpnMacro
	// ExpnAstPass is a transform done by the compiler on the AST.
	ExpnAstPass
	// ExpnDesugaring is a desugaring done during AST lowering.
	ExpnDesugaring
)

// AstPass is the kind of compiler AST transform behind an ExpnAstPass
// expansion.
type AstPass uint8

const (
	AstPassStdImports AstPass = iota
	AstPassTestHarness
	AstPassProcMacroHarness
)

func (p AstPass) String() string {
	switch p {
	case AstPassStdImports:
		return "standard library imports"
	case AstPassTestHarness:
		return "test harness"
	case AstPassProcMacroHarness:
		return "proc macro harness"
	}
	return "AstPass(" + strconv.Itoa(int(p)) + ")"
}

// DesugaringKind is the kind of compiler desugaring behind an ExpnDesugaring
// expansion (rustc's DesugaringKind at the reference commit). rustc's
// FormatLiteral { source } is split into two values.
type DesugaringKind uint8

const (
	DesugaringQuestionMark DesugaringKind = iota
	DesugaringTryBlock
	DesugaringYeetExpr
	// DesugaringOpaqueTy is the desugaring of return-position `impl Trait`
	// into an opaque type.
	DesugaringOpaqueTy
	DesugaringAsync
	DesugaringAwait
	DesugaringForLoop
	DesugaringWhileLoop
	// DesugaringBoundModifier is the `async Fn()` bound modifier.
	DesugaringBoundModifier
	// DesugaringContract is a call to a contract check.
	DesugaringContract
	// DesugaringPatTyRange is a pattern type range start/end.
	DesugaringPatTyRange
	// DesugaringFormatLiteral is a format literal written in the source
	// (FormatLiteral { source: true }).
	DesugaringFormatLiteral
	DesugaringRangeExpr
	// DesugaringFormatLiteralExpanded is a format literal produced by an
	// expression such as `concat!` (FormatLiteral { source: false }).
	DesugaringFormatLiteralExpanded
)

var desugaringNames = [...]string{
	DesugaringQuestionMark:          "QuestionMark",
	DesugaringTryBlock:              "TryBlock",
	DesugaringYeetExpr:              "YeetExpr",
	DesugaringOpaqueTy:              "OpaqueTy",
	DesugaringAsync:                 "Async",
	DesugaringAwait:                 "Await",
	DesugaringForLoop:               "ForLoop",
	DesugaringWhileLoop:             "WhileLoop",
	DesugaringBoundModifier:         "BoundModifier",
	DesugaringContract:              "Contract",
	DesugaringPatTyRange:            "PatTyRange",
	DesugaringFormatLiteral:         "FormatLiteral",
	DesugaringRangeExpr:             "RangeExpr",
	DesugaringFormatLiteralExpanded: "FormatLiteral",
}

// String returns rustc's variant name, which is also the value
// `from_desugaring = "..."` conditions match against.
func (k DesugaringKind) String() string {
	if int(k) < len(desugaringNames) {
		return desugaringNames[k]
	}
	return "DesugaringKind(" + strconv.Itoa(int(k)) + ")"
}

// IsFormatLiteral reports whether k is either kind of format literal.
func (k DesugaringKind) IsFormatLiteral() bool {
	return k == DesugaringFormatLiteral || k == DesugaringFormatLiteralExpanded
}

// ExpnKind says what produced an expansion. Only the fields selected by Tag
// are meaningful.
type ExpnKind struct {
	Tag ExpnKindTag
	// Macro and Name describe an ExpnMacro expansion. Name is the macro path
	// as written at the invocation, segments joined by "::" (rustc's
	// fast_print_path).
	Macro MacroKind
	Name  string
	// AstPass is set for ExpnAstPass.
	AstPass AstPass
	// Desugaring is set for ExpnDesugaring.
	Desugaring DesugaringKind
}

// MacroExpnKind is the kind of an expansion of macro name invoked as k.
func MacroExpnKind(k MacroKind, name string) ExpnKind {
	return ExpnKind{Tag: ExpnMacro, Macro: k, Name: name}
}

// AstPassExpnKind is the kind of an expansion produced by AST pass p.
func AstPassExpnKind(p AstPass) ExpnKind { return ExpnKind{Tag: ExpnAstPass, AstPass: p} }

// DesugaringExpnKind is the kind of an expansion produced by desugaring d.
func DesugaringExpnKind(d DesugaringKind) ExpnKind {
	return ExpnKind{Tag: ExpnDesugaring, Desugaring: d}
}

// IsMacro reports whether k is an expansion of a macro of kind mk named
// name.
func (k ExpnKind) IsMacro(mk MacroKind, name string) bool {
	return k.Tag == ExpnMacro && k.Macro == mk && k.Name == name
}

// Descr describes the expansion kind as rustc's ExpnKind::descr does.
func (k ExpnKind) Descr() string {
	switch k.Tag {
	case ExpnRoot:
		return "{{root}}"
	case ExpnMacro:
		switch k.Macro {
		case MacroAttr:
			return "#[" + k.Name + "]"
		case MacroDerive:
			return "#[derive(" + k.Name + ")]"
		}
		return k.Name + "!"
	case ExpnAstPass:
		return k.AstPass.String()
	case ExpnDesugaring:
		return "desugaring of " + k.Desugaring.String()
	}
	return "ExpnKind(" + strconv.Itoa(int(k.Tag)) + ")"
}

// ExpnData describes one expansion: what produced it, where it was invoked
// and where the producing macro was defined. It is immutable once
// registered; the pointers returned by lookups must not be written through.
type ExpnData struct {
	Kind ExpnKind
	// Parent is the expansion in which the invocation that produced this
	// expansion appears (rustc: parent_scope.expansion at resolution).
	Parent ExpnId
	// CallSite is the span of the macro invocation (for a desugaring: of the
	// desugared node). Its context leads to the enclosing expansion.
	CallSite Span
	// DefSite is the span of the macro definition; informational only, may
	// be dummy.
	DefSite Span
	// Edition is the edition of the crate defining the macro; tokens the
	// expansion produces are interpreted under it.
	Edition Edition
	// MacroDefId is the invoked macro, or [NoDef].
	MacroDefId DefId
	// ParentModule is the normal module the invoked macro is defined in, or
	// [NoDef].
	ParentModule DefId
	// LocalInnerMacros enables the `#[macro_export(local_inner_macros)]`
	// helper hack (`ident!(...)` -> `$crate::ident!(...)`).
	LocalInnerMacros bool
}

// DefaultExpnData returns expansion data with rustc's default properties:
// root parent, dummy definition site, no local_inner_macros. Pass NoDef for
// absent macroDefId / parentModule.
func DefaultExpnData(kind ExpnKind, callSite Span, edition Edition, macroDefId, parentModule DefId) ExpnData {
	return ExpnData{
		Kind:         kind,
		Parent:       RootExpn,
		CallSite:     callSite,
		Edition:      edition,
		MacroDefId:   macroDefId,
		ParentModule: parentModule,
	}
}

// IsRoot reports whether d is the data of [RootExpn].
func (d *ExpnData) IsRoot() bool { return d.Kind.Tag == ExpnRoot }

// ctxtData is the interned data of one SyntaxCtxt.
type ctxtData struct {
	// outerExpn is the most recently applied mark ("outermost" expansion:
	// the most deeply nested one).
	outerExpn         ExpnId
	outerTransparency Transparency
	parent            SyntaxCtxt
	// opaque is this context with all transparent and semi-opaque marks
	// filtered away.
	opaque SyntaxCtxt
	// opaqueAndSemiOpaque is this context with transparent marks filtered
	// away.
	opaqueAndSemiOpaque SyntaxCtxt
}

// chunkBits0 is log2 of the size of the first chunk of a chunkedSlice.
const chunkBits0 = 8

// chunkedSlice is an append-only array indexed by dense uint32 ids. Chunk k
// holds 1<<(k+chunkBits0) elements (see chunkIndex), so elements never move
// and readers need no lock: a reader that obtained an id through any
// synchronizing operation after the element was written may read it, after
// an atomic load of the chunk pointer.
type chunkedSlice[T any] struct {
	chunks [33 - chunkBits0]atomic.Pointer[[]T]
}

func chunkIndex(i uint32) (int, uint32) {
	j := uint64(i) + 1<<chunkBits0
	k := bits.Len64(j) - 1 - chunkBits0
	return k, uint32(j - uint64(1)<<(k+chunkBits0))
}

// slot returns the element for id i, allocating its chunk if needed. The
// caller holds the lock serializing writers.
func (a *chunkedSlice[T]) slot(i uint32) *T {
	k, off := chunkIndex(i)
	c := a.chunks[k].Load()
	if c == nil {
		s := make([]T, 1<<(k+chunkBits0))
		c = &s
		a.chunks[k].Store(c)
	}
	return &(*c)[off]
}

// maxCtxts bounds the number of syntax contexts so that an interning key
// (parent, expn, transparency) packs into 64 bits. rustc's bound is 2^29.
const maxCtxts = 1 << 30

// ctxtKey packs an interning key. expn is never RootExpn, so a key is never
// zero, which marks empty table slots.
func ctxtKey(parent SyntaxCtxt, expn ExpnId, t Transparency) uint64 {
	return uint64(expn)<<32 | uint64(parent)<<2 | uint64(t)
}

type ctxtSlot struct {
	key atomic.Uint64
	val atomic.Uint32
}

// ctxtTable is a linear-probing hash table from ctxtKey to SyntaxCtxt.
// Readers probe it with atomic loads; the writer (holding hyg.ctxtMu) stores
// a slot's value before its key, so a reader that sees a key sees its value.
// Slots are never removed or changed, and a full table is replaced by a
// larger copy, so a stale table is a consistent subset of the current one.
type ctxtTable struct {
	slots []ctxtSlot
	mask  uint64
	shift uint
	count int // writer only
}

const fibHash = 0x9E3779B97F4A7C15

func newCtxtTable(logSize uint) *ctxtTable {
	return &ctxtTable{
		slots: make([]ctxtSlot, 1<<logSize),
		mask:  1<<logSize - 1,
		shift: 64 - logSize,
	}
}

func (t *ctxtTable) lookup(key uint64) (SyntaxCtxt, bool) {
	i := (key * fibHash) >> t.shift
	for {
		s := &t.slots[i]
		k := s.key.Load()
		if k == key {
			return SyntaxCtxt(s.val.Load()), true
		}
		if k == 0 {
			return 0, false
		}
		i = (i + 1) & t.mask
	}
}

func (t *ctxtTable) insert(key uint64, c SyntaxCtxt) {
	i := (key * fibHash) >> t.shift
	for t.slots[i].key.Load() != 0 {
		i = (i + 1) & t.mask
	}
	t.slots[i].val.Store(uint32(c))
	t.slots[i].key.Store(key)
	t.count++
}

// hygieneData is the process-wide hygiene state.
type hygieneData struct {
	expnMu sync.Mutex
	nexpn  uint32 // guarded by expnMu
	_      [56]byte
	expns  chunkedSlice[atomic.Pointer[ExpnData]]
	meta   chunkedSlice[expnMeta]

	ctxtMu sync.Mutex
	nctxt  uint32 // guarded by ctxtMu
	_      [56]byte
	ctxts  chunkedSlice[ctxtData]
	table  atomic.Pointer[ctxtTable]
}

var hyg hygieneData

// expnMeta records which crate's metadata defines an expansion. It is set
// when the expansion is imported (before its id is published) or when an
// encoder claims a native expansion (under encodeMu).
type expnMeta struct {
	// local is the expansion's 1-based index in the HYGIENE table of crate
	// krate, or 0 while no metadata defines it.
	local uint32
	krate CrateNum
	// imported is true for expansions created by [ImportExpn].
	imported bool
	// hasHash says hash holds the expansion's stable hash (imported, or
	// stored by the encoder that defined it).
	hasHash bool
	hash    [16]byte
	// scope is the module an imported AST-pass or derive expansion was
	// invoked in, or NoDef (see [ExpnScopeModule]); valid when imported.
	scope DefId
}

// metaOf returns the metadata record of e, which must have been allocated.
func metaOf(e ExpnId) *expnMeta {
	k, off := chunkIndex(uint32(e))
	ch := hyg.meta.chunks[k].Load()
	if ch == nil && e == RootExpn {
		initHygiene()
		ch = hyg.meta.chunks[k].Load()
	}
	if ch == nil {
		badExpn(e, "invalid ExpnId")
	}
	return &(*ch)[off]
}

// hygOnce creates the root expansion and context on first use (no work at
// package initialization). Every path that finds a table empty calls
// initHygiene before giving up.
var hygOnce sync.Once

func initHygiene() { hygOnce.Do(initHygieneTables) }

func initHygieneTables() {
	hyg.expns.slot(0).Store(&ExpnData{
		Kind:         ExpnKind{Tag: ExpnRoot},
		MacroDefId:   NoDef,
		ParentModule: NoDef,
	})
	hyg.meta.slot(0)
	hyg.nexpn = 1
	*hyg.ctxts.slot(0) = ctxtData{outerTransparency: Opaque}
	hyg.nctxt = 1
	hyg.table.Store(newCtxtTable(8))
}

// data returns the data of c. Every non-root context has a non-root outer
// expansion, which catches ids that were never allocated.
func (c SyntaxCtxt) data() *ctxtData {
	k, off := chunkIndex(uint32(c))
	if ch := hyg.ctxts.chunks[k].Load(); ch != nil {
		if d := &(*ch)[off]; d.outerExpn != RootExpn || c == RootCtxt {
			return d
		}
	}
	return dataSlow(c)
}

//go:noinline
func dataSlow(c SyntaxCtxt) *ctxtData {
	if c == RootCtxt {
		initHygiene()
		return hyg.ctxts.slot(0)
	}
	badCtxt(c)
	return nil
}

//go:noinline
func badCtxt(c SyntaxCtxt) { Bugf("invalid SyntaxCtxt %d", uint32(c)) }

func checkExpnData(d *ExpnData) {
	if d.Kind.Tag == ExpnRoot {
		Bugf("hygiene: registering a non-root expansion with kind Root")
	}
}

// NewExpn registers a new expansion with the given data and returns its id
// (rustc's LocalExpnId::fresh).
func NewExpn(data ExpnData) ExpnId {
	checkExpnData(&data)
	d := new(ExpnData)
	*d = data
	return newExpn(d, nil)
}

// newExpn allocates an expansion with data d. A non-nil meta marks it as
// imported from metadata.
func newExpn(d *ExpnData, meta *expnMeta) ExpnId {
	initHygiene()
	hyg.expnMu.Lock()
	id := hyg.nexpn
	if id == ^uint32(0) {
		hyg.expnMu.Unlock()
		Unsupportedf(d.CallSite, "more than 2^32-1 macro expansions")
	}
	m := hyg.meta.slot(id)
	if meta != nil {
		*m = *meta
	}
	hyg.expns.slot(id).Store(d)
	hyg.nexpn = id + 1
	hyg.expnMu.Unlock()
	return ExpnId(id)
}

// FreshExpn reserves an expansion id whose data is not known yet (rustc's
// LocalExpnId::fresh_empty): the expander creates ids for invocations when
// it collects them and sets the data once the macro is resolved, with
// [ExpnId.SetExpnData].
func FreshExpn() ExpnId {
	initHygiene()
	hyg.expnMu.Lock()
	id := hyg.nexpn
	if id == ^uint32(0) {
		hyg.expnMu.Unlock()
		Unsupportedf(Span{}, "more than 2^32-1 macro expansions")
	}
	hyg.expns.slot(id)
	hyg.meta.slot(id)
	hyg.nexpn = id + 1
	hyg.expnMu.Unlock()
	return ExpnId(id)
}

// SetExpnData sets the data of an expansion created by [FreshExpn]. Setting
// it twice is a bug.
func (e ExpnId) SetExpnData(data ExpnData) {
	checkExpnData(&data)
	p := expnSlot(e)
	if p == nil || e == RootExpn {
		Bugf("SetExpnData: invalid ExpnId %d", uint32(e))
	}
	d := new(ExpnData)
	*d = data
	if !p.CompareAndSwap(nil, d) {
		Bugf("expansion data is reset for expansion %d", uint32(e))
	}
}

// ExpnData returns the data of e. It must have been set. The result is
// shared and must not be modified.
func (e ExpnId) ExpnData() *ExpnData {
	if p := expnSlot(e); p != nil {
		if d := p.Load(); d != nil {
			return d
		}
	}
	badExpn(e, "no expansion data for expansion")
	return nil
}

// expnSlot returns the data slot of e, or nil if e was never allocated.
func expnSlot(e ExpnId) *atomic.Pointer[ExpnData] {
	k, off := chunkIndex(uint32(e))
	if ch := hyg.expns.chunks[k].Load(); ch != nil {
		return &(*ch)[off]
	}
	if e == RootExpn {
		initHygiene()
		return expnSlot(e)
	}
	return nil
}

//go:noinline
func badExpn(e ExpnId, msg string) { Bugf("%s %d", msg, uint32(e)) }

// IsRoot reports whether e is [RootExpn].
func (e ExpnId) IsRoot() bool { return e == RootExpn }

func (e ExpnId) String() string { return "expn" + strconv.FormatUint(uint64(e), 10) }

// CallSite returns the span of the invocation that produced e.
func (e ExpnId) CallSite() Span { return e.ExpnData().CallSite }

// DefSite returns the span of the definition of the macro that produced e
// (possibly dummy).
func (e ExpnId) DefSite() Span { return e.ExpnData().DefSite }

// IsDescendantOf reports whether ancestor is e or one of its parents.
func (e ExpnId) IsDescendantOf(ancestor ExpnId) bool {
	if ancestor == RootExpn {
		return true
	}
	for e != ancestor {
		if e == RootExpn {
			return false
		}
		e = e.ExpnData().Parent
	}
	return true
}

// OuterExpnIsDescendantOf is e.IsDescendantOf(c.OuterExpn()).
func (e ExpnId) OuterExpnIsDescendantOf(c SyntaxCtxt) bool {
	if c == RootCtxt {
		return true
	}
	return e.IsDescendantOf(c.data().outerExpn)
}

// ExpansionCause returns the span of the macro invocation that originally
// caused e to happen: the outermost call site, stopping at an `include!`
// boundary. It reports false for RootExpn. `file!`, `line!` and `column!`
// report this location.
func (e ExpnId) ExpansionCause() (Span, bool) {
	var last Span
	found := false
	for e != RootExpn {
		d := e.ExpnData()
		if d.Kind.IsMacro(MacroBang, "include") {
			break
		}
		e = d.CallSite.Ctxt.OuterExpn()
		last, found = d.CallSite, true
	}
	return last, found
}

// IsRoot reports whether c is the root context.
func (c SyntaxCtxt) IsRoot() bool { return c == RootCtxt }

func (c SyntaxCtxt) String() string { return "#" + strconv.FormatUint(uint64(c), 10) }

// allocCtxt returns the context with key (parent, expn, t), creating it if
// needed (rustc's alloc_ctxt). The hit path takes no lock.
func allocCtxt(parent SyntaxCtxt, expn ExpnId, t Transparency) SyntaxCtxt {
	key := ctxtKey(parent, expn, t)
	if tab := hyg.table.Load(); tab != nil {
		if c, ok := tab.lookup(key); ok {
			return c
		}
	}
	return allocCtxtSlow(parent, expn, t, key)
}

func allocCtxtSlow(parent SyntaxCtxt, expn ExpnId, t Transparency, key uint64) SyntaxCtxt {
	initHygiene()
	hyg.ctxtMu.Lock()
	defer hyg.ctxtMu.Unlock()
	return allocCtxtLocked(parent, expn, t, key)
}

// selfCtxt stands for "the context being allocated" while its normalized
// variants are computed.
const selfCtxt = ^SyntaxCtxt(0)

func allocCtxtLocked(parent SyntaxCtxt, expn ExpnId, t Transparency, key uint64) SyntaxCtxt {
	tab := hyg.table.Load()
	if c, ok := tab.lookup(key); ok {
		return c
	}
	pd := parent.data()
	// Opaque and semi-opaque versions of the new context. They equal the
	// new context itself when the parent is already opaque (resp.
	// opaque-and-semi-opaque); rustc gets that by inserting the key before
	// recursing, here it is decided up front so that the key is published
	// only once the data is complete.
	var opaque, oas SyntaxCtxt
	switch t {
	case Transparent:
		opaque, oas = pd.opaque, pd.opaqueAndSemiOpaque
	case SemiOpaque:
		opaque = pd.opaque
		oas = selfCtxt
		if pd.opaqueAndSemiOpaque != parent {
			p := pd.opaqueAndSemiOpaque
			oas = allocCtxtLocked(p, expn, t, ctxtKey(p, expn, t))
		}
	case Opaque:
		opaque, oas = selfCtxt, selfCtxt
		if pd.opaque != parent {
			p := pd.opaque
			opaque = allocCtxtLocked(p, expn, t, ctxtKey(p, expn, t))
		}
		if pd.opaqueAndSemiOpaque != parent {
			p := pd.opaqueAndSemiOpaque
			oas = allocCtxtLocked(p, expn, t, ctxtKey(p, expn, t))
		}
	default:
		Bugf("invalid transparency %d", t)
	}
	id := SyntaxCtxt(hyg.nctxt)
	if id >= maxCtxts {
		Unsupportedf(Span{}, "more than 2^30 syntax contexts")
	}
	if opaque == selfCtxt {
		opaque = id
	}
	if oas == selfCtxt {
		oas = id
	}
	*hyg.ctxts.slot(uint32(id)) = ctxtData{
		outerExpn:           expn,
		outerTransparency:   t,
		parent:              parent,
		opaque:              opaque,
		opaqueAndSemiOpaque: oas,
	}
	hyg.nctxt++
	tab = hyg.table.Load()
	if (tab.count+1)*2 > len(tab.slots) {
		bigger := newCtxtTable(64 - tab.shift + 1)
		for i := range tab.slots {
			if k := tab.slots[i].key.Load(); k != 0 {
				bigger.insert(k, SyntaxCtxt(tab.slots[i].val.Load()))
			}
		}
		hyg.table.Store(bigger)
		tab = bigger
	}
	tab.insert(key, id)
	return id
}

// ApplyMark extends c with a mark of expansion expn (rustc's apply_mark).
//
// For a non-opaque mark whose expansion was invoked inside a macro 2.0
// expansion (i.e. a macro_rules invocation inside a `macro` definition),
// the marks of c are first re-applied on top of the call site's context, so
// the macro_rules definition behaves as if it were written at its
// invocation and the enclosing macro 2.0 stays hygienic.
func (c SyntaxCtxt) ApplyMark(expn ExpnId, t Transparency) SyntaxCtxt {
	if expn == RootExpn {
		Bugf("ApplyMark with the root expansion")
	}
	if t == Opaque {
		return allocCtxt(c, expn, t)
	}
	callSite := expn.ExpnData().CallSite.Ctxt
	if t == SemiOpaque {
		callSite = callSite.NormalizeToMacros20()
	} else {
		callSite = callSite.NormalizeToMacroRules()
	}
	if callSite == RootCtxt {
		return allocCtxt(c, expn, t)
	}
	return allocCtxt(reapplyMarks(callSite, c), expn, t)
}

// reapplyMarks applies the marks of c, innermost first, on top of base.
func reapplyMarks(base, c SyntaxCtxt) SyntaxCtxt {
	if c == RootCtxt {
		return base
	}
	d := c.data()
	return allocCtxt(reapplyMarks(base, d.parent), d.outerExpn, d.outerTransparency)
}

// RemoveMark pulls the outermost mark off c, moving it one macro definition
// level up, and returns the removed expansion (RootExpn for the root
// context).
func (c *SyntaxCtxt) RemoveMark() ExpnId {
	d := c.data()
	*c = d.parent
	return d.outerExpn
}

// Marks returns the marks of c, innermost (first applied) first.
func (c SyntaxCtxt) Marks() []Mark {
	n := 0
	for x := c; x != RootCtxt; x = x.data().parent {
		n++
	}
	marks := make([]Mark, n)
	for x := c; x != RootCtxt; {
		d := x.data()
		n--
		marks[n] = Mark{d.outerExpn, d.outerTransparency}
		x = d.parent
	}
	return marks
}

// Parent returns c without its outermost mark.
func (c SyntaxCtxt) Parent() SyntaxCtxt { return c.data().parent }

// OuterExpn returns the expansion of the outermost mark of c.
func (c SyntaxCtxt) OuterExpn() ExpnId {
	if c == RootCtxt {
		return RootExpn
	}
	return c.data().outerExpn
}

// OuterMark returns the outermost mark of c.
func (c SyntaxCtxt) OuterMark() Mark {
	d := c.data()
	return Mark{d.outerExpn, d.outerTransparency}
}

// OuterExpnData returns the data of c's outer expansion. The result is
// shared and must not be modified.
func (c SyntaxCtxt) OuterExpnData() *ExpnData { return c.OuterExpn().ExpnData() }

// NormalizeToMacros20 strips all transparent and semi-opaque marks from c:
// the context used for item ("macros 2.0") hygiene.
func (c SyntaxCtxt) NormalizeToMacros20() SyntaxCtxt {
	if c == RootCtxt {
		return c
	}
	return c.data().opaque
}

// NormalizeToMacroRules strips all transparent marks from c: the context
// used for local variable and label ("macro_rules") hygiene.
func (c SyntaxCtxt) NormalizeToMacroRules() SyntaxCtxt {
	if c == RootCtxt {
		return c
	}
	return c.data().opaqueAndSemiOpaque
}

// Adjust adjusts c for resolution in a scope created by expansion expn,
// removing the marks of expansions expn does not descend from. It returns
// the last removed expansion, whose definition scope is used to privacy
// check the resolution, and false if nothing was removed.
//
//	mod foo { pub fn f() {} }    // `f`'s context is empty
//	m!(f);
//	macro m($f:ident) {
//	    mod bar {
//	        pub fn f() {}        // `f`'s context has the mark of `m`
//	        pub fn $f() {}       // `$f`'s context is empty
//	    }
//	    foo::f();  // `foo` is outside the expansion: the mark is removed, `::foo::f`
//	    bar::f();  // `bar` is inside: unchanged, `::bar::f`
//	    bar::$f(); // unchanged, `::bar::$f`
//	}
func (c *SyntaxCtxt) Adjust(expn ExpnId) (ExpnId, bool) {
	var scope ExpnId
	found := false
	for !expn.IsDescendantOf(c.OuterExpn()) {
		scope, found = c.RemoveMark(), true
	}
	return scope, found
}

// NormalizeToMacros20AndAdjust normalizes c to macros 2.0 and then adjusts
// it like [SyntaxCtxt.Adjust].
func (c *SyntaxCtxt) NormalizeToMacros20AndAdjust(expn ExpnId) (ExpnId, bool) {
	*c = c.NormalizeToMacros20()
	return c.Adjust(expn)
}

// GlobAdjust adjusts c for resolution in a scope created by expansion expn
// through a glob import whose span is globSpan. ok is false if c cannot be
// glob-adjusted (c may then have been modified); otherwise scope (valid when
// hasScope) is the expansion whose definition scope is used for privacy
// checking, as for [SyntaxCtxt.Adjust].
//
//	m!(f);
//	macro m($i:ident) {
//	    mod foo {
//	        pub fn f() {}  // `f`'s context has the mark of `m`
//	        pub fn $i() {} // `$i`'s context is empty
//	    }
//	    n!(f);
//	    macro n($j:ident) {
//	        use foo::*;
//	        f();  // marks of `m` and `n`; the mark of `n` is removed: `foo::f`
//	        $i(); // mark of `n`, which is removed: `foo::$i`
//	        $j(); // mark of `m`: cannot be glob-adjusted, a resolution error
//	    }
//	}
func (c *SyntaxCtxt) GlobAdjust(expn ExpnId, globSpan Span) (scope ExpnId, hasScope, ok bool) {
	glob := globSpan.Ctxt.NormalizeToMacros20()
	for !expn.IsDescendantOf(glob.OuterExpn()) {
		scope, hasScope = glob.RemoveMark(), true
		if c.RemoveMark() != scope {
			return 0, false, false
		}
	}
	if _, adjusted := c.Adjust(expn); adjusted {
		return 0, false, false
	}
	return scope, hasScope, true
}

// ReverseGlobAdjust undoes [SyntaxCtxt.GlobAdjust] if possible: when it
// succeeds with scope s, GlobAdjust on the result with the same arguments
// succeeds with s and yields the original context.
func (c *SyntaxCtxt) ReverseGlobAdjust(expn ExpnId, globSpan Span) (scope ExpnId, hasScope, ok bool) {
	if _, adjusted := c.Adjust(expn); adjusted {
		return 0, false, false
	}
	glob := globSpan.Ctxt.NormalizeToMacros20()
	var buf [8]Mark
	marks := buf[:0]
	for !expn.IsDescendantOf(glob.OuterExpn()) {
		m := glob.OuterMark()
		glob = glob.Parent()
		marks = append(marks, m)
	}
	if len(marks) > 0 {
		scope, hasScope = marks[len(marks)-1].Expn, true
	}
	for i := len(marks) - 1; i >= 0; i-- {
		*c = c.ApplyMark(marks[i].Expn, marks[i].Transparency)
	}
	return scope, hasScope, true
}

// HygienicEq compares c (a use-site context) with other (a definition-site
// context) for macros 2.0 hygiene, adjusting c to expn, the expansion that
// defined the definition's parent.
func (c SyntaxCtxt) HygienicEq(other SyntaxCtxt, expn ExpnId) bool {
	n := c.NormalizeToMacros20()
	n.Adjust(expn)
	return n == other.NormalizeToMacros20()
}

// Edition returns the edition tokens with context c are interpreted under:
// that of the outer expansion's macro definition crate, or rootEdition (the
// edition of the containing source file) for the root context.
func (c SyntaxCtxt) Edition(rootEdition Edition) Edition {
	if c == RootCtxt {
		return rootEdition
	}
	return c.OuterExpnData().Edition
}

// CrateRootMark performs the context walk of rustc's resolve_crate_root for
// a path starting with ident (`$crate`, or `crate`/`::`/an edition-2015
// path root): it returns the expansion whose macro definition determines the
// crate root the path refers to. The resolver maps it to a module through
// the expansion's MacroDefId (or AST-pass scope). false means no mark
// applies and the path refers to the crate whose code is being resolved.
//
// For `$crate` the context is normalized to macro_rules; walking its marks
// from the outermost inward, the run of opaque marks and then the run of
// semi-opaque marks before it are consumed, and the result is the innermost
// mark consumed. Opaque marks that [SyntaxCtxt.ApplyMark] prepends to a
// macro_rules expansion invoked inside a `macro` are thereby ignored.
// Otherwise the context is normalized to macros 2.0 and adjusted to the root
// expansion, and the result is the last mark removed.
func CrateRootMark(ident Ident) (ExpnId, bool) {
	c := ident.Span.Ctxt
	if ident.Name != "$crate" {
		c = c.NormalizeToMacros20()
		return c.Adjust(RootExpn)
	}
	c = c.NormalizeToMacroRules()
	var result ExpnId
	found := false
	for c != RootCtxt {
		d := c.data()
		if d.outerTransparency != Opaque {
			break
		}
		result, found = d.outerExpn, true
		c = d.parent
	}
	for c != RootCtxt {
		d := c.data()
		if d.outerTransparency != SemiOpaque {
			break
		}
		result, found = d.outerExpn, true
		c = d.parent
	}
	return result, found
}

// WalkChain follows call sites from s until it reaches a span with context
// to or one not produced by an expansion.
func (s Span) WalkChain(to SyntaxCtxt) Span {
	for s.Ctxt != to && s.Ctxt != RootCtxt {
		s = s.Ctxt.OuterExpnData().CallSite
	}
	return s
}

// FromExpansion reports whether s was produced by a macro expansion or
// desugaring.
func (s Span) FromExpansion() bool { return s.Ctxt != RootCtxt }

// WithDefSiteCtxt returns s with the def-site context of expansion expn
// (proc_macro's Span::def_site, location taken from s).
func (s Span) WithDefSiteCtxt(expn ExpnId) Span {
	s.Ctxt = RootCtxt.ApplyMark(expn, Opaque)
	return s
}

// WithCallSiteCtxt returns s with the call-site context of expansion expn
// (proc_macro's Span::call_site, location taken from s).
func (s Span) WithCallSiteCtxt(expn ExpnId) Span {
	s.Ctxt = RootCtxt.ApplyMark(expn, Transparent)
	return s
}

// WithMixedSiteCtxt returns s with the mixed-site context of expansion
// expn (proc_macro's Span::mixed_site, location taken from s): macro_rules
// hygiene.
func (s Span) WithMixedSiteCtxt(expn ExpnId) Span {
	s.Ctxt = RootCtxt.ApplyMark(expn, SemiOpaque)
	return s
}

// ApplyMark returns s with a mark of expn applied to its context.
func (s Span) ApplyMark(expn ExpnId, t Transparency) Span {
	s.Ctxt = s.Ctxt.ApplyMark(expn, t)
	return s
}

// RemoveMark removes the outermost mark of s's context; see
// [SyntaxCtxt.RemoveMark].
func (s *Span) RemoveMark() ExpnId { return s.Ctxt.RemoveMark() }

// Adjust adjusts s's context; see [SyntaxCtxt.Adjust].
func (s *Span) Adjust(expn ExpnId) (ExpnId, bool) { return s.Ctxt.Adjust(expn) }

// NormalizeToMacros20AndAdjust normalizes and adjusts s's context; see
// [SyntaxCtxt.NormalizeToMacros20AndAdjust].
func (s *Span) NormalizeToMacros20AndAdjust(expn ExpnId) (ExpnId, bool) {
	return s.Ctxt.NormalizeToMacros20AndAdjust(expn)
}

// GlobAdjust glob-adjusts s's context; see [SyntaxCtxt.GlobAdjust].
func (s *Span) GlobAdjust(expn ExpnId, globSpan Span) (scope ExpnId, hasScope, ok bool) {
	return s.Ctxt.GlobAdjust(expn, globSpan)
}

// ReverseGlobAdjust undoes a glob adjustment of s's context; see
// [SyntaxCtxt.ReverseGlobAdjust].
func (s *Span) ReverseGlobAdjust(expn ExpnId, globSpan Span) (scope ExpnId, hasScope, ok bool) {
	return s.Ctxt.ReverseGlobAdjust(expn, globSpan)
}

// NormalizeToMacros20 returns s with its context normalized for item
// hygiene.
func (s Span) NormalizeToMacros20() Span {
	s.Ctxt = s.Ctxt.NormalizeToMacros20()
	return s
}

// NormalizeToMacroRules returns s with its context normalized for local
// variable hygiene.
func (s Span) NormalizeToMacroRules() Span {
	s.Ctxt = s.Ctxt.NormalizeToMacroRules()
	return s
}

// Edition returns the edition s is interpreted under: the edition of the
// crate defining the macro that produced it, or for code written directly
// in a file, the file's edition. s must not be a dummy span with the root
// context; use [SyntaxCtxt.Edition] with the crate's edition for those.
func (s Span) Edition(sm *SourceMap) Edition {
	if s.Ctxt != RootCtxt {
		return s.Ctxt.OuterExpnData().Edition
	}
	f := sm.File(s.Lo)
	if f == nil {
		Bugf("edition of span %d..%d with root context: not in any source file", s.Lo, s.Hi)
	}
	return f.Edition
}

// SourceCallsite returns s if it is not from an expansion, and otherwise the
// span of the outermost macro invocation that produced it.
func (s Span) SourceCallsite() Span {
	for s.Ctxt != RootCtxt {
		s = s.Ctxt.OuterExpnData().CallSite
	}
	return s
}

// ParentCallsite returns the call site of the expansion that produced s,
// and false if s is not from an expansion.
func (s Span) ParentCallsite() (Span, bool) {
	if s.Ctxt == RootCtxt {
		return Span{}, false
	}
	return s.Ctxt.OuterExpnData().CallSite, true
}

// SourceCallee returns the data of the outermost expansion in s's backtrace
// (the one invoked from code written directly in a file), and false if s is
// not from an expansion.
func (s Span) SourceCallee() (*ExpnData, bool) {
	var last *ExpnData
	for c := s.Ctxt; c != RootCtxt; {
		last = c.OuterExpnData()
		c = last.CallSite.Ctxt
	}
	return last, last != nil
}

// MacroBacktrace returns the expansions s went through, innermost first,
// leaving out recursive invocations (an expansion whose call site has the
// same location as the previous span).
func (s Span) MacroBacktrace() []*ExpnData {
	var out []*ExpnData
	var prev Span
	for s.Ctxt != RootCtxt {
		d := s.Ctxt.OuterExpnData()
		recursive := d.CallSite.Lo == prev.Lo && d.CallSite.Hi == prev.Hi
		prev = s
		s = d.CallSite
		if !recursive {
			out = append(out, d)
		}
	}
	return out
}

// InDeriveExpansion reports whether s was produced by a derive macro.
func (s Span) InDeriveExpansion() bool {
	k := &s.Ctxt.OuterExpnData().Kind
	return k.Tag == ExpnMacro && k.Macro == MacroDerive
}

// IsFromAsyncAwait reports whether s was produced by `async` or `.await`
// desugaring.
func (s Span) IsFromAsyncAwait() bool {
	k, ok := s.DesugaringKind()
	return ok && (k == DesugaringAsync || k == DesugaringAwait)
}

// DesugaringKind returns the desugaring that produced s, if its outermost
// mark is a desugaring.
func (s Span) DesugaringKind() (DesugaringKind, bool) {
	k := &s.Ctxt.OuterExpnData().Kind
	if k.Tag != ExpnDesugaring {
		return 0, false
	}
	return k.Desugaring, true
}

// IsDesugaring reports whether s was produced by desugaring k.
func (s Span) IsDesugaring(k DesugaringKind) bool {
	d, ok := s.DesugaringKind()
	return ok && d == k
}

// MarkWithReason returns s marked by a fresh transparent desugaring
// expansion of kind reason, called at s, under edition (rustc's
// Span::mark_with_reason; AST lowering passes s's own edition).
func (s Span) MarkWithReason(reason DesugaringKind, edition Edition) Span {
	expn := NewExpn(DefaultExpnData(DesugaringExpnKind(reason), s, edition, NoDef, NoDef))
	return s.ApplyMark(expn, Transparent)
}

// IdentKey is a comparable identifier key for maps: a name and a hygiene
// context, normalized as the key's use requires.
type IdentKey struct {
	Name string
	Ctxt SyntaxCtxt
}

func (k IdentKey) String() string { return fmt.Sprintf("%s%v", k.Name, k.Ctxt) }

// Key returns i's name and unnormalized context; equal keys mean equal
// identifiers in rustc's Ident equality.
func (i Ident) Key() IdentKey { return IdentKey{i.Name, i.Span.Ctxt} }

// Macros20Key returns i's key under item (macros 2.0) hygiene, as used for
// module-level bindings.
func (i Ident) Macros20Key() IdentKey { return IdentKey{i.Name, i.Span.Ctxt.NormalizeToMacros20()} }

// MacroRulesKey returns i's key under local variable (macro_rules)
// hygiene, as used for local bindings and labels.
func (i Ident) MacroRulesKey() IdentKey {
	return IdentKey{i.Name, i.Span.Ctxt.NormalizeToMacroRules()}
}

// Eq reports whether i and o have the same name and context (rustc's
// Ident equality).
func (i Ident) Eq(o Ident) bool { return i.Name == o.Name && i.Span.Ctxt == o.Span.Ctxt }

// NormalizeToMacros20 returns i with its context normalized for item
// hygiene.
func (i Ident) NormalizeToMacros20() Ident {
	i.Span.Ctxt = i.Span.Ctxt.NormalizeToMacros20()
	return i
}

// NormalizeToMacroRules returns i with its context normalized for local
// variable hygiene.
func (i Ident) NormalizeToMacroRules() Ident {
	i.Span.Ctxt = i.Span.Ctxt.NormalizeToMacroRules()
	return i
}

// HygienicEq compares a use-site identifier i with a definition-site
// identifier def of a field or associated item whose parent was defined by
// expansion parentExpn (rustc's TyCtxt::hygienic_eq with
// expn_that_defined(parent)).
func (i Ident) HygienicEq(def Ident, parentExpn ExpnId) bool {
	return i.Name == def.Name && i.Span.Ctxt.HygienicEq(def.Span.Ctxt, parentExpn)
}
