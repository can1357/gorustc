#![allow(unused, irrefutable_let_patterns, dropping_references, unused_must_use)]
#![feature(super_let)]
use std::pin::pin;
struct D(&'static str);
impl Drop for D { fn drop(&mut self) { println!("  drop {}", self.0); } }
impl D { fn len(&self) -> usize { 1 } }
fn t(n: &'static str) -> D { D(n) }
fn g(_: &D) -> i32 { 0 }
fn f(_: &D) -> bool { true }
fn ff(_: &D) -> bool { false }
fn opt(_: &D) -> Option<i32> { Some(1) }
fn optc(_: &D, c: bool) -> Option<i32> { if c { Some(1) } else { None } }
fn id(d: &D) -> &D { d }
fn m(s: &str) { println!("  {s}"); }
struct S<'a> { a: &'a D }
struct W { field: D }
fn tw() -> W { W { field: D("w") } }

fn c01() { g(&t("t")); m("next"); }
fn c02() { let _x = g(&t("t")); m("next"); }
fn c03() { let _x = &t("t"); m("next"); }
fn c04() { let _x = (&t("t"),); m("next"); }
fn c05() { let _x = S { a: &t("t") }; m("next"); }
fn c06() { let _x = [&t("t")]; m("next"); }
fn c07() { let _x = Some(&t("t")); m("next"); }
fn c08() { let _x = { &t("t") }; m("next"); }
fn c09(c: bool) { let _x = if c { &t("t") } else { &t("u") }; m("next"); }
fn c10() { let _x = match 0 { _ => &t("t") }; m("next"); }
fn c11() { let _x = &tw().field; m("next"); }
fn c12() { let _x = &*id(&t("t")); m("next"); }
fn c13() { let ref _x = t("t"); m("next"); }
fn c14() { let (ref _x, _) = (t("t"), 1); m("next"); }
fn c15() { let _x = t("t").len(); m("next"); }
fn c16() -> i32 { let _l = D("local"); g(&t("t")) }
fn c17() { let _v = { let _l = D("local"); g(&t("t")) }; m("next"); }
fn c18() { if f(&t("t")) { m("then"); } }
fn c19(c: bool) { if let Some(_) = optc(&t("t"), c) { m("then"); } else { m("else"); } m("after"); }
fn c20() { let mut n = 0; while { n += 1; n < 2 } && f(&t("t")) { m("body"); } }
fn c21() { match g(&t("t")) { _ => m("arm") } m("next"); }
fn c22() { match 0 { _ if f(&t("t")) => m("arm"), _ => {} } m("next"); }
fn c23() { match 0 { _ if let Some(_) = opt(&t("t")) => m("arm"), _ => {} } m("next"); }
fn c24() { f(&t("t")) && { m("rhs"); true }; m("next"); }
fn c25() { if f(&t("t")) && let Some(_) = opt(&t("u")) { m("then"); } m("next"); }
fn c26() { let _p = pin!(t("t")); m("next"); }
fn c27() { g(&*pin!(t("t"))); m("next"); }
fn c28() { let _x = &t("t") as &D; m("next"); }
fn c29() { let c = || g(&t("t")); c(); m("next"); }
fn c30() { let mut x = 0; x = g(&t("t")); m("next"); }
fn c31() { let Some(_v) = opt(&t("t")) else { return }; m("next"); }
fn c32() { let _x = &{ t("t") }; m("next"); }
fn c33() { if let Some(_) = opt(&t("t")) { m("then"); } m("after"); }
fn c34() { let _x = { let _l = D("local"); &t("t") }; m("next"); }
fn c35() { ff(&t("t")) || { m("rhs"); true }; m("next"); }
fn c36() { let _v = loop { break g(&t("t")); }; m("next"); }

fn main() {
    macro_rules! run { ($($n:ident $( ($a:expr) )?),*) => { $( println!("{}", stringify!($n)); $n($($a)?); )* } }
    run!(c01, c02, c03, c04, c05, c06, c07, c08, c09(true), c10, c11, c12, c13, c14, c15, c16, c17, c18, c19(true), c19(false), c20, c21, c22, c23, c24, c25, c26, c27, c28, c29, c30, c31, c32, c33, c34, c35, c36);
}
