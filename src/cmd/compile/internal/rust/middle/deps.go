package middle

import (
	"cmp"
	"math/bits"
	"slices"
	"sync"
	"sync/atomic"
	"unsafe"

	"cmd/compile/internal/rust/base"
)

// Dependency recording (perf-design §3.4.2, C4).
//
// A cacheable computation's result is valid in a later build iff every base
// input it read still has the fingerprint it had. With recording on
// ([Ctxt.EnableDeps]), every base-input accessor calls [Ctxt.RecordInput];
// the input is added to the innermost frame of the handle's query stack.
// When a query computation ends, its frame's inputs and the sets of the
// queries it read are merged into one hash-consed [DepSet], stored with the
// memoized result and added to the caller's frame; serving the memoized
// result later adds the same set to the reader. So a frame's set is always
// the closure of the base inputs its computation (transitively) read,
// whether the values it used were computed, memoized or waited for.
// Providers are deterministic, so racing duplicate computations record
// equal sets.
//
// Work forked to other goroutines is not on the frame's stack: a provider
// that forks must run the forked work through queries, or collect its set
// with [Ctxt.Recording] in the child and add it with [Ctxt.AddDeps].
//
// With recording off, the cost is one predictable branch per base-input
// access and per memo hit.

// Fingerprint is a 128-bit content hash of a base input.
type Fingerprint [2]uint64

// DepKind is the kind of a base input.
type DepKind uint32

const (
	// DepIncomplete marks a set that read a base input without a
	// fingerprint provider: the set is not valid for caching.
	DepIncomplete DepKind = iota
	// DepOwnerSig: the signature part of owner Key (HIR without bodies,
	// attributes).
	DepOwnerSig
	// DepOwnerBody: the bodies of owner Key.
	DepOwnerBody
	// DepOwnerPos: the base source position of owner Key.
	DepOwnerPos
	// DepDefEntry: the def-table entry of Key (kind and kind payload; the
	// def-path hash Key covers parent, name and disambiguator).
	DepDefEntry
	// DepImplSet: the impls of trait Key in crate Crate.
	DepImplSet
	// DepCrateTable: crate-level table Sub of crate Crate.
	DepCrateTable
	// DepCrateInterface: the whole interface of crate Crate (the overflow
	// guard's coarse replacement for its owner-level inputs).
	DepCrateInterface
)

// CrateTable identifies a crate-level table (DepCrateTable).
type CrateTable uint32

const (
	CrateTableLangItems CrateTable = iota
	CrateTableDiagnosticItems
	CrateTableFeatures
	CrateTableCodegenRoots
	CrateTableDeps
	CrateTableNativeLibs
	CrateTableIncoherentImpls
	// CrateTableDefs is the def table of an upstream crate (kinds,
	// parents, names); reads of upstream definitions record it. Its
	// fingerprint must not depend on positions (def spans): use
	// DefTableFingerprint.
	CrateTableDefs
)

// crateTableRootDeps is the builder bit (not a CrateTable) for the root
// crate's Deps table alone: whole-program reads depend on which crates are
// loaded.
const crateTableRootDeps = 31

// DepInput is one recorded base input: what was read (Kind, the crate's
// stable id, a def-path hash or table id) and its fingerprint at the time.
// It is plain memory and ordered for set canonicalization.
type DepInput struct {
	Kind DepKind
	Sub  uint32 // CrateTable for DepCrateTable
	// Crate is the stable crate id of Key's definition, or of the table's
	// crate for DepCrateTable and DepCrateInterface.
	Crate uint64
	// Crate2 is the stable crate id of the impls' crate for DepImplSet.
	Crate2 uint64
	Key    uint64 // def-path hash (owner, def, trait)
	FP     Fingerprint
}

func compareDepInput(a, b DepInput) int {
	if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Crate, b.Crate); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Key, b.Key); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Crate2, b.Crate2); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Sub, b.Sub); c != 0 {
		return c
	}
	if c := cmp.Compare(a.FP[0], b.FP[0]); c != 0 {
		return c
	}
	return cmp.Compare(a.FP[1], b.FP[1])
}

// DepOverflow is the size above which a set is coarsened to crate
// interfaces (perf-design §3.4.2 overflow guard).
const DepOverflow = 4096

// DepSet is a hash-consed set of base inputs; equal constructions are the
// same pointer. It is stored as a node of a DAG: what its own computation
// read, kept compact (explicit inputs, root-crate definitions, a bitset of
// upstream crates whose def tables were read, traits whose impls were
// read, whole-program tables read), plus the sets of the memoized results
// it used. Building a result's set therefore costs O(own reads + results
// read); the closure is expanded with its fingerprints only when Inputs
// (or Complete, Contains) is asked, and cached. The zero value is the
// empty set.
type DepSet struct{ p *depSetData }

type depSetData struct {
	g        *global
	own      []DepInput    // sorted, duplicate-free
	defs     []base.DefId  // root-crate def-table entries, sorted
	crates   []uint64      // bit c: crate c's def table read
	traits   []base.DefId  // impl sets read (every crate), sorted
	tables   uint32        // bit t: crate table t read in every crate
	ctabs    []uint64      // crate<<8 | table, sorted
	children []*depSetData // distinct
	hash     uint64
	// complete: every input of the DAG below has (or will get) a
	// fingerprint; computed when the node is interned.
	complete bool
	flat     atomic.Pointer[flatDeps]
	// ownExp caches the node's own reads expanded into inputs.
	ownExp atomic.Pointer[[]DepInput]
}

type flatDeps struct {
	inputs   []DepInput
	complete bool
}

// Inputs returns the closure's inputs in canonical order, coarsened to
// crate interfaces above DepOverflow (shared; do not modify).
func (s DepSet) Inputs() []DepInput {
	if s.p == nil {
		return nil
	}
	return s.p.flatten().inputs
}

// Len returns the number of inputs of the closure.
func (s DepSet) Len() int { return len(s.Inputs()) }

// IsEmpty reports whether s has no inputs.
func (s DepSet) IsEmpty() bool { return s.p == nil }

// Complete reports whether every input of s has a fingerprint, i.e. s can
// validate a cached result. It does not flatten s. (Inputs, the flat
// form, may additionally contain DepIncomplete when coarsening above
// DepOverflow meets a crate without a registered interface fingerprint;
// the DAG forms, Visit and DepTable, never coarsen.)
func (s DepSet) Complete() bool { return s.p == nil || s.p.complete }

// Visit calls f with the inputs of every node of s's DAG, each node once
// (an input read by several nodes may be reported more than once). It
// does not build the flat closure; each node's own inputs are expanded
// once and cached.
func (s DepSet) Visit(f func(DepInput)) {
	if s.p == nil {
		return
	}
	seen := map[*depSetData]bool{}
	var walk func(x *depSetData)
	walk = func(x *depSetData) {
		if seen[x] {
			return
		}
		seen[x] = true
		for _, in := range x.ownInputs() {
			f(in)
		}
		for _, c := range x.children {
			walk(c)
		}
	}
	walk(s.p)
}

// ownInputs returns the node's own reads expanded into inputs (cached).
func (d *depSetData) ownInputs() []DepInput {
	if p := d.ownExp.Load(); p != nil {
		return *p
	}
	b := depBuilder{inputs: d.own, defs: d.defs, crates: d.crates, traits: d.traits, tables: d.tables, ctabs: d.ctabs}
	ins := (&Ctxt{g: d.g}).expand(&b)
	slices.SortFunc(ins, compareDepInput)
	ins = slices.Compact(ins)
	d.ownExp.Store(&ins)
	return ins
}

// Contains reports whether the closure of s contains in.
func (s DepSet) Contains(in DepInput) bool {
	_, ok := slices.BinarySearchFunc(s.Inputs(), in, compareDepInput)
	return ok
}

func (d *depSetData) flatten() *flatDeps {
	if f := d.flat.Load(); f != nil {
		return f
	}
	// Union the compact parts over the DAG, then expand once.
	var u depBuilder
	seen := map[*depSetData]bool{}
	var walk func(x *depSetData)
	walk = func(x *depSetData) {
		if seen[x] {
			return
		}
		seen[x] = true
		u.inputs = append(u.inputs, x.own...)
		u.defs = append(u.defs, x.defs...)
		u.traits = append(u.traits, x.traits...)
		u.tables |= x.tables
		u.ctabs = append(u.ctabs, x.ctabs...)
		u.orCrates(x.crates)
		for _, c := range x.children {
			walk(c)
		}
	}
	walk(d)
	tcx := &Ctxt{g: d.g}
	all := tcx.expand(&u)
	slices.SortFunc(all, compareDepInput)
	all = slices.Compact(all)
	if len(all) > DepOverflow {
		all = coarsen(all)
	}
	f := &flatDeps{inputs: all, complete: len(all) == 0 || all[0].Kind != DepIncomplete}
	d.flat.Store(f)
	return f
}

// depShard is one shard of a compilation's hash-consing table of sets.
type depShard struct {
	mu sync.Mutex
	m  map[uint64][]*depSetData
	_  [40]byte
}

func hashInputs(h uint64, ins []DepInput) uint64 {
	if len(ins) == 0 {
		return h
	}
	return h*0x9E3779B97F4A7C15 ^ memHash(unsafe.Pointer(&ins[0]), len(ins)*int(unsafe.Sizeof(DepInput{}))/4)
}

func hashDefs(h uint64, ds []base.DefId) uint64 {
	if len(ds) == 0 {
		return h
	}
	return h*0xC2B2AE3D27D4EB4F ^ memHash(unsafe.Pointer(&ds[0]), len(ds)*2)
}

func hashWords(h uint64, ws []uint64) uint64 {
	if len(ws) == 0 {
		return h
	}
	return h*0x165667B19E3779F9 ^ memHash(unsafe.Pointer(&ws[0]), len(ws)*2)
}

// intern returns the canonical set of b's (canonicalized) contents.
func (g *global) intern(b *depBuilder) DepSet {
	h := hashInputs(uint64(b.tables), b.inputs)
	h = hashDefs(h, b.defs)
	h = hashDefs(h^1, b.traits)
	h = hashWords(h, trimWords(b.crates))
	h = hashWords(h^2, b.ctabs)
	for _, c := range b.sets {
		h = h*0x9E3779B97F4A7C15 ^ c.hash
	}
	h ^= h >> 29
	sh := &g.depSets[h>>58]
	sh.mu.Lock()
	defer sh.mu.Unlock()
	for _, d := range sh.m[h] {
		if d.tables == b.tables && slices.Equal(d.own, b.inputs) && slices.Equal(d.defs, b.defs) &&
			slices.Equal(d.traits, b.traits) && slices.Equal(d.crates, trimWords(b.crates)) && slices.Equal(d.ctabs, b.ctabs) && slices.Equal(d.children, b.sets) {
			return DepSet{d}
		}
	}
	d := &depSetData{g: g, own: slices.Clone(b.inputs), defs: slices.Clone(b.defs), traits: slices.Clone(b.traits),
		crates: slices.Clone(trimWords(b.crates)), tables: b.tables, ctabs: slices.Clone(b.ctabs), children: slices.Clone(b.sets), hash: h}
	d.complete = g.compactComplete(d)
	if sh.m == nil {
		sh.m = make(map[uint64][]*depSetData)
	}
	sh.m[h] = append(sh.m[h], d)
	return DepSet{d}
}

// compactComplete computes d.complete: its explicit inputs have
// fingerprints (no DepIncomplete), the fingerprint queries its compact
// reads need have providers, and its children are complete.
func (g *global) compactComplete(d *depSetData) bool {
	if len(d.own) > 0 && d.own[0].Kind == DepIncomplete {
		return false
	}
	ct := CrateTableFingerprintQuery
	ctLocal, ctExt := hasLocalProvider(g, ct), hasExternProvider(g, ct)
	isLocal := hasLocalProvider(g, ImplSetFingerprintQuery)
	isExt := hasExternProvider(g, ImplSetFingerprintQuery)
	// ok reports whether crate c's inputs of a query with these providers
	// have fingerprints: locally for the root crate, from metadata
	// otherwise.
	root := ^base.CrateNum(0)
	if g.sess != nil && g.sess.Graph != nil {
		root = g.sess.Graph.Root
	}
	ok := func(c base.CrateNum, local, ext bool) bool {
		if c == root {
			return local
		}
		return ext && g.fromMetadata(c)
	}
	for w, bits := range d.crates {
		for ; bits != 0; bits &= bits - 1 {
			if !ok(base.CrateNum(w*64+bitsTrailing(bits)), ctLocal, ctExt) {
				return false
			}
		}
	}
	for _, x := range d.ctabs {
		if !ok(base.CrateNum(x>>8), ctLocal, ctExt) {
			return false
		}
	}
	// Tables and impl sets read in every crate.
	allMeta := g.upstreamFromMetadata()
	if d.tables != 0 && !(ctLocal && ctExt && allMeta) {
		return false
	}
	if len(d.traits) > 0 && !(isLocal && isExt && allMeta) {
		return false
	}
	for _, c := range d.children {
		if !c.complete {
			return false
		}
	}
	return true
}

// fromMetadata reports whether crate c was loaded from metadata (its def
// table is a closed extern table) rather than expanded in this process.
func (g *global) fromMetadata(c base.CrateNum) bool {
	cd := g.defs.crate(c, false)
	return cd != nil && cd.ext != nil
}

// upstreamFromMetadata reports whether every crate but the root was
// loaded from metadata.
func (g *global) upstreamFromMetadata() bool {
	if g.sess == nil || g.sess.Graph == nil {
		return true
	}
	for _, cn := range (&Ctxt{g: g}).loadedCrates() {
		if cn != g.sess.Graph.Root && !g.fromMetadata(cn) {
			return false
		}
	}
	return true
}

// loadedCrates returns the crates that are part of the program (design
// §5.1.1); every query treats the others as empty, so whole-program reads
// (lang items, trait impls) depend on the loaded crates only. Which crates
// are loaded is itself recorded through the root crate's Deps table (see
// recordAllCrateTables, recordTraitImpls). Without a crate_loaded
// provider (unit tests) every crate counts.
func (tcx *Ctxt) loadedCrates() []base.CrateNum {
	g := tcx.g
	g.loadedOnce.Do(func() {
		if g.sess == nil || g.sess.Graph == nil {
			return
		}
		has := CrateLoadedQuery.HasProvider(tcx)
		for c := range g.sess.Graph.Crates {
			cn := base.CrateNum(c)
			if !has || tcx.CrateLoaded(cn) {
				g.loaded = append(g.loaded, cn)
			}
		}
	})
	return g.loaded
}

func bitsTrailing(x uint64) int { return bits.TrailingZeros64(x) }

func hasLocalProvider[K comparable, V any](g *global, q *Query[K, V]) bool {
	return g.overrides[q.info.id].p.Load() != nil || q.provider.Load() != nil
}

func hasExternProvider[K comparable, V any](g *global, q *Query[K, V]) bool {
	return g.overrides[q.info.id].ext.Load() != nil || q.extern.Load() != nil
}

func trimWords(ws []uint64) []uint64 {
	for len(ws) > 0 && ws[len(ws)-1] == 0 {
		ws = ws[:len(ws)-1]
	}
	return ws
}

// NewDepSet returns the set of ins (any order, duplicates allowed) in the
// compilation of tcx.
func (tcx *Ctxt) NewDepSet(ins ...DepInput) DepSet {
	if len(ins) == 0 {
		return DepSet{}
	}
	b := depBuilder{inputs: slices.Clone(ins)}
	b.canon()
	return tcx.g.intern(&b)
}

// depBuilder accumulates a frame's reads.
type depBuilder struct {
	inputs []DepInput
	defs   []base.DefId // root-crate def-table entries read
	crates []uint64     // bit c: crate c's def table read
	traits []base.DefId // impl sets read (in every crate)
	tables uint32       // bit t: crate table t read in every crate
	ctabs  []uint64     // crate<<8 | table: one crate's table read
	sets   []*depSetData
	// seen indexes sets once there are many (a body reads thousands of
	// memoized results, many of them repeatedly).
	seen map[*depSetData]struct{}
}

func (b *depBuilder) setCrate(c base.CrateNum) {
	w := int(c / 64)
	for len(b.crates) <= w {
		b.crates = append(b.crates, 0)
	}
	b.crates[w] |= 1 << (c % 64)
}

func (b *depBuilder) orCrates(ws []uint64) {
	for len(b.crates) < len(ws) {
		b.crates = append(b.crates, 0)
	}
	for i, w := range ws {
		b.crates[i] |= w
	}
}

func (b *depBuilder) empty() bool {
	return len(b.inputs) == 0 && len(b.defs) == 0 && len(b.traits) == 0 && b.tables == 0 &&
		len(b.ctabs) == 0 && len(trimWords(b.crates)) == 0
}

// canon sorts and deduplicates the builder's lists.
func (b *depBuilder) canon() {
	if len(b.inputs) > 1 {
		slices.SortFunc(b.inputs, compareDepInput)
		b.inputs = slices.Compact(b.inputs)
	}
	if len(b.defs) > 1 {
		slices.SortFunc(b.defs, compareDefId)
		b.defs = slices.Compact(b.defs)
	}
	if len(b.traits) > 1 {
		slices.SortFunc(b.traits, compareDefId)
		b.traits = slices.Compact(b.traits)
	}
	if len(b.ctabs) > 1 {
		slices.Sort(b.ctabs)
		b.ctabs = slices.Compact(b.ctabs)
	}
}

func (b *depBuilder) addSet(d *depSetData) {
	if d == nil {
		return
	}
	if b.seen != nil {
		if _, ok := b.seen[d]; ok {
			return
		}
		b.seen[d] = struct{}{}
		b.sets = append(b.sets, d)
		return
	}
	for _, x := range b.sets {
		if x == d {
			return
		}
	}
	b.sets = append(b.sets, d)
	if len(b.sets) == 16 {
		b.seen = make(map[*depSetData]struct{}, 64)
		for _, x := range b.sets {
			b.seen[x] = struct{}{}
		}
	}
}

// EnableDeps turns dependency recording on for the compilation (before
// queries run; middle.New enables it when GORUSTC_DEPS=1).
func (tcx *Ctxt) EnableDeps() { tcx.g.depsOn = true }

// DepsEnabled reports whether dependency recording is on.
func (tcx *Ctxt) DepsEnabled() bool { return tcx.g.depsOn }

// recording reports whether an input read now is recorded.
func (tcx *Ctxt) recording() bool {
	return tcx.g.depsOn && tcx.noRecord == 0 && len(tcx.stack) != 0
}

func (tcx *Ctxt) top() *depBuilder { return &tcx.stack[len(tcx.stack)-1].deps }

// RecordInput records that the current computation read base input in.
func (tcx *Ctxt) RecordInput(in DepInput) {
	if tcx.recording() {
		b := tcx.top()
		b.inputs = append(b.inputs, in)
	}
}

// Untracked runs f with dependency recording suspended (computing base
// fingerprints, encoding metadata): nothing f reads is recorded.
func (tcx *Ctxt) Untracked(f func()) {
	tcx.noRecord++
	defer func() { tcx.noRecord-- }()
	f()
}

// AddDeps adds the inputs of s to the current computation (results of
// work done on other goroutines).
func (tcx *Ctxt) AddDeps(s DepSet) {
	if tcx.g.depsOn {
		tcx.addDeps(s)
	}
}

func (tcx *Ctxt) addDeps(s DepSet) {
	if s.p == nil || tcx.noRecord != 0 || len(tcx.stack) == 0 {
		return
	}
	tcx.top().addSet(s.p)
}

// Recording runs f and returns the set of base inputs f read; the inputs
// are also added to the enclosing computation. With recording off it runs
// f and returns the empty set.
func (tcx *Ctxt) Recording(f func()) (s DepSet) {
	if !tcx.g.depsOn {
		f()
		return DepSet{}
	}
	n := len(tcx.stack)
	tcx.stack = append(tcx.stack, frame{})
	finished := false
	defer func() {
		if finished {
			s = tcx.finishFrame(n)
		}
		tcx.stack[n] = frame{}
		tcx.stack = tcx.stack[:n]
		if finished {
			tcx.addDeps(s)
		}
	}()
	f()
	finished = true
	return s
}

// snapshotDeps returns the set of the inputs the current computation has
// read so far.
func (tcx *Ctxt) snapshotDeps() DepSet {
	if len(tcx.stack) == 0 {
		return DepSet{}
	}
	return tcx.mergeBuilder(len(tcx.stack)-1, false)
}

// finishFrame turns frame n's builder into its set.
func (tcx *Ctxt) finishFrame(n int) DepSet { return tcx.mergeBuilder(n, true) }

func (tcx *Ctxt) mergeBuilder(n int, final bool) DepSet {
	b := &tcx.stack[n].deps
	var s DepSet
	switch {
	case b.empty() && len(b.sets) == 0:
	case b.empty() && len(b.sets) == 1:
		s = DepSet{b.sets[0]}
	default:
		b.canon()
		s = tcx.g.intern(b)
	}
	if final {
		*b = depBuilder{}
	}
	return s
}

// expand returns b's reads as inputs with fingerprints, computed with
// recording suspended.
func (tcx *Ctxt) expand(b *depBuilder) []DepInput {
	own := slices.Clone(b.inputs)
	tcx.noRecord++
	defer func() { tcx.noRecord-- }()
	if len(b.defs) > 0 {
		slices.SortFunc(b.defs, compareDefId)
		for _, d := range slices.Compact(b.defs) {
			own = append(own, tcx.defEntryInput(d))
		}
	}
	g := tcx.g.sess.Graph
	if g == nil {
		return own
	}
	for w, bits := range b.crates {
		for ; bits != 0; bits &= bits - 1 {
			cn := base.CrateNum(w*64 + trailingZeros(bits))
			fp, ok := fingerprint(tcx, CrateTableFingerprintQuery, CrateTableKey{cn, CrateTableDefs})
			own = appendFP(own, DepInput{Kind: DepCrateTable, Sub: uint32(CrateTableDefs), Crate: tcx.stableID(cn)}, fp, ok)
		}
	}
	if len(b.traits) > 0 {
		slices.SortFunc(b.traits, compareDefId)
		for _, tr := range slices.Compact(b.traits) {
			dph, trCrate := tcx.DefPathHash(tr), tcx.stableID(tr.Krate)
			for _, cn := range tcx.loadedCrates() {
				fp, ok := fingerprint(tcx, ImplSetFingerprintQuery, ImplSetKey{tr, cn})
				own = appendFP(own, DepInput{Kind: DepImplSet, Crate: trCrate, Crate2: tcx.stableID(cn), Key: dph}, fp, ok)
			}
		}
	}
	if len(b.ctabs) > 0 {
		slices.Sort(b.ctabs)
		for _, x := range slices.Compact(b.ctabs) {
			cn, t := base.CrateNum(x>>8), CrateTable(x&0xff)
			fp, ok := fingerprint(tcx, CrateTableFingerprintQuery, CrateTableKey{cn, t})
			own = appendFP(own, DepInput{Kind: DepCrateTable, Sub: uint32(t), Crate: tcx.stableID(cn)}, fp, ok)
		}
	}
	if b.tables&(1<<crateTableRootDeps) != 0 {
		root := tcx.LocalCrate()
		fp, ok := fingerprint(tcx, CrateTableFingerprintQuery, CrateTableKey{root, CrateTableDeps})
		own = appendFP(own, DepInput{Kind: DepCrateTable, Sub: uint32(CrateTableDeps), Crate: tcx.stableID(root)}, fp, ok)
	}
	for t := CrateTable(0); b.tables>>t != 0; t++ {
		if b.tables&(1<<t) == 0 || t == crateTableRootDeps {
			continue
		}
		for _, cn := range tcx.loadedCrates() {
			fp, ok := fingerprint(tcx, CrateTableFingerprintQuery, CrateTableKey{cn, t})
			own = appendFP(own, DepInput{Kind: DepCrateTable, Sub: uint32(t), Crate: tcx.stableID(cn)}, fp, ok)
		}
	}
	return own
}

func trailingZeros(x uint64) int { return bits.TrailingZeros64(x) }

func compareDefId(a, b base.DefId) int {
	if c := cmp.Compare(a.Krate, b.Krate); c != 0 {
		return c
	}
	return cmp.Compare(a.Index, b.Index)
}

func appendFP(own []DepInput, in DepInput, fp Fingerprint, ok bool) []DepInput {
	if !ok {
		own = append(own, DepInput{Kind: DepIncomplete})
	}
	in.FP = fp
	return append(own, in)
}

// coarsen replaces the owner-level inputs of an oversized set by the
// interface fingerprints of the crates they belong to; crate tables and
// incompleteness are kept. The interface fingerprints are those registered
// with the crate's stable id (see SetCrateInterfaceFingerprint); a crate
// without one makes the set incomplete.
func coarsen(all []DepInput) []DepInput {
	var out []DepInput
	crates := map[uint64]bool{}
	for _, in := range all {
		switch in.Kind {
		case DepIncomplete, DepCrateTable, DepCrateInterface:
			out = append(out, in)
		default:
			crates[in.Crate] = true
		}
	}
	for id := range crates {
		if fp, ok := crateInterfaceFPs.Load(id); ok {
			out = append(out, DepInput{Kind: DepCrateInterface, Crate: id, FP: fp.(Fingerprint)})
		} else {
			out = append(out, DepInput{Kind: DepIncomplete})
		}
	}
	slices.SortFunc(out, compareDepInput)
	return slices.Compact(out)
}

// crateInterfaceFPs maps stable crate ids to their interface fingerprints
// (process-wide: a stable id names the same crate contents in every
// session of the process).
var crateInterfaceFPs sync.Map

// SetCrateInterfaceFingerprint registers the interface fingerprint of the
// crate with stable id id (metadata header interfaceHash), used by the
// overflow guard.
func SetCrateInterfaceFingerprint(id uint64, fp Fingerprint) { crateInterfaceFPs.Store(id, fp) }

// ---- fingerprints of base inputs ----

// The fingerprint queries are provided by the stages that own the inputs
// (HIR owner hashes, impl tables, crate tables) and by metadata for
// upstream crates. Fingerprints are read with recording suspended: they are
// the base, not derived results.
var (
	// OwnerSigFingerprintQuery: the fingerprint of the signature part of
	// HIR owner def (HIR minus bodies, attributes).
	OwnerSigFingerprintQuery = NewQuery[base.DefId, Fingerprint]("owner_sig_fingerprint")
	// OwnerBodyFingerprintQuery: the fingerprint of the bodies of HIR
	// owner def.
	OwnerBodyFingerprintQuery = NewQuery[base.DefId, Fingerprint]("owner_body_fingerprint")
	// OwnerPosFingerprintQuery: the fingerprint of the base source position
	// (file, line, column) of HIR owner def.
	OwnerPosFingerprintQuery = NewQuery[base.DefId, Fingerprint]("owner_pos_fingerprint")
	// ImplSetFingerprintQuery: the fingerprint of the impls of a trait in
	// one crate (including "no impls").
	ImplSetFingerprintQuery = NewQuery[ImplSetKey, Fingerprint]("impl_set_fingerprint")
	// CrateTableFingerprintQuery: the fingerprint of a crate-level table.
	CrateTableFingerprintQuery = NewQuery[CrateTableKey, Fingerprint]("crate_table_fingerprint")
)

// ImplSetKey names the impls of Trait in Crate.
type ImplSetKey struct {
	Trait base.DefId
	Crate base.CrateNum
}

// KeyCrate implements CrateKey.
func (k ImplSetKey) KeyCrate() base.CrateNum { return k.Crate }

// CrateTableKey names a crate-level table.
type CrateTableKey struct {
	Crate base.CrateNum
	Table CrateTable
}

// KeyCrate implements CrateKey.
func (k CrateTableKey) KeyCrate() base.CrateNum { return k.Crate }

// fingerprint reads a fingerprint query with recording suspended; false if
// the query has no provider for key.
func fingerprint[K comparable](tcx *Ctxt, q *Query[K, Fingerprint], key K) (Fingerprint, bool) {
	if e := q.lookup(tcx, &key); e != nil {
		return e.v, true
	}
	// Local fingerprint providers serve the root crate only: upstream
	// crates expanded in this process may have released their state after
	// their eager phase. Upstream fingerprints come from metadata (extern
	// providers) for crates loaded from it; any other upstream input is
	// unknown.
	if c, ok := q.keyCrateOf(key); ok && c != tcx.LocalCrate() && !(tcx.g.fromMetadata(c) && q.hasExtern(tcx)) {
		return Fingerprint{}, false
	}
	if q.providerFor(tcx, any(key)) == nil {
		return Fingerprint{}, false
	}
	tcx.noRecord++
	defer func() { tcx.noRecord-- }()
	return q.Get(tcx, key), true
}

func (tcx *Ctxt) stableID(c base.CrateNum) uint64 { return tcx.Crate(c).StableID }

func (tcx *Ctxt) recordOwner(kind DepKind, q *Query[base.DefId, Fingerprint], owner base.DefId) {
	if !tcx.recording() {
		return
	}
	in := DepInput{Kind: kind, Crate: tcx.stableID(owner.Krate), Key: tcx.defPathHashRaw(owner)}
	fp, ok := fingerprint(tcx, q, owner)
	b := tcx.top()
	b.inputs = appendFP(b.inputs, in, fp, ok)
}

// RecordOwnerSig records a read of the signature part of HIR owner
// (owner-level HIR accessors that do not descend into bodies; attributes).
func (tcx *Ctxt) RecordOwnerSig(owner base.DefId) {
	tcx.recordOwner(DepOwnerSig, OwnerSigFingerprintQuery, owner)
}

// RecordOwnerBody records a read of a body of HIR owner.
func (tcx *Ctxt) RecordOwnerBody(owner base.DefId) {
	tcx.recordOwner(DepOwnerBody, OwnerBodyFingerprintQuery, owner)
}

// RecordOwnerPos records a read of the absolute source position of a span
// inside HIR owner (panic locations, #[track_caller], line/column).
func (tcx *Ctxt) RecordOwnerPos(owner base.DefId) {
	tcx.recordOwner(DepOwnerPos, OwnerPosFingerprintQuery, owner)
}

// RecordImplSet records a read of the impls of trait in crate c.
func (tcx *Ctxt) RecordImplSet(trait base.DefId, c base.CrateNum) {
	if !tcx.recording() {
		return
	}
	in := DepInput{Kind: DepImplSet, Crate: tcx.stableID(trait.Krate), Crate2: tcx.stableID(c), Key: tcx.defPathHashRaw(trait)}
	fp, ok := fingerprint(tcx, ImplSetFingerprintQuery, ImplSetKey{trait, c})
	b := tcx.top()
	b.inputs = appendFP(b.inputs, in, fp, ok)
}

// recordTraitImpls records a read of the impls of trait in every crate.
func (tcx *Ctxt) recordTraitImpls(trait base.DefId) {
	if tcx.recording() {
		b := tcx.top()
		b.tables |= 1 << crateTableRootDeps
		if n := len(b.traits); n == 0 || b.traits[n-1] != trait {
			b.traits = append(b.traits, trait)
		}
	}
}

// RecordCrateTable records a read of crate-level table t of crate c. It
// is cheap (the fingerprint is taken when the set is expanded), so hot
// accessors may call it on every read.
func (tcx *Ctxt) RecordCrateTable(c base.CrateNum, t CrateTable) {
	if !tcx.recording() {
		return
	}
	b := tcx.top()
	x := uint64(c)<<8 | uint64(t)
	if n := len(b.ctabs); n == 0 || b.ctabs[n-1] != x {
		b.ctabs = append(b.ctabs, x)
	}
}

// recordAllCrateTables records a read of table t in every crate.
func (tcx *Ctxt) recordAllCrateTables(t CrateTable) {
	if tcx.recording() {
		tcx.top().tables |= 1<<t | 1<<crateTableRootDeps
	}
}

// recordDefEntry records a read of def's def-table entry: per definition
// for the root crate, as the whole def table for upstream crates (which
// change only when the crate is rebuilt).
func (tcx *Ctxt) recordDefEntry(def base.DefId) {
	if !tcx.recording() {
		return
	}
	b := tcx.top()
	if def.Krate != tcx.LocalCrate() {
		b.setCrate(def.Krate)
		return
	}
	if n := len(b.defs); n == 0 || b.defs[n-1] != def {
		b.defs = append(b.defs, def)
	}
}

// defEntryInput returns the input of def's def-table entry: its def-path
// hash (parent, name, disambiguator) and kind with payload.
func (tcx *Ctxt) defEntryInput(def base.DefId) DepInput {
	d := tcx.defDataRaw(def)
	dph := tcx.defPathHashRaw(def)
	var flags uint64
	if d.StaticMut {
		flags |= 1
	}
	if d.StaticNested {
		flags |= 2
	}
	if d.ImplOfTrait {
		flags |= 4
	}
	fp := Fingerprint{uint64(d.Kind) | uint64(d.CtorOf)<<8 | uint64(d.CtorKind)<<16 | uint64(d.MacroKind)<<24 | flags<<32, dph}
	return DepInput{Kind: DepDefEntry, Crate: tcx.stableID(def.Krate), Key: dph, FP: fp}
}

// DefTableFingerprint is the fingerprint of crate c's def table for
// CrateTableDefs: every definition's def-path hash, kind and kind payload,
// in DefIndex order. Spans are excluded, so edits that only move code do
// not change it (positions reach outputs only through DepOwnerPos).
func (tcx *Ctxt) DefTableFingerprint(c base.CrateNum) Fingerprint {
	tcx.noRecord++
	defer func() { tcx.noRecord-- }()
	var fp Fingerprint
	n := tcx.NumDefs(c)
	for i := range n {
		in := tcx.defEntryInput(base.DefId{Krate: c, Index: base.DefIndex(i)})
		fp[0] = (fp[0]^in.FP[0])*0x9E3779B97F4A7C15 + uint64(i)
		fp[1] = (fp[1]^in.FP[1])*0xC2B2AE3D27D4EB4F ^ fp[0]>>29
	}
	fp[0] ^= uint64(n)
	return fp
}

// defPathHashRaw is DefPathHash without recording.
func (tcx *Ctxt) defPathHashRaw(def base.DefId) uint64 {
	tcx.noRecord++
	defer func() { tcx.noRecord-- }()
	return tcx.DefPathHash(def)
}

// ---- validation ----

// DepsValid reports whether every input of ins still has its recorded
// fingerprint in this compilation: definitions are found by (stable crate
// id, def-path hash) and fingerprints recomputed with the same providers
// the recorder uses. An incomplete input, an unknown crate or definition,
// or a fingerprint without provider makes it false. Lookups after the
// first per crate allocate nothing.
func (tcx *Ctxt) DepsValid(ins []DepInput) bool {
	tcx.noRecord++
	defer func() { tcx.noRecord-- }()
	for i := range ins {
		if !tcx.depValid(&ins[i]) {
			return false
		}
	}
	return true
}

func (tcx *Ctxt) depValid(in *DepInput) bool {
	switch in.Kind {
	case DepIncomplete:
		return false
	case DepDefEntry:
		d, ok := tcx.DefIdOfStable(in.Crate, in.Key)
		return ok && tcx.defEntryInput(d).FP == in.FP
	case DepOwnerSig, DepOwnerBody, DepOwnerPos:
		d, ok := tcx.DefIdOfStable(in.Crate, in.Key)
		if !ok {
			return false
		}
		q := OwnerSigFingerprintQuery
		switch in.Kind {
		case DepOwnerBody:
			q = OwnerBodyFingerprintQuery
		case DepOwnerPos:
			q = OwnerPosFingerprintQuery
		}
		fp, ok := fingerprint(tcx, q, d)
		return ok && fp == in.FP
	case DepImplSet:
		tr, ok := tcx.DefIdOfStable(in.Crate, in.Key)
		c, ok2 := tcx.crateOfStable(in.Crate2)
		if !ok || !ok2 {
			return false
		}
		fp, ok := fingerprint(tcx, ImplSetFingerprintQuery, ImplSetKey{tr, c})
		return ok && fp == in.FP
	case DepCrateTable:
		c, ok := tcx.crateOfStable(in.Crate)
		if !ok {
			return false
		}
		fp, ok := fingerprint(tcx, CrateTableFingerprintQuery, CrateTableKey{c, CrateTable(in.Sub)})
		return ok && fp == in.FP
	case DepCrateInterface:
		fp, ok := crateInterfaceFPs.Load(in.Crate)
		return ok && fp.(Fingerprint) == in.FP
	}
	return false
}

// DefPathHashIndex is implemented by extern def tables (metadata) that can
// find a definition by its def-path hash without a scan.
type DefPathHashIndex interface {
	DefIndexOfHash(dph uint64) (base.DefIndex, bool)
}

// stableIndex is the per-compilation reverse index of stable ids and
// def-path hashes, built lazily per crate.
type stableIndex struct {
	once   sync.Once
	crates map[uint64]base.CrateNum
	mu     sync.Mutex
	defs   map[base.CrateNum]*dphIndex
}

type dphIndex struct {
	m map[uint64]base.DefIndex
	n int // definitions indexed
}

func (tcx *Ctxt) crateOfStable(id uint64) (base.CrateNum, bool) {
	x := &tcx.g.stable
	x.once.Do(func() {
		x.crates = map[uint64]base.CrateNum{}
		if g := tcx.g.sess.Graph; g != nil {
			for i, c := range g.Crates {
				if c != nil {
					x.crates[c.StableID] = base.CrateNum(i)
				}
			}
		}
	})
	c, ok := x.crates[id]
	return c, ok
}

// DefIdOfStable returns the definition with def-path hash dph in the
// crate with stable id crate (the reverse of DefPathHash); false for an
// unknown crate or hash. Crates with a metadata def table use its index;
// other crates get a map built on first use (only for crates actually
// asked about).
func (tcx *Ctxt) DefIdOfStable(crate, dph uint64) (base.DefId, bool) {
	c, ok := tcx.crateOfStable(crate)
	if !ok {
		return base.NoDef, false
	}
	if cd := tcx.g.defs.crate(c, false); cd != nil && cd.ext != nil {
		if ix, ok := cd.ext.(DefPathHashIndex); ok {
			i, ok := ix.DefIndexOfHash(dph)
			return base.DefId{Krate: c, Index: i}, ok
		}
	}
	x := &tcx.g.stable
	x.mu.Lock()
	ix := x.defs[c]
	if ix == nil {
		ix = &dphIndex{m: map[uint64]base.DefIndex{}}
		if x.defs == nil {
			x.defs = map[base.CrateNum]*dphIndex{}
		}
		x.defs[c] = ix
	}
	// Extend the index with definitions created since it was built.
	for n := tcx.NumDefs(c); ix.n < n; ix.n++ {
		ix.m[tcx.defPathHashRaw(base.DefId{Krate: c, Index: base.DefIndex(ix.n)})] = base.DefIndex(ix.n)
	}
	m := ix.m
	x.mu.Unlock()
	i, ok := m[dph]
	return base.DefId{Krate: c, Index: i}, ok
}
