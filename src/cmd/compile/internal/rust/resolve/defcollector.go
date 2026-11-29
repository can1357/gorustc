package resolve

import (
	"strconv"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/expand"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// Port of rustc_resolve/src/def_collector.rs. As in rustc, the def
// collector and the reduced-graph builder (brg.go) are one visitor: for
// every fragment integrated into the crate, definitions are created and
// names planted into modules in a single walk.

// OwnerKind is the kind of AST node a HIR owner is.
type OwnerKind uint8

const (
	OwnerCrate OwnerKind = iota
	OwnerItem
	OwnerTraitItem
	OwnerImplItem
	OwnerForeignItem
)

// OwnerInfo describes the AST node of a HIR owner and the context it sits
// in.
type OwnerInfo struct {
	Def    base.DefId
	NodeId syntax.NodeId
	Kind   OwnerKind
	// Exactly one of these is set, as selected by Kind.
	Crate   *syntax.Crate
	Item    *syntax.Item
	Assoc   *syntax.AssocItem
	Foreign *syntax.ForeignItem
	// AssocCtxt is the context of an associated item.
	AssocCtxt syntax.AssocCtxt
	// Container is the trait or impl of an associated item, the foreign
	// module of a foreign item, base.NoDef otherwise.
	Container base.DefId
	// ParentScope is the early-resolution scope in effect where the owner
	// was collected (module, expansion, macro_rules scope): Module is the
	// module (block modules included) the owner's name is planted in —
	// the trait's own module for trait items, the module (or block)
	// enclosing the impl for impl items, the module enclosing the
	// `extern` block for foreign items.
	ParentScope ParentScope
	// Unit is the owner of the lazy body unit the owner was created in
	// (base.NoDef for owners of the skeleton).
	Unit base.DefId
}

// defCollector creates DefIds and builds the reduced graph for one
// fragment (rustc DefCollector).
type defCollector struct {
	syntax.DefaultVisitor
	r  *Resolver
	ip InvocationParent
	ps ParentScope
	// container is the trait/impl/foreign module being walked.
	container base.DefId
}

// collectDefinitions integrates fragment frag, produced in ps.Expansion,
// and returns the macro_rules scope after it (rustc collect_definitions).
func (r *Resolver) collectDefinitions(frag *builtinmac.AstFragment, ps ParentScope) *MacroRulesScopeRef {
	ip, ok := r.invocationParents[ps.Expansion]
	if !ok {
		base.Bugf("resolve: no invocation parent for %v", ps.Expansion)
	}
	v := &defCollector{r: r, ip: ip, ps: ps, container: base.NoDef}
	v.visitFragment(frag)
	return v.ps.MacroRules
}

func (v *defCollector) visitFragment(f *builtinmac.AstFragment) {
	switch f.Kind {
	case builtinmac.FragOptExpr:
		if f.Expr != nil {
			v.VisitExpr(v, f.Expr)
		}
	case builtinmac.FragMethodReceiverExpr:
		v.VisitMethodReceiverExpr(v, f.Expr)
	case builtinmac.FragExpr:
		v.VisitExpr(v, f.Expr)
	case builtinmac.FragPat:
		v.VisitPat(v, f.Pat)
	case builtinmac.FragTy:
		v.VisitTy(v, f.Ty)
	case builtinmac.FragStmts:
		for _, s := range f.Stmts {
			v.VisitStmt(v, s)
		}
	case builtinmac.FragItems:
		for _, it := range f.Items {
			v.VisitItem(v, it)
		}
	case builtinmac.FragTraitItems:
		for _, it := range f.AssocItems {
			v.VisitAssocItem(v, it, syntax.AssocTrait)
		}
	case builtinmac.FragImplItems:
		for _, it := range f.AssocItems {
			v.VisitAssocItem(v, it, syntax.AssocInherentImpl)
		}
	case builtinmac.FragTraitImplItems:
		for _, it := range f.AssocItems {
			v.VisitAssocItem(v, it, syntax.AssocTraitImpl)
		}
	case builtinmac.FragForeignItems:
		for _, it := range f.ForeignItems {
			v.VisitForeignItem(v, it)
		}
	case builtinmac.FragArms:
		for _, a := range f.Arms {
			v.VisitArm(v, a)
		}
	case builtinmac.FragExprFields:
		for _, x := range f.ExprFields {
			v.VisitExprField(v, x)
		}
	case builtinmac.FragPatFields:
		for _, x := range f.PatFields {
			v.VisitPatField(v, x)
		}
	case builtinmac.FragGenericParams:
		for _, x := range f.GenericParams {
			v.VisitGenericParam(v, x)
		}
	case builtinmac.FragParams:
		for _, x := range f.Params {
			v.VisitParam(v, x)
		}
	case builtinmac.FragFieldDefs:
		for _, x := range f.FieldDefs {
			v.VisitFieldDef(v, x)
		}
	case builtinmac.FragVariants:
		for _, x := range f.Variants {
			v.VisitVariant(v, x)
		}
	case builtinmac.FragWherePredicates:
		for _, x := range f.WherePredicates {
			v.VisitWherePredicate(v, x)
		}
	case builtinmac.FragCrate:
		v.VisitCrate(v, f.Crate)
	default:
		base.Bugf("resolve: unknown fragment kind %d", f.Kind)
	}
}

// defPathData is rustc's DefKind::def_path_data.
func defPathData(kind base.DefKind, name string) ty.DefPathData {
	switch kind {
	case base.DefMod, base.DefStruct, base.DefUnion, base.DefEnum, base.DefVariant, base.DefTrait,
		base.DefTyAlias, base.DefForeignTy, base.DefTraitAlias, base.DefTyParam, base.DefExternCrate, base.DefAssocTy:
		return ty.DefPathData{Kind: ty.DPTypeNs, Name: name}
	case base.DefFn, base.DefConst, base.DefConstParam, base.DefStatic, base.DefAssocFn, base.DefAssocConst, base.DefField:
		return ty.DefPathData{Kind: ty.DPValueNs, Name: name}
	case base.DefMacro:
		return ty.DefPathData{Kind: ty.DPMacroNs, Name: name}
	case base.DefLifetimeParam:
		return ty.DefPathData{Kind: ty.DPLifetimeNs, Name: name}
	case base.DefCtor:
		return ty.DefPathData{Kind: ty.DPCtor}
	case base.DefUse:
		return ty.DefPathData{Kind: ty.DPUse}
	case base.DefForeignMod:
		return ty.DefPathData{Kind: ty.DPForeignMod}
	case base.DefAnonConst, base.DefInlineConst:
		return ty.DefPathData{Kind: ty.DPAnonConst}
	case base.DefOpaqueTy:
		return ty.DefPathData{Kind: ty.DPOpaqueTy}
	case base.DefGlobalAsm:
		return ty.DefPathData{Kind: ty.DPGlobalAsm}
	case base.DefImpl:
		return ty.DefPathData{Kind: ty.DPImpl}
	case base.DefClosure:
		return ty.DefPathData{Kind: ty.DPClosure}
	case base.DefSyntheticCoroutineBody:
		return ty.DefPathData{Kind: ty.DPSyntheticCoroutineBody}
	}
	base.Bugf("resolve: no def path data for %v", kind)
	return ty.DefPathData{}
}

// createDefIn creates a definition under parent and records its NodeId
// (rustc Resolver::create_def).
func (r *Resolver) createDefIn(parent base.DefId, id syntax.NodeId, name string, tmpl middle.DefData, expn base.ExpnId) base.DefId {
	def := r.tcx.CreateDef(parent, defPathData(tmpl.Kind, name), tmpl)
	if tmpl.Kind == base.DefTyParam || tmpl.Kind == base.DefConstParam {
		// Generic parameters (synthetic `impl Trait` ones included) are
		// children of the definition declaring them.
		r.hasTyConstParams.set(parent.Index, true)
	}
	if expn != base.RootExpn {
		r.expnThatDefined.set(def.Index, expn)
	}
	if id != syntax.DummyNodeId {
		r.setNodeDef(id, def.Index)
	}
	if r.cur != nil {
		r.cur.Defs = append(r.cur.Defs, def)
	}
	return def
}

func (r *Resolver) setNodeDef(id syntax.NodeId, idx base.DefIndex) {
	if r.cur != nil {
		if !isBodyLocal(id) {
			base.Bugf("resolve: item-level NodeId %d defined in the body of %v", id, r.cur.Owner)
		}
		id &^= bodyLocalBit
	}
	for int(id) >= len(r.nodeToDef) {
		r.nodeToDef = append(r.nodeToDef, base.InvalidDefIndex)
	}
	if r.nodeToDef[id] != base.InvalidDefIndex {
		base.Bugf("resolve: NodeId %d defined twice", id)
	}
	r.nodeToDef[id] = idx
}

// OptLocalDefId returns the DefId created for a NodeId of the crate.
func (r *Resolver) OptLocalDefId(id syntax.NodeId) (base.DefId, bool) {
	if id == syntax.CrateNodeId {
		return middle.CrateRoot(r.Krate), true
	}
	if isBodyLocal(id) {
		if r.cur == nil {
			base.Bugf("resolve: body-local NodeId %#x without its owner (use OptLocalDefIdIn)", id)
		}
		return unitDef(r.Krate, r.nodeToDef, id)
	}
	if r.crate != nil {
		return r.crate.OptLocalDefId(id)
	}
	if int(id) < len(r.nodeToDef) {
		if idx := r.nodeToDef[id]; idx != base.InvalidDefIndex {
			return base.DefId{Krate: r.Krate, Index: idx}, true
		}
	}
	return base.NoDef, false
}

// LocalDefId is OptLocalDefId for nodes known to have a definition.
func (r *Resolver) LocalDefId(id syntax.NodeId) base.DefId {
	d, ok := r.OptLocalDefId(id)
	if !ok {
		base.Bugf("resolve: no definition for NodeId %d", id)
	}
	return d
}

func (v *defCollector) createDef(id syntax.NodeId, name string, tmpl middle.DefData) base.DefId {
	return v.r.createDefIn(v.ip.ParentDef, id, name, tmpl, v.ps.Expansion)
}

func (v *defCollector) withParent(parent base.DefId, f func()) {
	old := v.ip.ParentDef
	v.ip.ParentDef = parent
	f()
	v.ip.ParentDef = old
}

func (v *defCollector) withImplTrait(c ImplTraitContext, f func()) {
	old := v.ip.ImplTraitContext
	v.ip.ImplTraitContext = c
	f()
	v.ip.ImplTraitContext = old
}

// withOwner creates the definition of a HIR owner and walks it with the
// owner set (rustc DefCollector::with_owner).
func (v *defCollector) withOwner(id syntax.NodeId, name string, tmpl middle.DefData, info OwnerInfo, f func(def base.DefId)) {
	def := v.createDef(id, name, tmpl)
	info.Def, info.NodeId = def, id
	info.ParentScope = v.ps
	info.Unit = base.NoDef
	if u := v.r.cur; u != nil {
		info.Unit = u.Owner
		u.Nested = append(u.Nested, def)
	}
	v.r.owners.set(def.Index, &info)
	switch {
	case info.Item != nil:
		v.r.noteItemAttrs(def, info.Item.Attrs, true)
		switch tmpl.Kind {
		case base.DefImpl:
			v.r.implDefs = append(v.r.implDefs, def)
		case base.DefForeignMod:
			if findAttr(info.Item.Attrs, "link") != nil {
				fm := info.Item.Kind.(*syntax.ForeignMod)
				rust := fm.Abi != nil && fm.Abi.SymbolUnescaped == "Rust"
				v.r.linkForeignMods = append(v.r.linkForeignMods, middle.LinkForeignMod{Def: def, RustAbi: rust})
			}
		case base.DefGlobalAsm:
			v.r.codegenAttrItems = append(v.r.codegenAttrItems, def)
		case base.DefFn, base.DefStatic:
			v.r.noteCodegenAttrs(def, info.Item.Attrs)
		}
	case info.Assoc != nil:
		v.r.noteItemAttrs(def, info.Assoc.Attrs, true)
		if tmpl.Kind == base.DefAssocFn && info.AssocCtxt != syntax.AssocTrait {
			v.r.noteCodegenAttrs(def, info.Assoc.Attrs)
		}
	case info.Foreign != nil:
		v.r.noteItemAttrs(def, info.Foreign.Attrs, true)
	}
	oldOwner, oldOwnerDef := v.ip.Owner, v.ip.OwnerDef
	v.ip.Owner, v.ip.OwnerDef = id, def
	f(def)
	v.ip.Owner, v.ip.OwnerDef = oldOwner, oldOwnerDef
}

// visitMacroInvoc records the invocation parent of a placeholder.
func (v *defCollector) visitMacroInvoc(id syntax.NodeId) {
	expn := placeholderExpn(id)
	if _, ok := v.r.invocationParents[expn]; ok {
		base.Bugf("resolve: invocation parent reset for %v", expn)
	}
	v.r.invocationParents[expn] = v.ip
}

func (v *defCollector) VisitItem(_ syntax.Visitor, it *syntax.Item) {
	var tmpl middle.DefData
	tmpl.Span, tmpl.Node = it.Span, it
	var ext *expand.SyntaxExtension
	switch k := it.Kind.(type) {
	case *syntax.Impl:
		tmpl.Kind, tmpl.ImplOfTrait = base.DefImpl, k.OfTrait != nil
	case *syntax.ForeignMod:
		tmpl.Kind = base.DefForeignMod
	case *syntax.ItemMod:
		tmpl.Kind = base.DefMod
	case *syntax.Trait:
		tmpl.Kind = base.DefTrait
	case *syntax.TraitAlias:
		tmpl.Kind = base.DefTraitAlias
	case *syntax.ItemEnum:
		tmpl.Kind = base.DefEnum
	case *syntax.ItemStruct:
		tmpl.Kind = base.DefStruct
	case *syntax.ItemUnion:
		tmpl.Kind = base.DefUnion
	case *syntax.ItemExternCrate:
		tmpl.Kind = base.DefExternCrate
	case *syntax.TyAlias:
		tmpl.Kind = base.DefTyAlias
	case *syntax.StaticItem:
		tmpl.Kind, tmpl.StaticMut = base.DefStatic, k.Mutability == syntax.MutMut
	case *syntax.ConstItem, *syntax.ConstBlockItem:
		tmpl.Kind = base.DefConst
	case *syntax.Fn, *syntax.Delegation:
		tmpl.Kind = base.DefFn
	case *syntax.ItemMacroDef:
		ext = v.r.compileMacro(&k.Def, k.Ident, it.Attrs, it.Span, v.r.spanEdition(it.Span))
		if v.r.lazyBodies && k.Def.Body != nil {
			v.r.localMacroDefs = append(v.r.localMacroDefs, localMacroDef{k.Ident.Name, k.Def.Body.Tokens})
		}
		tmpl.Kind = base.DefMacro
		tmpl.MacroKind = firstMacroKind(ext.MacroKinds())
	case *syntax.InlineAsm:
		tmpl.Kind = base.DefGlobalAsm
	case *syntax.ItemUse:
		tmpl.Kind = base.DefUse
		v.withOwner(it.ID, "", tmpl, OwnerInfo{Kind: OwnerItem, Item: it, Container: base.NoDef}, func(def base.DefId) {
			v.withParent(def, func() { v.brgVisitItem(it, def) })
		})
		return
	case *syntax.MacCall:
		v.visitMacroInvoc(it.ID)
		v.brgVisitMacCallInModule(it.ID)
		return
	case *syntax.DelegationMac:
		base.Bugf("resolve: delegation macro item reached def collection")
	case *syntax.TestBinderConstraints:
		base.Unsupportedf(it.Span, "rustc type-system test binder constraints")
	default:
		base.Bugf("resolve: unknown item kind %T", k)
	}
	name := ""
	if id, ok := syntax.ItemIdent(it.Kind); ok {
		name = id.Name
	}
	v.withOwner(it.ID, name, tmpl, OwnerInfo{Kind: OwnerItem, Item: it, Container: base.NoDef}, func(def base.DefId) {
		if ext != nil {
			v.r.localMacroMap.set(def.Index, ext)
			v.r.macroKinds.set(def.Index, hir.MacroKinds(ext.MacroKinds()))
		}
		v.withParent(def, func() {
			v.withImplTrait(ImplTraitExistential, func() {
				v.brgVisitItem(it, def)
				switch k := it.Kind.(type) {
				case *syntax.ConstItem:
					if k.Lazy != nil {
						v.noteLazyBody(def, k.Lazy, v.ip, it.ID)
					}
				case *syntax.StaticItem:
					if k.Lazy != nil {
						v.noteLazyBody(def, k.Lazy, v.ip, it.ID)
					}
				}
			})
		})
	})
}

func firstMacroKind(k expand.MacroKinds) base.MacroKind {
	switch {
	case k&expand.MacroKindsBang != 0:
		return base.MacroBang
	case k&expand.MacroKindsAttr != 0:
		return base.MacroAttr
	}
	return base.MacroDerive
}

func (v *defCollector) VisitBlock(_ syntax.Visitor, b *syntax.Block) { v.brgVisitBlock(b) }

func (v *defCollector) VisitFn(_ syntax.Visitor, fk syntax.FnKind, attrs []*syntax.Attribute, span base.Span, id syntax.NodeId) {
	switch {
	case fk.Kind == syntax.FnKindFn && fk.Fn.Sig.Header.CoroutineMarker != nil && fk.Ctxt.Kind != syntax.FnCtxtForeign:
		f := fk.Fn
		cm := f.Sig.Header.CoroutineMarker
		v.VisitIdent(v, f.Ident)
		v.VisitFnHeader(v, &f.Sig.Header)
		v.VisitGenerics(v, &f.Generics)
		if f.Contract != nil {
			v.VisitContract(v, f.Contract)
		}
		for _, p := range f.Sig.Decl.Inputs {
			v.VisitParam(v, p)
		}
		ret := v.createDef(cm.ReturnImplTraitID, "", middle.DefData{Kind: base.DefOpaqueTy, Span: cm.Span, Node: cm})
		v.withParent(ret, func() { v.VisitFnRetTy(v, &f.Sig.Decl.Output) })
		if f.Body != nil || f.Lazy != nil {
			cl := v.createDef(cm.ClosureID, "", middle.DefData{Kind: base.DefClosure, Span: span, Node: cm})
			v.withParent(cl, func() {
				if f.Body != nil {
					v.VisitBlock(v, f.Body)
				} else {
					v.noteLazyBody(v.ip.OwnerDef, f.Lazy, v.ip, v.ip.Owner)
				}
			})
		}
	case fk.Kind == syntax.FnKindClosure && fk.Closure.CoroutineMarker != nil:
		c := fk.Closure
		v.VisitClosureBinder(v, &c.Binder)
		syntax.WalkFnDecl(v, c.FnDecl)
		cl := v.createDef(c.CoroutineMarker.ClosureID, "", middle.DefData{Kind: base.DefClosure, Span: span, Node: c.CoroutineMarker})
		// The by-move body rustc's coroutine_by_move_body_def_id creates
		// lazily under the coroutine-closure (the expression's closure
		// def): created here, right after the coroutine, so that it is
		// deterministic; its DefIndex is the coroutine's plus one.
		v.r.tcx.CreateDef(v.ip.ParentDef, ty.DefPathData{Kind: ty.DPSyntheticCoroutineBody},
			middle.DefData{Kind: base.DefSyntheticCoroutineBody, Span: span})
		v.withParent(cl, func() { v.VisitExpr(v, c.Body) })
	default:
		syntax.WalkFn(v, fk)
		if fk.Kind == syntax.FnKindFn && fk.Fn.Lazy != nil {
			v.noteLazyBody(v.ip.OwnerDef, fk.Fn.Lazy, v.ip, v.ip.Owner)
		}
	}
}

func (v *defCollector) VisitForeignItem(_ syntax.Visitor, fi *syntax.ForeignItem) {
	var tmpl middle.DefData
	tmpl.Span, tmpl.Node = fi.Span, fi
	var ident base.Ident
	unsafeStatic := false
	switch k := fi.Kind.(type) {
	case *syntax.StaticItem:
		ident = k.Ident
		tmpl.Kind, tmpl.StaticMut = base.DefStatic, k.Mutability == syntax.MutMut
		unsafeStatic = k.Safety.Kind != syntax.SafetySafe
	case *syntax.Fn:
		ident, tmpl.Kind = k.Ident, base.DefFn
	case *syntax.TyAlias:
		ident, tmpl.Kind = k.Ident, base.DefForeignTy
	case *syntax.MacCall:
		v.brgVisitInvocInModule(fi.ID)
		v.visitMacroInvoc(fi.ID)
		return
	}
	v.withOwner(fi.ID, ident.Name, tmpl, OwnerInfo{Kind: OwnerForeignItem, Foreign: fi, Container: v.container}, func(def base.DefId) {
		if unsafeStatic {
			v.r.unsafeStatics.set(def.Index, true)
		}
		v.withParent(def, func() {
			v.brgForeignItem(fi, ident, def)
			syntax.WalkForeignItem(v, fi)
		})
	})
}

func (v *defCollector) VisitVariant(_ syntax.Visitor, vr *syntax.Variant) {
	if vr.IsPlaceholder {
		v.visitMacroInvoc(vr.ID)
		v.brgVisitInvocInModule(vr.ID)
		return
	}
	def := v.createDef(vr.ID, vr.Ident.Name, middle.DefData{Kind: base.DefVariant, Span: vr.Span, Node: vr})
	v.r.noteItemAttrs(def, vr.Attrs, false)
	v.withParent(def, func() { v.brgVisitVariant(vr, def) })
}

func (v *defCollector) VisitWherePredicate(_ syntax.Visitor, p *syntax.WherePredicate) {
	if p.IsPlaceholder {
		v.visitMacroInvoc(p.ID)
		v.brgVisitInvoc(p.ID)
		return
	}
	syntax.WalkWherePredicate(v, p)
}

func (v *defCollector) VisitVariantData(_ syntax.Visitor, d *syntax.VariantData) {
	for i, f := range d.Fields {
		v.collectField(f, i)
	}
}

// collectField creates the definition of a field; index < 0 means "the
// index recorded for the placeholder this field replaces".
func (v *defCollector) collectField(f *syntax.FieldDef, index int) {
	idx := func() int {
		if index >= 0 {
			return index
		}
		return v.r.placeholderFieldIndex(v.ps.Expansion)
	}
	if f.IsPlaceholder {
		v.r.setPlaceholderFieldIndex(placeholderExpn(f.ID), idx())
		v.visitMacroInvoc(f.ID)
		v.brgVisitInvoc(f.ID)
		return
	}
	name := f.Ident.Name
	if name == "" {
		name = strconv.Itoa(idx())
	}
	def := v.createDef(f.ID, name, middle.DefData{Kind: base.DefField, Span: f.Span, Node: f})
	v.withParent(def, func() { v.brgVisitFieldDef(f, def) })
}

func (v *defCollector) VisitGenericParam(_ syntax.Visitor, p *syntax.GenericParam) {
	if p.IsPlaceholder {
		v.visitMacroInvoc(p.ID)
		v.brgVisitInvoc(p.ID)
		return
	}
	switch p.Kind.(type) {
	case *syntax.GenericParamType:
		v.createDef(p.ID, p.Ident.Name, middle.DefData{Kind: base.DefTyParam, Span: p.Ident.Span, Node: p})
	case *syntax.GenericParamConst:
		v.createDef(p.ID, p.Ident.Name, middle.DefData{Kind: base.DefConstParam, Span: p.Ident.Span, Node: p})
	}
	// Lifetime parameters get no definition: lifetimes are erased.
	v.withImplTrait(ImplTraitUniversal, func() { syntax.WalkGenericParam(v, p) })
}

func (v *defCollector) VisitAssocItem(_ syntax.Visitor, it *syntax.AssocItem, ctxt syntax.AssocCtxt) {
	var ident base.Ident
	var tmpl middle.DefData
	tmpl.Span, tmpl.Node = it.Span, it
	var ns base.Namespace
	switch k := it.Kind.(type) {
	case *syntax.Fn:
		ident, tmpl.Kind, ns = k.Ident, base.DefAssocFn, base.ValueNS
	case *syntax.Delegation:
		ident, tmpl.Kind, ns = k.Ident, base.DefAssocFn, base.ValueNS
	case *syntax.ConstItem:
		ident, tmpl.Kind, ns = k.Ident, base.DefAssocConst, base.ValueNS
	case *syntax.TyAlias:
		ident, tmpl.Kind, ns = k.Ident, base.DefAssocTy, base.TypeNS
	case *syntax.MacCall:
		v.visitMacroInvoc(it.ID)
		v.brgVisitAssocItemMacCall(it, ctxt)
		return
	case *syntax.DelegationMac:
		base.Bugf("resolve: delegation macro reached def collection")
	}
	kind := OwnerImplItem
	if ctxt == syntax.AssocTrait {
		kind = OwnerTraitItem
	}
	v.withOwner(it.ID, ident.Name, tmpl, OwnerInfo{Kind: kind, Assoc: it, AssocCtxt: ctxt, Container: v.container}, func(def base.DefId) {
		v.withParent(def, func() {
			v.brgVisitAssocItem(it, ctxt, ident, ns, def)
			if k, ok := it.Kind.(*syntax.ConstItem); ok && k.Lazy != nil {
				v.noteLazyBody(def, k.Lazy, v.ip, it.ID)
			}
		})
	})
}

func (v *defCollector) VisitPat(_ syntax.Visitor, p *syntax.Pat) {
	if _, ok := p.Kind.(*syntax.MacCall); ok {
		v.visitMacroInvoc(p.ID)
		v.brgVisitInvoc(p.ID)
		return
	}
	syntax.WalkPat(v, p)
}

func (v *defCollector) VisitAnonConst(_ syntax.Visitor, c *syntax.AnonConst) {
	def := v.createDef(c.ID, "", middle.DefData{Kind: base.DefAnonConst, Span: c.Value.Span, Node: c})
	v.withParent(def, func() { syntax.WalkAnonConst(v, c) })
}

func (v *defCollector) VisitExpr(_ syntax.Visitor, e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.MacCall:
		v.visitMacroInvoc(e.ID)
		v.brgVisitInvoc(e.ID)
	case *syntax.Closure, *syntax.ExprGen:
		def := v.createDef(e.ID, "", middle.DefData{Kind: base.DefClosure, Span: e.Span, Node: e})
		v.withParent(def, func() { syntax.WalkExpr(v, e) })
	case *syntax.ExprConstBlock:
		// rustc creates an AnonConst whose anon_const_kind is
		// NonTypeSystemInline; gorustc's definition table names that kind
		// DefInlineConst.
		v.VisitId(v, e.ID)
		for _, a := range e.Attrs {
			v.VisitAttribute(v, a)
		}
		c := k.AnonConst
		def := v.createDef(c.ID, "", middle.DefData{Kind: base.DefInlineConst, Span: c.Value.Span, Node: c})
		v.withParent(def, func() { syntax.WalkAnonConst(v, c) })
	default:
		syntax.WalkExpr(v, e)
	}
}

func (v *defCollector) VisitTy(_ syntax.Visitor, t *syntax.Ty) {
	switch k := t.Kind.(type) {
	case *syntax.MacCall:
		v.visitMacroInvoc(t.ID)
		v.brgVisitInvoc(t.ID)
	case *syntax.TyImplTrait:
		name, ok := v.r.implTraitNames[t.ID]
		if !ok {
			base.Bugf("resolve: `impl Trait` type %d has no recorded name", t.ID)
		}
		var kind base.DefKind
		switch v.ip.ImplTraitContext {
		case ImplTraitUniversal:
			kind = base.DefTyParam
		case ImplTraitExistential:
			kind = base.DefOpaqueTy
		default:
			syntax.WalkTy(v, t)
			return
		}
		def := v.createDef(k.ID, name, middle.DefData{Kind: kind, Span: t.Span, Node: t})
		if kind == base.DefTyParam {
			syntax.WalkTy(v, t)
		} else {
			v.withParent(def, func() { syntax.WalkTy(v, t) })
		}
	default:
		syntax.WalkTy(v, t)
	}
}

// VisitTyPat records the RangeMin/RangeMax constants rustc's lowering
// creates for open pattern-type ranges; they are created at the end of the
// crate's collection so that their disambiguators follow every other anon
// const of the owner, as in rustc.
func (v *defCollector) VisitTyPat(_ syntax.Visitor, p *syntax.TyPattern) {
	if rk, ok := p.Kind.(*syntax.TyPatRange); ok {
		if rk.Start == nil {
			v.r.pendingPatTyConsts = append(v.r.pendingPatTyConsts, pendingSyntheticConst{
				key: syntheticKey{SyntheticPatTyRangeMin, p.ID}, parent: v.ip.OwnerDef, span: rk.EndSpan, expn: v.ps.Expansion})
		}
		if rk.End == nil {
			v.r.pendingPatTyConsts = append(v.r.pendingPatTyConsts, pendingSyntheticConst{
				key: syntheticKey{SyntheticPatTyRangeMax, p.ID}, parent: v.ip.OwnerDef, span: rk.EndSpan, expn: v.ps.Expansion})
		}
	}
	syntax.WalkTyPat(v, p)
}

// Kinds of synthetic constants (values match lower.SyntheticConst).
const (
	SyntheticLegacyConstArg uint8 = iota
	SyntheticConstPathArg
	SyntheticPatTyRangeMin
	SyntheticPatTyRangeMax
)

func (v *defCollector) VisitStmt(_ syntax.Visitor, s *syntax.Stmt) {
	switch s.Kind.(type) {
	case *syntax.MacCallStmt:
		v.brgVisitMacCallInModule(s.ID)
		v.visitMacroInvoc(s.ID)
	case *syntax.Local:
		v.withImplTrait(ImplTraitInBinding, func() { syntax.WalkStmt(v, s) })
	default:
		syntax.WalkStmt(v, s)
	}
}

func (v *defCollector) VisitArm(_ syntax.Visitor, a *syntax.Arm) {
	if a.IsPlaceholder {
		v.visitMacroInvoc(a.ID)
		v.brgVisitInvoc(a.ID)
		return
	}
	syntax.WalkArm(v, a)
}

func (v *defCollector) VisitExprField(_ syntax.Visitor, f *syntax.ExprField) {
	if f.IsPlaceholder {
		v.visitMacroInvoc(f.ID)
		v.brgVisitInvoc(f.ID)
		return
	}
	syntax.WalkExprField(v, f)
}

func (v *defCollector) VisitPatField(_ syntax.Visitor, f *syntax.PatField) {
	if f.IsPlaceholder {
		v.visitMacroInvoc(f.ID)
		v.brgVisitInvoc(f.ID)
		return
	}
	syntax.WalkPatField(v, f)
}

func (v *defCollector) VisitParam(_ syntax.Visitor, p *syntax.Param) {
	if p.IsPlaceholder {
		v.visitMacroInvoc(p.ID)
		v.brgVisitInvoc(p.ID)
		return
	}
	if id, ok := p.ConstParamIdent(); ok {
		v.createDef(p.ID, id.Name, middle.DefData{Kind: base.DefConstParam, Span: id.Span, Node: p})
	}
	v.withImplTrait(ImplTraitUniversal, func() { syntax.WalkParam(v, p) })
}

// VisitFieldDef is reached only for a single field after expanding an
// attribute on it.
func (v *defCollector) VisitFieldDef(_ syntax.Visitor, f *syntax.FieldDef) { v.collectField(f, -1) }

func (v *defCollector) VisitCrate(_ syntax.Visitor, c *syntax.Crate) {
	if c.IsPlaceholder {
		v.visitMacroInvoc(c.ID)
		v.brgVisitInvocInModule(c.ID)
		return
	}
	for _, it := range c.Items {
		v.VisitItem(v, it)
	}
	for _, a := range c.Attrs {
		v.VisitAttribute(v, a)
	}
	v.containsMacroUse(c.Attrs)
}

// VisitPath records the crates of extern prelude entries named by the
// first segment of a path outside attributes: late resolution will load
// them (see postprocessLoads).
func (v *defCollector) VisitPath(_ syntax.Visitor, p *syntax.Path) {
	if !v.ip.InAttr {
		segs := p.Segments
		if len(segs) > 0 && segs[0].Ident.Name == syntax.KwPathRoot {
			segs = segs[1:]
		}
		if len(segs) > 0 {
			v.r.notePathHead(segs[0].Ident.Name)
		}
	}
	syntax.WalkPath(v, p)
}

func (v *defCollector) VisitAttribute(_ syntax.Visitor, a *syntax.Attribute) {
	old := v.ip.InAttr
	v.ip.InAttr = true
	syntax.WalkAttribute(v, a)
	v.ip.InAttr = old
}

func (v *defCollector) VisitInlineAsm(_ syntax.Visitor, a *syntax.InlineAsm) {
	for i := range a.Operands {
		op := &a.Operands[i]
		switch op.Kind {
		case syntax.AsmOperandIn, syntax.AsmOperandInOut:
			v.VisitExpr(v, op.Expr)
		case syntax.AsmOperandOut:
			if op.Expr != nil {
				v.VisitExpr(v, op.Expr)
			}
		case syntax.AsmOperandSplitInOut:
			v.VisitExpr(v, op.Expr)
			if op.OutExpr != nil {
				v.VisitExpr(v, op.OutExpr)
			}
		case syntax.AsmOperandConst:
			// Lowered as an inline const block (rustc lower_const_block,
			// anon_const_kind NonTypeSystemInline): DefInlineConst.
			c := op.AnonConst
			def := v.createDef(c.ID, "", middle.DefData{Kind: base.DefInlineConst, Span: c.Value.Span, Node: c})
			v.withParent(def, func() { syntax.WalkAnonConst(v, c) })
		case syntax.AsmOperandSym:
			v.VisitInlineAsmSym(v, op.Sym)
		case syntax.AsmOperandLabel:
			v.VisitBlock(v, op.Block)
		}
	}
}

// createPendingSyntheticConsts creates the deferred synthetic constants.
func (r *Resolver) createPendingSyntheticConsts() {
	for _, p := range r.pendingPatTyConsts {
		def := r.createDefIn(p.parent, syntax.DummyNodeId, "", middle.DefData{Kind: base.DefAnonConst, Span: p.span}, p.expn)
		r.syntheticConsts[p.key] = def
	}
	r.pendingPatTyConsts = nil
}

// SyntheticDefId returns a synthetic constant created ahead of lowering
// (pattern-type range bounds).
func (r *Resolver) SyntheticDefId(kind uint8, id syntax.NodeId) (base.DefId, bool) {
	d, ok := r.syntheticConsts[syntheticKey{kind, id}]
	return d, ok
}
