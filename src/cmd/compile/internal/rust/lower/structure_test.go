package lower

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/syntax"
)

// structureInputs returns every lowering input of the differential tests
// (t0 fixtures and snippets), with its edition.
func structureInputs(t *testing.T) map[string]struct {
	src string
	ed  base.Edition
} {
	out := map[string]struct {
		src string
		ed  base.Edition
	}{}
	for _, f := range fixtures(t, "t0/*.expanded.rs") {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(f)] = struct {
			src string
			ed  base.Edition
		}{string(b), base.Edition2021}
	}
	for _, f := range fixtures(t, "snippets/*.rs") {
		src, err1 := os.ReadFile(f)
		exp, err2 := os.ReadFile(strings.TrimSuffix(f, ".rs") + ".expanded")
		if err1 != nil || err2 != nil {
			t.Fatalf("reading %s: %v %v", f, err1, err2)
		}
		ed := snippetEdition(string(src))
		in := strings.TrimPrefix(string(exp), "#![feature(prelude_import)]\n")
		if ed == base.Edition2015 {
			in = strings.TrimPrefix(in, "#![no_std]\n")
		}
		out[filepath.Base(f)] = struct {
			src string
			ed  base.Edition
		}{unprintExpanded(in), ed}
	}
	return out
}

// TestLowerDeterministic lowers every owner twice and compares the
// results (S-expression dump with ids and spans), and checks that
// lowering allocates no definition.
func TestLowerDeterministic(t *testing.T) {
	for name, in := range structureInputs(t) {
		t.Run(name, func(t *testing.T) {
			c := newTestCrate(t, in.src, in.ed)
			defs0, defs1 := c.tcx.NumDefs(0), c.tcx.NumDefs(1)
			first := c.lowerAll()
			second := c.lowerAll()
			if n0, n1 := c.tcx.NumDefs(0), c.tcx.NumDefs(1); n0 != defs0 || n1 != defs1 {
				t.Errorf("lowering allocated definitions: %d/%d -> %d/%d", defs0, defs1, n0, n1)
			}
			for d, a := range first {
				b := second[d]
				if pa, pb := hir.PrintOwner(a.Nodes), hir.PrintOwner(b.Nodes); pa != pb {
					t.Errorf("owner %v lowers differently:\n%s", d, diffLines(pa, pb))
				}
				if a.Nodes.NumLocalDefs() != b.Nodes.NumLocalDefs() {
					t.Errorf("owner %v: local defs differ", d)
				}
			}
		})
	}
}

// TestHirIdOrder checks the HirId order rustc guarantees: lowering an
// expression allocates its id before lowering its operands (rustc's
// lower_expr_mut calls lower_node_id first), so outside desugarings a
// parent expression's local id is smaller than its children's.
func TestHirIdOrder(t *testing.T) {
	src := `
struct P { x: i32, y: [i32; 2] }
fn g(a: i32, b: i32) -> i32 { a * b }
fn f(p: &P, v: i32) -> i32 {
    let a = (v + 1) * g(v, -v) - p.x;
    let b = [a, a + 1, p.y[0]];
    let c = if a > 0 { b[0] } else { { b[1] } };
    let d = match c { 0 => 1, n => n * 2 };
    let e = (a, (b[1], c as i64));
    let h = |q: i32| q + d;
    h(e.0) + !d - *&a
}
`
	c := newTestCrate(t, src, base.Edition2024)
	checked := 0
	for d, info := range c.lowerAll() {
		nodes := info.Nodes
		for id, n := range nodes.All() {
			i, parent := id.Local, hir.InvalidLocalId
			if i != 0 {
				parent = nodes.ParentAt(i)
			}
			e, ok := n.(*hir.Expr)
			if !ok || parent == hir.InvalidLocalId {
				continue
			}
			pe, ok := nodes.NodeAt(parent).(*hir.Expr)
			if !ok {
				continue
			}
			checked++
			if parent >= i {
				t.Errorf("owner %v: expr %d (%T) has parent expr %d (%T) allocated after it", d, i, e.Kind, parent, pe.Kind)
			}
		}
	}
	if checked < 30 {
		t.Errorf("only %d parent/child expression pairs checked", checked)
	}
}

// TestEarlyBoundLifetimes checks hir.Generics.EarlyBoundLifetimes against
// rustc's is_late_bound_map rules and the impl header's fresh lifetimes.
func TestEarlyBoundLifetimes(t *testing.T) {
	src := `
trait Tr<'x> { type Out; }
struct S<'a, 'b>(&'a u8, &'b u8);
fn a<'a>(x: &'a u8) -> &'a u8 { x }
fn b<'a, T: 'a>(x: &'a T) {}
fn c<'a>() -> &'a u8 { loop {} }
fn d<'a>() {}
fn e<'a>(x: <&'a u8 as Tr<'static>>::Out) -> &'a u8 { loop {} }
fn f<'a, 'b: 'a>(x: &'a u8, y: &'b u8) {}
fn g<'a>(x: impl Tr<'a>) {}
fn h<'a>() -> impl Sized { 1 }
fn h2<'a>() -> impl Sized + use<> { 1 }
async fn i<'a>(x: &'a u8) {}
async fn j<'a>() {}
fn k<'a, 'b>(x: S<'a, 'b>) where 'b: 'static {}
impl<'a> Tr<'a> for &'a u8 { type Out = (); }
impl Tr<'static> for &u8 { type Out = (); }
impl<'a> Tr<'_> for &'a S<'_, 'static> { type Out = (); }
impl Tr<'static> for fn(&u8) { type Out = (); }
trait M { fn m<'a>(&self) -> impl Sized; fn n<'a>(&self, x: &'a u8); }
`
	want := map[string]int{"S": 2, "a": 0, "b": 1, "c": 1, "d": 0, "e": 1, "f": 2, "g": 1, "h": 1, "h2": 0,
		"i": 0, "j": 1, "k": 1, "m": 1, "n": 0}
	wantImpls := []int{1, 1, 3, 0}
	c := newTestCrate(t, src, base.Edition2024)
	var impls []int
	for _, d := range c.ownerList {
		info := LowerOwner(c.tcx, c, d)
		var name string
		var g *hir.Generics
		switch n := info.Nodes.OwnerNode().(type) {
		case *hir.Item:
			switch k := n.Kind.(type) {
			case *hir.ItemFn:
				name, g = k.Ident.Name, k.Generics
			case *hir.ItemStruct:
				name, g = k.Ident.Name, k.Generics
			case *hir.Impl:
				impls = append(impls, k.Generics.EarlyBoundLifetimes)
			}
		case *hir.TraitItem:
			name, g = n.Ident.Name, n.Generics
		}
		if w, ok := want[name]; ok {
			if g.EarlyBoundLifetimes != w {
				t.Errorf("%s: %d early-bound lifetimes, want %d", name, g.EarlyBoundLifetimes, w)
			}
			delete(want, name)
		}
	}
	if len(want) != 0 {
		t.Errorf("not found: %v", want)
	}
	if fmt.Sprint(impls) != fmt.Sprint(wantImpls) {
		t.Errorf("impl early-bound lifetimes %v, want %v", impls, wantImpls)
	}
}

// TestNoSharedHirNodes checks that lowering builds a tree: no HIR object
// (struct pointer, slice backing array aside) is reachable twice from an
// owner and its bodies (zero-size structs and a global_asm item's
// InlineAsm aside). A codec that encodes the tree and
// rebuilds the node table with hir.IndexOwner therefore produces an
// identical owner. It also checks that every span has Lo <= Hi (the span
// codec stores Hi-Lo unsigned).
func TestNoSharedHirNodes(t *testing.T) {
	for name, in := range structureInputs(t) {
		c := newTestCrate(t, in.src, in.ed)
		for d, info := range c.lowerAll() {
			seen := map[uintptr]string{}
			var walk func(v reflect.Value, path string)
			walk = func(v reflect.Value, path string) {
				switch v.Kind() {
				case reflect.Pointer:
					if v.IsNil() {
						return
					}
					// Zero-size structs share an address; a global_asm item's
					// fake body expression shares the item's InlineAsm (as in
					// rustc; InlineAsm is not a HIR node).
					shareable := v.Elem().Type().Size() == 0 || v.Type() == reflect.TypeOf(&hir.InlineAsm{})
					if v.Elem().Kind() == reflect.Struct && !shareable {
						if prev, ok := seen[v.Pointer()]; ok {
							t.Errorf("%s: owner %v: %s reachable twice: %s and %s", name, d, v.Type(), prev, path)
							return
						}
						seen[v.Pointer()] = path
					}
					walk(v.Elem(), path)
				case reflect.Interface:
					if !v.IsNil() {
						walk(v.Elem(), path)
					}
				case reflect.Struct:
					if v.Type() == reflect.TypeOf(base.Span{}) {
						if sp := v.Interface().(base.Span); sp.Hi < sp.Lo {
							t.Errorf("%s: owner %v: %s has Hi < Lo: %+v", name, d, path, sp)
						}
						return
					}
					if v.Type() == reflect.TypeOf(base.DefId{}) {
						return
					}
					for i := range v.NumField() {
						if v.Type().Field(i).IsExported() {
							walk(v.Field(i), path+"."+v.Type().Field(i).Name)
						}
					}
				case reflect.Slice, reflect.Array:
					for i := range v.Len() {
						walk(v.Index(i), path+"["+strconv.Itoa(i)+"]")
					}
				case reflect.Map:
					iter := v.MapRange()
					for iter.Next() {
						walk(iter.Value(), path+"{}")
					}
				}
			}
			walk(reflect.ValueOf(info.Nodes.NodeAt(0)), "owner")
			for _, id := range info.Nodes.BodyIds() {
				walk(reflect.ValueOf(info.Nodes.Body(id)), "body"+strconv.Itoa(int(id.HirId.Local)))
			}
		}
	}
}

// TestWithHiSwaps checks that withHi/withLo swap out-of-order bounds as
// rustc's Span::new does (a `while` whose condition comes from a macro
// defined earlier in the file ends before it starts).
func TestWithHiSwaps(t *testing.T) {
	sp := base.Span{Lo: 100, Hi: 110}
	if got := withHi(sp, 40); got.Lo != 40 || got.Hi != 100 {
		t.Errorf("withHi: %+v", got)
	}
	if got := withLo(sp, 120); got.Lo != 110 || got.Hi != 120 {
		t.Errorf("withLo: %+v", got)
	}
}

// TestLazyBodies checks that an owner whose body was kept unparsed (Lazy
// set, Body/Expr nil) and forced by the resolver (AstOwner.Body/Init)
// lowers exactly like the eagerly parsed owner, nested owners included.
func TestLazyBodies(t *testing.T) {
	const src = `
pub static S: u32 = 1 + 2;
pub const C: u32 = { let x = 3; x * 2 };
pub fn f(a: u32) -> u32 {
	fn nested(b: u32) -> u32 { b + 1 }
	let c = |x: u32| x + a;
	nested(c(a))
}
pub trait T {
	const D: u32 = 4;
	const R: u32;
	fn provided(&self) -> u32 { Self::D }
	fn required(&self);
}
pub struct U;
impl T for U {
	const R: u32 = 5;
	fn required(&self) { let _ = self.provided(); }
}
impl U {
	pub async fn a(&self) -> u32 { 7 }
}
`
	eager := newTestCrate(t, src, base.Edition2024).lowerAll()
	c := newTestCrate(t, src, base.Edition2024)
	lazy := &syntax.LazyBody{}
	lazied := 0
	for def, o := range c.owners {
		var kind any
		switch o.Kind {
		case AstOwnerItem:
			kind = o.Item.Kind
		case AstOwnerTraitItem, AstOwnerImplItem:
			kind = o.Assoc.Kind
		}
		switch k := kind.(type) {
		case *syntax.Fn:
			if k.Body != nil {
				o.Body, k.Body, k.Lazy = k.Body, nil, lazy
			}
		case *syntax.ConstItem:
			if k.Body != nil {
				o.Init, k.Body, k.Lazy = k.Body, nil, lazy
			}
		case *syntax.StaticItem:
			if k.Expr != nil {
				o.Init, k.Expr, k.Lazy = k.Expr, nil, lazy
			}
		default:
			continue
		}
		if o.Body != nil || o.Init != nil {
			lazied++
		}
		c.owners[def] = o
	}
	if lazied != 9 {
		t.Fatalf("made %d bodies lazy, want 9", lazied)
	}
	for d, info := range c.lowerAll() {
		if want, got := hir.PrintOwnerWith(eager[d].Nodes, hir.PrintOptions{Ids: true}), hir.PrintOwnerWith(info.Nodes, hir.PrintOptions{Ids: true}); want != got {
			t.Errorf("owner %v lowers differently from its lazy body:\n%s", d, diffLines(want, got))
		}
	}
}
