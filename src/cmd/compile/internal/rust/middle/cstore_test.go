package middle

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

type testCrateKey struct {
	def base.DefId
	n   int
}

func (k testCrateKey) KeyCrate() base.CrateNum { return k.def.Krate }

var (
	testExtDef   = NewQuery[base.DefId, string]("test_ext_def")
	testExtCrate = NewQuery[base.CrateNum, string]("test_ext_crate")
	testExtKey   = NewQuery[testCrateKey, string]("test_ext_key")
	testExtWhole = NewQuery[string, string]("test_ext_whole")
)

func newRootedCtxt(root base.CrateNum, crates ...string) *Ctxt {
	g := &session.Graph{Root: root}
	for i, n := range crates {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(i), Name: n, StableID: uint64(1000 + i)})
	}
	return New(&session.Session{Graph: g})
}

func TestProvideExternDispatch(t *testing.T) {
	tcx := newRootedCtxt(1, "core", "app")
	core, app := base.DefId{Krate: 0, Index: 3}, base.DefId{Krate: 1, Index: 3}
	// Without an extern provider every key uses the local provider.
	testExtDef.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) string { return "local" })
	if got := testExtDef.Get(tcx, core); got != "local" {
		t.Errorf("no extern provider: %q", got)
	}
	tcx = newRootedCtxt(1, "core", "app")
	testExtDef.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) string { return "local" })
	testExtDef.ProvideExternFor(tcx, func(tcx *Ctxt, d base.DefId) string { return "extern" })
	testExtCrate.ProvideFor(tcx, func(tcx *Ctxt, c base.CrateNum) string { return "local" })
	testExtCrate.ProvideExternFor(tcx, func(tcx *Ctxt, c base.CrateNum) string { return "extern" })
	testExtKey.ProvideFor(tcx, func(tcx *Ctxt, k testCrateKey) string { return "local" })
	testExtKey.ProvideExternFor(tcx, func(tcx *Ctxt, k testCrateKey) string { return "extern" })
	for _, c := range []struct {
		got, want string
	}{
		{testExtDef.Get(tcx, core), "extern"},
		{testExtDef.Get(tcx, app), "local"},
		{testExtCrate.Get(tcx, 0), "extern"},
		{testExtCrate.Get(tcx, 1), "local"},
		{testExtKey.Get(tcx, testCrateKey{core, 1}), "extern"},
		{testExtKey.Get(tcx, testCrateKey{app, 1}), "local"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	if got := testExtDef.ExternProviderFor(tcx)(tcx, core); got != "extern" {
		t.Errorf("ExternProviderFor = %q", got)
	}
	if testExtWhole.IsPerCrate() || !testExtKey.IsPerCrate() {
		t.Error("IsPerCrate")
	}
	if msg := mustICE(t, func() { testExtWhole.ProvideExternFor(tcx, func(*Ctxt, string) string { return "" }) }); msg == "" {
		t.Error("ProvideExtern on a whole-program query must fail")
	}
}

type testStore struct{ CrateStore }

func TestCrateStoreRegistry(t *testing.T) {
	tcx := newRootedCtxt(1, "core", "app")
	if tcx.CrateStore(0) != nil || tcx.CrateStore(1) != nil {
		t.Fatal("no stores registered")
	}
	s := testStore{}
	tcx.SetCrateStore(0, s)
	if tcx.CrateStore(0) != CrateStore(s) || tcx.CrateStore(1) != nil {
		t.Error("registry")
	}
	tcx.SetCrateStore(1, s)
	if tcx.CrateStore(1) != nil || tcx.SourceStore(1) != CrateStore(s) {
		t.Error("root store is visible only through SourceStore")
	}
}

type testExtDefs []DefData

func (t testExtDefs) NumDefs() int                       { return len(t) }
func (t testExtDefs) Def(i base.DefIndex) DefData        { return t[i] }
func (t testExtDefs) DefPathHash(i base.DefIndex) uint64 { return 7000 + uint64(i) }

func TestExternDefTable(t *testing.T) {
	tcx := newRootedCtxt(1, "core", "app")
	defs := make(testExtDefs, 500)
	defs[0] = DefData{Kind: base.DefMod, Parent: base.InvalidDefIndex, Path: ty.DisambiguatedDefPathData{Data: ty.DefPathData{Kind: ty.DPCrateRoot}}}
	for i := 1; i < len(defs); i++ {
		defs[i] = DefData{Kind: base.DefFn, Parent: 0, Path: ty.DisambiguatedDefPathData{Data: ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}, Disambiguator: uint32(i)}}
	}
	tcx.SetExternDefs(0, defs)
	if tcx.NumDefs(0) != 500 || tcx.DefKind(base.DefId{Krate: 0, Index: 499}) != base.DefFn ||
		tcx.Parent(base.DefId{Krate: 0, Index: 300}) != CrateRoot(0) {
		t.Error("extern table not served")
	}
	if tcx.DefPathHash(base.DefId{Krate: 0, Index: 42}) != 7042 {
		t.Error("extern def-path hash not served")
	}
	mustICE(t, func() {
		tcx.CreateDef(CrateRoot(0), ty.DefPathData{Kind: ty.DPValueNs, Name: "g"}, DefData{Kind: base.DefFn})
	})
}

// TestDefPathHash: hashes depend only on the def path and the stable crate
// id, so two sessions creating definitions in different orders agree.
func TestDefPathHash(t *testing.T) {
	mk := func(order []string) (*Ctxt, map[string]base.DefId) {
		tcx := newRootedCtxt(1, "core", "app")
		root := tcx.CreateCrateRoot(0, base.Span{})
		tcx.CreateCrateRoot(1, base.Span{})
		ids := map[string]base.DefId{}
		for _, n := range order {
			ids[n] = tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPTypeNs, Name: n}, DefData{Kind: base.DefStruct})
		}
		ids["impl0"] = tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPImpl}, DefData{Kind: base.DefImpl})
		ids["impl1"] = tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPImpl}, DefData{Kind: base.DefImpl})
		ids["m"] = tcx.CreateDef(ids[order[0]], ty.DefPathData{Kind: ty.DPValueNs, Name: "m"}, DefData{Kind: base.DefAssocFn})
		return tcx, ids
	}
	t1, a := mk([]string{"A", "B"})
	t2, b := mk([]string{"B", "A"})
	seen := map[uint64]string{}
	for _, n := range []string{"A", "B", "impl0", "impl1"} {
		h1, h2 := t1.DefPathHash(a[n]), t2.DefPathHash(b[n])
		if h1 != h2 {
			t.Errorf("%s: %x vs %x", n, h1, h2)
		}
		if o, dup := seen[h1]; dup {
			t.Errorf("%s and %s collide", n, o)
		}
		seen[h1] = n
	}
	if t1.DefPathHash(a["m"]) == t2.DefPathHash(b["m"]) {
		t.Error("m under A vs m under B must differ")
	}
	if t1.DefPathHash(base.DefId{Krate: 0, Index: 0}) == t1.DefPathHash(base.DefId{Krate: 1, Index: 0}) {
		t.Error("crate roots of different crates must differ")
	}
}

func TestCodegenCrateOfSysrootOnly(t *testing.T) {
	g := &session.Graph{Root: 2}
	for i, n := range []string{"core", "alloc", "app"} {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(i), Name: n, IsSysroot: i < 2})
	}
	tcx := New(&session.Session{Graph: g})
	for c := range 3 {
		tcx.CreateCrateRoot(base.CrateNum(c), base.Span{})
	}
	vec := tcx.CreateDef(CrateRoot(1), ty.DefPathData{Kind: ty.DPTypeNs, Name: "Vec"}, DefData{Kind: base.DefStruct})
	push := tcx.CreateDef(vec, ty.DefPathData{Kind: ty.DPValueNs, Name: "push"}, DefData{Kind: base.DefAssocFn})
	my := tcx.CreateDef(CrateRoot(2), ty.DefPathData{Kind: ty.DPTypeNs, Name: "MyType"}, DefData{Kind: base.DefStruct})
	adt := func(d base.DefId) *ty.AdtDef {
		return ty.NewAdtDef(d, ty.AdtStruct, []ty.VariantDef{{Def: d}}, ty.ReprOptions{}, 0)
	}
	vecOf := func(t *ty.Ty) *ty.Ty { return ty.NewAdt(adt(vec), ty.NewArgs(ty.TypeArg(t))) }
	pushU8 := ty.NewInstance(push, ty.NewArgs(ty.TypeArg(ty.Types.U8)))
	pushMy := ty.NewInstance(push, ty.NewArgs(ty.TypeArg(ty.NewAdt(adt(my), ty.GenericArgs{}))))
	pushVecMy := ty.NewInstance(push, ty.NewArgs(ty.TypeArg(ty.NewImmRef(vecOf(ty.NewAdt(adt(my), ty.GenericArgs{}))))))
	if c := tcx.CodegenCrateOf(pushU8); c != 1 {
		t.Errorf("Vec<u8>::push → crate %d, want alloc", c)
	}
	if c := tcx.CodegenCrateOf(pushMy); c != 2 {
		t.Errorf("Vec<MyType>::push → crate %d, want root", c)
	}
	if tcx.IsSysrootOnly(pushVecMy) {
		t.Error("nested user type must make the instance non-sysroot")
	}
}
