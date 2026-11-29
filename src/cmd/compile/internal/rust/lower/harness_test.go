package lower

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// This file is test scaffolding: it parses a single already-expanded file,
// assigns NodeIds, collects definitions and (in miniresolve_test.go)
// resolves names well enough to drive lowering. It is not a name resolver.

// testCrate is one parsed and collected test crate.
type testCrate struct {
	t     testing.TB
	tcx   *middle.Ctxt
	sm    *base.SourceMap
	file  *base.SourceFile
	krate base.CrateNum
	ast   *syntax.Crate

	nodeDefs  map[syntax.NodeId]base.DefId
	owners    map[base.DefId]AstOwner
	ownerList []base.DefId
	synth     map[synthKey]base.DefId
	lang      *middle.LangItems
	features  []string

	// Resolution results.
	partial map[syntax.NodeId]PartialRes
	imports map[syntax.NodeId]hir.PerNS[hir.Res]
	labels  map[syntax.NodeId]syntax.NodeId

	// fake "std" crate (CrateNum 1) for names a snippet uses from std.
	fakeRoot base.DefId
	fakeDefs map[string]base.DefId
}

type synthKey struct {
	kind SyntheticConst
	id   syntax.NodeId
}

// newTestCrate parses src as the root of crate 0 and runs the mini def
// collector and resolver.
func newTestCrate(t testing.TB, src string, ed base.Edition) *testCrate {
	t.Helper()
	sm := base.NewSourceMap()
	file := sm.AddFile("test.rs", []byte(src), 0, ed)
	sess := syntax.NewParseSess(sm)
	sess.DefaultEdition = ed
	ast, err := syntax.ParseFile(sess, file)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	expandBuiltins(t, sess, "test", ed, ast)
	ia := &idAssigner{next: syntax.CrateNodeId}
	ia.VisitCrate(ia, ast)

	g := &session.Graph{Crates: []*session.Crate{
		{Num: 0, Name: "test", Edition: ed, Cfg: session.NewCfgSet()},
		{Num: 1, Name: "std", Edition: base.Edition2024, Cfg: session.NewCfgSet()},
	}}
	tcx := middle.New(&session.Session{Graph: g, Sources: sm})
	c := &testCrate{
		t: t, tcx: tcx, sm: sm, file: file, krate: 0, ast: ast,
		nodeDefs: map[syntax.NodeId]base.DefId{},
		owners:   map[base.DefId]AstOwner{},
		synth:    map[synthKey]base.DefId{},
		lang:     middle.NewLangItems(),
		partial:  map[syntax.NodeId]PartialRes{},
		imports:  map[syntax.NodeId]hir.PerNS[hir.Res]{},
		labels:   map[syntax.NodeId]syntax.NodeId{},
		fakeDefs: map[string]base.DefId{},
	}
	root := tcx.CreateCrateRoot(0, ast.Spans.InnerSpan)
	c.fakeRoot = tcx.CreateCrateRoot(1, base.Span{})
	c.nodeDefs[syntax.CrateNodeId] = root
	c.addOwner(root, AstOwner{Kind: AstOwnerCrate, Crate: ast})
	for _, a := range ast.Attrs {
		if a.Kind == syntax.AttrNormal && a.Normal.Item.Path.Is("feature") && a.Normal.Item.Args.Kind == syntax.AttrArgsDelimited {
			for _, tt := range a.Normal.Item.Args.Delim.Tokens.Trees() {
				if tt.Group == nil && tt.Token.Kind == syntax.TokIdent {
					id, _, _ := tt.Token.Ident()
					c.features = append(c.features, id.Name)
				}
			}
		}
	}
	dc := &defCollector{c: c, parent: root}
	for _, it := range ast.Items {
		dc.VisitItem(dc, it)
	}
	c.defineFakeLangItems()
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return c.lang })
	feats := middle.NewFeatures(c.features)
	middle.CrateFeaturesQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) *middle.Features { return feats })
	middle.AttrsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) []*syntax.Attribute { return nil })
	newMiniResolver(c).resolveCrate()
	return c
}

func (c *testCrate) addOwner(def base.DefId, o AstOwner) {
	c.owners[def] = o
	c.ownerList = append(c.ownerList, def)
}

// Owner implements Resolver.
func (c *testCrate) Owner(_ *middle.Ctxt, def base.DefId) OwnerResolution {
	o, ok := c.owners[def]
	if !ok {
		base.Bugf("test resolver: %v is not an owner", def)
	}
	return &testOwner{c: c, ast: o}
}

type testOwner struct {
	c   *testCrate
	ast AstOwner
}

func (o *testOwner) Ast() AstOwner { return o.ast }
func (o *testOwner) PartialRes(id syntax.NodeId) (PartialRes, bool) {
	r, ok := o.c.partial[id]
	return r, ok
}
func (o *testOwner) ImportRes(id syntax.NodeId) (hir.PerNS[hir.Res], bool) {
	r, ok := o.c.imports[id]
	return r, ok
}
func (o *testOwner) LabelRes(id syntax.NodeId) (syntax.NodeId, bool) {
	r, ok := o.c.labels[id]
	return r, ok
}
func (o *testOwner) DefId(id syntax.NodeId) (base.DefId, bool) {
	d, ok := o.c.nodeDefs[id]
	return d, ok
}
func (o *testOwner) SyntheticDefId(kind SyntheticConst, id syntax.NodeId) (base.DefId, bool) {
	d, ok := o.c.synth[synthKey{kind, id}]
	return d, ok
}
func (o *testOwner) TraitMap(syntax.NodeId) []hir.TraitCandidate { return nil }

// lowerAll lowers every owner of the crate through the hir_owner query.
func (c *testCrate) lowerAll() map[base.DefId]*hir.OwnerInfo {
	out := map[base.DefId]*hir.OwnerInfo{}
	for _, d := range c.ownerList {
		out[d] = LowerOwner(c.tcx, c, d)
	}
	return out
}

// ---- NodeId assignment ----

type idAssigner struct {
	syntax.DefaultMutVisitor
	next syntax.NodeId
}

func (a *idAssigner) VisitId(_ syntax.MutVisitor, id *syntax.NodeId) {
	*id = a.next
	a.next++
}

// ---- definition collection ----

type defCollector struct {
	syntax.DefaultVisitor
	c      *testCrate
	parent base.DefId
	// universal is set while visiting the parameter types of a fn item.
	universal bool
}

func (dc *defCollector) create(id syntax.NodeId, kind base.DefKind, data ty.DefPathData, sp base.Span, tmpl middle.DefData) base.DefId {
	tmpl.Kind = kind
	tmpl.Span = sp
	d := dc.c.tcx.CreateDef(dc.parent, data, tmpl)
	if id != syntax.DummyNodeId {
		dc.c.nodeDefs[id] = d
	}
	return d
}

func (dc *defCollector) with(parent base.DefId, f func()) {
	saved := dc.parent
	dc.parent = parent
	f()
	dc.parent = saved
}

func typeNs(name string) ty.DefPathData  { return ty.DefPathData{Kind: ty.DPTypeNs, Name: name} }
func valueNs(name string) ty.DefPathData { return ty.DefPathData{Kind: ty.DPValueNs, Name: name} }

func (dc *defCollector) recordLang(attrs []*syntax.Attribute, def base.DefId) {
	for _, a := range attrs {
		if a.Kind != syntax.AttrNormal || !a.Normal.Item.Path.Is("lang") || a.Normal.Item.Args.Kind != syntax.AttrArgsEq {
			continue
		}
		lit, ok := a.Normal.Item.Args.Expr.Kind.(*syntax.ExprLit)
		if !ok {
			continue
		}
		v, err := syntax.LitValueFromToken(lit.Lit)
		if err != nil {
			continue
		}
		if li, ok := middle.LangItemFromName(v.Str); ok {
			dc.c.lang.Set(li, def)
		}
	}
}

func (dc *defCollector) VisitItem(v syntax.Visitor, it *syntax.Item) {
	var kind base.DefKind
	var data ty.DefPathData
	tmpl := middle.DefData{}
	name, _ := syntax.ItemIdent(it.Kind)
	switch k := it.Kind.(type) {
	case *syntax.ItemExternCrate:
		kind, data = base.DefExternCrate, typeNs(name.Name)
	case *syntax.ItemUse:
		kind, data = base.DefUse, ty.DefPathData{Kind: ty.DPUse}
	case *syntax.StaticItem:
		kind, data = base.DefStatic, valueNs(name.Name)
		tmpl.StaticMut = k.Mutability == syntax.MutMut
	case *syntax.ConstItem, *syntax.ConstBlockItem:
		kind, data = base.DefConst, valueNs(name.Name)
	case *syntax.Fn:
		kind, data = base.DefFn, valueNs(name.Name)
	case *syntax.ItemMod:
		kind, data = base.DefMod, typeNs(name.Name)
	case *syntax.ForeignMod:
		kind, data = base.DefForeignMod, ty.DefPathData{Kind: ty.DPForeignMod}
	case *syntax.InlineAsm:
		kind, data = base.DefGlobalAsm, ty.DefPathData{Kind: ty.DPGlobalAsm}
	case *syntax.TyAlias:
		kind, data = base.DefTyAlias, typeNs(name.Name)
	case *syntax.ItemEnum:
		kind, data = base.DefEnum, typeNs(name.Name)
	case *syntax.ItemStruct:
		kind, data = base.DefStruct, typeNs(name.Name)
	case *syntax.ItemUnion:
		kind, data = base.DefUnion, typeNs(name.Name)
	case *syntax.Trait:
		kind, data = base.DefTrait, typeNs(name.Name)
	case *syntax.TraitAlias:
		kind, data = base.DefTraitAlias, typeNs(name.Name)
	case *syntax.Impl:
		kind, data = base.DefImpl, ty.DefPathData{Kind: ty.DPImpl}
		tmpl.ImplOfTrait = k.OfTrait != nil
	case *syntax.ItemMacroDef:
		kind, data = base.DefMacro, ty.DefPathData{Kind: ty.DPMacroNs, Name: name.Name}
		tmpl.MacroKind = base.MacroBang
	default:
		dc.c.t.Fatalf("defCollector: unsupported item %T", it.Kind)
	}
	tmpl.Node = it
	def := dc.create(it.ID, kind, data, it.Span, tmpl)
	dc.c.addOwner(def, AstOwner{Kind: AstOwnerItem, Item: it})
	dc.recordLang(it.Attrs, def)
	dc.with(def, func() {
		switch k := it.Kind.(type) {
		case *syntax.ItemUse:
			dc.collectUseTree(&k.Tree)
		case *syntax.ConstBlockItem:
			dc.VisitBlock(v, k.Block)
		default:
			syntax.WalkItem(v, it)
		}
	})
}

func (dc *defCollector) collectUseTree(t *syntax.UseTree) {
	for i := range t.Nested {
		n := &t.Nested[i]
		d := dc.create(n.ID, base.DefUse, ty.DefPathData{Kind: ty.DPUse}, n.Tree.Prefix.Span, middle.DefData{})
		dc.with(d, func() { dc.collectUseTree(&n.Tree) })
	}
}

func (dc *defCollector) VisitAssocItem(v syntax.Visitor, it *syntax.AssocItem, ctxt syntax.AssocCtxt) {
	var kind base.DefKind
	var data ty.DefPathData
	switch k := it.Kind.(type) {
	case *syntax.ConstItem:
		kind, data = base.DefAssocConst, valueNs(k.Ident.Name)
	case *syntax.Fn:
		kind, data = base.DefAssocFn, valueNs(k.Ident.Name)
	case *syntax.TyAlias:
		kind, data = base.DefAssocTy, typeNs(k.Ident.Name)
	default:
		dc.c.t.Fatalf("defCollector: unsupported assoc item %T", it.Kind)
	}
	def := dc.create(it.ID, kind, data, it.Span, middle.DefData{Node: it})
	o := AstOwner{Kind: AstOwnerImplItem, Assoc: it}
	if ctxt == syntax.AssocTrait {
		o.Kind = AstOwnerTraitItem
	}
	dc.c.addOwner(def, o)
	dc.recordLang(it.Attrs, def)
	dc.with(def, func() { syntax.WalkAssocItem(v, it, ctxt) })
}

func (dc *defCollector) VisitForeignItem(v syntax.Visitor, it *syntax.ForeignItem) {
	var kind base.DefKind
	var data ty.DefPathData
	switch k := it.Kind.(type) {
	case *syntax.StaticItem:
		kind, data = base.DefStatic, valueNs(k.Ident.Name)
	case *syntax.Fn:
		kind, data = base.DefFn, valueNs(k.Ident.Name)
	case *syntax.TyAlias:
		kind, data = base.DefForeignTy, typeNs(k.Ident.Name)
	}
	def := dc.create(it.ID, kind, data, it.Span, middle.DefData{Node: it})
	dc.c.addOwner(def, AstOwner{Kind: AstOwnerForeignItem, Foreign: it})
	dc.recordLang(it.Attrs, def)
	dc.with(def, func() { syntax.WalkForeignItem(v, it) })
}

func (dc *defCollector) VisitFn(v syntax.Visitor, fk syntax.FnKind, attrs []*syntax.Attribute, sp base.Span, id syntax.NodeId) {
	if fk.Kind == syntax.FnKindClosure {
		syntax.WalkFn(v, fk)
		return
	}
	f := fk.Fn
	v.VisitGenerics(v, &f.Generics)
	saved := dc.universal
	dc.universal = fk.Ctxt.Kind != syntax.FnCtxtForeign
	for _, p := range f.Sig.Decl.Inputs {
		if id, ok := p.ConstParamIdent(); ok {
			dc.create(p.ID, base.DefConstParam, typeNs(id.Name), p.Span, middle.DefData{})
		}
		v.VisitParam(v, p)
	}
	dc.universal = false
	if m := f.Sig.Header.CoroutineMarker; m != nil {
		dc.create(m.ReturnImplTraitID, base.DefOpaqueTy, ty.DefPathData{Kind: ty.DPOpaqueTy}, f.Sig.Span, middle.DefData{})
	}
	if f.Sig.Decl.Output.Ty != nil {
		v.VisitTy(v, f.Sig.Decl.Output.Ty)
	}
	dc.universal = saved
	if f.Contract != nil {
		v.VisitContract(v, f.Contract)
	}
	if f.Body != nil {
		if m := f.Sig.Header.CoroutineMarker; m != nil {
			d := dc.create(m.ClosureID, base.DefClosure, ty.DefPathData{Kind: ty.DPClosure}, f.Body.Span, middle.DefData{})
			dc.with(d, func() { v.VisitBlock(v, f.Body) })
		} else {
			v.VisitBlock(v, f.Body)
		}
	}
}

func (dc *defCollector) VisitParam(v syntax.Visitor, p *syntax.Param) {
	v.VisitPat(v, p.Pat)
	v.VisitTy(v, p.Ty)
}

func (dc *defCollector) VisitGenericParam(v syntax.Visitor, p *syntax.GenericParam) {
	switch p.Kind.(type) {
	case *syntax.GenericParamLifetime:
		dc.create(p.ID, base.DefLifetimeParam, ty.DefPathData{Kind: ty.DPLifetimeNs, Name: p.Ident.Name}, p.Ident.Span, middle.DefData{})
	case *syntax.GenericParamType:
		dc.create(p.ID, base.DefTyParam, typeNs(p.Ident.Name), p.Ident.Span, middle.DefData{})
	case *syntax.GenericParamConst:
		dc.create(p.ID, base.DefConstParam, typeNs(p.Ident.Name), p.Ident.Span, middle.DefData{})
	}
	saved := dc.universal
	dc.universal = false
	syntax.WalkGenericParam(v, p)
	dc.universal = saved
}

func (dc *defCollector) VisitVariant(v syntax.Visitor, vr *syntax.Variant) {
	d := dc.create(vr.ID, base.DefVariant, typeNs(vr.Ident.Name), vr.Span, middle.DefData{})
	dc.with(d, func() {
		dc.ctor(&vr.Data, base.CtorOfVariant)
		syntax.WalkVariant(v, vr)
	})
}

func (dc *defCollector) ctor(vd *syntax.VariantData, of base.CtorOf) {
	switch vd.Kind {
	case syntax.VariantTuple:
		dc.create(vd.CtorID, base.DefCtor, ty.DefPathData{Kind: ty.DPCtor}, base.Span{}, middle.DefData{CtorOf: of, CtorKind: base.CtorFn})
	case syntax.VariantUnit:
		dc.create(vd.CtorID, base.DefCtor, ty.DefPathData{Kind: ty.DPCtor}, base.Span{}, middle.DefData{CtorOf: of, CtorKind: base.CtorConst})
	}
}

func (dc *defCollector) VisitVariantData(v syntax.Visitor, vd *syntax.VariantData) {
	if k, ok := dc.c.tcx.DefData(dc.parent).Kind, true; ok && (k == base.DefStruct || k == base.DefUnion) {
		dc.ctor(vd, base.CtorOfStruct)
	}
	syntax.WalkVariantData(v, vd)
}

func (dc *defCollector) VisitFieldDef(v syntax.Visitor, f *syntax.FieldDef) {
	name := f.Ident.Name
	if name == "" {
		name = "_"
	}
	d := dc.create(f.ID, base.DefField, valueNs(name), f.Span, middle.DefData{})
	dc.with(d, func() { syntax.WalkFieldDef(v, f) })
}

func (dc *defCollector) VisitAnonConst(v syntax.Visitor, c *syntax.AnonConst) {
	d := dc.create(c.ID, base.DefAnonConst, ty.DefPathData{Kind: ty.DPAnonConst}, c.Value.Span, middle.DefData{})
	saved := dc.universal
	dc.universal = false
	dc.with(d, func() { syntax.WalkAnonConst(v, c) })
	dc.universal = saved
}

func (dc *defCollector) VisitExpr(v syntax.Visitor, e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.Closure:
		d := dc.create(e.ID, base.DefClosure, ty.DefPathData{Kind: ty.DPClosure}, e.Span, middle.DefData{})
		dc.with(d, func() {
			if m := k.CoroutineMarker; m != nil {
				for _, p := range k.FnDecl.Inputs {
					v.VisitParam(v, p)
				}
				if k.FnDecl.Output.Ty != nil {
					v.VisitTy(v, k.FnDecl.Output.Ty)
				}
				inner := dc.create(m.ClosureID, base.DefClosure, ty.DefPathData{Kind: ty.DPClosure}, k.Body.Span, middle.DefData{})
				dc.with(inner, func() { v.VisitExpr(v, k.Body) })
				return
			}
			syntax.WalkExpr(v, e)
		})
		return
	case *syntax.ExprGen:
		d := dc.create(e.ID, base.DefClosure, ty.DefPathData{Kind: ty.DPClosure}, e.Span, middle.DefData{})
		dc.with(d, func() { syntax.WalkExpr(v, e) })
		return
	case *syntax.ExprConstBlock:
		d := dc.create(k.AnonConst.ID, base.DefInlineConst, ty.DefPathData{Kind: ty.DPAnonConst}, e.Span, middle.DefData{})
		dc.with(d, func() { v.VisitExpr(v, k.AnonConst.Value) })
		return
	}
	syntax.WalkExpr(v, e)
}

func (dc *defCollector) VisitTy(v syntax.Visitor, t *syntax.Ty) {
	switch k := t.Kind.(type) {
	case *syntax.TyImplTrait:
		if dc.universal {
			name := "impl " + syntax.BoundsToString(k.Bounds, nil)
			d := dc.create(k.ID, base.DefTyParam, typeNs(name), t.Span, middle.DefData{})
			dc.with(d, func() { syntax.WalkTy(v, t) })
		} else {
			d := dc.create(k.ID, base.DefOpaqueTy, ty.DefPathData{Kind: ty.DPOpaqueTy}, t.Span, middle.DefData{})
			dc.with(d, func() { syntax.WalkTy(v, t) })
		}
		return
	case *syntax.FnPtrTy:
		saved := dc.universal
		dc.universal = false
		syntax.WalkTy(v, t)
		dc.universal = saved
		return
	case *syntax.TyPat:
		if r, ok := k.Pat.Kind.(*syntax.TyPatRange); ok {
			if r.Start == nil {
				dc.c.synth[synthKey{SyntheticPatTyRangeMin, k.Pat.ID}] = dc.create(syntax.DummyNodeId, base.DefAnonConst, ty.DefPathData{Kind: ty.DPAnonConst}, t.Span, middle.DefData{})
			}
			if r.End == nil {
				dc.c.synth[synthKey{SyntheticPatTyRangeMax, k.Pat.ID}] = dc.create(syntax.DummyNodeId, base.DefAnonConst, ty.DefPathData{Kind: ty.DPAnonConst}, t.Span, middle.DefData{})
			}
		}
	}
	syntax.WalkTy(v, t)
}

func (dc *defCollector) VisitFnRetTy(v syntax.Visitor, r *syntax.FnRetTy) {
	saved := dc.universal
	dc.universal = false
	syntax.WalkFnRetTy(v, r)
	dc.universal = saved
}

// ---- fake std ----

var fakeLangItems = []middle.LangItem{
	middle.LangItemTryTraitBranch, middle.LangItemTryTraitFromResidual, middle.LangItemTryTraitFromOutput,
	middle.LangItemTryTraitFromYeet, middle.LangItemResidualIntoTryType, middle.LangItemControlFlowContinue,
	middle.LangItemControlFlowBreak, middle.LangItemOptionSome, middle.LangItemOptionNone,
	middle.LangItemIntoIterIntoIter, middle.LangItemIteratorNext, middle.LangItemRange, middle.LangItemRangeFrom,
	middle.LangItemRangeTo, middle.LangItemRangeFull, middle.LangItemRangeToInclusive, middle.LangItemRangeInclusiveNew,
	middle.LangItemRangeCopy, middle.LangItemRangeFromCopy, middle.LangItemRangeInclusiveCopy,
	middle.LangItemRangeToInclusiveCopy, middle.LangItemPollReady, middle.LangItemPollPending,
	middle.LangItemFuturePoll, middle.LangItemGetContext, middle.LangItemPinNewUnchecked,
	middle.LangItemIntoFutureIntoFuture, middle.LangItemResumeTy, middle.LangItemFuture, middle.LangItemIterator,
	middle.LangItemAsyncIterator, middle.LangItemFormatArgument, middle.LangItemFormatArguments, middle.LangItemPin,
	middle.LangItemAsyncGenReady, middle.LangItemAsyncGenPending, middle.LangItemIntoAsyncIterIntoIter,
	middle.LangItemAsyncIteratorPollNext, middle.LangItemRangeMin, middle.LangItemRangeMax, middle.LangItemRangeSub,
	middle.LangItemFn, middle.LangItemFnMut, middle.LangItemFnOnce, middle.LangItemAsyncFn, middle.LangItemAsyncFnMut,
	middle.LangItemAsyncFnOnce, middle.LangItemContractCheckRequires, middle.LangItemContractBuildCheckEnsures,
	middle.LangItemContractCheckEnsures,
}

// defineFakeLangItems gives every lang item lowering may need (and the
// source does not define) a definition in the fake std crate.
func (c *testCrate) defineFakeLangItems() {
	for _, li := range fakeLangItems {
		if _, ok := c.lang.Get(li); ok {
			continue
		}
		name := li.Name()
		kind := base.DefFn
		tmpl := middle.DefData{}
		switch li {
		case middle.LangItemControlFlowContinue, middle.LangItemControlFlowBreak, middle.LangItemOptionSome:
			kind, tmpl.CtorOf, tmpl.CtorKind = base.DefCtor, base.CtorOfVariant, base.CtorFn
		case middle.LangItemOptionNone, middle.LangItemPollPending:
			kind, tmpl.CtorOf, tmpl.CtorKind = base.DefCtor, base.CtorOfVariant, base.CtorConst
		case middle.LangItemPollReady:
			kind, tmpl.CtorOf, tmpl.CtorKind = base.DefCtor, base.CtorOfVariant, base.CtorFn
		case middle.LangItemRange, middle.LangItemRangeFrom, middle.LangItemRangeTo, middle.LangItemRangeFull,
			middle.LangItemRangeToInclusive, middle.LangItemRangeCopy, middle.LangItemRangeFromCopy,
			middle.LangItemRangeInclusiveCopy, middle.LangItemRangeToInclusiveCopy, middle.LangItemResumeTy,
			middle.LangItemFormatArgument, middle.LangItemFormatArguments, middle.LangItemPin:
			kind = base.DefStruct
		case middle.LangItemFuture, middle.LangItemIterator, middle.LangItemAsyncIterator, middle.LangItemFn,
			middle.LangItemFnMut, middle.LangItemFnOnce, middle.LangItemAsyncFn, middle.LangItemAsyncFnMut,
			middle.LangItemAsyncFnOnce:
			kind = base.DefTrait
		case middle.LangItemAsyncGenPending, middle.LangItemRangeMin, middle.LangItemRangeMax:
			kind = base.DefAssocConst
		}
		tmpl.Kind = kind
		d := c.tcx.CreateDef(c.fakeRoot, valueNs("lang_"+name), tmpl)
		c.lang.Set(li, d)
	}
}

// fakeStd returns a definition of the fake std crate for a well-known
// name, or false.
func (c *testCrate) fakeStd(name string, ns base.Namespace) (hir.Res, bool) {
	type fake struct {
		kind base.DefKind
		of   base.CtorOf
		ck   base.CtorKind
		ns   base.Namespace
	}
	f, ok := map[string]fake{
		"Option": {kind: base.DefEnum, ns: base.TypeNS}, "Result": {kind: base.DefEnum, ns: base.TypeNS},
		"Some": {kind: base.DefCtor, of: base.CtorOfVariant, ck: base.CtorFn, ns: base.ValueNS},
		"Ok":   {kind: base.DefCtor, of: base.CtorOfVariant, ck: base.CtorFn, ns: base.ValueNS},
		"Err":  {kind: base.DefCtor, of: base.CtorOfVariant, ck: base.CtorFn, ns: base.ValueNS},
		"None": {kind: base.DefCtor, of: base.CtorOfVariant, ck: base.CtorConst, ns: base.ValueNS},
		"Vec":  {kind: base.DefStruct, ns: base.TypeNS}, "String": {kind: base.DefStruct, ns: base.TypeNS},
		"Box": {kind: base.DefStruct, ns: base.TypeNS}, "Clone": {kind: base.DefTrait, ns: base.TypeNS},
		"Copy": {kind: base.DefTrait, ns: base.TypeNS}, "Iterator": {kind: base.DefTrait, ns: base.TypeNS},
		"Fn": {kind: base.DefTrait, ns: base.TypeNS}, "FnMut": {kind: base.DefTrait, ns: base.TypeNS},
		"FnOnce": {kind: base.DefTrait, ns: base.TypeNS}, "Default": {kind: base.DefTrait, ns: base.TypeNS},
		"Debug": {kind: base.DefTrait, ns: base.TypeNS}, "Sized": {kind: base.DefTrait, ns: base.TypeNS},
		"Into": {kind: base.DefTrait, ns: base.TypeNS}, "From": {kind: base.DefTrait, ns: base.TypeNS},
		"PartialEq": {kind: base.DefTrait, ns: base.TypeNS}, "Send": {kind: base.DefTrait, ns: base.TypeNS},
		"Sync": {kind: base.DefTrait, ns: base.TypeNS}, "Future": {kind: base.DefTrait, ns: base.TypeNS},
		"Drop": {kind: base.DefTrait, ns: base.TypeNS}, "AsRef": {kind: base.DefTrait, ns: base.TypeNS},
		"ToString": {kind: base.DefTrait, ns: base.TypeNS}, "IntoIterator": {kind: base.DefTrait, ns: base.TypeNS},
		"drop": {kind: base.DefFn, ns: base.ValueNS}, "std": {kind: base.DefMod, ns: base.TypeNS},
		"core": {kind: base.DefMod, ns: base.TypeNS},
	}[name]
	if !ok || f.ns != ns {
		return hir.Res{}, false
	}
	switch name {
	case "Fn", "FnMut", "FnOnce":
		li := map[string]middle.LangItem{"Fn": middle.LangItemFn, "FnMut": middle.LangItemFnMut, "FnOnce": middle.LangItemFnOnce}[name]
		d, _ := c.lang.Get(li)
		return hir.DefRes(defKindOf(c.tcx, d), d), true
	}
	d, ok := c.fakeDefs[name]
	if !ok {
		d = c.tcx.CreateDef(c.fakeRoot, valueNs(name), middle.DefData{Kind: f.kind, CtorOf: f.of, CtorKind: f.ck})
		c.fakeDefs[name] = d
	}
	return hir.DefRes(defKindOf(c.tcx, d), d), true
}

func trimLines(s string) string { return strings.TrimSpace(s) }
