package typeck

// Self-tests of the test front end (run with -run Harness).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

const harnessItemsSrc = `
pub mod m {
    pub fn helper(x: u32) -> u32 {
        x
    }
    pub struct Inner;
}

use m::helper;
use m::Inner as Renamed;

pub struct S<T> {
    pub a: T,
    pub b: u8,
}

pub struct Unit;
pub struct Tup(pub i32, pub bool);

pub enum E {
    A,
    B(u32),
    C { x: i8 },
}

pub trait Tr {
    type Assoc;
    fn f(&self) -> u32;
    fn g() -> u32 {
        7
    }
}

impl<T> S<T> {
    pub fn new(a: T) -> S<T> {
        S { a, b: 0 }
    }
}

impl Tr for Unit {
    type Assoc = u8;
    fn f(&self) -> u32 {
        helper(1)
    }
}

pub const N: usize = 3;
pub static G: u32 = 5;

pub fn main() {
    let s = S::new(1i32);
    let e = E::B(2);
    let t = Tup(1, true);
    let r = Renamed;
    let u = Unit;
    let n = u.f() + Unit::g() + <Unit as Tr>::g();
    let arr = [0u8; N];
    let c = |x: u32| x + 1;
    match e {
        E::A => {}
        E::B(_) | E::C { x: _, .. } if true => {}
        _ => {}
    }
}
`

func TestHarnessItems(t *testing.T) {
	c := newBodyCrate(t, harnessItemsSrc)
	tcx := c.tcx
	want := map[string]base.DefKind{
		"m":                   base.DefMod,
		"m::helper":           base.DefFn,
		"m::Inner":            base.DefStruct,
		"S":                   base.DefStruct,
		"Unit":                base.DefStruct,
		"Tup":                 base.DefStruct,
		"E":                   base.DefEnum,
		"E::A":                base.DefVariant,
		"E::C":                base.DefVariant,
		"Tr":                  base.DefTrait,
		"Tr::Assoc":           base.DefAssocTy,
		"Tr::f":               base.DefAssocFn,
		"Tr::g":               base.DefAssocFn,
		"S<T>::new":           base.DefAssocFn,
		"<Unit as Tr>::Assoc": base.DefAssocTy,
		"<Unit as Tr>::f":     base.DefAssocFn,
		"N":                   base.DefConst,
		"G":                   base.DefStatic,
		"main":                base.DefFn,
		"Option::Some":        base.DefVariant,
	}
	for path, k := range want {
		if got := tcx.DefKind(c.def(path)); got != k {
			t.Errorf("%s: kind %v, want %v", path, got, k)
		}
	}

	// Every owner lowers.
	for _, o := range tcx.HirCrateItems(c.cnum).Owners() {
		if tcx.HirOwnerNodes(o) == nil {
			t.Fatalf("no HIR for %s", c.describeDef(o))
		}
	}

	// Lang items.
	sized, ok := tcx.LangItem(middle.LangItemSized)
	if !ok || tcx.DefData(sized).Name() != "Sized" {
		t.Errorf("Sized lang item: %v %v", sized, ok)
	}
	some, ok := tcx.LangItem(middle.LangItemOptionSome)
	if !ok || some != c.def("Option::Some") {
		t.Errorf("Some lang item: %v", some)
	}

	// Collect queries.
	sDef := c.def("S")
	if g := tcx.GenericsOf(sDef); g.Count() != 1 {
		t.Errorf("generics_of(S) has %d params", g.Count())
	}
	if got := ty.Print(tcx, tcx.TypeOf(c.def("N"))); got != "usize" {
		t.Errorf("type_of(N) = %s", got)
	}
	if got := ty.PrintFnSig(tcx, tcx.FnSig(c.def("m::helper"))); got != "fn(u32) -> u32" {
		t.Errorf("fn_sig(helper) = %s", got)
	}
	newSig := ty.PrintFnSig(tcx, tcx.FnSig(c.def("S<T>::new")))
	if newSig != "fn(T) -> S<T>" {
		t.Errorf("fn_sig(S::new) = %s", newSig)
	}
	_ = tcx.PredicatesOf(c.def("S<T>::new"))
	items := tcx.AssociatedItems(c.def("Tr"))
	if n := len(items.InDefinitionOrder()); n != 3 {
		t.Errorf("associated_items(Tr) has %d items", n)
	}
	impls := tcx.TraitImplsOf(c.def("Tr"))
	if n := len(impls.BlanketImpls) + len(impls.NonBlanket); n != 1 {
		t.Errorf("trait_impls_of(Tr): %d impls", n)
	}

	// Trait selection.
	copyDef, _ := tcx.LangItem(middle.LangItemCopy)
	env := ty.TypingEnv{Mode: ty.PostAnalysis, ParamEnv: ty.EmptyParamEnv}
	if r := tcx.TypeImplementsTrait(env, copyDef, ty.TypeArg(ty.Types.I32)); !r.MustApply() {
		t.Errorf("i32: Copy evaluated to %v", r)
	}
	unitTy := tcx.TypeOf(c.def("Unit"))
	if r := tcx.TypeImplementsTrait(env, copyDef, ty.TypeArg(unitTy)); r.MayApply() {
		t.Errorf("Unit: Copy evaluated to %v", r)
	}

	// Bodies.
	var names []string
	for _, d := range c.bodyOwners() {
		if c.inBody(d) {
			names = append(names, c.describeDef(d))
		}
		body := tcx.HirBodyOwnedBy(d)
		if body == nil || body.Value == nil {
			t.Errorf("no body for %s", c.describeDef(d))
		}
	}
	got := strings.Join(names, " ")
	const wantBodies = "m::helper Tr::g S<T>::new <Unit as Tr>::f N G main"
	if !strings.HasPrefix(got, wantBodies) {
		t.Errorf("body owners: %s\nwant prefix: %s", got, wantBodies)
	}
	main := tcx.HirBodyOwnedBy(c.def("main"))
	if blk, ok := main.Value.Kind.(*hir.ExprBlock); !ok || len(blk.Block.Stmts) != 8 {
		t.Errorf("main body: %s", hir.PrintExpr(main.Value))
	}
}

// A handwritten -Zunpretty=hir,typed sample covering casts, qualified
// paths in expressions and types, closures, nested items and impl blocks.
const harnessHirTypedSample = `// ---- end of prelude ----
mod m {
    fn f<T>(x: T) -> <T as Tr>::A where T: Tr ({
        let a = ((x as T) as T);
        ((<T as Tr>::make as fn(T) -> <T as Tr>::A {<T as Tr>::make})((a as T))
            as <T as Tr>::A)
    } as <T as Tr>::A)
}

const C: [u8; (2 as usize)] = ([(1 as u8), (2 as u8)] as [u8; 2]);

struct S(i32);

impl<T: Tr> Tr for Wrap<T> {
    fn g(&self) -> u64 ({ (((self as &Wrap<T>).0 as i32) as u64 as u64) } as u64)
}

fn h()
    ->
        i32 ({
    let c = (|v: i32| ((v as i32) + (1 as i32) as i32) as {closure@t.rs:9:13: 9:22});
    fn inner() -> u8 ({ (7 as u8) } as u8)
    ((c as {closure@t.rs:9:13: 9:22})(("a)" as &'static str), (t::S as fn(i32) -> t::S {t::S})) as i32)
} as i32)
`

func TestHarnessHirTypedParser(t *testing.T) {
	m, err := parseHirTyped(harnessHirTypedSample)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"m::f":               {"T", "T", "fn(T) -> <T as Tr>::A {<T as Tr>::make}", "T", "<T as Tr>::A", "<T as Tr>::A"},
		"C":                  {"usize", "u8", "u8", "[u8; 2]"},
		"S":                  {},
		"<Wrap<T> as Tr>::g": {"&Wrap<T>", "i32", "u64", "u64"},
		"h": {"i32", "i32", "i32", "{closure}", "u8", "u8", "{closure}", "&str",
			"fn(i32) -> S {S}", "i32", "i32"},
	}
	if len(m) != len(want) {
		t.Errorf("items: got %d, want %d: %v", len(m), len(want), m)
	}
	for k, w := range want {
		got := m[k]
		var tys []string
		for _, a := range got {
			tys = append(tys, a.Ty)
		}
		if strings.Join(tys, " | ") != strings.Join(w, " | ") {
			t.Errorf("%s:\n got %q\nwant %q", k, tys, w)
		}
	}
	if e := m["m::f"][1].Expr; e != "(x as T)" {
		t.Errorf("m::f #1 expr = %q", e)
	}
	if e := m["h"][7].Expr; e != `"a)"` {
		t.Errorf("h #7 expr = %q", e)
	}
}

// TestHarnessPrintOrder checks, without type checking, that our HIR printed
// in rustc_hir_pretty's order has the expressions of rustc's: the same
// number per item and the same literals.
func TestHarnessPrintOrder(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("testdata", "bodies", "*.hir_typed"))
	if len(files) == 0 {
		t.Fatal("no .hir_typed files")
	}
	for _, typed := range files {
		name := strings.TrimSuffix(filepath.Base(typed), ".hir_typed")
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(strings.TrimSuffix(typed, ".hir_typed") + ".rs")
			if err != nil {
				t.Fatal(err)
			}
			c := newBodyCrate(t, string(src))
			compareHirTyped(t, c, typed, false)
		})
	}
}

// TestHarnessGoldenRunner runs the golden runner with a stub dump on a
// copy of testdata/bodies, writing then checking the golden files.
func TestHarnessGoldenRunner(t *testing.T) {
	dir := t.TempDir()
	files, _ := filepath.Glob(filepath.Join("testdata", "bodies", "*"))
	for _, f := range files {
		if strings.HasSuffix(f, ".rs") || strings.HasSuffix(f, ".hir_typed") {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, filepath.Base(f)), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	stub := func(c *testCrate, def base.DefId) string {
		return c.tcx.DefKind(def).String()
	}
	saved := *harnessUpdate
	*harnessUpdate = true
	runGoldenDirExt(t, dir, ".golden", stub, false)
	*harnessUpdate = false
	runGoldenDirExt(t, dir, ".golden", stub, false)
	*harnessUpdate = saved
	got, err := os.ReadFile(filepath.Join(dir, "closure_impl_fn.golden"))
	if err != nil {
		t.Fatal(err)
	}
	const want = "== apply\nFn\n== apply_mut\nFn\n== closures\nFn\n"
	if string(got) != want {
		t.Errorf("closure_impl_fn.golden:\n%s\nwant:\n%s", got, want)
	}
}

// TestHarnessNodeTypes type-checks every body file and compares the type of
// every expression with real rustc's (testdata/bodies/*.hir_typed).
func TestHarnessNodeTypes(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("testdata", "bodies", "*.hir_typed"))
	for _, typed := range files {
		name := strings.TrimSuffix(filepath.Base(typed), ".hir_typed")
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(strings.TrimSuffix(typed, ".hir_typed") + ".rs")
			if err != nil {
				t.Fatal(err)
			}
			compareHirTyped(t, newBodyCrate(t, string(src)), typed, true)
		})
	}
}

func TestHarnessNormTy(t *testing.T) {
	for in, want := range map[string]string{
		"{closure@t.rs:9:13: 9:22}":                           "{closure}",
		"{async block@t.rs:1:2: 3:4}":                         "{async block}",
		"for<'a> fn(&'a mut Range<u32>) -> Option<u32>":       "fn(&mut Range<u32>) -> Option<u32>",
		"for<'a> fn(&'a (dyn Animal<Food = u8> + 'a)) -> u32": "fn(&dyn Animal<Food = u8>) -> u32",
		"fn() -> t::geo::Point {t::geo::ops::origin}":         "fn() -> Point {origin}",
		"fn(T) -> <T as Tr>::A {<T as Tr>::make}":             "fn(T) -> <T as Tr>::A {<T as Tr>::make}",
		"fn(usize) -> Option<usize> {Option::<usize>::Some}":  "fn(usize) -> Option<usize> {Option::<usize>::Some}",
		"&'static   str": "&str",
		"Wrap<'a, T>":    "Wrap<T>",
	} {
		if got := normTy(in); got != want {
			t.Errorf("normTy(%q) = %q, want %q", in, got, want)
		}
	}
}
