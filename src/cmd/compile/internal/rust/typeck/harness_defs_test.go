package typeck

// The definition half of the test front end: dense NodeId assignment and a
// test-side port of rustc_resolve/src/def_collector.rs (mirroring package
// resolve's defcollector.go without macro and reduced-graph handling).

import (
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// idAssigner gives every NodeId of the crate a dense id; the crate root
// gets syntax.CrateNodeId.
type idAssigner struct {
	syntax.DefaultMutVisitor
	next syntax.NodeId
}

func (a *idAssigner) VisitId(_ syntax.MutVisitor, id *syntax.NodeId) {
	*id = a.next
	a.next++
}

// assignNodeIds numbers the crate's nodes and returns the number of ids
// used (one past the largest).
func assignNodeIds(c *syntax.Crate) syntax.NodeId {
	a := &idAssigner{next: syntax.CrateNodeId}
	a.VisitCrate(a, c)
	return a.next
}

// implTraitCtx is rustc's ImplTraitContext.
type implTraitCtx uint8

const (
	itExistential implTraitCtx = iota
	itUniversal
	itInBinding
)

// defCollector creates every DefId of a test crate (rustc DefCollector).
type defCollector struct {
	syntax.DefaultVisitor
	c         *testCrate
	parent    base.DefId
	implTrait implTraitCtx
	edition   syntax.EditionFunc
}

func defPathDataOf(kind base.DefKind, name string) ty.DefPathData {
	switch kind {
	case base.DefMod, base.DefStruct, base.DefUnion, base.DefEnum, base.DefVariant, base.DefTrait,
		base.DefTyAlias, base.DefForeignTy, base.DefTraitAlias, base.DefTyParam, base.DefExternCrate, base.DefAssocTy:
		return ty.DefPathData{Kind: ty.DPTypeNs, Name: name}
	case base.DefFn, base.DefConst, base.DefConstParam, base.DefStatic, base.DefAssocFn, base.DefAssocConst, base.DefField:
		return ty.DefPathData{Kind: ty.DPValueNs, Name: name}
	case base.DefMacro:
		return ty.DefPathData{Kind: ty.DPMacroNs, Name: name}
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
	}
	base.Bugf("harness: no def path data for %v", kind)
	return ty.DefPathData{}
}

func (v *defCollector) createDef(id syntax.NodeId, name string, tmpl middle.DefData) base.DefId {
	c := v.c
	def := c.tcx.CreateDef(v.parent, defPathDataOf(tmpl.Kind, name), tmpl)
	if id != syntax.DummyNodeId {
		if _, dup := c.nodeDef[id]; dup {
			c.t.Fatalf("harness: NodeId %d defined twice", id)
		}
		c.nodeDef[id] = def
	}
	c.defOrder = append(c.defOrder, def)
	return def
}

func (v *defCollector) withParent(parent base.DefId, f func()) {
	old := v.parent
	v.parent = parent
	f()
	v.parent = old
}

func (v *defCollector) withImplTrait(it implTraitCtx, f func()) {
	old := v.implTrait
	v.implTrait = it
	f()
	v.implTrait = old
}

// owner records the AST of a HIR owner and its attributes.
func (v *defCollector) owner(def base.DefId, o lower.AstOwner, attrs []*syntax.Attribute) {
	v.c.owners[def] = o
	v.setAttrs(def, attrs)
}

func (v *defCollector) setAttrs(def base.DefId, attrs []*syntax.Attribute) {
	if len(attrs) > 0 {
		v.c.attrs[def] = attrs
	}
}

func (v *defCollector) fatalMacro(sp base.Span) {
	v.c.t.Fatalf("harness: macro invocations are not supported (at %s)", v.c.loc(sp))
}

func ctorKindOf(d *syntax.VariantData) base.CtorKind {
	if d.Kind == syntax.VariantTuple {
		return base.CtorFn
	}
	return base.CtorConst
}

func (v *defCollector) VisitCrate(_ syntax.Visitor, c *syntax.Crate) {
	for _, it := range c.Items {
		v.VisitItem(v, it)
	}
}

func (v *defCollector) VisitItem(_ syntax.Visitor, it *syntax.Item) {
	var tmpl middle.DefData
	tmpl.Span, tmpl.Node = it.Span, it
	switch k := it.Kind.(type) {
	case *syntax.Impl:
		tmpl.Kind, tmpl.ImplOfTrait = base.DefImpl, k.OfTrait != nil
	case *syntax.ForeignMod:
		tmpl.Kind = base.DefForeignMod
	case *syntax.ItemMod:
		tmpl.Kind = base.DefMod
		if !k.Inline {
			v.c.t.Fatalf("harness: out-of-line module %s is not supported", k.Ident.Name)
		}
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
		v.c.t.Fatalf("harness: extern crate is not supported")
	case *syntax.TyAlias:
		tmpl.Kind = base.DefTyAlias
	case *syntax.StaticItem:
		tmpl.Kind, tmpl.StaticMut = base.DefStatic, k.Mutability == syntax.MutMut
	case *syntax.ConstItem, *syntax.ConstBlockItem:
		tmpl.Kind = base.DefConst
	case *syntax.Fn:
		tmpl.Kind = base.DefFn
	case *syntax.InlineAsm:
		tmpl.Kind = base.DefGlobalAsm
	case *syntax.ItemUse:
		tmpl.Kind = base.DefUse
		def := v.createDef(it.ID, "", tmpl)
		v.owner(def, lower.AstOwner{Kind: lower.AstOwnerItem, Item: it}, it.Attrs)
		v.c.vis[def] = v.c.astVisibility(&it.Vis, v.c.moduleOf(v.parent))
		v.withParent(def, func() { v.collectUseTree(&k.Tree) })
		return
	case *syntax.MacCall, *syntax.ItemMacroDef, *syntax.DelegationMac, *syntax.Delegation:
		v.fatalMacro(it.Span)
	default:
		v.c.t.Fatalf("harness: unsupported item kind %T", k)
	}
	name := ""
	if id, ok := syntax.ItemIdent(it.Kind); ok {
		name = id.Name
	}
	mod := v.c.moduleOf(v.parent)
	def := v.createDef(it.ID, name, tmpl)
	v.owner(def, lower.AstOwner{Kind: lower.AstOwnerItem, Item: it}, it.Attrs)
	v.c.vis[def] = v.c.astVisibility(&it.Vis, mod)
	v.withParent(def, func() {
		v.withImplTrait(itExistential, func() {
			switch k := it.Kind.(type) {
			case *syntax.ItemMod:
				for _, sub := range k.Items {
					v.VisitItem(v, sub)
				}
				return
			case *syntax.ItemStruct:
				if k.Data.Kind != syntax.VariantStruct {
					ctor := v.createDef(k.Data.CtorID, "", middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfStruct,
						CtorKind: ctorKindOf(&k.Data), Span: it.Span, Node: &k.Data})
					v.c.vis[ctor] = v.c.vis[def]
				}
			case *syntax.ForeignMod:
				for _, fi := range k.Items {
					v.VisitForeignItem(v, fi)
				}
				return
			}
			syntax.WalkItem(v, it)
		})
	})
}

// collectUseTree creates the definitions of nested use trees.
func (v *defCollector) collectUseTree(t *syntax.UseTree) {
	for i := range t.Nested {
		n := &t.Nested[i]
		def := v.createDef(n.ID, "", middle.DefData{Kind: base.DefUse, Span: n.Tree.Prefix.Span, Node: &n.Tree})
		v.withParent(def, func() { v.collectUseTree(&n.Tree) })
	}
}

func (v *defCollector) VisitFn(_ syntax.Visitor, fk syntax.FnKind, attrs []*syntax.Attribute, span base.Span, id syntax.NodeId) {
	switch {
	case fk.Kind == syntax.FnKindFn && fk.Fn.Sig.Header.CoroutineMarker != nil && fk.Ctxt.Kind != syntax.FnCtxtForeign:
		f := fk.Fn
		cm := f.Sig.Header.CoroutineMarker
		v.VisitFnHeader(v, &f.Sig.Header)
		v.VisitGenerics(v, &f.Generics)
		for _, p := range f.Sig.Decl.Inputs {
			v.VisitParam(v, p)
		}
		ret := v.createDef(cm.ReturnImplTraitID, "", middle.DefData{Kind: base.DefOpaqueTy, Span: cm.Span, Node: cm})
		v.withParent(ret, func() { v.VisitFnRetTy(v, &f.Sig.Decl.Output) })
		if f.Body != nil {
			cl := v.createDef(cm.ClosureID, "", middle.DefData{Kind: base.DefClosure, Span: span, Node: cm})
			v.withParent(cl, func() { v.VisitBlock(v, f.Body) })
		}
	case fk.Kind == syntax.FnKindClosure && fk.Closure.CoroutineMarker != nil:
		c := fk.Closure
		v.VisitClosureBinder(v, &c.Binder)
		syntax.WalkFnDecl(v, c.FnDecl)
		cl := v.createDef(c.CoroutineMarker.ClosureID, "", middle.DefData{Kind: base.DefClosure, Span: span, Node: c.CoroutineMarker})
		v.withParent(cl, func() { v.VisitExpr(v, c.Body) })
	default:
		syntax.WalkFn(v, fk)
	}
}

func (v *defCollector) VisitForeignItem(_ syntax.Visitor, fi *syntax.ForeignItem) {
	var tmpl middle.DefData
	tmpl.Span, tmpl.Node = fi.Span, fi
	var ident base.Ident
	switch k := fi.Kind.(type) {
	case *syntax.StaticItem:
		ident = k.Ident
		tmpl.Kind, tmpl.StaticMut = base.DefStatic, k.Mutability == syntax.MutMut
	case *syntax.Fn:
		ident, tmpl.Kind = k.Ident, base.DefFn
	case *syntax.TyAlias:
		ident, tmpl.Kind = k.Ident, base.DefForeignTy
	default:
		v.fatalMacro(fi.Span)
	}
	mod := v.c.moduleOf(v.parent)
	def := v.createDef(fi.ID, ident.Name, tmpl)
	v.owner(def, lower.AstOwner{Kind: lower.AstOwnerForeignItem, Foreign: fi}, fi.Attrs)
	v.c.vis[def] = v.c.astVisibility(&fi.Vis, mod)
	v.withParent(def, func() { syntax.WalkForeignItem(v, fi) })
}

func (v *defCollector) VisitVariant(_ syntax.Visitor, vr *syntax.Variant) {
	def := v.createDef(vr.ID, vr.Ident.Name, middle.DefData{Kind: base.DefVariant, Span: vr.Span, Node: vr})
	v.setAttrs(def, vr.Attrs)
	v.c.vis[def] = ty.VisPublic
	v.withParent(def, func() {
		if vr.Data.Kind != syntax.VariantStruct {
			ctor := v.createDef(vr.Data.CtorID, "", middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfVariant,
				CtorKind: ctorKindOf(&vr.Data), Span: vr.Span, Node: &vr.Data})
			v.c.vis[ctor] = ty.VisPublic
		}
		syntax.WalkVariant(v, vr)
	})
}

func (v *defCollector) VisitVariantData(_ syntax.Visitor, d *syntax.VariantData) {
	for i, f := range d.Fields {
		name := f.Ident.Name
		if name == "" {
			name = strconv.Itoa(i)
		}
		mod := v.c.moduleOf(v.parent)
		def := v.createDef(f.ID, name, middle.DefData{Kind: base.DefField, Span: f.Span, Node: f})
		v.setAttrs(def, f.Attrs)
		if v.c.tcx.DefKind(v.parent) == base.DefVariant {
			v.c.vis[def] = ty.VisPublic
		} else {
			v.c.vis[def] = v.c.astVisibility(&f.Vis, mod)
		}
		v.withParent(def, func() { syntax.WalkFieldDef(v, f) })
	}
}

func (v *defCollector) VisitGenericParam(_ syntax.Visitor, p *syntax.GenericParam) {
	switch p.Kind.(type) {
	case *syntax.GenericParamType:
		def := v.createDef(p.ID, p.Ident.Name, middle.DefData{Kind: base.DefTyParam, Span: p.Ident.Span, Node: p})
		v.setAttrs(def, p.Attrs)
	case *syntax.GenericParamConst:
		def := v.createDef(p.ID, p.Ident.Name, middle.DefData{Kind: base.DefConstParam, Span: p.Ident.Span, Node: p})
		v.setAttrs(def, p.Attrs)
	}
	// Lifetime parameters get no definition: lifetimes are erased.
	v.withImplTrait(itUniversal, func() { syntax.WalkGenericParam(v, p) })
}

func (v *defCollector) VisitAssocItem(_ syntax.Visitor, it *syntax.AssocItem, ctxt syntax.AssocCtxt) {
	var ident base.Ident
	var tmpl middle.DefData
	tmpl.Span, tmpl.Node = it.Span, it
	switch k := it.Kind.(type) {
	case *syntax.Fn:
		ident, tmpl.Kind = k.Ident, base.DefAssocFn
	case *syntax.ConstItem:
		ident, tmpl.Kind = k.Ident, base.DefAssocConst
	case *syntax.TyAlias:
		ident, tmpl.Kind = k.Ident, base.DefAssocTy
	default:
		v.fatalMacro(it.Span)
	}
	kind := lower.AstOwnerImplItem
	if ctxt == syntax.AssocTrait {
		kind = lower.AstOwnerTraitItem
	}
	mod := v.c.moduleOf(v.parent)
	def := v.createDef(it.ID, ident.Name, tmpl)
	v.owner(def, lower.AstOwner{Kind: kind, Assoc: it}, it.Attrs)
	if ctxt == syntax.AssocInherentImpl {
		v.c.vis[def] = v.c.astVisibility(&it.Vis, mod)
	} else {
		v.c.vis[def] = ty.VisPublic
	}
	v.withParent(def, func() { syntax.WalkAssocItem(v, it, ctxt) })
}

func (v *defCollector) VisitPat(_ syntax.Visitor, p *syntax.Pat) {
	if _, ok := p.Kind.(*syntax.MacCall); ok {
		v.fatalMacro(p.Span)
	}
	syntax.WalkPat(v, p)
}

func (v *defCollector) VisitAnonConst(_ syntax.Visitor, c *syntax.AnonConst) {
	def := v.createDef(c.ID, "", middle.DefData{Kind: base.DefAnonConst, Span: c.Value.Span, Node: c})
	v.withParent(def, func() { syntax.WalkAnonConst(v, c) })
}

func (v *defCollector) VisitExpr(_ syntax.Visitor, e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.MacCall, *syntax.FormatArgs:
		v.fatalMacro(e.Span)
	case *syntax.Closure, *syntax.ExprGen:
		def := v.createDef(e.ID, "", middle.DefData{Kind: base.DefClosure, Span: e.Span, Node: e})
		v.withParent(def, func() { syntax.WalkExpr(v, e) })
	case *syntax.ExprConstBlock:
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
		v.fatalMacro(t.Span)
	case *syntax.TyImplTrait:
		var kind base.DefKind
		switch v.implTrait {
		case itUniversal:
			kind = base.DefTyParam
		case itExistential:
			kind = base.DefOpaqueTy
		default:
			syntax.WalkTy(v, t)
			return
		}
		// rustc names the definition after the pre-expansion type text.
		name := strings.ReplaceAll(syntax.TyToString(t, v.edition), "\n", " ")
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

func (v *defCollector) VisitTyPat(_ syntax.Visitor, p *syntax.TyPattern) {
	if rk, ok := p.Kind.(*syntax.TyPatRange); ok && (rk.Start == nil || rk.End == nil) {
		v.c.t.Fatalf("harness: open pattern-type ranges are not supported")
	}
	syntax.WalkTyPat(v, p)
}

func (v *defCollector) VisitStmt(_ syntax.Visitor, s *syntax.Stmt) {
	switch s.Kind.(type) {
	case *syntax.MacCallStmt:
		v.fatalMacro(s.Span)
	case *syntax.Local:
		v.withImplTrait(itInBinding, func() { syntax.WalkStmt(v, s) })
	default:
		syntax.WalkStmt(v, s)
	}
}

func (v *defCollector) VisitParam(_ syntax.Visitor, p *syntax.Param) {
	if id, ok := p.ConstParamIdent(); ok {
		v.createDef(p.ID, id.Name, middle.DefData{Kind: base.DefConstParam, Span: id.Span, Node: p})
	}
	v.withImplTrait(itUniversal, func() { syntax.WalkParam(v, p) })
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
			c := op.AnonConst
			def := v.createDef(c.ID, "", middle.DefData{Kind: base.DefAnonConst, Span: c.Value.Span, Node: c})
			v.withParent(def, func() { syntax.WalkAnonConst(v, c) })
		case syntax.AsmOperandSym:
			v.VisitInlineAsmSym(v, op.Sym)
		case syntax.AsmOperandLabel:
			v.VisitBlock(v, op.Block)
		}
	}
}
