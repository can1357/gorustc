#![allow(unused)]
pub struct S { pub a: i32, pub b: u8 }
pub enum E { A(u8), B { x: i64 }, C }
pub struct D(pub i32);
impl Drop for D { fn drop(&mut self) {} }

pub fn f01_add(a: i32, b: i32) -> i32 { a + b }
pub fn f03_sub_mul(a: i64, b: i64) -> i64 { a * b - 1 }
pub fn f04_div(a: i32, b: i32) -> i32 { a / b }
pub fn f05_rem(a: u8, b: u8) -> u8 { a % b }
pub fn f06_shl(a: u32, b: u32) -> u32 { a << b }
pub fn f07_neg(a: i32) -> i32 { -a }
pub fn f08_not(a: bool) -> bool { !a }
pub fn f09_cmp(a: u32, b: u32) -> bool { a < b && b != 3 }
pub fn f10_if(a: i32) -> i32 { if a > 0 { 1 } else { 2 } }
pub fn f11_loop(n: u32) -> u32 { let mut i = 0; while i < n { i += 1; } i }
pub fn f12_index(v: &[u32], i: usize) -> u32 { v[i] }
pub fn f13_array(i: usize) -> i32 { let a = [1, 2, 3]; a[i] }
pub fn f14_repeat() -> [u8; 4] { [7; 4] }
pub fn f15_tuple(a: i32) -> (i32, bool) { (a, true) }
pub fn f16_struct(a: i32) -> S { S { a, b: 1 } }
pub fn f17_field(s: &S) -> u8 { s.b }
pub fn f18_match(e: &E) -> i64 { match e { E::A(x) => *x as i64, E::B { x } => *x, E::C => 0 } }
pub fn f19_enum_ctor(x: u8) -> E { E::A(x) }
pub fn f20_str() -> &'static str { "hi\n" }
pub fn f21_cast(a: u8) -> i64 { a as i64 }
pub fn f22_ptr(a: &mut i32) -> *const i32 { a as *const i32 }
pub fn f23_drop(d: D) -> i32 { let x = d; x.0 }
pub fn f24_call(a: i32) -> i32 { f01_add(a, 1) }
pub fn f25_call_cleanup(d: D) -> i32 { f07_neg(d.0) }
pub fn f26_char(c: char) -> u32 { c as u32 }
pub fn f27_float(a: f64) -> f64 { a * 2.5 }
pub fn f28_unit() {}
pub fn f29_none() -> Option<u8> { None }
pub fn f30_assign_field(a: &mut S) { a.a = 5; }
pub fn f31_slice_pat(v: &[u8]) -> u8 { match v { [x, .., y] => *x + *y, _ => 0 } }
