package expand

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// macCase is a crate expanded by gorustc (fake resolver) and compared with
// `rustc -Zunpretty=expanded`. files are extra files next to lib.rs; env
// is the crate's environment (also given to rustc).
type macCase struct {
	name  string
	src   string
	files map[string]string
	env   map[string]string
}

var macCases = []macCase{
	{name: "item_position", src: `macro_rules! m { ($a:ident, $b:ident) => { fn $a() {} struct $b; } } m!(a1, B1); m! { a2, B2 } m![a3, B3];`},
	{name: "expr_position", src: `macro_rules! one { () => { 1 } } fn f() { let x = one!(); let y = (one!(), [one!(), 2]); }`},
	{name: "trailing_expr", src: `macro_rules! one { () => { 1 } } fn f() -> u8 { one!() } fn g() -> u8 { let _a = 0; one!() }`},
	{name: "stmt_semi", src: `macro_rules! s { () => { let x = 1; let y = x; } } fn f() { s!(); s!{} s![]; }`},
	{name: "stmt_expr_gets_semi", src: `macro_rules! e { () => { g() } } fn g() {} fn f() { e!(); e!{} let _z = 1; }`},
	{name: "stmt_semi_after_semi", src: `macro_rules! e { () => { g(); } } fn g() {} fn f() { e!(); }`},
	{name: "stmt_empty", src: `macro_rules! nothing { () => {} } fn f() { nothing!(); nothing!{} let _a = 1; }`},
	{name: "stmt_items", src: `macro_rules! it { () => { struct Local; impl Local { fn m() {} } } } fn f() { it!(); }`},
	{name: "pattern_position", src: `macro_rules! p { () => { Some(3) | None } } fn f(x: Option<u8>) -> u8 { match x { p!() => 1, _ => 2 } }`},
	{name: "type_position", src: `macro_rules! t { () => { (u8, [u16; 2]) } } fn f(x: t!()) -> t!() { let _y: t!() = x; x }`},
	{name: "impl_items", src: `macro_rules! ii { () => { fn a(&self) {} const C: u8 = 1; } } struct S; impl S { ii!(); }`},
	{name: "trait_items", src: `macro_rules! ti { () => { fn a(&self); type T; } } trait Tr { ti!(); }`},
	{name: "trait_impl_items", src: `macro_rules! ti { () => { fn a(&self) {} } } trait Tr { fn a(&self); } struct S; impl Tr for S { ti!(); }`},
	{name: "foreign_items", src: `macro_rules! fi { () => { fn puts(s: *const u8) -> i32; static X: u8; } } unsafe extern "C" { fi!(); }`},
	{name: "method_receiver", src: `macro_rules! r { () => { 5u8 } } fn f() -> u8 { r!().clone() }`},
	{name: "nested", src: `macro_rules! inner { ($e:expr) => { $e + 1 } } macro_rules! outer { ($e:expr) => { inner!(inner!($e)) } } fn f() -> u8 { outer!(1) }`},
	{name: "recursive_count", src: `macro_rules! count { () => { 0 }; ($x:tt $($r:tt)*) => { 1 + count!($($r)*) } } fn f() -> usize { count!(a b c d e) }`},
	{name: "macro_defines_macro", src: `macro_rules! def { ($n:ident) => { macro_rules! $n { () => { 7 } } } } def!(seven); fn f() -> u8 { seven!() }`},
	{name: "macro_in_mod", src: `mod a { macro_rules! m { () => { pub fn gen() {} } } m!(); } fn f() { a::gen() }`},
	{name: "attr_value_macro", src: `#[doc = concat!("a", "b", 1)] fn f() {} #[doc = stringify!(x + y)] struct S;`},
	{name: "builtins", src: `fn f() { let _a = stringify!(a + b * c); let _b = concat!("x", 1, 2.5, true, 'c'); let _c = line!(); let _d = column!(); let _e = file!(); let _f = cfg!(unix); let _g = cfg!(windows); let _h = module_path!(); }`},
	{name: "eager_concat", src: `macro_rules! lit { () => { "from_macro" } } fn f() -> &'static str { concat!(stringify!(x), lit!(), concat!("a", "b")) }`},
	{name: "env", src: `fn f() -> &'static str { env!("GORUSTC_TEST_VAR") } fn g() -> Option<&'static str> { option_env!("GORUSTC_TEST_UNSET") }`,
		env: map[string]string{"GORUSTC_TEST_VAR": "hello"}},
	{name: "include_items", src: `include!("inc.rs"); fn f() -> u8 { include!("expr.rs") }`,
		files: map[string]string{"inc.rs": "fn included() {}\nstruct Inc;\n", "expr.rs": "40 + 2\n"}},
	{name: "include_str_bytes", src: `fn f() -> &'static str { include_str!("data.txt") } fn g() -> &'static [u8; 3] { include_bytes!("data.txt") }`,
		files: map[string]string{"data.txt": "abc"}},
	{name: "include_env_concat", src: `include!(concat!(env!("GORUSTC_OUT"), "/gen.rs"));`,
		files: map[string]string{"out/gen.rs": "pub fn generated() -> u32 { 1 }\n"}, env: map[string]string{"GORUSTC_OUT": "@DIR@/out"}},
	{name: "include_mod_dir", src: `mod sub { include!("sub/body.rs"); }`,
		files: map[string]string{"sub/body.rs": "mod leaf;\n", "sub/leaf.rs": "pub fn leaf() {}\n"}},
	{name: "derive_builtin", src: `#[derive(Clone, Copy, Debug, PartialEq, Eq, Default, Hash, PartialOrd, Ord)] struct S { a: u8, b: u16 }`},
	{name: "derive_enum", src: `#[derive(Clone, Debug, PartialEq)] enum E { A, B(u8), C { x: u16 } }`},
	{name: "derive_in_fn", src: `fn f() { #[derive(Clone)] struct L(u8); let _x = L(1).clone(); }`},
	{name: "derive_in_impl_method", src: `struct S; impl S { fn m() { #[derive(Clone, Default)] struct Inner { v: u8 } } }`},
	{name: "derive_cfg_field", src: `#[derive(Clone, Debug)] struct S { #[cfg(windows)] w: u8, #[cfg(unix)] u: u16, #[cfg_attr(unix, allow(unused))] x: u32 }`},
	{name: "attr_macro_rules", src: "#![feature(macro_attr)]\nmacro_rules! a { attr() ($($i:tt)*) => { $($i)* fn added() {} } }\n#[a] fn f() {}"},
	{name: "attr_macro_order", src: "#![feature(macro_attr)]\nmacro_rules! wrap { attr($n:ident) ($($i:tt)*) => { mod $n { $($i)* } } }\n#[cfg_attr(unix, wrap(m1))] #[wrap(m2)] #[derive(Clone)] struct S;"},
	{name: "attr_macro_on_impl_item", src: "#![feature(macro_attr)]\nmacro_rules! dup { attr() (fn $n:ident() {}) => { fn $n() {} fn other() {} } }\nstruct S; impl S { #[dup] fn x() {} }"},
	{name: "derive_macro_rules", src: "#![feature(macro_derive)]\ntrait Named { fn name() -> &'static str; }\nmacro_rules! Named { derive() (struct $n:ident;) => { impl Named for $n { fn name() -> &'static str { stringify!($n) } } } }\n#[derive(Named)] struct Foo;"},
	{name: "dollar_crate", src: `pub fn helper() {} macro_rules! m { () => { $crate::helper() } } fn f() { m!() }`},
	{name: "list_delegation", src: "#![feature(fn_delegation)]\n#![allow(incomplete_features)]\nmod m { pub fn a() {} pub fn b() {} }\nreuse m::{a, b as c};\nfn f() { reuse m::{a as d}; }"},
	{name: "assert_like", src: `macro_rules! check { ($c:expr) => { if !$c { loop {} } } } fn f(x: u8) { check!(x > 1); check!{x < 9} }`},
}

func TestMacroPositions(t *testing.T) {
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
			root := filepath.Join(dir, "lib.rs")
			golden := filepath.Join("testdata/mac", c.name+".expanded")
			if *update {
				os.MkdirAll("testdata/mac", 0o755)
				out := rustcExpandedEnv(t, root, env)
				if err := os.WriteFile(golden, []byte(strings.ReplaceAll(out, dir, "@DIR@")), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Skip("no golden (run with -update)")
			}
			res, sm, _, err := expandFile(t, testCrate{root: root, edition: base.Edition2021, env: env})
			if err != nil {
				t.Fatalf("expand: %v", err)
			}
			checkNodeIds(t, res.Crate)
			got := strings.ReplaceAll(printExpanded(res, sm, root), dir, "@DIR@")
			if got != string(want) {
				t.Errorf("mismatch with rustc: %s\n--- got:\n%s", diffLines(string(want), got), got)
			}
		})
	}
}

// rustcExpandedEnv is rustcExpanded with environment variables set.
func rustcExpandedEnv(t testing.TB, file string, env map[string]string) string {
	args := append([]string{"-Zunpretty=expanded", "--edition", "2021", "--crate-type", "lib"}, rustcCfgFlags...)
	args = append(args, "lib.rs")
	cmd := exec.Command(filepath.Join(toolchain(), "bin/rustc"), args...)
	cmd.Dir = filepath.Dir(file)
	cmd.Env = os.Environ()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.Output()
	if err != nil {
		msg := ""
		if ee, ok := err.(*exec.ExitError); ok {
			msg = string(ee.Stderr)
		}
		t.Fatalf("rustc: %v\n%s", err, msg)
	}
	return string(out)
}

// idChecker verifies that every NodeId of the expanded crate is assigned
// and unique.
type idChecker struct {
	syntax.DefaultVisitor
	t    testing.TB
	seen map[syntax.NodeId]bool
	n    int
}

// VisitStmt skips the empty statements the placeholder expander creates
// for `m!();` (rustc leaves them with DUMMY_NODE_ID too).
func (c *idChecker) VisitStmt(v syntax.Visitor, s *syntax.Stmt) {
	if _, ok := s.Kind.(*syntax.StmtEmpty); ok {
		return
	}
	syntax.WalkStmt(v, s)
}

func (c *idChecker) VisitId(_ syntax.Visitor, id syntax.NodeId) {
	c.n++
	if id == syntax.DummyNodeId {
		c.t.Errorf("unassigned NodeId")
		return
	}
	if c.seen[id] {
		c.t.Errorf("duplicate NodeId %d", id)
	}
	c.seen[id] = true
}

func checkNodeIds(t testing.TB, k *syntax.Crate) {
	t.Helper()
	c := &idChecker{t: t, seen: map[syntax.NodeId]bool{}}
	c.VisitCrate(c, k)
	if k.ID != syntax.CrateNodeId {
		t.Errorf("crate NodeId %d", k.ID)
	}
}
