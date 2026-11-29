package typeck

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/cache"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

const factsSrc = `
pub fn make_adder(n: u32) -> impl Fn(u32) -> u32 {
    move |x| x + n
}

pub fn takes<const N: usize>() -> usize {
    N
}

pub fn uses() -> usize {
    let f = |y: u32| y * 2;
    f(3) as usize + takes::<{ 1 + 1 }>()
}
`

// factsFixture type-checks factsSrc and returns its crate with the opaque
// of make_adder and the closures of make_adder and uses.
func factsFixture(t *testing.T) (c *testCrate, mk, opaque, adder, uses, useClosure base.DefId) {
	c = newBodyCrate(t, factsSrc)
	tcx := c.tcx
	mk, uses = c.def("make_adder"), c.def("uses")
	out := tcx.FnSig(mk).Output()
	if out.Kind() != ty.Alias || out.AliasKind() != ty.Opaque {
		t.Fatalf("make_adder returns %v, want an opaque type", out)
	}
	opaque = out.DefId()
	h, ok := tcx.Typeck(mk).HiddenType(opaque)
	if !ok || h.Ty.Kind() != ty.Closure {
		t.Fatalf("hidden type of %v: %v, %v", opaque, h.Ty, ok)
	}
	adder = h.Ty.DefId()
	for _, ft := range tcx.TypeckFacts(uses).Types {
		if tcx.IsClosureLike(ft.Def) {
			useClosure = ft.Def
		}
	}
	if !useClosure.IsValid() {
		t.Fatalf("no closure in the facts of uses: %+v", tcx.TypeckFacts(uses))
	}
	return
}

func TestTypeckFactsExtract(t *testing.T) {
	c, mk, opaque, adder, uses, useClosure := factsFixture(t)
	tcx := c.tcx
	f := tcx.TypeckFacts(mk)
	h, _ := tcx.Typeck(mk).HiddenType(opaque)
	if got, ok := f.HiddenType(opaque); !ok || got != h.Ty {
		t.Errorf("facts hidden type of %v = %v, %v; want %v", opaque, got, ok, h.Ty)
	}
	if got, ok := f.TypeOf(adder); !ok || got != tcx.TypeOf(adder) {
		t.Errorf("facts type of closure %v = %v, %v; want %v", adder, got, ok, tcx.TypeOf(adder))
	}
	if tcx.TypeckFacts(adder) != f {
		t.Errorf("facts of a closure are not its root's")
	}
	fu := tcx.TypeckFacts(uses)
	if len(fu.HiddenTypes) != 0 {
		t.Errorf("uses defines no opaque, facts have %v", fu.HiddenTypes)
	}
	var anon int
	for _, e := range fu.Types {
		switch {
		case e.Def == useClosure:
			if e.Ty != tcx.TypeOf(useClosure) {
				t.Errorf("closure %v: facts %v, type_of %v", e.Def, e.Ty, tcx.TypeOf(useClosure))
			}
		case tcx.DefKind(e.Def) == base.DefAnonConst:
			anon++
			if e.Ty != ty.Types.Usize {
				t.Errorf("anon const %v: facts type %v, want usize", e.Def, e.Ty)
			}
		default:
			t.Errorf("unexpected facts entry %v: %v", e.Def, e.Ty)
		}
	}
	if anon != 1 {
		t.Errorf("uses: %d anon const entries, want 1 (the turbofish argument)", anon)
	}
}

func TestTypeckFactsCodec(t *testing.T) {
	c, mk, _, _, uses, _ := factsFixture(t)
	tcx := c.tcx
	for _, root := range []base.DefId{mk, uses} {
		f := tcx.TypeckFacts(root)
		var w codec.Writer
		encodeTypeckFacts(tcx, &w, f)
		g, ok := decodeTypeckFacts(tcx, codec.NewReader(w.Bytes()))
		if !ok {
			t.Fatalf("%v: facts do not decode", root)
		}
		checkFactsEqual(t, f, g)
		if b := w.Bytes(); len(b) > 1 {
			if _, ok := decodeTypeckFacts(tcx, codec.NewReader(b[:len(b)-1])); ok {
				t.Errorf("%v: truncated facts decode", root)
			}
		}
	}
}

// TestTypeckFactsStore stores facts through the on-disk store, flushes,
// and reads them back through a second cache over the same store (a later
// compilation).
func TestTypeckFactsStore(t *testing.T) {
	c, mk, _, _, _, _ := factsFixture(t)
	tcx := c.tcx
	store, err := cache.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	opts := [16]byte{1}
	w := NewFactsCache(store, opts)
	f := tcx.TypeckFacts(mk)
	w.Store(tcx, mk, f, middle.DepSet{})
	w.(middle.ItemCacheFlusher).Flush()

	g, _, ok := NewFactsCache(store, opts).Lookup(tcx, mk)
	if !ok {
		t.Fatal("stored facts are not found")
	}
	checkFactsEqual(t, f, g)
	if _, _, ok := NewFactsCache(store, [16]byte{2}).Lookup(tcx, mk); ok {
		t.Error("facts found under other options")
	}
}

// TestTypeckFactsCacheHit checks that a valid cache entry is served
// without type-checking the root.
func TestTypeckFactsCacheHit(t *testing.T) {
	c0, mk0, _, _, _, _ := factsFixture(t)
	var w codec.Writer
	encodeTypeckFacts(c0.tcx, &w, c0.tcx.TypeckFacts(mk0))

	c := newBodyCrate(t, factsSrc)
	tcx := c.tcx
	mk := c.def("make_adder")
	fc := &fakeFactsCache{entries: map[base.DefId][]byte{mk: w.Bytes()}}
	middle.TypeckFactsCacheQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) middle.TypeckFactsCache { return fc })
	f := tcx.TypeckFacts(mk)
	// type_of of the opaque and of its closure read the facts.
	opaque := tcx.FnSig(mk).Output().DefId()
	hidden := tcx.TypeOf(opaque)
	if hidden.Kind() != ty.Closure || tcx.TypeOf(hidden.DefId()) != hidden {
		t.Errorf("type_of(%v) = %v, type_of of its closure %v", opaque, hidden, tcx.TypeOf(hidden.DefId()))
	}
	if _, computed := middle.TypeckRootQuery.Peek(tcx, mk); computed {
		t.Error("a cache hit type-checked the root")
	}
	if fc.hits != 1 {
		t.Errorf("%d cache hits, want 1", fc.hits)
	}
	checkFactsEqual(t, tcx.TypeckFacts(c.def("uses")), tcx.TypeckFacts(c.def("uses"))) // misses still work
	h, _ := tcx.Typeck(mk).HiddenType(opaque)
	if got, ok := f.HiddenType(opaque); !ok || got != h.Ty {
		t.Errorf("cached hidden type %v, %v; type check says %v", got, ok, h.Ty)
	}
	if fc.stores != 1 {
		t.Errorf("%d stores, want 1 (the miss of uses)", fc.stores)
	}
}

// fakeFactsCache serves encoded facts of roots and counts stores.
type fakeFactsCache struct {
	entries      map[base.DefId][]byte
	hits, stores int
}

func (fc *fakeFactsCache) Lookup(tcx *middle.Ctxt, root base.DefId) (*middle.TypeckFacts, middle.DepSet, bool) {
	b, ok := fc.entries[root]
	if !ok {
		return nil, middle.DepSet{}, false
	}
	f, ok := decodeTypeckFacts(tcx, codec.NewReader(b))
	if ok {
		fc.hits++
	}
	return f, middle.DepSet{}, ok
}

func (fc *fakeFactsCache) Store(*middle.Ctxt, base.DefId, *middle.TypeckFacts, middle.DepSet) {
	fc.stores++
}

func checkFactsEqual(t *testing.T, f, g *middle.TypeckFacts) {
	t.Helper()
	eq := func(a, b []middle.DefType) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}
	if !eq(f.HiddenTypes, g.HiddenTypes) || !eq(f.Types, g.Types) {
		t.Errorf("facts differ:\n%+v\n%+v", f, g)
	}
}
