package typeck

// A test-only front end: it turns a small single-file Rust crate (source
// text, no macros, `#![no_core]`) into real HIR served through the middle
// queries, with the real providers of collect, traits, tyutil and typeck
// installed (and those of layout, THIR and MIR building, MIR transforms and
// const evaluation, which type checking reaches through array lengths and
// const arguments), so typeck tests are written as Rust source that real
// rustc compiles too.
//
// Pipeline: syntax.ParseFile → dense NodeIds (harness_defs_test.go) → def
// collection (harness_defs_test.go) → eager name resolution
// (harness_resolve_test.go) → lazy lowering by lower.LowerOwner. The
// front-end queries (attrs, hir_owner, hir_crate_items, hir_module_items,
// crate_features, lang and diagnostic items, visibility,
// expn_that_defined, trait_impls_by_trait_in_crate) are provided per
// compilation with Query.ProvideFor.
//
// Test API:
//
//	c := newTestCrate(t, src)     // src: whole crate; optional `//@ edition: N` first line
//	c := newBodyCrate(t, body)    // testdata/prelude.rs followed by body
//	c.def("m::f"), c.def("S::new"), c.def("<S as Tr>::f"), c.def("Tr::f"), c.def("E::V")
//	c.bodyOwners()                // every typeck root, in source order
//	c.itemKey(def)                // the name def() and rustcTypedExprs use for an item
//
// Each test crate has its own crate number (see buildTestCrate), so tests
// must use c.cnum, never crate 0.

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/consteval"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/layout/compute"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mirbuild"
	"cmd/compile/internal/rust/mirxform"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/thirbuild"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
	"cmd/compile/internal/rust/tyutil"
)

// harnessExtraProviders are installed once together with the providers of
// the other stages; harness_typeck_test.go adds this package's Provide.
var harnessExtraProviders []func()

var harnessProvidersOnce sync.Once

func installHarnessProviders() {
	harnessProvidersOnce.Do(func() {
		collect.Provide()
		traits.Register()
		tyutil.Provide()
		compute.Register()
		thirbuild.Provide()
		mirbuild.Provide()
		mirxform.Provide()
		consteval.Provide()
		for _, f := range harnessExtraProviders {
			f()
		}
	})
}

// harnessCrateCounter hands out the crate numbers of test crates.
var harnessCrateCounter atomic.Uint32

// testCrate is one compiled test crate (named `t`, file `t.rs`, crate
// number cnum; see buildTestCrate).
type testCrate struct {
	t       testing.TB
	cnum    base.CrateNum
	tcx     *middle.Ctxt
	src     string
	file    *base.SourceFile
	edition base.Edition
	krate   *syntax.Crate
	// bodyStart is the byte offset of the test body after the prelude (0
	// for crates built without the prelude).
	bodyStart int

	nodeDef  map[syntax.NodeId]base.DefId
	defOrder []base.DefId
	owners   map[base.DefId]lower.AstOwner
	attrs    map[base.DefId][]*syntax.Attribute
	vis      map[base.DefId]ty.Visibility
	res      *resolver

	langItems *middle.LangItems
	features  *middle.Features

	itemsOnce  sync.Once
	crateItems *middle.ModuleItems
	modItems   map[base.DefId]*middle.ModuleItems

	keysOnce sync.Once
	byKey    map[string][]base.DefId
}

// parseEditionHeader reads a `//@ edition: N` first line.
func parseEditionHeader(t testing.TB, src string) base.Edition {
	line, _, _ := strings.Cut(src, "\n")
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "//@ edition:")
	if !ok {
		return base.Edition2024
	}
	switch strings.TrimSpace(rest) {
	case "2015":
		return base.Edition2015
	case "2018":
		return base.Edition2018
	case "2021":
		return base.Edition2021
	case "2024":
		return base.Edition2024
	}
	t.Fatalf("harness: bad edition header %q", line)
	return 0
}

var (
	preludeOnce sync.Once
	preludeSrc  string
	preludeErr  error
)

// harnessPrelude returns testdata/prelude.rs.
func harnessPrelude(t testing.TB) string {
	preludeOnce.Do(func() {
		b, err := os.ReadFile(filepath.Join("testdata", "prelude.rs"))
		preludeSrc, preludeErr = string(b), err
	})
	if preludeErr != nil {
		t.Fatalf("harness: %v", preludeErr)
	}
	return preludeSrc
}

// newBodyCrate builds the crate testdata/prelude.rs + body (the edition
// header, if any, is read from body's first line).
func newBodyCrate(t testing.TB, body string) *testCrate {
	p := harnessPrelude(t)
	return buildTestCrate(t, p+body, parseEditionHeader(t, body), len(p))
}

// newTestCrate builds a crate from its whole source text.
func newTestCrate(t testing.TB, src string) *testCrate {
	return buildTestCrate(t, src, parseEditionHeader(t, src), 0)
}

func buildTestCrate(t testing.TB, src string, ed base.Edition, bodyStart int) *testCrate {
	t.Helper()
	installHarnessProviders()
	sm := base.NewSourceMap()
	// Interned types are process-global and identify ADTs by DefId, so
	// every test crate of the process gets its own crate number; the lower
	// numbers are empty placeholder crates.
	cnum := base.CrateNum(harnessCrateCounter.Add(1) - 1)
	file := sm.AddFile("t.rs", []byte(src), cnum, ed)
	g := &session.Graph{Root: cnum}
	for i := range cnum {
		g.Crates = append(g.Crates, &session.Crate{Num: i, Name: "placeholder" + strconv.Itoa(int(i)), Edition: ed, Cfg: session.NewCfgSet()})
	}
	g.Crates = append(g.Crates, &session.Crate{Num: cnum, Name: "t", RootFile: "t.rs", Edition: ed, Cfg: session.NewCfgSet()})
	tcx := middle.New(&session.Session{Graph: g, Sources: sm, Diag: &base.Handler{Sources: sm}})
	for i := range cnum {
		tcx.CreateCrateRoot(i, base.Span{})
	}
	c := &testCrate{
		t: t, tcx: tcx, src: src, file: file, edition: ed, bodyStart: bodyStart, cnum: cnum,
		nodeDef: map[syntax.NodeId]base.DefId{},
		owners:  map[base.DefId]lower.AstOwner{},
		attrs:   map[base.DefId][]*syntax.Attribute{},
		vis:     map[base.DefId]ty.Visibility{},
	}
	ps := syntax.NewParseSess(sm)
	ps.DefaultEdition = ed
	krate, err := syntax.ParseFile(ps, file)
	if err != nil {
		if pe, ok := err.(*syntax.ParseError); ok {
			t.Fatalf("harness: parse error at %s: %s", c.loc(pe.Span), pe.Msg)
		}
		t.Fatalf("harness: parse error: %v", err)
	}
	c.krate = krate
	assignNodeIds(krate)

	root := tcx.CreateCrateRoot(cnum, krate.Spans.InnerSpan)
	c.nodeDef[syntax.CrateNodeId] = root
	c.defOrder = append(c.defOrder, root)
	c.attrs[root] = krate.Attrs
	c.vis[root] = ty.VisPublic
	dc := &defCollector{c: c, parent: root, edition: c.editionOf}
	dc.VisitCrate(dc, krate)

	c.collectCrateAttrs()
	c.res = newResolver(c)
	c.res.resolveCrate()
	c.serve()
	return c
}

func (c *testCrate) editionOf(base.Span) base.Edition { return c.edition }

// loc renders a span as t.rs:line:col.
func (c *testCrate) loc(sp base.Span) string { return c.tcx.Sess().Sources.Loc(sp) }

// moduleOf returns def if it is a module, else its nearest module ancestor.
func (c *testCrate) moduleOf(def base.DefId) base.DefId {
	if c.tcx.DefKind(def) == base.DefMod {
		return def
	}
	return c.tcx.ParentModule(def)
}

// astVisibility computes the visibility of an item declared in module mod.
func (c *testCrate) astVisibility(v *syntax.Visibility, mod base.DefId) ty.Visibility {
	switch v.Kind {
	case syntax.VisPublic:
		return ty.VisPublic
	case syntax.VisInherited:
		return ty.VisRestricted(mod)
	}
	segs := v.Path.Segments
	m := mod
	for i, s := range segs {
		switch s.Ident.Name {
		case syntax.KwCrate:
			m = middle.CrateRoot(c.cnum)
		case syntax.KwSelfLower:
		case syntax.KwSuper:
			m = c.tcx.ParentModule(m)
		default:
			c.t.Fatalf("harness: unsupported visibility path segment %q (#%d) at %s", s.Ident.Name, i, c.loc(v.Span))
		}
	}
	return ty.VisRestricted(m)
}

// collectCrateAttrs computes the lang items and enabled features.
func (c *testCrate) collectCrateAttrs() {
	var feats []string
	for _, a := range c.krate.Attrs {
		if !a.HasName("feature") {
			continue
		}
		l, _ := a.MetaItemList()
		for _, m := range l {
			if m.Item == nil {
				c.t.Fatalf("harness: bad #![feature] entry")
			}
			n, _ := m.Item.Name()
			feats = append(feats, n)
		}
	}
	c.features = middle.NewFeatures(feats)
	c.langItems = middle.NewLangItems()
	for _, def := range c.defOrder {
		for _, a := range c.attrs[def] {
			if !a.HasName("lang") {
				continue
			}
			name, ok := a.ValueStr()
			if !ok {
				c.t.Fatalf("harness: malformed #[lang] attribute on %s", c.tcx.DefPathDebugStr(def))
			}
			li, ok := middle.LangItemFromName(name)
			if !ok {
				c.t.Fatalf("harness: unknown lang item %q", name)
			}
			c.langItems.Set(li, def)
		}
	}
}

// serve installs the per-compilation front-end providers.
func (c *testCrate) serve() {
	tcx := c.tcx
	middle.AttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []*syntax.Attribute { return c.attrs[d] })
	middle.HirOwnerQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *hir.OwnerInfo {
		if d.Krate != c.cnum {
			// The root of a placeholder crate.
			return hir.NewOwnerInfo(&hir.Crate{OwnerId: d, Mod: &hir.Mod{}}, 1, nil, hir.AttributeMap{}, nil)
		}
		return lower.LowerOwner(tcx, c.res, d)
	})
	middle.HirCrateItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, k base.CrateNum) *middle.ModuleItems {
		if k != c.cnum {
			root := middle.CrateRoot(k)
			return &middle.ModuleItems{CrateRoot: root, Submodules: []base.DefId{root}}
		}
		c.computeItems()
		return c.crateItems
	})
	middle.HirModuleItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, mod base.DefId) *middle.ModuleItems {
		c.computeItems()
		m, ok := c.modItems[mod]
		if !ok {
			base.Bugf("harness: hir_module_items of non-module %v", mod)
		}
		return m
	})
	// Like package resolve, the impl index comes from the resolved trait
	// paths of the impl headers.
	byTrait := map[base.DefId][]base.DefId{}
	for _, d := range c.defOrder {
		o, ok := c.owners[d]
		if !ok || o.Kind != lower.AstOwnerItem {
			continue
		}
		if impl, ok := o.Item.Kind.(*syntax.Impl); ok && impl.OfTrait != nil {
			tr := c.res.partial[impl.OfTrait.TraitRef.RefID].Base.R.DefId
			byTrait[tr] = append(byTrait[tr], d)
		}
	}
	middle.TraitImplsByTraitInCrateQuery.ProvideFor(tcx, func(_ *middle.Ctxt, k base.CrateNum) map[base.DefId][]base.DefId {
		if k != c.cnum {
			return nil
		}
		return byTrait
	})
	middle.ExpnThatDefinedQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) base.ExpnId { return base.RootExpn })
	noFeatures := middle.NewFeatures(nil)
	middle.CrateFeaturesQuery.ProvideFor(tcx, func(_ *middle.Ctxt, k base.CrateNum) *middle.Features {
		if k != c.cnum {
			return noFeatures
		}
		return c.features
	})
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return c.langItems })
	diag := middle.NewDiagnosticItems()
	middle.AllDiagnosticItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.DiagnosticItems { return diag })
	middle.VisibilityQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) ty.Visibility {
		if v, ok := c.vis[d]; ok {
			return v
		}
		return ty.VisPublic
	})
}

// computeItems builds hir_crate_items and every hir_module_items from the
// AST, visiting in the order rustc's ItemCollector visits the HIR.
func (c *testCrate) computeItems() {
	c.itemsOnce.Do(func() {
		root := middle.CrateRoot(c.cnum)
		c.crateItems = &middle.ModuleItems{CrateRoot: root, Submodules: []base.DefId{root}}
		ic := &itemCollector{c: c, crate: true, out: c.crateItems}
		for _, it := range c.krate.Items {
			ic.VisitItem(ic, it)
		}
		c.modItems = map[base.DefId]*middle.ModuleItems{}
		c.modItems[root] = c.moduleItems(c.krate.Items)
		for def, o := range c.owners {
			if o.Kind != lower.AstOwnerItem {
				continue
			}
			if m, ok := o.Item.Kind.(*syntax.ItemMod); ok {
				c.modItems[def] = c.moduleItems(m.Items)
			}
		}
	})
}

func (c *testCrate) moduleItems(items []*syntax.Item) *middle.ModuleItems {
	out := &middle.ModuleItems{CrateRoot: base.NoDef}
	ic := &itemCollector{c: c, out: out}
	for _, it := range items {
		ic.VisitItem(ic, it)
	}
	return out
}

// itemCollector computes ModuleItems (a copy of package resolve's
// itemCollector for the harness's definition maps).
type itemCollector struct {
	syntax.DefaultVisitor
	c     *testCrate
	crate bool
	out   *middle.ModuleItems
}

func (ic *itemCollector) def(id syntax.NodeId) base.DefId {
	d, ok := ic.c.nodeDef[id]
	if !ok {
		ic.c.t.Fatalf("harness: no def for node %d", id)
	}
	return d
}

func (ic *itemCollector) VisitItem(_ syntax.Visitor, it *syntax.Item) {
	def := ic.def(it.ID)
	switch k := it.Kind.(type) {
	case *syntax.Fn:
		if k.Body != nil {
			ic.out.BodyOwners = append(ic.out.BodyOwners, def)
		}
	case *syntax.ConstItem:
		if k.Body != nil {
			ic.out.BodyOwners = append(ic.out.BodyOwners, def)
		}
	case *syntax.StaticItem:
		if k.Expr != nil {
			ic.out.BodyOwners = append(ic.out.BodyOwners, def)
		}
	case *syntax.ConstBlockItem, *syntax.InlineAsm:
		ic.out.BodyOwners = append(ic.out.BodyOwners, def)
	}
	ic.out.FreeItems = append(ic.out.FreeItems, def)
	if m, ok := it.Kind.(*syntax.ItemMod); ok {
		ic.out.Submodules = append(ic.out.Submodules, def)
		if ic.crate {
			for _, sub := range m.Items {
				ic.VisitItem(ic, sub)
			}
		}
		return
	}
	syntax.WalkItem(ic, it)
}

func (ic *itemCollector) VisitAssocItem(_ syntax.Visitor, it *syntax.AssocItem, ctxt syntax.AssocCtxt) {
	def := ic.def(it.ID)
	switch k := it.Kind.(type) {
	case *syntax.Fn:
		if k.Body != nil {
			ic.out.BodyOwners = append(ic.out.BodyOwners, def)
		}
	case *syntax.ConstItem:
		if k.Body != nil {
			ic.out.BodyOwners = append(ic.out.BodyOwners, def)
		}
	}
	if ctxt == syntax.AssocTrait {
		ic.out.TraitItems = append(ic.out.TraitItems, def)
	} else {
		ic.out.ImplItems = append(ic.out.ImplItems, def)
	}
	syntax.WalkAssocItem(ic, it, ctxt)
}

func (ic *itemCollector) VisitForeignItem(_ syntax.Visitor, it *syntax.ForeignItem) {
	ic.out.ForeignItems = append(ic.out.ForeignItems, ic.def(it.ID))
	syntax.WalkForeignItem(ic, it)
}

func (ic *itemCollector) VisitFn(_ syntax.Visitor, fk syntax.FnKind, _ []*syntax.Attribute, _ base.Span, _ syntax.NodeId) {
	if fk.Kind == syntax.FnKindFn && fk.Fn.Sig.Header.CoroutineMarker != nil && fk.Ctxt.Kind != syntax.FnCtxtForeign {
		f := fk.Fn
		cm := f.Sig.Header.CoroutineMarker
		ic.VisitGenerics(ic, &f.Generics)
		for _, p := range f.Sig.Decl.Inputs {
			ic.VisitParam(ic, p)
		}
		ic.out.Opaques = append(ic.out.Opaques, ic.def(cm.ReturnImplTraitID))
		ic.VisitFnRetTy(ic, &f.Sig.Decl.Output)
		if f.Body != nil {
			cl := ic.def(cm.ClosureID)
			ic.out.BodyOwners = append(ic.out.BodyOwners, cl)
			ic.out.NestedBodies = append(ic.out.NestedBodies, cl)
			ic.VisitBlock(ic, f.Body)
		}
		return
	}
	if fk.Kind == syntax.FnKindClosure && fk.Closure.CoroutineMarker != nil {
		cl := fk.Closure
		ic.VisitClosureBinder(ic, &cl.Binder)
		syntax.WalkFnDecl(ic, cl.FnDecl)
		inner := ic.def(cl.CoroutineMarker.ClosureID)
		ic.out.BodyOwners = append(ic.out.BodyOwners, inner)
		ic.out.NestedBodies = append(ic.out.NestedBodies, inner)
		ic.VisitExpr(ic, cl.Body)
		return
	}
	syntax.WalkFn(ic, fk)
}

func (ic *itemCollector) VisitAnonConst(_ syntax.Visitor, a *syntax.AnonConst) {
	ic.out.BodyOwners = append(ic.out.BodyOwners, ic.def(a.ID))
	syntax.WalkAnonConst(ic, a)
}

func (ic *itemCollector) VisitExpr(_ syntax.Visitor, e *syntax.Expr) {
	switch k := e.Kind.(type) {
	case *syntax.Closure, *syntax.ExprGen:
		d := ic.def(e.ID)
		ic.out.BodyOwners = append(ic.out.BodyOwners, d)
		ic.out.NestedBodies = append(ic.out.NestedBodies, d)
	case *syntax.ExprConstBlock:
		d := ic.def(k.AnonConst.ID)
		ic.out.BodyOwners = append(ic.out.BodyOwners, d)
		ic.out.NestedBodies = append(ic.out.NestedBodies, d)
		syntax.WalkAnonConst(ic, k.AnonConst)
		return
	}
	syntax.WalkExpr(ic, e)
}

func (ic *itemCollector) VisitTy(_ syntax.Visitor, t *syntax.Ty) {
	if k, ok := t.Kind.(*syntax.TyImplTrait); ok {
		if d, ok := ic.c.nodeDef[k.ID]; ok && ic.c.tcx.DefKind(d) == base.DefOpaqueTy {
			ic.out.Opaques = append(ic.out.Opaques, d)
		}
	}
	syntax.WalkTy(ic, t)
}

func (ic *itemCollector) VisitAttribute(syntax.Visitor, *syntax.Attribute) {}

// ---- lookup by path ----

// stripSpace removes all whitespace.
func stripSpace(s string) string {
	return strings.Join(strings.Fields(s), "")
}

// itemKey names a definition for def() and the hir,typed comparison:
//   - free items: their module path, `m::f` (crate root items: `f`);
//   - items nested in a body: the enclosing item's key, `::`, the name;
//   - inherent impl items: `SelfTy::f` (the self type as written, without
//     whitespace), prefixed with the module path;
//   - trait impl items: `<SelfTy as Trait>::f`;
//   - trait items: `Trait::f`;
//   - variants: `Enum::V`.
//
// Definitions without a key (closures, anon consts, fields, params, ...)
// return "".
func (c *testCrate) itemKey(def base.DefId) string {
	tcx := c.tcx
	name := func(d base.DefId) string { return tcx.DefData(d).Name() }
	k := tcx.DefKind(def)
	switch k {
	case base.DefMod, base.DefStruct, base.DefUnion, base.DefEnum, base.DefTrait, base.DefTyAlias,
		base.DefTraitAlias, base.DefFn, base.DefConst, base.DefStatic, base.DefForeignTy:
		if def.Index == 0 {
			return ""
		}
		return c.prefix(tcx.Parent(def)) + name(def)
	case base.DefAssocFn, base.DefAssocConst, base.DefAssocTy:
		return c.containerKey(tcx.Parent(def)) + "::" + name(def)
	case base.DefVariant:
		return c.itemKey(tcx.Parent(def)) + "::" + name(def)
	}
	return ""
}

// prefix renders the key prefix of items declared under parent.
func (c *testCrate) prefix(parent base.DefId) string {
	tcx := c.tcx
	switch tcx.DefKind(parent) {
	case base.DefMod:
		if parent.Index == 0 {
			return ""
		}
		return c.prefix(tcx.Parent(parent)) + tcx.DefData(parent).Name() + "::"
	case base.DefForeignMod:
		return c.prefix(tcx.Parent(parent))
	case base.DefImpl, base.DefTrait:
		return c.containerKey(parent) + "::"
	}
	// Inside a body: the enclosing item.
	for p := parent; ; p = tcx.Parent(p) {
		if key := c.itemKey(p); key != "" {
			return key + "::"
		}
		if tcx.DefKind(p) == base.DefMod {
			return c.prefix(p)
		}
	}
}

// containerKey renders the name of an impl or trait.
func (c *testCrate) containerKey(def base.DefId) string {
	tcx := c.tcx
	if tcx.DefKind(def) == base.DefTrait {
		return c.itemKey(def)
	}
	o := c.owners[def]
	impl := o.Item.Kind.(*syntax.Impl)
	self := stripSpace(syntax.TyToString(impl.SelfTy, c.editionOf))
	pre := c.prefix(tcx.Parent(def))
	if impl.OfTrait == nil {
		return pre + self
	}
	tr := stripSpace(syntax.PathToString(&impl.OfTrait.TraitRef.Path, c.editionOf))
	return pre + "<" + self + " as " + tr + ">"
}

func (c *testCrate) keys() map[string][]base.DefId {
	c.keysOnce.Do(func() {
		c.byKey = map[string][]base.DefId{}
		for _, d := range c.defOrder {
			if k := c.itemKey(d); k != "" {
				c.byKey[k] = append(c.byKey[k], d)
			}
		}
	})
	return c.byKey
}

// def returns the definition named by path (see itemKey). A name shared by
// a type and a value (unit/tuple structs and their ctor have one key, the
// struct) or by several items fails the test unless all but one are
// impls' or traits' containers; whitespace in path is ignored except
// around ` as `.
func (c *testCrate) def(path string) base.DefId {
	c.t.Helper()
	key := strings.ReplaceAll(stripSpace(strings.ReplaceAll(path, " as ", "\x00")), "\x00", " as ")
	ds := c.keys()[key]
	switch len(ds) {
	case 0:
		c.t.Fatalf("harness: no definition named %q", path)
	case 1:
		return ds[0]
	}
	var names []string
	for _, d := range ds {
		names = append(names, c.tcx.DefKind(d).String())
	}
	c.t.Fatalf("harness: %q is ambiguous: %s", path, strings.Join(names, ", "))
	return base.NoDef
}

// bodyOwners returns every typeck root of the crate (fns and assoc fns
// with bodies, consts, statics, anon consts with a HIR body) in source
// order.
func (c *testCrate) bodyOwners() []base.DefId {
	tcx := c.tcx
	var out []base.DefId
	for _, d := range tcx.HirCrateItems(c.cnum).BodyOwners {
		if tcx.TypeckRoot(d) != d || !c.hasHirBody(d) {
			continue
		}
		out = append(out, d)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return tcx.DefSpan(out[i]).Lo < tcx.DefSpan(out[j]).Lo
	})
	return out
}

// hasHirBody reports whether lowering gave def a body (anon consts that are
// plain const-param paths are lowered without one).
func (c *testCrate) hasHirBody(def base.DefId) bool {
	tcx := c.tcx
	if tcx.IsHirOwner(def) {
		_, ok := hir.NodeBodyId(tcx.HirNodeByDefId(def))
		return ok
	}
	for p := tcx.Parent(def); ; p = tcx.Parent(p) {
		if tcx.IsHirOwner(p) {
			nodes := tcx.HirOwnerNodes(p)
			id, ok := nodes.LocalDefHirId(def)
			if !ok {
				return false
			}
			_, ok = hir.NodeBodyId(nodes.Node(id))
			return ok
		}
	}
}

// inBody reports whether def's span lies in the test body (after the
// prelude).
func (c *testCrate) inBody(def base.DefId) bool {
	return int(c.tcx.DefSpan(def).Lo-c.file.Start) >= c.bodyStart
}

// describeDef renders a definition for test output, independently of
// the prelude: its itemKey, or for definitions without one (anon consts,
// closures, opaques, ...) the key of the nearest keyed ancestor, the
// definition's path component without disambiguator and its line:col
// relative to the test body, e.g. `Color::Green::{constant}@5:13`.
func (c *testCrate) describeDef(def base.DefId) string {
	if k := c.itemKey(def); k != "" {
		return k
	}
	tcx := c.tcx
	prefix := ""
	for p, ok := tcx.OptParent(def); ok; p, ok = tcx.OptParent(p) {
		if k := c.itemKey(p); k != "" {
			prefix = k + "::"
			break
		}
	}
	path := tcx.DefPathDebugStr(def)
	comp := path[strings.LastIndex(path, "::")+2:]
	if j := strings.IndexByte(comp, '#'); j >= 0 && strings.HasSuffix(comp, "}") {
		comp = comp[:j] + "}"
	}
	line, col := c.file.LineCol(tcx.DefSpan(def).Lo)
	line -= strings.Count(c.src[:c.bodyStart], "\n")
	return prefix + comp + "@" + strconv.Itoa(line) + ":" + strconv.Itoa(col)
}
