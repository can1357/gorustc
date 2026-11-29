package infer

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// testEnv is a small fake crate: `struct Vec<T>`, `struct Pair<A, B>`,
// `fn foo<T, const N: usize>`, `trait Tr { type Item; }`, an opaque type
// `Opq<T>: Tr` defined by `body`, a second opaque `Other` that body does
// not define, a closure and a foreign type.
type testEnv struct {
	tcx                                        *middle.Ctxt
	vec, pair, foo, tr, item, opq, other, body base.DefId
	closure, foreign, anon                     base.DefId
	vecAdt, pairAdt                            *ty.AdtDef
	generics                                   map[base.DefId]*ty.Generics
}

func newTestEnv(t testing.TB) *testEnv {
	g := &session.Graph{Crates: []*session.Crate{{Num: 0, Name: "app"}}}
	tcx := middle.New(&session.Session{Graph: g})
	e := &testEnv{tcx: tcx, generics: map[base.DefId]*ty.Generics{}}
	root := tcx.CreateCrateRoot(0, base.Span{})
	sp := func(n int) base.Span { return base.Span{Lo: base.Pos(n * 10), Hi: base.Pos(n*10 + 5)} }
	def := func(parent base.DefId, kind base.DefKind, pk ty.DefPathDataKind, name string, n int) base.DefId {
		return tcx.CreateDef(parent, ty.DefPathData{Kind: pk, Name: name}, middle.DefData{Kind: kind, Span: sp(n)})
	}
	param := func(owner base.DefId, name string, idx uint32, kind ty.GenericParamKind) ty.GenericParamDef {
		k := base.DefTyParam
		if kind == ty.ConstParamKind {
			k = base.DefConstParam
		}
		d := def(owner, k, ty.DPTypeNs, name, 99)
		return ty.GenericParamDef{Name: name, Def: d, Index: idx, Kind: kind}
	}
	e.vec = def(root, base.DefStruct, ty.DPTypeNs, "Vec", 1)
	e.generics[e.vec] = ty.NewGenerics(base.NoDef, 0, []ty.GenericParamDef{param(e.vec, "T", 0, ty.TypeParamKind)}, false)
	e.pair = def(root, base.DefStruct, ty.DPTypeNs, "Pair", 2)
	e.generics[e.pair] = ty.NewGenerics(base.NoDef, 0, []ty.GenericParamDef{
		param(e.pair, "A", 0, ty.TypeParamKind), param(e.pair, "B", 1, ty.TypeParamKind)}, false)
	e.foo = def(root, base.DefFn, ty.DPValueNs, "foo", 3)
	e.generics[e.foo] = ty.NewGenerics(base.NoDef, 0, []ty.GenericParamDef{
		param(e.foo, "T", 0, ty.TypeParamKind), param(e.foo, "N", 1, ty.ConstParamKind)}, false)
	e.tr = def(root, base.DefTrait, ty.DPTypeNs, "Tr", 4)
	e.generics[e.tr] = ty.NewGenerics(base.NoDef, 0, []ty.GenericParamDef{{Name: "Self", Def: e.tr, Index: 0}}, true)
	e.item = def(e.tr, base.DefAssocTy, ty.DPTypeNs, "Item", 5)
	e.generics[e.item] = ty.NewGenerics(e.tr, 1, nil, false)
	e.body = def(root, base.DefFn, ty.DPValueNs, "body", 6)
	e.generics[e.body] = ty.NewGenerics(base.NoDef, 0, nil, false)
	e.opq = def(e.body, base.DefOpaqueTy, ty.DPOpaqueTy, "", 7)
	e.generics[e.opq] = ty.NewGenerics(base.NoDef, 0, []ty.GenericParamDef{param(e.opq, "T", 0, ty.TypeParamKind)}, false)
	e.other = def(root, base.DefOpaqueTy, ty.DPOpaqueTy, "", 8)
	e.generics[e.other] = ty.NewGenerics(base.NoDef, 0, nil, false)
	e.closure = def(e.body, base.DefClosure, ty.DPClosure, "", 9)
	e.foreign = def(root, base.DefForeignTy, ty.DPTypeNs, "Ext", 10)
	e.anon = def(e.body, base.DefAnonConst, ty.DPAnonConst, "", 11)
	e.generics[e.anon] = ty.NewGenerics(base.NoDef, 0, nil, false)

	e.vecAdt = ty.NewAdtDef(e.vec, ty.AdtStruct, []ty.VariantDef{{Def: e.vec, Name: "Vec"}}, ty.ReprOptions{}, 0)
	e.pairAdt = ty.NewAdtDef(e.pair, ty.AdtStruct, []ty.VariantDef{{Def: e.pair, Name: "Pair"}}, ty.ReprOptions{}, 0)

	middle.GenericsOfQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.Generics {
		if g, ok := e.generics[d]; ok {
			return g
		}
		t.Fatalf("generics_of(%v)", d)
		return nil
	})
	middle.AdtDefQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.AdtDef {
		switch d {
		case e.vec:
			return e.vecAdt
		case e.pair:
			return e.pairAdt
		}
		t.Fatalf("adt_def(%v)", d)
		return nil
	})
	middle.AssociatedItemQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.AssocItem {
		if d == e.item {
			return &ty.AssocItem{Def: d, Kind: ty.AssocType, Name: "Item", TraitItem: base.NoDef}
		}
		t.Fatalf("associated_item(%v)", d)
		return nil
	})
	middle.ExplicitItemBoundsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) []ty.SpannedPredicate {
		switch d {
		case e.opq:
			// Opq<T>: Tr, <Opq<T> as Tr>::Item == T
			self := ty.NewOpaque(e.opq, ty.NewArgsFromTys(ty.NewParam(0, "T")))
			tr := ty.NewTraitRef(e.tr, ty.TypeArg(self))
			proj := ty.NewProjectionPredicate(ty.ProjectionPredicate{
				Alias: ty.AliasTerm{Kind: ty.ProjectionTy, Def: e.item, Args: tr.Args},
				Term:  ty.TypeTerm(ty.NewParam(0, "T")),
			})
			return []ty.SpannedPredicate{{Pred: tr.ToPredicate()}, {Pred: proj}}
		case e.other:
			return nil
		}
		t.Fatalf("explicit_item_bounds(%v)", d)
		return nil
	})
	return e
}

func (e *testEnv) infcx() *InferCtxt {
	return NewBuilder(e.tcx).WithDefiningOpaqueTypes([]base.DefId{e.opq}).Build(ty.TypeckFor(e.body))
}

func (e *testEnv) vecOf(t *ty.Ty) *ty.Ty { return ty.NewAdt(e.vecAdt, ty.NewArgsFromTys(t)) }

func (e *testEnv) pairOf(a, b *ty.Ty) *ty.Ty { return ty.NewAdt(e.pairAdt, ty.NewArgsFromTys(a, b)) }

func (e *testEnv) proj(self *ty.Ty) *ty.Ty { return ty.NewProjection(e.item, ty.NewArgsFromTys(self)) }

func (e *testEnv) opaque(arg *ty.Ty) *ty.Ty { return ty.NewOpaque(e.opq, ty.NewArgsFromTys(arg)) }

func at(infcx *InferCtxt) At { return infcx.At(DummyCause(), ty.EmptyParamEnv) }

func mustEq(t *testing.T, infcx *InferCtxt, a, b *ty.Ty) PredicateObligations {
	t.Helper()
	obls, err := at(infcx).Eq(DefineOpaqueTypesYes, a, b)
	if err != nil {
		t.Fatalf("Eq(%v, %v): %v", a, b, err)
	}
	return obls
}

func mustFail(t *testing.T, infcx *InferCtxt, a, b *ty.Ty, kind TypeErrorKind) {
	t.Helper()
	_, err := at(infcx).Eq(DefineOpaqueTypesYes, a, b)
	te, ok := err.(*TypeError)
	if !ok || te.Kind != kind {
		t.Fatalf("Eq(%v, %v) = %v, want %v", a, b, err, kind)
	}
}

func resolved(t *testing.T, infcx *InferCtxt, v *ty.Ty) *ty.Ty {
	t.Helper()
	r, err := FullyResolve(infcx, v)
	if err != nil {
		t.Fatalf("FullyResolve(%v): %v", v, err)
	}
	return r
}

func usize(n uint64) *ty.Const { return ty.NewUsizeConst(n) }
