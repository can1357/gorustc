package collect

import (
	"bufio"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// attrsParse parses the attributes written in src (outer attributes, or
// inner ones if src starts with `#!`) with the real parser.
func attrsParse(t testing.TB, src string) []*syntax.Attribute {
	t.Helper()
	if strings.TrimSpace(src) == "" {
		return nil
	}
	ts, err := syntax.Lex(src, 1, syntax.LexOptions{Edition: base.Edition2024, Strip: syntax.StripNothing})
	if err != nil {
		t.Fatalf("lex %q: %v", src, err)
	}
	sess := syntax.NewParseSess(nil)
	sess.DefaultEdition = base.Edition2024
	p := syntax.NewParser(sess, ts)
	var attrs []*syntax.Attribute
	if strings.HasPrefix(strings.TrimSpace(src), "#!") {
		attrs, err = p.ParseInnerAttributes()
	} else {
		attrs, err = p.ParseOuterAttributes()
	}
	if err != nil {
		t.Fatalf("parse %q: %v", src, err)
	}
	if p.Token().Kind != syntax.TokEOF {
		t.Fatalf("parse %q: trailing tokens", src)
	}
	return attrs
}

// attrsCrate configures one crate of an attrsProg.
type attrsCrate struct {
	name     string
	features []string
	sysroot  bool
	types    []session.CrateType
	cfg      []session.Cfg
	attrs    string // crate-level attributes (`#![..]`)
}

// attrsProg is a fake program for the attribute-driven providers: the
// definition table plus the inputs those providers read (attributes, item
// lists, features, HIR owners, associated items, coroutine kinds), served
// through ProvideFor fakes; the providers of this slice are installed with
// ProvideFor too.
type attrsProg struct {
	t        *testing.T
	tcx      *middle.Ctxt
	attrs    map[base.DefId][]*syntax.Attribute
	items    []*middle.ModuleItems
	modItems map[base.DefId]*middle.ModuleItems
	owners   map[base.DefId]*hir.OwnerInfo
	assoc    map[base.DefId]*ty.AssocItem
	coro     map[base.DefId]ty.CoroutineKind
	mainRes  map[base.CrateNum]hir.Res // the resolver's main_def per crate
}

func newAttrsProg(t *testing.T, crates ...attrsCrate) *attrsProg {
	g := &session.Graph{}
	var feats []*middle.Features
	for i, c := range crates {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(i), Name: c.name, IsSysroot: c.sysroot,
			Types: c.types, Cfg: session.NewCfgSet(c.cfg...)})
		feats = append(feats, middle.NewFeatures(c.features))
	}
	g.Root = base.CrateNum(len(crates) - 1)
	p := &attrsProg{
		t:        t,
		tcx:      middle.New(&session.Session{Graph: g}),
		attrs:    map[base.DefId][]*syntax.Attribute{},
		modItems: map[base.DefId]*middle.ModuleItems{},
		owners:   map[base.DefId]*hir.OwnerInfo{},
		assoc:    map[base.DefId]*ty.AssocItem{},
		coro:     map[base.DefId]ty.CoroutineKind{},
		mainRes:  map[base.CrateNum]hir.Res{},
	}
	for i, c := range crates {
		root := p.tcx.CreateCrateRoot(base.CrateNum(i), base.Span{})
		p.items = append(p.items, &middle.ModuleItems{CrateRoot: root, Submodules: []base.DefId{root}})
		p.modItems[root] = &middle.ModuleItems{}
		p.attrs[root] = attrsParse(t, c.attrs)
	}
	tcx := p.tcx
	middle.AttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []*syntax.Attribute { return p.attrs[d] })
	middle.HirCrateItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, c base.CrateNum) *middle.ModuleItems { return p.items[c] })
	middle.HirModuleItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *middle.ModuleItems {
		if m := p.modItems[d]; m != nil {
			return m
		}
		return &middle.ModuleItems{}
	})
	middle.CrateFeaturesQuery.ProvideFor(tcx, func(_ *middle.Ctxt, c base.CrateNum) *middle.Features { return feats[c] })
	middle.HirOwnerQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *hir.OwnerInfo {
		o := p.owners[d]
		if o == nil {
			base.Bugf("test: no HIR for %s", tcx.DefPathDebugStr(d))
		}
		return o
	})
	middle.AssociatedItemQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.AssocItem {
		a := p.assoc[d]
		if a == nil {
			base.Bugf("test: no associated item %s", tcx.DefPathDebugStr(d))
		}
		return a
	})
	middle.CoroutineKindQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) ty.CoroutineKind { return p.coro[d] })
	middle.MainDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, c base.CrateNum) hir.Res { return p.mainRes[c] })
	middle.CodegenFnAttrsQuery.ProvideFor(tcx, codegenFnAttrs)
	middle.IntrinsicQuery.ProvideFor(tcx, intrinsicRaw)
	middle.LookupStabilityQuery.ProvideFor(tcx, lookupStability)
	middle.LookupConstStabilityQuery.ProvideFor(tcx, lookupConstStability)
	middle.UpvarsMentionedQuery.ProvideFor(tcx, upvarsMentioned)
	return p
}

// attrsPathData returns the def path component of a definition of kind k.
func attrsPathData(k base.DefKind, name string) ty.DefPathData {
	switch k {
	case base.DefImpl:
		return ty.DefPathData{Kind: ty.DPImpl}
	case base.DefForeignMod:
		return ty.DefPathData{Kind: ty.DPForeignMod}
	case base.DefUse:
		return ty.DefPathData{Kind: ty.DPUse}
	case base.DefClosure:
		return ty.DefPathData{Kind: ty.DPClosure}
	case base.DefCtor:
		return ty.DefPathData{Kind: ty.DPCtor}
	case base.DefMod, base.DefStruct, base.DefEnum, base.DefUnion, base.DefTrait, base.DefVariant,
		base.DefTyAlias, base.DefForeignTy, base.DefAssocTy, base.DefTyParam:
		return ty.DefPathData{Kind: ty.DPTypeNs, Name: name}
	}
	return ty.DefPathData{Kind: ty.DPValueNs, Name: name}
}

// def creates a definition of kind k named name under parent with the
// attributes written in attrSrc, and records it in the item lists the
// resolver would produce.
func (p *attrsProg) def(parent base.DefId, k base.DefKind, name, attrSrc string) base.DefId {
	return p.defWith(parent, middle.DefData{Kind: k}, name, attrSrc)
}

// defWith is def with a full DefData template (kind payloads).
func (p *attrsProg) defWith(parent base.DefId, tmpl middle.DefData, name, attrSrc string) base.DefId {
	d := p.tcx.CreateDef(parent, attrsPathData(tmpl.Kind, name), tmpl)
	p.attrs[d] = attrsParse(p.t, attrSrc)
	ci := p.items[d.Krate]
	pk := p.tcx.DefKind(parent)
	switch {
	case tmpl.Kind == base.DefAssocFn || tmpl.Kind == base.DefAssocConst || tmpl.Kind == base.DefAssocTy:
		if pk == base.DefTrait {
			ci.TraitItems = append(ci.TraitItems, d)
		} else {
			ci.ImplItems = append(ci.ImplItems, d)
		}
	case pk == base.DefForeignMod:
		ci.ForeignItems = append(ci.ForeignItems, d)
	case middle.IsOwnerKind(tmpl.Kind):
		ci.FreeItems = append(ci.FreeItems, d)
		m := p.tcx.ParentModule(d)
		p.modItems[m].FreeItems = append(p.modItems[m].FreeItems, d)
		if tmpl.Kind == base.DefMod {
			ci.Submodules = append(ci.Submodules, d)
			p.modItems[d] = &middle.ModuleItems{}
		}
	}
	return d
}

// root returns the root module of crate c.
func (p *attrsProg) root(c int) base.DefId { return middle.CrateRoot(base.CrateNum(c)) }

// attrsHB builds the HIR nodes of one owner, handing out local ids.
type attrsHB struct {
	owner  base.DefId
	next   hir.ItemLocalId
	bodies map[hir.ItemLocalId]*hir.Body
}

func newAttrsHB(owner base.DefId) *attrsHB {
	return &attrsHB{owner: owner, bodies: map[hir.ItemLocalId]*hir.Body{}}
}

func (b *attrsHB) id() hir.HirId {
	b.next++
	return hir.HirId{Owner: b.owner, Local: b.next}
}

// body registers a body with params and value.
func (b *attrsHB) body(params []*hir.Pat, value *hir.Expr) hir.BodyId {
	bd := &hir.Body{Value: value}
	for _, pat := range params {
		bd.Params = append(bd.Params, &hir.Param{HirId: b.id(), Pat: pat})
	}
	b.bodies[value.HirId.Local] = bd
	return bd.Id()
}

// bind returns a binding pattern `name`.
func (b *attrsHB) bind(name string) *hir.Pat {
	id := b.id()
	return &hir.Pat{HirId: id, Kind: &hir.PatBinding{VarHirId: id, Ident: base.Ident{Name: name}}}
}

// use returns a path expression naming the variable bound by pat.
func (b *attrsHB) use(pat *hir.Pat) *hir.Expr {
	id := b.id()
	res := hir.LocalRes(pat.HirId)
	name := pat.Kind.(*hir.PatBinding).Ident
	seg := hir.NewPathSegment(name, b.id(), res)
	return &hir.Expr{HirId: id, Kind: &hir.ExprPath{QPath: &hir.QPathResolved{Path: &hir.Path{Res: res, Segments: []*hir.PathSegment{seg}}}}}
}

// tup returns `(elems..)`.
func (b *attrsHB) tup(elems ...*hir.Expr) *hir.Expr {
	return &hir.Expr{HirId: b.id(), Kind: &hir.ExprTup{Elems: elems}}
}

// block returns `{ let pat = init; ...; tail }` from (pat, init) pairs.
func (b *attrsHB) block(lets [][2]any, tail *hir.Expr) *hir.Expr {
	blk := &hir.Block{HirId: b.id(), Expr: tail}
	for _, l := range lets {
		ls := &hir.LetStmt{HirId: b.id(), Pat: l[0].(*hir.Pat), Init: l[1].(*hir.Expr)}
		blk.Stmts = append(blk.Stmts, &hir.Stmt{HirId: b.id(), Kind: ls})
	}
	return &hir.Expr{HirId: b.id(), Kind: &hir.ExprBlock{Block: blk}}
}

// closure returns a closure expression for def with params and the body
// value.
func (b *attrsHB) closure(def base.DefId, params []*hir.Pat, value *hir.Expr) *hir.Expr {
	return &hir.Expr{HirId: b.id(), Kind: &hir.Closure{DefId: def, FnDecl: &hir.FnDecl{Splatted: -1}, Body: b.body(params, value)}}
}

// finish indexes the owner node.
func (b *attrsHB) finish(owner hir.OwnerNode) *hir.OwnerInfo {
	return hir.NewOwnerInfo(owner, int(b.next)+1, slices.Collect(maps.Values(b.bodies)), hir.AttributeMap{}, nil)
}

// fnItem installs the HIR of free fn def with the given header and body
// value (nil value: no body).
func (p *attrsProg) fnItem(def base.DefId, b *attrsHB, header hir.FnHeader, params []*hir.Pat, value *hir.Expr) {
	f := &hir.ItemFn{Sig: hir.FnSig{Header: header, Decl: &hir.FnDecl{Splatted: -1}}, Ident: base.Ident{Name: p.tcx.ItemName(def)},
		Generics: hir.EmptyGenerics}
	if value == nil {
		value = &hir.Expr{HirId: b.id(), Kind: &hir.ExprTup{}}
	} else {
		f.HasBody = true
	}
	f.Body = b.body(params, value)
	p.owners[def] = b.finish(&hir.Item{OwnerId: def, Kind: f})
}

// simpleFn installs a free fn with an empty body.
func (p *attrsProg) simpleFn(def base.DefId, header hir.FnHeader) {
	b := newAttrsHB(def)
	p.fnItem(def, b, header, nil, b.tup())
}

// attrsReadOut reads testdata/attrs/<name> (produced by regen.sh) as lines.
func attrsReadOut(t *testing.T, name string) []string {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", "attrs", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var lines []string
	s := bufio.NewScanner(f)
	for s.Scan() {
		lines = append(lines, s.Text())
	}
	return lines
}

// attrsOutMap reads an .out file of "key rest..." lines into a map.
func attrsOutMap(t *testing.T, name string) map[string]string {
	m := map[string]string{}
	for _, l := range attrsReadOut(t, name) {
		k, v, _ := strings.Cut(l, " ")
		m[k] = v
	}
	return m
}

// attrsMustUnsupported runs f and returns the message of the Unsupported ICE it
// must raise.
func attrsMustUnsupported(t *testing.T, f func()) string {
	t.Helper()
	var msg string
	func() {
		defer func() {
			ice, ok := recover().(*base.ICE)
			if !ok || !ice.Unsupported {
				t.Fatalf("expected unsupported ICE")
			}
			msg = ice.Msg
		}()
		f()
	}()
	return msg
}
