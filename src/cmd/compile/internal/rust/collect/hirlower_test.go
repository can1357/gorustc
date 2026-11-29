package collect

// The lowering half of the test front end (see hirbuild_test.go): AST to
// HIR with name resolution, one owner at a time.

import (
	"maps"
	"math/big"
	"slices"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// hb hands out the local ids of one owner and collects its bodies.
type hb struct {
	owner  base.DefId
	next   hir.ItemLocalId
	bodies map[hir.ItemLocalId]*hir.Body
}

func newHB(owner base.DefId) *hb { return &hb{owner: owner, bodies: map[hir.ItemLocalId]*hir.Body{}} }

func (b *hb) id() hir.HirId {
	b.next++
	return hir.HirId{Owner: b.owner, Local: b.next}
}

func (p *rsProg) finishOwner(node hir.OwnerNode, b *hb) *hir.OwnerInfo {
	// Like the parser, keep `#[define_opaque]` out of the attributes: only
	// the lowered path list remains.
	var kept []*syntax.Attribute
	var defined []hir.DefinedOpaque
	for _, a := range p.attrs[b.owner] {
		if !a.HasName("define_opaque") {
			kept = append(kept, a)
			continue
		}
		l, _ := a.MetaItemList()
		for i := range l {
			n, _ := l[i].Name()
			d, ok := p.typeNS[n]
			if !ok {
				p.t.Fatalf("define_opaque: unknown %s", n)
			}
			defined = append(defined, hir.DefinedOpaque{DefId: d})
		}
	}
	p.attrs[b.owner] = kept
	var keys []hir.ItemLocalId
	var vals [][]*syntax.Attribute
	if len(kept) > 0 {
		keys, vals = []hir.ItemLocalId{0}, [][]*syntax.Attribute{kept}
	}
	attrs := hir.NewAttributeMap(keys, vals, defined)
	return hir.NewOwnerInfo(node, int(b.next)+1, slices.Collect(maps.Values(b.bodies)), attrs, nil)
}

// scope is a lexical scope of the resolver.
type scope struct {
	params map[string]*aGenParam
	self   *hir.Res
	locals map[string]hir.HirId
	parent *scope
}

func (s *scope) lookupParam(name string) *aGenParam {
	for ; s != nil; s = s.parent {
		if gp, ok := s.params[name]; ok {
			return gp
		}
	}
	return nil
}

func (s *scope) lookupSelf() *hir.Res {
	for ; s != nil; s = s.parent {
		if s.self != nil {
			return s.self
		}
	}
	return nil
}

func (s *scope) lookupLocal(name string) (hir.HirId, bool) {
	for ; s != nil; s = s.parent {
		if id, ok := s.locals[name]; ok {
			return id, true
		}
	}
	return hir.HirId{}, false
}

// lw lowers the nodes of one owner.
type lw struct {
	p      *rsProg
	b      *hb
	sc     *scope
	it     *aItem
	origin *hir.OpaqueTyOrigin // for `impl Trait` in return/alias position
}

func (l *lw) push(params []*aGenParam, self *hir.Res) {
	s := &scope{params: map[string]*aGenParam{}, self: self, locals: map[string]hir.HirId{}, parent: l.sc}
	for _, gp := range params {
		s.params[gp.name] = gp
	}
	l.sc = s
}

func (l *lw) sp(pos int) base.Span { return l.p.span(pos) }

func ident(name string, pos int, p *rsProg) base.Ident {
	return base.Ident{Name: name, Span: p.span(pos)}
}

// itemScope pushes the scopes of it's parents and it (generic params and
// Self).
func (l *lw) itemScope(it *aItem) {
	if it.parent != nil && it.parent.kind != "extern" {
		l.itemScope(it.parent)
	}
	var self *hir.Res
	switch it.kind {
	case "trait", "traitalias":
		r := hir.Res{Kind: hir.ResSelfTyParam, DefId: it.def}
		self = &r
	case "impl":
		r := hir.Res{Kind: hir.ResSelfTyAlias, DefId: it.def, IsTraitImpl: it.trait != nil}
		self = &r
	case "struct", "enum", "union":
		r := hir.Res{Kind: hir.ResSelfTyAlias, DefId: it.def}
		self = &r
	}
	var params []*aGenParam
	if it.gen != nil {
		params = it.gen.params
	}
	l.push(params, self)
}

func (p *rsProg) lowerOwner(it *aItem) {
	b := newHB(it.def)
	l := &lw{p: p, b: b, it: it}
	l.itemScope(it)
	var node hir.OwnerNode
	inTrait := it.parent != nil && it.parent.kind == "trait"
	inImpl := it.parent != nil && it.parent.kind == "impl"
	inExtern := it.parent != nil && it.parent.kind == "extern"
	id := ident(it.name, it.pos, p)
	switch {
	case inTrait:
		ti := &hir.TraitItem{Ident: id, OwnerId: it.def, Span: l.sp(it.pos)}
		ti.Generics = l.generics(it.gen)
		switch it.kind {
		case "fn":
			sig := l.fnSig(it)
			tf := hir.TraitFn{Provided: it.hasBody}
			if it.hasBody {
				tf.Body = l.fnBody(it)
			} else {
				tf.ParamIdents = paramIdents(it.fn, p)
			}
			ti.Kind = &hir.TraitItemFn{Sig: sig, Trait: tf}
			ti.Defaultness = hir.DefaultnessDefault
			if it.hasBody {
				ti.Defaultness = hir.DefaultnessDefaultWithValue
			}
		case "assocty":
			k := &hir.TraitItemType{Bounds: l.bounds(it.bounds)}
			ti.Defaultness = hir.DefaultnessDefault
			if it.ty != nil {
				k.Default = l.ty(it.ty)
				ti.Defaultness = hir.DefaultnessDefaultWithValue
			}
			ti.Kind = k
		case "const":
			k := &hir.TraitItemConst{Ty: l.ty(it.ty)}
			ti.Defaultness = hir.DefaultnessDefault
			if it.hasBody {
				k.Rhs = &hir.ConstItemRhs{Body: l.body(nil, it.value)}
				ti.Defaultness = hir.DefaultnessDefaultWithValue
			}
			ti.Kind = k
		}
		node = ti
	case inImpl:
		ii := &hir.ImplItem{Ident: id, OwnerId: it.def, Span: l.sp(it.pos)}
		ii.Generics = l.generics(it.gen)
		if it.parent.trait != nil {
			ii.ImplKind.Trait = true
			if it.dflt {
				ii.ImplKind.Defaultness = hir.DefaultnessDefaultWithValue
			}
			trait := p.typeNS[it.parent.trait.segs[len(it.parent.trait.segs)-1].name]
			if ti := p.traitItem(trait, it.name); ti != nil {
				ii.ImplKind.TraitItemDefId = ti.def
			}
		}
		switch it.kind {
		case "fn":
			sig := l.fnSig(it)
			ii.Kind = &hir.ImplItemFn{Sig: sig, Body: l.fnBody(it)}
		case "assocty":
			ii.Kind = &hir.ImplItemType{Ty: l.withOrigin(hir.OpaqueTyOrigin{Kind: hir.OriginTyAlias, Parent: it.def, InAssocTy: true}, it.ty)}
		case "const":
			ii.Kind = &hir.ImplItemConst{Ty: l.ty(it.ty), Rhs: &hir.ConstItemRhs{Body: l.body(nil, it.value)}}
		}
		node = ii
	case inExtern:
		fi := &hir.ForeignItem{Ident: id, OwnerId: it.def, Span: l.sp(it.pos)}
		switch it.kind {
		case "fn":
			g := l.generics(it.gen)
			sig := l.fnSig(it)
			sig.Header.Abi = parseAbi(p, it.parent.abi)
			sig.Header.Safety.Safety = hir.Unsafe
			fi.Kind = &hir.ForeignItemFn{Sig: sig, ParamIdents: paramIdents(it.fn, p), Generics: g}
		case "static":
			m := hir.Not
			if it.mut {
				m = hir.Mut
			}
			fi.Kind = &hir.ForeignItemStatic{Ty: l.ty(it.ty), Mutbl: m, Safety: hir.Unsafe}
		case "foreignty":
			fi.Kind = &hir.ForeignItemType{}
		}
		node = fi
	default:
		item := &hir.Item{OwnerId: it.def, Span: l.sp(it.pos)}
		switch it.kind {
		case "struct", "union":
			g := l.generics(it.gen)
			data := l.variantData(it.shape, it.fields, it.ctor)
			if it.kind == "struct" {
				item.Kind = &hir.ItemStruct{Ident: id, Generics: g, Data: data}
			} else {
				item.Kind = &hir.ItemUnion{Ident: id, Generics: g, Data: data}
			}
		case "enum":
			g := l.generics(it.gen)
			var vs []*hir.Variant
			for _, v := range it.variants {
				hv := &hir.Variant{Ident: ident(v.name, it.pos, p), HirId: l.b.id(), DefId: v.def, Span: l.sp(it.pos)}
				hv.Data = l.variantData(v.shape, v.fields, v.ctor)
				if v.disc != nil {
					hv.DisrExpr = l.anonConst(v.disc)
				}
				vs = append(vs, hv)
			}
			item.Kind = &hir.ItemEnum{Ident: id, Generics: g, Def: hir.EnumDef{Variants: vs}}
		case "trait":
			k := &hir.ItemTrait{Ident: id, Generics: l.generics(it.gen), Bounds: l.bounds(it.bounds)}
			if it.auto {
				k.IsAuto = hir.IsAutoYes
			}
			if it.unsafe {
				k.Safety = hir.Unsafe
			}
			if it.isConst {
				k.Constness = hir.ConstnessConst
			}
			for _, ti := range it.items {
				k.Items = append(k.Items, hir.TraitItemId{OwnerId: ti.def})
			}
			item.Kind = k
		case "traitalias":
			item.Kind = &hir.ItemTraitAlias{Ident: id, Generics: l.generics(it.gen), Bounds: l.bounds(it.bounds)}
		case "impl":
			k := &hir.Impl{Generics: l.generics(it.gen)}
			if it.trait != nil {
				h := &hir.TraitImplHeader{TraitRef: l.traitRef(*it.trait)}
				if it.negative {
					h.Polarity = hir.ImplNegative
				}
				if it.unsafe {
					h.Safety = hir.Unsafe
				}
				if it.dflt {
					h.Defaultness = hir.DefaultnessDefaultWithValue
				}
				k.OfTrait = h
			}
			if it.isConst {
				k.Constness = hir.ConstnessConst
			}
			k.SelfTy = l.ty(it.selfTy)
			for _, ii := range it.items {
				k.Items = append(k.Items, hir.ImplItemId{OwnerId: ii.def})
			}
			item.Kind = k
		case "fn":
			g := l.generics(it.gen)
			sig := l.fnSig(it)
			k := &hir.ItemFn{Ident: id, Generics: g, Sig: sig, HasBody: it.hasBody}
			if it.hasBody {
				k.Body = l.fnBody(it)
			}
			item.Kind = k
		case "tyalias":
			g := l.generics(it.gen)
			item.Kind = &hir.ItemTyAlias{Ident: id, Generics: g, Ty: l.withOrigin(hir.OpaqueTyOrigin{Kind: hir.OriginTyAlias, Parent: it.def}, it.ty)}
		case "const":
			g := l.generics(it.gen)
			item.Kind = &hir.ItemConst{Ident: id, Generics: g, Ty: l.ty(it.ty), Rhs: &hir.ConstItemRhs{Body: l.body(nil, it.value)}}
		case "static":
			m := hir.Not
			if it.mut {
				m = hir.Mut
			}
			item.Kind = &hir.ItemStatic{Mutbl: m, Ident: id, Ty: l.ty(it.ty), Body: l.body(nil, it.value)}
		case "extern":
			k := &hir.ItemForeignMod{Abi: parseAbi(p, it.abi)}
			for _, fi := range it.items {
				k.Items = append(k.Items, hir.ForeignItemId{OwnerId: fi.def})
			}
			item.Kind = k
		default:
			p.t.Fatalf("lowerOwner: unexpected item kind %s", it.kind)
		}
		node = item
	}
	p.owners[it.def] = p.finishOwner(node, b)
}

func (p *rsProg) traitItem(trait base.DefId, name string) *aItem {
	if t := p.byDef[trait]; t != nil {
		for _, ti := range t.items {
			if ti.name == name {
				return ti
			}
		}
	}
	return nil
}

func parseAbi(p *rsProg, s string) hir.ExternAbi {
	a, ok := hir.ParseExternAbi(s)
	if !ok {
		p.t.Fatalf("unknown abi %q", s)
	}
	return a
}

func paramIdents(d *aFnDecl, p *rsProg) []*base.Ident {
	var out []*base.Ident
	for _, prm := range d.params {
		name := prm.name
		if prm.self != "" {
			name = "self"
		}
		if name == "" || name == "_" {
			out = append(out, nil)
			continue
		}
		id := base.Ident{Name: name}
		out = append(out, &id)
	}
	return out
}

func (l *lw) withOrigin(o hir.OpaqueTyOrigin, t *aTy) *hir.Ty {
	saved := l.origin
	l.origin = &o
	defer func() { l.origin = saved }()
	return l.ty(t)
}

func (l *lw) variantData(shape hir.VariantDataKind, fields []*aField, ctor base.DefId) *hir.VariantData {
	vd := &hir.VariantData{Kind: shape}
	for _, f := range fields {
		fd := &hir.FieldDef{Ident: ident(f.name, 0, l.p), HirId: l.b.id(), DefId: f.def, Ty: l.ty(f.ty)}
		if f.dflt != nil {
			fd.Default = l.anonConst(f.dflt)
		}
		vd.Fields = append(vd.Fields, fd)
	}
	if shape != hir.VariantStruct {
		vd.CtorId = l.b.id()
		vd.CtorDef = ctor
	}
	return vd
}

// ---- generics and bounds ----

func (l *lw) paramTy(gp *aGenParam) *hir.Ty {
	id := l.b.id()
	seg := hir.NewPathSegment(ident(gp.name, gp.pos, l.p), l.b.id(), l.p.dres(gp.def))
	path := &hir.Path{Res: l.p.dres(gp.def), Segments: []*hir.PathSegment{seg}, Span: l.sp(gp.pos)}
	return &hir.Ty{HirId: id, Span: l.sp(gp.pos), Kind: &hir.TyPath{QPath: &hir.QPathResolved{Path: path}}}
}

func (l *lw) generics(g *aGenerics) *hir.Generics {
	if g == nil {
		return &hir.Generics{}
	}
	out := &hir.Generics{}
	var synth []*hir.WherePredicate
	for _, gp := range g.params {
		hp := &hir.GenericParam{HirId: l.b.id(), DefId: gp.def, Name: ident(gp.name, gp.pos, l.p), Span: l.sp(gp.pos)}
		if gp.isConst {
			k := &hir.GenericParamConst{Ty: l.ty(gp.ty)}
			if gp.ctDef != nil {
				k.Default = l.constArg(gp.ctDef)
			}
			hp.Kind = k
		} else {
			k := &hir.GenericParamType{Synthetic: gp.synth}
			if gp.tyDef != nil {
				k.Default = l.ty(gp.tyDef)
			}
			hp.Kind = k
		}
		out.Params = append(out.Params, hp)
		if len(gp.bounds) > 0 || gp.hasLt {
			origin := hir.OriginGenericParam
			if gp.synth {
				origin = hir.OriginImplTrait
			}
			wp := &hir.WherePredicate{HirId: l.b.id(), Span: l.sp(gp.pos), Origin: origin, BoundedTy: l.paramTy(gp), Bounds: l.bounds(gp.bounds), HasLifetimeBounds: gp.hasLt}
			if gp.synth {
				synth = append(synth, wp)
			} else {
				out.Predicates = append(out.Predicates, wp)
			}
		}
	}
	for _, w := range g.where {
		out.HasWhereClausePredicates = true
		out.Predicates = append(out.Predicates, &hir.WherePredicate{HirId: l.b.id(), Span: l.sp(w.pos), Origin: hir.OriginWhereClause, BoundedTy: l.ty(w.ty), Bounds: l.bounds(w.bounds), HasLifetimeBounds: w.hasLt})
	}
	out.Predicates = append(out.Predicates, synth...)
	out.EarlyBoundLifetimes = g.early
	return out
}

func (l *lw) bounds(bs []aBound) []*hir.PolyTraitRef {
	var out []*hir.PolyTraitRef
	for _, b := range bs {
		out = append(out, &hir.PolyTraitRef{Modifiers: hir.TraitBoundModifiers{Polarity: b.polarity}, TraitRef: l.traitRef(b.path), Span: l.sp(b.pos)})
	}
	return out
}

func (l *lw) traitRef(path aPath) *hir.TraitRef {
	name := path.segs[len(path.segs)-1].name
	d, ok := l.p.typeNS[name]
	if !ok {
		l.p.t.Fatalf("unknown trait %s", name)
	}
	res := l.p.dres(d)
	return &hir.TraitRef{Path: l.path(path, res), HirRefId: l.b.id()}
}

// path lowers path with res as the resolution of its last segment.
func (l *lw) path(path aPath, res hir.Res) *hir.Path {
	out := &hir.Path{Res: res, Span: l.sp(path.pos)}
	for i, s := range path.segs {
		r := hir.Res{Kind: hir.ResErr}
		if i == len(path.segs)-1 {
			r = res
		}
		out.Segments = append(out.Segments, l.segment(s, r))
	}
	return out
}

func (l *lw) segment(s aSeg, res hir.Res) *hir.PathSegment {
	seg := hir.NewPathSegment(ident(s.name, s.pos, l.p), l.b.id(), res)
	// infer_args is only set for expression paths without arguments.
	seg.InferArgs = false
	seg.LifetimeArgsElided = s.args == nil || !s.args.hasLt
	if s.args != nil {
		seg.Args = l.genericArgs(s.args)
	}
	return seg
}

func (l *lw) genericArgs(a *aArgs) *hir.GenericArgs {
	out := &hir.GenericArgs{}
	if a.paren {
		out.Parenthesized = hir.ParenSugar
		var ins []*hir.Ty
		for _, t := range a.inputs {
			ins = append(ins, l.ty(t))
		}
		out.Args = []hir.GenericArg{&hir.Ty{HirId: l.b.id(), Kind: &hir.TyTup{Elems: ins}}}
		var ret *hir.Ty
		if a.output != nil {
			ret = l.ty(a.output)
		} else {
			ret = &hir.Ty{HirId: l.b.id(), Kind: &hir.TyTup{}}
		}
		out.Constraints = []*hir.AssocItemConstraint{{HirId: l.b.id(), Ident: base.Ident{Name: "Output"}, GenArgs: &hir.GenericArgs{}, Kind: &hir.ConstraintEquality{Term: ret}}}
		return out
	}
	for _, ga := range a.args {
		switch {
		case ga.inf:
			out.Args = append(out.Args, &hir.InferArg{HirId: l.b.id()})
		case ga.ct != nil:
			out.Args = append(out.Args, l.constArg(ga.ct))
		case ga.ty.kind == "path" && len(ga.ty.path.segs) == 1 && ga.ty.path.segs[0].args == nil && l.isConstName(ga.ty.path.segs[0].name):
			out.Args = append(out.Args, l.constArg(&aExpr{kind: "path", path: ga.ty.path, pos: ga.ty.pos}))
		default:
			out.Args = append(out.Args, l.ty(ga.ty))
		}
	}
	for _, c := range a.constraints {
		hc := &hir.AssocItemConstraint{HirId: l.b.id(), Ident: base.Ident{Name: c.name}, GenArgs: &hir.GenericArgs{}}
		if c.args != nil {
			hc.GenArgs = l.genericArgs(c.args)
		}
		switch {
		case c.eqTy != nil:
			hc.Kind = &hir.ConstraintEquality{Term: l.ty(c.eqTy)}
		case c.eqCt != nil:
			hc.Kind = &hir.ConstraintEquality{Term: l.constArg(c.eqCt)}
		default:
			hc.Kind = &hir.ConstraintBound{Bounds: l.bounds(c.bounds)}
		}
		out.Constraints = append(out.Constraints, hc)
	}
	return out
}

// isConstName reports whether a single-segment generic argument names a
// const parameter or const item (not a type).
func (l *lw) isConstName(name string) bool {
	if gp := l.sc.lookupParam(name); gp != nil {
		return gp.isConst
	}
	if _, ok := l.p.typeNS[name]; ok {
		return false
	}
	d, ok := l.p.valueNS[name]
	return ok && l.p.tcx.DefKind(d) == base.DefConst
}

// ---- types ----

func (l *lw) ty(t *aTy) *hir.Ty {
	id := l.b.id()
	out := &hir.Ty{HirId: id, Span: l.sp(t.pos)}
	switch t.kind {
	case "ref":
		m := hir.Not
		if t.mut {
			m = hir.Mut
		}
		out.Kind = &hir.TyRef{Elem: l.ty(t.elem), Mutbl: m}
	case "ptr":
		m := hir.Not
		if t.mut {
			m = hir.Mut
		}
		out.Kind = &hir.TyPtr{Elem: l.ty(t.elem), Mutbl: m}
	case "slice":
		out.Kind = &hir.TySlice{Elem: l.ty(t.elem)}
	case "array":
		out.Kind = &hir.TyArray{Elem: l.ty(t.elem), Len: l.constArg(t.length)}
	case "tuple":
		var es []*hir.Ty
		for _, e := range t.elems {
			es = append(es, l.ty(e))
		}
		out.Kind = &hir.TyTup{Elems: es}
	case "never":
		out.Kind = &hir.TyNever{}
	case "infer":
		out.Kind = &hir.TyInfer{}
	case "fn":
		k := &hir.FnPtrTy{Abi: parseAbi(l.p, t.abi), Decl: l.fnDecl(t.fn, false)}
		if t.unsafe {
			k.Safety = hir.Unsafe
		}
		k.ParamIdents = paramIdents(t.fn, l.p)
		out.Kind = k
	case "dyn":
		out.Kind = &hir.TyTraitObject{Bounds: l.bounds(t.bounds), Syntax: hir.TraitObjectDyn}
	case "impl":
		if t.def.IsValid() && l.p.tcx.DefKind(t.def) == base.DefTyParam {
			gp := &aGenParam{name: l.p.tcx.DefData(t.def).Path.Data.Name, def: t.def, pos: t.pos}
			l.b.next-- // paramTy allocates its own Ty id
			return l.paramTy(gp)
		}
		if l.origin == nil || !t.def.IsValid() {
			l.p.t.Fatalf("impl Trait in unsupported position")
		}
		out.Kind = &hir.OpaqueTy{HirId: l.b.id(), DefId: t.def, Bounds: l.bounds(t.bounds), Origin: *l.origin, Span: l.sp(t.pos)}
	case "qpath":
		qself := l.ty(t.qself)
		trait := l.p.typeNS[t.path.segs[0].name]
		if len(t.path.segs) != 2 {
			l.p.t.Fatalf("qpath: only <T as Tr>::A supported")
		}
		ai := l.p.traitItem(trait, t.path.segs[1].name)
		if ai == nil {
			l.p.t.Fatalf("qpath: %s has no item %s", t.path.segs[0].name, t.path.segs[1].name)
		}
		res := l.p.dres(ai.def)
		path := &hir.Path{Res: res, Span: l.sp(t.pos)}
		path.Segments = append(path.Segments, l.segment(t.path.segs[0], l.p.dres(trait)), l.segment(t.path.segs[1], res))
		out.Kind = &hir.TyPath{QPath: &hir.QPathResolved{QSelf: qself, Path: path}}
	case "path":
		out.Kind = &hir.TyPath{QPath: l.tyQPath(t.path, t.pos)}
	default:
		l.p.t.Fatalf("ty: unexpected kind %s", t.kind)
	}
	return out
}

// resolveTy resolves the first segment of a type path.
func (l *lw) resolveTy(name string) (hir.Res, bool) {
	if name == "Self" {
		if r := l.sc.lookupSelf(); r != nil {
			return *r, true
		}
		return hir.Res{}, false
	}
	if gp := l.sc.lookupParam(name); gp != nil {
		if gp.isConst {
			return l.p.dres(gp.def), true
		}
		return l.p.dres(gp.def), true
	}
	if d, ok := l.p.typeNS[name]; ok {
		return l.p.dres(d), true
	}
	if pt, ok := hir.PrimTyFromName(name); ok {
		return hir.PrimRes(pt), true
	}
	return hir.Res{}, false
}

func (l *lw) tyQPath(path aPath, pos int) hir.QPath {
	res, ok := l.resolveTy(path.segs[0].name)
	if !ok {
		l.p.t.Fatalf("unresolved type %s", path.segs[0].name)
	}
	if len(path.segs) == 1 {
		return &hir.QPathResolved{Path: l.path(path, res)}
	}
	if res.IsDef(base.DefEnum) && len(path.segs) == 2 {
		// `E::V` (a variant, value namespace).
		for _, v := range l.p.byDef[res.DefId].variants {
			if v.name == path.segs[1].name {
				r := l.p.dres(v.def)
				hp := &hir.Path{Res: r, Span: l.sp(pos)}
				hp.Segments = append(hp.Segments, l.segment(path.segs[0], res), l.segment(path.segs[1], r))
				return &hir.QPathResolved{Path: hp}
			}
		}
	}
	// A type followed by unresolved segments: type-relative.
	var q hir.QPath = &hir.QPathResolved{Path: l.path(aPath{segs: path.segs[:1], pos: pos}, res)}
	for _, s := range path.segs[1:] {
		qself := &hir.Ty{HirId: l.b.id(), Span: l.sp(pos), Kind: &hir.TyPath{QPath: q}}
		q = &hir.QPathTypeRelative{QSelf: qself, Segment: l.segment(s, hir.Res{Kind: hir.ResErr})}
	}
	return q
}

// ---- const args and bodies ----

func (l *lw) constArg(e *aExpr) *hir.ConstArg {
	id := l.b.id()
	ca := &hir.ConstArg{HirId: id, Span: l.sp(e.pos)}
	if e.kind == "path" {
		ca.Kind = &hir.ConstArgPath{QPath: &hir.QPathResolved{Path: l.path(e.path, l.valueRes(e.path))}}
		return ca
	}
	if !e.def.IsValid() {
		l.p.t.Fatalf("const arg without anon const def")
	}
	ca.Kind = &hir.ConstArgAnon{Anon: l.anonConst(e)}
	return ca
}

func (l *lw) anonConst(e *aExpr) *hir.AnonConst {
	ac := &hir.AnonConst{HirId: l.b.id(), DefId: e.def, Span: l.sp(e.pos)}
	inner := e.inner
	if e.kind != "anon" {
		inner = e
	}
	ac.Body = l.body(nil, inner)
	return ac
}

func (l *lw) valueRes(path aPath) hir.Res {
	name := path.segs[0].name
	if len(path.segs) == 1 {
		if id, ok := l.sc.lookupLocal(name); ok {
			return hir.LocalRes(id)
		}
		if gp := l.sc.lookupParam(name); gp != nil && gp.isConst {
			return l.p.dres(gp.def)
		}
		if d, ok := l.p.valueNS[name]; ok {
			return l.p.dres(d)
		}
	}
	if len(path.segs) == 2 {
		if d, ok := l.p.typeNS[name]; ok && l.p.tcx.DefKind(d) == base.DefEnum {
			for _, v := range l.p.byDef[d].variants {
				if v.name == path.segs[1].name && v.ctor.IsValid() {
					return l.p.dres(v.ctor)
				}
			}
		}
	}
	l.p.t.Fatalf("unresolved value %v", path.segs[0].name)
	return hir.Res{}
}

// body lowers a body with the given parameters (pattern names and their
// binding ids pushed as locals).
func (l *lw) body(params []aParam, value *aExpr) hir.BodyId {
	l.push(nil, nil)
	defer func() { l.sc = l.sc.parent }()
	var hps []*hir.Param
	for _, prm := range params {
		name := prm.name
		if prm.self != "" {
			name = "self"
		}
		pid := l.b.id()
		pat := &hir.Pat{HirId: l.b.id(), DefaultBindingModes: true}
		if name == "" || name == "_" {
			pat.Kind = &hir.PatWild{}
		} else {
			pat.Kind = &hir.PatBinding{Mode: hir.BindingNone, VarHirId: pat.HirId, Ident: base.Ident{Name: name}}
			l.sc.locals[name] = pat.HirId
		}
		hps = append(hps, &hir.Param{HirId: pid, Pat: pat})
	}
	v := l.expr(value)
	body := &hir.Body{Params: hps, Value: v}
	l.b.bodies[v.HirId.Local] = body
	return body.Id()
}

func (l *lw) expr(e *aExpr) *hir.Expr {
	out := &hir.Expr{HirId: l.b.id(), Span: l.sp(e.pos)}
	switch e.kind {
	case "lit":
		out.Kind = &hir.ExprLit{Lit: lowerLit(e.lit)}
	case "neg":
		out.Kind = &hir.ExprUnary{Op: hir.UnNeg, Expr: l.expr(e.inner)}
	case "binary":
		op := map[string]hir.BinOpKind{"+": hir.BinAdd, "-": hir.BinSub, "*": hir.BinMul, "/": hir.BinDiv}[e.lit]
		out.Kind = &hir.ExprBinary{Op: hir.BinOp{Node: op, Span: out.Span}, Lhs: l.expr(e.args[0]), Rhs: l.expr(e.args[1])}
	case "unit":
		out.Kind = &hir.ExprTup{}
	case "block":
		l.push(nil, nil)
		blk := &hir.Block{HirId: l.b.id()}
		for _, st := range e.args {
			hs := &hir.Stmt{HirId: l.b.id()}
			switch st.kind {
			case "let":
				init := l.expr(st.inner)
				pat := &hir.Pat{HirId: l.b.id(), DefaultBindingModes: true}
				pat.Kind = &hir.PatBinding{VarHirId: pat.HirId, Ident: base.Ident{Name: st.lit}}
				hs.Kind = &hir.LetStmt{HirId: l.b.id(), Pat: pat, Init: init}
				l.sc.locals[st.lit] = pat.HirId
			case "item":
				hs.Kind = &hir.StmtItem{Item: hir.ItemId{OwnerId: st.def}}
			default:
				hs.Kind = &hir.StmtSemi{Expr: l.expr(st.inner)}
			}
			blk.Stmts = append(blk.Stmts, hs)
		}
		if e.inner != nil {
			blk.Expr = l.expr(e.inner)
		}
		l.sc = l.sc.parent
		out.Kind = &hir.ExprBlock{Block: blk}
	case "tuple", "array":
		var es []*hir.Expr
		for _, a := range e.args {
			es = append(es, l.expr(a))
		}
		if e.kind == "tuple" {
			out.Kind = &hir.ExprTup{Elems: es}
		} else {
			out.Kind = &hir.ExprArray{Elems: es}
		}
	case "path":
		path := l.path(e.path, l.valueRes(e.path))
		for _, seg := range path.Segments {
			seg.InferArgs = seg.Args == nil
		}
		out.Kind = &hir.ExprPath{QPath: &hir.QPathResolved{Path: path}}
	case "call":
		c := &hir.ExprCall{Fn: l.expr(e.inner)}
		for _, a := range e.args {
			c.Args = append(c.Args, l.expr(a))
		}
		out.Kind = c
	case "const":
		out.Kind = &hir.ConstBlock{HirId: l.b.id(), DefId: e.def, Body: l.body(nil, e.inner)}
	case "async":
		c := &hir.Closure{DefId: e.def, FnDecl: &hir.FnDecl{Splatted: -1}, CaptureClause: hir.CaptureByValue,
			Kind: hir.ClosureKind{Tag: hir.ClosureCoroutine, Coroutine: hir.CoroutineKind{Desugared: true, Desugaring: hir.DesugaringAsync, Source: hir.CoroutineSourceBlock}}}
		c.Body = l.body(nil, e.inner)
		out.Kind = c
	case "closure":
		d := &hir.FnDecl{Splatted: -1}
		for _, prm := range e.params {
			if prm.ty != nil {
				d.Inputs = append(d.Inputs, l.ty(prm.ty))
			} else {
				d.Inputs = append(d.Inputs, &hir.Ty{HirId: l.b.id(), Kind: &hir.TyInfer{}})
			}
		}
		if e.ret != nil {
			d.Output.Ty = l.ty(e.ret)
		}
		c := &hir.Closure{DefId: e.def, FnDecl: d, Kind: hir.ClosureKind{Tag: hir.ClosurePlain}}
		c.Body = l.body(e.params, e.inner)
		out.Kind = c
	default:
		l.p.t.Fatalf("expr: unexpected kind %s", e.kind)
	}
	return out
}

func lowerLit(s string) hir.Lit {
	switch {
	case s == "true" || s == "false":
		return hir.Lit{Kind: hir.LitBool, Bool: s == "true"}
	case strings.HasPrefix(s, "'"):
		return hir.Lit{Kind: hir.LitChar, Char: []rune(s)[1]}
	}
	digits := strings.ReplaceAll(s, "_", "")
	var lt hir.LitIntType
	for _, suf := range []string{"usize", "isize", "u8", "u16", "u32", "u64", "u128", "i8", "i16", "i32", "i64", "i128"} {
		if strings.HasSuffix(digits, suf) {
			digits = strings.TrimSuffix(digits, suf)
			pt, _ := hir.PrimTyFromName(suf)
			if strings.HasPrefix(suf, "u") {
				lt = hir.LitIntType{Kind: hir.LitIntUnsigned, Uint: hir.UintTy(pt - hir.PrimU8)}
			} else {
				lt = hir.LitIntType{Kind: hir.LitIntSigned, Int: hir.IntTy(pt)}
			}
			break
		}
	}
	n, _ := new(big.Int).SetString(digits, 0)
	return hir.Lit{Kind: hir.LitInt, Int: base.Uint128{Lo: n.Uint64()}, IntType: lt}
}

// ---- fns ----

func (l *lw) fnDecl(d *aFnDecl, item bool) *hir.FnDecl {
	out := &hir.FnDecl{CVariadic: d.variadic, Splatted: -1}
	for i, prm := range d.params {
		switch prm.self {
		case "":
			out.Inputs = append(out.Inputs, l.ty(prm.ty))
			continue
		case "self":
			out.ImplicitSelf = hir.ImplicitSelfImm
		case "&self":
			out.ImplicitSelf = hir.ImplicitSelfRefImm
		case "&mut self":
			out.ImplicitSelf = hir.ImplicitSelfRefMut
		}
		_ = i
		selfTy := &aTy{kind: "path", path: aPath{segs: []aSeg{{name: "Self"}}}}
		if prm.self != "self" {
			selfTy = &aTy{kind: "ref", mut: prm.self == "&mut self", elem: selfTy}
		}
		out.Inputs = append(out.Inputs, l.ty(selfTy))
	}
	if d.ret != nil {
		out.Output.Ty = l.ty(d.ret)
	}
	return out
}

func (l *lw) fnSig(it *aItem) hir.FnSig {
	h := hir.FnHeader{Abi: hir.AbiRust}
	if it.abi != "" {
		h.Abi = parseAbi(l.p, it.abi)
	}
	if it.unsafe {
		h.Safety.Safety = hir.Unsafe
	}
	if it.isConst {
		h.Constness = hir.ConstnessConst
	}
	h.Asyncness.Async = it.isAsync
	ctx := hir.RpitNone
	if it.parent != nil && it.parent.kind == "trait" {
		ctx = hir.RpitTrait
	} else if it.parent != nil && it.parent.kind == "impl" && it.parent.trait != nil {
		ctx = hir.RpitTraitImpl
	}
	saved := l.origin
	l.origin = &hir.OpaqueTyOrigin{Kind: hir.OriginFnReturn, Parent: it.def, InTraitOrImpl: ctx}
	defer func() { l.origin = saved }()
	decl := l.fnDecl(it.fn, true)
	if it.isAsync {
		// `async fn f() -> T` returns `impl Future<Output = T>`.
		fut, ok := l.p.lang.Get(middle.LangItemFuture)
		if !ok {
			l.p.t.Fatalf("async fn needs #[lang = \"future_trait\"]")
		}
		var ret *hir.Ty
		if decl.Output.Ty != nil {
			ret = decl.Output.Ty
		} else {
			ret = &hir.Ty{HirId: l.b.id(), Kind: &hir.TyTup{}}
		}
		args := &hir.GenericArgs{Constraints: []*hir.AssocItemConstraint{{HirId: l.b.id(), Ident: base.Ident{Name: "Output"}, GenArgs: &hir.GenericArgs{}, Kind: &hir.ConstraintEquality{Term: ret}}}}
		seg := hir.NewPathSegment(base.Ident{Name: "Future"}, l.b.id(), l.p.dres(fut))
		seg.Args = args
		tr := &hir.TraitRef{Path: &hir.Path{Res: l.p.dres(fut), Segments: []*hir.PathSegment{seg}}, HirRefId: l.b.id()}
		op := &hir.OpaqueTy{HirId: l.b.id(), DefId: it.asyncDef, Bounds: []*hir.PolyTraitRef{{TraitRef: tr}},
			Origin: hir.OpaqueTyOrigin{Kind: hir.OriginAsyncFn, Parent: it.def, InTraitOrImpl: ctx}}
		decl.Output.Ty = &hir.Ty{HirId: l.b.id(), Kind: op}
	}
	return hir.FnSig{Header: h, Decl: decl, Span: l.sp(it.pos)}
}

func (l *lw) fnBody(it *aItem) hir.BodyId {
	if !it.isAsync {
		return l.body(it.fn.params, it.body)
	}
	l.push(nil, nil)
	defer func() { l.sc = l.sc.parent }()
	// Params first (bound in the outer body), then the coroutine.
	var hps []*hir.Param
	for _, prm := range it.fn.params {
		name := prm.name
		if prm.self != "" {
			name = "self"
		}
		pid := l.b.id()
		pat := &hir.Pat{HirId: l.b.id(), DefaultBindingModes: true}
		if name == "" || name == "_" {
			pat.Kind = &hir.PatWild{}
		} else {
			pat.Kind = &hir.PatBinding{VarHirId: pat.HirId, Ident: base.Ident{Name: name}}
			l.sc.locals[name] = pat.HirId
		}
		hps = append(hps, &hir.Param{HirId: pid, Pat: pat})
	}
	c := &hir.Closure{DefId: it.asyncBdy, FnDecl: &hir.FnDecl{Splatted: -1}, CaptureClause: hir.CaptureByValue,
		Kind: hir.ClosureKind{Tag: hir.ClosureCoroutine, Coroutine: hir.CoroutineKind{Desugared: true, Desugaring: hir.DesugaringAsync, Source: hir.CoroutineSourceFn}}}
	c.Body = l.body(nil, it.body)
	v := &hir.Expr{HirId: l.b.id(), Kind: c}
	body := &hir.Body{Params: hps, Value: v}
	l.b.bodies[v.HirId.Local] = body
	return body.Id()
}

// dres returns Res::Def for d with the full kind payload.
func (p *rsProg) dres(d base.DefId) hir.Res {
	dd := p.tcx.DefData(d)
	k := hir.DefKind{Tag: dd.Kind, CtorOf: dd.CtorOf, CtorKind: dd.CtorKind, OfTrait: dd.ImplOfTrait}
	if dd.Kind == base.DefStatic && dd.StaticMut {
		k.Mutability = hir.Mut
	}
	return hir.Res{Kind: hir.ResDef, Def: k, DefId: d}
}
