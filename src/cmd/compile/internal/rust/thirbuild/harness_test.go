package thirbuild

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// prog is a hand-built compilation: definitions, HIR owners and
// TypeckResults filled by the tests, served through query overrides.
type prog struct {
	t       *testing.T
	tcx     *middle.Ctxt
	files   map[base.Edition]*base.SourceFile
	root    base.DefId
	owners  map[base.DefId]*hir.OwnerInfo
	results map[base.DefId]*ty.TypeckResults
	typeOf  map[base.DefId]*ty.Ty
	adts    map[base.DefId]*ty.AdtDef
	assoc   map[base.DefId]*ty.AssocItems
	upvars  map[base.DefId]*middle.UpvarMap
	sigs    map[base.DefId]*ty.FnSig
	gens    map[base.DefId]*ty.Generics
	lang    *middle.LangItems
}

func newProg(t *testing.T) *prog {
	Provide()
	sm := base.NewSourceMap()
	p := &prog{
		t:       t,
		files:   map[base.Edition]*base.SourceFile{},
		owners:  map[base.DefId]*hir.OwnerInfo{},
		results: map[base.DefId]*ty.TypeckResults{},
		typeOf:  map[base.DefId]*ty.Ty{},
		adts:    map[base.DefId]*ty.AdtDef{},
		assoc:   map[base.DefId]*ty.AssocItems{},
		upvars:  map[base.DefId]*middle.UpvarMap{},
		sigs:    map[base.DefId]*ty.FnSig{},
		gens:    map[base.DefId]*ty.Generics{},
		lang:    middle.NewLangItems(),
	}
	for _, ed := range []base.Edition{base.Edition2021, base.Edition2024} {
		p.files[ed] = sm.AddFile("/t"+ed.String()+".rs", []byte(strings.Repeat(" ", 1<<16)), 0, ed)
	}
	g := &session.Graph{Crates: []*session.Crate{{Num: 0, Name: "t", Edition: base.Edition2024}}}
	p.tcx = middle.New(&session.Session{Graph: g, Sources: sm})
	tcx := p.tcx
	p.root = tcx.CreateCrateRoot(0, p.span(base.Edition2024))

	middle.HirOwnerQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *hir.OwnerInfo { return p.owners[d] })
	middle.TypeckRootQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.TypeckResults {
		r := p.results[d]
		if r == nil {
			t.Fatalf("no typeck results for %v", d)
		}
		r.Freeze()
		return r
	})
	middle.TypeOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Ty {
		if x := p.typeOf[d]; x != nil {
			return x
		}
		t.Fatalf("no type for %v", d)
		return nil
	})
	middle.FnSigQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.FnSig {
		if s := p.sigs[d]; s != nil {
			return s
		}
		return ty.NewFnSig(nil, ty.Types.Unit, false, ty.Safe, ty.AbiRust)
	})
	middle.GenericsOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Generics {
		if g := p.gens[d]; g != nil {
			return g
		}
		return ty.NewGenerics(base.NoDef, 0, nil, false)
	})
	middle.TraitDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.TraitDef { return &ty.TraitDef{Def: d} })
	middle.AdtDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AdtDef { return p.adts[d] })
	middle.AssociatedItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AssocItems { return p.assoc[d] })
	middle.UpvarsMentionedQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *middle.UpvarMap { return p.upvars[d] })
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return p.lang })
	middle.ParamEnvQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.ParamEnv { return ty.EmptyParamEnv })
	middle.CrateFeaturesQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) *middle.Features { return middle.NewFeatures(nil) })
	middle.CoroutineKindQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.CoroutineKind { return ty.CoroutineKind{} })
	return p
}

func (p *prog) span(ed base.Edition) base.Span {
	f := p.files[ed]
	return base.Span{Lo: f.Start + 1, Hi: f.Start + 2}
}

func (p *prog) def(parent base.DefId, kind base.DefKind, data ty.DefPathData) base.DefId {
	return p.tcx.CreateDef(parent, data, middle.DefData{Kind: kind})
}

// item creates a free definition named name.
func (p *prog) item(kind base.DefKind, name string) base.DefId {
	ns := ty.DPTypeNs
	if n, ok := kind.Namespace(); ok && n == base.ValueNS {
		ns = ty.DPValueNs
	}
	return p.def(p.root, kind, ty.DefPathData{Kind: ns, Name: name})
}

// fnDef creates a fn item of type `fn(inputs) -> output` (a FnDef type
// without generics).
func (p *prog) fnDef(name string, inputs []*ty.Ty, output *ty.Ty) (base.DefId, *ty.Ty) {
	d := p.item(base.DefFn, name)
	t := ty.NewFnDef(d, ty.GenericArgs{})
	p.sigs[d] = ty.NewFnSig(inputs, output, false, ty.Safe, ty.AbiRust)
	p.typeOf[d] = t
	return d, t
}

// structDef creates a struct with the named fields (tuple struct when names
// are "0", "1", ...), returning the def and the type.
func (p *prog) structDef(name string, fields ...string) (*ty.AdtDef, *ty.Ty) {
	d := p.item(base.DefStruct, name)
	v := ty.VariantDef{Def: d, Name: name, Discr: ty.VariantDiscr{Kind: ty.DiscrRelative}}
	for _, f := range fields {
		fd := p.def(d, base.DefField, ty.DefPathData{Kind: ty.DPValueNs, Name: f})
		v.Fields = append(v.Fields, ty.FieldDef{Did: fd, Name: f})
	}
	if len(fields) > 0 && fields[0] == "0" {
		v.HasCtor = true
		v.CtorDef = p.tcx.CreateDef(d, ty.DefPathData{Kind: ty.DPCtor}, middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfStruct, CtorKind: base.CtorFn})
	}
	adt := ty.NewAdtDef(d, ty.AdtStruct, []ty.VariantDef{v}, ty.ReprOptions{}, 0)
	p.adts[d] = adt
	return adt, ty.NewAdt(adt, ty.GenericArgs{})
}

// enumDef creates a fieldless enum with unit variants (explicit
// discriminant consts given in discrs: nil for relative).
func (p *prog) enumDef(name string, variants ...string) (*ty.AdtDef, *ty.Ty) {
	d := p.item(base.DefEnum, name)
	var vs []ty.VariantDef
	for i, vn := range variants {
		vd := p.def(d, base.DefVariant, ty.DefPathData{Kind: ty.DPTypeNs, Name: vn})
		ctor := p.tcx.CreateDef(vd, ty.DefPathData{Kind: ty.DPCtor}, middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfVariant, CtorKind: base.CtorConst})
		vs = append(vs, ty.VariantDef{Def: vd, Name: vn, HasCtor: true, CtorDef: ctor, Discr: ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: uint32(i)}})
	}
	adt := ty.NewAdtDef(d, ty.AdtEnum, vs, ty.ReprOptions{}, 0)
	p.adts[d] = adt
	return adt, ty.NewAdt(adt, ty.GenericArgs{})
}

// fb builds the HIR of one body owner, handing out local ids.
type fb struct {
	p      *prog
	def    base.DefId
	ed     base.Edition
	next   hir.ItemLocalId
	bodies map[hir.ItemLocalId]*hir.Body
	tr     *ty.TypeckResults
	sp     base.Span
	attrs  map[hir.ItemLocalId][]string
}

// fn starts the body of a new fn item in edition ed.
func (p *prog) fn(name string, ed base.Edition) *fb {
	d := p.item(base.DefFn, name)
	return p.body(d, ed)
}

func (p *prog) body(d base.DefId, ed base.Edition) *fb {
	b := &fb{p: p, def: d, ed: ed, bodies: map[hir.ItemLocalId]*hir.Body{}, tr: ty.NewTypeckResults(d), sp: p.span(ed), attrs: map[hir.ItemLocalId][]string{}}
	p.results[d] = b.tr
	return b
}

func (b *fb) id() hir.HirId {
	b.next++
	return hir.HirId{Owner: b.def, Local: b.next}
}

func (b *fb) typed(id hir.HirId, t *ty.Ty) {
	if t != nil {
		b.tr.NodeTypes().Insert(id, t)
	}
}

func (b *fb) ex(k hir.ExprKind, t *ty.Ty) *hir.Expr {
	e := &hir.Expr{HirId: b.id(), Kind: k, Span: b.sp}
	b.typed(e.HirId, t)
	return e
}

func (b *fb) tyOf(e *hir.Expr) *ty.Ty { return b.tr.NodeTypeOpt(e.HirId) }

func (b *fb) hirTy() *hir.Ty { return &hir.Ty{HirId: b.id(), Span: b.sp, Kind: &hir.TyTup{}} }

func (b *fb) lit(v uint64, t *ty.Ty) *hir.Expr {
	return b.ex(&hir.ExprLit{Lit: hir.Lit{Kind: hir.LitInt, Int: base.U128From64(v), Span: b.sp}}, t)
}

func (b *fb) litOf(l hir.Lit, t *ty.Ty) *hir.Expr {
	l.Span = b.sp
	return b.ex(&hir.ExprLit{Lit: l}, t)
}

func (b *fb) boolLit(v bool) *hir.Expr {
	return b.ex(&hir.ExprLit{Lit: hir.Lit{Kind: hir.LitBool, Bool: v, Span: b.sp}}, ty.Types.Bool)
}

func (b *fb) path(res hir.Res, t *ty.Ty, name string) *hir.Expr {
	e := b.ex(nil, t)
	seg := hir.NewPathSegment(base.Ident{Name: name, Span: b.sp}, b.id(), res)
	e.Kind = &hir.ExprPath{QPath: &hir.QPathResolved{Path: &hir.Path{Span: b.sp, Res: res, Segments: []*hir.PathSegment{seg}}}}
	return e
}

func (b *fb) local(p *hir.Pat) *hir.Expr {
	return b.path(hir.LocalRes(p.HirId), b.tr.NodeTypeOpt(p.HirId), p.Kind.(*hir.PatBinding).Ident.Name)
}

func (b *fb) fnPath(d base.DefId) *hir.Expr {
	return b.path(hir.DefRes(hir.Kind(base.DefFn), d), b.p.typeOf[d], b.p.tcx.ItemName(d))
}

func (b *fb) call(fn *hir.Expr, t *ty.Ty, args ...*hir.Expr) *hir.Expr {
	return b.ex(&hir.ExprCall{Fn: fn, Args: args}, t)
}

func (b *fb) ref(e *hir.Expr) *hir.Expr {
	var t *ty.Ty
	if et := b.tyOf(e); et != nil {
		t = ty.NewImmRef(et)
	}
	return b.ex(&hir.ExprAddrOf{Kind: hir.BorrowRef, Mutbl: hir.Not, Expr: e}, t)
}

func (b *fb) refMut(e *hir.Expr) *hir.Expr {
	var t *ty.Ty
	if et := b.tyOf(e); et != nil {
		t = ty.NewMutRef(et)
	}
	return b.ex(&hir.ExprAddrOf{Kind: hir.BorrowRef, Mutbl: hir.Mut, Expr: e}, t)
}

func (b *fb) deref(e *hir.Expr, t *ty.Ty) *hir.Expr {
	return b.ex(&hir.ExprUnary{Op: hir.UnDeref, Expr: e}, t)
}

func (b *fb) block(t *ty.Ty, tail *hir.Expr, stmts ...*hir.Stmt) *hir.Block {
	blk := &hir.Block{HirId: b.id(), Stmts: stmts, Expr: tail, Span: b.sp}
	b.typed(blk.HirId, t)
	return blk
}

func (b *fb) blockE(t *ty.Ty, tail *hir.Expr, stmts ...*hir.Stmt) *hir.Expr {
	return b.ex(&hir.ExprBlock{Block: b.block(t, tail, stmts...)}, t)
}

func (b *fb) semi(e *hir.Expr) *hir.Stmt {
	return &hir.Stmt{HirId: b.id(), Kind: &hir.StmtSemi{Expr: e}, Span: b.sp}
}

func (b *fb) exprStmt(e *hir.Expr) *hir.Stmt {
	return &hir.Stmt{HirId: b.id(), Kind: &hir.StmtExpr{Expr: e}, Span: b.sp}
}

func (b *fb) let(pat *hir.Pat, init *hir.Expr) *hir.Stmt {
	return b.letElse(pat, init, nil)
}

func (b *fb) letElse(pat *hir.Pat, init *hir.Expr, els *hir.Block) *hir.Stmt {
	l := &hir.LetStmt{Pat: pat, Init: init, Els: els, HirId: b.id(), Span: b.sp}
	return &hir.Stmt{HirId: b.id(), Kind: l, Span: b.sp}
}

func (b *fb) superLet(pat *hir.Pat, init *hir.Expr) *hir.Stmt {
	s := b.let(pat, init)
	s.Kind.(*hir.LetStmt).Super = true
	return s
}

// bind builds a binding pattern of type t with the given (final) mode.
func (b *fb) bind(name string, mode hir.BindingMode, t *ty.Ty) *hir.Pat {
	id := b.id()
	p := &hir.Pat{HirId: id, Span: b.sp, DefaultBindingModes: true,
		Kind: &hir.PatBinding{Mode: mode, VarHirId: id, Ident: base.Ident{Name: name, Span: b.sp}}}
	b.typed(id, t)
	b.tr.PatBindingModes().Insert(id, mode)
	return p
}

func (b *fb) pat(k hir.PatKind, t *ty.Ty) *hir.Pat {
	p := &hir.Pat{HirId: b.id(), Span: b.sp, Kind: k, DefaultBindingModes: true}
	b.typed(p.HirId, t)
	return p
}

func (b *fb) wild(t *ty.Ty) *hir.Pat { return b.pat(&hir.PatWild{}, t) }

func (b *fb) ifE(cond *hir.Expr, then *hir.Expr, els *hir.Expr, t *ty.Ty) *hir.Expr {
	return b.ex(&hir.ExprIf{Cond: cond, Then: then, Else: els}, t)
}

func (b *fb) letE(p *hir.Pat, init *hir.Expr) *hir.Expr {
	return b.ex(&hir.LetExpr{Pat: p, Init: init, Span: b.sp}, ty.Types.Bool)
}

func (b *fb) arm(p *hir.Pat, guard, body *hir.Expr) *hir.Arm {
	return &hir.Arm{HirId: b.id(), Span: b.sp, Pat: p, Guard: guard, Body: body}
}

func (b *fb) matchE(scrut *hir.Expr, t *ty.Ty, arms ...*hir.Arm) *hir.Expr {
	return b.ex(&hir.ExprMatch{Scrutinee: scrut, Arms: arms}, t)
}

func (b *fb) binary(op hir.BinOpKind, l, r *hir.Expr, t *ty.Ty) *hir.Expr {
	return b.ex(&hir.ExprBinary{Op: hir.BinOp{Node: op, Span: b.sp}, Lhs: l, Rhs: r}, t)
}

func (b *fb) tup(t *ty.Ty, es ...*hir.Expr) *hir.Expr { return b.ex(&hir.ExprTup{Elems: es}, t) }

func (b *fb) arr(t *ty.Ty, es ...*hir.Expr) *hir.Expr { return b.ex(&hir.ExprArray{Elems: es}, t) }

func (b *fb) field(e *hir.Expr, name string, idx int, t *ty.Ty) *hir.Expr {
	f := b.ex(&hir.ExprFieldAccess{Expr: e, Field: base.Ident{Name: name, Span: b.sp}}, t)
	b.tr.FieldIndices().Insert(f.HirId, idx)
	return f
}

func (b *fb) cast(e *hir.Expr, t *ty.Ty) *hir.Expr {
	return b.ex(&hir.ExprCast{Expr: e, Ty: b.hirTy()}, t)
}

func (b *fb) adjust(e *hir.Expr, adjs ...ty.Adjustment) *hir.Expr {
	b.tr.Adjustments().Insert(e.HirId, adjs)
	return e
}

// finish builds the fn item with the given parameters, body value and
// signature, and indexes the owner.
func (b *fb) finish(params []*hir.Param, value *hir.Expr, sig *ty.FnSig) {
	decl := &hir.FnDecl{Splatted: -1}
	for range params {
		decl.Inputs = append(decl.Inputs, b.hirTy())
	}
	b.bodies[value.HirId.Local] = &hir.Body{Params: params, Value: value}
	item := &hir.Item{OwnerId: b.def, Span: b.sp, Kind: &hir.ItemFn{
		Sig: hir.FnSig{Decl: decl, Span: b.sp}, Ident: base.Ident{Name: b.p.tcx.ItemName(b.def), Span: b.sp},
		Generics: &hir.Generics{}, Body: hir.BodyId{HirId: value.HirId}, HasBody: true}}
	b.index(item)
	if sig == nil {
		sig = ty.NewFnSig(nil, ty.Types.Unit, false, ty.Safe, ty.AbiRust)
	}
	b.tr.LiberatedFnSigs().Insert(hir.MakeOwnerHirId(b.def), sig)
}

// finishConst builds a const item with the given body value.
func (b *fb) finishConst(value *hir.Expr) {
	b.bodies[value.HirId.Local] = &hir.Body{Value: value}
	item := &hir.Item{OwnerId: b.def, Span: b.sp, Kind: &hir.ItemConst{
		Ident: base.Ident{Name: b.p.tcx.ItemName(b.def), Span: b.sp}, Generics: &hir.Generics{},
		Ty: b.hirTy(), Rhs: &hir.ConstItemRhs{Body: hir.BodyId{HirId: value.HirId}}}}
	b.index(item)
	b.tr.NodeTypes().Insert(hir.MakeOwnerHirId(b.def), b.tyOf(value))
}

func (b *fb) index(item *hir.Item) {
	bodies := make([]*hir.Body, 0, len(b.bodies))
	for _, body := range b.bodies {
		bodies = append(bodies, body)
	}
	var keys []hir.ItemLocalId
	for id := range b.attrs {
		keys = append(keys, id)
	}
	slices.Sort(keys)
	vals := make([][]*syntax.Attribute, len(keys))
	for i, id := range keys {
		for _, n := range b.attrs[id] {
			vals[i] = append(vals[i], wordAttr(n))
		}
	}
	b.p.owners[b.def] = hir.NewOwnerInfo(item, int(b.next)+1, bodies, hir.NewAttributeMap(keys, vals, nil), nil)
}

// wordAttr builds the outer word attribute `#[name]`.
func wordAttr(name string) *syntax.Attribute {
	sm := base.NewSourceMap()
	f := sm.AddFile("attrs.rs", []byte("#["+name+"]"), 0, base.Edition2021)
	ts, err := syntax.LexFile(f)
	if err != nil {
		base.Bugf("test: lex %q: %v", name, err)
	}
	trees := ts.Trees()
	g := trees[len(trees)-1].Group
	id, _, _ := g.Stream.Trees()[0].Token.Ident()
	item := syntax.AttrItem{Path: syntax.PathFromIdent(id), Span: id.Span}
	return syntax.MkAttrFromItem(&syntax.AttrIdGenerator{}, item, ts, syntax.AttrOuter, id.Span)
}

// trait creates a trait with Self and the given extra type parameters.
func (p *prog) trait(name string, params ...string) base.DefId {
	d := p.item(base.DefTrait, name)
	own := []ty.GenericParamDef{{Name: "Self", Def: d, Index: 0, Kind: ty.TypeParamKind}}
	for i, n := range params {
		pd := p.def(d, base.DefTyParam, ty.DefPathData{Kind: ty.DPTypeNs, Name: n})
		own = append(own, ty.GenericParamDef{Name: n, Def: pd, Index: uint32(i + 1), Kind: ty.TypeParamKind})
	}
	p.gens[d] = ty.NewGenerics(base.NoDef, 0, own, true)
	return d
}

// goldenTy renders types for the golden files with a small renderer local
// to the tests, so that goldens do not change when ty's path printing does
// (definitions print as their own name).
func goldenTy(tcx *middle.Ctxt) func(*ty.Ty) string {
	var r func(t *ty.Ty) string
	list := func(ts []*ty.Ty) string {
		s := make([]string, len(ts))
		for i, t := range ts {
			s[i] = r(t)
		}
		return strings.Join(s, ", ")
	}
	name := func(d base.DefId) string {
		if n, ok := tcx.OptItemName(d); ok {
			return n
		}
		return d.String()
	}
	args := func(a ty.GenericArgs) string {
		var tys []*ty.Ty
		for _, g := range a.Slice() {
			if g.IsType() {
				tys = append(tys, g.Ty())
			}
		}
		if len(tys) == 0 {
			return ""
		}
		return "<" + list(tys) + ">"
	}
	r = func(t *ty.Ty) string {
		switch t.Kind() {
		case ty.Adt:
			return name(t.AdtDef().Did) + args(t.Args())
		case ty.Ref:
			return "&" + t.Mutbl().PrefixStr() + r(t.Elem())
		case ty.RawPtr:
			return "*" + t.Mutbl().PtrStr() + " " + r(t.Elem())
		case ty.Tuple:
			if t.TupleFields().Len() == 1 {
				return "(" + r(t.TupleFields().At(0)) + ",)"
			}
			return "(" + list(t.TupleFields().Slice()) + ")"
		case ty.Array:
			n, _ := t.ArrayLen().TryToTargetUsize()
			return "[" + r(t.Elem()) + "; " + strconv.FormatUint(n, 10) + "]"
		case ty.Slice:
			return "[" + r(t.Elem()) + "]"
		case ty.FnDef:
			return "fn-item " + name(t.DefId()) + args(t.Args())
		case ty.FnPtr:
			return "fn(" + list(t.FnSig().Inputs()) + ") -> " + r(t.FnSig().Output())
		case ty.Closure:
			return "closure " + tcx.DefPathDebugStr(t.DefId())
		}
		return t.String()
	}
	return r
}
