package resolve

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_resolve/src/imports.rs: declarations planting, glob
// propagation and the import resolution fixpoint. Diagnostics, lints and
// the consistency checks of finalization are dropped; finalize_imports is
// reduced to recording what later stages need (import_res).

// newDefDecl allocates a definition declaration.
func (r *Resolver) newDefDecl(res hir.Res, vis ty.Visibility, sp base.Span, expn base.ExpnId, parent *Module) *Decl {
	return &Decl{Kind: DeclDef, res: res, InitialVis: vis, Span: sp, Expansion: expn, ParentModule: parent}
}

// newPubDefDecl allocates a public declaration without parent module.
func (r *Resolver) newPubDefDecl(res hir.Res, sp base.Span, expn base.ExpnId) *Decl {
	return r.newDefDecl(res, ty.VisPublic, sp, expn, nil)
}

// importDeclVis returns the visibility of an import declaration of d
// through imp (rustc import_decl_vis_ext).
func (r *Resolver) importDeclVis(d *Decl, imp *Import, min bool) ty.Visibility {
	declVis := d.Vis()
	if min {
		declVis = d.MinVis()
	}
	ord := r.visCmp(declVis, imp.Vis)
	nearest := imp.ParentScope.Module.NearestParentMod()
	if ord == -1 && r.visAccessibleFromMod(declVis, nearest) && !pubUseOfPrivateExternCrateHack(imp, d) {
		return declVis
	}
	return imp.Vis
}

// pubUseOfPrivateExternCrateHack reports `pub use foo as bar;` where foo
// is a private `extern crate foo;` (accepted for compatibility).
func pubUseOfPrivateExternCrateHack(imp *Import, d *Decl) bool {
	return imp.Kind == ImportSingle && d.Kind == DeclImport && d.Import.Kind == ImportExternCrate && imp.Vis.Public
}

// newImportDecl creates the declaration imp makes for d (rustc
// new_import_decl).
func (r *Resolver) newImportDecl(d *Decl, imp *Import) *Decl {
	vis := r.importDeclVis(d, imp, false)
	if imp.Kind == ImportGlob && (vis == imp.Vis || !imp.HasMaxVis || r.visGreaterThan(vis, imp.MaxVis)) {
		imp.MaxVis, imp.HasMaxVis = vis, true
	}
	return &Decl{
		Kind:         DeclImport,
		SourceDecl:   d,
		Import:       imp,
		Span:         imp.Span,
		InitialVis:   vis,
		Expansion:    imp.ParentScope.Expansion,
		ParentModule: imp.ParentScope.Module,
	}
}

// removeSameImport strips identical import layers from two declarations.
func removeSameImport(d1, d2 *Decl) (*Decl, *Decl) {
	for d1.Kind == DeclImport && d2.Kind == DeclImport && d1.Import == d2.Import {
		d1, d2 = d1.SourceDecl, d2.SourceDecl
	}
	return d1, d2
}

// selectGlobDecl decides which of two glob declarations of one name to
// keep (rustc select_glob_decl).
func (r *Resolver) selectGlobDecl(old, d *Decl) *Decl {
	oldDeep, deep := removeSameImport(old, d)
	_ = oldDeep
	switch {
	case deep != d:
		if old.Ambiguity != nil && d.Ambiguity == nil {
			d.Ambiguity, d.AmbiguityWarning = old.Ambiguity, true
		}
		return d
	case d.Res() != old.Res():
		old.Ambiguity, old.AmbiguityWarning = d, false
		return old
	}
	if oldVis, vis := old.Vis(), d.Vis(); oldVis != vis {
		if r.visGreaterThan(vis, oldVis) {
			old.AmbiguityVisMax = d
		} else if oldMin := old.MinVis(); oldMin != vis && r.visGreaterThan(oldMin, vis) {
			old.AmbiguityVisMin = d
		}
		return old
	}
	if d.IsAmbiguityRecursive() && !old.IsAmbiguityRecursive() {
		old.Ambiguity, old.AmbiguityWarning = d, true
	}
	return old
}

// bindingKey builds the key under which ident is planted in m,
// disambiguating `_`.
func (r *Resolver) bindingKey(m *Module, ident base.IdentKey, ns base.Namespace) BindingKey {
	k := BindingKey{Ident: ident, Ns: ns}
	if ident.Name == syntax.KwUnderscore {
		m.underscoreDisambiguator++
		k.Disambiguator = m.underscoreDisambiguator
	}
	return k
}

// tryPlantDecl puts d into its parent module under ident; it returns the
// existing non-glob declaration on a collision (rustc
// try_plant_decl_into_local_module).
func (r *Resolver) tryPlantDecl(ident base.IdentKey, origSpan base.Span, ns base.Namespace, d *Decl) *Decl {
	m := d.ParentModule
	res := d.Res()
	key := r.bindingKey(m, ident, ns)
	var conflict *Decl
	r.updateLocalResolution(m, key, origSpan, func(nr *NameResolution) {
		if res.Kind == hir.ResErr {
			if old := nr.BestDecl(); old != nil && old.Res().Kind != hir.ResErr {
				return
			}
		}
		if d.IsGlobImport() {
			if nr.GlobDecl != nil {
				nr.GlobDecl = r.selectGlobDecl(nr.GlobDecl, d)
			} else {
				nr.GlobDecl = d
			}
			return
		}
		if nr.NonGlobDecl != nil {
			conflict = nr.NonGlobDecl
			return
		}
		nr.NonGlobDecl = d
	})
	return conflict
}

// plantDecl is tryPlantDecl for declarations that cannot collide in valid
// programs.
func (r *Resolver) plantDecl(ident base.IdentKey, origSpan base.Span, ns base.Namespace, d *Decl) {
	if old := r.tryPlantDecl(ident, origSpan, ns, d); old != nil {
		r.reportConflict(ident, ns, old, d)
	}
}

// reportConflict reports a duplicate definition.
func (r *Resolver) reportConflict(ident base.IdentKey, ns base.Namespace, old, d *Decl) {
	r.errorf(d.Span, "the name `%s` is defined multiple times in the %s namespace", ident.Name, ns)
}

// defineLocal creates a definition declaration and plants it in parent.
func (r *Resolver) defineLocal(parent *Module, ident base.Ident, ns base.Namespace, res hir.Res, vis ty.Visibility, sp base.Span, expn base.ExpnId) {
	d := r.newDefDecl(res, vis, sp, expn, parent)
	r.plantDecl(ident.Macros20Key(), ident.Span, ns, d)
}

// updateLocalResolution applies f to the resolution of key in m and, if
// the determined declaration changed, propagates it to m's glob importers
// (rustc update_local_resolution).
func (r *Resolver) updateLocalResolution(m *Module, key BindingKey, origSpan base.Span, f func(nr *NameResolution)) {
	nr := m.resolutions.getOrCreate(key, origSpan)
	oldDecl := nr.DeterminedDecl()
	var oldVis ty.Visibility
	if oldDecl != nil {
		oldVis = oldDecl.Vis()
	}
	f(nr)
	d := nr.DeterminedDecl()
	if d == nil || (d == oldDecl && d.Vis() == oldVis) {
		return
	}
	if m.importingGlobs {
		return
	}
	m.importingGlobs = true
	defer func() { m.importingGlobs = false }()
	for _, imp := range m.globImporters {
		ident := key.Ident
		var scope *Module
		expn, hasScope, ok := ident.Ctxt.ReverseGlobAdjust(m.Expansion, imp.Span)
		if !ok {
			continue
		}
		if hasScope {
			scope = r.ExpnDefScope(expn)
		} else {
			scope = imp.ParentScope.Module
		}
		if r.isAccessibleFrom(d.Vis(), scope) {
			id := r.newImportDecl(d, imp)
			if r.tryPlantDecl(ident, origSpan, key.Ns, id) != nil {
				base.Bugf("resolve: planting a glob cannot fail")
			}
		}
	}
}

// importDummyBinding defines Res::Err for a failed single import so later
// stages do not stumble.
func (r *Resolver) importDummyBinding(imp *Import, indeterminate bool) {
	if imp.Kind != ImportSingle {
		return
	}
	if !indeterminate {
		for _, pd := range imp.Decls {
			if pd.Decl != nil {
				return
			}
		}
	}
	dd := r.newImportDecl(r.dummyDecl, imp)
	ident := imp.Target.Macros20Key()
	for ns := base.TypeNS; ns <= base.MacroNS; ns++ {
		r.tryPlantDecl(ident, imp.Target.Span, ns, dd)
		if imp.Target.Name != syntax.KwUnderscore {
			r.updateLocalResolution(imp.ParentScope.Module, BindingKey{Ident: ident, Ns: ns}, imp.Target.Span, func(nr *NameResolution) {
				nr.removeSingleImport(imp)
			})
		}
	}
}

// importResolution is the result of resolving one import in one round.
type importResolution struct {
	ok     bool
	module ModuleOrUniformRoot
	single [3]PendingDecl
	glob   []globBinding
}

type globBinding struct {
	decl     *Decl
	key      BindingKey
	origSpan base.Span
}

// ResolveImports runs the import fixpoint as far as it goes (rustc
// resolve_imports): rounds over the indeterminate imports, committing each
// round's results together, until no progress is made.
func (r *Resolver) ResolveImports() {
	prev := int(^uint(0) >> 1)
	count := len(r.indeterminateImports) * 3
	for count < prev {
		prev = count
		count = 0
		imps := r.indeterminateImports
		r.indeterminateImports = nil
		results := make([]importResolution, len(imps))
		counts := make([]int, len(imps))
		for i, imp := range imps {
			results[i], counts[i] = r.resolveImport(imp)
		}
		r.writeImportResolutions(imps, results)
		for i, imp := range imps {
			if counts[i] > 0 {
				count += counts[i]
				r.indeterminateImports = append(r.indeterminateImports, imp)
			} else {
				r.determinedImports = append(r.determinedImports, imp)
			}
		}
	}
}

// resolveImport attempts to resolve imp, returning its resolution and the
// number of namespaces still indeterminate (rustc resolve_import).
func (r *Resolver) resolveImport(imp *Import) (importResolution, int) {
	module := imp.ImportedModule
	if !imp.HasImportedModule {
		pr := r.ResolvePath(imp.ModulePath, 0, false, &imp.ParentScope, ResolveOpts{IgnoreImport: imp})
		switch pr.Kind {
		case PathModule:
			module = pr.Module
		case PathIndeterminate:
			return importResolution{}, 3
		default:
			return importResolution{}, 0
		}
	}
	if imp.Kind == ImportGlob {
		return importResolution{ok: true, module: module, glob: r.resolveGlobImport(imp, module)}, 0
	}
	res := importResolution{ok: true, module: module}
	n := 0
	for ns := base.TypeNS; ns <= base.MacroNS; ns++ {
		if imp.Decls[ns].Ready {
			res.single[ns] = imp.Decls[ns]
			continue
		}
		d, det := r.ResolveIdentInModule(module, imp.Source, ns, &imp.ParentScope, ResolveOpts{IgnoreImport: imp})
		switch {
		case d != nil:
			res.single[ns] = PendingDecl{Ready: true, Decl: d}
		case det == Determined:
			res.single[ns] = PendingDecl{Ready: true}
		default:
			n++
		}
	}
	return res, n
}

// resolveGlobImport collects the declarations a glob import imports now.
func (r *Resolver) resolveGlobImport(imp *Import, module ModuleOrUniformRoot) []globBinding {
	if module.Kind != MURModule || module.Module == imp.ParentScope.Module {
		return nil
	}
	m := module.Module
	foreign := m.Krate != r.Krate
	var out []globBinding
	t := m.table()
	for i, key := range t.keys {
		nr := t.vals[i]
		var d *Decl
		if foreign {
			d = nr.BestDecl()
			if d == nil || d.Res().Kind == hir.ResErr {
				continue
			}
		} else {
			d = nr.DeterminedDecl()
			if d == nil {
				continue
			}
		}
		k := key
		expn, hasScope, ok := k.Ident.Ctxt.ReverseGlobAdjust(m.Expansion, imp.Span)
		if !ok {
			continue
		}
		scope := imp.ParentScope.Module
		if hasScope {
			scope = r.ExpnDefScope(expn)
		}
		if r.isAccessibleFrom(d.Vis(), scope) {
			out = append(out, globBinding{d, k, nr.OrigIdentSpan})
		}
	}
	return out
}

// writeImportResolutions commits one round of import resolutions (rustc
// write_import_resolutions).
func (r *Resolver) writeImportResolutions(imps []*Import, results []importResolution) {
	for i, imp := range imps {
		res := &results[i]
		if !res.ok {
			continue
		}
		imp.ImportedModule, imp.HasImportedModule = res.module, true
		if imp.Kind == ImportGlob && res.module.Kind == MURModule && imp.ParentScope.Module != res.module.Module && res.module.Module.Krate == r.Krate && !r.sealed(res.module.Module) {
			res.module.Module.globImporters = append(res.module.Module.globImporters, imp)
		}
	}
	for i, imp := range imps {
		res := &results[i]
		if !res.ok {
			continue
		}
		switch imp.Kind {
		case ImportSingle:
			for ns := base.TypeNS; ns <= base.MacroNS; ns++ {
				pd := res.single[ns]
				if !pd.Ready || imp.Decls[ns].Ready {
					continue
				}
				if pd.Decl != nil {
					id := r.newImportDecl(pd.Decl, imp)
					r.plantDecl(imp.Target.Macros20Key(), imp.Target.Span, ns, id)
					imp.Decls[ns] = PendingDecl{Ready: true, Decl: id}
				} else {
					if imp.Target.Name != syntax.KwUnderscore {
						r.updateLocalResolution(imp.ParentScope.Module, BindingKey{Ident: imp.Target.Macros20Key(), Ns: ns}, imp.Target.Span,
							func(nr *NameResolution) { nr.removeSingleImport(imp) })
					}
					imp.Decls[ns] = PendingDecl{Ready: true}
				}
			}
		case ImportGlob:
			if res.module.Kind != MURModule {
				r.errorf(imp.Span, "cannot glob-import all possible crates")
				continue
			}
			for _, gb := range res.glob {
				id := r.newImportDecl(gb.decl, imp)
				if r.tryPlantDecl(gb.key.Ident, gb.origSpan, gb.key.Ns, id) != nil {
					base.Bugf("resolve: planting a glob cannot fail")
				}
			}
			mr, _ := res.module.Module.Res()
			r.globImportRes[imp.Id] = mr
		}
	}
}

// finalizeImports runs after expansion: it reports unresolved imports and
// records the per-namespace resolution of every single import (rustc
// finalize_imports reduced to its outputs).
func (r *Resolver) finalizeImports() {
	for _, m := range r.localModules {
		m.globs = nil
	}
	for _, imp := range r.determinedImports {
		r.finalizeImport(imp, false)
	}
	for _, imp := range r.indeterminateImports {
		r.finalizeImport(imp, true)
	}
	r.determinedImports, r.indeterminateImports = nil, nil
}

func (r *Resolver) finalizeImport(imp *Import, indeterminate bool) {
	if imp.Kind == ImportSingle {
		failedAll := true
		var ur UseRes
		for ns := base.TypeNS; ns <= base.MacroNS; ns++ {
			if d := imp.Decls[ns].Decl; d != nil {
				failedAll = false
				src := d.ImportSource()
				switch ns {
				case base.TypeNS:
					ur.TypeNS = src.Res()
				case base.ValueNS:
					ur.ValueNS = src.Res()
				default:
					ur.MacroNS = src.Res()
				}
			}
		}
		if failedAll {
			r.errorf(imp.Span, "unresolved import `%s`", importPathString(imp))
			r.importDummyBinding(imp, indeterminate)
			return
		}
		r.importRes[imp.Id] = ur
		return
	}
	if imp.Kind == ImportGlob && (!imp.HasImportedModule || indeterminate) {
		r.errorf(imp.Span, "unresolved import `%s`", importPathString(imp))
	}
}

func importPathString(imp *Import) string {
	s := ""
	for _, seg := range imp.ModulePath {
		if seg.Ident.Name == syntax.KwPathRoot {
			continue
		}
		s += seg.Ident.Name + "::"
	}
	switch imp.Kind {
	case ImportSingle:
		return s + imp.Source.Name
	case ImportGlob:
		return s + "*"
	}
	return s
}
