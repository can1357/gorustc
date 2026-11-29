package resolve

import (
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/expand"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/syntax"
)

// Port of rustc_resolve/src/macros.rs: the expand.Resolver implementation
// (rustc's ResolverExpand) and macro path resolution.

var _ expand.Resolver = (*Resolver)(nil)

// NextNodeId returns a fresh NodeId; the first is syntax.CrateNodeId.
func (r *Resolver) NextNodeId() syntax.NodeId {
	if r.cur != nil {
		return r.nextBodyNodeId()
	}
	r.nextNodeId++
	return r.nextNodeId
}

// InvocationParent returns the definition an invocation lies in.
func (r *Resolver) InvocationParent(id base.ExpnId) base.DefId {
	ip, ok := r.invocationParent(id)
	if !ok {
		base.Bugf("resolve: no invocation parent for %v", id)
	}
	return ip.ParentDef
}

// MarkScopeWithCompileError records a module containing compile_error!;
// gorustc stops at the first error, so there is nothing to suppress.
func (r *Resolver) MarkScopeWithCompileError(syntax.NodeId) {}

// ResolveDollarCrates is a no-op: [Resolver.DollarCrateName] resolves on
// demand.
func (r *Resolver) ResolveDollarCrates() {}

// DollarCrateName returns the name `$crate` with sp's context prints as:
// the name of the crate it refers to, or `crate` for the crate being
// compiled (rustc dollar_crate_name).
func (r *Resolver) DollarCrateName(sp base.Span) string {
	m := r.ResolveCrateRoot(base.Ident{Name: syntax.KwDollarCrate, Span: sp})
	if m.DefId.Krate == r.Krate {
		return syntax.KwCrate
	}
	return r.prog.sess.Graph.Crate(m.DefId.Krate).Name
}

// VisitAstFragmentWithPlaceholders integrates an expanded fragment.
func (r *Resolver) VisitAstFragmentWithPlaceholders(expn base.ExpnId, frag *expand.AstFragment) {
	ps, ok := r.invocationParentScopes[expn]
	if !ok {
		base.Bugf("resolve: no parent scope for expansion %v", expn)
	}
	ps.Expansion = expn
	out := r.collectDefinitions(frag, ps)
	r.outputMacroRulesScopes[expn] = out
	if !r.sealed(ps.Module) {
		delete(ps.Module.unexpandedInvocations, expn)
	}
	if ip, ok := r.invocationParents[expn]; ok {
		if set := r.implUnexpandedInvocations[ip.ParentDef.Index]; set != nil {
			delete(set, expn)
		}
	}
	if expn != base.RootExpn {
		r.expansionCount++
	}
}

// RegisterBuiltinMacro registers a builtin expander.
func (r *Resolver) RegisterBuiltinMacro(name string, ext expand.SyntaxExtensionKind) {
	if _, ok := r.builtinMacros[name]; ok {
		base.Bugf("resolve: built-in macro `%s` registered twice", name)
	}
	r.builtinMacros[name] = ext
}

// ExpansionForAstPass creates the expansion of a compiler AST pass whose
// output goes into the module with NodeId parentModule (DummyNodeId: a
// fake empty module).
func (r *Resolver) ExpansionForAstPass(callSite base.Span, pass base.AstPass, features []string, parentModule syntax.NodeId) base.ExpnId {
	parent := base.NoDef
	scope := r.emptyModule
	if parentModule != syntax.DummyNodeId {
		parent = r.LocalDefId(parentModule)
		scope = r.ExpectModule(parent)
	}
	expn := base.NewExpn(base.DefaultExpnData(base.AstPassExpnKind(pass), callSite, r.Crate.Edition, base.NoDef, parent))
	r.astTransformScopes[expn] = scope
	if r.cur != nil {
		r.bodyAstScopes.Store(expn, scope)
	}
	return expn
}

// fastPrintPath joins the segments of p with `::` (rustc fast_print_path).
func fastPrintPath(p *syntax.Path) string {
	if len(p.Segments) == 1 {
		return p.Segments[0].Ident.Name
	}
	var b strings.Builder
	for i := range p.Segments {
		if i != 0 {
			b.WriteString("::")
		}
		if n := p.Segments[i].Ident.Name; n != syntax.KwPathRoot {
			b.WriteString(n)
		}
	}
	return b.String()
}

// dummyExt returns the extension used for unresolved macros of kind k.
func (r *Resolver) dummyExt(k base.MacroKind) *expand.SyntaxExtension {
	switch k {
	case base.MacroBang:
		return r.dummyExtBang
	case base.MacroDerive:
		return r.dummyExtDerive
	}
	return r.nonMacroAttr
}

// ResolveMacroInvocation resolves the macro of invoc and sets the
// expansion data of the invocation (rustc resolve_macro_invocation).
func (r *Resolver) ResolveMacroInvocation(invoc *expand.Invocation, eagerRoot base.ExpnId, force bool) (*expand.SyntaxExtension, error) {
	id := invoc.ExpansionData.ID
	ps, okPS := r.invocationParentScopes[id]
	ip, okIP := r.invocationParents[id]
	switch {
	case okPS && okIP:
	case !okPS && !okIP:
		ps, okPS = r.invocationParentScopes[eagerRoot]
		ip, okIP = r.invocationParents[eagerRoot]
		if !okPS || !okIP {
			base.Bugf("resolve: eager invocation %v without parent scope", id)
		}
		r.invocationParentScopes[id] = ps
		r.invocationParents[id] = ip
	default:
		base.Bugf("resolve: invocation parent tables disagree for %v", id)
	}
	var path *syntax.Path
	var kind base.MacroKind
	var delegImpl *delegationImpl
	switch invoc.Kind.Tag {
	case expand.InvocAttr:
		ps.Derives = invoc.Kind.Derives
		path, kind = &invoc.Kind.Attr.Normal.Item.Path, base.MacroAttr
	case expand.InvocBang:
		path, kind = &invoc.Kind.Mac.Path, base.MacroBang
	case expand.InvocDerive:
		path, kind = &invoc.Kind.Path, base.MacroDerive
	case expand.InvocGlobDelegation:
		dm, ok := invoc.Kind.AssocItem.Kind.(*syntax.DelegationMac)
		if !ok || !dm.Glob {
			base.Bugf("resolve: glob delegation invocation without glob delegation")
		}
		delegImpl = &delegationImpl{impl: ip.ParentDef, starSpan: dm.GlobSpan}
		path, kind = &dm.Prefix, base.MacroBang
	}
	ext, res, det := r.resolveMacroOrDelegationPath(path, kind, &ps, force, delegImpl, nil)
	if ext == nil {
		if det == Undetermined {
			return nil, expand.ErrIndeterminate
		}
		if delegImpl == nil {
			return nil, &expand.Error{Span: path.Span, Msg: "cannot find " + macroKindDescr(kind) + " `" + fastPrintPath(path) + "` in this scope"}
		}
		ext, res = r.dummyExt(kind), hir.ErrRes
	}
	defID := base.NoDef
	parentModule := base.NoDef
	if delegImpl == nil {
		if d, ok := res.OptDefId(); ok {
			defID = d
			parentModule = r.MacroDefScope(d).NearestParentMod()
		}
	}
	id.SetExpnData(ext.ExpnData(ps.Expansion, invoc.Span(), fastPrintPath(path), kind, defID, parentModule))
	return ext, nil
}

func macroKindDescr(k base.MacroKind) string {
	switch k {
	case base.MacroAttr:
		return "attribute macro"
	case base.MacroDerive:
		return "derive macro"
	}
	return "macro"
}

type delegationImpl struct {
	impl     base.DefId
	starSpan base.Span
}

// resolveMacroOrDelegationPath resolves a macro path (or a glob
// delegation's trait path) to its extension (rustc
// resolve_macro_or_delegation_path). A nil extension with Determined means
// the path does not resolve to a usable macro.
func (r *Resolver) resolveMacroOrDelegationPath(astPath *syntax.Path, kind base.MacroKind, ps *ParentScope, force bool,
	delegImpl *delegationImpl, ignoreImport *Import) (*expand.SyntaxExtension, hir.Res, Determinacy) {
	path := SegmentsFromPath(astPath)
	if delegImpl == nil && kind == base.MacroBang && len(path) == 1 && path[0].Ident.Span.Ctxt.OuterExpnData().LocalInnerMacros {
		root := base.Ident{Name: syntax.KwDollarCrate, Span: path[0].Ident.Span}
		path = append([]Segment{SegmentFromIdent(root)}, path...)
	}
	var res hir.Res
	if delegImpl != nil || len(path) > 1 {
		ns := base.MacroNS
		if delegImpl != nil {
			ns = base.TypeNS
		}
		pr := r.ResolvePath(path, ns, true, ps, ResolveOpts{IgnoreImport: ignoreImport})
		switch {
		case pr.Kind == PathNonModule && pr.Res.UnresolvedSegments == 0:
			res = pr.Res.BaseRes
		case pr.Kind == PathIndeterminate && !force:
			return nil, hir.Res{}, Undetermined
		case pr.Kind == PathModule && pr.Module.Kind == MURModule:
			res, _ = pr.Module.Module.Res()
		default:
			return nil, hir.Res{}, Determined
		}
	} else {
		d, det := r.ResolveIdentInScopeSet(path[0].Ident, ScopeSet{Kind: ScopeSetMacro, MacroKind: kind}, ps, ResolveOpts{IgnoreImport: ignoreImport})
		if d == nil {
			if det == Undetermined && !force {
				return nil, hir.Res{}, Undetermined
			}
			return nil, hir.Res{}, Determined
		}
		res = d.Res()
	}
	if delegImpl != nil {
		if res.IsDef(base.DefTrait) {
			return expand.GlobDelegationExt(res.DefId, delegImpl.impl, delegImpl.starSpan, r.Crate.Edition), res, Determined
		}
		return nil, res, Determined
	}
	ext := r.GetMacro(res)
	if ext == nil {
		return nil, res, Determined
	}
	return ext, res, Determined
}

// GetMacro returns the extension of a macro resolution (rustc get_macro).
func (r *Resolver) GetMacro(res hir.Res) *expand.SyntaxExtension {
	switch {
	case res.IsDef(base.DefMacro):
		return r.GetMacroByDefId(res.DefId)
	case res.Kind == hir.ResNonMacroAttr:
		return r.nonMacroAttr
	}
	return nil
}

// GetMacroByDefId returns the extension of a macro definition of any
// crate; extensions are compiled once, by the defining crate.
func (r *Resolver) GetMacroByDefId(def base.DefId) *expand.SyntaxExtension {
	if def.Krate != r.Krate {
		return r.externMacro(def)
	}
	ext := r.localMacroMap.get(def.Index)
	ok := ext != nil
	if !ok {
		base.Bugf("resolve: no extension for macro %v", def)
	}
	return ext
}

// externMacro returns the extension of an upstream macro: the one its
// crate compiled for an in-memory crate store.
func (r *Resolver) externMacro(def base.DefId) *expand.SyntaxExtension {
	switch s := r.tcx.CrateStore(def.Krate).(type) {
	case *frozenStore:
		return s.syntaxExtension(def)
	case nil:
		base.Bugf("resolve: crate %s has no crate store", r.tcx.CrateName(def.Krate))
		return nil
	default:
		d := s.Macro(def)
		if d == nil {
			base.Bugf("resolve: %v is not a macro of its crate", def)
		}
		ext, err := r.prog.macros.Extension(def, d)
		if err != nil {
			base.Bugf("resolve: macro %s of crate %s: %v", d.Name, r.tcx.CrateName(def.Krate), err)
		}
		return ext
	}
}

func (r *Resolver) isBuiltinMacro(res hir.Res) bool {
	ext := r.GetMacro(res)
	return ext != nil && ext.BuiltinName != ""
}

// compileMacro compiles a `macro_rules!`/`macro` definition, substituting
// the registered expander of `#[rustc_builtin_macro]` definitions (rustc
// compile_macro).
func (r *Resolver) compileMacro(def *syntax.MacroDef, ident base.Ident, attrs []*syntax.Attribute, sp base.Span, edition base.Edition) *expand.SyntaxExtension {
	ext, _, err := expand.CompileDeclarativeMacro(def, ident, attrs, sp, edition)
	if err != nil {
		r.reportErr(err, sp)
		return expand.DummyBang(edition)
	}
	if ext.BuiltinName != "" {
		k, ok := r.builtinMacros[ext.BuiltinName]
		if !ok {
			r.errorf(sp, "cannot find a built-in macro with name `%s`", ident.Name)
		} else {
			ext.Kind = k
		}
	}
	return ext
}

// HasDeriveCopy reports whether the derive container expn derives the
// builtin Copy.
func (r *Resolver) HasDeriveCopy(expn base.ExpnId) bool { return r.containersDerivingCopy[expn] }

// HasDeriveOrd reports whether the derive container expn derives the
// builtin Ord.
func (r *Resolver) HasDeriveOrd(expn base.ExpnId) bool { return r.containersDerivingOrd[expn] }

// ResolveDerives resolves the paths of a `#[derive]` container (rustc
// resolve_derives).
func (r *Resolver) ResolveDerives(expn base.ExpnId, force bool, derivePaths func() []expand.DeriveResolution) error {
	entry := r.deriveData[expn]
	if entry == nil {
		entry = &deriveData{resolutions: derivePaths()}
		r.deriveData[expn] = entry
	}
	ps := r.invocationParentScopes[expn]
	for i := range entry.resolutions {
		res := &entry.resolutions[i]
		if res.Exts != nil {
			continue
		}
		ext, _, det := r.resolveMacroOrDelegationPath(&res.Path, base.MacroDerive, &ps, force, nil, nil)
		switch {
		case ext != nil:
			if len(ext.HelperAttrs) > 0 {
				segs := res.Path.Segments
				sp := segs[len(segs)-1].Ident.Span
				ctxt := sp.Ctxt.NormalizeToMacros20()
				for _, name := range ext.HelperAttrs {
					entry.helperAttrs = append(entry.helperAttrs, helperAttrIdx{i: i, ident: base.IdentKey{Name: name, Ctxt: ctxt}, span: sp})
				}
			}
			entry.hasDeriveCopy = entry.hasDeriveCopy || ext.BuiltinName == "Copy"
			entry.hasDeriveOrd = entry.hasDeriveOrd || ext.BuiltinName == "Ord"
			res.Exts = ext
		case det == Undetermined:
			return expand.ErrIndeterminate
		default:
			return &expand.Error{Span: res.Path.Span, Msg: "cannot find derive macro `" + fastPrintPath(&res.Path) + "` in this scope"}
		}
	}
	// Sort helpers stably by derive index.
	hs := entry.helperAttrs
	for i := 1; i < len(hs); i++ {
		for j := i; j > 0 && hs[j].i < hs[j-1].i; j-- {
			hs[j], hs[j-1] = hs[j-1], hs[j]
		}
	}
	helpers := make([]helperAttr, len(hs))
	for i, h := range hs {
		helpers[i] = helperAttr{ident: h.ident, span: h.span,
			decl: r.newPubDefDecl(hir.NonMacroAttrRes(hir.NonMacroAttrDeriveHelper, ""), h.span, expn)}
	}
	r.helperAttrs[expn] = helpers
	if entry.hasDeriveCopy || r.HasDeriveCopy(ps.Expansion) {
		r.containersDerivingCopy[expn] = true
	}
	if entry.hasDeriveOrd || r.HasDeriveOrd(ps.Expansion) {
		r.containersDerivingOrd[expn] = true
	}
	return nil
}

// TakeDeriveResolutions returns and forgets the resolutions of a derive
// container.
func (r *Resolver) TakeDeriveResolutions(expn base.ExpnId) ([]expand.DeriveResolution, bool) {
	d, ok := r.deriveData[expn]
	if !ok {
		return nil, false
	}
	delete(r.deriveData, expn)
	return d.resolutions, true
}

// CfgAccessible implements `#[cfg_accessible(path)]`.
func (r *Resolver) CfgAccessible(expn base.ExpnId, path *syntax.Path) (bool, error) {
	return r.pathAccessible(expn, path, []base.Namespace{base.TypeNS, base.ValueNS, base.MacroNS})
}

// MacroAccessible reports whether path resolves to a macro.
func (r *Resolver) MacroAccessible(expn base.ExpnId, path *syntax.Path) (bool, error) {
	return r.pathAccessible(expn, path, []base.Namespace{base.MacroNS})
}

func (r *Resolver) pathAccessible(expn base.ExpnId, astPath *syntax.Path, nss []base.Namespace) (bool, error) {
	path := SegmentsFromPath(astPath)
	ps := r.invocationParentScopes[expn]
	indeterminate := false
	for _, ns := range nss {
		pr := r.ResolvePath(path, ns, true, &ps, ResolveOpts{})
		switch {
		case pr.Kind == PathModule && pr.Module.Kind == MURModule:
			return true, nil
		case pr.Kind == PathNonModule && pr.Res.UnresolvedSegments == 0:
			return true, nil
		case pr.Kind == PathNonModule || (pr.Kind == PathFailed && !pr.IsErrorFromLastSegment):
			return false, &expand.Error{Span: astPath.Span, Msg: "not sure whether the path is accessible or not"}
		case pr.Kind == PathIndeterminate:
			indeterminate = true
		}
	}
	if indeterminate {
		return false, expand.ErrIndeterminate
	}
	return false, nil
}

// DeclareProcMacro records a proc-macro function in harness order.
func (r *Resolver) DeclareProcMacro(id syntax.NodeId) {
	r.ProcMacros = append(r.ProcMacros, r.LocalDefId(id))
}

// RegisteredAttrTools returns the registered tool names.
func (r *Resolver) RegisteredAttrTools() map[string]base.Ident { return r.registeredAttrTools }

// RegisterGlobDelegation marks a glob delegation invocation.
func (r *Resolver) RegisterGlobDelegation(invocID base.ExpnId) {
	r.globDelegationInvocIds[invocID] = true
}

// GlobDelegationSuffixes returns the names a glob delegation expands to.
func (r *Resolver) GlobDelegationSuffixes(traitDefID, implDefID base.DefId, starSpan base.Span) ([]syntax.DelegationSuffix, error) {
	tm := r.ExpectModule(traitDefID)
	if tm.Krate == r.Krate && tm.HasUnexpandedInvocations() {
		return nil, expand.ErrIndeterminate
	}
	if set := r.implUnexpandedInvocations[implDefID.Index]; len(set) != 0 {
		return nil, expand.ErrIndeterminate
	}
	var out []syntax.DelegationSuffix
	overriding := r.implBindingKeys[implDefID.Index]
	tm.ForEachChild(func(key BindingKey, origSpan base.Span, _ *Decl) {
		if _, ok := overriding[BindingKey{Ident: key.Ident, Ns: key.Ns}]; ok {
			return
		}
		out = append(out, syntax.DelegationSuffix{Ident: base.Ident{Name: key.Ident.Name, Span: starSpan.WithCtxt(origSpan.Ctxt)}})
	})
	return out, nil
}

// InsertImplTraitName records the name of an `impl Trait` type.
func (r *Resolver) InsertImplTraitName(id syntax.NodeId, name string) { r.implTraitNames[id] = name }

// reportErr reports err (with its span when it has one).
func (r *Resolver) reportErr(err error, sp base.Span) {
	if e, ok := err.(*expand.Error); ok {
		r.errorf(e.Span, "%s", e.Msg)
		return
	}
	r.errorf(sp, "%v", err)
}
