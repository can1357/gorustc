package resolve

import (
	"slices"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/expand"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Upstream crates (design §8.1, perf-design §2.6 M2). A crate never reads
// another crate's resolver: everything it needs about an upstream crate
// comes from that crate's middle.CrateStore (module children, macros,
// expansion facts) or from per-crate queries whose extern providers serve
// upstream keys. This file holds the in-memory implementation of both,
// frozenStore over a frozen resolver of this process; the metadata decoder
// is the other one.

// frozenStore is the CrateStore of a crate expanded in this process.
type frozenStore struct {
	r *Resolver
	// children caches ModuleChildren per module DefIndex.
	children sync.Map // base.DefIndex -> []middle.ModChild
}

var _ middle.CrateStore = (*frozenStore)(nil)

func newFrozenStore(r *Resolver) *frozenStore { return &frozenStore{r: r} }

// frozenResolver returns the frozen resolver behind the store of upstream
// crate c, for the in-memory extern providers (nil if c has no in-memory
// store). Nothing else may reach another crate's resolver.
func frozenResolver(tcx *middle.Ctxt, c base.CrateNum) *Resolver {
	if s, ok := tcx.CrateStore(c).(*frozenStore); ok {
		return s.r
	}
	return nil
}

// FrozenResolver is frozenResolver for the in-memory extern providers of
// the late half of the package and of lowering.
func FrozenResolver(tcx *middle.Ctxt, c base.CrateNum) *Resolver { return frozenResolver(tcx, c) }

// ModuleChildren implements middle.CrateStore: the module's own
// definitions, then its re-exports, each in resolution insertion order;
// ambiguous glob names and erroneous bindings are left out.
func (s *frozenStore) ModuleChildren(mod base.DefId) []middle.ModChild {
	if v, ok := s.children.Load(mod.Index); ok {
		return v.([]middle.ModChild)
	}
	m := s.r.moduleMap.get(mod.Index)
	if m == nil {
		return nil
	}
	var defs, reexports []middle.ModChild
	m.ForEachChild(func(k BindingKey, orig base.Span, d *Decl) {
		c, ok := modChildOf(k, orig, d)
		if !ok {
			return
		}
		if len(c.Reexport) > 0 || d.Kind == DeclImport {
			reexports = append(reexports, c)
		} else {
			defs = append(defs, c)
		}
	})
	out := slices.Clip(append(defs, reexports...))
	v, _ := s.children.LoadOrStore(mod.Index, out)
	return v.([]middle.ModChild)
}

// modChildOf converts a module binding to a ModChild.
func modChildOf(k BindingKey, orig base.Span, d *Decl) (middle.ModChild, bool) {
	res := d.Res()
	if res.Kind == hir.ResErr {
		return middle.ModChild{}, false
	}
	if _, _, ambiguous := d.DescentToAmbiguity(); ambiguous {
		return middle.ModChild{}, false
	}
	// The span keeps the binding key's context, so that lookups
	// downstream normalize to the same key.
	sp := orig
	sp.Ctxt = k.Ident.Ctxt
	c := middle.ModChild{Ident: base.Ident{Name: k.Ident.Name, Span: sp}, Res: res, Vis: d.Vis()}
	for x := d; x.Kind == DeclImport; x = x.SourceDecl {
		if x.Import.DefId.IsValid() {
			c.Reexport = append(c.Reexport, x.Import.DefId)
		}
	}
	return c, true
}

// ModuleChild implements middle.CrateStore.
func (s *frozenStore) ModuleChild(mod base.DefId, ns base.Namespace, key base.IdentKey) (middle.ModChild, bool) {
	m := s.r.moduleMap.get(mod.Index)
	if m == nil {
		return middle.ModChild{}, false
	}
	k := BindingKey{Ident: key, Ns: ns}
	nr := m.resolutions.get(k)
	if nr == nil {
		return middle.ModChild{}, false
	}
	d := nr.BestDecl()
	if d == nil {
		return middle.ModChild{}, false
	}
	return modChildOf(k, nr.OrigIdentSpan, d)
}

// Macro implements middle.CrateStore.
func (s *frozenStore) Macro(def base.DefId) *middle.MacroDefData {
	r := s.r
	ext := r.localMacroMap.get(def.Index)
	ok := ext != nil
	if !ok || def.Krate != r.Krate {
		return nil
	}
	export := false
	if o := r.owners.get(def.Index); o != nil && o.Item != nil {
		export = findAttr(o.Item.Attrs, "macro_export") != nil
	}
	d := expand.MacroDefDataOf(ext, r.tcx.DefData(def).Name(), export)
	if r.Crate.ProcMacroDylib != "" {
		d.ProcMacro = middle.ProcMacroRef{Dylib: r.Crate.ProcMacroDylib, Name: d.Name}
	}
	return d
}

// syntaxExtension returns the extension the defining crate compiled
// (in-memory store only: the metadata store compiles MacroDefData).
func (s *frozenStore) syntaxExtension(def base.DefId) *expand.SyntaxExtension {
	ext := s.r.localMacroMap.get(def.Index)
	ok := ext != nil
	if !ok {
		base.Bugf("resolve: no extension for macro %v", def)
	}
	return ext
}

// ProcMacros implements middle.CrateStore.
func (s *frozenStore) ProcMacros() []middle.MacroDefData {
	if s.r.Crate.ProcMacroDylib == "" {
		return nil
	}
	out := make([]middle.MacroDefData, 0, len(s.r.ProcMacros))
	for _, def := range s.r.ProcMacros {
		out = append(out, *s.Macro(def))
	}
	return out
}

// ExpnThatDefined implements middle.CrateStore.
func (s *frozenStore) ExpnThatDefined(def base.DefId) base.ExpnId {
	return s.r.expnThatDefined.get(def.Index)
}

// ExpnParentModule implements middle.CrateStore.
func (s *frozenStore) ExpnParentModule(expn base.ExpnId) (base.DefId, bool) {
	m, ok := s.r.astTransformScope(expn)
	if !ok {
		return base.NoDef, false
	}
	return m.NearestParentMod(), true
}

// DirectDeps implements middle.CrateStore.
func (s *frozenStore) DirectDeps() []base.CrateNum {
	var out []base.CrateNum
	for _, c := range s.r.refs {
		if s.r.direct[c] {
			out = append(out, c)
		}
	}
	return out
}

// ---- upstream modules ----

// externModuleData is the lazily loaded part of an upstream module.
type externModuleData struct {
	once sync.Once
	load func()
}

// externModule returns the module of upstream module-like definition def
// (nil if def is not module-like), materialized from its crate's
// CrateStore as rustc builds external ModuleData: one module object per
// definition per compilation, children loaded on first use.
func (r *Resolver) externModule(def base.DefId) *Module {
	p := r.prog
	if v, ok := p.externModules.Load(def); ok {
		return v.(*Module)
	}
	// Late resolution calls this from many goroutines: use a context of
	// its own for the queries (r.tcx belongs to the crate's eager phase).
	tcx := p.tcx.Fork()
	kind := tcx.DefKind(def)
	switch kind {
	case base.DefMod, base.DefEnum, base.DefTrait:
	default:
		return nil
	}
	store := tcx.CrateStore(def.Krate)
	if store == nil {
		base.Bugf("resolve: crate %s has no crate store", tcx.CrateName(def.Krate))
	}
	var parent *Module
	if def.Index != 0 {
		a := tcx.Parent(def)
		for r.externModule(a) == nil {
			a = tcx.Parent(a)
		}
		parent = r.externModule(a)
	}
	dd := tcx.DefData(def)
	m := &Module{Parent: parent, Kind: ModuleDef, DefKind: kind, DefId: def, NodeId: syntax.DummyNodeId, Name: dd.Name(),
		Expansion: base.RootExpn, Span: dd.Span, Krate: def.Krate}
	vis := ty.VisPublic
	if def.Index != 0 {
		vis = tcx.Visibility(def)
	}
	m.SelfDecl = r.newDefDecl(hir.DefRes(hir.Kind(kind), def), vis, dd.Span, base.RootExpn, parent)
	m.extern = &externModuleData{load: func() {
		var underscores uint32
		for _, c := range store.ModuleChildren(def) {
			ns, ok := c.Res.Ns()
			if !ok {
				continue
			}
			k := BindingKey{Ident: c.Ident.Macros20Key(), Ns: ns}
			if c.Ident.Name == syntax.KwUnderscore {
				underscores++
				k.Disambiguator = underscores
			}
			nr := m.resolutions.getOrCreate(k, c.Ident.Span)
			if nr.NonGlobDecl == nil {
				nr.NonGlobDecl = r.newDefDecl(c.Res, c.Vis, c.Ident.Span, base.RootExpn, m)
			}
		}
	}}
	v, _ := p.externModules.LoadOrStore(def, m)
	return v.(*Module)
}

// table returns the module's resolutions, loading an upstream module's
// children first.
func (m *Module) table() *resolutionTable {
	if e := m.extern; e != nil {
		e.once.Do(e.load)
	}
	return &m.resolutions
}

// ModuleBinding returns the best declaration of key in module m (nil if
// none); upstream modules are served from their crate store.
func (r *Resolver) ModuleBinding(m *Module, key BindingKey) *Decl {
	nr := m.table().get(key)
	if nr == nil {
		return nil
	}
	return nr.BestDecl()
}
