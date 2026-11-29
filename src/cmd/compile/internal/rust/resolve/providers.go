package resolve

import (
	"sync/atomic"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Providers of the queries owned by name resolution: attrs,
// hir_crate_items, hir_module_items, crate_features, visibility,
// get_lang_items and all_diagnostic_items. They are registered per
// compilation by RunEager and read the frozen resolvers.

type atomicResolver = atomic.Pointer[Resolver]

func nanotime() int64 { return time.Now().UnixNano() }

func registerProviders(tcx *middle.Ctxt, p *Program) {
	// Session-level facts (the loaded set and visibility closures are
	// properties of this compilation's crate graph): one provider for
	// every crate.
	both(tcx, middle.CrateLoadedQuery, func(tcx *middle.Ctxt, c base.CrateNum) bool { return p.isLoaded(c) })
	both(tcx, middle.CrateVisibleSetQuery, func(tcx *middle.Ctxt, c base.CrateNum) *middle.CrateSet { return p.visibleSet(c) })
	both(tcx, middle.VisibleParentMapQuery, func(tcx *middle.Ctxt, c base.CrateNum) middle.VisibleParentMap {
		return p.visibleParentMap(tcx, c)
	})
	both(tcx, middle.TrimmedDefPathsQuery, func(tcx *middle.Ctxt, c base.CrateNum) middle.TrimmedDefPaths {
		return p.trimmedDefPaths(tcx, c)
	})

	// Per-crate facts: the local provider reads the root crate's resolver;
	// the extern provider serves upstream crates, here from their
	// in-memory frozen resolvers (the metadata decoder replaces it).
	defs(tcx, p, middle.AttrsQuery, nil, func(tcx *middle.Ctxt, r *Resolver, def base.DefId) []*syntax.Attribute {
		return r.attrsOf(tcx, def)
	})
	crates(tcx, p, middle.HirCrateItemsQuery, func(c base.CrateNum) *middle.ModuleItems {
		return &middle.ModuleItems{CrateRoot: middle.CrateRoot(c), Submodules: []base.DefId{middle.CrateRoot(c)}}
	}, func(tcx *middle.Ctxt, r *Resolver, c base.CrateNum) *middle.ModuleItems {
		if r.AST == nil {
			// Proc-macro crates have no AST.
			return &middle.ModuleItems{CrateRoot: middle.CrateRoot(c), Submodules: []base.DefId{middle.CrateRoot(c)}}
		}
		return r.crateItems(tcx, false)
	})
	crates(tcx, p, middle.HirCrateItemsForcedQuery, func(c base.CrateNum) *middle.ModuleItems {
		return &middle.ModuleItems{CrateRoot: middle.CrateRoot(c), Submodules: []base.DefId{middle.CrateRoot(c)}}
	}, func(tcx *middle.Ctxt, r *Resolver, c base.CrateNum) *middle.ModuleItems {
		if r.AST == nil || len(r.units) == 0 {
			return tcx.HirCrateItems(c)
		}
		r.ForceAllBodies(tcx)
		return r.crateItems(tcx, true)
	})
	defs(tcx, p, middle.HirModuleItemsQuery, func(base.DefId) *middle.ModuleItems {
		return &middle.ModuleItems{CrateRoot: base.NoDef}
	}, func(tcx *middle.Ctxt, r *Resolver, mod base.DefId) *middle.ModuleItems {
		if r.AST == nil {
			return &middle.ModuleItems{CrateRoot: base.NoDef}
		}
		return r.moduleItems(tcx, mod)
	})
	crates(tcx, p, middle.CrateFeaturesQuery, func(base.CrateNum) *middle.Features {
		return middle.NewFeatures(nil)
	}, func(tcx *middle.Ctxt, r *Resolver, _ base.CrateNum) *middle.Features {
		if r.features == nil {
			return middle.NewFeatures(nil)
		}
		return r.features
	})
	defs(tcx, p, middle.VisibilityQuery, func(base.DefId) ty.Visibility { return ty.VisPublic },
		func(tcx *middle.Ctxt, r *Resolver, def base.DefId) ty.Visibility { return r.visibilityQuery(tcx, def) })
	crates(tcx, p, middle.CrateLangItemDefsQuery, nil, func(tcx *middle.Ctxt, r *Resolver, _ base.CrateNum) []middle.NamedDef {
		return itemDefs(r.langCands)
	})
	crates(tcx, p, middle.CrateDiagnosticItemDefsQuery, nil, func(tcx *middle.Ctxt, r *Resolver, _ base.CrateNum) []middle.NamedDef {
		// rustc collects diagnostic items only in crates with
		// `#![feature(rustc_attrs)]`.
		if r.features != nil && r.features.Enabled("rustc_attrs") {
			return itemDefs(r.diagCands)
		}
		return nil
	})
	crates(tcx, p, middle.CrateCodegenAttrItemsQuery, nil, func(tcx *middle.Ctxt, r *Resolver, _ base.CrateNum) []base.DefId {
		return r.codegenAttrItems
	})
	crates(tcx, p, middle.CrateLinkForeignModsQuery, nil, func(tcx *middle.Ctxt, r *Resolver, _ base.CrateNum) []middle.LinkForeignMod {
		return r.linkForeignMods
	})
	defs(tcx, p, middle.DefHasTypeOrConstParamsQuery, nil, func(tcx *middle.Ctxt, r *Resolver, def base.DefId) bool {
		if r.hasTyConstParams.get(def.Index) {
			return true
		}
		switch tcx.DefKind(def) {
		case base.DefAssocFn, base.DefAssocConst, base.DefAssocTy:
			parent := tcx.Parent(def)
			// A trait's generics include `Self`.
			return tcx.DefKind(parent) == base.DefTrait || r.hasTyConstParams.get(parent.Index)
		}
		return false
	})
	crates(tcx, p, middle.ImplHeadersQuery, nil, func(tcx *middle.Ctxt, r *Resolver, _ base.CrateNum) []middle.ImplHeader {
		if r.AST == nil {
			return nil
		}
		return r.implHeaders(tcx)
	})
	defs(tcx, p, middle.AssocItemHeaderQuery, nil, func(tcx *middle.Ctxt, r *Resolver, def base.DefId) middle.AssocItemHeader {
		return r.assocItemHeader(tcx, def)
	})
	defs(tcx, p, middle.ExpnThatDefinedQuery, func(base.DefId) base.ExpnId { return base.RootExpn },
		func(tcx *middle.Ctxt, r *Resolver, def base.DefId) base.ExpnId {
			return r.expnThatDefined.get(def.Index)
		})
	crates(tcx, p, middle.MainDefQuery, nil, func(tcx *middle.Ctxt, r *Resolver, _ base.CrateNum) hir.Res {
		return r.resolveMain()
	})

	// Whole-program tables built from the per-crate ones.
	middle.LangItemsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, _ struct{}) *middle.LangItems {
		return p.collectLangItems(tcx)
	})
	middle.AllDiagnosticItemsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, _ struct{}) *middle.DiagnosticItems {
		return p.collectDiagnosticItems(tcx)
	})
	for _, f := range extraProviders {
		f(tcx, p)
	}
}

// both registers f as the local and the extern provider of q.
func both[K comparable, V any](tcx *middle.Ctxt, q *middle.Query[K, V], f middle.Provider[K, V]) {
	q.ProvideFor(tcx, f)
	q.ProvideExternFor(tcx, f)
}

// crates registers a per-crate query keyed by CrateNum: f over the root
// crate's resolver locally, over upstream crates' in-memory resolvers
// externally; unloaded crates get empty (nil if empty is nil).
func crates[V any](tcx *middle.Ctxt, p *Program, q *middle.Query[base.CrateNum, V], empty func(base.CrateNum) V,
	f func(tcx *middle.Ctxt, r *Resolver, c base.CrateNum) V) {
	emptyOf := func(c base.CrateNum) V {
		var zero V
		if empty != nil {
			return empty(c)
		}
		return zero
	}
	q.ProvideFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) V { return f(tcx, p.rootResolver(c), c) })
	q.ProvideExternFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) V {
		r := frozenResolver(tcx, c)
		if r == nil || !p.isLoaded(c) {
			return emptyOf(c)
		}
		return f(tcx, r, c)
	})
}

// defs is crates for queries keyed by DefId.
func defs[V any](tcx *middle.Ctxt, p *Program, q *middle.Query[base.DefId, V], empty func(base.DefId) V,
	f func(tcx *middle.Ctxt, r *Resolver, def base.DefId) V) {
	emptyOf := func(def base.DefId) V {
		var zero V
		if empty != nil {
			return empty(def)
		}
		return zero
	}
	q.ProvideFor(tcx, func(tcx *middle.Ctxt, def base.DefId) V { return f(tcx, p.rootResolver(def.Krate), def) })
	q.ProvideExternFor(tcx, func(tcx *middle.Ctxt, def base.DefId) V {
		r := frozenResolver(tcx, def.Krate)
		if r == nil || !p.isLoaded(def.Krate) {
			return emptyOf(def)
		}
		return f(tcx, r, def)
	})
}

// resolveMain is rustc's Resolver::resolve_main: `main` in the value
// namespace of the crate root, for executables only.
func (r *Resolver) resolveMain() hir.Res {
	exe := false
	for _, t := range r.Crate.Types {
		if t == session.CrateBin {
			exe = true
		}
	}
	if !exe {
		return hir.Res{}
	}
	ps := &ParentScope{Module: r.GraphRoot, Expansion: base.RootExpn, MacroRules: &MacroRulesScopeRef{}}
	d, _ := r.ResolveIdentInModule(murModule(r.GraphRoot), base.Ident{Name: "main"}, base.ValueNS, ps, ResolveOpts{})
	if d == nil {
		return hir.Res{}
	}
	return d.Res()
}

// visibleSet is the reflexive-transitive closure of the crates c loaded.
func (p *Program) visibleSet(c base.CrateNum) *middle.CrateSet {
	set := middle.NewCrateSet(len(p.tasks))
	set.Add(c)
	stack := []base.CrateNum{c}
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		h := p.headers[x].Load()
		if h == nil {
			continue
		}
		for _, d := range h.refs {
			if !set.Has(d) {
				set.Add(d)
				stack = append(stack, d)
			}
		}
	}
	return set
}

// isLoaded reports whether crate c is loaded (design §5.1.1). During the
// eager phase every crate whose eager phase finished counts as loaded.
func (p *Program) isLoaded(c base.CrateNum) bool {
	if p.loadedDone.Load() {
		return p.loaded[c]
	}
	return p.headers[c].Load() != nil
}

// LoadedResolver returns the frozen resolver of the root crate c (nil
// while it is not resolved). Upstream crates are reached only through
// their crate stores: asking for one is a bug.
func (p *Program) LoadedResolver(c base.CrateNum) *Resolver {
	if c != p.root {
		base.Bugf("resolve: LoadedResolver of upstream crate %s (use its crate store)", p.sess.Graph.Crate(c).Name)
	}
	return p.root_.Load()
}

// rootResolver returns the resolver of the crate being compiled; c must
// be that crate (local providers are only asked about it).
func (p *Program) rootResolver(c base.CrateNum) *Resolver {
	if c != p.root {
		base.Bugf("resolve: local provider asked about upstream crate %s", p.sess.Graph.Crate(c).Name)
	}
	r := p.root_.Load()
	if r == nil {
		base.Bugf("resolve: root crate %s is not resolved yet", p.sess.Graph.Crate(c).Name)
	}
	return r
}

// extraProviders are provider registrations of other parts of the package
// (late resolution), appended from their init functions; they run for
// every compilation RunEager starts.
var extraProviders []func(tcx *middle.Ctxt, p *Program)

// attrsOf returns the attributes written on def in the expanded AST.
func (r *Resolver) attrsOf(tcx *middle.Ctxt, def base.DefId) []*syntax.Attribute {
	if def.Index == 0 {
		if r.AST == nil {
			return nil
		}
		return r.AST.Attrs
	}
	if tcx.DefKind(def) == base.DefClosure {
		// Lowering adds attributes closures do not have in the AST (an
		// async fn's `#[track_caller]` forwarded to its coroutine
		// closure): rustc's attrs of a local def are its HIR attrs.
		return tcx.HirAttrs(tcx.LocalDefIdToHirId(def))
	}
	switch n := tcx.DefData(def).Node.(type) {
	case *syntax.Item:
		return n.Attrs
	case *syntax.AssocItem:
		return n.Attrs
	case *syntax.ForeignItem:
		return n.Attrs
	case *syntax.Variant:
		return n.Attrs
	case *syntax.FieldDef:
		return n.Attrs
	case *syntax.GenericParam:
		return n.Attrs
	case *syntax.Param:
		return n.Attrs
	case *syntax.Expr:
		return n.Attrs
	}
	return nil
}

// visibilityQuery is rustc's visibility provider (rustc_privacy
// local_visibility): the visibility resolution recorded, or for
// definitions without one: trait impl items inherit their trait's
// visibility, everything else is restricted to its parent module.
func (r *Resolver) visibilityQuery(tcx *middle.Ctxt, def base.DefId) ty.Visibility {
	if e := r.visibilities.get(def.Index); e.set {
		return e.vis
	}
	if def.Index == 0 {
		return ty.VisPublic
	}
	d := tcx.DefData(def)
	switch d.Kind {
	case base.DefAssocFn, base.DefAssocConst, base.DefAssocTy:
		parent := tcx.Parent(def)
		if tcx.IsTraitImpl(parent) {
			if tr, ok := tcx.ImplTraitRef(parent); ok {
				return tcx.Visibility(tr.Def)
			}
		}
	}
	return ty.VisRestricted(tcx.ParentModule(def))
}

// isForeignFn reports whether def is a fn inside an `extern` block.
func isForeignFn(tcx *middle.Ctxt, def base.DefId) bool {
	if tcx.DefKind(def) != base.DefFn {
		return false
	}
	p, ok := tcx.OptParent(def)
	return ok && tcx.DefKind(p) == base.DefForeignMod
}

// weakLangItems are rustc's WEAK_LANG_ITEMS.
var weakLangItems = map[string]bool{"panic_impl": true, "eh_personality": true}

// collectLangItems collects `#[lang]`/`#[panic_handler]` over the loaded
// crates in dependency order (rustc check_for_lang + finalize_lang_items).
func (p *Program) collectLangItems(tcx *middle.Ctxt) *middle.LangItems {
	li := middle.NewLangItems()
	for c := range p.headers {
		if !p.isLoaded(base.CrateNum(c)) {
			continue
		}
		for _, cand := range tcx.CrateLangItemDefs(base.CrateNum(c)) {
			l, ok := middle.LangItemFromName(cand.Name)
			if !ok {
				continue
			}
			if weakLangItems[cand.Name] && isForeignFn(tcx, cand.Def) {
				continue
			}
			if old, ok := li.Get(l); ok && old != cand.Def {
				p.sess.Diag.Errorf(tcx.DefData(cand.Def).Span, "found duplicate lang item `%s`", cand.Name)
				continue
			}
			li.Set(l, cand.Def)
		}
	}
	return li
}

type langCandidate struct {
	name string
	def  base.DefId
}

// itemDefs converts collected candidates to the crate_* query shape.
func itemDefs(cs []langCandidate) []middle.NamedDef {
	out := make([]middle.NamedDef, len(cs))
	for i, c := range cs {
		out[i] = middle.NamedDef{Name: c.name, Def: c.def}
	}
	return out
}

// collectDiagnosticItems collects `#[rustc_diagnostic_item = "name"]` of
// the loaded crates, later crates overriding earlier ones as rustc's map
// insertion does.
func (p *Program) collectDiagnosticItems(tcx *middle.Ctxt) *middle.DiagnosticItems {
	byName := map[string]base.DefId{}
	var order []string
	for c := range p.headers {
		if !p.isLoaded(base.CrateNum(c)) {
			continue
		}
		for _, d := range tcx.CrateDiagnosticItemDefs(base.CrateNum(c)) {
			if _, seen := byName[d.Name]; !seen {
				order = append(order, d.Name)
			}
			byName[d.Name] = d.Def
		}
	}
	di := middle.NewDiagnosticItems()
	for _, n := range order {
		di.Set(n, byName[n])
	}
	return di
}
