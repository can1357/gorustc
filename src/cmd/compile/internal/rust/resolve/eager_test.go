package resolve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// sysrootAvailable reports whether the pinned toolchain's library sources
// exist (the whole-program sessions compile the sysroot from source).
func sysrootAvailable() bool {
	tc := os.Getenv("GORUSTC_TOOLCHAIN")
	if tc == "" {
		home, _ := os.UserHomeDir()
		tc = filepath.Join(home, ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu")
	}
	_, err := os.Stat(filepath.Join(tc, "lib/rustlib/src/rust/library/std/src/lib.rs"))
	return err == nil
}

const eagerTestSrc = `
#![feature(decl_macro)]
mod a {
    pub struct S(pub u8);
    pub enum E { V(u8), U }
    pub fn f() {}
    pub mod deep { pub trait Tr { fn m(&self) {} } }
}
mod b { pub use crate::a::*; }
mod c { pub use crate::b::S as Renamed; pub(crate) use super::a::E::V; }
use c::{Renamed, V};
use b::deep::Tr as _;
use std::collections::HashMap;
macro_rules! mk { ($n:ident) => { pub struct $n; } }
mk!(Made);
pub macro m2() { 1 }
#[derive(Clone, Copy, Debug)]
struct D<T, const N: usize> { x: [T; N] }
async fn af(x: impl Fn() -> u8) -> u8 { let c = async || 1; x() }
fn main() {
    fn inner() {}
    let _ = (Renamed(1), V(2), a::E::U, Made, m2!());
    let _ = HashMap::<u8, u8>::new();
    let _ = |y: u8| y + const { 1 };
    inner();
}
`

func TestEagerPhase(t *testing.T) {
	if !sysrootAvailable() {
		t.Skip("toolchain library sources not available")
	}
	tcx, r := runEagerSource(t, eagerTestSrc, "2021")

	// Import resolution: the per-namespace results of `use` leaves.
	want := map[string]string{"Renamed": "main::a::S", "V": "main::a::E::V", "HashMap": "std::collections::hash::map::HashMap"}
	found := 0
	for _, it := range r.AST.Items {
		u, ok := it.Kind.(*syntax.ItemUse)
		if !ok {
			continue
		}
		var walk func(t *syntax.UseTree, id syntax.NodeId)
		walk = func(tree *syntax.UseTree, id syntax.NodeId) {
			if tree.Kind == syntax.UseTreeNested {
				for i := range tree.Nested {
					walk(&tree.Nested[i].Tree, tree.Nested[i].ID)
				}
				return
			}
			if tree.Kind != syntax.UseTreeSimple {
				return
			}
			name := tree.Ident().Name
			w, ok := want[name]
			if !ok {
				return
			}
			res, ok := r.ImportRes(id)
			if !ok || res.TypeNS.Kind != hir.ResDef {
				t.Errorf("use %s: no type-namespace resolution (%+v)", name, res)
				return
			}
			if got := tcx.DefPathDebugStr(res.TypeNS.DefId); got != w {
				t.Errorf("use %s resolved to %s, want %s", name, got, w)
			}
			found++
		}
		walk(&u.Tree, it.ID)
	}
	if found != len(want) {
		t.Errorf("checked %d imports, want %d", found, len(want))
	}

	// Definitions: kinds created by the def collector.
	counts := map[base.DefKind]int{}
	for i := range tcx.NumDefs(r.Krate) {
		counts[tcx.DefKind(base.DefId{Krate: r.Krate, Index: base.DefIndex(i)})]++
	}
	for k, n := range map[base.DefKind]int{
		base.DefClosure:                3, // async fn body, async closure + its coroutine, plain closure
		base.DefSyntheticCoroutineBody: 1,
		base.DefOpaqueTy:               1, // async fn return
		base.DefTyParam:                2, // T and the `impl Fn` parameter
		base.DefConstParam:             1,
		base.DefInlineConst:            1,
		base.DefMacro:                  2,
	} {
		if counts[k] < n {
			t.Errorf("%d definitions of kind %v, want at least %d", counts[k], k, n)
		}
	}

	// Queries provided by resolution.
	items := tcx.HirCrateItems(r.Krate)
	if len(items.FreeItems) == 0 || len(items.BodyOwners) == 0 || len(items.NestedBodies) < 3 {
		t.Errorf("hir_crate_items looks incomplete: %d items, %d bodies, %d nested", len(items.FreeItems), len(items.BodyOwners), len(items.NestedBodies))
	}
	if !tcx.FeatureEnabled(r.Krate, "decl_macro") {
		t.Errorf("crate_features misses decl_macro")
	}
	sized, ok := tcx.LangItem(middle.LangItemSized)
	if !ok || tcx.CrateName(sized.Krate) != "core" {
		t.Errorf("lang item sized = %v, %v", sized, ok)
	}
	if ph, ok := tcx.LangItem(middle.LangItemPanicImpl); !ok || tcx.CrateName(ph.Krate) != "std" {
		t.Errorf("panic_impl should be std's #[panic_handler], got %v %v", ph, ok)
	}
	if _, ok := tcx.GetDiagnosticItem("Option"); !ok {
		t.Errorf("diagnostic item Option missing")
	}
	mainDef := r.LocalDefId(findItem(t, r.AST, "main").ID)
	if v := tcx.Visibility(mainDef); v != ty.VisRestricted(middle.CrateRoot(r.Krate)) {
		t.Errorf("visibility of main = %+v", v)
	}
	if len(tcx.Attrs(middle.CrateRoot(r.Krate))) == 0 {
		t.Errorf("crate attrs missing")
	}
}

func findItem(t *testing.T, c *syntax.Crate, name string) *syntax.Item {
	for _, it := range c.Items {
		if id, ok := syntax.ItemIdent(it.Kind); ok && id.Name == name {
			return it
		}
	}
	t.Fatalf("no item %s", name)
	return nil
}

// defByPath finds the definition at a `crate::a::b` path through the
// modules' own (non-import) declarations, type namespace except the last
// segment, which may be in any namespace.
func defByPath(t *testing.T, tcx *middle.Ctxt, path string) base.DefId {
	t.Helper()
	segs := strings.Split(path, "::")
	for _, c := range tcx.Crates() {
		if tcx.CrateName(c) != segs[0] {
			continue
		}
		cur := middle.CrateRoot(c)
		for _, s := range segs[1:] {
			found := false
			for _, c := range tcx.SourceStore(cur.Krate).ModuleChildren(cur) {
				if c.Ident.Name == s && len(c.Reexport) == 0 {
					if def, ok := c.Res.OptDefId(); ok {
						cur, found = def, true
						break
					}
				}
			}
			if !found {
				t.Fatalf("%s: no %s", path, s)
			}
		}
		return cur
	}
	t.Fatalf("%s: no crate", path)
	return base.NoDef
}

func TestVisibleParentAndTrimmedPaths(t *testing.T) {
	if !sysrootAvailable() {
		t.Skip("toolchain library sources not available")
	}
	tcx, r := runEagerSource(t, "use std::collections::*;\nstruct Local;\nfn main() { let _ = HashMap::<u8, u8>::new(); }\n", "2021")
	local := r.Krate
	std := defByPath(t, tcx, "std")
	for _, tc := range []struct{ def, parent, name string }{
		{"core::ops", "std", "ops"},
		{"core::ops::range::Range", "core::ops", "Range"},
		{"core::option::Option", "core::option", "Option"},
		{"alloc::vec::Vec", "alloc::vec", "Vec"},
		{"alloc::vec", "std", "vec"},
		{"std::collections::hash::map::HashMap", "std::collections", "HashMap"},
	} {
		def := defByPath(t, tcx, tc.def)
		want := std
		if tc.parent != "std" {
			want = defByPath(t, tcx, tc.parent)
		}
		got, ok := tcx.VisibleParent(local, def)
		if !ok || got.Parent != want || got.Name != tc.name {
			t.Errorf("visible parent of %s = %v %+v, want %s %q", tc.def, ok, got, tc.parent, tc.name)
		}
	}
	trimmed := func(path string) (string, bool) { return tcx.TrimmedDefPath(local, defByPath(t, tcx, path)) }
	if n, ok := trimmed("core::option::Option"); !ok || n != "Option" {
		t.Errorf("Option trimmed = %q %v", n, ok)
	}
	if n, ok := trimmed("main::Local"); !ok || n != "Local" {
		t.Errorf("Local trimmed = %q %v", n, ok)
	}
	// HashMap is used through the root's glob import: not trimmed.
	if n, ok := trimmed("std::collections::hash::map::HashMap"); ok {
		t.Errorf("HashMap trimmed to %q despite the glob use", n)
	}
}

// TestBodyOwners checks hir_crate_items body owners against rustc's HIR:
// const-parameter const arguments are no anon consts, discriminants
// always are, body-less intrinsics get a body.
func TestBodyOwners(t *testing.T) {
	if !sysrootAvailable() {
		t.Skip("toolchain library sources not available")
	}
	tcx, r := runEagerSource(t, `#![feature(intrinsics)]
#[rustc_intrinsic]
unsafe fn my_intrinsic(x: u8) -> u8;
struct A<const N: usize>([u8; N], [u8; { N }]);
fn f<const N: usize>() -> [u8; N] { [0; N] }
fn g<const N: usize>() -> A<N> { loop {} }
const M: usize = 2;
fn h() -> [u8; M] { [0; M] }
enum E { X = 3 }
fn main() {}
`, "2021")
	items := tcx.HirCrateItems(r.Krate)
	kinds := map[base.DefKind]int{}
	for _, d := range items.BodyOwners {
		kinds[tcx.DefKind(d)]++
	}
	// Anon consts: `M` twice (a const item path is not a const param),
	// `3`. Fns: my_intrinsic, f, g, h, main.
	if kinds[base.DefAnonConst] != 3 || kinds[base.DefFn] != 5 || kinds[base.DefConst] != 1 {
		t.Errorf("body owners by kind: %v", kinds)
	}
}

// TestSyntheticConstBodyOwners checks that anon consts lowering creates
// for value type arguments and legacy const generic arguments are body
// owners, in HIR order.
func TestSyntheticConstBodyOwners(t *testing.T) {
	if !sysrootAvailable() {
		t.Skip("toolchain library sources not available")
	}
	tcx, r := runEagerSource(t, `struct S<const N: usize>;
const B: usize = 3;
fn f(_x: S<B>) -> S<{ B + 1 }> { S }
fn main() {}
`, "2021")
	var kinds []base.DefKind
	for _, d := range tcx.HirCrateItems(r.Krate).BodyOwners {
		kinds = append(kinds, tcx.DefKind(d))
	}
	want := []base.DefKind{base.DefConst, base.DefFn, base.DefAnonConst, base.DefAnonConst, base.DefFn}
	if len(kinds) != len(want) {
		t.Fatalf("body owners %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("body owners %v, want %v", kinds, want)
		}
	}
	for _, c := range tcx.Crates() {
		if tcx.CrateName(c) == "core" {
			t0 := time.Now()
			n := len(tcx.HirCrateItems(c).BodyOwners)
			t.Logf("core: %d body owners in %v", n, time.Since(t0))
		}
	}
}
