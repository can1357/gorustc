package collect

import (
	"sync/atomic"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// implsCrate describes one crate of a fake program: its name and the
// indexes of its direct dependencies (which must come earlier).
type implsCrate struct {
	name string
	deps []int
}

// implsProg is a fake multi-crate program for the impl index tests: the
// definition table plus the inputs the index providers read (crate items,
// attributes, impl self types and headers), served through ProvideFor
// fakes that count their calls per crate.
type implsProg struct {
	tcx     *middle.Ctxt
	items   []*middle.ModuleItems
	attrs   map[base.DefId][]*syntax.Attribute
	types   map[base.DefId]*ty.Ty
	headers map[base.DefId]*ty.ImplTraitHeader
	// typeOfCalls and headerCalls count type_of and impl_trait_header
	// calls per crate of the queried definition.
	typeOfCalls []atomic.Int64
	headerCalls []atomic.Int64
	// itemsCalls counts hir_crate_items calls per crate.
	itemsCalls []atomic.Int64
}

func newImplsProg(crates ...implsCrate) *implsProg {
	g := &session.Graph{}
	for i, c := range crates {
		sc := &session.Crate{Num: base.CrateNum(i), Name: c.name}
		for _, d := range c.deps {
			sc.Externs = append(sc.Externs, session.Extern{Name: crates[d].name, Crate: base.CrateNum(d)})
		}
		g.Crates = append(g.Crates, sc)
	}
	g.Root = base.CrateNum(len(crates) - 1)
	p := &implsProg{
		tcx:         middle.New(&session.Session{Graph: g}),
		attrs:       map[base.DefId][]*syntax.Attribute{},
		types:       map[base.DefId]*ty.Ty{},
		headers:     map[base.DefId]*ty.ImplTraitHeader{},
		typeOfCalls: make([]atomic.Int64, len(crates)),
		headerCalls: make([]atomic.Int64, len(crates)),
		itemsCalls:  make([]atomic.Int64, len(crates)),
	}
	for i := range crates {
		root := p.tcx.CreateCrateRoot(base.CrateNum(i), base.Span{})
		p.items = append(p.items, &middle.ModuleItems{CrateRoot: root, Submodules: []base.DefId{root}})
	}
	p.serve()
	Provide()
	return p
}

func (p *implsProg) serve() {
	tcx := p.tcx
	// The per-crate trait impl tables come from resolve in the driver.
	middle.TraitImplsByTraitInCrateQuery.ProvideFor(tcx, traitImplsByTraitInCrate)
	// What each crate sees: the reflexive-transitive closure of its
	// externs (resolve's crate_visible_set in the driver).
	middle.CrateVisibleSetQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) *middle.CrateSet {
		set := middle.NewCrateSet(len(tcx.Crates()))
		var visit func(base.CrateNum)
		visit = func(k base.CrateNum) {
			if set.Has(k) {
				return
			}
			set.Add(k)
			for _, e := range tcx.Crate(k).Externs {
				visit(e.Crate)
			}
		}
		visit(c)
		return set
	})
	middle.HirCrateItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, c base.CrateNum) *middle.ModuleItems {
		p.itemsCalls[c].Add(1)
		return p.items[c]
	})
	middle.AttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []*syntax.Attribute { return p.attrs[d] })
	middle.TypeOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Ty {
		p.typeOfCalls[d.Krate].Add(1)
		t, ok := p.types[d]
		if !ok {
			base.Bugf("test: no type_of for %v", d)
		}
		return t
	})
	middle.ImplTraitHeaderQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.ImplTraitHeader {
		p.headerCalls[d.Krate].Add(1)
		return p.headers[d]
	})
}

// freeItem creates a free item of kind k named name in crate c.
func (p *implsProg) freeItem(c int, k base.DefKind, data ty.DefPathData, tmpl middle.DefData) base.DefId {
	tmpl.Kind = k
	d := p.tcx.CreateDef(middle.CrateRoot(base.CrateNum(c)), data, tmpl)
	p.items[c].FreeItems = append(p.items[c].FreeItems, d)
	return d
}

// adt creates a struct named name in crate c and returns it and its type.
func (p *implsProg) adt(c int, name string, attrs ...string) (base.DefId, *ty.Ty) {
	d := p.freeItem(c, base.DefStruct, ty.DefPathData{Kind: ty.DPTypeNs, Name: name}, middle.DefData{})
	p.setAttrs(d, attrs...)
	def := ty.NewAdtDef(d, ty.AdtStruct, []ty.VariantDef{{Def: d, Name: name}}, ty.ReprOptions{}, 0)
	return d, ty.NewAdt(def, ty.GenericArgs{})
}

// foreign creates an extern type named name in crate c.
func (p *implsProg) foreign(c int, name string) (base.DefId, *ty.Ty) {
	d := p.freeItem(c, base.DefForeignTy, ty.DefPathData{Kind: ty.DPTypeNs, Name: name}, middle.DefData{})
	return d, ty.NewForeign(d)
}

// trait creates a trait named name in crate c.
func (p *implsProg) trait(c int, name string) base.DefId {
	return p.freeItem(c, base.DefTrait, ty.DefPathData{Kind: ty.DPTypeNs, Name: name}, middle.DefData{})
}

// freeAlias creates a lazy type alias in crate c expanding to target and
// returns the alias type.
func (p *implsProg) freeAlias(c int, name string, target *ty.Ty) *ty.Ty {
	d := p.freeItem(c, base.DefTyAlias, ty.DefPathData{Kind: ty.DPTypeNs, Name: name}, middle.DefData{})
	p.types[d] = target
	return ty.NewAlias(ty.AliasTy{Kind: ty.Free, Def: d})
}

// inherentImpl creates `impl selfTy { .. }` in crate c with one method per
// entry of itemAttrs, each carrying the listed attribute ("" for none).
func (p *implsProg) inherentImpl(c int, selfTy *ty.Ty, itemAttrs ...string) base.DefId {
	impl := p.freeItem(c, base.DefImpl, ty.DefPathData{Kind: ty.DPImpl}, middle.DefData{})
	p.types[impl] = selfTy
	for _, a := range itemAttrs {
		m := p.tcx.CreateDef(impl, ty.DefPathData{Kind: ty.DPValueNs, Name: "m"}, middle.DefData{Kind: base.DefAssocFn})
		p.items[c].ImplItems = append(p.items[c].ImplItems, m)
		if a != "" {
			p.setAttrs(m, a)
		}
	}
	return impl
}

// traitImpl creates `impl trait for selfTy {}` in crate c.
func (p *implsProg) traitImpl(c int, trait base.DefId, selfTy *ty.Ty) base.DefId {
	impl := p.freeItem(c, base.DefImpl, ty.DefPathData{Kind: ty.DPImpl}, middle.DefData{ImplOfTrait: true})
	p.types[impl] = selfTy
	p.headers[impl] = &ty.ImplTraitHeader{TraitRef: ty.NewTraitRef(trait, ty.TypeArg(selfTy))}
	return impl
}

// setAttrs gives d the word attributes names (outer, or inner on a crate
// root), lexed from source text.
func (p *implsProg) setAttrs(d base.DefId, names ...string) {
	inner := d.Index == 0
	for _, n := range names {
		p.attrs[d] = append(p.attrs[d], implsWordAttr(n, inner))
	}
}

// implsWordAttr builds the word attribute `#[name]` (`#![name]` if inner)
// from its lexed tokens.
func implsWordAttr(name string, inner bool) *syntax.Attribute {
	src, style := "#["+name+"]", syntax.AttrOuter
	if inner {
		src, style = "#!["+name+"]", syntax.AttrInner
	}
	sm := base.NewSourceMap()
	f := sm.AddFile("attrs.rs", []byte(src), 0, base.Edition2021)
	ts, err := syntax.LexFile(f)
	if err != nil {
		base.Bugf("test: lex %q: %v", src, err)
	}
	trees := ts.Trees()
	g := trees[len(trees)-1].Group
	if g == nil || g.Stream.Len() != 1 {
		base.Bugf("test: %q is not a word attribute", src)
	}
	id, _, ok := g.Stream.Trees()[0].Token.Ident()
	if !ok {
		base.Bugf("test: %q is not a word attribute", src)
	}
	item := syntax.AttrItem{Path: syntax.PathFromIdent(id), Span: id.Span}
	return syntax.MkAttrFromItem(&syntax.AttrIdGenerator{}, item, ts, style, id.Span)
}

func implsWantDefs(t *testing.T, what string, got, want []base.DefId) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s = %v, want %v", what, got, want)
		return
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("%s = %v, want %v", what, got, want)
			return
		}
	}
}
