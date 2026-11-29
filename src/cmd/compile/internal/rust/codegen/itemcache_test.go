package codegen

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// fakeItemCache records the entries codegen stores, by symbol.
type fakeItemCache struct {
	mu      sync.Mutex
	entries map[string]*middle.CachedItem
}

func (c *fakeItemCache) Lookup(*middle.Ctxt, mir.MonoItem) (*middle.CachedItem, bool) {
	return nil, false
}

func (c *fakeItemCache) Store(tcx *middle.Ctxt, it mir.MonoItem, e *middle.CachedItem) {
	c.mu.Lock()
	c.entries[tcx.MonoItemSymbolName(it)] = e
	c.mu.Unlock()
}

// TestItemCacheRoundTrip: a build with empty entries stores every item's
// code (with its anon data, static data and TLS accessor helpers); a
// second build importing all of them compiles nothing and runs the same.
func TestItemCacheRoundTrip(t *testing.T) {
	w := newWorld(t)
	u64 := ty.Types.U64
	printf := w.printfDecl()
	init := mir.NewAllocation(8, 8, true, ty.Immut)
	putU64(init.Bytes, 40)
	tls := w.static("TLS_N", u64, true, init)
	w.setAttrs(tls, &middle.CodegenFnAttrs{Flags: middle.AttrThreadLocal})
	nameAlloc := mir.NewAllocation(8, 8, true, ty.Immut)
	nameAlloc.Provenance.InsertPtr(0, mir.ProvenanceOf(w.memAlloc([]byte("cached\x00"), 1)))
	name := w.static("NAME", ty.NewImmPtr(ty.Types.U8), false, nameAlloc)

	main := w.cMain()
	b := w.body(ty.Types.I32)
	bb := b.bb()
	p, n, s := b.tmp(ty.NewMutPtr(u64)), b.tmp(u64), b.tmp(ty.NewImmPtr(ty.Types.U8))
	np := b.tmp(ty.NewImmPtr(ty.NewImmPtr(ty.Types.U8)))
	b.assign(bb, pl(p), &mir.ThreadLocalRef{Def: tls})
	b.assign(bb, pl(p, deref), binop(mir.BinAdd, cp(p, deref), ci(u64, 2)))
	b.assign(bb, pl(n), use_(cp(p, deref)))
	b.assign(bb, pl(np), use_(stPtr(w, name, ty.NewImmPtr(ty.Types.U8), false)))
	b.assign(bb, pl(s), use_(cp(np, deref)))
	pr := b.printer(printf, bb)
	pr.printf("%s %llu\n", cp(s), cp(n))
	b.assign(pr.cur, pl(0), use_(ci(ty.Types.I32, 0)))
	b.ret(pr.cur)
	w.define(main, b.finish(main))

	cache := &fakeItemCache{entries: map[string]*middle.CachedItem{}}
	middle.ItemCacheQuery.ProvideFor(w.tcx, func(*middle.Ctxt, struct{}) middle.ItemCache { return cache })
	w.cacheEntry = func(mir.MonoItem) *middle.CachedItem { return &middle.CachedItem{} }
	w.expect("cached 42\n", 0)
	if len(cache.entries) == 0 {
		t.Fatal("no entries stored")
	}
	for sym, e := range cache.entries {
		if len(e.Code) == 0 {
			t.Errorf("%s: stored without code", sym)
		}
	}

	w.cacheEntry = func(it mir.MonoItem) *middle.CachedItem {
		e := cache.entries[w.tcx.MonoItemSymbolName(it)]
		if e == nil {
			t.Fatalf("%v: no stored entry", it)
		}
		return e
	}
	exe, res := w.build(Options{})
	if res.Functions != 0 {
		t.Errorf("hits compiled %d functions", res.Functions)
	}
	out, err := exec.Command(exe).Output()
	if err != nil || string(out) != "cached 42\n" {
		t.Fatalf("from cache: got %q, %v", out, err)
	}
}

// TestUnitsOutput: Options.Units returns the items as in-memory units and
// writes no object when the program has no module assembly.
func TestUnitsOutput(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	main := w.cMain()
	b := w.body(ty.Types.I32)
	p := b.printer(printf, b.bb())
	p.printf("units\n")
	b.assign(p.cur, pl(0), use_(ci(ty.Types.I32, 0)))
	b.ret(p.cur)
	w.define(main, b.finish(main))
	items := append([]mir.MonoItem(nil), w.items...)
	cgu := mir.NewCodegenUnit("cgu0")
	for _, it := range items {
		cgu.Add(it, mir.MonoItemData{Linkage: mir.LinkageExternal, Visibility: mir.VisibilityDefault})
	}
	parts := &middle.MonoItemPartitions{AllMonoItems: items, CodegenUnits: []*mir.CodegenUnit{cgu}}
	res, err := CodegenPartitions(w.tcx, parts, Options{Units: true, Object: t.TempDir() + "/x.o"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Objects) != 0 {
		t.Errorf("objects written: %v", res.Objects)
	}
	found := false
	for _, u := range res.Units {
		found = found || u.Name == "main"
	}
	if !found {
		t.Errorf("no unit for main among %d units", len(res.Units))
	}
}

// TestPartialPartitionDeps: a partition holding only some items (the
// incremental re-collection) compiles with references to the others as
// imports, and reports one dependency set per item.
func TestPartialPartitionDeps(t *testing.T) {
	w := newWorld(t)
	u64 := ty.Types.U64
	callee := w.fnDecl("callee", ty.AbiRust, u64)
	{
		b := w.body(u64)
		bb := b.bb()
		b.assign(bb, pl(0), use_(ci(u64, 7)))
		b.ret(bb)
		w.define(callee, b.finish(callee))
	}
	caller := w.fnDecl("caller", ty.AbiC, u64)
	{
		b := w.body(u64)
		bb0, bb1 := b.bb(), b.bb()
		b.call(bb0, w.fnOp(callee), pl(0), bb1)
		b.ret(bb1)
		w.define(caller, b.finish(caller))
	}
	w.tcx.EnableDeps()
	var only []mir.MonoItem
	for _, it := range w.items {
		if w.tcx.MonoItemSymbolName(it) == "caller" {
			only = append(only, it)
		}
	}
	cgu := mir.NewCodegenUnit("cgu0")
	cgu.Add(only[0], mir.MonoItemData{Linkage: mir.LinkageExternal, Visibility: mir.VisibilityHidden})
	parts := &middle.MonoItemPartitions{AllMonoItems: only, CodegenUnits: []*mir.CodegenUnit{cgu}}
	res, err := CodegenPartitions(w.tcx, parts, Options{Units: true, Object: t.TempDir() + "/x.o"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.ItemDeps) != 1 || len(res.Units) != 1 || res.Units[0].Name != "caller" {
		t.Fatalf("got %d deps, units %v", len(res.ItemDeps), res.Units)
	}
}

// TestImageExclusions: in a library image an item failing with an
// internal error (here: no MIR) is excluded with its users, a forced
// exclusion too, and the rest is compiled and exported.
func TestImageExclusions(t *testing.T) {
	w := newWorld(t)
	u64 := ty.Types.U64
	retConst := func(name string, v int64) base.DefId {
		d := w.fnDecl(name, ty.AbiRust, u64)
		b := w.body(u64)
		bb := b.bb()
		b.assign(bb, pl(0), use_(ci(u64, v)))
		b.ret(bb)
		w.define(d, b.finish(d))
		return d
	}
	ok := retConst("img_ok", 1)
	forced := retConst("img_forced", 2)
	bad := w.fnDecl("img_bad", ty.AbiRust, u64) // no body: an internal error
	user := w.fnDecl("img_user", ty.AbiRust, u64)
	{
		b := w.body(u64)
		bb0, bb1 := b.bb(), b.bb()
		b.call(bb0, w.fnOp(bad), pl(0), bb1)
		b.ret(bb1)
		w.define(user, b.finish(user))
	}
	item := func(d base.DefId) mir.MonoItem { return mir.MonoFnItem(ty.Instance{Def: ty.Item(d)}) }
	items := []mir.MonoItem{item(ok), item(forced), item(bad), item(user)}
	cgu := mir.NewCodegenUnit("cgu0")
	var syms []string
	for _, it := range items {
		cgu.Add(it, mir.MonoItemData{Linkage: mir.LinkageExternal, Visibility: mir.VisibilityDefault})
		syms = append(syms, w.tcx.MonoItemSymbolName(it))
	}
	slices.Sort(syms)
	parts := &middle.MonoItemPartitions{AllMonoItems: items, CodegenUnits: []*mir.CodegenUnit{cgu}, ExportedSymbols: syms,
		ImageUsers: map[mir.MonoItem][]mir.MonoItem{item(bad): {item(user)}}}
	middle.CollectLibraryImageQuery.ProvideFor(w.tcx, func(*middle.Ctxt, middle.LibraryImageKey) *middle.MonoItemPartitions { return parts })
	res, err := CodegenImage(w.tcx, nil, Options{Object: t.TempDir() + "/img.o",
		ImageExclude: func(s string) bool { return s == "img_forced" }})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.ExportedSymbols, []string{"img_ok"}) {
		t.Errorf("exported %v, want [img_ok]", res.ExportedSymbols)
	}
	got := map[string]string{}
	for _, e := range res.ImageExcluded {
		got[e.Symbol] = fmt.Sprintf("%s %v %s", e.Stage, e.Internal, strings.SplitN(e.Reason, "\n", 2)[0])
	}
	for sym, want := range map[string]string{
		"img_bad":    "codegen true internal compiler error",
		"img_user":   "codegen false uses ",
		"img_forced": "forced false excluded by",
	} {
		if !strings.HasPrefix(got[sym], want) {
			t.Errorf("%s: got %q, want prefix %q", sym, got[sym], want)
		}
	}
}
