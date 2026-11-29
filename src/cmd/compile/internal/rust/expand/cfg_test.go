package expand

import (
	"os"
	"path/filepath"
	"testing"
)

const noCore = "#![feature(no_core, stmt_expr_attributes, cfg_version, custom_inner_attributes, cfg_target_compact, where_clause_attrs)]\n#![no_core]\n"

// cfgCases are cfg/cfg_attr stripping cases on every node kind. Each is
// expanded by gorustc (fake resolver) and compared with
// `rustc -Zunpretty=expanded` (goldens in testdata/cfg, -update).
var cfgCases = []struct{ name, src string }{
	{"item_fn", `#[cfg(unix)] fn a() {} #[cfg(windows)] fn b() {}`},
	{"item_struct_not", `#[cfg(not(unix))] struct S; #[cfg(not(windows))] struct T;`},
	{"cfg_attr_true", `#[cfg_attr(unix, inline)] fn f() {}`},
	{"cfg_attr_false", `#[cfg_attr(windows, inline)] fn f() {}`},
	{"cfg_attr_multi", `#[cfg_attr(unix, inline, cold)] fn f() {}`},
	{"cfg_attr_nested", `#[cfg_attr(unix, cfg_attr(target_os = "linux", inline))] fn f() {}`},
	{"cfg_attr_nested_false", `#[cfg_attr(unix, cfg_attr(windows, inline))] fn f() {}`},
	{"cfg_attr_to_cfg_false", `#[cfg_attr(unix, cfg(windows))] fn f() {} fn g() {}`},
	{"cfg_attr_to_cfg_true", `#[cfg_attr(unix, cfg(unix))] fn f() {}`},
	{"pred_all_any", `#[cfg(all(unix, any(windows, target_pointer_width = "64")))] fn f() {} #[cfg(all(unix, any(windows, target_pointer_width = "32")))] fn g() {}`},
	{"pred_bool", `#[cfg(true)] fn t() {} #[cfg(false)] fn f() {}`},
	{"pred_feature", `#[cfg(feature = "a")] fn a() {} #[cfg(feature = "c")] fn c() {} #[cfg(all(feature = "a", feature = "b"))] fn ab() {}`},
	{"pred_target", `#[cfg(target(os = "linux", arch = "x86_64"))] fn a() {} #[cfg(target(os = "macos"))] fn b() {}`},
	{"pred_version", `#[cfg(version("1.0"))] fn old() {} #[cfg(version("1.999"))] fn new() {}`},
	{"pred_empty", `#[cfg(all())] fn a() {} #[cfg(any())] fn b() {} #[cfg(not(any()))] fn c() {}`},
	{"pred_name", `#[cfg(foo)] fn a() {} #[cfg(not(foo))] fn b() {} #[cfg(bar)] fn c() {}`},
	{"cfg_attr_trailing_comma", `#[cfg_attr(unix, inline,)] fn f() {}`},
	{"cfg_attr_empty", `#[cfg_attr(unix,)] fn f() {}`},
	{"multi_cfg", `#[cfg(unix)] #[cfg(windows)] fn a() {} #[cfg(unix)] #[cfg(foo)] fn b() {}`},
	{"mod_inner_cfg", `mod m { #![cfg(windows)] fn f() {} } mod n { #![cfg(unix)] fn g() {} }`},
	{"mod_inner_cfg_attr", `mod m { #![cfg_attr(unix, allow(dead_code))] fn f() {} }`},
	{"mod_outer", `#[cfg(windows)] mod w { fn f() {} } #[cfg(unix)] mod u { fn g() {} }`},
	{"impl_items", `struct S; impl S { #[cfg(windows)] fn a() {} #[cfg(unix)] fn b() {} #[cfg(windows)] const C: u8 = 1; #[cfg(unix)] const D: u8 = 2; }`},
	{"trait_items", `trait T { #[cfg(windows)] fn a(); #[cfg(unix)] fn b(); #[cfg(windows)] type A; #[cfg(unix)] type B; }`},
	{"trait_impl_items", `trait T { fn b(); } struct S; impl T for S { #[cfg(windows)] fn a() {} #[cfg(unix)] fn b() {} }`},
	{"foreign_items", `extern "C" { #[cfg(windows)] fn a(); fn b(); #[cfg(unix)] static C: u8; }`},
	{"struct_fields", `struct S { #[cfg(windows)] a: u8, b: u8, #[cfg(unix)] c: u16 }`},
	{"tuple_fields", `struct S(#[cfg(windows)] u8, u16, #[cfg(unix)] pub u32);`},
	{"enum_variants", `enum E { #[cfg(windows)] A, B, #[cfg(unix)] C(u8), #[cfg(not(unix))] D { x: u8 } }`},
	{"variant_fields", `enum E { A { #[cfg(windows)] x: u8, y: u8 }, B(#[cfg(unix)] u8, #[cfg(windows)] u16) }`},
	{"union_fields", `union U { #[cfg(windows)] a: u8, b: u16 }`},
	{"match_arms", `fn f(x: u8) -> u8 { match x { #[cfg(windows)] 0 => 1, #[cfg(unix)] 1 => 2, _ => 3 } }`},
	{"match_arm_cfg_attr", `fn f(x: u8) -> u8 { match x { #[cfg_attr(unix, allow(unused))] 1 => 2, _ => 3 } }`},
	{"fn_params", `fn f(#[cfg(windows)] a: u8, b: u8, #[cfg(unix)] c: u16) {}`},
	{"closure_params", `fn f() { let c = |#[cfg(windows)] a: u8, b: u8| b; }`},
	{"method_params", `struct S; impl S { fn m(&self, #[cfg(windows)] a: u8, #[cfg(unix)] b: u8) {} }`},
	{"generic_params", `fn f<#[cfg(windows)] T, U, #[cfg(unix)] V>() {}`},
	{"lifetime_params", `fn f<#[cfg(windows)] 'a, 'b, #[cfg(unix)] 'c>() {}`},
	{"const_params", `struct S<#[cfg(windows)] const N: usize, #[cfg(unix)] const M: usize>;`},
	{"generic_param_cfg_attr", `fn f<#[cfg_attr(unix, allow(unused))] T>() {}`},
	{"where_predicates", `trait Copy {} fn f<T, U>() where #[cfg(windows)] T: Copy, #[cfg(unix)] U: Copy, {}`},
	{"struct_expr_fields", `struct S { b: u8, c: u8 } fn f() { let s = S { #[cfg(windows)] a: 1, b: 2, #[cfg(unix)] c: 3 }; }`},
	{"struct_pat_fields", `struct S { b: u8, c: u8 } fn f(s: S) { let S { #[cfg(windows)] a, b, #[cfg(unix)] c, .. } = s; }`},
	{"stmt_let", `fn f() { #[cfg(windows)] let x = 1; #[cfg(unix)] let y = 2; }`},
	{"stmt_item", `fn f() { #[cfg(windows)] fn g() {} #[cfg(unix)] struct T; }`},
	{"stmt_expr_semi", `fn h() {} fn f() { #[cfg(windows)] g(); #[cfg(unix)] h(); }`},
	{"stmt_trailing_expr", `fn f() -> u8 { #[cfg(windows)] g(); 1 }`},
	{"array_elems", `fn f() { let a = [1, #[cfg(windows)] 2, 3, #[cfg(unix)] 4]; }`},
	{"tuple_elems", `fn f() { let a = (1, #[cfg(windows)] 2, #[cfg(unix)] 3); }`},
	{"call_args", `fn g(_: u8, _: u8) {} fn f() { g(1, #[cfg(windows)] 2, #[cfg(unix)] 3); }`},
	{"method_args", `struct S; fn f(x: S) { x.m(#[cfg(windows)] 2, #[cfg(unix)] 3); }`},
	{"block_inner_attr", `fn f() { #![cfg_attr(unix, allow(unused))] let x = 1; }`},
	{"expr_cfg_attr", `fn f() -> u8 { let x = #[cfg_attr(unix, allow(unused))] 1; x }`},
	{"field_cfg_attr", `struct S { #[cfg_attr(unix, doc = "hello")] a: u8, #[cfg_attr(windows, doc = "no")] b: u8 }`},
	{"variant_cfg_attr", `enum E { #[cfg_attr(unix, doc = "x")] A, #[cfg_attr(windows, allow(dead_code))] B }`},
	{"use_items", `mod c { pub fn d() {} } #[cfg(windows)] use a::b; #[cfg(unix)] use c::d;`},
	{"const_static", `#[cfg(windows)] const A: u8 = 1; #[cfg(unix)] static B: u8 = 2;`},
	{"type_alias", `#[cfg(windows)] type A = u8; #[cfg(unix)] type B = u16;`},
	{"macro_rules_cfg", `#[cfg(windows)] macro_rules! m { () => {} } #[cfg(unix)] macro_rules! m { () => { fn made() {} } } m!();`},
	{"mac_item_cfg", `macro_rules! m { () => { fn made() {} } } #[cfg(windows)] m!(); #[cfg(unix)] m!();`},
	{"mac_stmt_cfg", `macro_rules! m { () => { let _z = 1; } } fn f() { #[cfg(windows)] m!(); #[cfg(unix)] m!(); }`},
	{"crate_cfg_attr", `#![cfg_attr(unix, allow(dead_code))] fn f() {}`},
	{"extern_block_whole", `#[cfg(windows)] extern "C" { fn a(); } #[cfg(unix)] extern "C" { fn b(); }`},
	{"impl_whole", `struct S; #[cfg(windows)] impl S {} #[cfg(unix)] impl S { fn a() {} }`},
	{"trait_whole", `#[cfg(windows)] trait A {} #[cfg(unix)] trait B {}`},
	{"doc_and_cfg", "/// docs\n#[cfg(windows)]\nfn a() {}\n/// more\n#[cfg(unix)]\nfn b() {}"},
	{"cfg_attr_doc", `#[cfg_attr(unix, doc = "on unix")] fn f() {}`},
	{"cfg_attr_inner_order", `#[inline] #[cfg_attr(unix, cold)] #[allow(dead_code)] fn f() {}`},
	{"let_else", `enum Option<T> { Some(T), None } use Option::Some; fn f(x: Option<u8>) { #[cfg(unix)] let Some(y) = x else { return; }; }`},
	{"closure_body_stmt", `fn f() { let c = || { #[cfg(windows)] let a = 1; 2 }; }`},
	{"nested_mods", `mod a { #[cfg(unix)] pub mod b { #[cfg(windows)] pub fn c() {} pub fn d() {} } }`},
	{"assoc_type_impl", `trait T { type A; } struct S; impl T for S { #[cfg(unix)] type A = u8; #[cfg(windows)] type A = u16; }`},
	{"enum_disr", `enum E { #[cfg(unix)] A = 1, #[cfg(windows)] B = 2, C = 3 }`},
	{"expr_metavar_cfg_attr", `macro_rules! m { ($e:expr) => { #[cfg_attr($e, inline)] fn f() {} #[cfg_attr(not($e), cold)] fn g() {} } } m!(any(true, unix));`},
	{"expr_metavar_cfg", `macro_rules! m { ($e:expr) => { #[cfg($e)] fn yes() {} #[cfg(not($e))] fn no() {} } } m!(all(unix, foo));`},
	{"cfg_trailing_comma", `#[cfg(unix,)] fn f() {}`},
	{"cfg_attr_cfg_attr_chain", `#[cfg_attr(all(), cfg_attr(any(), inline), cold)] fn f() {}`},
}

func TestCfgTable(t *testing.T) {
	if len(cfgCases) < 60 {
		t.Fatalf("only %d cfg cases", len(cfgCases))
	}
	for _, c := range cfgCases {
		t.Run(c.name, func(t *testing.T) {
			src := noCore + c.src + "\n"
			golden := filepath.Join("testdata/cfg", c.name+".expanded")
			if *update {
				dir := t.TempDir()
				f := filepath.Join(dir, "lib.rs")
				writeTree(t, dir, map[string]string{"lib.rs": src})
				os.MkdirAll("testdata/cfg", 0o755)
				if err := os.WriteFile(golden, []byte(rustcExpanded(t, f, "2021")), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Skip("no golden (run with -update)")
			}
			got, _, _, err := expandSource(t, src, nil)
			if err != nil {
				t.Fatalf("expand: %v", err)
			}
			if got != string(want) {
				t.Errorf("mismatch with rustc: %s\n--- got:\n%s", diffLines(string(want), got), got)
			}
		})
	}
}
