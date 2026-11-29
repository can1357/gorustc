package middle

import (
	"slices"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

var (
	depA = NewQuery[int, int]("test_dep_a")
	depB = NewQuery[int, int]("test_dep_b")
	depC = NewQuery[int, int]("test_dep_c")
	depD = NewQuery[int, int]("test_dep_d")
)

func in(k uint64) DepInput {
	return DepInput{Kind: DepOwnerBody, Crate: 1, Key: k, FP: Fingerprint{k, k}}
}

// depWorld is a synthetic query graph:
//
//	A(k) reads in(100+k), B(k), C(k)
//	B(k) reads in(200+k), D(k)
//	C(k) reads in(300), D(k)
//	D(k) reads in(400+k)
func depWorld(t *testing.T) *Ctxt {
	tcx := newRootedCtxt(1, "core", "app")
	tcx.EnableDeps()
	depA.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		tcx.RecordInput(in(100 + uint64(k)))
		return depB.Get(tcx, k) + depC.Get(tcx, k)
	})
	depB.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		tcx.RecordInput(in(200 + uint64(k)))
		return depD.Get(tcx, k) + 1
	})
	depC.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		tcx.RecordInput(in(300))
		return depD.Get(tcx, k) + 2
	})
	depD.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		tcx.RecordInput(in(400 + uint64(k)))
		return k
	})
	return tcx
}

func TestDepSetsAreClosures(t *testing.T) {
	tcx := depWorld(t)
	// Warm D(1) and B(1) first so that A(1) reads them from the memo.
	tcx.Recording(func() { depB.Get(tcx, 1) })
	want := map[string]DepSet{
		"A": tcx.NewDepSet(in(101), in(201), in(300), in(401)),
		"B": tcx.NewDepSet(in(201), in(401)),
		"C": tcx.NewDepSet(in(300), in(401)),
		"D": tcx.NewDepSet(in(401)),
	}
	got := map[string]DepSet{
		"A": tcx.Recording(func() { depA.Get(tcx, 1) }),
		"B": tcx.Recording(func() { depB.Get(tcx, 1) }),
		"C": tcx.Recording(func() { depC.Get(tcx, 1) }),
		"D": tcx.Recording(func() { depD.Get(tcx, 1) }),
	}
	for n, w := range want {
		if !slices.Equal(got[n].Inputs(), w.Inputs()) {
			t.Errorf("%s: %v, want %v", n, got[n].Inputs(), w.Inputs())
		}
	}
	// Memoized entries carry the same sets.
	e := depA.table(tcx).load(1)
	if e.deps != got["A"] || !slices.Equal(e.deps.Inputs(), want["A"].Inputs()) {
		t.Errorf("memoized A: %v", e.deps.Inputs())
	}
	// Nested recording scopes propagate outward.
	outer := tcx.Recording(func() {
		tcx.Recording(func() { depD.Get(tcx, 1) })
		tcx.RecordInput(in(9))
	})
	if !slices.Equal(outer.Inputs(), tcx.NewDepSet(in(9), in(401)).Inputs()) {
		t.Errorf("outer: %v", outer.Inputs())
	}
}

func TestDepSetsRacingDuplicates(t *testing.T) {
	tcx := depWorld(t)
	var wg sync.WaitGroup
	sets := make([]DepSet, 16)
	for i := range sets {
		wg.Go(func() {
			h := tcx.Fork()
			sets[i] = h.Recording(func() { depA.Get(h, 2) })
		})
	}
	wg.Wait()
	want := tcx.NewDepSet(in(102), in(202), in(300), in(402))
	for i, s := range sets {
		if !slices.Equal(s.Inputs(), want.Inputs()) || s != sets[0] {
			t.Errorf("caller %d: %v", i, s.Inputs())
		}
	}
}

func TestDepRecordingOff(t *testing.T) {
	tcx := newRootedCtxt(1, "core", "app")
	depD.ProvideFor(tcx, func(tcx *Ctxt, k int) int { tcx.RecordInput(in(1)); return k })
	if s := tcx.Recording(func() { depD.Get(tcx, 1) }); !s.IsEmpty() {
		t.Errorf("recording off: %v", s.Inputs())
	}
	if e := depD.table(tcx).load(1); !e.deps.IsEmpty() {
		t.Error("memo must carry no set when recording is off")
	}
}

func TestDepFingerprintsAndOverflow(t *testing.T) {
	tcx := newRootedCtxt(0, "core", "app")
	tcx.EnableDeps()
	root := tcx.CreateCrateRoot(0, base.Span{})
	tcx.CreateCrateRoot(1, base.Span{})
	f := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}, DefData{Kind: base.DefFn})
	// No fingerprint provider: the set is incomplete.
	s := tcx.Recording(func() { tcx.RecordImplSet(f, 0) })
	if s.Complete() {
		t.Error("missing fingerprint must make the set incomplete")
	}
	bothFP(tcx, OwnerSigFingerprintQuery, func(tcx *Ctxt, d base.DefId) Fingerprint { return Fingerprint{7, uint64(d.Index)} })
	bothFP(tcx, CrateTableFingerprintQuery, func(tcx *Ctxt, k CrateTableKey) Fingerprint { return Fingerprint{5, 5} })
	s = tcx.Recording(func() { tcx.RecordOwnerSig(f); tcx.DefKind(f) })
	if !s.Complete() || s.Len() != 2 {
		t.Errorf("sig + def entry: %v", s.Inputs())
	}
	dph := tcx.DefPathHash(f)
	if !s.Contains(DepInput{Kind: DepOwnerSig, Crate: 1000, Key: dph, FP: Fingerprint{7, uint64(f.Index)}}) {
		t.Errorf("owner sig input missing: %v", s.Inputs())
	}
	// Overflow: coarsened to the interface of the crates involved.
	SetCrateInterfaceFingerprint(1001, Fingerprint{9, 1})
	bothFP(tcx, CrateTableFingerprintQuery, func(tcx *Ctxt, k CrateTableKey) Fingerprint { return Fingerprint{5, 5} })
	big := tcx.Recording(func() {
		for i := range DepOverflow + 1 {
			tcx.RecordInput(DepInput{Kind: DepOwnerBody, Crate: 1001, Key: uint64(i)})
		}
		tcx.RecordCrateTable(0, CrateTableLangItems)
	})
	ins := big.Inputs()
	if len(ins) != 2 || !slices.ContainsFunc(ins, func(x DepInput) bool {
		return x.Kind == DepCrateInterface && x.Crate == 1001 && x.FP == Fingerprint{9, 1}
	}) {
		t.Errorf("overflow: %v", ins)
	}
}

func BenchmarkDepRecording(b *testing.B) {
	for _, on := range []bool{false, true} {
		name := "off"
		if on {
			name = "on"
		}
		b.Run(name, func(b *testing.B) {
			tcx := newRootedCtxt(1, "core", "app")
			if on {
				tcx.EnableDeps()
			}
			depD.ProvideFor(tcx, func(tcx *Ctxt, k int) int { tcx.RecordInput(in(uint64(k))); return k })
			for k := range 64 {
				depD.Get(tcx, k)
			}
			b.ReportAllocs()
			for range b.N {
				tcx.Recording(func() {
					for k := range 64 {
						depD.Get(tcx, k)
					}
				})
			}
		})
	}
}

func TestDepsValidAndStableLookup(t *testing.T) {
	tcx := newRootedCtxt(0, "core", "app")
	tcx.EnableDeps()
	root := tcx.CreateCrateRoot(0, base.Span{})
	tcx.CreateCrateRoot(1, base.Span{})
	f := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}, DefData{Kind: base.DefFn})
	tr := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPTypeNs, Name: "Tr"}, DefData{Kind: base.DefTrait})
	if d, ok := tcx.DefIdOfStable(1000, tcx.DefPathHash(f)); !ok || d != f {
		t.Errorf("DefIdOfStable = %v %v", d, ok)
	}
	if _, ok := tcx.DefIdOfStable(4242, 1); ok {
		t.Error("unknown crate")
	}
	g := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPValueNs, Name: "g"}, DefData{Kind: base.DefFn})
	if d, ok := tcx.DefIdOfStable(1000, tcx.DefPathHash(g)); !ok || d != g {
		t.Error("definitions created after the index was built")
	}
	body := Fingerprint{1, 1}
	bothFP(tcx, OwnerBodyFingerprintQuery, func(tcx *Ctxt, d base.DefId) Fingerprint { return body })
	bothFP(tcx, ImplSetFingerprintQuery, func(tcx *Ctxt, k ImplSetKey) Fingerprint { return Fingerprint{2, uint64(k.Crate)} })
	bothFP(tcx, CrateTableFingerprintQuery, func(tcx *Ctxt, k CrateTableKey) Fingerprint { return Fingerprint{3, 3} })
	bothFP(tcx, ImplSetFingerprintQuery, func(tcx *Ctxt, k ImplSetKey) Fingerprint { return Fingerprint{2, uint64(k.Crate)} })
	s := tcx.Recording(func() {
		tcx.RecordOwnerBody(f)
		tcx.DefKind(f)
		tcx.RecordImplSet(tr, 0)
		tcx.RecordCrateTable(0, CrateTableLangItems)
	})
	if !s.Complete() {
		t.Fatalf("incomplete: %v", s.Inputs())
	}
	if !tcx.DepsValid(s.Inputs()) {
		t.Error("fresh set must be valid")
	}
	if n := testing.AllocsPerRun(10, func() { tcx.DepsValid(s.Inputs()) }); n != 0 {
		t.Errorf("DepsValid allocates %v", n)
	}
	// A second session with a changed body: the set is invalid.
	tcx2 := newRootedCtxt(0, "core", "app")
	root2 := tcx2.CreateCrateRoot(0, base.Span{})
	tcx2.CreateCrateRoot(1, base.Span{})
	tcx2.CreateDef(root2, ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}, DefData{Kind: base.DefFn})
	tcx2.CreateDef(root2, ty.DefPathData{Kind: ty.DPTypeNs, Name: "Tr"}, DefData{Kind: base.DefTrait})
	bothFP(tcx2, OwnerBodyFingerprintQuery, func(tcx *Ctxt, d base.DefId) Fingerprint { return Fingerprint{1, 2} })
	bothFP(tcx2, ImplSetFingerprintQuery, func(tcx *Ctxt, k ImplSetKey) Fingerprint { return Fingerprint{2, uint64(k.Crate)} })
	bothFP(tcx2, CrateTableFingerprintQuery, func(tcx *Ctxt, k CrateTableKey) Fingerprint { return Fingerprint{3, 3} })
	bothFP(tcx2, ImplSetFingerprintQuery, func(tcx *Ctxt, k ImplSetKey) Fingerprint { return Fingerprint{2, uint64(k.Crate)} })
	if tcx2.DepsValid(s.Inputs()) {
		t.Error("changed body must invalidate")
	}
	bothFP(tcx2, OwnerBodyFingerprintQuery, func(tcx *Ctxt, d base.DefId) Fingerprint { return body })
	tcx3 := tcx2 // providers are per compilation; rebuild
	_ = tcx3
}

func TestDefTableFingerprintIgnoresSpans(t *testing.T) {
	mk := func(lo base.Pos) Fingerprint {
		tcx := newRootedCtxt(1, "core", "app")
		root := tcx.CreateCrateRoot(0, base.Span{Lo: lo, Hi: lo + 1})
		tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}, DefData{Kind: base.DefFn, Span: base.Span{Lo: lo + 5, Hi: lo + 9}})
		return tcx.DefTableFingerprint(0)
	}
	if mk(10) != mk(500) {
		t.Error("def table fingerprint depends on spans")
	}
	tcx := newRootedCtxt(1, "core", "app")
	root := tcx.CreateCrateRoot(0, base.Span{})
	tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}, DefData{Kind: base.DefConst})
	if tcx.DefTableFingerprint(0) == mk(10) {
		t.Error("def table fingerprint must depend on kinds")
	}
}

func TestDepTableAndVisit(t *testing.T) {
	tcx := newRootedCtxt(0, "core", "app")
	tcx.EnableDeps()
	root := tcx.CreateCrateRoot(0, base.Span{})
	tcx.CreateCrateRoot(1, base.Span{})
	f := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}, DefData{Kind: base.DefFn})
	g := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPValueNs, Name: "g"}, DefData{Kind: base.DefFn})
	body := map[base.DefId]Fingerprint{f: {1, 1}, g: {2, 2}}
	bothFP(tcx, OwnerBodyFingerprintQuery, func(tcx *Ctxt, d base.DefId) Fingerprint { return body[d] })
	bothFP(tcx, CrateTableFingerprintQuery, func(tcx *Ctxt, k CrateTableKey) Fingerprint { return Fingerprint{3, 3} })
	depD.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		if k == 0 {
			tcx.RecordOwnerBody(f)
		} else {
			tcx.RecordOwnerBody(g)
		}
		tcx.DefKind(f)
		return k
	})
	sa := tcx.Recording(func() { depD.Get(tcx, 0); depD.Get(tcx, 1) })
	sb := tcx.Recording(func() { depD.Get(tcx, 1) })
	if !sa.Complete() || !sb.Complete() {
		t.Fatal("complete without flattening")
	}
	var visited []DepInput
	sa.Visit(func(in DepInput) { visited = append(visited, in) })
	slices.SortFunc(visited, compareDepInput)
	if !slices.Equal(slices.Compact(visited), sa.Inputs()) {
		t.Errorf("Visit %v vs Inputs %v", visited, sa.Inputs())
	}
	tab := NewDepTable()
	ia, ib := tab.Add(sa), tab.Add(sb)
	if tab.Add(sb) != ib || tab.Len() != 3 {
		t.Errorf("shared nodes: %d nodes", tab.Len())
	}
	rd, err := tcx.OpenDepTable(tab.Bytes())
	if err != nil || !rd.Valid(ia) || !rd.Valid(ib) || !rd.Valid(0) {
		t.Fatalf("fresh table must validate: %v", err)
	}
	if got := rd.Set(ia); !slices.Equal(got.Inputs(), sa.Inputs()) || rd.Set(ia) != got {
		t.Errorf("Set(ia) = %v, want %v", got.Inputs(), sa.Inputs())
	}
	var vis []DepInput
	rd.Visit(ib, func(in DepInput) { vis = append(vis, in) })
	slices.SortFunc(vis, compareDepInput)
	if !slices.Equal(slices.Compact(vis), sb.Inputs()) {
		t.Errorf("Visit(ib) = %v", vis)
	}
	body[g] = Fingerprint{9, 9}
	OwnerBodyFingerprintQuery.Forget(tcx, g)
	rd, _ = tcx.OpenDepTable(tab.Bytes())
	if rd.Valid(ia) || rd.Valid(ib) {
		t.Error("changed body of g must invalidate both sets")
	}
	if _, err := tcx.OpenDepTable([]byte{5}); err == nil {
		t.Error("truncated table must fail")
	}
}

func TestDepFingerprintsUpstreamCrates(t *testing.T) {
	defs := testExtDefs{{Kind: base.DefMod, Parent: base.InvalidDefIndex, Path: ty.DisambiguatedDefPathData{Data: ty.DefPathData{Kind: ty.DPCrateRoot}}},
		{Kind: base.DefFn, Parent: 0, Path: ty.DisambiguatedDefPathData{Data: ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}}}}
	f := base.DefId{Krate: 0, Index: 1}
	tcx := newRootedCtxt(1, "core", "app")
	tcx.EnableDeps()
	tcx.SetExternDefs(0, defs)
	tcx.CreateCrateRoot(1, base.Span{})
	OwnerBodyFingerprintQuery.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) Fingerprint { return Fingerprint{1, 1} })
	CrateTableFingerprintQuery.ProvideFor(tcx, func(tcx *Ctxt, k CrateTableKey) Fingerprint { return Fingerprint{3, 3} })
	// Upstream inputs need extern providers (local ones serve the root).
	if s := tcx.Recording(func() { tcx.RecordOwnerBody(f); tcx.DefKind(f) }); s.Complete() {
		t.Error("upstream crate without extern providers must be incomplete")
	}
	tcx = newRootedCtxt(1, "core", "app")
	tcx.EnableDeps()
	tcx.SetExternDefs(0, defs)
	tcx.CreateCrateRoot(1, base.Span{})
	OwnerBodyFingerprintQuery.ProvideExternFor(tcx, func(tcx *Ctxt, d base.DefId) Fingerprint { return Fingerprint{1, 1} })
	CrateTableFingerprintQuery.ProvideExternFor(tcx, func(tcx *Ctxt, k CrateTableKey) Fingerprint { return Fingerprint{3, 3} })
	if s := tcx.Recording(func() { tcx.RecordOwnerBody(f); tcx.DefKind(f) }); !s.Complete() || !tcx.DepsValid(s.Inputs()) {
		t.Errorf("upstream crate with extern providers: %v", s.Inputs())
	}
}

// bothFP registers f as the local and the extern fingerprint provider (the
// tests' crate 0 is upstream of the root crate 1).
func bothFP[K comparable](tcx *Ctxt, q *Query[K, Fingerprint], f Provider[K, Fingerprint]) {
	q.ProvideFor(tcx, f)
	q.ProvideExternFor(tcx, f)
}
