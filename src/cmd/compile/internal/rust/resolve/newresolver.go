package resolve

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/expand"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// predefinedTools are the tool names usable in attribute paths without
// `#![register_tool]` (rustc PREDEFINED_TOOLS).
var predefinedTools = [...]string{"clippy", "rustfmt", "diagnostic", "miri", "rust_analyzer"}

// placeholderExpn maps a placeholder's NodeId to its invocation (the
// expander guarantees NodeId == ExpnId for placeholders, as rustc).
func placeholderExpn(id syntax.NodeId) base.ExpnId { return base.ExpnId(id) }

// newResolver creates the resolver of crate c from its pre-configured
// crate attributes (rustc Resolver::new). It creates the crate root
// definition.
func newResolver(prog *Program, tcx *middle.Ctxt, c *session.Crate, preAttrs []*syntax.Attribute, crateSpan base.Span) *Resolver {
	r := &Resolver{
		crateShared:               &crateShared{},
		prog:                      prog,
		tcx:                       tcx,
		Krate:                     c.Num,
		Crate:                     c,
		externPrelude:             map[base.IdentKey]*ExternPreludeEntry{},
		recordGlobs:               c.Num == prog.sess.Graph.Root,
		BlockMap:                  map[syntax.NodeId]*Module{},
		builtinTypeDecls:          map[string]*Decl{},
		builtinAttrDecls:          map[string]*Decl{},
		registeredAttrTools:       map[string]base.Ident{},
		registeredAttrToolDecls:   map[base.IdentKey]*Decl{},
		builtinMacros:             map[string]expand.SyntaxExtensionKind{},
		macroUsePrelude:           map[string]*Decl{},
		astTransformScopes:        map[base.ExpnId]*Module{},
		procMacroStubs:            map[base.DefIndex]bool{},
		containersDerivingCopy:    map[base.ExpnId]bool{},
		containersDerivingOrd:     map[base.ExpnId]bool{},
		invocationParentScopes:    map[base.ExpnId]ParentScope{},
		outputMacroRulesScopes:    map[base.ExpnId]*MacroRulesScopeRef{},
		helperAttrs:               map[base.ExpnId][]helperAttr{},
		deriveData:                map[base.ExpnId]*deriveData{},
		invocationParents:         map[base.ExpnId]InvocationParent{},
		implTraitNames:            map[syntax.NodeId]string{},
		importRes:                 map[syntax.NodeId]UseRes{},
		globImportRes:             map[syntax.NodeId]hir.Res{},
		globDelegationInvocIds:    map[base.ExpnId]bool{},
		implUnexpandedInvocations: map[base.DefIndex]map[base.ExpnId]struct{}{},
		implBindingKeys:           map[base.DefIndex]map[BindingKey]struct{}{},
		syntheticConsts:           map[syntheticKey]base.DefId{},
		placeholderFieldIndices:   map[base.ExpnId]int{},
	}
	r.crateAttrs = parseCrateAttrs(preAttrs)
	root := tcx.CreateCrateRoot(c.Num, crateSpan)
	r.setVis(root, ty.VisPublic)
	r.GraphRoot = r.newLocalModule(nil, ModuleDef, base.DefMod, root, syntax.CrateNodeId, "", base.RootExpn, crateSpan, r.crateAttrs.noImplicitPrelude)
	r.emptyModule = &Module{Kind: ModuleDef, DefKind: base.DefMod, DefId: root, NodeId: syntax.CrateNodeId, NoImplicitPrelude: true, Krate: c.Num}
	r.emptyModule.SelfDecl = r.newPubDefDecl(hir.DefRes(hir.Kind(base.DefMod), root), base.Span{}, base.RootExpn)
	r.dummyDecl = r.newPubDefDecl(hir.ErrRes, base.Span{}, base.RootExpn)
	for _, p := range hir.AllPrimTys {
		r.builtinTypeDecls[p.Name()] = r.newPubDefDecl(hir.PrimRes(p), base.Span{}, base.RootExpn)
	}
	for _, a := range builtinAttributes {
		r.builtinAttrDecls[a] = r.newPubDefDecl(hir.NonMacroAttrRes(hir.NonMacroAttrBuiltin, a), base.Span{}, base.RootExpn)
	}
	for _, t := range registeredAttrTools(preAttrs) {
		if _, ok := r.registeredAttrTools[t.Name]; ok {
			continue
		}
		r.registeredAttrTools[t.Name] = t
		r.registeredAttrToolDecls[t.Macros20Key()] = r.newPubDefDecl(hir.ToolModRes, t.Span, base.RootExpn)
	}
	r.dummyExtBang = expand.DummyBang(c.Edition)
	r.dummyExtDerive = expand.DummyDerive(c.Edition)
	r.nonMacroAttr = expand.NonMacroAttr(c.Edition)
	r.buildExternPrelude()
	r.invocationParents[base.RootExpn] = InvocationParent{ParentDef: root, ImplTraitContext: ImplTraitExistential, Owner: syntax.CrateNodeId, OwnerDef: root}
	r.invocationParentScopes[base.RootExpn] = ParentScope{Module: r.GraphRoot, Expansion: base.RootExpn, MacroRules: &MacroRulesScopeRef{}}
	r.nextNodeId = syntax.DummyNodeId
	return r
}

// parseCrateAttrs extracts the crate-level attributes resolution needs.
func parseCrateAttrs(attrs []*syntax.Attribute) crateAttrs {
	var ca crateAttrs
	ca.recursionLimit, ca.typeLengthLimit = 128, 1048576
	for _, a := range attrs {
		switch {
		case a.HasName("no_std"):
			ca.noStd = true
		case a.HasName("no_core"):
			ca.noCore = true
		case a.HasName("no_main"):
			ca.noMain = true
		case a.HasName("no_implicit_prelude"):
			ca.noImplicitPrelude = true
		case a.HasName("compiler_builtins"):
			ca.compilerBuiltins = true
		case a.HasName("needs_panic_runtime"):
			ca.needsPanicRuntime = true
		case a.HasName("panic_runtime"):
			ca.panicRuntime = true
		case a.HasName("recursion_limit"):
			if v, ok := a.ValueStr(); ok {
				ca.recursionLimit = atoiOr(v, ca.recursionLimit)
			}
		case a.HasName("type_length_limit"):
			if v, ok := a.ValueStr(); ok {
				ca.typeLengthLimit = atoiOr(v, ca.typeLengthLimit)
			}
		}
	}
	return ca
}

func atoiOr(s string, def int) int {
	n := 0
	if s == "" {
		return def
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return def
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// registeredAttrTools returns the tools of `#![register_tool(..)]` and
// `#![register_attribute_tool(..)]` plus the predefined ones (rustc
// registered_attr_tools).
func registeredAttrTools(attrs []*syntax.Attribute) []base.Ident {
	var out []base.Ident
	for _, a := range attrs {
		if !a.HasName("register_tool") && !a.HasName("register_attribute_tool") {
			continue
		}
		list, _ := a.MetaItemList()
		for _, mi := range list {
			if id, ok := mi.Ident(); ok {
				out = append(out, id)
			}
		}
	}
	for _, t := range predefinedTools {
		out = append(out, base.Ident{Name: t})
	}
	return out
}

// buildExternPrelude creates the flag entries of the extern prelude:
// `--extern` dependencies not marked noprelude, plus `core` and `std`
// unless `#![no_core]` / `#![no_std]` (rustc build_extern_prelude). A
// flag entry's crate is loaded on first use (Resolver.flagDecl).
func (r *Resolver) buildExternPrelude() {
	add := func(name string) {
		k := base.IdentKey{Name: name}
		if e, ok := r.externPrelude[k]; ok {
			_ = e
			return
		}
		e := &ExternPreludeEntry{HasFlag: true}
		if cnum, ok := r.externCrateNum(name); ok {
			e.FlagDecl = r.newPubDefDecl(hir.DefRes(hir.Kind(base.DefMod), middle.CrateRoot(cnum)), base.Span{}, base.RootExpn)
			e.FlagCrate = cnum
		}
		r.externPrelude[k] = e
		r.externPreludeOrder = append(r.externPreludeOrder, k)
	}
	for _, e := range r.Crate.Externs {
		if e.NoPrelude || isPathSegmentKeyword(e.Name) || e.Name == syntax.KwUnderscore {
			continue
		}
		add(e.Name)
	}
	if !r.crateAttrs.noCore {
		add("core")
		if !r.crateAttrs.noStd {
			add("std")
		}
	}
}

// ExternPreludeNames returns the extern prelude names in insertion order.
func (r *Resolver) ExternPreludeNames() []string {
	out := make([]string, len(r.externPreludeOrder))
	for i, k := range r.externPreludeOrder {
		out[i] = k.Name
	}
	return out
}
