package resolve

import (
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
)

// A no_core dependency that conflicts with the root: it defines the same
// lang item and #[no_mangle] symbol.
const loadedDepSrc = `#![feature(no_core, lang_items)]
#![no_core]
#[lang = "pointee_sized"] pub trait PointeeSized {}
#[lang = "meta_sized"] pub trait MetaSized: PointeeSized {}
#[lang = "sized"] pub trait Sized: MetaSized {}
#[no_mangle] pub extern "C" fn conflicting() {}
`

const loadedRootSrc = `#![feature(no_core, lang_items)]
#![no_core]
#![no_main]
%s
#[lang = "pointee_sized"] pub trait PointeeSized {}
#[lang = "meta_sized"] pub trait MetaSized: PointeeSized {}
#[lang = "sized"] pub trait Sized: MetaSized {}
#[no_mangle] pub extern "C" fn conflicting() {}
`

// TestLoadedCrates checks design §5.1.1: an unreferenced --extern crate
// is not loaded (and is empty for the queries), while `extern crate x as
// _;` loads it; a no_core root loads no sysroot crate.
func TestLoadedCrates(t *testing.T) {
	if !sysrootAvailable() {
		t.Skip("toolchain library sources not available")
	}
	dir := t.TempDir()
	dep := writeFile(t, dir, "dep.rs", loadedDepSrc)
	if code := driver.Main([]string{"--target", "x86_64-unknown-linux-gnu", "--crate-type", "lib", "--crate-name", "dep",
		"--edition", "2021", "-o", filepath.Join(dir, "libdep.rlib"), dep}); code != 0 {
		t.Fatalf("gorustc lib dep: exit %d", code)
	}
	for _, tc := range []struct {
		name, decl string
		loaded     bool
	}{
		{"unreferenced", "", false},
		{"extern_crate_underscore", "extern crate dep as _;", true},
		{"path", "pub use dep::conflicting as c;", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub := t.TempDir()
			f := writeFile(t, sub, "main.rs", strings.Replace(loadedRootSrc, "%s", tc.decl, 1))
			sess := newSession(t, sub, "--edition=2021", "--crate-type", "bin", "--crate-name", "main",
				"--extern", "dep="+filepath.Join(dir, "libdep.rlib"), f)
			tcx := middle.New(sess)
			st, err := RunEager(tcx)
			if err != nil {
				t.Fatalf("eager phase: %v", err)
			}
			var depNum = -1
			for _, c := range sess.Graph.Crates {
				if c.Name == "dep" {
					depNum = int(c.Num)
				}
				if c.IsSysroot && tcx.CrateLoaded(c.Num) {
					t.Errorf("sysroot crate %s loaded by a no_core root", c.Name)
				}
			}
			if depNum < 0 {
				t.Fatal("dep not in the graph")
			}
			dn := sess.Graph.Crates[depNum].Num
			if got := tcx.CrateLoaded(dn); got != tc.loaded {
				t.Fatalf("CrateLoaded(dep) = %v, want %v", got, tc.loaded)
			}
			if st.Loaded != map[bool]int{false: 1, true: 2}[tc.loaded] {
				t.Errorf("%d crates loaded", st.Loaded)
			}
			before := sess.Diag.ErrorCount()
			tcx.LangItems()
			dup := sess.Diag.ErrorCount() - before
			if tc.loaded && dup == 0 {
				t.Errorf("duplicate lang items of a loaded dependency not reported")
			}
			if !tc.loaded {
				if dup != 0 {
					t.Errorf("unloaded dependency's lang items collected (%d errors)", dup)
				}
				if items := tcx.HirCrateItems(dn); len(items.FreeItems) != 0 {
					t.Errorf("unloaded crate has %d items", len(items.FreeItems))
				}
				if len(tcx.Attrs(middle.CrateRoot(dn))) != 0 {
					t.Errorf("unloaded crate has root attributes")
				}
			}
		})
	}
}

// TestCrateVisibleSet checks design §5.1.2 on a three-crate graph plus
// the sysroot: a crate sees the closure of what it loaded (std facade
// included), not its dependents nor unreferenced externs.
func TestCrateVisibleSet(t *testing.T) {
	if !sysrootAvailable() {
		t.Skip("toolchain library sources not available")
	}
	dir := t.TempDir()
	lib := func(name, src string, extra ...string) {
		f := writeFile(t, dir, name+".rs", src)
		args := append([]string{"--target", "x86_64-unknown-linux-gnu", "--crate-type", "lib", "--crate-name", name,
			"--edition", "2021", "-L", dir, "-o", filepath.Join(dir, "lib"+name+".rlib"), f}, extra...)
		if code := driver.Main(args); code != 0 {
			t.Fatalf("gorustc lib %s: exit %d", name, code)
		}
	}
	lib("a", "pub fn a() -> Vec<u8> { Vec::new() }\n")
	lib("b", "pub fn b() -> usize { a::a().len() }\n", "--extern", "a="+filepath.Join(dir, "liba.rlib"))
	lib("unused", "pub fn u() {}\n")
	f := writeFile(t, dir, "main.rs", "fn main() { let _ = b::b(); }\n")
	sess := newSession(t, dir, "--edition=2021", "--crate-type", "bin", "--crate-name", "main", "-L", dir,
		"--extern", "b="+filepath.Join(dir, "libb.rlib"), "--extern", "unused="+filepath.Join(dir, "libunused.rlib"), f)
	tcx := middle.New(sess)
	if _, err := RunEager(tcx); err != nil {
		t.Fatalf("eager phase: %v", err)
	}
	num := map[string]base.CrateNum{}
	for _, c := range sess.Graph.Crates {
		num[c.Name] = c.Num
	}
	sees := func(view, c string) bool { return tcx.CrateVisibleSet(num[view]).Has(num[c]) }
	for _, tc := range []struct {
		view, c string
		want    bool
	}{
		{"main", "main", true}, {"main", "b", true}, {"main", "a", true},
		{"main", "std", true}, {"main", "core", true}, {"main", "alloc", true}, {"main", "compiler_builtins", true},
		{"main", "unused", false}, {"main", "proc_macro", false}, {"main", "test", false},
		{"b", "a", true}, {"b", "alloc", true}, {"b", "main", false},
		{"a", "b", false}, {"a", "core", true},
		{"core", "core", true}, {"core", "alloc", false}, {"alloc", "core", true}, {"alloc", "std", false},
	} {
		if got := sees(tc.view, tc.c); got != tc.want {
			t.Errorf("%s sees %s = %v, want %v", tc.view, tc.c, got, tc.want)
		}
	}
	if tcx.CrateLoaded(num["unused"]) {
		t.Errorf("unreferenced extern loaded")
	}
}
