package middle

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

func newTestCtxt(crates ...string) *Ctxt {
	g := &session.Graph{}
	for i, n := range crates {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(i), Name: n})
	}
	return New(&session.Session{Graph: g})
}

func mustICE(t *testing.T, f func()) string {
	t.Helper()
	var msg string
	func() {
		defer func() {
			r := recover()
			ice, ok := r.(*base.ICE)
			if !ok {
				t.Fatalf("expected ICE, got %v", r)
			}
			msg = ice.Msg
		}()
		f()
	}()
	return msg
}

func TestDefTableAndPaths(t *testing.T) {
	tcx := newTestCtxt("core", "app")
	root := tcx.CreateCrateRoot(1, base.Span{})
	if root != CrateRoot(1) || tcx.DefKind(root) != base.DefMod {
		t.Fatal("crate root")
	}
	mod := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPTypeNs, Name: "net"}, DefData{Kind: base.DefMod})
	strct := tcx.CreateDef(mod, ty.DefPathData{Kind: ty.DPTypeNs, Name: "Addr"}, DefData{Kind: base.DefStruct})
	ctor := tcx.CreateDef(strct, ty.DefPathData{Kind: ty.DPCtor}, DefData{Kind: base.DefCtor, CtorOf: base.CtorOfStruct, CtorKind: base.CtorFn})
	impl0 := tcx.CreateDef(mod, ty.DefPathData{Kind: ty.DPImpl}, DefData{Kind: base.DefImpl})
	impl1 := tcx.CreateDef(mod, ty.DefPathData{Kind: ty.DPImpl}, DefData{Kind: base.DefImpl, ImplOfTrait: true})
	method := tcx.CreateDef(impl1, ty.DefPathData{Kind: ty.DPValueNs, Name: "parse"}, DefData{Kind: base.DefAssocFn})
	clo0 := tcx.CreateDef(method, ty.DefPathData{Kind: ty.DPClosure}, DefData{Kind: base.DefClosure})
	clo1 := tcx.CreateDef(method, ty.DefPathData{Kind: ty.DPClosure}, DefData{Kind: base.DefClosure})
	dupFn := tcx.CreateDef(mod, ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}, DefData{Kind: base.DefFn})
	dupFn2 := tcx.CreateDef(mod, ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}, DefData{Kind: base.DefFn})
	anon := tcx.CreateDef(strct, ty.DefPathData{Kind: ty.DPAnonConst}, DefData{Kind: base.DefAnonConst})

	cases := []struct {
		def  base.DefId
		want string
	}{
		{root, "app"},
		{mod, "app::net"},
		{strct, "app::net::Addr"},
		{ctor, "app::net::Addr::{constructor#0}"},
		{impl0, "app::net::{impl#0}"},
		{impl1, "app::net::{impl#1}"},
		{method, "app::net::{impl#1}::parse"},
		{clo0, "app::net::{impl#1}::parse::{closure#0}"},
		{clo1, "app::net::{impl#1}::parse::{closure#1}"},
		{dupFn, "app::net::f"},
		{dupFn2, "app::net::f#1"},
		{anon, "app::net::Addr::{constant#0}"},
	}
	for _, c := range cases {
		if got := tcx.DefPathDebugStr(c.def); got != c.want {
			t.Errorf("DefPathDebugStr(%v) = %q, want %q", c.def, got, c.want)
		}
	}
	if p := tcx.DefPath(clo1); len(p.Data) != 4 || p.FilenameFriendlyNoCrate() != "net-{impl#1}-parse-{closure#1}" {
		t.Errorf("DefPath = %+v", p)
	}
	if tcx.Parent(method) != impl1 || tcx.ParentModule(clo0) != mod || tcx.TypeckRoot(clo1) != method {
		t.Error("parents")
	}
	if n, ok := tcx.OptItemName(ctor); !ok || n != "Addr" {
		t.Error("ctor name")
	}
	if _, ok := tcx.OptItemName(impl0); ok {
		t.Error("impl has no name")
	}
	if tcx.ItemName(root) != "app" || !tcx.IsTraitImpl(impl1) || tcx.IsTraitImpl(impl0) || !tcx.IsDescendantOf(clo0, mod) {
		t.Error("helpers")
	}
	if tr, ok := tcx.ImplOfAssoc(method); !ok || tr != impl1 {
		t.Error("ImplOfAssoc")
	}
	if _, ok := tcx.OptParent(root); ok {
		t.Error("root parent")
	}
	mustICE(t, func() { tcx.DefKind(base.DefId{Krate: 1, Index: 999}) })

	// User-facing paths go through the ty printer; the impl segment needs
	// the impl's self type.
	TypeOfQuery.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *ty.Ty {
		if d == impl0 || d == impl1 {
			return ty.NewAdt(tcx.AdtDef(strct), ty.GenericArgs{})
		}
		panic("unexpected type_of")
	})
	AdtDefQuery.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *ty.AdtDef {
		return ty.NewAdtDef(d, ty.AdtStruct, []ty.VariantDef{{Def: d, Name: tcx.ItemName(d)}}, ty.ReprOptions{}, 0)
	})
	GenericsOfQuery.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *ty.Generics {
		return ty.NewGenerics(base.NoDef, 0, nil, false)
	})
	ImplTraitHeaderQuery.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *ty.ImplTraitHeader { return nil })
	if got := tcx.DefPathStr(method); got != "app::net::Addr::parse" {
		t.Errorf("DefPathStr = %q", got)
	}
	if got := tcx.DefPathStr(clo1); got != "app::net::Addr::parse::{closure#1}" {
		t.Errorf("DefPathStr closure = %q", got)
	}
	if got := tcx.TypeName(ty.NewAdt(tcx.AdtDef(strct), ty.GenericArgs{})); got != "app::net::Addr" {
		t.Errorf("TypeName = %q", got)
	}
}

func TestDefCreationConcurrentAcrossCrates(t *testing.T) {
	tcx := newTestCtxt("a", "b", "c", "d", "e", "f", "g", "h")
	var wg sync.WaitGroup
	for c := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			root := tcx.CreateCrateRoot(base.CrateNum(c), base.Span{})
			for i := range 5000 {
				d := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPValueNs, Name: "f"}, DefData{Kind: base.DefFn})
				if d.Index != base.DefIndex(i+1) || tcx.DefData(d).Path.Disambiguator != uint32(i) {
					t.Errorf("crate %d def %d: %v dis %d", c, i, d, tcx.DefData(d).Path.Disambiguator)
					return
				}
			}
		}()
	}
	wg.Wait()
	for c := range 8 {
		if tcx.NumDefs(base.CrateNum(c)) != 5001 {
			t.Errorf("crate %d has %d defs", c, tcx.NumDefs(base.CrateNum(c)))
		}
	}
}

// Test-only queries (declared at package init like real ones).
var (
	testSquare  = NewQuery[base.DefId, *int]("test_square")
	testSparse  = NewQuery[string, *string]("test_sparse")
	testCycleA  = NewQuery[base.DefId, int]("test_cycle_a")
	testCycleB  = NewQuery[base.DefId, int]("test_cycle_b")
	testRecover = NewQuery[int, int]("test_recover")
	testNoProv  = NewQuery[int, int]("test_no_provider")
)

func TestQueryMemoSequential(t *testing.T) {
	tcx := newTestCtxt("a", "b")
	var calls atomic.Int32
	testSquare.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *int {
		calls.Add(1)
		v := int(d.Index) * int(d.Index)
		return &v
	})
	for range 3 {
		for i := range 2000 {
			if v := testSquare.Get(tcx, base.DefId{Krate: 1, Index: base.DefIndex(i)}); *v != i*i {
				t.Fatalf("square(%d) = %d", i, *v)
			}
		}
	}
	if calls.Load() != 2000 {
		t.Errorf("provider called %d times, want 2000", calls.Load())
	}
	p1 := testSquare.Get(tcx, base.DefId{Krate: 1, Index: 7})
	if p2 := testSquare.Get(tcx.Fork(), base.DefId{Krate: 1, Index: 7}); p1 != p2 {
		t.Error("memo not shared across handles")
	}
	if _, ok := testSquare.Peek(tcx, base.DefId{Krate: 0, Index: 7}); ok {
		t.Error("Peek on unknown key")
	}
	f := 42
	if got := testSquare.Feed(tcx, base.DefId{Krate: 0, Index: 7}, &f); got != &f {
		t.Error("Feed should store")
	}
	if got := testSquare.Get(tcx, base.DefId{Krate: 0, Index: 7}); got != &f {
		t.Error("fed value not returned")
	}
	if got := testSquare.Feed(tcx, base.DefId{Krate: 1, Index: 7}, &f); got != p1 {
		t.Error("Feed must not overwrite")
	}

	var scalls atomic.Int32
	testSparse.ProvideFor(tcx, func(tcx *Ctxt, k string) *string {
		scalls.Add(1)
		s := strings.ToUpper(k)
		return &s
	})
	for range 2 {
		for i := range 500 {
			k := fmt.Sprint("k", i)
			if v := testSparse.Get(tcx, k); *v != strings.ToUpper(k) {
				t.Fatal("sparse value")
			}
		}
	}
	if scalls.Load() != 500 {
		t.Errorf("sparse provider called %d times", scalls.Load())
	}
	// A different compilation has its own memo.
	tcx2 := newTestCtxt("a", "b")
	testSquare.ProvideFor(tcx2, func(tcx *Ctxt, d base.DefId) *int { v := -1; return &v })
	if *testSquare.Get(tcx2, base.DefId{Krate: 1, Index: 7}) != -1 {
		t.Error("compilations share memo or providers")
	}
}

func TestQueryRacingCallersGetWinner(t *testing.T) {
	tcx := newTestCtxt("a")
	var calls atomic.Int32
	start := make(chan struct{})
	testSquare.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *int {
		calls.Add(1)
		<-start
		v := int(d.Index)
		return &v // a fresh pointer per computation
	})
	const G = 64
	got := make([]*int, G)
	var wg sync.WaitGroup
	for g := range G {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[g] = testSquare.Get(tcx.Fork(), base.DefId{Krate: 0, Index: 3})
		}()
	}
	for calls.Load() < 2 {
		// Wait until at least two goroutines compute concurrently.
	}
	close(start)
	wg.Wait()
	for g := 1; g < G; g++ {
		if got[g] != got[0] {
			t.Fatalf("goroutine %d got a different value pointer", g)
		}
	}
	if calls.Load() < 2 {
		t.Fatal("expected concurrent computations")
	}
	if testSquare.Get(tcx, base.DefId{Krate: 0, Index: 3}) != got[0] {
		t.Error("memo does not hold the winner")
	}
}

func TestQueryCycle(t *testing.T) {
	tcx := newTestCtxt("a")
	testCycleA.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) int { return testCycleB.Get(tcx, d) + 1 })
	testCycleB.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) int {
		if d.Index == 0 {
			return 0
		}
		return testCycleA.Get(tcx, d) + 1
	})
	if testCycleA.Get(tcx, base.DefId{Krate: 0, Index: 0}) != 1 {
		t.Error("acyclic case")
	}
	msg := mustICE(t, func() { testCycleA.Get(tcx, base.DefId{Krate: 0, Index: 5}) })
	want := "query cycle detected:\n    test_cycle_a(DefId(0:5))\n  -> test_cycle_b(DefId(0:5))\n  -> test_cycle_a(DefId(0:5))"
	if msg != want {
		t.Errorf("cycle report:\n%s\nwant:\n%s", msg, want)
	}
	if len(tcx.QueryStack()) != 0 {
		t.Errorf("stack not unwound: %v", tcx.QueryStack())
	}
	// The handle stays usable after a cycle panic was recovered.
	if testCycleB.Get(tcx, base.DefId{Krate: 0, Index: 0}) != 0 {
		t.Error("handle unusable after cycle")
	}

	testRecover.SetCycleRecovery(func(tcx *Ctxt, k int) int { return -100 })
	var calls int
	testRecover.ProvideFor(tcx, func(tcx *Ctxt, k int) int {
		calls++
		if k > 0 {
			return testRecover.Get(tcx, k-1) + 1
		}
		return testRecover.Get(tcx, 3) + 1 // cycles back to 3
	})
	if got := testRecover.Get(tcx, 3); got != -96 {
		t.Errorf("recovered value = %d, want -96", got)
	}
	if got := testRecover.Get(tcx, 3); got != -96 || calls != 4 {
		t.Errorf("recovered result not memoized: %d after %d calls", got, calls)
	}

	msg = mustICE(t, func() { testNoProv.Get(tcx, 1) })
	if !strings.Contains(msg, "test_no_provider") {
		t.Errorf("missing provider message %q", msg)
	}
	msg = mustICE(t, func() { tcx.TypeOf(base.DefId{Krate: 0, Index: 1}) })
	if !strings.Contains(msg, "type_of") {
		t.Errorf("missing provider message %q", msg)
	}
}

func TestQueryStats(t *testing.T) {
	tcx := newTestCtxt("a")
	tcx.EnableQueryStats()
	testSquare.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *int { v := 1; return &v })
	for range 3 {
		testSquare.Get(tcx, base.DefId{Krate: 0, Index: 1})
	}
	st := tcx.QueryStats()
	if len(st) != 1 || st[0].Name != "test_square" || st[0].Hits != 2 || st[0].Misses != 1 {
		t.Errorf("stats = %+v", st)
	}
}

func TestLangItems(t *testing.T) {
	tcx := newTestCtxt("core")
	root := tcx.CreateCrateRoot(0, base.Span{})
	fnT := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPTypeNs, Name: "Fn"}, DefData{Kind: base.DefTrait})
	sized := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPTypeNs, Name: "Sized"}, DefData{Kind: base.DefTrait})
	LangItemsQuery.ProvideFor(tcx, func(tcx *Ctxt, _ struct{}) *LangItems {
		l := NewLangItems()
		l.Set(LangItemFn, fnT)
		l.Set(LangItemSized, sized)
		return l
	})
	if d, ok := tcx.LangItems().SizedTrait(); !ok || d != sized {
		t.Error("SizedTrait")
	}
	if k, ok := tcx.FnTraitKind(fnT); !ok || k != ty.ClosureFn {
		t.Error("FnTraitKind")
	}
	if _, ok := tcx.FnTraitKind(sized); ok {
		t.Error("Sized is not an Fn trait")
	}
	if l, ok := LangItemFromName("fn_mut"); !ok || l != LangItemFnMut || l.Name() != "fn_mut" || l.String() != "FnMut" {
		t.Error("LangItemFromName")
	}
	if l, ok := LangItemFromName("deref"); !ok || l != LangItemDeref {
		t.Error("keyword-named lang item")
	}
	if _, ok := tcx.LangItem(LangItemCopy); ok {
		t.Error("undefined lang item")
	}
	msg := mustUnsupported(t, func() { tcx.RequireLangItem(LangItemCopy, base.Span{}) })
	if !strings.Contains(msg, "copy") {
		t.Errorf("message %q", msg)
	}
	l := NewLangItems()
	l.Set(LangItemFn, fnT)
	mustICE(t, func() { l.Set(LangItemFnMut, fnT) })

	AllDiagnosticItemsQuery.ProvideFor(tcx, func(tcx *Ctxt, _ struct{}) *DiagnosticItems {
		d := NewDiagnosticItems()
		d.Set("Fn", fnT)
		return d
	})
	if d, ok := tcx.GetDiagnosticItem("Fn"); !ok || d != fnT || !tcx.IsDiagnosticItem("Fn", fnT) {
		t.Error("diagnostic items")
	}
	if n, ok := tcx.GetDiagnosticName(fnT); !ok || n != "Fn" {
		t.Error("diagnostic name")
	}
}

func mustUnsupported(t *testing.T, f func()) string {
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

func TestCodegenInstanceAttrs(t *testing.T) {
	tcx := newTestCtxt("a")
	f := base.DefId{Krate: 0, Index: 1}
	clo := base.DefId{Krate: 0, Index: 2}
	CodegenFnAttrsQuery.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *CodegenFnAttrs {
		if d == clo {
			return &CodegenFnAttrs{Optimize: OptimizeSize}
		}
		return &CodegenFnAttrs{Flags: AttrNaked | AttrTrackCaller | AttrRustcStdInternalSymbol, SymbolName: "sym"}
	})
	item := tcx.CodegenInstanceAttrs(ty.Item(f))
	if !item.Has(AttrNaked) || item.SymbolName != "sym" || !item.ContainsExternIndicator() {
		t.Error("item attrs")
	}
	reify := tcx.CodegenInstanceAttrs(ty.InstanceKind{Tag: ty.InstReifyShim, Def: f})
	if reify.Has(AttrNaked) || reify.Has(AttrRustcStdInternalSymbol) || reify.SymbolName != "" || !reify.Has(AttrTrackCaller) {
		t.Errorf("reify attrs %+v", reify)
	}
	if item.SymbolName != "sym" {
		t.Error("shared attrs mutated")
	}
	once := tcx.CodegenInstanceAttrs(ty.InstanceKind{Tag: ty.InstClosureOnceShim, Def: f, Def2: clo})
	if once.Optimize != OptimizeSize {
		t.Error("closure once optimize")
	}
}

func BenchmarkQueryHitDense(b *testing.B) {
	tcx := newTestCtxt("a")
	testSquare.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *int { v := 1; return &v })
	d := base.DefId{Krate: 0, Index: 77}
	testSquare.Get(tcx, d)
	b.ReportAllocs()
	for range b.N {
		testSquare.Get(tcx, d)
	}
}

func BenchmarkQueryHitDenseParallel(b *testing.B) {
	tcx := newTestCtxt("a")
	testSquare.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *int { v := 1; return &v })
	d := base.DefId{Krate: 0, Index: 77}
	testSquare.Get(tcx, d)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		h := tcx.Fork()
		for pb.Next() {
			testSquare.Get(h, d)
		}
	})
}

func BenchmarkQueryHitSparse(b *testing.B) {
	tcx := newTestCtxt("a")
	testSparse.ProvideFor(tcx, func(tcx *Ctxt, k string) *string { return &k })
	testSparse.Get(tcx, "key")
	b.ReportAllocs()
	for range b.N {
		testSparse.Get(tcx, "key")
	}
}

func TestNewBox(t *testing.T) {
	tcx := newTestCtxt("alloc")
	root := tcx.CreateCrateRoot(0, base.Span{})
	box := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPTypeNs, Name: "Box"}, DefData{Kind: base.DefStruct})
	pT := tcx.CreateDef(box, ty.DefPathData{Kind: ty.DPTypeNs, Name: "T"}, DefData{Kind: base.DefTyParam})
	pA := tcx.CreateDef(box, ty.DefPathData{Kind: ty.DPTypeNs, Name: "A"}, DefData{Kind: base.DefTyParam})
	global := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPTypeNs, Name: "Global"}, DefData{Kind: base.DefStruct})
	LangItemsQuery.ProvideFor(tcx, func(tcx *Ctxt, _ struct{}) *LangItems {
		l := NewLangItems()
		l.Set(LangItemOwnedBox, box)
		return l
	})
	GenericsOfQuery.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *ty.Generics {
		if d == box {
			return ty.NewGenerics(base.NoDef, 0, []ty.GenericParamDef{
				{Name: "T", Def: pT, Index: 0}, {Name: "A", Def: pA, Index: 1, HasDefault: true}}, false)
		}
		return ty.NewGenerics(base.NoDef, 0, nil, false)
	})
	AdtDefQuery.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *ty.AdtDef {
		var f ty.AdtFlags
		if d == box {
			f = ty.AdtIsBox
		}
		return ty.NewAdtDef(d, ty.AdtStruct, []ty.VariantDef{{Def: d}}, ty.ReprOptions{}, f)
	})
	TypeOfQuery.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *ty.Ty {
		if d == pA {
			return ty.NewAdt(tcx.AdtDef(global), ty.GenericArgs{})
		}
		panic("unexpected type_of")
	})
	b := tcx.NewBox(ty.Types.U8)
	if !b.IsBox() || b.BoxedTy() != ty.Types.U8 || b.Args().TypeAt(1).AdtDef().Did != global {
		t.Errorf("NewBox = %v", b)
	}
	if got := tcx.TypeName(b); got != "alloc::Box<u8>" {
		t.Errorf("TypeName(box) = %q", got)
	}
}

func TestPrintEnvSpansAndLocalPaths(t *testing.T) {
	src, err := os.ReadFile("../ty/testdata/display.rs")
	if err != nil {
		t.Fatal(err)
	}
	sm := base.NewSourceMap()
	g := &session.Graph{Crates: []*session.Crate{{Num: 0, Name: "std"}, {Num: 1, Name: "display"}}, Root: 1}
	tcx := New(&session.Session{Graph: g, Sources: sm})
	f := sm.AddFile("display.rs", src, 1, base.Edition2024)
	lines := strings.Split(string(src), "\n")
	span := func(marker, sub string) base.Span {
		off := 0
		for _, l := range lines {
			if strings.Contains(l, marker) {
				lo := f.Start + base.Pos(off+strings.Index(l, sub))
				return base.Span{Lo: lo, Hi: lo + base.Pos(len(sub))}
			}
			off += len(l) + 1
		}
		t.Fatalf("no line %q", marker)
		return base.Span{}
	}
	root := tcx.CreateCrateRoot(1, base.Span{})
	mainFn := tcx.CreateDef(root, ty.DefPathData{Kind: ty.DPValueNs, Name: "main"}, DefData{Kind: base.DefFn})
	clo := tcx.CreateDef(mainFn, ty.DefPathData{Kind: ty.DPClosure}, DefData{Kind: base.DefClosure, Span: span("let v10", "|x: u8|")})
	GenericsOfQuery.ProvideFor(tcx, func(tcx *Ctxt, d base.DefId) *ty.Generics { return ty.NewGenerics(base.NoDef, 0, nil, false) })
	cl := ty.NewClosure(clo, ty.NewClosureArgs(ty.GenericArgs{}, ty.Types.I8, ty.NewFnPtr(ty.NewFnSig(nil, ty.Types.Unit, false, ty.Safe, ty.AbiRust)), ty.Types.Unit).Args)
	if got := tcx.TyString(cl); got != "{closure@display.rs:37:15: 37:22}" {
		t.Errorf("closure = %q", got)
	}
	if got := tcx.DefPathStr(clo); got != "main::{closure#0}" {
		t.Errorf("local def path = %q", got)
	}
	// Local anonymous constants print as their source text.
	anon := tcx.CreateDef(mainFn, ty.DefPathData{Kind: ty.DPAnonConst}, DefData{Kind: base.DefAnonConst, Span: span("let v28", "3")})
	arr := ty.NewArray(ty.Types.U8, ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: anon}))
	if got := tcx.TyString(arr); got != "[u8; 3]" {
		t.Errorf("anon const = %q", got)
	}
	// Non-ASCII text before a span counts characters, not bytes.
	f2 := sm.AddFile("u.rs", []byte("let é = 1;\nlet x = |y| y;\n"), 1, base.Edition2024)
	sp := base.Span{Lo: f2.Start + 4, Hi: f2.Start + 6}
	if got := tcx.SpanString(sp); got != "u.rs:1:5: 1:6" {
		t.Errorf("SpanString = %q", got)
	}
	// Files are named as the crate root was spelled, then remapped.
	g.Crates[1].RootFile, g.Crates[1].RootFileName = "/w/src/main.rs", "src/main.rs"
	f3 := sm.AddFile("/w/src/a/b.rs", []byte("x\n"), 1, base.Edition2024)
	if got := tcx.SourceFileName(f3); got != "src/a/b.rs" {
		t.Errorf("display path = %q", got)
	}
	g.Crates[1].RemapPathPrefix = []session.RemapPrefix{{From: "src", To: "/r1"}, {From: "src/a", To: "/r2"}, {From: "sr", To: "/bad"}}
	if got := tcx.SourceFileName(f3); got != "/r2/b.rs" {
		t.Errorf("remapped path = %q", got)
	}
	g.Crates[1].RemapPathScope = "debuginfo"
	if got := tcx.SourceFileName(f3); got != "src/a/b.rs" {
		t.Errorf("out-of-scope remap = %q", got)
	}
	// Files of another crate are named as rustc sees them through its
	// metadata: the standard library's virtual prefix maps back to rust-src.
	g.Crates[0].RemapPathPrefix = []session.RemapPrefix{{From: "/src/library", To: "/rustc/abc/library"}}
	g.Crates[0].VirtualSourceDir = "/rustc/abc/library"
	f4 := sm.AddFile("/src/library/core/x.rs", []byte("x\n"), 0, base.Edition2024)
	if got := tcx.SourceFileName(f4); got != "/src/library/core/x.rs" {
		t.Errorf("imported std path = %q", got)
	}
	g.Crates[0].VirtualSourceDir = ""
	if got := tcx.SourceFileName(f4); got != "/rustc/abc/library/core/x.rs" {
		t.Errorf("imported remapped path = %q", got)
	}
	if got := tcx.SpanString(base.Span{}); got != "no-location" {
		t.Errorf("dummy span = %q", got)
	}
}

func TestCrateViews(t *testing.T) {
	tcx := newTestCtxt("core", "alloc", "app", "other")
	core, alloc, app, other := base.CrateNum(0), base.CrateNum(1), base.CrateNum(2), base.CrateNum(3)
	all, vAlloc := ty.WholeProgram, ty.ViewOfCrate(alloc)
	// Without a provider every view sees everything.
	if !tcx.CrateSees(vAlloc, app) {
		t.Fatal("no provider: view must see every crate")
	}
	tcx = newTestCtxt("core", "alloc", "app", "other")
	set := func(cs ...base.CrateNum) *CrateSet {
		s := NewCrateSet(4)
		for _, c := range cs {
			s.Add(c)
		}
		return s
	}
	CrateVisibleSetQuery.ProvideFor(tcx, func(tcx *Ctxt, c base.CrateNum) *CrateSet {
		switch c {
		case alloc:
			return set(core, alloc)
		case app:
			return set(core, alloc, app)
		}
		return set(c)
	})
	for _, c := range []struct {
		view ty.CrateView
		c    base.CrateNum
		want bool
	}{
		{all, app, true}, {vAlloc, core, true}, {vAlloc, alloc, true}, {vAlloc, app, false},
		{ty.ViewOfCrate(app), alloc, true}, {ty.ViewOfCrate(app), other, false}, {ty.ViewOfCrate(other), other, true},
	} {
		if got := tcx.CrateSees(c.view, c.c); got != c.want {
			t.Errorf("CrateSees(%v, %d) = %v", c.view, c.c, got)
		}
	}
	d := func(c base.CrateNum, i uint32) base.DefId { return base.DefId{Krate: c, Index: base.DefIndex(i)} }
	impls := []base.DefId{d(core, 1), d(app, 2), d(alloc, 3), d(other, 4)}
	if got := tcx.visibleImpls(vAlloc, impls); !slices.Equal(got, []base.DefId{d(core, 1), d(alloc, 3)}) {
		t.Errorf("visibleImpls(alloc) = %v", got)
	}
	if got := tcx.visibleImpls(all, impls); &got[0] != &impls[0] {
		t.Error("whole-program view must not copy")
	}
	// Analysis modes take the view of the owning crate; post-analysis and
	// codegen see the whole program.
	body := d(alloc, 7)
	if ty.TypeckFor(body).View != vAlloc || ty.NonBodyAnalysisFor(body).View != vAlloc ||
		ty.PostTypeckFor(body).View != vAlloc || ty.BodyAnalysisEnv(body, ty.EmptyParamEnv).View() != vAlloc {
		t.Error("analysis modes must carry the owner's view")
	}
	if !ty.FullyMonomorphized.View().IsWholeProgram() || ty.FullyMonomorphized.Mode.Kind != ty.TypingCodegen ||
		!ty.PostAnalysisEnv(ty.EmptyParamEnv).View().IsWholeProgram() {
		t.Error("post-analysis/codegen envs must see the whole program")
	}
	if e := ty.FullyMonomorphized.WithView(vAlloc); e.View() != vAlloc || e == ty.FullyMonomorphized {
		t.Error("WithView must change the env (and its cache identity)")
	}
}
