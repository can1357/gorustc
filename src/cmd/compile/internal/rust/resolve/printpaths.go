package resolve

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Providers of the queries the type printer uses for rustc's re-export
// aware and trimmed paths: visible_parent_map and trimmed_def_paths.

// moduleChildren returns rustc's module_children of an upstream
// module-like definition from its crate store.
func moduleChildren(tcx *middle.Ctxt, def base.DefId) []middle.ModChild {
	s := tcx.CrateStore(def.Krate)
	if s == nil {
		return nil
	}
	return s.ModuleChildren(def)
}

// isDocHidden reports `#[doc(hidden)]` on def (rustc is_doc_hidden).
func isDocHidden(tcx *middle.Ctxt, def base.DefId) bool {
	return hasDocHidden(tcx.Attrs(def))
}

func hasDocHidden(attrs []*syntax.Attribute) bool {
	for _, a := range attrs {
		if !a.HasName("doc") {
			continue
		}
		list, _ := a.MetaItemList()
		for i := range list {
			if n, ok := list[i].Name(); ok && n == "hidden" {
				return true
			}
		}
	}
	return false
}

// directDeps returns the crates key loaded directly, in load order
// (rustc: crates whose ExternCrate is direct), and the crates rustc leaves
// without ExternCrate: injected ones not reachable from a direct one.
func (p *Program) directDeps(key base.CrateNum) (direct, noExternCrate []base.CrateNum) {
	h := p.headers[key].Load()
	if h == nil {
		return nil, nil
	}
	reach := make([]bool, len(p.tasks))
	var stack []base.CrateNum
	for _, c := range h.refs {
		if h.direct[c] {
			direct = append(direct, c)
			stack = append(stack, c)
		}
	}
	for len(stack) > 0 {
		c := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if reach[c] {
			continue
		}
		reach[c] = true
		if d := p.headers[c].Load(); d != nil {
			stack = append(stack, d.refs...)
		}
	}
	// Crates reachable only from injected ones have no ExternCrate.
	other := make([]bool, len(p.tasks))
	for _, c := range h.refs {
		if !h.direct[c] {
			stack = append(stack, c)
		}
	}
	for len(stack) > 0 {
		c := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if reach[c] || other[c] {
			continue
		}
		other[c] = true
		if d := p.headers[c].Load(); d != nil {
			stack = append(stack, d.refs...)
		}
	}
	for c, ok := range other {
		if ok {
			noExternCrate = append(noExternCrate, base.CrateNum(c))
		}
	}
	return direct, noExternCrate
}

// visibleParentMap is rustc's visible_parent_map provider
// (rustc_metadata cstore_impl.rs): a breadth-first walk over the public
// module children of the crates with a direct (or no) ExternCrate,
// recording for every definition the first module it is reachable
// through; `_` re-exports, doc(hidden) parents and doc(hidden) re-exports
// are fallbacks used only when nothing better exists.
func (p *Program) visibleParentMap(tcx *middle.Ctxt, key base.CrateNum) middle.VisibleParentMap {
	parents := map[base.DefId]base.DefId{}
	fallback := map[base.DefId]base.DefId{}
	children := map[base.DefId][]middle.ModChild{}
	direct, none := p.directDeps(key)
	// rustc walks tcx.crates() in CrateNum (load) order, skipping crates
	// whose ExternCrate is indirect.
	queue := append(append([]base.DefId(nil), cratesRoots(direct)...), cratesRoots(none)...)
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		cs := moduleChildren(tcx, parent)
		children[parent] = cs
		parentHidden := isDocHidden(tcx, parent)
		for _, c := range cs {
			if !c.Vis.Public {
				continue
			}
			def, ok := c.Res.OptDefId()
			if !ok {
				continue
			}
			fb := c.Ident.Name == syntax.KwUnderscore || parentHidden ||
				len(c.Reexport) > 0 && isDocHidden(tcx, c.Reexport[0])
			if _, ok := parents[def]; ok {
				// rustc remaps only definitions of the local crate,
				// which upstream modules never contain.
				continue
			}
			if !fb {
				parents[def] = parent
			}
			if _, ok := fallback[def]; ok {
				continue
			}
			if fb {
				fallback[def] = parent
			}
			if _, ok := c.Res.ModuleLikeDefId(); ok {
				queue = append(queue, def)
			}
		}
	}
	for def, parent := range fallback {
		if _, ok := parents[def]; !ok {
			parents[def] = parent
		}
	}
	out := make(middle.VisibleParentMap, len(parents))
	for def, parent := range parents {
		if def.Krate == key {
			continue
		}
		name := ""
		for _, c := range children[parent] {
			if d, ok := c.Res.OptDefId(); ok && d == def && c.Vis.Public && c.Ident.Name != syntax.KwUnderscore {
				name = c.Ident.Name
				break
			}
		}
		out[def] = ty.VisibleParent{Parent: parent, Name: name}
	}
	return out
}

func cratesRoots(cs []base.CrateNum) []base.DefId {
	out := make([]base.DefId, len(cs))
	for i, c := range cs {
		out[i] = middle.CrateRoot(c)
	}
	return out
}

// nsKey is a (namespace, name) pair of trimmed_def_paths.
type nsKey struct {
	ns   base.Namespace
	name string
}

// trimmedDefPaths is rustc's trimmed_def_paths (rustc_middle
// ty/print/pretty.rs): every name of the key crate's free items and of the
// public, non-doc(hidden) items reachable through public module children
// of its direct dependencies, keyed by (namespace, name); names the key
// crate uses through its glob imports and names bound to several
// definitions are dropped; each remaining definition gets its
// lexicographically smallest unique name.
func (p *Program) trimmedDefPaths(tcx *middle.Ctxt, key base.CrateNum) middle.TrimmedDefPaths {
	if key != p.root {
		return middle.TrimmedDefPaths{}
	}
	r := p.rootResolver(key)
	// glob_map is complete only once every body of the crate is resolved.
	items := tcx.HirCrateItems(key)
	for _, list := range [][]base.DefId{items.FreeItems, items.TraitItems, items.ImplItems, items.ForeignItems} {
		for _, def := range list {
			middle.HirOwnerQuery.Get(tcx, def)
		}
	}
	unique := map[nsKey]base.DefId{}
	ambiguous := map[nsKey]bool{}
	r.globNames.Range(func(k, _ any) bool {
		for _, ns := range []base.Namespace{base.TypeNS, base.ValueNS, base.MacroNS} {
			ambiguous[nsKey{ns, k.(string)}] = true
		}
		return true
	})
	collect := func(name string, ns base.Namespace, def base.DefId) {
		k := nsKey{ns, name}
		if ambiguous[k] {
			return
		}
		if old, ok := unique[k]; ok {
			if old != def {
				delete(unique, k)
				ambiguous[k] = true
			}
			return
		}
		unique[k] = def
	}
	for _, def := range items.FreeItems {
		switch tcx.DefKind(def) {
		case base.DefUse, base.DefImpl, base.DefForeignMod, base.DefGlobalAsm:
			continue
		}
		name := tcx.DefData(def).Name()
		if name == "" {
			continue
		}
		ns, ok := tcx.DefKind(def).Namespace()
		if !ok {
			ns = base.TypeNS
		}
		collect(name, ns, def)
	}
	direct, _ := p.directDeps(key)
	stack := cratesRoots(direct)
	seen := map[base.DefId]bool{}
	for len(stack) > 0 {
		def := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, c := range moduleChildren(tcx, def) {
			if !c.Vis.Public || c.Res.Kind != hir.ResDef {
				continue
			}
			kind := c.Res.Def.Tag
			if kind == base.DefAssocTy || kind == base.DefTyAlias {
				continue
			}
			if isDocHidden(tcx, c.Res.DefId) {
				continue
			}
			if ns, ok := kind.Namespace(); ok {
				collect(c.Ident.Name, ns, c.Res.DefId)
			}
			if c.Res.Def.IsModuleLike() && !seen[c.Res.DefId] {
				seen[c.Res.DefId] = true
				stack = append(stack, c.Res.DefId)
			}
		}
	}
	out := middle.TrimmedDefPaths{}
	for k, def := range unique {
		if old, ok := out[def]; !ok || k.name < old {
			out[def] = k.name
		}
	}
	return out
}
