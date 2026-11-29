package resolve

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// itemCollector computes ModuleItems from the expanded AST, visiting nodes
// in the order rustc's ItemCollector visits the corresponding HIR.
type itemCollector struct {
	syntax.DefaultVisitor
	tcx   *middle.Ctxt
	r     *Resolver
	crate bool
	out   *middle.ModuleItems
	inMod bool // the module being collected has been entered
	// owner is the HIR owner being visited.
	owner base.DefId
	// alwaysAnon marks AnonConsts lowered as anon consts whatever their
	// shape (discriminants, field defaults, asm const operands); the
	// others are const arguments.
	alwaysAnon map[*syntax.AnonConst]bool
	// itemsOnly skips everything but the item lists (no late resolution
	// of owners for anon consts).
	itemsOnly bool
	// inlineAsmConst marks asm const operands (inline consts).
	inlineAsmConst map[*syntax.AnonConst]bool
	// forced visits every lazy body (forcing it); otherwise only the
	// bodies forced during the eager phase are visited.
	forced bool
}

// lazyUnit returns the unit of def's own lazy body if the walk visits it.
func (c *itemCollector) lazyUnit(def base.DefId) *BodyUnit {
	u := c.r.unitOf.get(def.Index)
	if u == nil || u.Owner != def {
		return nil
	}
	if c.forced {
		c.r.force(c.tcx, u)
		return u
	}
	if u.eager {
		return u
	}
	return nil
}

// visitLazyInit visits the forced initializer of const/static def.
func (c *itemCollector) visitLazyInit(def base.DefId, lazy *syntax.LazyBody) {
	if lazy == nil {
		return
	}
	if u := c.lazyUnit(def); u != nil {
		c.VisitExpr(c, u.Expr)
	}
}

// withOwner visits f with owner as the current HIR owner.
func (c *itemCollector) withOwner(owner base.DefId, f func()) {
	saved := c.owner
	c.owner = owner
	f()
	c.owner = saved
}

func (c *itemCollector) markAnon(a *syntax.AnonConst) {
	if c.alwaysAnon == nil {
		c.alwaysAnon = map[*syntax.AnonConst]bool{}
	}
	c.alwaysAnon[a] = true
}

// isDirectConstParamArg reports a const argument AST lowering turns into
// a const-parameter path instead of an anon const (lower
// lowerAnonConstToConstArg): at most one block around a single argless
// identifier path resolving to a const parameter. Its DefId exists (as in
// rustc) but owns no body.
func (c *itemCollector) isDirectConstParamArg(a *syntax.AnonConst) bool {
	if c.itemsOnly {
		return false
	}
	if c.alwaysAnon[a] {
		return false
	}
	e := a.Value.MaybeUnwrapBlock()
	p, ok := e.Kind.(*syntax.ExprPath)
	if !ok || p.QSelf != nil || !p.Path.IsSingleArglessIdent() {
		return false
	}
	pr, ok := c.r.lateOwner(c.tcx, c.owner).PartialRes(e.ID)
	return ok && pr.UnresolvedSegments == 0 && pr.Base.R.IsDef(base.DefConstParam)
}

func (c *itemCollector) VisitVariant(_ syntax.Visitor, vr *syntax.Variant) {
	if vr.DisrExpr != nil {
		c.markAnon(vr.DisrExpr)
	}
	syntax.WalkVariant(c, vr)
}

func (c *itemCollector) VisitFieldDef(_ syntax.Visitor, f *syntax.FieldDef) {
	if f.Extras != nil && f.Extras.Default != nil {
		c.markAnon(f.Extras.Default)
	}
	syntax.WalkFieldDef(c, f)
}

// VisitInlineAsm records asm const operands, which lower to inline const
// blocks (rustc visit_inline_const: body owner and nested body).
func (c *itemCollector) VisitInlineAsm(_ syntax.Visitor, a *syntax.InlineAsm) {
	for i := range a.Operands {
		if op := &a.Operands[i]; op.Kind == syntax.AsmOperandConst {
			c.markAnon(op.AnonConst)
			if c.inlineAsmConst == nil {
				c.inlineAsmConst = map[*syntax.AnonConst]bool{}
			}
			c.inlineAsmConst[op.AnonConst] = true
		}
	}
	syntax.WalkInlineAsm(c, a)
}

func (c *itemCollector) def(id syntax.NodeId) base.DefId { return c.r.LocalDefIdIn(c.owner, id) }

func (c *itemCollector) VisitItem(_ syntax.Visitor, it *syntax.Item) {
	if _, ok := it.Kind.(*syntax.MacCall); ok {
		return
	}
	def := c.def(it.ID)
	switch k := it.Kind.(type) {
	case *syntax.Fn:
		// A free fn always gets a body: body-less `#[rustc_intrinsic]`
		// fns a fake `loop {}` (rustc lower_maybe_coroutine_body).
		c.out.BodyOwners = append(c.out.BodyOwners, def)
		if k.EiiImpl != nil {
			c.out.Eiis = append(c.out.Eiis, def)
		}
	case *syntax.ConstItem:
		if k.Body != nil || k.Lazy != nil {
			c.out.BodyOwners = append(c.out.BodyOwners, def)
		}
	case *syntax.StaticItem:
		if k.Expr != nil || k.Lazy != nil {
			c.out.BodyOwners = append(c.out.BodyOwners, def)
		}
		if k.EiiImpl != nil {
			c.out.Eiis = append(c.out.Eiis, def)
		}
	case *syntax.ConstBlockItem, *syntax.InlineAsm:
		c.out.BodyOwners = append(c.out.BodyOwners, def)
	}
	c.out.FreeItems = append(c.out.FreeItems, def)
	if m, ok := it.Kind.(*syntax.ItemMod); ok {
		c.out.Submodules = append(c.out.Submodules, def)
		if c.crate {
			for _, sub := range m.Items {
				c.VisitItem(c, sub)
			}
		}
		return
	}
	c.withOwner(def, func() {
		syntax.WalkItem(c, it)
		switch k := it.Kind.(type) {
		case *syntax.ConstItem:
			c.visitLazyInit(def, k.Lazy)
		case *syntax.StaticItem:
			c.visitLazyInit(def, k.Lazy)
		}
	})
}

func (c *itemCollector) VisitAssocItem(_ syntax.Visitor, it *syntax.AssocItem, ctxt syntax.AssocCtxt) {
	if _, ok := it.Kind.(*syntax.MacCall); ok {
		return
	}
	def := c.def(it.ID)
	switch k := it.Kind.(type) {
	case *syntax.Fn:
		// Impl fns always get a body (rustc lower_maybe_coroutine_body).
		if k.Body != nil || k.Lazy != nil || ctxt != syntax.AssocTrait {
			c.out.BodyOwners = append(c.out.BodyOwners, def)
		}
	case *syntax.ConstItem:
		if k.Body != nil || k.Lazy != nil {
			c.out.BodyOwners = append(c.out.BodyOwners, def)
		}
	case *syntax.Delegation:
		c.out.BodyOwners = append(c.out.BodyOwners, def)
	}
	if ctxt == syntax.AssocTrait {
		c.out.TraitItems = append(c.out.TraitItems, def)
	} else {
		c.out.ImplItems = append(c.out.ImplItems, def)
	}
	c.withOwner(def, func() {
		syntax.WalkAssocItem(c, it, ctxt)
		if k, ok := it.Kind.(*syntax.ConstItem); ok {
			c.visitLazyInit(def, k.Lazy)
		}
	})
}

func (c *itemCollector) VisitForeignItem(_ syntax.Visitor, it *syntax.ForeignItem) {
	if _, ok := it.Kind.(*syntax.MacCall); ok {
		return
	}
	def := c.def(it.ID)
	c.out.ForeignItems = append(c.out.ForeignItems, def)
	c.withOwner(def, func() { syntax.WalkForeignItem(c, it) })
}

func (c *itemCollector) VisitFn(_ syntax.Visitor, fk syntax.FnKind, attrs []*syntax.Attribute, sp base.Span, id syntax.NodeId) {
	if fk.Kind == syntax.FnKindFn && fk.Fn.Sig.Header.CoroutineMarker != nil && fk.Ctxt.Kind != syntax.FnCtxtForeign {
		f := fk.Fn
		cm := f.Sig.Header.CoroutineMarker
		c.VisitGenerics(c, &f.Generics)
		for _, p := range f.Sig.Decl.Inputs {
			c.VisitParam(c, p)
		}
		c.out.Opaques = append(c.out.Opaques, c.def(cm.ReturnImplTraitID))
		c.VisitFnRetTy(c, &f.Sig.Decl.Output)
		if f.Contract != nil {
			c.VisitContract(c, f.Contract)
		}
		if f.Body != nil || f.Lazy != nil {
			cl := c.def(cm.ClosureID)
			c.out.BodyOwners = append(c.out.BodyOwners, cl)
			c.out.NestedBodies = append(c.out.NestedBodies, cl)
			if f.Body != nil {
				c.VisitBlock(c, f.Body)
			} else if u := c.lazyUnit(c.owner); u != nil {
				c.VisitBlock(c, u.Block)
			}
		}
		return
	}
	if fk.Kind == syntax.FnKindClosure && fk.Closure.CoroutineMarker != nil {
		cl := fk.Closure
		c.VisitClosureBinder(c, &cl.Binder)
		syntax.WalkFnDecl(c, cl.FnDecl)
		inner := c.def(cl.CoroutineMarker.ClosureID)
		c.out.BodyOwners = append(c.out.BodyOwners, inner)
		c.out.NestedBodies = append(c.out.NestedBodies, inner)
		c.VisitExpr(c, cl.Body)
		return
	}
	syntax.WalkFn(c, fk)
	if fk.Kind == syntax.FnKindFn && fk.Fn.Lazy != nil {
		if u := c.lazyUnit(c.owner); u != nil {
			c.VisitBlock(c, u.Block)
		}
	}
}

func (c *itemCollector) VisitAnonConst(_ syntax.Visitor, a *syntax.AnonConst) {
	if c.inlineAsmConst[a] {
		d := c.def(a.ID)
		c.out.BodyOwners = append(c.out.BodyOwners, d)
		c.out.NestedBodies = append(c.out.NestedBodies, d)
		syntax.WalkAnonConst(c, a)
		return
	}
	if !c.isDirectConstParamArg(a) {
		c.out.BodyOwners = append(c.out.BodyOwners, c.def(a.ID))
	}
	syntax.WalkAnonConst(c, a)
}

// syntheticConst returns the anon const late resolution created for node
// id (resolving the owner if needed): rustc's lowering creates these for
// type arguments resolving to values and for legacy const generic
// arguments, and its ItemCollector lists them where HIR has them.
func (c *itemCollector) syntheticConst(kind lower.SyntheticConst, id syntax.NodeId) (base.DefId, bool) {
	if c.itemsOnly {
		return base.NoDef, false
	}
	c.r.lateOwner(c.tcx, c.owner)
	return c.r.LookupSyntheticConstIn(c.owner, uint8(kind), id)
}

// VisitGenericArg records the anon const of a type argument that lowers
// to a const argument (lower_const_path_to_const_arg).
func (c *itemCollector) VisitGenericArg(_ syntax.Visitor, a syntax.GenericArg) {
	if t, ok := a.(*syntax.Ty); ok {
		if p, ok := t.Kind.(*syntax.TyPath); ok && p.QSelf == nil && p.Path.IsSingleArglessIdent() {
			if d, ok := c.syntheticConst(lower.SyntheticConstPathArg, t.ID); ok {
				c.out.BodyOwners = append(c.out.BodyOwners, d)
			}
		}
	}
	syntax.WalkGenericArg(c, a)
}

// VisitLocal follows HIR's walk_local order: init, pattern, else, type.
func (c *itemCollector) VisitLocal(_ syntax.Visitor, l *syntax.Local) {
	if l.Init != nil {
		c.VisitExpr(c, l.Init)
	}
	c.VisitPat(c, l.Pat)
	if l.Else != nil {
		c.VisitBlock(c, l.Else)
	}
	if l.Ty != nil {
		c.VisitTy(c, l.Ty)
	}
}

func (c *itemCollector) VisitExpr(_ syntax.Visitor, e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.ExprCall:
		// Legacy const generic arguments become anon consts in the
		// callee path's generic args: HIR visits them with the callee,
		// before the remaining arguments.
		c.VisitExpr(c, k.Func)
		if p, ok := k.Func.Kind.(*syntax.ExprPath); ok && p.QSelf == nil && p.Path.Segments[len(p.Path.Segments)-1].Args == nil {
			for _, a := range k.Args {
				if d, ok := c.syntheticConst(lower.SyntheticLegacyConstArg, a.ID); ok {
					c.out.BodyOwners = append(c.out.BodyOwners, d)
				}
			}
		}
		for _, a := range k.Args {
			c.VisitExpr(c, a)
		}
		return
	case *syntax.MethodCall:
		// HIR order: segment (generic args), receiver, arguments.
		c.VisitPathSegment(c, &k.Seg)
		c.VisitExpr(c, k.Receiver)
		for _, a := range k.Args {
			c.VisitExpr(c, a)
		}
		return
	case *syntax.ExprLet:
		// HIR walk_let_expr: init, then pattern.
		c.VisitExpr(c, k.Expr)
		c.VisitPat(c, k.Pat)
		return
	case *syntax.Closure, *syntax.ExprGen:
		d := c.def(e.ID)
		c.out.BodyOwners = append(c.out.BodyOwners, d)
		c.out.NestedBodies = append(c.out.NestedBodies, d)
	case *syntax.ExprConstBlock:
		d := c.def(k.AnonConst.ID)
		c.out.BodyOwners = append(c.out.BodyOwners, d)
		c.out.NestedBodies = append(c.out.NestedBodies, d)
		syntax.WalkExpr(&inlineConstSkipper{c}, e)
		return
	}
	syntax.WalkExpr(c, e)
}

// inlineConstSkipper walks an inline const expression without recording
// its AnonConst as a plain anon const.
type inlineConstSkipper struct{ *itemCollector }

func (s *inlineConstSkipper) VisitAnonConst(_ syntax.Visitor, a *syntax.AnonConst) {
	syntax.WalkAnonConst(s.itemCollector, a)
}

func (c *itemCollector) VisitTy(_ syntax.Visitor, t *syntax.Ty) {
	if k, ok := t.Kind.(*syntax.TyImplTrait); ok {
		if d, ok := c.r.OptLocalDefIdIn(c.owner, k.ID); ok && c.r.tcx.DefKind(d) == base.DefOpaqueTy {
			c.out.Opaques = append(c.out.Opaques, d)
		}
	}
	syntax.WalkTy(c, t)
}

func (c *itemCollector) VisitTyPat(_ syntax.Visitor, p *syntax.TyPattern) {
	if rk, ok := p.Kind.(*syntax.TyPatRange); ok {
		if rk.Start == nil {
			if d, ok := c.r.SyntheticDefIdIn(c.owner, SyntheticPatTyRangeMin, p.ID); ok {
				c.out.BodyOwners = append(c.out.BodyOwners, d)
			}
		}
		if rk.Start != nil {
			c.VisitAnonConst(c, rk.Start)
		}
		if rk.End != nil {
			c.VisitAnonConst(c, rk.End)
		} else if d, ok := c.r.SyntheticDefIdIn(c.owner, SyntheticPatTyRangeMax, p.ID); ok {
			c.out.BodyOwners = append(c.out.BodyOwners, d)
		}
		return
	}
	syntax.WalkTyPat(c, p)
}

// Inert positions: no definitions inside attributes or macro calls.
func (c *itemCollector) VisitAttribute(syntax.Visitor, *syntax.Attribute) {}
func (c *itemCollector) VisitMacCall(syntax.Visitor, *syntax.MacCall)     {}

// crateItems computes hir_crate_items for the crate.
func (r *Resolver) crateItems(tcx *middle.Ctxt, forced bool) *middle.ModuleItems {
	root := middle.CrateRoot(r.Krate)
	out := &middle.ModuleItems{CrateRoot: root, Submodules: []base.DefId{root}}
	c := &itemCollector{tcx: tcx, r: r, crate: true, out: out, owner: root, forced: forced}
	for _, it := range r.AST.Items {
		c.VisitItem(c, it)
	}
	return out
}

// freeItemsOrder returns the crate's free items in hir_crate_items order
// without resolving any owner.
func (r *Resolver) freeItemsOrder(tcx *middle.Ctxt) []base.DefId {
	root := middle.CrateRoot(r.Krate)
	out := &middle.ModuleItems{CrateRoot: root}
	c := &itemCollector{tcx: tcx, r: r, crate: true, out: out, owner: root, itemsOnly: true}
	for _, it := range r.AST.Items {
		c.VisitItem(c, it)
	}
	return out.FreeItems
}

// moduleItems computes hir_module_items for module mod.
func (r *Resolver) moduleItems(tcx *middle.Ctxt, mod base.DefId) *middle.ModuleItems {
	var items []*syntax.Item
	if mod.Index == 0 {
		items = r.AST.Items
	} else {
		o := r.Owner(mod)
		if o == nil || o.Item == nil {
			base.Bugf("resolve: hir_module_items of non-module %v", mod)
		}
		m, ok := o.Item.Kind.(*syntax.ItemMod)
		if !ok {
			base.Bugf("resolve: hir_module_items of non-module %v", mod)
		}
		items = m.Items
	}
	out := &middle.ModuleItems{CrateRoot: base.NoDef}
	c := &itemCollector{tcx: tcx, r: r, crate: false, out: out, owner: mod, forced: true}
	for _, it := range items {
		c.VisitItem(c, it)
	}
	return out
}
