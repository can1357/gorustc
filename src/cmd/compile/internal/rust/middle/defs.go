package middle

import (
	"slices"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// DefData is everything the definition table records about one definition.
//
// The resolver fills a DefData when creating the definition (see
// [Ctxt.CreateDef]) and may complete it (Node, payload fields) through the
// pointer returned by [Ctxt.DefData] until it publishes the definition to
// other goroutines (the end of name resolution); afterwards it is
// read-only.
type DefData struct {
	Kind base.DefKind
	// Parent is the parent's index in the same crate, or
	// base.InvalidDefIndex for the crate root.
	Parent base.DefIndex
	// Path is the definition's path component with its disambiguator.
	Path ty.DisambiguatedDefPathData
	// Span is the definition's span (rustc def_span).
	Span base.Span

	// Kind payloads (rustc DefKind fields):
	// CtorOf and CtorKind for DefCtor.
	CtorOf   base.CtorOf
	CtorKind base.CtorKind
	// MacroKind for DefMacro.
	MacroKind base.MacroKind
	// StaticMut and StaticNested for DefStatic.
	StaticMut    bool
	StaticNested bool
	// ImplOfTrait for DefImpl: a trait impl (vs. an inherent impl).
	ImplOfTrait bool

	// Node is the resolver's/lowering's node for the definition (AST or
	// HIR); the definition table never inspects it.
	Node any
}

// Name returns the definition's name, or "" for unnamed definitions.
func (d *DefData) Name() string {
	n, _ := d.Path.Data.OptName()
	return n
}

type disambKey struct {
	parent base.DefIndex
	data   ty.DefPathData
}

// crateDefs is the definition table of one crate. Entries live in
// geometrically growing chunks (see chunkOf) so that they never move and can
// be read without locking.
type crateDefs struct {
	mu     sync.Mutex
	n      atomic.Uint32
	chunks [maxChunks]atomic.Pointer[[]DefData]
	disamb map[disambKey]uint32
	// ext serves a closed upstream def table (metadata); its entries are
	// materialized one chunk at a time on first access.
	ext ExternDefTable
}

// ExternDefTable is the closed definition table of an upstream crate read
// from its metadata. Def returns an entry with a nil Node.
type ExternDefTable interface {
	NumDefs() int
	Def(i base.DefIndex) DefData
	DefPathHash(i base.DefIndex) uint64
}

// SetExternDefs installs t as the definition table of crate c, which must
// not have definitions yet. The table is closed: creating definitions in c
// afterwards is a bug.
func (tcx *Ctxt) SetExternDefs(c base.CrateNum, t ExternDefTable) {
	cd := tcx.g.defs.crate(c, true)
	cd.mu.Lock()
	defer cd.mu.Unlock()
	if cd.n.Load() != 0 || cd.ext != nil {
		base.Bugf("middle: SetExternDefs: crate %d already has definitions", c)
	}
	cd.ext = t
	cd.n.Store(uint32(t.NumDefs()))
}

type definitions struct {
	mu     sync.Mutex
	crates atomic.Pointer[[]*crateDefs]
}

func (d *definitions) init() {}

func (d *definitions) crate(n base.CrateNum, create bool) *crateDefs {
	if cs := d.crates.Load(); cs != nil && int(n) < len(*cs) && (*cs)[n] != nil {
		return (*cs)[n]
	}
	if !create {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var cs []*crateDefs
	if p := d.crates.Load(); p != nil {
		cs = *p
	}
	if int(n) < len(cs) && cs[n] != nil {
		return cs[n]
	}
	ncs := make([]*crateDefs, max(len(cs), int(n)+1))
	copy(ncs, cs)
	ncs[n] = &crateDefs{disamb: map[disambKey]uint32{}}
	d.crates.Store(&ncs)
	return ncs[n]
}

func (c *crateDefs) get(i base.DefIndex) *DefData {
	if uint32(i) >= c.n.Load() {
		return nil
	}
	k, off := chunkOf(uint32(i))
	ch := c.chunks[k].Load()
	if ch == nil {
		ch = c.materialize(k)
	}
	return &(*ch)[off]
}

// materialize fills chunk k of an extern table.
func (c *crateDefs) materialize(k int) *[]DefData {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch := c.chunks[k].Load(); ch != nil {
		return ch
	}
	if c.ext == nil {
		base.Bugf("middle: missing definition chunk %d", k)
	}
	s := make([]DefData, chunkBase<<k)
	first := uint32(chunkBase * ((1 << k) - 1))
	n := c.n.Load()
	for j := range s {
		if first+uint32(j) >= n {
			break
		}
		s[j] = c.ext.Def(base.DefIndex(first + uint32(j)))
	}
	c.chunks[k].Store(&s)
	return &s
}

// alloc appends d; c.mu must be held.
func (c *crateDefs) alloc(d DefData) base.DefIndex {
	i := c.n.Load()
	if i == uint32(base.InvalidDefIndex) {
		base.Bugf("middle: too many definitions in one crate")
	}
	k, off := chunkOf(i)
	ch := c.chunks[k].Load()
	if ch == nil {
		s := make([]DefData, chunkBase<<k)
		ch = &s
		c.chunks[k].Store(ch)
	}
	(*ch)[off] = d
	c.n.Store(i + 1)
	return base.DefIndex(i)
}

// CreateCrateRoot creates the root definition (DefIndex 0, kind DefMod) of
// crate krate.
func (tcx *Ctxt) CreateCrateRoot(krate base.CrateNum, span base.Span) base.DefId {
	c := tcx.g.defs.crate(krate, true)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ext != nil {
		base.Bugf("middle: CreateCrateRoot in crate %d, whose def table is closed", krate)
	}
	if c.n.Load() != 0 {
		base.Bugf("middle: crate root of crate %d created twice", krate)
	}
	i := c.alloc(DefData{
		Kind:   base.DefMod,
		Parent: base.InvalidDefIndex,
		Path:   ty.DisambiguatedDefPathData{Data: ty.DefPathData{Kind: ty.DPCrateRoot}},
		Span:   span,
	})
	return base.DefId{Krate: krate, Index: i}
}

// CreateDef creates a definition under parent with path component data,
// assigning the next free disambiguator for (parent, data) as rustc's
// Definitions::create_def does. tmpl supplies the kind, span, kind payload
// and node; its Parent and Path fields are ignored. Definitions of
// different crates may be created concurrently; creation within one crate
// is serialized.
func (tcx *Ctxt) CreateDef(parent base.DefId, data ty.DefPathData, tmpl DefData) base.DefId {
	if data.Kind == ty.DPCrateRoot {
		base.Bugf("middle: CreateDef with CrateRoot data; use CreateCrateRoot")
	}
	c := tcx.g.defs.crate(parent.Krate, false)
	if c == nil || c.get(parent.Index) == nil {
		base.Bugf("middle: CreateDef under unknown parent %v", parent)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ext != nil {
		base.Bugf("middle: CreateDef under %v: crate %d's def table is closed (metadata)", parent, parent.Krate)
	}
	key := disambKey{parent: parent.Index, data: data}
	dis := c.disamb[key]
	c.disamb[key] = dis + 1
	tmpl.Parent = parent.Index
	tmpl.Path = ty.DisambiguatedDefPathData{Data: data, Disambiguator: dis}
	return base.DefId{Krate: parent.Krate, Index: c.alloc(tmpl)}
}

// DefData returns the table entry of def. The pointer is stable; see
// [DefData] for when it may be written.
//
// With dependency recording on, the read is recorded as an input (the
// entry's kind and payload).
func (tcx *Ctxt) DefData(def base.DefId) *DefData {
	d := tcx.defDataRaw(def)
	if tcx.g.depsOn {
		tcx.recordDefEntry(def)
	}
	return d
}

// defDataRaw is DefData without recording.
func (tcx *Ctxt) defDataRaw(def base.DefId) *DefData {
	if c := tcx.g.defs.crate(def.Krate, false); c != nil {
		if d := c.get(def.Index); d != nil {
			return d
		}
	}
	base.Bugf("middle: unknown definition %v", def)
	return nil
}

// NumDefs returns the number of definitions created in crate c so far.
func (tcx *Ctxt) NumDefs(c base.CrateNum) int {
	if cd := tcx.g.defs.crate(c, false); cd != nil {
		return int(cd.n.Load())
	}
	return 0
}

// CrateRoot returns the root module of crate c.
func CrateRoot(c base.CrateNum) base.DefId { return base.DefId{Krate: c, Index: 0} }

// DefKind returns the kind of def (rustc def_kind).
func (tcx *Ctxt) DefKind(def base.DefId) base.DefKind { return tcx.DefData(def).Kind }

// OptParent returns the parent of def, or false for a crate root.
func (tcx *Ctxt) OptParent(def base.DefId) (base.DefId, bool) {
	p := tcx.DefData(def).Parent
	if p == base.InvalidDefIndex {
		return base.NoDef, false
	}
	return base.DefId{Krate: def.Krate, Index: p}, true
}

// Parent returns the parent of def, which must not be a crate root (rustc
// parent).
func (tcx *Ctxt) Parent(def base.DefId) base.DefId {
	p, ok := tcx.OptParent(def)
	if !ok {
		base.Bugf("middle: Parent of crate root %v", def)
	}
	return p
}

// ParentModule returns the nearest enclosing module (or crate root) of def,
// def itself excluded.
func (tcx *Ctxt) ParentModule(def base.DefId) base.DefId {
	p := tcx.Parent(def)
	for tcx.DefKind(p) != base.DefMod {
		p = tcx.Parent(p)
	}
	return p
}

// OptItemName returns the name of def, if it has one (rustc opt_item_name).
func (tcx *Ctxt) OptItemName(def base.DefId) (string, bool) {
	d := tcx.DefData(def)
	if d.Path.Data.Kind == ty.DPCtor {
		// Constructors are named after their struct or variant.
		return tcx.OptItemName(base.DefId{Krate: def.Krate, Index: d.Parent})
	}
	if d.Path.Data.Kind == ty.DPCrateRoot {
		return tcx.CrateName(def.Krate), true
	}
	return d.Path.Data.OptName()
}

// ItemName returns the name of def, which must have one (rustc item_name).
func (tcx *Ctxt) ItemName(def base.DefId) string {
	n, ok := tcx.OptItemName(def)
	if !ok {
		base.Bugf("middle: ItemName of unnamed definition %s", tcx.DefPathDebugStr(def))
	}
	return n
}

// DefKey returns the parent and path component of def (rustc def_key).
func (tcx *Ctxt) DefKey(def base.DefId) ty.DefKey {
	d := tcx.DefData(def)
	return ty.DefKey{Parent: d.Parent, Data: d.Path}
}

// DefPath returns the path of def from its crate root (rustc def_path).
func (tcx *Ctxt) DefPath(def base.DefId) ty.DefPath {
	var data []ty.DisambiguatedDefPathData
	for {
		d := tcx.DefData(def)
		if d.Parent == base.InvalidDefIndex {
			break
		}
		data = append(data, d.Path)
		def.Index = d.Parent
	}
	slices.Reverse(data)
	return ty.DefPath{Krate: def.Krate, Data: data}
}

// DefPathStr returns the user-facing path of def as rustc's def_path_str
// under with_no_trimmed_paths: re-export-aware for upstream crates
// (`std::vec::Vec`), without the crate name for the local crate, with
// impls as `<Type as Trait>` / `module::<impl Type>`.
func (tcx *Ctxt) DefPathStr(def base.DefId) string {
	return ty.PrintDefPath(tcx, def, ty.GenericArgs{})
}

// DefPathStrWithArgs is DefPathStr with generic arguments.
func (tcx *Ctxt) DefPathStrWithArgs(def base.DefId, args ty.GenericArgs) string {
	return ty.PrintDefPath(tcx, def, args)
}

// DefPathDebugStr returns the crate name followed by the verbose def path,
// e.g. `std::io::{impl#3}::read` (rustc def_path_debug_str without the
// stable crate id).
func (tcx *Ctxt) DefPathDebugStr(def base.DefId) string {
	return tcx.CrateName(def.Krate) + tcx.DefPath(def).StringNoCrateVerbose()
}

// IsDescendantOf reports whether def is ancestor or nested inside it.
func (tcx *Ctxt) IsDescendantOf(def, ancestor base.DefId) bool {
	return ty.IsDescendantOf(tcx, def, ancestor)
}

// TypeckRoot returns the item whose body type-checks def: def itself, or
// for closures, coroutines, inline consts and synthetic bodies the nearest
// enclosing item that is not one of those (rustc typeck_root_def_id).
func (tcx *Ctxt) TypeckRoot(def base.DefId) base.DefId {
	for {
		switch tcx.DefKind(def) {
		case base.DefClosure, base.DefInlineConst, base.DefSyntheticCoroutineBody:
			def = tcx.Parent(def)
		default:
			return def
		}
	}
}

// IsClosureLike reports whether def is a closure or coroutine.
func (tcx *Ctxt) IsClosureLike(def base.DefId) bool { return tcx.DefKind(def) == base.DefClosure }

// IsTraitImpl reports whether def is a trait impl.
func (tcx *Ctxt) IsTraitImpl(def base.DefId) bool {
	d := tcx.DefData(def)
	return d.Kind == base.DefImpl && d.ImplOfTrait
}

// IsCtor reports whether def is a struct or variant constructor.
func (tcx *Ctxt) IsCtor(def base.DefId) bool { return tcx.DefKind(def) == base.DefCtor }

// IsStatic reports whether def is a static.
func (tcx *Ctxt) IsStatic(def base.DefId) bool { return tcx.DefKind(def) == base.DefStatic }

// IsMutableStatic reports whether def is a `static mut`.
func (tcx *Ctxt) IsMutableStatic(def base.DefId) bool {
	d := tcx.DefData(def)
	return d.Kind == base.DefStatic && d.StaticMut
}

// IsTrait reports whether def is a trait.
func (tcx *Ctxt) IsTrait(def base.DefId) bool { return tcx.DefKind(def) == base.DefTrait }

// IsAssoc reports whether def is an associated item.
func (tcx *Ctxt) IsAssoc(def base.DefId) bool {
	switch tcx.DefKind(def) {
	case base.DefAssocFn, base.DefAssocConst, base.DefAssocTy:
		return true
	}
	return false
}

// TraitOfAssoc returns the trait an associated item belongs to, if its
// parent is a trait (rustc trait_of_assoc).
func (tcx *Ctxt) TraitOfAssoc(def base.DefId) (base.DefId, bool) {
	if !tcx.IsAssoc(def) {
		return base.NoDef, false
	}
	p := tcx.Parent(def)
	return p, tcx.DefKind(p) == base.DefTrait
}

// ImplOfAssoc returns the impl an associated item belongs to, if its parent
// is an impl (rustc impl_of_assoc).
func (tcx *Ctxt) ImplOfAssoc(def base.DefId) (base.DefId, bool) {
	if !tcx.IsAssoc(def) {
		return base.NoDef, false
	}
	p := tcx.Parent(def)
	return p, tcx.DefKind(p) == base.DefImpl
}
