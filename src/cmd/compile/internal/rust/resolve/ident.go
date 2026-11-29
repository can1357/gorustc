package resolve

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/expand"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_resolve/src/ident.rs (early-resolution parts) and the
// module/visibility helpers of lib.rs and build_reduced_graph.rs.
//
// rustc's `Finalize` is dropped: the frontend only sees programs rustc
// accepts, so the ambiguity, privacy and consistency checks finalization
// performs never change a result. The only finalization-dependent change of
// behavior that valid programs observe, the proc-macro-derive resolution
// fallback of late resolution, is selected by [ResolveOpts.Late].

// ResolveOpts are the optional inputs of the resolution entry points.
type ResolveOpts struct {
	// IgnoreDecl is a declaration to skip (an import's own declaration
	// while re-resolving it).
	IgnoreDecl *Decl
	// IgnoreImport is an import whose pending state must not block the
	// resolution (the import being resolved).
	IgnoreImport *Import
	// Late enables late-resolution behavior: the deprecated fallback from
	// a module produced by a proc-macro derive to its parent.
	Late bool
	// RecordSegment, when set, is called with the resolution of path
	// segments where rustc's resolve_path_with_ribs calls
	// record_segment_res (segments with a NodeId only).
	RecordSegment func(id syntax.NodeId, res hir.Res)
}

func (o *ResolveOpts) record(seg *Segment, res hir.Res) {
	if o.RecordSegment != nil && seg.Id != syntax.DummyNodeId {
		o.RecordSegment(seg.Id, res)
	}
}

// ---- modules ----

// GetModule returns the module of a module-like definition (module, crate
// root, enum or trait) of any crate, or nil.
func (r *Resolver) GetModule(def base.DefId) *Module {
	if def.Krate == r.Krate {
		return r.moduleMap.get(def.Index)
	}
	return r.externModule(def)
}

// ExpectModule is GetModule for definitions known to be modules.
func (r *Resolver) ExpectModule(def base.DefId) *Module {
	m := r.GetModule(def)
	if m == nil {
		base.Bugf("resolve: %v is not a module", def)
	}
	return m
}

// getNearestNonBlockModule walks up the definition tree from def to the
// first module-like definition.
func (r *Resolver) getNearestNonBlockModule(def base.DefId) *Module {
	for {
		if m := r.GetModule(def); m != nil {
			return m
		}
		def = r.tcx.Parent(def)
	}
}

// moduleParent returns the parent of m as name resolution walks it: for
// modules of other crates block modules are skipped, as rustc's external
// modules have no block parents.
func (r *Resolver) moduleParent(m *Module) *Module {
	p := m.Parent
	if m.Krate != r.Krate {
		for p != nil && p.Kind == ModuleBlock {
			p = p.Parent
		}
	}
	return p
}

// ExpnDefScope returns the module an expansion's macro was defined in (or
// the AST pass's scope, or the crate root).
func (r *Resolver) ExpnDefScope(expn base.ExpnId) *Module {
	d := expn.ExpnData()
	if d.MacroDefId.IsValid() {
		return r.MacroDefScope(d.MacroDefId)
	}
	// Expansions of AST passes of other crates resolve in the local crate
	// root, as in rustc (expn_def_scope only knows local passes).
	if m, ok := r.astTransformScope(expn); ok {
		return m
	}
	return r.GraphRoot
}

// MacroDefScope returns the module a macro is defined in. Macros of other
// crates use the nearest non-block module, as rustc does for external
// macros.
func (r *Resolver) MacroDefScope(def base.DefId) *Module {
	if def.Krate == r.Krate {
		if m := r.localMacroDefScopes.get(def.Index); m != nil {
			return m
		}
		base.Bugf("resolve: no definition scope for macro %v", def)
	}
	return r.getNearestNonBlockModule(def)
}

// isDescendantOf reports whether def is ancestor or nested inside it.
func (r *Resolver) isDescendantOf(def, ancestor base.DefId) bool {
	if def.Krate != ancestor.Krate {
		return false
	}
	for def.Index != ancestor.Index {
		p := r.tcx.DefData(def).Parent
		if p == base.InvalidDefIndex {
			return false
		}
		def.Index = p
	}
	return true
}

// isAccessibleFrom reports whether vis allows access from module m.
func (r *Resolver) isAccessibleFrom(vis ty.Visibility, m *Module) bool {
	return vis.Public || r.isDescendantOf(m.NearestParentMod(), vis.Module)
}

// visAccessibleFromMod reports whether vis allows access from the module
// with DefId mod.
func (r *Resolver) visAccessibleFromMod(vis ty.Visibility, mod base.DefId) bool {
	return vis.Public || r.isDescendantOf(mod, vis.Module)
}

// visIsAtLeast reports whether a is at least as visible as b.
func (r *Resolver) visIsAtLeast(a, b ty.Visibility) bool {
	if b.Public {
		return a.Public
	}
	return r.visAccessibleFromMod(a, b.Module)
}

// visGreaterThan reports whether a is strictly more visible than b.
func (r *Resolver) visGreaterThan(a, b ty.Visibility) bool {
	return a != b && r.visIsAtLeast(a, b)
}

// visCmp compares visibilities: -1, 0, 1, or 2 when unordered.
func (r *Resolver) visCmp(a, b ty.Visibility) int {
	switch {
	case a == b:
		return 0
	case r.visIsAtLeast(a, b):
		return 1
	case r.visIsAtLeast(b, a):
		return -1
	}
	return 2
}

// resolution returns the resolution of key in m (nil if none).
func (r *Resolver) resolution(m *Module, key BindingKey) *NameResolution {
	return m.table().get(key)
}

// ResolveCrateRoot returns the crate root a path starting with ident
// (`$crate`, `crate`, `::` or a 2015 path) refers to.
func (r *Resolver) ResolveCrateRoot(ident base.Ident) *Module {
	mark, ok := base.CrateRootMark(ident)
	if !ok {
		return r.GraphRoot
	}
	m := r.ExpnDefScope(mark)
	krate := r.Krate
	if m.Kind == ModuleDef {
		krate = m.DefId.Krate
	}
	return r.ExpectModule(base.DefId{Krate: krate, Index: 0})
}

// resolveSelf finds the module `self` refers to from m for an identifier
// with macros-2.0 context *ctxt (rustc resolve_self).
func (r *Resolver) resolveSelf(ctxt *base.SyntaxCtxt, m *Module) *Module {
	m = r.ExpectModule(m.NearestParentMod())
	for m.Span.Ctxt.NormalizeToMacros20() != *ctxt {
		parent := r.moduleParent(m)
		if parent == nil {
			parent = r.ExpnDefScope(ctxt.RemoveMark())
		}
		m = r.ExpectModule(parent.NearestParentMod())
	}
	return m
}

func (r *Resolver) resolveSuperInModule(ident base.Ident, m *Module, ps *ParentScope) *Module {
	ctxt := ident.Span.Ctxt.NormalizeToMacros20()
	if m == nil {
		m = r.resolveSelf(&ctxt, ps.Module)
	}
	p := r.moduleParent(m)
	if p == nil {
		return nil
	}
	return r.resolveSelf(&ctxt, p)
}

// pathRootIsCrateRoot reports whether `::` refers to the crate root (2015
// identifier in a 2015 crate).
func (r *Resolver) pathRootIsCrateRoot(ident base.Ident) bool {
	return ident.Name == syntax.KwPathRoot && r.isRust2015(ident.Span) && r.Crate.Edition == base.Edition2015
}

// spanEdition returns the edition sp is interpreted under; root-context
// spans being resolved by r are code of r's crate.
func (r *Resolver) spanEdition(sp base.Span) base.Edition { return sp.Ctxt.Edition(r.Crate.Edition) }

func (r *Resolver) isRust2015(sp base.Span) bool { return r.spanEdition(sp) == base.Edition2015 }

// isPathSegmentKeyword reports whether name is `super`, `self`, `Self`,
// `crate`, `{{root}}` or `$crate`.
func isPathSegmentKeyword(name string) bool {
	switch name {
	case syntax.KwSuper, syntax.KwSelfLower, syntax.KwSelfUpper, syntax.KwCrate,
		syntax.KwPathRoot, syntax.KwDollarCrate:
		return true
	}
	return false
}

// ---- the scope visitor ----

// visitScopes visits the scopes of scopeSet starting at ps in priority
// order, calling visitor until it returns true (rustc visit_scopes). The
// visitor gets the scope, whether the implicit prelude is in use and the
// identifier context adjusted for the scope.
func (r *Resolver) visitScopes(scopeSet ScopeSet, ps *ParentScope, ctxt base.SyntaxCtxt, origSpan base.Span, late bool,
	visitor func(scope Scope, usePrelude bool, ctxt base.SyntaxCtxt) bool) bool {
	ns := scopeSet.Ns
	var macroKind base.MacroKind
	hasMacroKind := false
	switch scopeSet.Kind {
	case ScopeSetExternPrelude:
		ns = base.TypeNS
	case ScopeSetMacro:
		ns, macroKind, hasMacroKind = base.MacroNS, scopeSet.MacroKind, true
	}
	var module *Module
	switch scopeSet.Kind {
	case ScopeSetModule, ScopeSetModuleAndExternPrelude:
		module = scopeSet.Module
	default:
		module = ps.Module.NearestItemScope()
	}
	moduleOnly := scopeSet.Kind == ScopeSetModule
	moduleAndExternPrelude := scopeSet.Kind == ScopeSetModuleAndExternPrelude
	externPrelude := scopeSet.Kind == ScopeSetExternPrelude
	var scope Scope
	switch {
	case moduleOnly || moduleAndExternPrelude:
		scope = Scope{Kind: ScopeModuleNonGlobs, Module: module}
	case externPrelude:
		scope = Scope{Kind: ScopeExternPreludeItems}
	case ns == base.MacroNS:
		scope = Scope{Kind: ScopeDeriveHelpers, Expn: ps.Expansion}
	default:
		scope = Scope{Kind: ScopeModuleNonGlobs, Module: module}
	}
	usePrelude := !module.NoImplicitPrelude

	for {
		visit := true
		switch scope.Kind {
		case ScopeDeriveHelpers:
			visit = !(scope.Expn == ps.Expansion && hasMacroKind && macroKind == base.MacroDerive)
		case ScopeMacroRules:
			if !r.frozen {
				r.compressMacroRulesScope(scope.MacroRules)
			}
		case ScopeMacroUsePrelude:
			visit = usePrelude || r.isRust2015(origSpan)
		case ScopeExternPreludeItems, ScopeExternPreludeFlags:
			visit = usePrelude || moduleAndExternPrelude || externPrelude
		case ScopeStdLibPrelude:
			visit = usePrelude || ns == base.MacroNS
		}
		if visit && visitor(scope, usePrelude, ctxt) {
			return true
		}

		switch scope.Kind {
		case ScopeDeriveHelpers:
			if scope.Expn == base.RootExpn {
				scope = Scope{Kind: ScopeDeriveHelpersCompat}
				break
			}
			d := scope.Expn.ExpnData()
			if d.Kind.Tag == base.ExpnRoot || (d.Kind.Tag == base.ExpnMacro && (d.Kind.Macro == base.MacroBang || d.Kind.Macro == base.MacroDerive)) {
				scope = Scope{Kind: ScopeDeriveHelpersCompat}
			} else {
				scope = Scope{Kind: ScopeDeriveHelpers, Expn: d.Parent}
			}
		case ScopeDeriveHelpersCompat:
			scope = Scope{Kind: ScopeMacroRules, MacroRules: ps.MacroRules}
		case ScopeMacroRules:
			s := scope.MacroRules.Scope
			switch s.Kind {
			case MRSDef:
				scope = Scope{Kind: ScopeMacroRules, MacroRules: s.Def.Parent}
			case MRSInvocation:
				// An expanded invocation whose cell was not compressed
				// (frozen crates, body views): its output scope.
				if out, ok := r.outputMacroRulesScope(s.Invoc); ok {
					scope = Scope{Kind: ScopeMacroRules, MacroRules: out}
				} else {
					scope = Scope{Kind: ScopeMacroRules, MacroRules: r.invocParentScope(s.Invoc).MacroRules}
				}
			default:
				scope = Scope{Kind: ScopeModuleNonGlobs, Module: module}
			}
		case ScopeModuleNonGlobs:
			scope = Scope{Kind: ScopeModuleGlobs, Module: scope.Module, DeriveFallback: scope.DeriveFallback}
		case ScopeModuleGlobs:
			if moduleOnly {
				return false
			}
			if moduleAndExternPrelude {
				if ns != base.TypeNS {
					return false
				}
				ctxt.Adjust(base.RootExpn)
				scope = Scope{Kind: ScopeExternPreludeItems}
				break
			}
			usePrelude = !scope.Module.NoImplicitPrelude
			if parent, fallback, ok := r.hygienicLexicalParent(scope.Module, &ctxt, late); ok {
				scope = Scope{Kind: ScopeModuleNonGlobs, Module: parent, DeriveFallback: fallback || scope.DeriveFallback}
			} else {
				ctxt.Adjust(base.RootExpn)
				switch ns {
				case base.TypeNS:
					scope = Scope{Kind: ScopeExternPreludeItems}
				case base.ValueNS:
					scope = Scope{Kind: ScopeStdLibPrelude}
				default:
					scope = Scope{Kind: ScopeMacroUsePrelude}
				}
			}
		case ScopeMacroUsePrelude:
			scope = Scope{Kind: ScopeStdLibPrelude}
		case ScopeBuiltinAttrs:
			return false
		case ScopeExternPreludeItems:
			scope = Scope{Kind: ScopeExternPreludeFlags}
		case ScopeExternPreludeFlags:
			if moduleAndExternPrelude || externPrelude {
				return false
			}
			scope = Scope{Kind: ScopeToolAttributePrelude}
		case ScopeToolAttributePrelude:
			scope = Scope{Kind: ScopeStdLibPrelude}
		case ScopeStdLibPrelude:
			switch ns {
			case base.TypeNS:
				scope = Scope{Kind: ScopeBuiltinTypes}
			case base.ValueNS:
				return false
			default:
				scope = Scope{Kind: ScopeBuiltinAttrs}
			}
		case ScopeBuiltinTypes:
			return false
		}
	}
}

// compressMacroRulesScope replaces expanded invocation scopes in the cell
// by the scope their expansion produced.
func (r *Resolver) compressMacroRulesScope(cell *MacroRulesScopeRef) {
	s := cell.Scope
	for s.Kind == MRSInvocation {
		next, ok := r.outputMacroRulesScopes[s.Invoc]
		if !ok {
			break
		}
		s = next.Scope
		cell.Scope = s
	}
}

// hygienicLexicalParent returns the module lexical resolution continues in
// after module (rustc hygienic_lexical_parent); fallback reports the
// proc-macro derive fallback.
func (r *Resolver) hygienicLexicalParent(module *Module, ctxt *base.SyntaxCtxt, late bool) (*Module, bool, bool) {
	if !module.Expansion.OuterExpnIsDescendantOf(*ctxt) {
		expn := ctxt.RemoveMark()
		return r.ExpnDefScope(expn), false, true
	}
	if module.Kind == ModuleBlock {
		return module.Parent.NearestItemScope(), false, true
	}
	if late {
		parent := r.moduleParent(module)
		if parent != nil && module.Expansion != parent.Expansion && module.Expansion.IsDescendantOf(parent.Expansion) {
			if def := module.Expansion.ExpnData().MacroDefId; def.IsValid() {
				ext := r.GetMacroByDefId(def)
				if ext.BuiltinName == "" && ext.MacroKinds() == expand.MacroKindsDerive && parent.Expansion.OuterExpnIsDescendantOf(*ctxt) {
					return parent, true, true
				}
			}
		}
	}
	return nil, false, false
}

// subNamespaceMatch reports whether a candidate with macro kinds (hasC
// false: not a macro) satisfies a macro kind requirement (hasR false: no
// requirement): bang and attribute-like macros are separate
// sub-namespaces.
func subNamespaceMatch(candidate hir.MacroKinds, hasC bool, requirement base.MacroKind, hasR bool) bool {
	if !hasC || !hasR {
		return true
	}
	if requirement == base.MacroBang {
		return candidate&hir.MacroKindsBang != 0
	}
	return candidate&(hir.MacroKindsAttr|hir.MacroKindsDerive) != 0
}

// ---- resolution in scope sets ----

// ResolveIdentInScopeSet resolves ident in the scopes of scopeSet (rustc
// resolve_ident_in_scope_set).
func (r *Resolver) ResolveIdentInScopeSet(ident base.Ident, scopeSet ScopeSet, ps *ParentScope, opts ResolveOpts) (*Decl, Determinacy) {
	return r.resolveIdentInScopeSetInner(ident.Macros20Key(), ident.Span, scopeSet, ps, opts)
}

func (r *Resolver) resolveIdentInScopeSetInner(ident base.IdentKey, origSpan base.Span, scopeSet ScopeSet, ps *ParentScope, opts ResolveOpts) (*Decl, Determinacy) {
	d, det := r.resolveIdentInScopeSetImpl(ident, origSpan, scopeSet, ps, opts)
	r.noteGlobUse(ident.Name, d)
	return d, det
}

func (r *Resolver) resolveIdentInScopeSetImpl(ident base.IdentKey, origSpan base.Span, scopeSet ScopeSet, ps *ParentScope, opts ResolveOpts) (*Decl, Determinacy) {
	if isPathSegmentKeyword(ident.Name) {
		return nil, Determined
	}
	ns := scopeSet.Ns
	var macroKind base.MacroKind
	hasMacroKind := false
	switch scopeSet.Kind {
	case ScopeSetExternPrelude:
		ns = base.TypeNS
	case ScopeSetMacro:
		ns, macroKind, hasMacroKind = base.MacroNS, scopeSet.MacroKind, true
	}
	det := Determined
	var result *Decl
	resultDet := Determined
	broke := r.visitScopes(scopeSet, ps, ident.Ctxt, origSpan, opts.Late, func(scope Scope, usePrelude bool, ctxt base.SyntaxCtxt) bool {
		key := base.IdentKey{Name: ident.Name, Ctxt: ctxt}
		d, dt, stop := r.resolveIdentInScope(key, origSpan, ns, scope, usePrelude, scopeSet, ps, opts)
		if d == nil && stop {
			result, resultDet = nil, dt
			return true
		}
		if d != nil {
			kinds, isMacro := d.MacroKinds()
			if subNamespaceMatch(kinds, isMacro, macroKind, hasMacroKind) {
				// Without finalization the innermost result wins.
				result = d
				return true
			}
			return false
		}
		if dt == Undetermined {
			det = Undetermined
		}
		return false
	})
	if broke {
		return result, resultDet
	}
	return nil, det
}

// resolveIdentInScope resolves ident in one scope. stop reports rustc's
// ControlFlow::Break: the search must not continue into outer scopes.
func (r *Resolver) resolveIdentInScope(ident base.IdentKey, origSpan base.Span, ns base.Namespace, scope Scope, usePrelude bool,
	scopeSet ScopeSet, ps *ParentScope, opts ResolveOpts) (d *Decl, det Determinacy, stop bool) {
	switch scope.Kind {
	case ScopeDeriveHelpers:
		attrs := r.helperAttrsOf(scope.Expn)
		for i := len(attrs) - 1; i >= 0; i-- {
			if attrs[i].ident == ident {
				return attrs[i].decl, Determined, false
			}
		}
		return nil, Determined, false
	case ScopeDeriveHelpersCompat:
		det = Determined
		for i := range ps.Derives {
			derive := &ps.Derives[i]
			nps := *ps
			nps.Derives = nil
			ext, _, dt := r.resolveMacroOrDelegationPath(derive, base.MacroDerive, &nps, false, nil, opts.IgnoreImport)
			if dt == Undetermined {
				det = Undetermined
				continue
			}
			if ext != nil {
				for _, h := range ext.HelperAttrs {
					if h == ident.Name {
						return r.newPubDefDecl(hir.NonMacroAttrRes(hir.NonMacroAttrDeriveHelperCompat, ""), derive.Span, base.RootExpn), Determined, false
					}
				}
			}
		}
		return nil, det, false
	case ScopeMacroRules:
		s := scope.MacroRules.Scope
		switch {
		case s.Kind == MRSDef && s.Def.Ident == ident:
			return s.Def.Decl, Determined, false
		case s.Kind == MRSInvocation:
			return nil, Undetermined, false
		}
		return nil, Determined, false
	case ScopeModuleNonGlobs, ScopeModuleGlobs:
		adjusted := ps
		if scopeSet.Kind != ScopeSetModule && scopeSet.Kind != ScopeSetModuleAndExternPrelude {
			nps := *ps
			nps.Module = scope.Module
			adjusted = &nps
		}
		restricted := scopeSet.Kind != ScopeSetModule
		m := scope.Module
		if m.Krate != r.Krate {
			if scope.Kind == ScopeModuleGlobs {
				return nil, Determined, false
			}
			return r.resolveInExternModule(m, ident, ns, adjusted, opts)
		}
		if scope.Kind == ScopeModuleNonGlobs {
			return r.resolveInLocalModuleNonGlobs(m, ident, origSpan, ns, adjusted, opts)
		}
		return r.resolveInModuleGlobs(m, ident, origSpan, ns, adjusted, restricted, opts)
	case ScopeMacroUsePrelude:
		if d, ok := r.macroUsePrelude[ident.Name]; ok {
			return d, Determined, false
		}
		return nil, determined(!r.GraphRoot.HasUnexpandedInvocations()), false
	case ScopeBuiltinAttrs:
		if d, ok := r.builtinAttrDecls[ident.Name]; ok {
			return d, Determined, false
		}
		return nil, Determined, false
	case ScopeExternPreludeItems:
		if e, ok := r.externPrelude[ident]; ok && e.ItemDecl != nil {
			return e.ItemDecl, Determined, false
		}
		return nil, determined(!r.GraphRoot.HasUnexpandedInvocations()), false
	case ScopeExternPreludeFlags:
		if e, ok := r.externPrelude[ident]; ok && e.HasFlag && e.FlagDecl != nil {
			return r.flagDecl(e), Determined, false
		}
		return nil, Determined, false
	case ScopeToolAttributePrelude:
		if d, ok := r.registeredAttrToolDecls[ident]; ok {
			return d, Determined, false
		}
		return nil, Determined, false
	case ScopeStdLibPrelude:
		if r.Prelude != nil {
			d, _ := r.resolveIdentInScopeSetInner(ident, origSpan, ScopeSet{Kind: ScopeSetModule, Ns: ns, Module: r.Prelude}, ps,
				ResolveOpts{IgnoreDecl: opts.IgnoreDecl, IgnoreImport: opts.IgnoreImport})
			if d != nil && (usePrelude || r.isBuiltinMacro(d.Res())) {
				return d, Determined, false
			}
		}
		return nil, Determined, false
	case ScopeBuiltinTypes:
		if d, ok := r.builtinTypeDecls[ident.Name]; ok {
			return d, Determined, false
		}
		return nil, Determined, false
	}
	return nil, Determined, false
}

// resolveInExternModule looks ident up in a module of another (frozen)
// crate: one declaration per name, always determined.
func (r *Resolver) resolveInExternModule(m *Module, ident base.IdentKey, ns base.Namespace, ps *ParentScope, opts ResolveOpts) (*Decl, Determinacy, bool) {
	nr := m.table().get(BindingKey{Ident: ident, Ns: ns})
	if nr == nil {
		return nil, Determined, false
	}
	d := nr.BestDecl()
	if d == nil || d == opts.IgnoreDecl || d.Res().Kind == hir.ResErr {
		return nil, Determined, false
	}
	if r.isAccessibleFrom(d.Vis(), ps.Module) {
		return d, Determined, false
	}
	return nil, Determined, true
}

func (r *Resolver) resolveInLocalModuleNonGlobs(m *Module, ident base.IdentKey, origSpan base.Span, ns base.Namespace, ps *ParentScope, opts ResolveOpts) (*Decl, Determinacy, bool) {
	key := BindingKey{Ident: ident, Ns: ns}
	nr := r.resolution(m, key)
	var d *Decl
	if nr != nil && nr.NonGlobDecl != opts.IgnoreDecl {
		d = nr.NonGlobDecl
	}
	if d != nil {
		if r.isAccessibleFrom(d.Vis(), ps.Module) {
			return d, Determined, false
		}
		return nil, Determined, true
	}
	if r.sealed(m) {
		return nil, Determined, false
	}
	if nr != nil {
		if !r.enterCycle(m, key) {
			return nil, Determined, false
		}
		blocked := r.singleImportCanDefineName(nr, nil, ns, opts, ps)
		r.leaveCycle()
		if blocked {
			return nil, Undetermined, true
		}
	}
	if m.HasUnexpandedInvocations() {
		return nil, Undetermined, false
	}
	return nil, Determined, false
}

func (r *Resolver) resolveInModuleGlobs(m *Module, ident base.IdentKey, origSpan base.Span, ns base.Namespace, ps *ParentScope, restricted bool, opts ResolveOpts) (*Decl, Determinacy, bool) {
	key := BindingKey{Ident: ident, Ns: ns}
	nr := r.resolution(m, key)
	var d *Decl
	if nr != nil && nr.GlobDecl != opts.IgnoreDecl {
		d = nr.GlobDecl
	}
	if r.sealed(m) {
		if d != nil {
			if r.isAccessibleFrom(d.Vis(), ps.Module) {
				return d, Determined, false
			}
			return nil, Determined, true
		}
		return nil, Determined, false
	}
	if !r.enterCycle(m, key) {
		return nil, Determined, false
	}
	defer r.leaveCycle()
	if nr != nil && r.singleImportCanDefineName(nr, d, ns, opts, ps) {
		return nil, Undetermined, true
	}
	if d != nil {
		if r.declDetermined(d) || ns == base.MacroNS || restricted {
			if r.isAccessibleFrom(d.Vis(), ps.Module) {
				return d, Determined, false
			}
			return nil, Determined, true
		}
		return nil, Undetermined, true
	}
	if m.HasUnexpandedInvocations() {
		return nil, Undetermined, false
	}
	for _, glob := range m.globs {
		if glob == opts.IgnoreImport {
			continue
		}
		if !r.isAccessibleFrom(glob.Vis, ps.Module) {
			continue
		}
		if !glob.HasImportedModule {
			return nil, Undetermined, false
		}
		if glob.ImportedModule.Kind != MURModule {
			continue
		}
		gm := glob.ImportedModule.Module
		adjIdent := ident
		adjPS := ps
		scopeExpn, hasScope, ok := adjIdent.Ctxt.GlobAdjust(gm.Expansion, glob.Span)
		if !ok {
			continue
		}
		if hasScope {
			nps := *ps
			nps.Module = r.ExpnDefScope(scopeExpn)
			adjPS = &nps
		}
		res, dt := r.resolveIdentInScopeSetInner(adjIdent, origSpan, ScopeSet{Kind: ScopeSetModule, Ns: ns, Module: gm}, adjPS,
			ResolveOpts{IgnoreDecl: opts.IgnoreDecl, IgnoreImport: opts.IgnoreImport})
		if res == nil && dt == Determined {
			continue
		}
		if res != nil && !r.isAccessibleFrom(res.Vis(), glob.ParentScope.Module) {
			continue
		}
		return nil, Undetermined, false
	}
	return nil, Determined, false
}

// singleImportCanDefineName reports whether a pending single import may
// still define the name of nr (rustc single_import_can_define_name).
func (r *Resolver) singleImportCanDefineName(nr *NameResolution, binding *Decl, ns base.Namespace, opts ResolveOpts, ps *ParentScope) bool {
	for _, si := range nr.SingleImports {
		if d := nr.NonGlobDecl; d != nil && d.Kind == DeclImport && d.Import == si {
			continue
		}
		if si == opts.IgnoreImport {
			continue
		}
		if !r.isAccessibleFrom(si.Vis, ps.Module) {
			continue
		}
		if ig := opts.IgnoreDecl; ig != nil && ig.Kind == DeclImport && ig.Import == si {
			continue
		}
		if !si.HasImportedModule {
			return true
		}
		if !si.Source.Eq(si.Target) {
			all := true
			for i := range si.Decls {
				if si.Decls[i].Decl != nil {
					all = false
				}
			}
			if all {
				return true
			}
			if si.Decls[ns].Decl == nil && binding != nil {
				return true
			}
		}
		d, dt := r.ResolveIdentInModule(si.ImportedModule, si.Source, ns, &si.ParentScope, ResolveOpts{IgnoreDecl: opts.IgnoreDecl})
		if d == nil && dt == Determined {
			continue
		}
		if d != nil && !r.isAccessibleFrom(d.Vis(), si.ParentScope.Module) {
			continue
		}
		return true
	}
	return false
}

type cycleKey struct {
	m   *Module
	key BindingKey
}

// enterCycle pushes (m, key) on the active resolution stack; false means a
// cycle (rustc cycle_detection).
func (r *Resolver) enterCycle(m *Module, key BindingKey) bool {
	for _, k := range r.cycles {
		if k.m == m && k.key == key {
			return false
		}
	}
	r.cycles = append(r.cycles, cycleKey{m, key})
	return true
}

func (r *Resolver) leaveCycle() { r.cycles = r.cycles[:len(r.cycles)-1] }

// ---- resolution in modules ----

// ResolveIdentInModule resolves ident in namespace ns of module (rustc
// resolve_ident_in_module).
func (r *Resolver) ResolveIdentInModule(module ModuleOrUniformRoot, ident base.Ident, ns base.Namespace, ps *ParentScope, opts ResolveOpts) (*Decl, Determinacy) {
	d, det := r.resolveIdentInModuleImpl(module, ident, ns, ps, opts)
	r.noteGlobUse(ident.Name, d)
	return d, det
}

func (r *Resolver) resolveIdentInModuleImpl(module ModuleOrUniformRoot, ident base.Ident, ns base.Namespace, ps *ParentScope, opts ResolveOpts) (*Decl, Determinacy) {
	switch module.Kind {
	case MURModule:
		m := module.Module
		if ns == base.TypeNS {
			if ident.Name == syntax.KwSelfLower {
				return m.SelfDecl, Determined
			}
			if ident.Name == syntax.KwSuper {
				if sm := r.resolveSuperInModule(ident, m, ps); sm != nil {
					return sm.SelfDecl, Determined
				}
			}
		}
		key := ident.Macros20Key()
		adjusted := ps
		if def, ok := key.Ctxt.Adjust(m.Expansion); ok {
			nps := *ps
			nps.Module = r.ExpnDefScope(def)
			adjusted = &nps
		}
		return r.resolveIdentInScopeSetInner(key, ident.Span, ScopeSet{Kind: ScopeSetModule, Ns: ns, Module: m}, adjusted, opts)
	case MUROpenModule:
		if ns != base.TypeNS {
			return nil, Determined
		}
		if ident.Name == syntax.KwSelfLower {
			return r.newPubDefDecl(hir.OpenModRes(module.Name), ident.Span, base.RootExpn), Determined
		}
		k := base.IdentKey{Name: module.Name + "::" + ident.Name}
		if e, ok := r.externPrelude[k]; ok && e.HasFlag && e.FlagDecl != nil {
			return r.flagDecl(e), Determined
		}
		return nil, Determined
	case MURModuleAndExternPrelude:
		return r.ResolveIdentInScopeSet(ident, ScopeSet{Kind: ScopeSetModuleAndExternPrelude, Ns: ns, Module: module.Module}, ps, opts)
	case MURExternPrelude:
		if ns != base.TypeNS {
			return nil, Determined
		}
		key := ident.Macros20Key()
		key.Ctxt.Adjust(base.RootExpn)
		return r.resolveIdentInScopeSetInner(key, ident.Span, ScopeSet{Kind: ScopeSetExternPrelude}, ps, opts)
	case MURCurrentScope:
		if ns == base.TypeNS {
			if ident.Name == syntax.KwSelfLower {
				ctxt := ident.Span.Ctxt.NormalizeToMacros20()
				return r.resolveSelf(&ctxt, ps.Module).SelfDecl, Determined
			}
			if ident.Name == syntax.KwSuper {
				if sm := r.resolveSuperInModule(ident, nil, ps); sm != nil {
					return sm.SelfDecl, Determined
				}
			}
			if ident.Name == syntax.KwCrate || ident.Name == syntax.KwDollarCrate || r.pathRootIsCrateRoot(ident) {
				return r.ResolveCrateRoot(ident).SelfDecl, Determined
			}
		}
		return r.ResolveIdentInScopeSet(ident, ScopeSet{Kind: ScopeSetAll, Ns: ns}, ps, opts)
	}
	return nil, Determined
}

// ---- paths ----

// ResolvePath resolves a path in an early-resolution context (rustc
// resolve_path / maybe_resolve_path). optNs is the namespace of the last
// segment; hasNs false resolves a module path of an import.
func (r *Resolver) ResolvePath(path []Segment, optNs base.Namespace, hasNs bool, ps *ParentScope, opts ResolveOpts) PathResult {
	return r.ResolvePathWithLexical(path, optNs, hasNs, ps, opts, nil)
}

// LexicalResolver resolves the first segment of a path inside ribs; it is
// supplied by late resolution (rustc's ribs argument). It returns either a
// declaration, or a rib resolution (local variable, generic parameter),
// or nothing (determinate failure).
type LexicalResolver func(ident base.Ident, ns base.Namespace) (d *Decl, ribRes hir.Res, isRib bool, ok bool)

func failed(ident base.Ident, isLast bool, module ModuleOrUniformRoot, hasModule bool, msg string) PathResult {
	return PathResult{Kind: PathFailed, Segment: ident, IsErrorFromLastSegment: isLast, FailedModule: module, HasFailedModule: hasModule, Msg: msg}
}

// isTypeLikeRes reports whether res can be the base of an associated item
// path (rustc PathSource::Type.is_expected).
func isTypeLikeRes(res hir.Res) bool {
	switch res.Kind {
	case hir.ResPrimTy, hir.ResSelfTyParam, hir.ResSelfTyAlias:
		return true
	case hir.ResDef:
		switch res.Def.Tag {
		case base.DefStruct, base.DefUnion, base.DefEnum, base.DefTrait, base.DefTraitAlias, base.DefTyAlias,
			base.DefAssocTy, base.DefTyParam, base.DefOpaqueTy, base.DefForeignTy:
			return true
		}
	}
	return false
}

// ResolvePathWithLexical is rustc's resolve_path_with_ribs: lexical, when
// non-nil, resolves a first segment in the type or value namespace.
func (r *Resolver) ResolvePathWithLexical(path []Segment, optNs base.Namespace, hasNs bool, ps *ParentScope, opts ResolveOpts, lexical LexicalResolver) PathResult {
	var module ModuleOrUniformRoot
	hasModule := false
	allowSuper := true
	for idx := range path {
		ident := path[idx].Ident
		isLast := idx+1 == len(path)
		ns := base.TypeNS
		if isLast && hasNs {
			ns = optNs
		}
		name := ident.Name
		allowSuper = allowSuper && ns == base.TypeNS && (name == syntax.KwSelfLower || name == syntax.KwSuper)
		if ns == base.TypeNS {
			if allowSuper && name == syntax.KwSuper {
				var parent *Module
				if idx == 0 {
					parent = r.resolveSuperInModule(ident, nil, ps)
				} else if hasModule && module.Kind == MURModule {
					parent = r.resolveSuperInModule(ident, module.Module, ps)
				}
				if parent != nil {
					module, hasModule = murModule(parent), true
					continue
				}
				return failed(ident, false, module, hasModule, "too many leading `super` keywords")
			}
			if idx == 0 {
				if name == syntax.KwSelfLower {
					ctxt := ident.Span.Ctxt.NormalizeToMacros20()
					sm := r.resolveSelf(&ctxt, ps.Module)
					if res, ok := sm.Res(); ok {
						opts.record(&path[idx], res)
					}
					module, hasModule = murModule(sm), true
					continue
				}
				if name == syntax.KwPathRoot && !r.isRust2015(ident.Span) {
					module, hasModule = ModuleOrUniformRoot{Kind: MURExternPrelude}, true
					continue
				}
				if name == syntax.KwPathRoot && r.isRust2015(ident.Span) && r.Crate.Edition >= base.Edition2018 {
					module, hasModule = ModuleOrUniformRoot{Kind: MURModuleAndExternPrelude, Module: r.ResolveCrateRoot(ident)}, true
					continue
				}
				if name == syntax.KwPathRoot || name == syntax.KwCrate || name == syntax.KwDollarCrate {
					cr := r.ResolveCrateRoot(ident)
					if res, ok := cr.Res(); ok {
						opts.record(&path[idx], res)
					}
					module, hasModule = murModule(cr), true
					continue
				}
			}
		}
		allowTrailingSelf := isLast && name == syntax.KwSelfLower
		if isPathSegmentKeyword(name) && idx != 0 && !allowTrailingSelf {
			return failed(ident, false, module, hasModule, "`"+name+"` in paths can only be used in start position")
		}

		var d *Decl
		var det Determinacy
		switch {
		case hasModule:
			d, det = r.ResolveIdentInModule(module, ident, ns, ps, opts)
		case lexical != nil && hasNs && (optNs == base.TypeNS || optNs == base.ValueNS):
			ld, ribRes, isRib, ok := lexical(ident, ns)
			switch {
			case ok && isRib:
				opts.record(&path[idx], ribRes)
				return PathResult{Kind: PathNonModule, Res: hir.PartialResWithUnresolved(ribRes, len(path)-1)}
			case ok:
				d = ld
			default:
				det = Determined
			}
		default:
			d, det = r.ResolveIdentInScopeSet(ident, ScopeSet{Kind: ScopeSetAll, Ns: ns}, ps, opts)
		}
		if d != nil {
			res := d.Res()
			maybeAssoc := !(hasNs && optNs == base.MacroNS) && isTypeLikeRes(res)
			if res.Kind == hir.ResOpenMod {
				module, hasModule = ModuleOrUniformRoot{Kind: MUROpenModule, Name: res.NameStr()}, true
				opts.record(&path[idx], res)
			} else if def, ok := res.ModuleLikeDefId(); ok {
				module, hasModule = murModule(r.ExpectModule(def)), true
				opts.record(&path[idx], res)
			} else if res.Kind == hir.ResToolMod && !isLast && hasNs {
				return PathResult{Kind: PathNonModule, Res: hir.NewPartialRes(hir.NonMacroAttrRes(hir.NonMacroAttrTool, ""))}
			} else if res.Kind == hir.ResErr {
				return PathResult{Kind: PathNonModule, Res: hir.NewPartialRes(hir.ErrRes)}
			} else if hasNs && (isLast || maybeAssoc) {
				opts.record(&path[idx], res)
				return PathResult{Kind: PathNonModule, Res: hir.PartialResWithUnresolved(res, len(path)-idx-1)}
			} else {
				return failed(ident, isLast, module, hasModule, "`"+name+"` is not a module")
			}
			continue
		}
		if det == Undetermined {
			return PathResult{Kind: PathIndeterminate}
		}
		if hasModule && module.Kind == MURModule && hasNs && !module.Module.IsNormal() {
			mr, _ := module.Module.Res()
			return PathResult{Kind: PathNonModule, Res: hir.PartialResWithUnresolved(mr, len(path)-idx)}
		}
		return failed(ident, isLast, module, hasModule, "cannot find `"+name+"`")
	}
	if hasModule {
		return PathResult{Kind: PathModule, Module: module}
	}
	if len(path) == 0 {
		return PathResult{Kind: PathModule, Module: ModuleOrUniformRoot{Kind: MURCurrentScope}}
	}
	base.Bugf("resolve_path: non-empty path has no module")
	return PathResult{}
}

// ---- traits in scope ----

// TraitsInScope returns the traits in scope at ps for a method or
// associated item named assocName in namespace assocNs (hasAssoc false: no
// filtering), plus currentTrait when it may define the item (rustc
// traits_in_scope).
func (r *Resolver) TraitsInScope(currentTrait *Module, ps *ParentScope, sp base.Span, assocName string, assocNs base.Namespace, hasAssoc bool) []hir.TraitCandidate {
	var found []hir.TraitCandidate
	if currentTrait != nil && r.traitMayHaveItem(currentTrait, assocName, assocNs, hasAssoc) {
		found = append(found, hir.TraitCandidate{DefId: currentTrait.DefId})
	}
	ctxt := sp.Ctxt.NormalizeToMacros20()
	r.visitScopes(ScopeSet{Kind: ScopeSetAll, Ns: base.TypeNS}, ps, ctxt, sp, false, func(scope Scope, _ bool, _ base.SyntaxCtxt) bool {
		switch scope.Kind {
		case ScopeModuleNonGlobs:
			found = r.traitsInModule(scope.Module, assocName, assocNs, hasAssoc, found)
		case ScopeStdLibPrelude:
			if r.Prelude != nil {
				found = r.traitsInModule(r.Prelude, assocName, assocNs, hasAssoc, found)
			}
		}
		return false
	})
	return found
}

func (r *Resolver) traitsInModule(m *Module, assocName string, assocNs base.Namespace, hasAssoc bool, found []hir.TraitCandidate) []hir.TraitCandidate {
	for _, t := range r.ensureTraits(m) {
		if r.traitMayHaveItem(t.module, assocName, assocNs, hasAssoc) {
			r.noteGlobUse(t.name, t.decl)
			found = append(found, hir.TraitCandidate{DefId: t.decl.Res().DefId, ImportIds: findTransitiveImports(t.decl), LintAmbiguous: t.ambiguous})
		}
	}
	return found
}

func findTransitiveImports(d *Decl) []base.DefId {
	var ids []base.DefId
	for d.Kind == DeclImport {
		if d.Import.DefId.IsValid() {
			ids = append(ids, d.Import.DefId)
		}
		d = d.SourceDecl
	}
	return ids
}

func (r *Resolver) traitMayHaveItem(tm *Module, name string, ns base.Namespace, hasAssoc bool) bool {
	if tm == nil || !hasAssoc {
		return true
	}
	for _, k := range tm.table().keys {
		if k.Ns == ns && k.Ident.Name == name {
			return true
		}
	}
	return false
}

// ensureTraits returns the traits declared or imported in m, computing
// them on first use (concurrent callers compute the same list).
func (r *Resolver) ensureTraits(m *Module) []traitEntry {
	if p := m.traits.Load(); p != nil {
		return *p
	}
	var out []traitEntry
	m.ForEachChild(func(key BindingKey, _ base.Span, d *Decl) {
		if key.Ns != base.TypeNS {
			return
		}
		ambiguous := d.IsAmbiguityRecursive()
		for {
			res := d.Res()
			if res.IsDef(base.DefTrait) || res.IsDef(base.DefTraitAlias) {
				out = append(out, traitEntry{name: key.Ident.Name, decl: d, module: r.GetModule(res.DefId), ambiguous: ambiguous})
				return
			}
			_, amb, ok := d.DescentToAmbiguity()
			if !ok {
				return
			}
			d = amb
		}
	})
	if !r.sealed(m) && m.Krate == r.Krate {
		// Names may still be added: do not cache.
		return out
	}
	m.traits.Store(&out)
	return out
}
