package lower

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// The mini resolver: lexical resolution for single-file, expanded test
// programs (test scaffolding only).

type nameScope struct {
	parent   *nameScope
	isModule bool
	def      base.DefId
	types    map[string]hir.Res
	values   map[string]hir.Res
}

func newNameScope(parent *nameScope, isModule bool, def base.DefId) *nameScope {
	return &nameScope{parent: parent, isModule: isModule, def: def, types: map[string]hir.Res{}, values: map[string]hir.Res{}}
}

type rib struct {
	values map[string]Res
	types  map[string]hir.Res
	labels map[string]syntax.NodeId
	// barrier stops local variable lookup (item boundaries).
	barrier bool
}

func newRib() *rib {
	return &rib{values: map[string]Res{}, types: map[string]hir.Res{}, labels: map[string]syntax.NodeId{}}
}

type miniResolver struct {
	syntax.DefaultVisitor
	c        *testCrate
	scope    *nameScope
	ribs     []*rib
	modules  map[base.DefId]*nameScope
	enums    map[base.DefId]*nameScope
	traits   map[base.DefId]*nameScope
	pending  map[string]syntax.NodeId
	binding  bool
	selfTy   *hir.Res
	selfCtor *hir.Res
	uses     []useEntry
}

type useEntry struct {
	scope *nameScope
	item  *syntax.Item
}

func newMiniResolver(c *testCrate) *miniResolver {
	return &miniResolver{c: c, modules: map[base.DefId]*nameScope{}, enums: map[base.DefId]*nameScope{}, traits: map[base.DefId]*nameScope{}}
}

func (r *miniResolver) def(id syntax.NodeId) base.DefId {
	d, ok := r.c.nodeDefs[id]
	if !ok {
		r.c.t.Fatalf("mini resolver: no def for node %d", id)
	}
	return d
}

func (r *miniResolver) defRes(id syntax.NodeId) hir.Res {
	d := r.def(id)
	return hir.DefRes(defKindOf(r.c.tcx, d), d)
}

// ---- phase 1: item names ----

func (r *miniResolver) resolveCrate() {
	root := r.def(syntax.CrateNodeId)
	s := newNameScope(nil, true, root)
	r.modules[root] = s
	r.declareItems(s, r.c.ast.Items)
	for range 3 {
		for _, u := range r.uses {
			r.declareUse(u.scope, &u.item.Kind.(*syntax.ItemUse).Tree, nil, true)
		}
	}
	r.scope = s
	r.ribs = []*rib{newRib()}
	for _, it := range r.c.ast.Items {
		r.VisitItem(r, it)
	}
}

func (r *miniResolver) declareItems(s *nameScope, items []*syntax.Item) {
	for _, it := range items {
		r.declareItem(s, it)
	}
}

func (r *miniResolver) declareItem(s *nameScope, it *syntax.Item) {
	res := func() hir.Res { return r.defRes(it.ID) }
	switch k := it.Kind.(type) {
	case *syntax.ItemStruct:
		s.types[k.Ident.Name] = res()
		if k.Data.Kind != syntax.VariantStruct {
			s.values[k.Ident.Name] = r.defRes(k.Data.CtorID)
		}
	case *syntax.ItemUnion:
		s.types[k.Ident.Name] = res()
	case *syntax.ItemEnum:
		s.types[k.Ident.Name] = res()
		es := newNameScope(nil, true, r.def(it.ID))
		for _, v := range k.Def.Variants {
			es.types[v.Ident.Name] = r.defRes(v.ID)
			if v.Data.Kind != syntax.VariantStruct {
				es.values[v.Ident.Name] = r.defRes(v.Data.CtorID)
			} else {
				es.values[v.Ident.Name] = r.defRes(v.ID)
			}
		}
		r.enums[r.def(it.ID)] = es
	case *syntax.Fn:
		s.values[k.Ident.Name] = res()
	case *syntax.ConstItem:
		s.values[k.Ident.Name] = res()
	case *syntax.StaticItem:
		s.values[k.Ident.Name] = res()
	case *syntax.Trait:
		s.types[k.Ident.Name] = res()
		ts := newNameScope(nil, true, r.def(it.ID))
		for _, ai := range k.Items {
			switch a := ai.Kind.(type) {
			case *syntax.Fn:
				ts.values[a.Ident.Name] = r.defRes(ai.ID)
			case *syntax.ConstItem:
				ts.values[a.Ident.Name] = r.defRes(ai.ID)
			case *syntax.TyAlias:
				ts.types[a.Ident.Name] = r.defRes(ai.ID)
			}
		}
		r.traits[r.def(it.ID)] = ts
	case *syntax.TraitAlias:
		s.types[k.Ident.Name] = res()
	case *syntax.TyAlias:
		s.types[k.Ident.Name] = res()
	case *syntax.ItemMod:
		s.types[k.Ident.Name] = res()
		ms := newNameScope(s, true, r.def(it.ID))
		r.modules[r.def(it.ID)] = ms
		r.declareItems(ms, k.Items)
	case *syntax.ItemExternCrate:
		if k.Ident.Name != "std" && k.Ident.Name != "core" {
			// `extern crate std as other_std`: the fake std's root.
			s.types[k.Ident.Name] = hir.DefRes(hir.Kind(base.DefMod), r.c.fakeRoot)
		}
	case *syntax.ForeignMod:
		for _, fi := range k.Items {
			switch f := fi.Kind.(type) {
			case *syntax.Fn:
				s.values[f.Ident.Name] = r.defRes(fi.ID)
			case *syntax.StaticItem:
				s.values[f.Ident.Name] = r.defRes(fi.ID)
			case *syntax.TyAlias:
				s.types[f.Ident.Name] = r.defRes(fi.ID)
			}
		}
	case *syntax.ItemUse:
		r.uses = append(r.uses, useEntry{s, it})
	}
}

// declareUse resolves a use tree and plants its names (declare) or
// records its resolutions.
func (r *miniResolver) declareUse(s *nameScope, t *syntax.UseTree, prefix []syntax.PathSegment, declare bool) {
	segs := append(append([]syntax.PathSegment(nil), prefix...), t.Prefix.Segments...)
	switch t.Kind {
	case syntax.UseTreeSimple:
		path := syntax.Path{Span: t.Prefix.Span, Segments: segs}
		if n := len(path.Segments); n > 1 && path.Segments[n-1].Ident.Name == syntax.KwSelfLower {
			path.Segments = path.Segments[:n-1]
		}
		name := t.Ident().Name
		if declare {
			saved := r.scope
			r.scope = s
			if tr, ok := r.lookupPathIn(&path, base.TypeNS); ok {
				s.types[name] = tr
			}
			if vr, ok := r.lookupPathIn(&path, base.ValueNS); ok {
				s.values[name] = vr
			}
			r.scope = saved
		}
	case syntax.UseTreeNested:
		for i := range t.Nested {
			r.declareUse(s, &t.Nested[i].Tree, segs, declare)
		}
	}
}

// ---- phase 2: resolution walk ----

func (r *miniResolver) pushRib() *rib {
	rb := newRib()
	r.ribs = append(r.ribs, rb)
	return rb
}

func (r *miniResolver) popRib() { r.ribs = r.ribs[:len(r.ribs)-1] }

func (r *miniResolver) record(id syntax.NodeId, res Res, unresolved int) {
	r.c.partial[id] = PartialRes{Base: res, UnresolvedSegments: unresolved}
}

func (r *miniResolver) VisitItem(v syntax.Visitor, it *syntax.Item) {
	savedRibs, savedSelf, savedCtor, savedScope := r.ribs, r.selfTy, r.selfCtor, r.scope
	r.ribs = append(append([]*rib(nil), r.ribs...), &rib{values: map[string]Res{}, types: map[string]hir.Res{}, labels: map[string]syntax.NodeId{}, barrier: true})
	def := r.def(it.ID)
	switch k := it.Kind.(type) {
	case *syntax.ItemMod:
		r.scope = r.modules[def]
		r.ribs = []*rib{newRib()}
		for _, sub := range k.Items {
			r.VisitItem(r, sub)
		}
	case *syntax.ItemUse:
		r.resolveUse(&k.Tree, it.ID, nil)
	case *syntax.Impl:
		r.genericsRib(&k.Generics)
		var traitDef base.DefId
		if k.OfTrait != nil {
			r.VisitTraitRef(r, &k.OfTrait.TraitRef)
			if pr, ok := r.c.partial[k.OfTrait.TraitRef.RefID]; ok {
				traitDef = pr.Base.R.DefId
			}
		}
		st := hir.SelfTyAliasRes(def, k.OfTrait != nil)
		sc := hir.SelfCtorRes(def)
		r.selfTy, r.selfCtor = &st, &sc
		syntax.WalkGenerics(r, &k.Generics)
		r.VisitTy(r, k.SelfTy)
		for _, ai := range k.Items {
			if ts := r.traits[traitDef]; ts != nil {
				name, isTy := assocName(ai)
				m := ts.values
				if isTy {
					m = ts.types
				}
				if res, ok := m[name]; ok {
					r.record(ai.ID, Res{R: res}, 0)
				}
			} else if traitDef.Krate == 1 {
				// A trait of the fake std: invent the implemented item.
				kind := map[bool]base.DefKind{true: base.DefAssocTy, false: base.DefAssocFn}
				name, isTy := assocName(ai)
				k := kind[isTy]
				if _, isConst := ai.Kind.(*syntax.ConstItem); isConst {
					k = base.DefAssocConst
				}
				d := r.c.tcx.CreateDef(traitDef, valueNs(name), middleDefData(k))
				r.record(ai.ID, Res{R: hir.DefRes(defKindOf(r.c.tcx, d), d)}, 0)
			}
			r.VisitAssocItem(r, ai, syntax.AssocTraitImpl)
		}
	case *syntax.Trait:
		r.genericsRib(&k.Generics)
		st := hir.SelfTyParamRes(def)
		r.selfTy, r.selfCtor = &st, nil
		syntax.WalkGenerics(r, &k.Generics)
		for _, b := range k.Bounds {
			r.VisitParamBound(r, b, syntax.BoundKindSuperTraits)
		}
		for _, ai := range k.Items {
			r.VisitAssocItem(r, ai, syntax.AssocTrait)
		}
	case *syntax.ItemStruct, *syntax.ItemEnum, *syntax.ItemUnion:
		g := syntax.ItemGenerics(it.Kind)
		r.genericsRib(g)
		st := hir.SelfTyAliasRes(def, false)
		r.selfTy, r.selfCtor = &st, nil
		syntax.WalkItem(r, it)
	default:
		if g := syntax.ItemGenerics(it.Kind); g != nil {
			r.genericsRib(g)
		}
		syntax.WalkItem(r, it)
	}
	r.ribs, r.selfTy, r.selfCtor, r.scope = savedRibs, savedSelf, savedCtor, savedScope
}

func assocName(ai *syntax.AssocItem) (string, bool) {
	switch a := ai.Kind.(type) {
	case *syntax.Fn:
		return a.Ident.Name, false
	case *syntax.ConstItem:
		return a.Ident.Name, false
	case *syntax.TyAlias:
		return a.Ident.Name, true
	}
	return "", false
}

func (r *miniResolver) VisitAssocItem(v syntax.Visitor, it *syntax.AssocItem, ctxt syntax.AssocCtxt) {
	n := len(r.ribs)
	if g := assocGenerics(it); g != nil {
		r.genericsRib(g)
	}
	syntax.WalkAssocItem(r, it, ctxt)
	r.ribs = r.ribs[:n]
}

func assocGenerics(it *syntax.AssocItem) *syntax.Generics {
	switch a := it.Kind.(type) {
	case *syntax.Fn:
		return &a.Generics
	case *syntax.ConstItem:
		return &a.Generics
	case *syntax.TyAlias:
		return &a.Generics
	}
	return nil
}

func (r *miniResolver) VisitForeignItem(v syntax.Visitor, it *syntax.ForeignItem) {
	n := len(r.ribs)
	if f, ok := it.Kind.(*syntax.Fn); ok {
		r.genericsRib(&f.Generics)
	}
	syntax.WalkForeignItem(r, it)
	r.ribs = r.ribs[:n]
}

// genericsRib pushes a rib with the generic params of g.
func (r *miniResolver) genericsRib(g *syntax.Generics) {
	rb := r.pushRib()
	for _, p := range g.Params {
		switch p.Kind.(type) {
		case *syntax.GenericParamType:
			rb.types[p.Ident.Name] = r.defRes(p.ID)
		case *syntax.GenericParamConst:
			rb.values[p.Ident.Name] = Res{R: r.defRes(p.ID)}
		}
	}
}

func (r *miniResolver) VisitFn(v syntax.Visitor, fk syntax.FnKind, attrs []*syntax.Attribute, sp base.Span, id syntax.NodeId) {
	n := len(r.ribs)
	if fk.Kind == syntax.FnKindClosure {
		c := fk.Closure
		rb := r.pushRib()
		r.bindParams(rb, c.FnDecl)
		r.VisitFnRetTy(r, &c.FnDecl.Output)
		r.VisitExpr(r, c.Body)
		r.ribs = r.ribs[:n]
		return
	}
	f := fk.Fn
	syntax.WalkGenerics(r, &f.Generics)
	rb := r.pushRib()
	for _, p := range f.Sig.Decl.Inputs {
		if ident, ok := p.ConstParamIdent(); ok {
			rb.values[ident.Name] = Res{R: r.defRes(p.ID)}
		}
	}
	r.bindParams(rb, f.Sig.Decl)
	r.VisitFnRetTy(r, &f.Sig.Decl.Output)
	if f.Contract != nil {
		r.VisitContract(r, f.Contract)
	}
	if f.Body != nil {
		r.VisitBlock(r, f.Body)
	}
	for _, op := range f.DefineOpaque {
		if res, ok := r.lookupPathIn(&op.Path, base.TypeNS); ok {
			r.record(op.ID, Res{R: res}, 0)
		}
	}
	r.ribs = r.ribs[:n]
}

func (r *miniResolver) bindParams(rb *rib, d *syntax.FnDecl) {
	for _, p := range d.Inputs {
		r.VisitTy(r, p.Ty)
		if _, ok := p.ConstParamIdent(); ok {
			continue
		}
		r.bindPat(rb, p.Pat)
	}
}

// bindPat resolves a binding pattern and adds its bindings to rb.
func (r *miniResolver) bindPat(rb *rib, p *syntax.Pat) {
	savedPending, savedBinding := r.pending, r.binding
	r.pending, r.binding = map[string]syntax.NodeId{}, true
	r.VisitPat(r, p)
	for name, id := range r.pending {
		rb.values[name] = Res{R: hir.Res{Kind: hir.ResLocal}, Binding: id}
	}
	r.pending, r.binding = savedPending, savedBinding
}

func (r *miniResolver) VisitTy(v syntax.Visitor, t *syntax.Ty) {
	switch k := t.Kind.(type) {
	case *syntax.TyPath:
		r.resolveQPath(t.ID, k.QSelf, &k.Path, base.TypeNS)
		r.walkQPathArgs(k.QSelf, &k.Path)
		return
	case *syntax.TyImplicitSelf:
		if r.selfTy != nil {
			r.record(t.ID, Res{R: *r.selfTy}, 0)
		}
		return
	}
	syntax.WalkTy(v, t)
}

func (r *miniResolver) walkQPathArgs(qself *syntax.QSelf, p *syntax.Path) {
	if qself != nil {
		r.VisitTy(r, qself.Ty)
	}
	for i := range p.Segments {
		if p.Segments[i].Args != nil {
			r.VisitGenericArgs(r, p.Segments[i].Args)
		}
	}
}

func (r *miniResolver) VisitGenericArg(v syntax.Visitor, a syntax.GenericArg) {
	if t, ok := a.(*syntax.Ty); ok {
		if tp, ok := t.Kind.(*syntax.TyPath); ok && tp.QSelf == nil && tp.Path.IsSingleArglessIdent() {
			name := tp.Path.Segments[0].Ident.Name
			if _, ok := r.lookup(name, base.TypeNS); !ok {
				if vr, ok := r.lookup(name, base.ValueNS); ok {
					r.record(t.ID, vr, 0)
					r.record(tp.Path.Segments[0].ID, vr, 0)
					if !vr.R.IsDef(base.DefConstParam) {
						// Lowered as an anon const: late resolution
						// creates its definition (as rustc does).
						s := r.scope
						for s.def == base.NoDef {
							s = s.parent
						}
						d := r.c.tcx.CreateDef(s.def, ty.DefPathData{Kind: ty.DPAnonConst}, middleDefData(base.DefAnonConst))
						r.c.synth[synthKey{SyntheticConstPathArg, t.ID}] = d
					}
					return
				}
			}
		}
	}
	syntax.DefaultVisitor{}.VisitGenericArg(v, a)
}

func (r *miniResolver) VisitTraitRef(v syntax.Visitor, t *syntax.TraitRef) {
	r.resolveQPath(t.RefID, nil, &t.Path, base.TypeNS)
	r.walkQPathArgs(nil, &t.Path)
}

func (r *miniResolver) VisitBlock(v syntax.Visitor, b *syntax.Block) {
	savedScope := r.scope
	var items []*syntax.Item
	for _, s := range b.Stmts {
		if si, ok := s.Kind.(*syntax.StmtItem); ok {
			items = append(items, si.Item)
		}
	}
	if len(items) > 0 {
		bs := newNameScope(r.scope, false, base.NoDef)
		r.declareItems(bs, items)
		r.scope = bs
	}
	n := len(r.ribs)
	r.pushRib()
	for _, s := range b.Stmts {
		r.VisitStmt(r, s)
	}
	r.ribs = r.ribs[:n]
	r.scope = savedScope
}

func (r *miniResolver) VisitLocal(v syntax.Visitor, l *syntax.Local) {
	if l.Ty != nil {
		r.VisitTy(r, l.Ty)
	}
	if l.Init != nil {
		r.VisitExpr(r, l.Init)
	}
	if l.Else != nil {
		r.VisitBlock(r, l.Else)
	}
	r.bindPat(r.ribs[len(r.ribs)-1], l.Pat)
}

func (r *miniResolver) VisitArm(v syntax.Visitor, a *syntax.Arm) {
	n := len(r.ribs)
	rb := r.pushRib()
	r.bindPat(rb, a.Pat)
	if a.Guard != nil {
		r.resolveCond(rb, a.Guard.Cond)
	}
	if a.Body != nil {
		r.VisitExpr(r, a.Body)
	}
	r.ribs = r.ribs[:n]
}

// resolveCond resolves an `if`/`while`/guard condition, adding the
// bindings of `let` expressions of let chains to rb.
func (r *miniResolver) resolveCond(rb *rib, e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.ExprLet:
		r.VisitExpr(r, k.Expr)
		r.bindPat(rb, k.Pat)
		return
	case *syntax.ExprBinary:
		if k.Op.Kind == syntax.BinAnd {
			r.resolveCond(rb, k.Lhs)
			r.resolveCond(rb, k.Rhs)
			return
		}
	case *syntax.ExprParen:
		r.resolveCond(rb, k.Expr)
		return
	}
	r.VisitExpr(r, e)
}

func (r *miniResolver) withLabel(l *syntax.Label, target syntax.NodeId, f func()) {
	n := len(r.ribs)
	if l != nil {
		rb := r.pushRib()
		rb.labels[l.Ident.Name] = target
	}
	f()
	r.ribs = r.ribs[:n]
}

func (r *miniResolver) lookupLabel(name string) (syntax.NodeId, bool) {
	for i := len(r.ribs) - 1; i >= 0; i-- {
		if t, ok := r.ribs[i].labels[name]; ok {
			return t, true
		}
	}
	return 0, false
}

func (r *miniResolver) VisitExpr(v syntax.Visitor, e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.ExprPath:
		r.resolveQPath(e.ID, k.QSelf, &k.Path, base.ValueNS)
		r.walkQPathArgs(k.QSelf, &k.Path)
		return
	case *syntax.StructExpr:
		r.resolveQPath(e.ID, k.QSelf, &k.Path, base.TypeNS)
		r.walkQPathArgs(k.QSelf, &k.Path)
		for _, f := range k.Fields {
			r.VisitExpr(r, f.Expr)
		}
		if k.Rest.Kind == syntax.StructRestBase {
			r.VisitExpr(r, k.Rest.Base)
		}
		return
	case *syntax.ExprIf:
		n := len(r.ribs)
		rb := r.pushRib()
		r.resolveCond(rb, k.Cond)
		r.VisitBlock(r, k.Then)
		r.ribs = r.ribs[:n]
		if k.Else != nil {
			r.VisitExpr(r, k.Else)
		}
		return
	case *syntax.ExprWhile:
		r.withLabel(k.Label, e.ID, func() {
			rb := r.pushRib()
			r.resolveCond(rb, k.Cond)
			r.VisitBlock(r, k.Body)
		})
		return
	case *syntax.ForLoop:
		r.VisitExpr(r, k.Iter)
		r.withLabel(k.Label, e.ID, func() {
			rb := r.pushRib()
			r.bindPat(rb, k.Pat)
			r.VisitBlock(r, k.Body)
		})
		return
	case *syntax.ExprLoop:
		r.withLabel(k.Label, e.ID, func() { r.VisitBlock(r, k.Body) })
		return
	case *syntax.ExprBlock:
		r.withLabel(k.Label, k.Block.ID, func() { r.VisitBlock(r, k.Block) })
		return
	case *syntax.ExprBreak:
		if k.Label != nil {
			if t, ok := r.lookupLabel(k.Label.Ident.Name); ok {
				r.c.labels[e.ID] = t
			}
		}
	case *syntax.ExprContinue:
		if k.Label != nil {
			if t, ok := r.lookupLabel(k.Label.Ident.Name); ok {
				r.c.labels[e.ID] = t
			}
		}
	case *syntax.ExprLet:
		r.resolveCond(r.ribs[len(r.ribs)-1], e)
		return
	case *syntax.InlineAsm:
		for i := range k.Operands {
			op := &k.Operands[i]
			if op.Kind == syntax.AsmOperandSym {
				r.resolveQPath(op.Sym.ID, op.Sym.QSelf, &op.Sym.Path, base.ValueNS)
			}
		}
	}
	syntax.WalkExpr(v, e)
}

func (r *miniResolver) VisitPat(v syntax.Visitor, p *syntax.Pat) {
	switch k := p.Kind.(type) {
	case *syntax.PatIdent:
		if k.Sub == nil && k.Binding == (syntax.BindingMode{}) {
			if res, ok := r.lookupItemValue(k.Ident.Name); ok && patIdentIsPath(res) {
				r.record(p.ID, Res{R: res}, 0)
				return
			}
		}
		if r.binding {
			if id, ok := r.pending[k.Ident.Name]; ok {
				r.record(p.ID, Res{R: hir.Res{Kind: hir.ResLocal}, Binding: id}, 0)
			} else {
				r.pending[k.Ident.Name] = p.ID
				r.record(p.ID, Res{R: hir.Res{Kind: hir.ResLocal}, Binding: p.ID}, 0)
			}
		}
		if k.Sub != nil {
			r.VisitPat(r, k.Sub)
		}
		return
	case *syntax.PatPath:
		r.resolveQPath(p.ID, k.QSelf, &k.Path, base.ValueNS)
		r.walkQPathArgs(k.QSelf, &k.Path)
		return
	case *syntax.PatTupleStruct:
		r.resolveQPath(p.ID, k.QSelf, &k.Path, base.ValueNS)
		r.walkQPathArgs(k.QSelf, &k.Path)
		for _, q := range k.Pats {
			r.VisitPat(r, q)
		}
		return
	case *syntax.PatStruct:
		r.resolveQPath(p.ID, k.QSelf, &k.Path, base.TypeNS)
		r.walkQPathArgs(k.QSelf, &k.Path)
		for _, f := range k.Fields {
			r.VisitPat(r, f.Pat)
		}
		return
	case *syntax.PatGuard:
		r.VisitPat(r, k.Pat)
		rb := r.pushRib()
		for name, id := range r.pending {
			rb.values[name] = Res{R: hir.Res{Kind: hir.ResLocal}, Binding: id}
		}
		r.VisitExpr(r, k.Guard.Cond)
		r.popRib()
		return
	}
	syntax.WalkPat(v, p)
}

func patIdentIsPath(res hir.Res) bool {
	switch {
	case res.IsDef(base.DefCtor) && res.Def.CtorKind == base.CtorConst:
		return true
	case res.IsDef(base.DefConst), res.IsDef(base.DefAssocConst), res.IsDef(base.DefStatic):
		return true
	}
	return false
}

func (r *miniResolver) resolveUse(t *syntax.UseTree, id syntax.NodeId, prefix []syntax.PathSegment) {
	segs := append(append([]syntax.PathSegment(nil), prefix...), t.Prefix.Segments...)
	path := syntax.Path{Span: t.Prefix.Span, Segments: segs}
	switch t.Kind {
	case syntax.UseTreeSimple:
		if n := len(path.Segments); n > 1 && path.Segments[n-1].Ident.Name == syntax.KwSelfLower {
			path.Segments = path.Segments[:n-1]
		}
		var per hir.PerNS[hir.Res]
		if tr, ok := r.lookupPathIn(&path, base.TypeNS); ok {
			per.TypeNS = tr
		}
		if vr, ok := r.lookupPathIn(&path, base.ValueNS); ok {
			per.ValueNS = vr
		}
		r.c.imports[id] = per
		r.recordSegments(t.Prefix.Segments, &path)
	default:
		res := hir.DefRes(hir.Kind(base.DefMod), r.scope.def)
		if len(path.Segments) > 0 {
			if m, ok := r.lookupPathIn(&path, base.TypeNS); ok {
				res = m
			}
		}
		if !(res.IsDef(base.DefMod) || res.IsDef(base.DefTrait) || res.IsDef(base.DefEnum)) {
			res = hir.ErrRes
		}
		r.record(id, Res{R: res}, 0)
		for i := range t.Nested {
			r.resolveUse(&t.Nested[i].Tree, t.Nested[i].ID, segs)
		}
	}
}

func (r *miniResolver) recordSegments(segs []syntax.PathSegment, full *syntax.Path) {
	for i := range segs {
		p := syntax.Path{Span: full.Span, Segments: full.Segments[:len(full.Segments)-len(segs)+i+1]}
		if len(p.Segments) == 0 {
			continue
		}
		if res, ok := r.lookupPathIn(&p, base.TypeNS); ok {
			r.record(segs[i].ID, Res{R: res}, 0)
		} else if res, ok := r.lookupPathIn(&p, base.ValueNS); ok {
			r.record(segs[i].ID, Res{R: res}, 0)
		}
	}
}

// ---- path lookup ----

// lookup resolves a single name: ribs, then item scopes up to the module,
// then primitive types and the fake std prelude.
func (r *miniResolver) lookup(name string, ns base.Namespace) (Res, bool) {
	crossedBarrier := false
	for i := len(r.ribs) - 1; i >= 0; i-- {
		rb := r.ribs[i]
		if ns == base.ValueNS {
			if res, ok := rb.values[name]; ok && !(crossedBarrier && res.R.Kind == hir.ResLocal) {
				return res, true
			}
		} else if res, ok := rb.types[name]; ok {
			return Res{R: res}, true
		}
		if rb.barrier {
			crossedBarrier = true
		}
	}
	if name == syntax.KwSelfUpper {
		if ns == base.TypeNS && r.selfTy != nil {
			return Res{R: *r.selfTy}, true
		}
		if ns == base.ValueNS && r.selfCtor != nil {
			return Res{R: *r.selfCtor}, true
		}
	}
	if res, ok := r.lookupItem(name, ns); ok {
		return Res{R: res}, true
	}
	return Res{}, false
}

func (r *miniResolver) lookupItemValue(name string) (hir.Res, bool) {
	for i := len(r.ribs) - 1; i >= 0; i-- {
		if _, ok := r.ribs[i].values[name]; ok {
			return hir.Res{}, false
		}
	}
	return r.lookupItem(name, base.ValueNS)
}

func (r *miniResolver) lookupItem(name string, ns base.Namespace) (hir.Res, bool) {
	for s := r.scope; s != nil; s = s.parent {
		m := s.values
		if ns == base.TypeNS {
			m = s.types
		}
		if res, ok := m[name]; ok {
			return res, true
		}
		if s.isModule {
			break
		}
	}
	if ns == base.TypeNS {
		if p, ok := hir.PrimTyFromName(name); ok {
			return hir.PrimRes(p), true
		}
	}
	return r.c.fakeStd(name, ns)
}

// lookupPathIn resolves a whole path to a full resolution, if it can.
func (r *miniResolver) lookupPathIn(p *syntax.Path, ns base.Namespace) (hir.Res, bool) {
	res, unresolved, ok := r.resolvePathSegments(p, ns, nil)
	if !ok || unresolved != 0 {
		return hir.Res{}, false
	}
	return res.R, true
}

func (r *miniResolver) moduleScope(res hir.Res) *nameScope {
	if res.IsDef(base.DefMod) {
		return r.modules[res.DefId]
	}
	if res.IsDef(base.DefEnum) {
		return r.enums[res.DefId]
	}
	if res.IsDef(base.DefTrait) {
		return r.traits[res.DefId]
	}
	return nil
}

// resolvePathSegments resolves p; seg is called with each resolved
// prefix's resolution.
func (r *miniResolver) resolvePathSegments(p *syntax.Path, ns base.Namespace, seg func(i int, res Res)) (Res, int, bool) {
	segs := p.Segments
	if len(segs) == 0 {
		return Res{}, 0, false
	}
	var cur Res
	start := 1
	first := segs[0].Ident.Name
	lastNs := func(i int) base.Namespace {
		if i == len(segs)-1 {
			return ns
		}
		return base.TypeNS
	}
	switch first {
	case syntax.KwPathRoot, syntax.KwCrate:
		cur = Res{R: hir.DefRes(hir.Kind(base.DefMod), r.def(syntax.CrateNodeId))}
		if first == syntax.KwPathRoot && len(segs) > 1 && (segs[1].Ident.Name == "std" || segs[1].Ident.Name == "core") {
			cur = Res{R: hir.DefRes(hir.Kind(base.DefMod), r.c.fakeRoot)}
			start = 2
		}
	case syntax.KwSelfLower:
		cur = Res{R: hir.DefRes(hir.Kind(base.DefMod), r.scope.def)}
		if len(segs) == 1 {
			res, ok := r.lookup(first, ns)
			if ok && seg != nil {
				seg(0, res)
			}
			return res, 0, ok
		}
	case syntax.KwSuper:
		s := r.scope
		for !s.isModule {
			s = s.parent
		}
		if s.parent != nil {
			s = s.parent
			for !s.isModule {
				s = s.parent
			}
		}
		cur = Res{R: hir.DefRes(hir.Kind(base.DefMod), s.def)}
	case "std", "core":
		if _, ok := r.lookupItem(first, base.TypeNS); ok && len(segs) > 1 {
			cur = Res{R: hir.DefRes(hir.Kind(base.DefMod), r.c.fakeRoot)}
			break
		}
		fallthrough
	default:
		res, ok := r.lookup(first, lastNs(0))
		if !ok {
			return Res{}, 0, false
		}
		cur = res
	}
	if seg != nil {
		for i := range start {
			seg(i, cur)
		}
	}
	for i := start; i < len(segs); i++ {
		name := segs[i].Ident.Name
		if cur.R.IsDef(base.DefMod) && cur.R.DefId == r.c.fakeRoot || cur.R.DefId.Krate == 1 && cur.R.IsDef(base.DefMod) {
			res, ok := r.c.fakeStd(name, lastNs(i))
			if !ok {
				kind := base.DefMod
				upper := name[0] < 'a' || name[0] > 'z'
				switch {
				case i == len(segs)-1 && (lastNs(i) == base.ValueNS || upper):
					kind = map[base.Namespace]base.DefKind{base.TypeNS: base.DefStruct, base.ValueNS: base.DefFn}[lastNs(i)]
				case upper && fakeStdEnums[name]:
					kind = base.DefEnum
				case upper:
					// Later segments are type-relative (`Formatter::new`).
					kind = base.DefStruct
				}
				d := r.c.tcx.CreateDef(r.c.fakeRoot, valueNs(name), middleDefData(kind))
				res = hir.DefRes(defKindOf(r.c.tcx, d), d)
			}
			cur = Res{R: res}
		} else if cur.R.IsDef(base.DefEnum) && cur.R.DefId.Krate == 1 && i == len(segs)-1 {
			// A variant of a fake std enum (`AssertKind::Eq`).
			data := middleDefData(base.DefVariant)
			if lastNs(i) == base.ValueNS {
				data = middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfVariant, CtorKind: base.CtorConst}
			}
			d := r.c.tcx.CreateDef(cur.R.DefId, valueNs(name), data)
			cur = Res{R: hir.DefRes(defKindOf(r.c.tcx, d), d)}
		} else if cur.R.IsDef(base.DefTrait) && cur.R.DefId.Krate == 1 && i == len(segs)-1 {
			// An item of a fake std trait (`Default::default`).
			kind := map[base.Namespace]base.DefKind{base.TypeNS: base.DefAssocTy, base.ValueNS: base.DefAssocFn}[lastNs(i)]
			d := r.c.tcx.CreateDef(cur.R.DefId, valueNs(name), middleDefData(kind))
			cur = Res{R: hir.DefRes(defKindOf(r.c.tcx, d), d)}
		} else if s := r.moduleScope(cur.R); s != nil {
			m := s.values
			if lastNs(i) == base.TypeNS {
				m = s.types
			}
			res, ok := m[name]
			if !ok && cur.R.IsDef(base.DefTrait) {
				if res2, ok2 := s.values[name]; ok2 {
					res, ok = res2, true
				}
			}
			if !ok {
				if cur.R.IsDef(base.DefTrait) || cur.R.IsDef(base.DefEnum) {
					return cur, len(segs) - i, true
				}
				return Res{}, 0, false
			}
			cur = Res{R: res}
		} else {
			return cur, len(segs) - i, true
		}
		if seg != nil {
			seg(i, cur)
		}
	}
	return cur, 0, true
}

// resolveQPath resolves a (qualified) path at node id and records the
// partial resolution of the node and of each resolved segment.
func (r *miniResolver) resolveQPath(id syntax.NodeId, qself *syntax.QSelf, p *syntax.Path, ns base.Namespace) {
	if qself != nil {
		if qself.Position == 0 {
			r.record(id, Res{R: hir.DefRes(hir.Kind(base.DefMod), r.def(syntax.CrateNodeId))}, len(p.Segments))
			return
		}
		trait := syntax.Path{Span: p.Span, Segments: p.Segments[:qself.Position]}
		tres, unresolved, ok := r.resolvePathSegments(&trait, base.TypeNS, func(i int, res Res) { r.record(p.Segments[i].ID, res, 0) })
		if !ok || unresolved != 0 {
			return
		}
		cur := tres
		rest := p.Segments[qself.Position:]
		if ts := r.traits[tres.R.DefId]; ts != nil && len(rest) > 0 {
			name := rest[0].Ident.Name
			m := ts.types
			if len(rest) == 1 && ns == base.ValueNS {
				m = ts.values
			}
			if res, ok := m[name]; ok {
				cur = Res{R: res}
				r.record(rest[0].ID, cur, 0)
				rest = rest[1:]
			}
		} else if len(rest) > 0 {
			d := r.c.tcx.CreateDef(r.c.fakeRoot, valueNs(rest[0].Ident.Name), middleDefData(base.DefAssocTy))
			cur = Res{R: hir.DefRes(defKindOf(r.c.tcx, d), d)}
			rest = rest[1:]
		}
		r.record(id, cur, len(rest))
		return
	}
	res, unresolved, ok := r.resolvePathSegments(p, ns, func(i int, res Res) { r.record(p.Segments[i].ID, res, 0) })
	if !ok {
		return
	}
	r.record(id, res, unresolved)
}

func middleDefData(kind base.DefKind) middle.DefData { return middle.DefData{Kind: kind} }

// fakeStdEnums are the enums of the fake std that snippets name through
// paths (their variants must resolve fully, as in rustc).
var fakeStdEnums = map[string]bool{"AssertKind": true, "Ordering": true, "Cow": true}
