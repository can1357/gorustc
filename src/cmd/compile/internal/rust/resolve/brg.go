package resolve

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_resolve/src/build_reduced_graph.rs: planting the names of
// a fragment's items into the module graph, creating modules for `mod`,
// enums, traits and blocks with items, turning `use` trees into imports,
// recording macro invocation sites and `macro_rules!` scopes.

// newLocalModule creates a module of the crate.
func (r *Resolver) newLocalModule(parent *Module, kind ModuleKind, defKind base.DefKind, def base.DefId, id syntax.NodeId, name string,
	expn base.ExpnId, sp base.Span, noImplicitPrelude bool) *Module {
	m := &Module{Parent: parent, Kind: kind, DefKind: defKind, DefId: def, NodeId: id, Name: name, Expansion: expn, Span: sp,
		NoImplicitPrelude: noImplicitPrelude, Krate: r.Krate, unit: r.cur}
	if kind == ModuleDef {
		vis := ty.VisPublic
		if def.Index != 0 {
			vis = r.visibilityOf(def)
		}
		m.SelfDecl = r.newDefDecl(hir.DefRes(hir.Kind(defKind), def), vis, sp, expn, parent)
		r.moduleMap.set(def.Index, m)
	}
	r.localModules = append(r.localModules, m)
	return m
}

// setVis records the visibility of a local definition (rustc
// feed_visibility).
func (r *Resolver) setVis(def base.DefId, vis ty.Visibility) {
	r.visibilities.set(def.Index, visEntry{vis, true})
}

// visibilityOf returns a recorded visibility.
func (r *Resolver) visibilityOf(def base.DefId) ty.Visibility {
	if def.Krate != r.Krate {
		return r.prog.tcx.Fork().Visibility(def)
	}
	if e := r.visibilities.get(def.Index); e.set {
		return e.vis
	}
	if def.Index == 0 {
		return ty.VisPublic
	}
	base.Bugf("resolve: no visibility recorded for %v", def)
	return ty.Visibility{}
}

// defRes returns Res::Def for a definition of any crate.
func (r *Resolver) defRes(def base.DefId) hir.Res {
	if def.Krate != r.Krate {
		base.Bugf("resolve: defRes(%v) asked of crate %s", def, r.Crate.Name)
	}
	d := r.tcx.DefData(def)
	k := hir.DefKind{Tag: d.Kind}
	switch d.Kind {
	case base.DefCtor:
		k.CtorOf, k.CtorKind = d.CtorOf, d.CtorKind
	case base.DefStatic:
		if d.StaticMut {
			k.Mutability = hir.Mut
		}
		k.Nested = d.StaticNested
		if r.unsafeStatics.get(def.Index) {
			k.Safety = hir.Unsafe
		}
	case base.DefMacro:
		k.MacroKinds = r.macroKinds.get(def.Index)
	case base.DefImpl:
		k.OfTrait = d.ImplOfTrait
	}
	return hir.DefRes(k, def)
}

// ---- visibilities ----

// tryResolveVisibility resolves an item's visibility (rustc
// try_resolve_visibility); ok false when it cannot be resolved (yet).
func (r *Resolver) tryResolveVisibility(ps *ParentScope, vis *syntax.Visibility) (ty.Visibility, bool) {
	switch vis.Kind {
	case syntax.VisPublic:
		return ty.VisPublic, true
	case syntax.VisInherited:
		m := ps.Module
		if m.Kind == ModuleDef && (m.DefKind == base.DefEnum || m.DefKind == base.DefTrait) {
			return r.visibilityOf(m.DefId), true
		}
		return ty.VisRestricted(m.NearestParentMod()), true
	}
	path := vis.Path
	first := path.Segments[0].Ident
	var segs []Segment
	if !isPathSegmentKeyword(first.Name) {
		if !r.isRust2015(first.Span) {
			return ty.Visibility{}, false
		}
		segs = append(segs, SegmentFromIdent(base.Ident{Name: syntax.KwPathRoot, Span: base.Span{Lo: path.Span.Lo, Hi: path.Span.Lo, Ctxt: first.Span.Ctxt}}))
	}
	segs = append(segs, SegmentsFromPath(path)...)
	pr := r.ResolvePath(segs, 0, false, ps, ResolveOpts{})
	if pr.Kind == PathModule && pr.Module.Kind == MURModule {
		m := pr.Module.Module
		if m.IsNormal() {
			v := ty.VisRestricted(m.DefId)
			if r.isAccessibleFrom(v, ps.Module) {
				return v, true
			}
		}
	}
	return ty.Visibility{}, false
}

// resolveVisibility resolves a visibility, reporting failures at the end of
// resolution as rustc does (delayed: modules may still be collected).
func (v *defCollector) resolveVisibility(vis *syntax.Visibility) ty.Visibility {
	if res, ok := v.r.tryResolveVisibility(&v.ps, vis); ok {
		return res
	}
	v.r.delayedVisErrors = append(v.r.delayedVisErrors, delayedVis{vis: vis, ps: v.ps})
	return ty.VisPublic
}

type delayedVis struct {
	vis *syntax.Visibility
	ps  ParentScope
}

// reportDelayedVisErrors re-resolves visibilities that failed during
// collection.
func (r *Resolver) reportDelayedVisErrors() {
	for _, d := range r.delayedVisErrors {
		if _, ok := r.tryResolveVisibility(&d.ps, d.vis); !ok {
			r.errorf(d.vis.Span, "cannot resolve visibility path")
		}
	}
	r.delayedVisErrors = nil
}

// ---- items ----

func (v *defCollector) brgVisitItem(it *syntax.Item, def base.DefId) {
	origModule := v.ps.Module
	if _, ok := it.Kind.(*syntax.ItemMacroDef); ok {
		scope := v.defineMacro(it, def)
		syntax.WalkItem(v, it)
		v.ps.MacroRules = scope
		v.ps.Module = origModule
		return
	}
	origMacroRules := v.ps.MacroRules
	v.buildReducedGraphForItem(it, def)
	if mod, ok := it.Kind.(*syntax.ItemMod); ok {
		v.VisitVis(v, &it.Vis)
		v.VisitIdent(v, mod.Ident)
		for _, sub := range mod.Items {
			v.VisitItem(v, sub)
		}
		for _, a := range it.Attrs {
			v.VisitAttribute(v, a)
		}
		if !v.containsMacroUse(it.Attrs) {
			v.ps.MacroRules = origMacroRules
		}
	} else {
		oldContainer := v.container
		switch it.Kind.(type) {
		case *syntax.Trait, *syntax.Impl, *syntax.ForeignMod:
			v.container = def
		}
		syntax.WalkItem(v, it)
		v.container = oldContainer
		v.ps.MacroRules = origMacroRules
	}
	v.ps.Module = origModule
}

func (v *defCollector) brgVisitMacCallInModule(id syntax.NodeId) {
	v.ps.MacroRules = v.brgVisitInvocInModule(id)
}

func (v *defCollector) brgVisitBlock(b *syntax.Block) {
	origModule, origMacroRules := v.ps.Module, v.ps.MacroRules
	if blockNeedsAnonymousModule(b) {
		parent := v.ps.Module
		m := v.r.newLocalModule(parent, ModuleBlock, 0, base.NoDef, b.ID, "", v.ps.Expansion, b.Span, parent.NoImplicitPrelude)
		v.r.BlockMap[b.ID] = m
		v.ps.Module = m
	}
	syntax.WalkBlock(v, b)
	v.ps.Module, v.ps.MacroRules = origModule, origMacroRules
}

func blockNeedsAnonymousModule(b *syntax.Block) bool {
	for _, s := range b.Stmts {
		switch s.Kind.(type) {
		case *syntax.StmtItem, *syntax.MacCallStmt:
			return true
		}
	}
	return false
}

// brgVisitInvoc records the parent scope of an invocation.
func (v *defCollector) brgVisitInvoc(id syntax.NodeId) base.ExpnId {
	expn := placeholderExpn(id)
	if _, ok := v.r.invocationParentScopes[expn]; ok {
		base.Bugf("resolve: invocation data reset for %v", expn)
	}
	v.r.invocationParentScopes[expn] = v.ps
	return expn
}

// brgVisitInvocInModule records an invocation that may expand into items
// of the current module.
func (v *defCollector) brgVisitInvocInModule(id syntax.NodeId) *MacroRulesScopeRef {
	expn := v.brgVisitInvoc(id)
	m := v.ps.Module
	if !v.r.sealed(m) {
		if m.unexpandedInvocations == nil {
			m.unexpandedInvocations = map[base.ExpnId]struct{}{}
		}
		m.unexpandedInvocations[expn] = struct{}{}
	}
	return &MacroRulesScopeRef{Scope: MacroRulesScope{Kind: MRSInvocation, Invoc: expn}}
}

func hasAttr(attrs []*syntax.Attribute, name string) bool {
	for _, a := range attrs {
		if a.HasName(name) {
			return true
		}
	}
	return false
}

func findAttr(attrs []*syntax.Attribute, name string) *syntax.Attribute {
	for _, a := range attrs {
		if a.HasName(name) {
			return a
		}
	}
	return nil
}

func (v *defCollector) buildReducedGraphForItem(it *syntax.Item, def base.DefId) {
	r := v.r
	parent := v.ps.Module
	expn := v.ps.Expansion
	sp := it.Span
	vis := v.resolveVisibility(&it.Vis)
	res := r.defRes(def)
	r.setVis(def, vis)
	switch k := it.Kind.(type) {
	case *syntax.ItemUse:
		v.buildReducedGraphForUseTree(it, &k.Tree, it.ID, nil, false, false, vis, it.Span, def)
	case *syntax.ItemExternCrate:
		v.buildReducedGraphForExternCrate(k, it, def, vis)
	case *syntax.ItemMod:
		r.defineLocal(parent, k.Ident, base.TypeNS, res, vis, sp, expn)
		m := r.newLocalModule(parent, ModuleDef, base.DefMod, def, it.ID, k.Ident.Name, expn, it.Span,
			parent.NoImplicitPrelude || hasAttr(it.Attrs, "no_implicit_prelude"))
		v.ps.Module = m
	case *syntax.ConstItem:
		r.defineLocal(parent, k.Ident, base.ValueNS, res, vis, sp, expn)
	case *syntax.Delegation:
		r.defineLocal(parent, k.Ident, base.ValueNS, res, vis, sp, expn)
	case *syntax.StaticItem:
		r.defineLocal(parent, k.Ident, base.ValueNS, res, vis, sp, expn)
	case *syntax.Fn:
		r.defineLocal(parent, k.Ident, base.ValueNS, res, vis, sp, expn)
		v.defineMacro(it, def)
	case *syntax.TyAlias:
		r.defineLocal(parent, k.Ident, base.TypeNS, res, vis, sp, expn)
	case *syntax.TraitAlias:
		r.defineLocal(parent, k.Ident, base.TypeNS, res, vis, sp, expn)
	case *syntax.ItemEnum:
		r.defineLocal(parent, k.Ident, base.TypeNS, res, vis, sp, expn)
		v.ps.Module = r.newLocalModule(parent, ModuleDef, base.DefEnum, def, it.ID, k.Ident.Name, expn, it.Span, parent.NoImplicitPrelude)
	case *syntax.Trait:
		r.defineLocal(parent, k.Ident, base.TypeNS, res, vis, sp, expn)
		v.ps.Module = r.newLocalModule(parent, ModuleDef, base.DefTrait, def, it.ID, k.Ident.Name, expn, it.Span, parent.NoImplicitPrelude)
	case *syntax.ItemStruct:
		v.buildReducedGraphForStructVariant(k.Data.Fields, k.Ident, def, res, vis, sp)
		if k.Data.Kind != syntax.VariantStruct {
			ctorVis := vis
			if vis.Public && hasAttr(it.Attrs, "non_exhaustive") {
				ctorVis = ty.VisRestricted(middle.CrateRoot(r.Krate))
			}
			for _, f := range k.Data.Fields {
				fv, ok := r.tryResolveVisibility(&v.ps, &f.Vis)
				if !ok {
					fv = ty.VisPublic
				}
				if r.visGreaterThan(ctorVis, fv) {
					ctorVis = fv
				}
			}
			ctor := v.createDef(k.Data.CtorID, "", middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfStruct, CtorKind: ctorKindOf(&k.Data), Span: it.Span, Node: &k.Data})
			r.defineLocal(parent, k.Ident, base.ValueNS, r.defRes(ctor), ctorVis, sp, expn)
			r.setVis(ctor, ctorVis)
		}
	case *syntax.ItemUnion:
		v.buildReducedGraphForStructVariant(k.Data.Fields, k.Ident, def, res, vis, sp)
	case *syntax.Impl, *syntax.ForeignMod, *syntax.InlineAsm, *syntax.ConstBlockItem:
	default:
		base.Bugf("resolve: unexpected item kind %T in build_reduced_graph_for_item", k)
	}
}

func ctorKindOf(d *syntax.VariantData) base.CtorKind {
	if d.Kind == syntax.VariantTuple {
		return base.CtorFn
	}
	return base.CtorConst
}

func (v *defCollector) buildReducedGraphForStructVariant(fields []*syntax.FieldDef, ident base.Ident, def base.DefId, res hir.Res, vis ty.Visibility, sp base.Span) {
	v.r.defineLocal(v.ps.Module, ident, base.TypeNS, res, vis, sp, v.ps.Expansion)
	v.r.setVis(def, vis)
	v.r.insertFieldIdents(def, fields)
}

func (r *Resolver) insertFieldIdents(def base.DefId, fields []*syntax.FieldDef) {
	for _, f := range fields {
		if f.IsPlaceholder {
			return
		}
	}
	names := make([]base.Ident, len(fields))
	for i, f := range fields {
		if f.Ident.Name != "" {
			names[i] = f.Ident
		} else {
			names[i] = base.Ident{Name: itoa(i), Span: f.Span}
		}
	}
	r.fieldNames.set(def.Index, names)
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}

// FieldNames returns the field names of a local struct, union or variant
// (tuple fields named by index).
func (r *Resolver) FieldNames(def base.DefId) ([]base.Ident, bool) {
	n := r.fieldNames.get(def.Index)
	ok := n != nil
	return n, ok
}

// ---- use trees ----

func (v *defCollector) addImport(modulePath []Segment, imp *Import, item *syntax.Item, rootSpan base.Span, rootId syntax.NodeId, vis ty.Visibility) {
	r := v.r
	imp.ParentScope = v.ps
	imp.ModulePath = modulePath
	imp.UseSpan = item.Span
	imp.RootSpan = rootSpan
	imp.RootId = rootId
	imp.Vis = vis
	r.indeterminateImports = append(r.indeterminateImports, imp)
	m := v.ps.Module
	switch imp.Kind {
	case ImportSingle:
		if imp.Target.Name != syntax.KwUnderscore {
			for ns := base.TypeNS; ns <= base.MacroNS; ns++ {
				key := BindingKey{Ident: imp.Target.Macros20Key(), Ns: ns}
				nr := m.resolutions.getOrCreate(key, imp.Target.Span)
				nr.SingleImports = append(nr.SingleImports, imp)
			}
		}
	case ImportGlob:
		m.globs = append(m.globs, imp)
	}
}

func (v *defCollector) buildReducedGraphForUseTree(item *syntax.Item, tree *syntax.UseTree, id syntax.NodeId, parentPrefix []Segment,
	nested, listStem bool, vis ty.Visibility, rootSpan base.Span, def base.DefId) {
	r := v.r
	if nested && !listStem {
		r.setVis(def, vis)
	}
	prefix := make([]Segment, 0, len(parentPrefix)+len(tree.Prefix.Segments)+1)
	var first *Segment
	if len(parentPrefix) > 0 {
		first = &parentPrefix[0]
	} else if len(tree.Prefix.Segments) > 0 {
		s := segmentFromAST(&tree.Prefix.Segments[0])
		first = &s
	}
	var rootCtxt base.SyntaxCtxt
	addRoot := false
	switch {
	case first != nil:
		if !isPathSegmentKeyword(first.Ident.Name) && r.isRust2015(first.Ident.Span) {
			rootCtxt, addRoot = first.Ident.Span.Ctxt, true
		}
	case tree.Kind == syntax.UseTreeGlob && r.isRust2015(tree.GlobSpan):
		rootCtxt, addRoot = tree.GlobSpan.Ctxt, true
	}
	if addRoot {
		lo := tree.Prefix.Span.Lo
		prefix = append(prefix, SegmentFromIdent(base.Ident{Name: syntax.KwPathRoot, Span: base.Span{Lo: lo, Hi: lo, Ctxt: rootCtxt}}))
	}
	prefix = append(prefix, parentPrefix...)
	prefix = append(prefix, SegmentsFromPath(&tree.Prefix)...)

	switch tree.Kind {
	case syntax.UseTreeSimple:
		modulePath := prefix[: len(prefix)-1 : len(prefix)-1]
		source := prefix[len(prefix)-1]
		ident := tree.Ident()
		if source.Ident.Name == syntax.KwSelfLower && tree.Rename.Name == "" && len(modulePath) > 0 {
			ident = base.Ident{Name: modulePath[len(modulePath)-1].Ident.Name, Span: source.Ident.Span}
		}
		imp := &Import{Kind: ImportSingle, Source: source.Ident, Target: ident, Nested: nested, Id: id, DefId: def, Span: useTreeSpan(tree)}
		v.addImport(modulePath, imp, item, rootSpan, item.ID, vis)
	case syntax.UseTreeGlob:
		if !hasAttr(item.Attrs, "prelude_import") {
			imp := &Import{Kind: ImportGlob, Id: id, DefId: def, Span: useTreeSpan(tree)}
			v.addImport(prefix, imp, item, rootSpan, item.ID, vis)
			return
		}
		pr := r.ResolvePath(prefix, 0, false, &v.ps, ResolveOpts{})
		if pr.Kind == PathModule && pr.Module.Kind == MURModule {
			r.Prelude = pr.Module.Module
		} else {
			r.errorf(useTreeSpan(tree), "cannot resolve a prelude import")
		}
	case syntax.UseTreeNested:
		for i := range tree.Nested {
			n := &tree.Nested[i]
			nd := v.createDef(n.ID, "", middle.DefData{Kind: base.DefUse, Span: useTreeSpan(tree), Node: &n.Tree})
			v.buildReducedGraphForUseTree(item, &n.Tree, n.ID, prefix, true, false, vis, rootSpan, nd)
		}
		if len(tree.Nested) == 0 && len(prefix) > 0 && (len(prefix) > 1 || prefix[0].Ident.Name != syntax.KwPathRoot) {
			sp := prefix[len(prefix)-1].Ident.Span
			synth := &syntax.UseTree{
				Prefix: syntax.PathFromIdent(base.Ident{Name: syntax.KwSelfLower, Span: sp}),
				Kind:   syntax.UseTreeSimple,
				Rename: base.Ident{Name: syntax.KwUnderscore, Span: sp},
			}
			stemVis := ty.VisRestricted(v.ps.Module.NearestParentMod())
			v.buildReducedGraphForUseTree(item, synth, id, prefix, true, true, stemVis, rootSpan, def)
		}
	}
}

// useTreeSpan returns the span of a use tree (rustc UseTree::span).
func useTreeSpan(t *syntax.UseTree) base.Span {
	switch t.Kind {
	case syntax.UseTreeNested:
		return t.Prefix.Span.To(t.NestedSpan)
	case syntax.UseTreeGlob:
		return t.Prefix.Span.To(t.GlobSpan)
	}
	if t.Rename.Name != "" {
		return t.Prefix.Span.To(t.Rename.Span)
	}
	return t.Prefix.Span
}

// ---- extern crate ----

func (v *defCollector) buildReducedGraphForExternCrate(k *syntax.ItemExternCrate, it *syntax.Item, def base.DefId, vis ty.Visibility) {
	r := v.r
	ps := v.ps
	parent := ps.Module
	expn := ps.Expansion
	var module *Module
	switch {
	case k.OrigName == "" && k.Ident.Name == syntax.KwSelfLower:
		r.errorf(it.Span, "`extern crate self;` requires renaming")
		return
	case k.OrigName == syntax.KwSelfLower:
		module = r.GraphRoot
	default:
		name := k.Ident.Name
		if k.OrigName != "" {
			name = k.OrigName
		}
		cnum, ok := r.externCrateNum(name)
		if !ok {
			r.errorf(it.Span, "can't find crate for `%s`", name)
		} else {
			r.externCrateMap.set(def.Index, crateEntry{cnum, true})
			r.loadCrate(cnum)
			module = r.ExpectModule(middle.CrateRoot(cnum))
		}
	}
	decl := r.dummyDecl
	imp := &Import{Kind: ImportExternCrate, ExternSource: k.OrigName, Target: k.Ident, Id: it.ID, DefId: def, RootId: it.ID,
		ParentScope: ps, Span: it.Span, RootSpan: it.Span, UseSpan: it.Span, Vis: vis}
	if module != nil {
		v.processMacroUseImports(it, module)
		mr, _ := module.Res()
		decl = r.newPubDefDecl(mr, it.Span, expn)
		imp.ImportedModule, imp.HasImportedModule = murModule(module), true
	}
	importDecl := r.newImportDecl(decl, imp)
	ident := k.Ident.Macros20Key()
	if ident.Name != syntax.KwUnderscore && parent == r.GraphRoot {
		e := r.externPrelude[ident]
		if e == nil {
			e = &ExternPreludeEntry{}
			r.externPrelude[ident] = e
			r.externPreludeOrder = append(r.externPreludeOrder, ident)
			e.ItemIntroduced = true
		} else {
			e.ItemIntroduced = k.OrigName != ""
		}
		if e.ItemDecl == nil {
			e.ItemDecl, e.ItemSpan = importDecl, k.Ident.Span
		}
	}
	r.plantDecl(ident, k.Ident.Span, base.TypeNS, importDecl)
}

// externCrateNum finds the dependency named name among the crate's
// externs (explicit `--extern` flags and implicit sysroot entries).
func (r *Resolver) externCrateNum(name string) (base.CrateNum, bool) {
	for _, e := range r.Crate.Externs {
		if e.Name == name {
			return e.Crate, true
		}
	}
	return 0, false
}

// processMacroUseImports handles `#[macro_use]` / `#[macro_use(a, b)]` on
// an `extern crate` item.
func (v *defCollector) processMacroUseImports(it *syntax.Item, module *Module) {
	r := v.r
	attr := findAttr(it.Attrs, "macro_use")
	if attr == nil {
		return
	}
	allowShadowing := v.ps.Expansion == base.RootExpn
	newImport := func(sp base.Span, warnPrivate bool) *Import {
		return &Import{Kind: ImportMacroUse, WarnPrivate: warnPrivate, RootId: it.ID, ParentScope: v.ps,
			ImportedModule: murModule(module), HasImportedModule: true, Span: sp, RootSpan: sp, UseSpan: it.Span,
			Vis: ty.VisRestricted(middle.CrateRoot(r.Krate))}
	}
	list, isList := attr.MetaItemList()
	if !isList {
		imp := newImport(attr.Span, false)
		module.ForEachChild(func(key BindingKey, _ base.Span, d *Decl) {
			if key.Ns != base.MacroNS {
				return
			}
			use := imp
			if !r.isAccessibleFrom(d.Vis(), v.ps.Module) {
				if _, ok := r.macroUsePrelude[key.Ident.Name]; ok {
					return
				}
				use = newImport(attr.Span, true)
			}
			r.addMacroUseDecl(key.Ident.Name, r.newImportDecl(d, use), attr.Span, allowShadowing)
		})
		return
	}
	for _, mi := range list {
		ident, ok := mi.Ident()
		if !ok {
			continue
		}
		d, _ := r.ResolveIdentInModule(murModule(module), ident, base.MacroNS, &v.ps, ResolveOpts{})
		if d == nil {
			r.errorf(ident.Span, "imported macro not found")
			continue
		}
		r.addMacroUseDecl(ident.Name, r.newImportDecl(d, newImport(ident.Span, false)), ident.Span, allowShadowing)
	}
}

func (r *Resolver) addMacroUseDecl(name string, d *Decl, sp base.Span, allowShadowing bool) {
	if _, ok := r.macroUsePrelude[name]; ok {
		if !allowShadowing {
			r.errorf(sp, "`%s` is already in scope", name)
		}
	} else {
		r.macroUsePreludeOrder = append(r.macroUsePreludeOrder, name)
	}
	r.macroUsePrelude[name] = d
}

// containsMacroUse reports whether attrs contain `#[macro_use]` (or the
// deprecated `#[macro_escape]`).
func (v *defCollector) containsMacroUse(attrs []*syntax.Attribute) bool {
	for _, a := range attrs {
		if a.HasName("macro_escape") || a.HasName("macro_use") {
			return true
		}
	}
	return false
}

// ---- foreign items, assoc items, fields, variants ----

func (v *defCollector) brgForeignItem(fi *syntax.ForeignItem, ident base.Ident, def base.DefId) {
	ns := base.ValueNS
	if _, ok := fi.Kind.(*syntax.TyAlias); ok {
		ns = base.TypeNS
	}
	vis := v.resolveVisibility(&fi.Vis)
	v.r.defineLocal(v.ps.Module, ident, ns, v.r.defRes(def), vis, fi.Span, v.ps.Expansion)
	v.r.setVis(def, vis)
}

func (v *defCollector) brgVisitAssocItem(it *syntax.AssocItem, ctxt syntax.AssocCtxt, ident base.Ident, ns base.Namespace, def base.DefId) {
	r := v.r
	vis := v.resolveVisibility(&it.Vis)
	if !(ctxt == syntax.AssocTraitImpl && it.Vis.Kind == syntax.VisInherited) {
		r.setVis(def, vis)
	}
	if ctxt == syntax.AssocTrait {
		r.defineLocal(v.ps.Module, ident, ns, r.defRes(def), vis, it.Span, v.ps.Expansion)
	} else if d, isDeleg := it.Kind.(*syntax.Delegation); !(isDeleg && d.Source.Kind == syntax.DelegationGlob) && ident.Name != syntax.KwUnderscore {
		impl := r.tcx.Parent(def)
		keys := r.implBindingKeys[impl.Index]
		if keys == nil {
			keys = map[BindingKey]struct{}{}
			r.implBindingKeys[impl.Index] = keys
		}
		keys[BindingKey{Ident: ident.Macros20Key(), Ns: ns}] = struct{}{}
	}
	syntax.WalkAssocItem(v, it, ctxt)
}

func (v *defCollector) brgVisitAssocItemMacCall(it *syntax.AssocItem, ctxt syntax.AssocCtxt) {
	if ctxt == syntax.AssocTrait {
		v.brgVisitInvocInModule(it.ID)
		return
	}
	expn := placeholderExpn(it.ID)
	if !v.r.globDelegationInvocIds[expn] {
		impl := v.r.invocationParents[expn].ParentDef
		set := v.r.implUnexpandedInvocations[impl.Index]
		if set == nil {
			set = map[base.ExpnId]struct{}{}
			v.r.implUnexpandedInvocations[impl.Index] = set
		}
		set[expn] = struct{}{}
	}
	v.brgVisitInvoc(it.ID)
}

func (v *defCollector) brgVisitFieldDef(f *syntax.FieldDef, def base.DefId) {
	vis := v.resolveVisibility(&f.Vis)
	v.r.setVis(def, vis)
	syntax.WalkFieldDef(v, f)
}

func (v *defCollector) brgVisitVariant(vr *syntax.Variant, def base.DefId) {
	r := v.r
	parent := v.ps.Module
	expn := v.ps.Expansion
	vis := v.resolveVisibility(&vr.Vis)
	r.defineLocal(parent, vr.Ident, base.TypeNS, r.defRes(def), vis, vr.Span, expn)
	r.setVis(def, vis)
	ctorVis := vis
	if vis.Public && hasAttr(vr.Attrs, "non_exhaustive") {
		ctorVis = ty.VisRestricted(middle.CrateRoot(r.Krate))
	}
	if vr.Data.Kind != syntax.VariantStruct {
		ctor := v.createDef(vr.Data.CtorID, "", middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfVariant, CtorKind: ctorKindOf(&vr.Data), Span: vr.Span, Node: &vr.Data})
		r.defineLocal(parent, vr.Ident, base.ValueNS, r.defRes(ctor), ctorVis, vr.Span, expn)
		r.setVis(ctor, ctorVis)
	}
	r.insertFieldIdents(def, vr.Data.Fields)
	syntax.WalkVariant(v, vr)
}

func (r *Resolver) placeholderFieldIndex(expn base.ExpnId) int {
	i, ok := r.placeholderFieldIndices[expn]
	if !ok {
		base.Bugf("resolve: no field index for placeholder %v", expn)
	}
	return i
}

func (r *Resolver) setPlaceholderFieldIndex(expn base.ExpnId, i int) {
	r.placeholderFieldIndices[expn] = i
}

// ---- macros ----

// procMacroStub recognizes a proc-macro function of a proc-macro crate.
func procMacroStub(it *syntax.Item, fnIdent base.Ident) (base.MacroKind, base.Ident, base.Span, bool) {
	if hasAttr(it.Attrs, "proc_macro") {
		return base.MacroBang, fnIdent, it.Span, true
	}
	if hasAttr(it.Attrs, "proc_macro_attribute") {
		return base.MacroAttr, fnIdent, it.Span, true
	}
	if a := findAttr(it.Attrs, "proc_macro_derive"); a != nil {
		if list, ok := a.MetaItemList(); ok && len(list) > 0 {
			if id, ok := list[0].Ident(); ok {
				return base.MacroDerive, id, id.Span, true
			}
		}
	}
	return 0, base.Ident{}, base.Span{}, false
}

// defineMacro plants a macro definition (a `macro_rules!`/`macro` item or a
// proc-macro function) and returns the macro_rules scope after it (rustc
// define_macro).
func (v *defCollector) defineMacro(it *syntax.Item, def base.DefId) *MacroRulesScopeRef {
	r := v.r
	ps := v.ps
	expn := ps.Expansion
	var res hir.Res
	var ident base.Ident
	var sp base.Span
	macroRules := false
	switch k := it.Kind.(type) {
	case *syntax.ItemMacroDef:
		res, ident, sp, macroRules = r.defRes(def), k.Ident, it.Span, k.Def.MacroRules
	case *syntax.Fn:
		kind, id, s, ok := procMacroStub(it, k.Ident)
		if !ok {
			return ps.MacroRules
		}
		res = hir.DefRes(hir.MacroDefKind(hir.MacroKindsOf(kind)), def)
		ident, sp = id, s
		r.localMacroMap.set(def.Index, r.dummyExt(kind))
		r.procMacroStubs[def.Index] = true
	default:
		base.Bugf("resolve: defineMacro on %T", k)
	}
	r.localMacroDefScopes.set(def.Index, ps.Module)
	if macroRules {
		key := ident.Macros20Key()
		isExport := hasAttr(it.Attrs, "macro_export")
		vis := ty.VisRestricted(middle.CrateRoot(r.Krate))
		if isExport {
			vis = ty.VisPublic
		}
		decl := r.newDefDecl(res, vis, sp, expn, ps.Module)
		if isExport {
			imp := &Import{Kind: ImportMacroExport, RootId: it.ID, ParentScope: ps, Span: sp, RootSpan: sp, UseSpan: sp, Vis: vis}
			imp.ParentScope.Module = r.GraphRoot
			r.plantDecl(key, ident.Span, base.MacroNS, r.newImportDecl(decl, imp))
		}
		r.setVis(def, vis)
		scope := &MacroRulesScopeRef{Scope: MacroRulesScope{Kind: MRSDef, Def: &MacroRulesDecl{
			Parent: ps.MacroRules, Decl: decl, Ident: key, OrigIdentSpan: ident.Span}}}
		r.macroRulesScopes.set(def.Index, scope)
		return scope
	}
	var vis ty.Visibility
	if _, isFn := it.Kind.(*syntax.Fn); isFn {
		var ok bool
		if vis, ok = r.tryResolveVisibility(&v.ps, &it.Vis); !ok {
			vis = ty.VisPublic
		}
	} else {
		vis = v.resolveVisibility(&it.Vis)
	}
	r.defineLocal(ps.Module, ident, base.MacroNS, res, vis, sp, expn)
	r.setVis(def, vis)
	return ps.MacroRules
}
