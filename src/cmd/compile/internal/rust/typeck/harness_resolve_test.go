package typeck

// The name resolution half of the test front end: a minimal eager resolver
// for single-file, macro-free, `#![no_core]` test crates implementing
// lower.Resolver. It follows rustc_resolve's rules where tests can observe
// them: module scoping (lexical lookup stops at the enclosing normal
// module; anonymous block modules are transparent), single and glob
// imports, ribs for generic params, `Self`, locals and labels, or-pattern
// bindings, type-relative partial resolutions, the per-segment resolution
// records lowering expects, and the trait map of method calls and
// type-relative value paths (rustc traits_in_scope).

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// rModule is a module-like scope: a `mod` (or the crate root), an anonymous
// block module, an enum (its variants) or a trait (its items).
type rModule struct {
	def    base.DefId // NoDef for block modules
	block  bool
	parent *rModule // lexical parent for modules and blocks
	items  [2]map[string]hir.Res
	// imports are the single imports of the module by bound name.
	imports map[string][]*rImport
	// anonImports are `use path as _` imports (traits in scope only).
	anonImports []*rImport
	globs       []*rImport
	// order lists the item trait definitions and imports in source order
	// (traits_in_module).
	order []rOrderEntry
}

type rOrderEntry struct {
	trait base.DefId // a trait item, or
	imp   *rImport   // a single import
}

func nsIdx(ns base.Namespace) int {
	if ns == base.ValueNS {
		return 1
	}
	return 0
}

// normal returns the nearest normal (non-block) module.
func (m *rModule) normal() *rModule {
	for m.block {
		m = m.parent
	}
	return m
}

// rImport is one single or glob import.
type rImport struct {
	mod   *rModule
	segs  []syntax.PathSegment // full path, prefixes of enclosing trees included
	self  bool                 // the leaf is `self` (`use a::{self}`)
	glob  bool
	state [2]uint8 // per namespace: 0 unresolved, 1 resolving, 2 done
	res   [2]hir.Res
	// globState/globTarget cache the target module of a glob.
	globState  uint8
	globTarget *rModule
}

// rRib is one lexical scope of late resolution.
type rRib struct {
	values map[string]lower.Res
	types  map[string]hir.Res
	labels map[string]syntax.NodeId
	// barrier marks an item boundary: locals, generic params and labels of
	// outer ribs are invisible.
	barrier bool
	// labelBarrier hides outer labels (closures, consts).
	labelBarrier bool
	// mod is set for module ribs.
	mod *rModule
}

func newRib() *rRib {
	return &rRib{values: map[string]lower.Res{}, types: map[string]hir.Res{}, labels: map[string]syntax.NodeId{}}
}

// resolver is the per-crate resolver state; after resolveCrate its maps are
// read-only and shared by all owners.
type resolver struct {
	syntax.DefaultVisitor
	c *testCrate

	root    *rModule
	modules map[base.DefId]*rModule
	blocks  map[syntax.NodeId]*rModule

	partial   map[syntax.NodeId]lower.PartialRes
	importRes map[syntax.NodeId]hir.PerNS[hir.Res]
	labelRes  map[syntax.NodeId]syntax.NodeId
	traitMap  map[syntax.NodeId][]hir.TraitCandidate
	synthetic map[syntax.NodeId]base.DefId

	// Late resolution state.
	ribs         []*rRib
	currentTrait base.DefId // trait of the enclosing trait impl
	owner        base.DefId // enclosing HIR owner
	pending      map[string]syntax.NodeId
}

func newResolver(c *testCrate) *resolver {
	return &resolver{
		c:            c,
		modules:      map[base.DefId]*rModule{},
		blocks:       map[syntax.NodeId]*rModule{},
		partial:      map[syntax.NodeId]lower.PartialRes{},
		importRes:    map[syntax.NodeId]hir.PerNS[hir.Res]{},
		labelRes:     map[syntax.NodeId]syntax.NodeId{},
		traitMap:     map[syntax.NodeId][]hir.TraitCandidate{},
		synthetic:    map[syntax.NodeId]base.DefId{},
		currentTrait: base.NoDef,
	}
}

func (r *resolver) fatalf(sp base.Span, format string, args ...any) {
	r.c.t.Helper()
	r.c.t.Fatalf("harness resolve at %s: "+format, append([]any{r.c.loc(sp)}, args...)...)
}

func (r *resolver) def(id syntax.NodeId) base.DefId {
	d, ok := r.c.nodeDef[id]
	if !ok {
		r.c.t.Fatalf("harness resolve: no def for node %d", id)
	}
	return d
}

// defRes is Res::Def with the kind payload lowering computes.
func (r *resolver) defRes(def base.DefId) hir.Res {
	d := r.c.tcx.DefData(def)
	var k hir.DefKind
	switch d.Kind {
	case base.DefCtor:
		k = hir.CtorDefKind(d.CtorOf, d.CtorKind)
	case base.DefStatic:
		m := hir.Not
		if d.StaticMut {
			m = hir.Mut
		}
		k = hir.StaticDefKind(hir.Safe, m, d.StaticNested)
	case base.DefImpl:
		k = hir.ImplDefKind(d.ImplOfTrait)
	default:
		k = hir.Kind(d.Kind)
	}
	return hir.DefRes(k, def)
}

func (r *resolver) nodeRes(id syntax.NodeId) hir.Res { return r.defRes(r.def(id)) }

func newModule(def base.DefId, block bool, parent *rModule) *rModule {
	return &rModule{def: def, block: block, parent: parent,
		items: [2]map[string]hir.Res{{}, {}}, imports: map[string][]*rImport{}}
}

func (m *rModule) define(name string, ns base.Namespace, res hir.Res) {
	if name == syntax.KwUnderscore {
		return
	}
	m.items[nsIdx(ns)][name] = res
	if (res.IsDef(base.DefTrait) || res.IsDef(base.DefTraitAlias)) && ns == base.TypeNS {
		m.order = append(m.order, rOrderEntry{trait: res.DefId})
	}
}

// ---- reduced graph ----

func (r *resolver) resolveCrate() {
	krate := r.c.krate
	r.root = newModule(r.def(syntax.CrateNodeId), false, nil)
	r.modules[r.root.def] = r.root
	r.defineItems(r.root, krate.Items)
	r.owner = r.root.def
	r.ribs = []*rRib{{mod: r.root, values: map[string]lower.Res{}, types: map[string]hir.Res{}, labels: map[string]syntax.NodeId{}}}
	for _, it := range krate.Items {
		r.resolveItem(it)
	}
	// Every import must resolve, including unused ones.
	for _, m := range r.modules {
		r.checkImports(m)
	}
	for _, m := range r.blocks {
		r.checkImports(m)
	}
}

func (r *resolver) checkImports(m *rModule) {
	for _, imps := range m.imports {
		for _, imp := range imps {
			if !r.importRes1(imp, base.TypeNS).IsSome() && !r.importRes1(imp, base.ValueNS).IsSome() {
				r.fatalf(imp.segs[len(imp.segs)-1].Ident.Span, "unresolved import")
			}
		}
	}
	for _, g := range m.globs {
		if r.globTarget(g) == nil {
			r.fatalf(g.segs[len(g.segs)-1].Ident.Span, "unresolved glob import")
		}
	}
}

func (r *resolver) defineItems(m *rModule, items []*syntax.Item) {
	for _, it := range items {
		r.defineItem(m, it)
	}
}

func (r *resolver) defineItem(m *rModule, it *syntax.Item) {
	switch k := it.Kind.(type) {
	case *syntax.ItemStruct:
		m.define(k.Ident.Name, base.TypeNS, r.nodeRes(it.ID))
		if k.Data.Kind != syntax.VariantStruct {
			m.define(k.Ident.Name, base.ValueNS, r.nodeRes(k.Data.CtorID))
		}
	case *syntax.ItemUnion:
		m.define(k.Ident.Name, base.TypeNS, r.nodeRes(it.ID))
	case *syntax.ItemEnum:
		def := r.def(it.ID)
		m.define(k.Ident.Name, base.TypeNS, r.defRes(def))
		em := newModule(def, false, m)
		for _, v := range k.Def.Variants {
			em.define(v.Ident.Name, base.TypeNS, r.nodeRes(v.ID))
			if v.Data.Kind != syntax.VariantStruct {
				em.define(v.Ident.Name, base.ValueNS, r.nodeRes(v.Data.CtorID))
			}
		}
		r.modules[def] = em
	case *syntax.Fn:
		m.define(k.Ident.Name, base.ValueNS, r.nodeRes(it.ID))
	case *syntax.ConstItem:
		m.define(k.Ident.Name, base.ValueNS, r.nodeRes(it.ID))
	case *syntax.StaticItem:
		m.define(k.Ident.Name, base.ValueNS, r.nodeRes(it.ID))
	case *syntax.Trait:
		def := r.def(it.ID)
		m.define(k.Ident.Name, base.TypeNS, r.defRes(def))
		tm := newModule(def, false, m)
		for _, ai := range k.Items {
			switch a := ai.Kind.(type) {
			case *syntax.Fn:
				tm.define(a.Ident.Name, base.ValueNS, r.nodeRes(ai.ID))
			case *syntax.ConstItem:
				tm.define(a.Ident.Name, base.ValueNS, r.nodeRes(ai.ID))
			case *syntax.TyAlias:
				tm.define(a.Ident.Name, base.TypeNS, r.nodeRes(ai.ID))
			}
		}
		r.modules[def] = tm
	case *syntax.TraitAlias:
		m.define(k.Ident.Name, base.TypeNS, r.nodeRes(it.ID))
	case *syntax.TyAlias:
		m.define(k.Ident.Name, base.TypeNS, r.nodeRes(it.ID))
	case *syntax.ItemMod:
		def := r.def(it.ID)
		m.define(k.Ident.Name, base.TypeNS, r.defRes(def))
		sub := newModule(def, false, m)
		r.modules[def] = sub
		r.defineItems(sub, k.Items)
	case *syntax.ForeignMod:
		for _, fi := range k.Items {
			switch f := fi.Kind.(type) {
			case *syntax.Fn:
				m.define(f.Ident.Name, base.ValueNS, r.nodeRes(fi.ID))
			case *syntax.StaticItem:
				m.define(f.Ident.Name, base.ValueNS, r.nodeRes(fi.ID))
			case *syntax.TyAlias:
				m.define(f.Ident.Name, base.TypeNS, r.nodeRes(fi.ID))
			}
		}
	case *syntax.ItemUse:
		r.defineUse(m, &k.Tree, nil)
	}
}

// defineUse plants the imports of a use tree into m.
func (r *resolver) defineUse(m *rModule, t *syntax.UseTree, prefix []syntax.PathSegment) {
	segs := append(append([]syntax.PathSegment(nil), prefix...), t.Prefix.Segments...)
	switch t.Kind {
	case syntax.UseTreeSimple:
		imp := &rImport{mod: m, segs: segs}
		if n := len(segs); n > 1 && segs[n-1].Ident.Name == syntax.KwSelfLower {
			imp.segs, imp.self = segs[:n-1], true
		}
		name := t.Ident().Name
		if imp.self {
			name = imp.segs[len(imp.segs)-1].Ident.Name
			if t.Rename.Name != "" {
				name = t.Rename.Name
			}
		}
		if name == syntax.KwUnderscore {
			m.anonImports = append(m.anonImports, imp)
		} else {
			m.imports[name] = append(m.imports[name], imp)
		}
		m.order = append(m.order, rOrderEntry{imp: imp})
	case syntax.UseTreeNested:
		for i := range t.Nested {
			r.defineUse(m, &t.Nested[i].Tree, segs)
		}
	case syntax.UseTreeGlob:
		m.globs = append(m.globs, &rImport{mod: m, segs: segs, glob: true})
	}
}

// ---- import and module lookup ----

// importRes1 resolves a single import in one namespace.
func (r *resolver) importRes1(imp *rImport, ns base.Namespace) hir.Res {
	i := nsIdx(ns)
	switch imp.state[i] {
	case 1:
		return hir.Res{}
	case 2:
		return imp.res[i]
	}
	imp.state[i] = 1
	var res hir.Res
	if !(imp.self && ns != base.TypeNS) {
		if pr, ok := r.resolvePathIn(imp.mod, imp.segs, ns, nil); ok && pr.UnresolvedSegments == 0 {
			res = pr.Base.R
		}
	}
	imp.res[i], imp.state[i] = res, 2
	return res
}

// globTarget returns the module a glob import reads.
func (r *resolver) globTarget(g *rImport) *rModule {
	switch g.globState {
	case 1:
		return nil
	case 2:
		return g.globTarget
	}
	g.globState = 1
	var m *rModule
	if len(g.segs) == 0 {
		m = g.mod.normal()
	} else if pr, ok := r.resolvePathIn(g.mod, g.segs, base.TypeNS, nil); ok && pr.UnresolvedSegments == 0 {
		if d, ok := pr.Base.R.ModuleLikeDefId(); ok {
			m = r.modules[d]
		}
	}
	g.globTarget, g.globState = m, 2
	return m
}

// lookupInModule looks name up among the items, imports and glob imports
// of m (not its parents).
func (r *resolver) lookupInModule(m *rModule, name string, ns base.Namespace, visiting map[*rModule]bool) (hir.Res, bool) {
	if res, ok := m.items[nsIdx(ns)][name]; ok {
		return res, true
	}
	for _, imp := range m.imports[name] {
		if res := r.importRes1(imp, ns); res.IsSome() {
			return res, true
		}
	}
	if len(m.globs) == 0 {
		return hir.Res{}, false
	}
	if visiting == nil {
		visiting = map[*rModule]bool{}
	}
	if visiting[m] {
		return hir.Res{}, false
	}
	visiting[m] = true
	defer delete(visiting, m)
	for _, g := range m.globs {
		if t := r.globTarget(g); t != nil {
			if res, ok := r.lookupInModule(t, name, ns, visiting); ok {
				return res, true
			}
		}
	}
	return hir.Res{}, false
}

// lookupInScope resolves a name lexically from module m without ribs:
// block modules, then the enclosing normal module, then primitive types.
func (r *resolver) lookupInScope(m *rModule, name string, ns base.Namespace) (lower.Res, bool) {
	for s := m; s != nil; s = s.parent {
		if res, ok := r.lookupInModule(s, name, ns, nil); ok {
			return lower.Res{R: res}, true
		}
		if !s.block {
			break
		}
	}
	if ns == base.TypeNS {
		if p, ok := hir.PrimTyFromName(name); ok {
			return lower.Res{R: hir.PrimRes(p)}, true
		}
	}
	return lower.Res{}, false
}

// lookupLexical resolves a single identifier through the ribs (rustc
// resolve_ident_in_lexical_scope).
func (r *resolver) lookupLexical(name string, ns base.Namespace) (lower.Res, bool) {
	crossed := false
	for i := len(r.ribs) - 1; i >= 0; i-- {
		rb := r.ribs[i]
		if !crossed {
			if ns == base.ValueNS {
				if res, ok := rb.values[name]; ok {
					return res, true
				}
			} else if res, ok := rb.types[name]; ok {
				return lower.Res{R: res}, true
			}
		}
		if rb.mod != nil {
			if res, ok := r.lookupInModule(rb.mod, name, ns, nil); ok {
				return lower.Res{R: res}, true
			}
			if !rb.mod.block {
				break
			}
		}
		if rb.barrier {
			crossed = true
		}
	}
	if ns == base.TypeNS {
		if p, ok := hir.PrimTyFromName(name); ok {
			return lower.Res{R: hir.PrimRes(p)}, true
		}
	}
	return lower.Res{}, false
}

// currentModule returns the innermost module rib's module.
func (r *resolver) currentModule() *rModule {
	for i := len(r.ribs) - 1; i >= 0; i-- {
		if m := r.ribs[i].mod; m != nil {
			return m
		}
	}
	return r.root
}

// resolvePathIn resolves an unqualified path in namespace ns. With scope
// non-nil the first segment is looked up from that module (imports);
// otherwise through the ribs. record receives each resolved prefix.
func (r *resolver) resolvePathIn(scope *rModule, segs []syntax.PathSegment, ns base.Namespace,
	record func(i int, res lower.Res)) (lower.PartialRes, bool) {
	if len(segs) == 0 {
		return lower.PartialRes{}, false
	}
	nsAt := func(i int) base.Namespace {
		if i == len(segs)-1 {
			return ns
		}
		return base.TypeNS
	}
	lexical := func(name string, ns base.Namespace) (lower.Res, bool) {
		if scope != nil {
			return r.lookupInScope(scope, name, ns)
		}
		return r.lookupLexical(name, ns)
	}
	from := scope
	if from == nil {
		from = r.currentModule()
	}
	modRes := func(m *rModule) lower.Res { return lower.Res{R: r.defRes(m.def)} }
	var cur lower.Res
	i := 0
	switch first := segs[0].Ident.Name; first {
	case syntax.KwPathRoot:
		if r.c.edition >= base.Edition2018 {
			r.fatalf(segs[0].Ident.Span, "global paths (extern crates) are not supported")
		}
		cur, i = modRes(r.root), 1
	case syntax.KwCrate:
		cur, i = modRes(r.root), 1
	case syntax.KwSuper:
		m := from.normal()
		for i < len(segs) && segs[i].Ident.Name == syntax.KwSuper {
			if m.parent == nil {
				r.fatalf(segs[i].Ident.Span, "too many leading `super` keywords")
			}
			m = m.parent.normal()
			i++
		}
		cur = modRes(m)
	case syntax.KwSelfLower:
		if len(segs) == 1 {
			res, ok := lexical(first, ns)
			if !ok {
				return lower.PartialRes{}, false
			}
			cur, i = res, 1
			break
		}
		cur, i = modRes(from.normal()), 1
	default:
		res, ok := lexical(first, nsAt(0))
		if !ok && len(segs) > 1 {
			if p, isPrim := hir.PrimTyFromName(first); isPrim {
				res, ok = lower.Res{R: hir.PrimRes(p)}, true
			}
		}
		if !ok {
			return lower.PartialRes{}, false
		}
		cur, i = res, 1
	}
	if record != nil {
		for j := range i {
			record(j, cur)
		}
	}
	for ; i < len(segs); i++ {
		d, isMod := cur.R.ModuleLikeDefId()
		if !isMod {
			return lower.PartialRes{Base: cur, UnresolvedSegments: len(segs) - i}, true
		}
		m := r.modules[d]
		res, ok := r.lookupInModule(m, segs[i].Ident.Name, nsAt(i), nil)
		if !ok {
			if !cur.R.IsDef(base.DefMod) {
				return lower.PartialRes{Base: cur, UnresolvedSegments: len(segs) - i}, true
			}
			return lower.PartialRes{}, false
		}
		cur = lower.Res{R: res}
		if record != nil {
			record(i, cur)
		}
	}
	return lower.PartialRes{Base: cur}, true
}

func (r *resolver) record(id syntax.NodeId, res lower.Res, unresolved int) {
	r.partial[id] = lower.PartialRes{Base: res, UnresolvedSegments: unresolved}
}

// resolveQPath resolves a (qualified) path at node id in namespace ns,
// recording the partial resolution of the node and of every resolved
// segment (rustc smart_resolve_path / resolve_qpath).
func (r *resolver) resolveQPath(id syntax.NodeId, qself *syntax.QSelf, p *syntax.Path, ns base.Namespace) lower.PartialRes {
	recSeg := func(i int, res lower.Res) { r.record(p.Segments[i].ID, res, 0) }
	var pr lower.PartialRes
	switch {
	case qself != nil && qself.Position == 0:
		pr = lower.PartialRes{Base: lower.Res{R: r.defRes(r.root.def)}, UnresolvedSegments: len(p.Segments)}
	case qself != nil:
		tr, ok := r.resolvePathIn(nil, p.Segments[:qself.Position], base.TypeNS, recSeg)
		if !ok || tr.UnresolvedSegments != 0 || !tr.Base.R.IsDef(base.DefTrait) {
			r.fatalf(p.Span, "unresolved trait in qualified path %s", r.pathString(p))
		}
		itemNs := base.TypeNS
		if qself.Position+1 == len(p.Segments) {
			itemNs = ns
		}
		seg := &p.Segments[qself.Position]
		res, ok := r.lookupInModule(r.modules[tr.Base.R.DefId], seg.Ident.Name, itemNs, nil)
		if !ok {
			r.fatalf(seg.Ident.Span, "no item %s in trait", seg.Ident.Name)
		}
		r.record(seg.ID, lower.Res{R: res}, 0)
		pr = lower.PartialRes{Base: lower.Res{R: res}, UnresolvedSegments: len(p.Segments) - qself.Position - 1}
	default:
		var ok bool
		pr, ok = r.resolvePathIn(nil, p.Segments, ns, recSeg)
		if !ok {
			r.fatalf(p.Span, "unresolved path %s", r.pathString(p))
		}
	}
	r.partial[id] = pr
	if pr.UnresolvedSegments != 0 && ns == base.ValueNS {
		r.traitMap[id] = r.traitsInScope(p.Segments[len(p.Segments)-1].Ident.Name)
	}
	return pr
}

func (r *resolver) pathString(p *syntax.Path) string {
	return syntax.PathToString(p, func(base.Span) base.Edition { return r.c.edition })
}

// ---- traits in scope ----

// traitMayHaveItem is rustc trait_may_have_item for local traits.
func (r *resolver) traitMayHaveItem(trait base.DefId, name string) bool {
	m := r.modules[trait]
	if m == nil {
		return true
	}
	_, ok := m.items[nsIdx(base.ValueNS)][name]
	return ok
}

// traitsInScope is rustc traits_in_scope for an associated item name in
// the value namespace: the trait of the enclosing trait impl, then the
// traits of every module from the innermost block module up to and
// including the enclosing normal module.
func (r *resolver) traitsInScope(name string) []hir.TraitCandidate {
	var out []hir.TraitCandidate
	seen := map[base.DefId]bool{}
	add := func(d base.DefId) {
		if !seen[d] && r.traitMayHaveItem(d, name) {
			seen[d] = true
			out = append(out, hir.TraitCandidate{DefId: d})
		}
	}
	if r.currentTrait.IsValid() {
		add(r.currentTrait)
	}
	for m := r.currentModule(); m != nil; m = m.parent {
		r.traitsInModule(m, add, map[*rModule]bool{})
		if !m.block {
			break
		}
	}
	if out == nil {
		out = []hir.TraitCandidate{}
	}
	return out
}

func (r *resolver) traitsInModule(m *rModule, add func(base.DefId), visiting map[*rModule]bool) {
	if visiting[m] {
		return
	}
	visiting[m] = true
	for _, e := range m.order {
		if e.imp == nil {
			add(e.trait)
		} else if res := r.importRes1(e.imp, base.TypeNS); res.IsDef(base.DefTrait) || res.IsDef(base.DefTraitAlias) {
			add(res.DefId)
		}
	}
	for _, g := range m.globs {
		if t := r.globTarget(g); t != nil && t.def.IsValid() && r.c.tcx.DefKind(t.def) == base.DefMod {
			r.traitsInModule(t, add, visiting)
		}
	}
}

// ---- late resolution ----

func (r *resolver) pushRib() *rRib {
	rb := newRib()
	r.ribs = append(r.ribs, rb)
	return rb
}

func (r *resolver) withRibs(f func()) {
	n := len(r.ribs)
	f()
	r.ribs = r.ribs[:n]
}

// genericsRib pushes a rib holding the type and const params of g.
func (r *resolver) genericsRib(g *syntax.Generics) {
	rb := r.pushRib()
	for _, p := range g.Params {
		switch p.Kind.(type) {
		case *syntax.GenericParamType:
			rb.types[p.Ident.Name] = r.nodeRes(p.ID)
		case *syntax.GenericParamConst:
			rb.values[p.Ident.Name] = lower.Res{R: r.nodeRes(p.ID)}
		}
	}
}

func (r *resolver) withOwner(def base.DefId, f func()) {
	old := r.owner
	r.owner = def
	f()
	r.owner = old
}

func (r *resolver) resolveItem(it *syntax.Item) {
	def := r.def(it.ID)
	savedTrait := r.currentTrait
	r.currentTrait = base.NoDef
	r.withOwner(def, func() {
		r.withRibs(func() {
			rb := r.pushRib()
			rb.barrier, rb.labelBarrier = true, true
			r.resolveItemKind(it, def)
		})
	})
	r.currentTrait = savedTrait
}

func (r *resolver) resolveItemKind(it *syntax.Item, def base.DefId) {
	switch k := it.Kind.(type) {
	case *syntax.ItemMod:
		rb := r.pushRib()
		rb.mod = r.modules[def]
		for _, sub := range k.Items {
			r.resolveItem(sub)
		}
	case *syntax.ItemUse:
		r.resolveUseTree(&k.Tree, it.ID, nil)
	case *syntax.Impl:
		r.genericsRib(&k.Generics)
		self := r.pushRib()
		self.types[syntax.KwSelfUpper] = hir.SelfTyAliasRes(def, k.OfTrait != nil)
		self.values[syntax.KwSelfUpper] = lower.Res{R: hir.SelfCtorRes(def)}
		r.walkGenerics(&k.Generics)
		traitDef := base.NoDef
		if k.OfTrait != nil {
			pr := r.resolveQPath(k.OfTrait.TraitRef.RefID, nil, &k.OfTrait.TraitRef.Path, base.TypeNS)
			r.walkPathArgs(nil, &k.OfTrait.TraitRef.Path)
			if pr.UnresolvedSegments != 0 || !pr.Base.R.IsDef(base.DefTrait) {
				r.fatalf(it.Span, "impl of a non-trait")
			}
			traitDef = pr.Base.R.DefId
		}
		r.VisitTy(r, k.SelfTy)
		r.currentTrait = traitDef
		for _, ai := range k.Items {
			if traitDef.IsValid() {
				name, ns := assocNameNs(ai)
				res, ok := r.lookupInModule(r.modules[traitDef], name, ns, nil)
				if !ok {
					r.fatalf(ai.Span, "%s is not a member of the trait", name)
				}
				r.record(ai.ID, lower.Res{R: res}, 0)
				r.resolveAssocItem(ai, syntax.AssocTraitImpl)
			} else {
				r.resolveAssocItem(ai, syntax.AssocInherentImpl)
			}
		}
	case *syntax.Trait:
		r.genericsRib(&k.Generics)
		self := r.pushRib()
		self.types[syntax.KwSelfUpper] = hir.SelfTyParamRes(def)
		r.walkGenerics(&k.Generics)
		for _, b := range k.Bounds {
			r.VisitParamBound(r, b, syntax.BoundKindSuperTraits)
		}
		for _, ai := range k.Items {
			r.resolveAssocItem(ai, syntax.AssocTrait)
		}
	case *syntax.TraitAlias:
		r.genericsRib(&k.Generics)
		self := r.pushRib()
		self.types[syntax.KwSelfUpper] = hir.SelfTyParamRes(def)
		r.walkGenerics(&k.Generics)
		for _, b := range k.Bounds {
			r.VisitParamBound(r, b, syntax.BoundKindSuperTraits)
		}
	case *syntax.ItemStruct, *syntax.ItemEnum, *syntax.ItemUnion:
		g := syntax.ItemGenerics(it.Kind)
		r.genericsRib(g)
		self := r.pushRib()
		self.types[syntax.KwSelfUpper] = hir.SelfTyAliasRes(def, false)
		syntax.WalkItem(r, it)
	case *syntax.ForeignMod:
		for _, fi := range k.Items {
			r.withOwner(r.def(fi.ID), func() {
				r.withRibs(func() {
					switch f := fi.Kind.(type) {
					case *syntax.Fn:
						// Foreign fn parameters are plain names, not
						// bindings: only their types resolve.
						r.genericsRib(&f.Generics)
						r.walkGenerics(&f.Generics)
						for _, p := range f.Sig.Decl.Inputs {
							r.VisitTy(r, p.Ty)
						}
						r.VisitFnRetTy(r, &f.Sig.Decl.Output)
					case *syntax.StaticItem:
						r.VisitTy(r, f.Ty)
					case *syntax.TyAlias:
					default:
						r.fatalf(fi.Span, "unsupported foreign item %T", f)
					}
				})
			})
		}
	case *syntax.Fn:
		r.genericsRib(&k.Generics)
		r.resolveFn(k, it.Span, it.ID)
	case *syntax.ConstItem:
		r.genericsRib(&k.Generics)
		r.walkGenerics(&k.Generics)
		r.VisitTy(r, k.Ty)
		if k.Body != nil {
			r.VisitExpr(r, k.Body)
		}
		r.resolveDefineOpaque(k.DefineOpaque)
	case *syntax.ConstBlockItem:
		r.VisitBlock(r, k.Block)
	case *syntax.StaticItem:
		r.VisitTy(r, k.Ty)
		if k.Expr != nil {
			r.VisitExpr(r, k.Expr)
		}
		r.resolveDefineOpaque(k.DefineOpaque)
	case *syntax.TyAlias:
		r.genericsRib(&k.Generics)
		syntax.WalkItem(r, it)
	case *syntax.InlineAsm:
		r.VisitInlineAsm(r, k)
	default:
		r.fatalf(it.Span, "unsupported item kind %T", k)
	}
}

func assocNameNs(ai *syntax.AssocItem) (string, base.Namespace) {
	switch a := ai.Kind.(type) {
	case *syntax.Fn:
		return a.Ident.Name, base.ValueNS
	case *syntax.ConstItem:
		return a.Ident.Name, base.ValueNS
	case *syntax.TyAlias:
		return a.Ident.Name, base.TypeNS
	}
	return "", base.TypeNS
}

func (r *resolver) resolveAssocItem(ai *syntax.AssocItem, ctxt syntax.AssocCtxt) {
	r.withOwner(r.def(ai.ID), func() {
		r.withRibs(func() {
			switch a := ai.Kind.(type) {
			case *syntax.Fn:
				r.genericsRib(&a.Generics)
				r.resolveFn(a, ai.Span, ai.ID)
			case *syntax.ConstItem:
				r.genericsRib(&a.Generics)
				r.walkGenerics(&a.Generics)
				r.VisitTy(r, a.Ty)
				if a.Body != nil {
					r.VisitExpr(r, a.Body)
				}
			case *syntax.TyAlias:
				r.genericsRib(&a.Generics)
				r.walkGenerics(&a.Generics)
				for _, b := range a.Bounds {
					r.VisitParamBound(r, b, syntax.BoundKindBound)
				}
				if a.Ty != nil {
					r.VisitTy(r, a.Ty)
				}
				r.walkWhereClause(&a.AfterWhereClause)
			}
		})
	})
}

func (r *resolver) walkGenerics(g *syntax.Generics) { syntax.WalkGenerics(r, g) }

func (r *resolver) walkWhereClause(w *syntax.WhereClause) {
	for _, p := range w.Predicates {
		r.VisitWherePredicate(r, p)
	}
}

// resolveFn resolves a fn signature and body; the generics rib is pushed by
// the caller.
func (r *resolver) resolveFn(f *syntax.Fn, sp base.Span, id syntax.NodeId) {
	r.walkGenerics(&f.Generics)
	rb := r.pushRib()
	for _, p := range f.Sig.Decl.Inputs {
		if ident, ok := p.ConstParamIdent(); ok {
			rb.values[ident.Name] = lower.Res{R: r.nodeRes(p.ID)}
		}
	}
	r.bindParams(rb, f.Sig.Decl)
	r.VisitFnRetTy(r, &f.Sig.Decl.Output)
	if f.Contract != nil {
		r.fatalf(sp, "contracts are not supported")
	}
	if f.Body != nil {
		r.VisitBlock(r, f.Body)
	}
	r.resolveDefineOpaque(f.DefineOpaque)
}

func (r *resolver) resolveDefineOpaque(paths []syntax.OpaquePath) {
	for i := range paths {
		r.resolveQPath(paths[i].ID, nil, &paths[i].Path, base.TypeNS)
	}
}

func (r *resolver) bindParams(rb *rRib, d *syntax.FnDecl) {
	for _, p := range d.Inputs {
		r.VisitTy(r, p.Ty)
		if _, ok := p.ConstParamIdent(); ok {
			continue
		}
		r.bindPat(rb, p.Pat)
	}
}

// bindPat resolves a binding pattern and adds its bindings to rb.
func (r *resolver) bindPat(rb *rRib, p *syntax.Pat) {
	saved := r.pending
	r.pending = map[string]syntax.NodeId{}
	r.VisitPat(r, p)
	for name, id := range r.pending {
		rb.values[name] = lower.Res{R: hir.Res{Kind: hir.ResLocal}, Binding: id}
	}
	r.pending = saved
}

// resolveUseTree records the resolutions lowering reads for a use tree.
func (r *resolver) resolveUseTree(t *syntax.UseTree, id syntax.NodeId, prefix []syntax.PathSegment) {
	segs := append(append([]syntax.PathSegment(nil), prefix...), t.Prefix.Segments...)
	m := r.currentModule()
	recordOwn := func(path []syntax.PathSegment) {
		// Record each segment of this tree's own prefix with the
		// resolution of the full path up to it.
		off := len(prefix)
		for i := range t.Prefix.Segments {
			n := off + i + 1
			if n > len(path) {
				break
			}
			if pr, ok := r.resolvePathIn(m, path[:n], base.TypeNS, nil); ok && pr.UnresolvedSegments == 0 {
				r.record(t.Prefix.Segments[i].ID, pr.Base, 0)
			} else if pr, ok := r.resolvePathIn(m, path[:n], base.ValueNS, nil); ok && pr.UnresolvedSegments == 0 {
				r.record(t.Prefix.Segments[i].ID, pr.Base, 0)
			}
		}
	}
	switch t.Kind {
	case syntax.UseTreeSimple:
		path, self := segs, false
		if n := len(segs); n > 1 && segs[n-1].Ident.Name == syntax.KwSelfLower {
			path, self = segs[:n-1], true
		}
		var per hir.PerNS[hir.Res]
		if pr, ok := r.resolvePathIn(m, path, base.TypeNS, nil); ok && pr.UnresolvedSegments == 0 {
			per.TypeNS = pr.Base.R
		}
		if !self {
			if pr, ok := r.resolvePathIn(m, path, base.ValueNS, nil); ok && pr.UnresolvedSegments == 0 {
				per.ValueNS = pr.Base.R
			}
		}
		if !per.TypeNS.IsSome() && !per.ValueNS.IsSome() {
			r.fatalf(t.Prefix.Span, "unresolved import")
		}
		r.importRes[id] = per
		recordOwn(path)
		if self {
			last := &t.Prefix.Segments[len(t.Prefix.Segments)-1]
			r.record(last.ID, lower.Res{R: per.TypeNS}, 0)
		}
	default:
		res := r.defRes(m.normal().def)
		if len(segs) > 0 {
			pr, ok := r.resolvePathIn(m, segs, base.TypeNS, nil)
			if !ok || pr.UnresolvedSegments != 0 {
				r.fatalf(t.Prefix.Span, "unresolved import prefix")
			}
			res = pr.Base.R
		}
		r.record(id, lower.Res{R: res}, 0)
		recordOwn(segs)
		for i := range t.Nested {
			r.resolveUseTree(&t.Nested[i].Tree, t.Nested[i].ID, segs)
		}
	}
}

// ---- visitor overrides ----

func (r *resolver) VisitItem(_ syntax.Visitor, it *syntax.Item) { r.resolveItem(it) }

func (r *resolver) VisitFn(_ syntax.Visitor, fk syntax.FnKind, _ []*syntax.Attribute, sp base.Span, _ syntax.NodeId) {
	if fk.Kind != syntax.FnKindClosure {
		r.fatalf(sp, "unexpected fn item in walk")
	}
	c := fk.Closure
	r.withRibs(func() {
		rb := r.pushRib()
		rb.labelBarrier = true
		r.bindParams(rb, c.FnDecl)
		r.VisitFnRetTy(r, &c.FnDecl.Output)
		r.VisitExpr(r, c.Body)
	})
}

func (r *resolver) VisitTy(_ syntax.Visitor, t *syntax.Ty) {
	switch k := t.Kind.(type) {
	case *syntax.TyPath:
		r.resolveQPath(t.ID, k.QSelf, &k.Path, base.TypeNS)
		r.walkPathArgs(k.QSelf, &k.Path)
		return
	case *syntax.TyImplicitSelf:
		res, ok := r.lookupLexical(syntax.KwSelfUpper, base.TypeNS)
		if !ok {
			r.fatalf(t.Span, "`self` parameter outside an impl or trait")
		}
		r.record(t.ID, res, 0)
		return
	case *syntax.TyArray:
		r.VisitTy(r, k.Elem)
		r.VisitAnonConst(r, k.Len)
		return
	case *syntax.MacCall:
		r.fatalf(t.Span, "type macros are not supported")
	}
	syntax.WalkTy(r, t)
}

// walkPathArgs visits the qualified self type and the generic args of a
// path whose resolution was recorded.
func (r *resolver) walkPathArgs(qself *syntax.QSelf, p *syntax.Path) {
	if qself != nil {
		r.VisitTy(r, qself.Ty)
	}
	for i := range p.Segments {
		if p.Segments[i].Args != nil {
			r.VisitGenericArgs(r, p.Segments[i].Args)
		}
	}
}

// VisitGenericArg resolves a single-identifier type argument that only
// exists in the value namespace as a const argument (rustc
// visit_generic_arg).
func (r *resolver) VisitGenericArg(_ syntax.Visitor, a syntax.GenericArg) {
	if t, ok := a.(*syntax.Ty); ok {
		if tp, ok := t.Kind.(*syntax.TyPath); ok && tp.QSelf == nil && tp.Path.IsSingleArglessIdent() {
			name := tp.Path.Segments[0].Ident.Name
			if _, ok := r.lookupLexical(name, base.TypeNS); !ok {
				if vr, ok := r.lookupLexical(name, base.ValueNS); ok {
					r.record(t.ID, vr, 0)
					r.record(tp.Path.Segments[0].ID, vr, 0)
					if !vr.R.IsDef(base.DefConstParam) {
						r.syntheticConst(t.ID, t.Span)
					}
					return
				}
			}
		}
	}
	syntax.DefaultVisitor{}.VisitGenericArg(r, a)
}

// syntheticConst creates the anon const lowering wraps a path const
// argument in (rustc creates it during lowering).
func (r *resolver) syntheticConst(id syntax.NodeId, sp base.Span) {
	def := r.c.tcx.CreateDef(r.owner, defPathDataOf(base.DefAnonConst, ""), middle.DefData{Kind: base.DefAnonConst, Span: sp})
	r.c.defOrder = append(r.c.defOrder, def)
	r.synthetic[id] = def
}

func (r *resolver) VisitTraitRef(_ syntax.Visitor, t *syntax.TraitRef) {
	r.resolveQPath(t.RefID, nil, &t.Path, base.TypeNS)
	r.walkPathArgs(nil, &t.Path)
}

func (r *resolver) VisitPreciseCapturingArg(_ syntax.Visitor, a syntax.PreciseCapturingArg) {
	if p, ok := a.(*syntax.PreciseCapturingPath); ok {
		r.resolveQPath(p.ID, nil, &p.Path, base.TypeNS)
	}
}

func (r *resolver) VisitAnonConst(_ syntax.Visitor, c *syntax.AnonConst) {
	r.withRibs(func() {
		rb := r.pushRib()
		rb.labelBarrier = true
		r.VisitExpr(r, c.Value)
	})
}

// VisitBlock creates the block's anonymous module when it contains items.
func (r *resolver) VisitBlock(_ syntax.Visitor, b *syntax.Block) {
	r.withRibs(func() {
		var items []*syntax.Item
		for _, s := range b.Stmts {
			if si, ok := s.Kind.(*syntax.StmtItem); ok {
				items = append(items, si.Item)
			}
		}
		if len(items) > 0 {
			bm := newModule(base.NoDef, true, r.currentModule())
			r.blocks[b.ID] = bm
			r.defineItems(bm, items)
			rb := r.pushRib()
			rb.mod = bm
		}
		r.pushRib()
		for _, s := range b.Stmts {
			r.VisitStmt(r, s)
		}
	})
}

func (r *resolver) VisitStmt(_ syntax.Visitor, s *syntax.Stmt) {
	switch k := s.Kind.(type) {
	case *syntax.Local:
		if k.Ty != nil {
			r.VisitTy(r, k.Ty)
		}
		if k.Init != nil {
			r.VisitExpr(r, k.Init)
		}
		if k.Else != nil {
			r.VisitBlock(r, k.Else)
		}
		// The bindings are visible in the rest of the block.
		r.bindPat(r.pushRib(), k.Pat)
	case *syntax.MacCallStmt:
		r.fatalf(s.Span, "macro statements are not supported")
	default:
		syntax.WalkStmt(r, s)
	}
}

func (r *resolver) VisitArm(_ syntax.Visitor, a *syntax.Arm) {
	r.withRibs(func() {
		rb := r.pushRib()
		r.bindPat(rb, a.Pat)
		if a.Guard != nil {
			r.resolveCond(rb, a.Guard.Cond)
		}
		if a.Body != nil {
			r.VisitExpr(r, a.Body)
		}
	})
}

// resolveCond resolves an `if`/`while`/guard condition, adding the
// bindings of the `let`s of a let chain to rb.
func (r *resolver) resolveCond(rb *rRib, e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.ExprLet:
		r.VisitExpr(r, k.Expr)
		r.bindPat(rb, k.Pat)
		return
	case *syntax.ExprBinary:
		if k.Op.Kind == syntax.BinAnd {
			r.resolveCond(rb, k.Lhs)
			r.resolveCond(rb, k.Rhs)
			return
		}
	case *syntax.ExprParen:
		r.resolveCond(rb, k.Expr)
		return
	}
	r.VisitExpr(r, e)
}

func (r *resolver) withLabel(l *syntax.Label, target syntax.NodeId, f func()) {
	r.withRibs(func() {
		if l != nil {
			r.pushRib().labels[l.Ident.Name] = target
		}
		f()
	})
}

func (r *resolver) lookupLabel(l *syntax.Label) syntax.NodeId {
	for i := len(r.ribs) - 1; i >= 0; i-- {
		if t, ok := r.ribs[i].labels[l.Ident.Name]; ok {
			return t
		}
		if r.ribs[i].labelBarrier {
			break
		}
	}
	r.fatalf(l.Ident.Span, "unresolved label %s", l.Ident.Name)
	return 0
}

func (r *resolver) VisitExpr(_ syntax.Visitor, e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.ExprPath:
		r.resolveQPath(e.ID, k.QSelf, &k.Path, base.ValueNS)
		r.walkPathArgs(k.QSelf, &k.Path)
		return
	case *syntax.StructExpr:
		r.resolveQPath(e.ID, k.QSelf, &k.Path, base.TypeNS)
		r.walkPathArgs(k.QSelf, &k.Path)
		for _, f := range k.Fields {
			r.VisitExpr(r, f.Expr)
		}
		if k.Rest.Kind == syntax.StructRestBase {
			r.VisitExpr(r, k.Rest.Base)
		}
		return
	case *syntax.MethodCall:
		r.traitMap[e.ID] = r.traitsInScope(k.Seg.Ident.Name)
		r.VisitExpr(r, k.Receiver)
		if k.Seg.Args != nil {
			r.VisitGenericArgs(r, k.Seg.Args)
		}
		for _, a := range k.Args {
			r.VisitExpr(r, a)
		}
		return
	case *syntax.ExprFieldAccess:
		r.traitMap[e.ID] = r.traitsInScope(k.Ident.Name)
	case *syntax.ExprIf:
		r.withRibs(func() {
			rb := r.pushRib()
			r.resolveCond(rb, k.Cond)
			r.VisitBlock(r, k.Then)
		})
		if k.Else != nil {
			r.VisitExpr(r, k.Else)
		}
		return
	case *syntax.ExprWhile:
		r.withLabel(k.Label, e.ID, func() {
			rb := r.pushRib()
			r.resolveCond(rb, k.Cond)
			r.VisitBlock(r, k.Body)
		})
		return
	case *syntax.ForLoop:
		r.VisitExpr(r, k.Iter)
		r.withLabel(k.Label, e.ID, func() {
			rb := r.pushRib()
			r.bindPat(rb, k.Pat)
			r.VisitBlock(r, k.Body)
		})
		return
	case *syntax.ExprLoop:
		r.withLabel(k.Label, e.ID, func() { r.VisitBlock(r, k.Body) })
		return
	case *syntax.ExprBlock:
		r.withLabel(k.Label, k.Block.ID, func() { r.VisitBlock(r, k.Block) })
		return
	case *syntax.ExprBreak:
		if k.Label != nil {
			r.labelRes[e.ID] = r.lookupLabel(k.Label)
		}
	case *syntax.ExprContinue:
		if k.Label != nil {
			r.labelRes[e.ID] = r.lookupLabel(k.Label)
		}
	case *syntax.ExprLet:
		r.resolveCond(r.ribs[len(r.ribs)-1], e)
		return
	case *syntax.ExprConstBlock:
		r.VisitAnonConst(r, k.AnonConst)
		return
	case *syntax.ExprGen:
		r.withRibs(func() {
			rb := r.pushRib()
			rb.labelBarrier = true
			r.VisitBlock(r, k.Block)
		})
		return
	case *syntax.InlineAsm:
		for i := range k.Operands {
			op := &k.Operands[i]
			if op.Kind == syntax.AsmOperandSym {
				r.resolveQPath(op.Sym.ID, op.Sym.QSelf, &op.Sym.Path, base.ValueNS)
			}
		}
	case *syntax.MacCall, *syntax.FormatArgs:
		r.fatalf(e.Span, "macros are not supported")
	}
	syntax.WalkExpr(r, e)
}

// patIdentIsPath reports whether an identifier pattern resolving to res
// is a path pattern rather than a fresh binding (rustc
// try_resolve_as_non_binding).
func patIdentIsPath(res hir.Res) bool {
	switch {
	case res.IsDef(base.DefCtor) && res.Def.CtorKind == base.CtorConst:
		return true
	case res.IsDef(base.DefConst), res.IsDef(base.DefAssocConst), res.Kind == hir.ResSelfCtor:
		return true
	}
	return false
}

func (r *resolver) VisitPat(_ syntax.Visitor, p *syntax.Pat) {
	switch k := p.Kind.(type) {
	case *syntax.PatIdent:
		if k.Sub == nil && k.Binding == (syntax.BindingMode{}) {
			if res, ok := r.lookupLexical(k.Ident.Name, base.ValueNS); ok && patIdentIsPath(res.R) {
				r.record(p.ID, res, 0)
				return
			}
		}
		if r.pending == nil {
			r.fatalf(p.Span, "binding outside a binding context")
		}
		if id, ok := r.pending[k.Ident.Name]; ok {
			r.record(p.ID, lower.Res{R: hir.Res{Kind: hir.ResLocal}, Binding: id}, 0)
		} else {
			r.pending[k.Ident.Name] = p.ID
			r.record(p.ID, lower.Res{R: hir.Res{Kind: hir.ResLocal}, Binding: p.ID}, 0)
		}
		if k.Sub != nil {
			r.VisitPat(r, k.Sub)
		}
		return
	case *syntax.PatPath:
		r.resolveQPath(p.ID, k.QSelf, &k.Path, base.ValueNS)
		r.walkPathArgs(k.QSelf, &k.Path)
		return
	case *syntax.PatTupleStruct:
		r.resolveQPath(p.ID, k.QSelf, &k.Path, base.ValueNS)
		r.walkPathArgs(k.QSelf, &k.Path)
		for _, q := range k.Pats {
			r.VisitPat(r, q)
		}
		return
	case *syntax.PatStruct:
		r.resolveQPath(p.ID, k.QSelf, &k.Path, base.TypeNS)
		r.walkPathArgs(k.QSelf, &k.Path)
		for _, f := range k.Fields {
			r.VisitPat(r, f.Pat)
		}
		return
	case *syntax.PatGuard:
		r.VisitPat(r, k.Pat)
		r.withRibs(func() {
			rb := r.pushRib()
			for name, id := range r.pending {
				rb.values[name] = lower.Res{R: hir.Res{Kind: hir.ResLocal}, Binding: id}
			}
			saved := r.pending
			r.pending = nil
			r.VisitExpr(r, k.Guard.Cond)
			r.pending = saved
		})
		return
	case *syntax.MacCall:
		r.fatalf(p.Span, "pattern macros are not supported")
	}
	syntax.WalkPat(r, p)
}

// ---- lower.Resolver ----

// Owner implements lower.Resolver.
func (r *resolver) Owner(_ *middle.Ctxt, def base.DefId) lower.OwnerResolution {
	o, ok := r.c.owners[def]
	if !ok {
		if def == r.root.def {
			return ownerRes{r: r, ast: lower.AstOwner{Kind: lower.AstOwnerCrate, Crate: r.c.krate}}
		}
		base.Bugf("harness: %v is not a HIR owner", def)
	}
	return ownerRes{r: r, ast: o}
}

// ownerRes serves one owner from the crate-wide maps (NodeIds are unique
// in the crate, so no per-owner filtering is needed).
type ownerRes struct {
	r   *resolver
	ast lower.AstOwner
}

func (o ownerRes) Ast() lower.AstOwner { return o.ast }

func (o ownerRes) PartialRes(id syntax.NodeId) (lower.PartialRes, bool) {
	pr, ok := o.r.partial[id]
	return pr, ok
}

func (o ownerRes) ImportRes(id syntax.NodeId) (hir.PerNS[hir.Res], bool) {
	pr, ok := o.r.importRes[id]
	return pr, ok
}

func (o ownerRes) LabelRes(id syntax.NodeId) (syntax.NodeId, bool) {
	t, ok := o.r.labelRes[id]
	return t, ok
}

func (o ownerRes) DefId(id syntax.NodeId) (base.DefId, bool) {
	d, ok := o.r.c.nodeDef[id]
	return d, ok
}

func (o ownerRes) SyntheticDefId(kind lower.SyntheticConst, id syntax.NodeId) (base.DefId, bool) {
	if kind != lower.SyntheticConstPathArg {
		return base.NoDef, false
	}
	d, ok := o.r.synthetic[id]
	return d, ok
}

func (o ownerRes) TraitMap(id syntax.NodeId) []hir.TraitCandidate { return o.r.traitMap[id] }
