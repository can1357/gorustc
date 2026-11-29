package expand

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mbe"
	"cmd/compile/internal/rust/syntax"
)

// detachedBody is a fn body taken out of the parsed crate, standing for a
// lazy body of a skeleton parse.
type detachedBody struct {
	fn   *syntax.Fn
	body *syntax.Block
	// owner is the item holding fn (its NodeId is read after expansion).
	item  *syntax.Item
	assoc *syntax.AssocItem
	mod   []base.Ident
}

// macroNames computes the crate's item-capable macro names N over every
// macro_rules/macro definition in the parsed crate (bodies included), as a
// fixpoint of ItemCapableTokens.
func macroNames(krates ...*syntax.Crate) map[string]bool {
	defs := map[string][]syntax.TokenStream{}
	v := &macroDefFinder{defs: defs}
	for _, krate := range krates {
		syntax.WalkCrate(v, krate)
	}
	n := map[string]bool{}
	for changed := true; changed; {
		changed = false
		for name, bodies := range defs {
			if n[name] {
				continue
			}
			for _, b := range bodies {
				if ItemCapableTokens(b, func(s string) bool { return n[s] }) {
					n[name], changed = true, true
					break
				}
			}
		}
	}
	return n
}

type macroDefFinder struct {
	syntax.DefaultVisitor
	defs map[string][]syntax.TokenStream
}

func (f *macroDefFinder) VisitItem(v syntax.Visitor, it *syntax.Item) {
	if md, ok := it.Kind.(*syntax.ItemMacroDef); ok && md.Def.Body != nil {
		f.defs[md.Ident.Name] = append(f.defs[md.Ident.Name], md.Def.Body.Tokens)
	}
	syntax.WalkItem(v, it)
}

// lazyClass is the eager/lazy decision for an owner whose item tokens are
// ts: the prescan of the whole item (attributes and signature included,
// a superset of the body's tokens) and the bang names against N.
func lazyClass(ts syntax.TokenStream, n map[string]bool) bool {
	p := syntax.ScanTokens(ts, nil)
	if p.Class == syntax.BodyEager {
		return false
	}
	for _, b := range p.Bang {
		if n[b] || IsItemCapableBuiltin(b) {
			return false
		}
	}
	return true
}

// detachLazyBodies removes the bodies of source fns the prescan would
// keep lazy (crate root, inline modules, impls and traits).
func detachLazyBodies(krate *syntax.Crate, crateName string) []*detachedBody {
	n := macroNames(krate)
	var out []*detachedBody
	var walk func(items []*syntax.Item, mod []base.Ident)
	walk = func(items []*syntax.Item, mod []base.Ident) {
		for _, it := range items {
			switch k := it.Kind.(type) {
			case *syntax.Fn:
				if k.Body != nil && lazyClass(it.Tokens, n) {
					out = append(out, &detachedBody{fn: k, body: k.Body, item: it, mod: mod})
					k.Body = nil
				}
			case *syntax.ItemMod:
				if k.Inline {
					walk(k.Items, append(slices.Clip(mod), k.Ident))
				}
			case *syntax.Impl:
				out = appendAssoc(out, k.Items, mod, n)
			case *syntax.Trait:
				out = appendAssoc(out, k.Items, mod, n)
			}
		}
	}
	walk(krate.Items, []base.Ident{{Name: crateName}})
	return out
}

func appendAssoc(out []*detachedBody, items []*syntax.AssocItem, mod []base.Ident, n map[string]bool) []*detachedBody {
	for _, it := range items {
		if k, ok := it.Kind.(*syntax.Fn); ok && k.Body != nil && lazyClass(it.Tokens, n) {
			out = append(out, &detachedBody{fn: k, body: k.Body, assoc: it, mod: mod})
			k.Body = nil
		}
	}
	return out
}

// forceBodies expands every detached body as a body unit and puts it back.
func forceBodies(t *testing.T, res *Result, bodies []*detachedBody) {
	t.Helper()
	for _, d := range bodies {
		id := syntax.CrateNodeId
		if d.item != nil {
			id = d.item.ID
		} else {
			id = d.assoc.ID
		}
		ps := ParentScopeData{Module: ModuleData{ModPath: d.mod}, DirOwnership: DirOwnership{Kind: DirUnownedViaBlock},
			Expansion: base.RootExpn, LintNodeId: id}
		out, err := res.Bodies.ExpandBody(base.NoDef, ps, d.body, false)
		if err != nil {
			t.Fatalf("ExpandBody: %v", err)
		}
		if d.fn.Body != nil {
			t.Fatalf("fn body was set during eager expansion")
		}
		d.fn.Body = out
	}
}

// lazyOwner is an owner left with an unparsed body by the skeleton parse.
type lazyOwner struct {
	lazy *syntax.LazyBody
	// set stores the forced, expanded body.
	set func(blk *syntax.Block, e *syntax.Expr)
	id  syntax.NodeId
	mod []base.Ident
}

// collectLazy lists the owners of the expanded crate whose body is still
// lazy, in source order.
func collectLazy(krate *syntax.Crate, crateName string) []*lazyOwner {
	var out []*lazyOwner
	add := func(kind any, id syntax.NodeId, mod []base.Ident) {
		switch k := kind.(type) {
		case *syntax.Fn:
			if k.Lazy != nil {
				out = append(out, &lazyOwner{lazy: k.Lazy, id: id, mod: mod,
					set: func(b *syntax.Block, _ *syntax.Expr) { k.Body, k.Lazy = b, nil }})
			}
		case *syntax.ConstItem:
			if k.Lazy != nil {
				out = append(out, &lazyOwner{lazy: k.Lazy, id: id, mod: mod,
					set: func(_ *syntax.Block, e *syntax.Expr) { k.Body, k.Lazy = e, nil }})
			}
		case *syntax.StaticItem:
			if k.Lazy != nil {
				out = append(out, &lazyOwner{lazy: k.Lazy, id: id, mod: mod,
					set: func(_ *syntax.Block, e *syntax.Expr) { k.Expr, k.Lazy = e, nil }})
			}
		}
	}
	var walk func(items []*syntax.Item, mod []base.Ident)
	walk = func(items []*syntax.Item, mod []base.Ident) {
		for _, it := range items {
			add(it.Kind, it.ID, mod)
			switch k := it.Kind.(type) {
			case *syntax.ItemMod:
				walk(k.Items, append(slices.Clip(mod), k.Ident))
			case *syntax.Impl:
				for _, a := range k.Items {
					add(a.Kind, a.ID, mod)
				}
			case *syntax.Trait:
				for _, a := range k.Items {
					add(a.Kind, a.ID, mod)
				}
			}
		}
	}
	walk(krate.Items, []base.Ident{{Name: crateName}})
	return out
}

// forceLazy forces every lazy owner of res the way the resolver does:
// bodies naming an item-capable macro (N) first, as eager body units,
// then the rest as lazy ones. It returns the number of lazy units.
func forceLazy(t *testing.T, res *Result, sess *syntax.ParseSess, crateName string) int {
	t.Helper()
	n := macroNames(res.Crate)
	owners := collectLazy(res.Crate, crateName)
	var eager, lazy []*lazyOwner
	for _, o := range owners {
		isEager := false
		for _, b := range o.lazy.Prescan.Bang {
			if n[b] || IsItemCapableBuiltin(b) {
				isEager = true
			}
		}
		if isEager {
			eager = append(eager, o)
		} else {
			lazy = append(lazy, o)
		}
	}
	force := func(o *lazyOwner, isEager bool) {
		ps := ParentScopeData{Module: ModuleData{ModPath: o.mod}, DirOwnership: DirOwnership{Kind: DirUnownedViaBlock},
			Expansion: base.RootExpn, LintNodeId: o.id}
		if o.lazy.Group != nil {
			blk, err := o.lazy.Parse(sess)
			if err != nil {
				t.Fatalf("parse body: %v", err)
			}
			out, err := res.Bodies.ExpandBody(base.NoDef, ps, blk, isEager)
			if err != nil {
				t.Fatalf("ExpandBody: %v", err)
			}
			o.set(out, nil)
			return
		}
		x, err := o.lazy.ParseExpr(sess)
		if err != nil {
			t.Fatalf("parse initializer: %v", err)
		}
		out, err := res.Bodies.ExpandBodyExpr(base.NoDef, ps, x, isEager)
		if err != nil {
			t.Fatalf("ExpandBodyExpr: %v", err)
		}
		o.set(nil, out)
	}
	for _, o := range eager {
		force(o, true)
	}
	for _, o := range lazy {
		force(o, false)
	}
	if left := collectLazy(res.Crate, crateName); len(left) != 0 {
		t.Fatalf("%d lazy bodies left after forcing", len(left))
	}
	return len(lazy)
}

// expandLazy expands tc eagerly and from a skeleton parse with every lazy
// body forced afterwards, and returns both printed crates and the number
// of lazy body units.
func expandLazy(t *testing.T, tc testCrate) (eager, lazy string, nLazy int) {
	t.Helper()
	res, sm, _, err := expandFile(t, tc)
	if err != nil {
		t.Fatalf("expand: %v", err)
	}
	eager = printExpanded(res, sm, tc.root)
	tc.skeleton = true
	var sess *syntax.ParseSess
	tc.inspect = func(cx *ExtCtxt) { sess = cx.Sess }
	res, sm, r, err := expandFile(t, tc)
	if err != nil {
		t.Fatalf("expand (skeleton): %v", err)
	}
	if res.Bodies == nil {
		t.Fatal("Result.Bodies is nil")
	}
	before := r.bodies
	nLazy = forceLazy(t, res, sess, crateNameOf(tc))
	if r.bodies-before < nLazy {
		t.Errorf("EnterBody called %d times for %d lazy units", r.bodies-before, nLazy)
	}
	checkNodeIds(t, res.Crate)
	return eager, printExpanded(res, sm, tc.root), nLazy
}

func crateNameOf(tc testCrate) string {
	if tc.name != "" {
		return tc.name
	}
	return strings.TrimSuffix(filepath.Base(tc.root), ".rs")
}

// TestLazyBodiesIdentical expands the t0 programs, the macro position
// cases and a module tree from a skeleton parse, with every lazy body
// expanded afterwards as a body unit: the printed crate must be identical
// to the eager expansion.
func TestLazyBodiesIdentical(t *testing.T) {
	total := 0
	files, _ := filepath.Glob(filepath.Join(t0Dir, "t0-*.rs"))
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".rs")
		t.Run(name, func(t *testing.T) {
			abs, _ := filepath.Abs(f)
			eager, lazy, n := expandLazy(t, testCrate{root: abs, edition: base.Edition2021})
			total += n
			if eager != lazy {
				t.Errorf("lazy differs: %s", diffLines(eager, lazy))
			}
		})
	}
	for _, c := range macCases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"lib.rs": c.src + "\n"}
			for k, v := range c.files {
				files[k] = v
			}
			writeTree(t, dir, files)
			env := map[string]string{}
			for k, v := range c.env {
				env[k] = strings.ReplaceAll(v, "@DIR@", dir)
			}
			eager, lazy, n := expandLazy(t, testCrate{root: filepath.Join(dir, "lib.rs"), edition: base.Edition2021, env: env})
			total += n
			if eager != lazy {
				t.Errorf("lazy differs: %s", diffLines(eager, lazy))
			}
		})
	}
	t.Logf("%d lazy bodies", total)
	t.Run("module_tree", func(t *testing.T) {
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{
			"lib.rs": "macro_rules! one { () => { 1 } }\nmod a;\nmod m { pub mod n; }\npub fn f() -> u8 { one!() + a::g() }\n" +
				"pub static S: u8 = one!();\npub const C: u8 = { let x = one!(); x };\n",
			"a.rs":   "pub fn g() -> u8 { let v = [one!(), 2]; v[0] }\npub mod b;\n",
			"a/b.rs": "pub struct T; impl T { pub fn h(&self) -> u8 { one!() } const K: u8 = one!(); }\n",
			"m/n.rs": "pub trait Tr { fn d(&self) -> u8 { one!() } }\n",
		})
		eager, lazy, n := expandLazy(t, testCrate{root: filepath.Join(dir, "lib.rs"), edition: base.Edition2021})
		total += n
		if n < 7 {
			t.Errorf("%d lazy units, want >= 7", n)
		}
		if eager != lazy {
			t.Errorf("lazy differs: %s", diffLines(eager, lazy))
		}
	})
	if total < 50 {
		t.Errorf("only %d lazy bodies exercised", total)
	}
}

// TestBodyExpansionError checks the dynamic check: a body expanded as a
// body unit must not produce item-level effects; body-local items are
// fine.
func TestBodyExpansionError(t *testing.T) {
	cases := []struct {
		name, macros, body string
		want               string // "" = no error
	}{
		{"local_fn", `macro_rules! m { () => { fn inner() {} } }`, `m!(); inner();`, ""},
		{"local_struct", `macro_rules! m { () => { struct S; let _s = S; } }`, `m!();`, ""},
		{"inert_attr", `macro_rules! m { () => { #[allow(unused)] let x = 1; } }`, `m!();`, ""},
		{"impl", `macro_rules! m { () => { struct S; impl S {} } }`, `m!();`, "produced an impl"},
		{"derive", `macro_rules! m { () => { #[derive(Clone)] struct S; } }`, `m!();`, "produced an impl"},
		{"no_mangle", `macro_rules! m { () => { #[no_mangle] fn f() {} } }`, `m!();`, "has attribute #[no_mangle]"},
		{"macro_export", `macro_rules! m { () => { #[macro_export] macro_rules! e { () => {} } } }`, `m!();`, "has attribute #[macro_export]"},
		{"extern_crate", `macro_rules! m { () => { extern crate core as c2; } }`, `m!();`, "produced an extern crate"},
		{"extern_block", `macro_rules! m { () => { unsafe extern "C" { fn ext(); } } }`, `m!();`, "produced an extern block"},
		{"module", `macro_rules! m { () => { mod inner {} } }`, `m!();`, "produced a module"},
		{"env", ``, `let _v = env!("BODY_TEST_VAR");`, "read an environment variable"},
		{"include_str", ``, `let _s = include_str!("data.txt");`, "read a file"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeTree(t, dir, map[string]string{
				"lib.rs":   c.macros + "\npub fn owner() { " + c.body + " }\n",
				"data.txt": "data",
			})
			var bodies []*detachedBody
			tc := testCrate{root: filepath.Join(dir, "lib.rs"), edition: base.Edition2021,
				env: map[string]string{"BODY_TEST_VAR": "v"},
				prepare: func(k *syntax.Crate) {
					for _, it := range k.Items {
						if f, ok := it.Kind.(*syntax.Fn); ok && f.Body != nil {
							bodies = append(bodies, &detachedBody{fn: f, body: f.Body, item: it})
							f.Body = nil
						}
					}
				}}
			res, _, _, err := expandFile(t, tc)
			if err != nil {
				t.Fatal(err)
			}
			d := bodies[0]
			_, err = res.Bodies.ExpandBody(base.DefId{Index: 7}, ParentScopeData{Module: ModuleData{ModPath: []base.Ident{{Name: "lib"}}},
				Expansion: base.RootExpn, LintNodeId: d.item.ID}, d.body, false)
			var be *BodyExpansionError
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case c.want != "" && !errors.As(err, &be):
				t.Fatalf("got %v, want BodyExpansionError %q", err, c.want)
			case c.want != "" && be.What != c.want:
				t.Fatalf("got %q, want %q", be.What, c.want)
			case c.want != "" && be.Owner != (base.DefId{Index: 7}):
				t.Fatalf("error owner %v", be.Owner)
			}
		})
	}
}

// macroBody parses `macro_rules! name { ... }` definitions from src and
// returns their rule tokens by name.
func macroBodies(t *testing.T, src string) map[string]syntax.TokenStream {
	t.Helper()
	sm := base.NewSourceMap()
	sess := syntax.NewParseSess(sm)
	f := sm.AddNamedFile("lib.rs", "lib.rs", []byte(src), 0, base.Edition2021)
	c, err := syntax.ParseFile(sess, f)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]syntax.TokenStream{}
	v := &macroDefFinder{defs: map[string][]syntax.TokenStream{}}
	syntax.WalkCrate(v, c)
	for name, bs := range v.defs {
		out[name] = bs[0]
	}
	return out
}

// TestItemCapable covers each prescan channel a macro transcriber can
// open (frontend-design §2.A, channel 6) and macros that only produce
// expressions or body-local items.
func TestItemCapable(t *testing.T) {
	src := `
macro_rules! imp { ($t:ty) => { impl Tr for $t {} } }
macro_rules! der { () => { #[derive(Clone)] struct S; } }
macro_rules! nomangle { () => { #[no_mangle] fn f() {} } }
macro_rules! cfgattr { () => { #[cfg_attr(unix, no_mangle)] fn f() {} } }
macro_rules! defmac { () => { macro_rules! inner { () => {} } } }
macro_rules! decl { () => { macro inner() {} } }
macro_rules! ext { () => { extern "C" { fn g(); } } }
macro_rules! extcrate { () => { extern crate alloc; } }
macro_rules! modm { () => { mod m {} } }
macro_rules! inc { () => { include!("x.rs") } }
macro_rules! incstr { () => { include_str!("x.txt") } }
macro_rules! asm { () => { global_asm!("") } }
macro_rules! envm { () => { env!("X") } }
macro_rules! metabang { ($m:ident) => { $m!() } }
macro_rules! calls_imp { () => { imp!(u8) } }
macro_rules! calls_calls { () => { calls_imp!() } }
macro_rules! expr { ($e:expr) => { ($e + 1) } }
macro_rules! local_items { () => { fn h() {} struct T; const C: u8 = 0; } }
macro_rules! inert { () => { #[allow(unused)] #[inline] fn h() {} } }
macro_rules! fmt_like { ($($t:tt)*) => { format_args!($($t)*) } }
macro_rules! uses_inert_attrs { ($x:expr) => {{ #[doc(hidden)] let v = $x; v }} }
`
	bodies := macroBodies(t, src)
	capable := map[string]bool{}
	n := func(s string) bool { return capable[s] }
	// Fixpoint, in name order (calls_* depend on imp).
	names := make([]string, 0, len(bodies))
	for k := range bodies {
		names = append(names, k)
	}
	slices.Sort(names)
	for changed := true; changed; {
		changed = false
		for _, k := range names {
			if !capable[k] && ItemCapableTokens(bodies[k], n) {
				capable[k], changed = true, true
			}
		}
	}
	want := map[string]bool{
		"imp": true, "der": true, "nomangle": true, "cfgattr": true, "defmac": true, "decl": true, "ext": true,
		"extcrate": true, "modm": true, "inc": true, "incstr": true, "asm": true, "envm": true, "metabang": true,
		"calls_imp": true, "calls_calls": true,
		"expr": false, "local_items": false, "inert": false, "fmt_like": false, "uses_inert_attrs": false,
	}
	for k, w := range want {
		if capable[k] != w {
			t.Errorf("%s: item-capable %v, want %v", k, capable[k], w)
		}
	}
	// ItemCapable on the compiled macro agrees with the token check.
	for _, k := range []string{"imp", "expr"} {
		m, err := mbe.Compile(&mbe.Def{Name: k, Body: bodies[k], MacroRules: true, Edition: base.Edition2021})
		if err != nil {
			t.Fatal(err)
		}
		if got := ItemCapable(m, n); got != want[k] {
			t.Errorf("ItemCapable(%s) = %v", k, got)
		}
	}
}

// TestStdMacrosItemCapable reports which of the standard library's
// macro_rules are item-capable: the common body macros (format!, vec!,
// assert_eq!, matches!, write!, println!, panic!, dbg!) must not be,
// or nearly every body would be eager.
func TestStdMacrosItemCapable(t *testing.T) {
	lib := filepath.Join(toolchain(), "lib/rustlib/src/rust/library")
	sm := base.NewSourceMap()
	sess := syntax.NewParseSess(sm)
	var crates []*syntax.Crate
	for _, name := range []string{"core/src/macros/mod.rs", "alloc/src/macros.rs", "std/src/macros.rs",
		"std/src/thread/local.rs", "std/src/sys/thread_local/native/mod.rs"} {
		b, err := os.ReadFile(filepath.Join(lib, name))
		if err != nil {
			t.Skip("no rust-src")
		}
		f := sm.AddNamedFile(name, name, b, 0, base.Edition2021)
		c, err := syntax.ParseFile(sess, f)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		crates = append(crates, c)
	}
	n := macroNames(crates...)
	for _, name := range []string{"format", "vec", "assert_eq", "assert_ne", "assert", "debug_assert", "matches",
		"write", "writeln", "println", "print", "eprintln", "panic", "dbg", "todo", "unreachable", "unimplemented",
		"debug_assert_eq", "r#try", "format_args"} {
		if n[name] {
			t.Errorf("std macro %s! is item-capable", name)
		}
	}
	if !n["thread_local"] {
		t.Errorf("thread_local! should be item-capable")
	}
	var capable []string
	for k := range n {
		capable = append(capable, k)
	}
	slices.Sort(capable)
	t.Logf("item-capable std macros: %v", capable)
}

// TestEagerBody checks ExpandBody in eager mode: item-level effects are
// allowed and what the body read joins the crate's dep-info.
func TestEagerBody(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{
		"lib.rs": "macro_rules! m { () => { struct S; impl S {} } }\n" +
			"pub fn owner() { m!(); let _v = env!(\"BODY_TEST_VAR\"); let _s = include_str!(\"data.txt\"); }\n",
		"data.txt": "data",
	})
	var d *detachedBody
	tc := testCrate{root: filepath.Join(dir, "lib.rs"), edition: base.Edition2021,
		env: map[string]string{"BODY_TEST_VAR": "v"},
		prepare: func(k *syntax.Crate) {
			for _, it := range k.Items {
				if f, ok := it.Kind.(*syntax.Fn); ok && f.Body != nil {
					d = &detachedBody{fn: f, body: f.Body, item: it}
					f.Body = nil
				}
			}
		}}
	res, _, _, err := expandFile(t, tc)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.DepInfo.Env) != 0 {
		t.Fatalf("eager phase read env %v", res.DepInfo.Env)
	}
	if _, err := res.Bodies.ExpandBody(base.NoDef, ParentScopeData{Module: ModuleData{ModPath: []base.Ident{{Name: "lib"}}},
		Expansion: base.RootExpn, LintNodeId: d.item.ID}, d.body, true); err != nil {
		t.Fatal(err)
	}
	di := res.Bodies.DepInfo()
	if len(di.Env) != 1 || di.Env[0].Name != "BODY_TEST_VAR" || di.Env[0].Value != "v" {
		t.Errorf("env deps %v", di.Env)
	}
	if got := strings.Join(di.Files, " "); got != "lib.rs data.txt" {
		t.Errorf("dep files %q", got)
	}
}
