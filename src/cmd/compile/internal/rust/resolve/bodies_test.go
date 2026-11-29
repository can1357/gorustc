package resolve

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
)

const lazySrc = `
macro_rules! mk_item { ($n:ident) => { struct $n; impl $n { fn get(&self) -> u8 { 3 } } } }
macro_rules! twice { ($e:expr) => { $e + $e } }
macro_rules! via_mk { () => { mk_item!(Q); } }
use mk_item as alias_mk;

mod m {
    pub fn helper(x: u32) -> u32 {
        let c = |y: u32| y * 2;
        fn inner() -> [u8; 2] { [0; 2] }
        c(x) + inner().len() as u32
    }
    pub const K: usize = { let a = [1u8; 4]; a.len() };
    pub static S: [u8; 3] = [1, 2, 3];
}

trait T {
    fn req(&self) -> u32;
    fn prov(&self) -> u32 { let f = || self.req(); f() + 1 }
    const C: u32 = { 7 };
}

struct A;
impl T for A {
    fn req(&self) -> u32 { twice!(2) }
}

fn uses_items() -> u8 {
    mk_item!(P);
    P.get()
}

fn uses_nested_macro() -> u8 {
    via_mk!();
    Q.get()
}

fn uses_alias() -> u8 {
    alias_mk!(R);
    R.get()
}

fn with_use() -> u32 {
    use m::helper as h;
    h(1)
}

fn with_impl() -> u32 {
    struct L;
    impl L { fn v() -> u32 { 5 } }
    L::v()
}

async fn asy(x: u32) -> u32 { let c = async { x }; c.await }

fn main() {
    let a = A;
    let v = [0u32; m::K];
    let s: u32 = v.iter().map(|x| x + 1).sum();
    let _ = (a.prov(), s, uses_items(), uses_nested_macro(), uses_alias(), with_use(), with_impl(), m::S[0], asy(1));
}
`

// lazyEagerSource is runEagerSource with `-Z gorustc-lazy-bodies` when
// lazy is set.
func lazyEagerSource(t testing.TB, src string, lazy bool) (*middle.Ctxt, *Resolver) {
	t.Helper()
	dir := t.TempDir()
	f := writeFile(t, dir, "main.rs", src)
	args := []string{"--edition=2021", "--crate-type", "bin", f}
	if lazy {
		args = append([]string{"-Z", "gorustc-lazy-bodies"}, args...)
	}
	sess := newSession(t, dir, args...)
	tcx := middle.New(sess)
	if _, err := RunEager(tcx); err != nil {
		t.Fatalf("eager phase: %v", err)
	}
	return tcx, ForCrate(tcx, sess.Graph.Root)
}

// defPaths returns the def paths of every definition of crate c, sorted.
func defPaths(tcx *middle.Ctxt, c base.CrateNum) []string {
	n := tcx.NumDefs(c)
	out := make([]string, 0, n)
	for i := range n {
		def := base.DefId{Krate: c, Index: base.DefIndex(i)}
		out = append(out, fmt.Sprintf("%s %v", defPathStr(tcx, def), tcx.DefKind(def)))
	}
	slices.Sort(out)
	return out
}

// itemsPaths renders hir_crate_items as def paths in list order.
func itemsPaths(tcx *middle.Ctxt, it *middle.ModuleItems) string {
	var b strings.Builder
	for _, l := range []struct {
		name string
		defs []base.DefId
	}{{"submodules", it.Submodules}, {"free", it.FreeItems}, {"trait", it.TraitItems}, {"impl", it.ImplItems},
		{"foreign", it.ForeignItems}, {"opaques", it.Opaques}, {"bodies", it.BodyOwners}, {"nested", it.NestedBodies}} {
		fmt.Fprintf(&b, "%s:\n", l.name)
		for _, d := range l.defs {
			fmt.Fprintf(&b, "  %s\n", defPathStr(tcx, d))
		}
	}
	return b.String()
}

func TestLazyEqualsEager(t *testing.T) {
	etcx, er := lazyEagerSource(t, lazySrc, false)
	ltcx, lr := lazyEagerSource(t, lazySrc, true)
	if len(lr.units) == 0 {
		t.Fatalf("no lazy body units with -Z gorustc-lazy-bodies")
	}
	eager := 0
	for _, u := range lr.units {
		if u.eager {
			eager++
		}
	}
	// uses_items, uses_nested_macro, uses_alias invoke item-capable macros.
	if eager != 3 {
		var names []string
		for _, u := range lr.units {
			if u.eager {
				names = append(names, defPathStr(ltcx, u.Owner))
			}
		}
		t.Errorf("%d bodies forced eagerly (%v), want 3", eager, names)
	}
	lr.ForceAllBodies(ltcx)
	if e, l := defPaths(etcx, er.Krate), defPaths(ltcx, lr.Krate); !slices.Equal(e, l) {
		t.Errorf("root defs differ:\neager: %v\nlazy:  %v", e, l)
	}
	if e, l := er.ExpandedText(), lr.ExpandedText(); e != l {
		t.Errorf("expanded text differs:\neager:\n%s\nlazy:\n%s", e, l)
	}
	e := itemsPaths(etcx, etcx.HirCrateItems(er.Krate))
	l := itemsPaths(ltcx, ltcx.HirCrateItemsForced(lr.Krate))
	if e != l {
		t.Errorf("hir_crate_items differ:\neager:\n%s\nlazy forced:\n%s", e, l)
	}
	// The sysroot's crates are skeleton-parsed too: forcing every body
	// recreates exactly the definitions of the full parse.
	for _, name := range []string{"core", "alloc", "std"} {
		c, found := base.CrateNum(0), false
		for _, cr := range etcx.Sess().Graph.Crates {
			if cr.Name == name && cr.IsSysroot {
				c, found = cr.Num, true
			}
		}
		if !found {
			t.Fatalf("no sysroot crate %s", name)
		}
		ForCrate(ltcx, c).ForceAllBodies(ltcx)
		if e, l := defPaths(etcx, c), defPaths(ltcx, c); !slices.Equal(e, l) {
			t.Errorf("%s: %d defs eager, %d lazy (forced)", name, len(e), len(l))
		}
	}
}

func TestForceAllBodiesDeterministic(t *testing.T) {
	var prev []string
	for range 2 {
		tcx, r := lazyEagerSource(t, lazySrc, true)
		r.ForceAllBodies(tcx)
		var cur []string
		for i := range tcx.NumDefs(r.Krate) {
			cur = append(cur, defPathStr(tcx, base.DefId{Krate: r.Krate, Index: base.DefIndex(i)}))
		}
		if prev != nil && !slices.Equal(prev, cur) {
			t.Fatalf("DefIndex order differs between runs")
		}
		prev = cur
	}
}

// defPathStr renders def's path without queries.
func defPathStr(tcx *middle.Ctxt, def base.DefId) string {
	return tcx.DefPath(def).StringNoCrateVerbose()
}
