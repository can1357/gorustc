#![allow(unused)]
pub struct S(i32);
impl Drop for S { fn drop(&mut self) {} }
#[repr(packed)]
pub struct Pk { a: u8, s: S }
pub fn packed(p: Pk) { }
pub fn packed_field(mut p: Pk) { p.s = S(3); }
pub struct W { b: Box<(i32, S)> }
pub fn box_deref(b: Box<i32>) -> i32 { *b + 1 }
pub fn box_field(w: &mut W) -> i32 { (*w.b).0 }
pub fn deref_chain(r: &&mut (i32, i32)) -> i32 { r.1 }
pub fn deref_box_ref(b: &Box<S>) -> i32 { (**b).0 }
pub const fn uninit_c(s: S) -> S { let t = s; t }
pub const fn uninit_opt(x: Option<S>) -> Option<S> { let y = x; y }
fn main() {}
