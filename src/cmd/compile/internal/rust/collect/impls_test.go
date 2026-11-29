package collect

import (
	"sync/atomic"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// implsFixture is a five-crate program:
//
//	0 core      #![rustc_coherence_is_core]
//	1 alloc     deps core; incoherent impls via #[rustc_allow_incoherent_impl]
//	2 lib       deps core, alloc; incoherent `impl u8`
//	3 unrelated deps core; no incoherent impls, does not see lib
//	4 app       deps core, alloc, lib
type implsFixture struct {
	p *implsProg

	clone, show, anyTr        base.DefId
	opt, inc, ext, vec        base.DefId
	optTy, incTy, vecTy       *ty.Ty
	libSTy, uTy, appSTy       *ty.Ty
	implOpt, implAlias        base.DefId
	implU8, implIncCore       base.DefId
	implExt, implDyn          base.DefId
	implSlice, implIncAlloc   base.DefId
	implVec, implU8Lib        base.DefId
	implU, implAppS           base.DefId
	cloneU8, cloneOpt         base.DefId
	cloneRef, cloneVec        base.DefId
	cloneBlanket, cloneLibS   base.DefId
	cloneU, cloneAppS         base.DefId
	showU8, showBlanket       base.DefId
	showVec, showU16, showPat base.DefId
}

func newImplsFixture() *implsFixture {
	p := newImplsProg(
		implsCrate{name: "core"},
		implsCrate{name: "alloc", deps: []int{0}},
		implsCrate{name: "lib", deps: []int{0, 1}},
		implsCrate{name: "unrelated", deps: []int{0}},
		implsCrate{name: "app", deps: []int{0, 1, 2}},
	)
	f := &implsFixture{p: p}
	T := ty.NewParam(0, "T")
	allow := "rustc_allow_incoherent_impl"

	p.setAttrs(middle.CrateRoot(0), "rustc_coherence_is_core")
	f.clone = p.trait(0, "Clone")
	f.anyTr = p.trait(0, "Any")
	f.opt, f.optTy = p.adt(0, "Opt")
	f.inc, f.incTy = p.adt(0, "Inc", "rustc_has_incoherent_inherent_impls")
	var extTy *ty.Ty
	f.ext, extTy = p.foreign(0, "Ext")
	f.implOpt = p.inherentImpl(0, f.optTy, "")
	f.implU8 = p.inherentImpl(0, ty.Types.U8, "")
	f.implIncCore = p.inherentImpl(0, f.incTy, "")
	f.implExt = p.inherentImpl(0, extTy)
	dynAny := ty.NewDynamic(ty.NewExistentialPredicates(ty.ExTraitPred(ty.ExistentialTraitRef{Def: f.anyTr})))
	f.implDyn = p.inherentImpl(0, dynAny, "")
	f.cloneU8 = p.traitImpl(0, f.clone, ty.Types.U8)
	f.cloneOpt = p.traitImpl(0, f.clone, f.optTy)
	f.cloneRef = p.traitImpl(0, f.clone, ty.NewRef(T, ty.Immut))
	f.implAlias = p.inherentImpl(0, p.freeAlias(0, "OptAlias", f.optTy), "")

	f.vec, f.vecTy = p.adt(1, "Vec")
	f.implSlice = p.inherentImpl(1, ty.NewSlice(T), allow)
	f.implIncAlloc = p.inherentImpl(1, f.incTy, allow, allow)
	f.implVec = p.inherentImpl(1, f.vecTy, "")
	f.cloneVec = p.traitImpl(1, f.clone, f.vecTy)
	f.cloneBlanket = p.traitImpl(1, f.clone, T)

	f.show = p.trait(2, "Show")
	_, f.libSTy = p.adt(2, "LibS")
	f.implU8Lib = p.inherentImpl(2, ty.Types.U8, allow)
	f.showU8 = p.traitImpl(2, f.show, ty.Types.U8)
	f.showBlanket = p.traitImpl(2, f.show, T)
	f.cloneLibS = p.traitImpl(2, f.clone, f.libSTy)

	_, f.uTy = p.adt(3, "U")
	f.implU = p.inherentImpl(3, f.uTy, "")
	f.cloneU = p.traitImpl(3, f.clone, f.uTy)

	_, f.appSTy = p.adt(4, "AppS")
	f.implAppS = p.inherentImpl(4, f.appSTy, "")
	f.showVec = p.traitImpl(4, f.show, f.vecTy)
	f.showU16 = p.traitImpl(4, f.show, ty.Types.U16)
	f.cloneAppS = p.traitImpl(4, f.clone, f.appSTy)
	// A projection self type does not simplify: a blanket impl.
	f.showPat = p.traitImpl(4, f.show, ty.NewAlias(ty.AliasTy{Kind: ty.Projection, Def: f.clone, Args: ty.NewArgs(ty.TypeArg(T))}))
	return f
}

func TestTraitsAndTraitImplsInCrate(t *testing.T) {
	f := newImplsFixture()
	tcx := f.p.tcx
	implsWantDefs(t, "traits(core)", tcx.TraitsInCrate(0), []base.DefId{f.clone, f.anyTr})
	implsWantDefs(t, "traits(unrelated)", tcx.TraitsInCrate(3), nil)
	implsWantDefs(t, "trait_impls_in_crate(core)", tcx.TraitImplsInCrate(0), []base.DefId{f.cloneU8, f.cloneOpt, f.cloneRef})
	implsWantDefs(t, "trait_impls_in_crate(app)", tcx.TraitImplsInCrate(4),
		[]base.DefId{f.showVec, f.showU16, f.cloneAppS, f.showPat})
	byTrait := tcx.TraitImplsByTraitInCrate(4)
	if len(byTrait) != 2 {
		t.Errorf("trait_impls_by_trait_in_crate(app) has %d traits, want 2", len(byTrait))
	}
	implsWantDefs(t, "app impls of Show", byTrait[f.show], []base.DefId{f.showVec, f.showU16, f.showPat})
	implsWantDefs(t, "app impls of Clone", byTrait[f.clone], []base.DefId{f.cloneAppS})
	for c := range 5 {
		if n := f.p.typeOfCalls[c].Load(); n != 0 {
			t.Errorf("crate %d: %d type_of calls; the per-crate lists must not lower impls", c, n)
		}
	}
}

func TestTraitImplsOf(t *testing.T) {
	f := newImplsFixture()
	tcx := f.p.tcx
	type group struct {
		st    ty.SimplifiedType
		impls []base.DefId
	}
	adt := func(t *ty.Ty) ty.SimplifiedType { return ty.SimplifiedType{Kind: ty.SimpAdt, Def: t.DefId()} }
	u8 := ty.SimplifiedType{Kind: ty.SimpUint, Sub: uint8(ty.U8)}
	u16 := ty.SimplifiedType{Kind: ty.SimpUint, Sub: uint8(ty.U16)}
	check := func(name string, ti *ty.TraitImpls, blanket []base.DefId, groups []group) {
		t.Helper()
		implsWantDefs(t, name+" blanket", ti.BlanketImpls, blanket)
		if len(ti.NonBlanket) != len(groups) {
			t.Fatalf("%s: %d groups, want %d: %v", name, len(ti.NonBlanket), len(groups), ti.NonBlanket)
		}
		for i, g := range groups {
			if ti.NonBlanket[i].SelfTy != g.st {
				t.Errorf("%s group %d: self %v, want %v", name, i, ti.NonBlanket[i].SelfTy, g.st)
			}
			implsWantDefs(t, name+" group", ti.NonBlanket[i].Impls, g.impls)
			implsWantDefs(t, name+" ImplsFor", ti.ImplsFor(g.st), g.impls)
		}
	}

	// Show (crate lib) is visible to lib and app only: core, alloc and
	// unrelated are never indexed.
	check("Show", tcx.TraitImplsOf(f.show), []base.DefId{f.showBlanket, f.showPat}, []group{
		{u8, []base.DefId{f.showU8}},
		{adt(f.vecTy), []base.DefId{f.showVec}},
		{u16, []base.DefId{f.showU16}},
	})
	for _, c := range []int{0, 1, 3} {
		if n := f.p.headerCalls[c].Load(); n != 0 {
			t.Errorf("trait_impls_of(Show) read %d impl headers of crate %d", n, c)
		}
	}

	// Clone (crate core) gathers impls of every crate in topological order.
	check("Clone", tcx.TraitImplsOf(f.clone), []base.DefId{f.cloneBlanket}, []group{
		{u8, []base.DefId{f.cloneU8}},
		{adt(f.optTy), []base.DefId{f.cloneOpt}},
		{ty.SimplifiedType{Kind: ty.SimpRef, Sub: uint8(ty.Immut)}, []base.DefId{f.cloneRef}},
		{adt(f.vecTy), []base.DefId{f.cloneVec}},
		{adt(f.libSTy), []base.DefId{f.cloneLibS}},
		{adt(f.uTy), []base.DefId{f.cloneU}},
		{adt(f.appSTy), []base.DefId{f.cloneAppS}},
	})
	implsWantDefs(t, "all_impls(Clone)", tcx.AllImpls(f.clone), []base.DefId{
		f.cloneBlanket, f.cloneU8, f.cloneOpt, f.cloneRef, f.cloneVec, f.cloneLibS, f.cloneU, f.cloneAppS})
	// Every crate's impls were grouped once although two traits were
	// indexed.
	for c, want := range []int64{3, 2, 3, 1, 4} {
		if n := f.p.headerCalls[c].Load(); n != want {
			t.Errorf("crate %d: %d impl_trait_header calls, want %d", c, n, want)
		}
	}

	relevant := func(trait base.DefId, self *ty.Ty, limit int) []base.DefId {
		var out []base.DefId
		tcx.ForEachRelevantImpl(trait, self, func(impl base.DefId) bool {
			out = append(out, impl)
			return len(out) < limit
		})
		return out
	}
	implsWantDefs(t, "relevant(Clone, u8)", relevant(f.clone, ty.Types.U8, 99), []base.DefId{f.cloneU8, f.cloneBlanket})
	implsWantDefs(t, "relevant(Clone, &str)", relevant(f.clone, ty.Types.StaticStr, 99), []base.DefId{f.cloneRef, f.cloneBlanket})
	implsWantDefs(t, "relevant(Clone, T)", relevant(f.clone, ty.NewParam(0, "T"), 99), []base.DefId{f.cloneBlanket})
	implsWantDefs(t, "relevant(Clone, Vec)", relevant(f.clone, f.vecTy, 1), []base.DefId{f.cloneVec})
	implsWantDefs(t, "relevant(Show, {integer})", relevant(f.show, ty.NewIntVar(0), 99),
		[]base.DefId{f.showU8, f.showU16, f.showBlanket, f.showPat})
}

func TestInherentImpls(t *testing.T) {
	f := newImplsFixture()
	tcx := f.p.tcx
	implsWantDefs(t, "inherent_impls(Opt)", tcx.InherentImpls(f.opt), []base.DefId{f.implOpt, f.implAlias})
	implsWantDefs(t, "inherent_impls(Inc)", tcx.InherentImpls(f.inc), []base.DefId{f.implIncCore})
	implsWantDefs(t, "inherent_impls(Ext)", tcx.InherentImpls(f.ext), []base.DefId{f.implExt})
	implsWantDefs(t, "inherent_impls(dyn Any)", tcx.InherentImpls(f.anyTr), []base.DefId{f.implDyn})
	implsWantDefs(t, "inherent_impls(Clone)", tcx.InherentImpls(f.clone), nil)
	for _, c := range []int{1, 2, 3, 4} {
		if n := f.p.typeOfCalls[c].Load(); n != 0 {
			t.Errorf("inherent_impls of core types lowered %d impls of crate %d", n, c)
		}
	}
	implsWantDefs(t, "inherent_impls(Vec)", tcx.InherentImpls(f.vec), []base.DefId{f.implVec})
	implsWantDefs(t, "inherent_impls(U)", tcx.InherentImpls(f.uTy.DefId()), []base.DefId{f.implU})
	implsWantDefs(t, "inherent_impls(AppS)", tcx.InherentImpls(f.appSTy.DefId()), []base.DefId{f.implAppS})
	core := tcx.CrateInherentImpls(0)
	if len(core.IncoherentImpls) != 1 {
		t.Errorf("core incoherent impls = %v, want only u8", core.IncoherentImpls)
	}
}

func TestIncoherentImpls(t *testing.T) {
	f := newImplsFixture()
	tcx := f.p.tcx
	u8 := ty.SimplifiedType{Kind: ty.SimpUint, Sub: uint8(ty.U8)}
	implsWantDefs(t, "incoherent_impls(u8)", tcx.IncoherentImpls(u8), []base.DefId{f.implU8, f.implU8Lib})
	implsWantDefs(t, "incoherent_impls(u16)", tcx.IncoherentImpls(ty.SimplifiedType{Kind: ty.SimpUint, Sub: uint8(ty.U16)}), nil)
	implsWantDefs(t, "incoherent_impls([_])", tcx.IncoherentImpls(ty.SimplifiedType{Kind: ty.SimpSlice}), []base.DefId{f.implSlice})
	implsWantDefs(t, "incoherent_impls(Inc)", tcx.IncoherentImpls(ty.SimplifiedType{Kind: ty.SimpAdt, Def: f.inc}),
		[]base.DefId{f.implIncAlloc})
	// Opt lacks #[rustc_has_incoherent_inherent_impls]: nothing is scanned.
	implsWantDefs(t, "incoherent_impls(Opt)", tcx.IncoherentImpls(ty.SimplifiedType{Kind: ty.SimpAdt, Def: f.opt}), nil)
	for c, want := range []bool{true, true, true, false, false} {
		if got := tcx.CrateMayHaveIncoherentImpls(base.CrateNum(c)); got != want {
			t.Errorf("crate_may_have_incoherent_impls(%d) = %v, want %v", c, got, want)
		}
	}
	// Without a resolver every self type comes from type_of: each crate's
	// inherent impls were lowered once in total (Opt's alias expansion
	// included), its trait impls never.
	for c, want := range []int64{7, 3, 1, 1, 1} {
		if n := f.p.typeOfCalls[c].Load(); n != want {
			t.Errorf("crate %d: %d type_of calls, want %d", c, n, want)
		}
	}
}

// TestImplHeadersSkipTypeOf checks that trait_impls_of and
// crate_inherent_impls take known self types from impl_headers and lower
// only the impls whose header does not tell the self type.
func TestImplHeadersSkipTypeOf(t *testing.T) {
	p := newImplsProg(implsCrate{name: "core"})
	tcx := p.tcx
	T := ty.NewParam(0, "T")
	p.setAttrs(middle.CrateRoot(0), "rustc_coherence_is_core")
	clone := p.trait(0, "Clone")
	opt, optTy := p.adt(0, "Opt")
	_, vecTy := p.adt(0, "Vec")
	cloneOpt := p.traitImpl(0, clone, optTy)
	cloneBlanket := p.traitImpl(0, clone, T)
	cloneVec := p.traitImpl(0, clone, vecTy)
	implOpt := p.inherentImpl(0, optTy, "")
	implU8 := p.inherentImpl(0, ty.Types.U8, "")
	implAlias := p.inherentImpl(0, p.freeAlias(0, "OptAlias", optTy), "")
	optSt := ty.SimplifiedType{Kind: ty.SimpAdt, Def: opt}
	u8 := ty.SimplifiedType{Kind: ty.SimpUint, Sub: uint8(ty.U8)}
	middle.ImplHeadersQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) []middle.ImplHeader {
		return []middle.ImplHeader{
			{Impl: cloneOpt, Trait: clone, SelfTyKind: middle.ImplSelfTySimplified, SelfTy: optSt},
			{Impl: cloneBlanket, Trait: clone, SelfTyKind: middle.ImplSelfTyBlanket},
			{Impl: cloneVec, Trait: clone, SelfTyKind: middle.ImplSelfTyUnknown},
			{Impl: implOpt, Trait: base.NoDef, SelfTyKind: middle.ImplSelfTySimplified, SelfTy: optSt},
			{Impl: implU8, Trait: base.NoDef, SelfTyKind: middle.ImplSelfTySimplified, SelfTy: u8},
			{Impl: implAlias, Trait: base.NoDef, SelfTyKind: middle.ImplSelfTyUnknown},
		}
	})

	ti := tcx.TraitImplsOf(clone)
	implsWantDefs(t, "blanket(Clone)", ti.BlanketImpls, []base.DefId{cloneBlanket})
	implsWantDefs(t, "impls_for(Clone, Opt)", ti.ImplsFor(optSt), []base.DefId{cloneOpt})
	implsWantDefs(t, "impls_for(Clone, Vec)", ti.ImplsFor(ty.SimplifiedType{Kind: ty.SimpAdt, Def: vecTy.DefId()}), []base.DefId{cloneVec})
	if n := p.typeOfCalls[0].Load(); n != 1 {
		t.Errorf("trait_impls_of: %d type_of calls, want 1 (the unknown impl)", n)
	}
	implsWantDefs(t, "inherent_impls(Opt)", tcx.InherentImpls(opt), []base.DefId{implOpt, implAlias})
	implsWantDefs(t, "incoherent_impls(u8)", tcx.IncoherentImpls(u8), []base.DefId{implU8})
	// The unknown inherent impl costs type_of(impl) plus the alias expansion.
	if n := p.typeOfCalls[0].Load(); n != 3 {
		t.Errorf("trait_impls_of + crate_inherent_impls: %d type_of calls, want 3", n)
	}
	if n := p.headerCalls[0].Load(); n != 0 {
		t.Errorf("%d impl_trait_header calls, want 0", n)
	}
}

// TestUpstreamImplTables serves the encodable impl tables
// (crate_trait_impls, crate_inherent_impls) of an upstream crate as a
// metadata decoder would and checks that trait_impls_of, inherent_impls
// and incoherent_impls read nothing else of that crate: no hir_owner,
// hir_crate_items, impl_headers, type_of or impl_trait_header.
func TestUpstreamImplTables(t *testing.T) {
	p := newImplsProg(implsCrate{name: "core"}, implsCrate{name: "app", deps: []int{0}})
	tcx := p.tcx
	T := ty.NewParam(0, "T")
	allow := "rustc_allow_incoherent_impl"
	clone := p.trait(0, "Clone")
	opt, optTy := p.adt(0, "Opt")
	inc, incTy := p.adt(0, "Inc", "rustc_has_incoherent_inherent_impls")
	cloneOpt := p.traitImpl(0, clone, optTy)
	cloneBlanket := p.traitImpl(0, clone, T)
	implOpt := p.inherentImpl(0, optTy, "")
	implU8 := p.inherentImpl(0, ty.Types.U8, "")
	_, appSTy := p.adt(1, "AppS")
	cloneAppS := p.traitImpl(1, clone, appSTy)
	implIncApp := p.inherentImpl(1, incTy, allow)
	implU8App := p.inherentImpl(1, ty.Types.U8, allow)

	optSt := ty.SimplifiedType{Kind: ty.SimpAdt, Def: opt}
	u8 := ty.SimplifiedType{Kind: ty.SimpUint, Sub: uint8(ty.U8)}
	coreTraitImpls := map[base.DefId][]middle.ImplHeader{clone: {
		{Impl: cloneOpt, Trait: clone, SelfTyKind: middle.ImplSelfTySimplified, SelfTy: optSt},
		{Impl: cloneBlanket, Trait: clone, SelfTyKind: middle.ImplSelfTyBlanket},
	}}
	coreInherent := &middle.CrateInherentImpls{
		InherentImpls:   map[base.DefId][]base.DefId{opt: {implOpt}},
		IncoherentImpls: map[ty.SimplifiedType][]base.DefId{u8: {implU8}},
	}
	middle.CrateTraitImplsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) map[base.DefId][]middle.ImplHeader {
		if c == 0 {
			return coreTraitImpls
		}
		return crateTraitImplsProvider(tcx, c)
	})
	middle.CrateInherentImplsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) *middle.CrateInherentImpls {
		if c == 0 {
			return coreInherent
		}
		return crateInherentImpls(tcx, c)
	})
	var coreHeaders, coreOwners atomic.Int64
	middle.ImplHeadersQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) []middle.ImplHeader {
		if c == 0 {
			coreHeaders.Add(1)
		}
		return implHeadersFallback(tcx, c)
	})
	middle.HirOwnerQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *hir.OwnerInfo {
		if d.Krate == 0 {
			coreOwners.Add(1)
		}
		base.Bugf("test: hir_owner(%v)", d)
		return nil
	})

	ti := tcx.TraitImplsOf(clone)
	implsWantDefs(t, "blanket(Clone)", ti.BlanketImpls, []base.DefId{cloneBlanket})
	implsWantDefs(t, "impls_for(Clone, Opt)", ti.ImplsFor(optSt), []base.DefId{cloneOpt})
	implsWantDefs(t, "impls_for(Clone, AppS)", ti.ImplsFor(ty.SimplifiedType{Kind: ty.SimpAdt, Def: appSTy.DefId()}), []base.DefId{cloneAppS})
	implsWantDefs(t, "inherent_impls(Opt)", tcx.InherentImpls(opt), []base.DefId{implOpt})
	implsWantDefs(t, "incoherent_impls(u8)", tcx.IncoherentImpls(u8), []base.DefId{implU8, implU8App})
	implsWantDefs(t, "incoherent_impls(Inc)", tcx.IncoherentImpls(ty.SimplifiedType{Kind: ty.SimpAdt, Def: inc}), []base.DefId{implIncApp})
	if !tcx.CrateMayHaveIncoherentImpls(0) || !tcx.CrateMayHaveIncoherentImpls(1) {
		t.Errorf("crate_may_have_incoherent_impls = %v, %v; want true, true", tcx.CrateMayHaveIncoherentImpls(0), tcx.CrateMayHaveIncoherentImpls(1))
	}
	for what, n := range map[string]int64{
		"type_of":           p.typeOfCalls[0].Load(),
		"impl_trait_header": p.headerCalls[0].Load(),
		"hir_crate_items":   p.itemsCalls[0].Load(),
		"impl_headers":      coreHeaders.Load(),
		"hir_owner":         coreOwners.Load(),
	} {
		if n != 0 {
			t.Errorf("upstream crate: %d %s calls, want 0", n, what)
		}
	}
	if p.typeOfCalls[1].Load() == 0 {
		t.Errorf("local crate: no type_of calls; its tables were not built")
	}
}
