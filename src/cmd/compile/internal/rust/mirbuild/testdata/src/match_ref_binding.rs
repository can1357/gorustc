// golden: match_ref_binding
#![allow(unused)]
pub struct D(pub i32);
impl Drop for D {
    fn drop(&mut self) {}
}
#[inline(never)]
pub fn mk() -> D {
    D(0)
}
#[inline(never)]
pub fn use_d(_d: D) {}
#[inline(never)]
pub fn id(x: i32) -> i32 {
    x
}
#[inline(never)]
pub fn cond() -> bool {
    true
}
pub struct S {
    pub a: i32,
    pub b: bool,
}
#[inline(never)]
pub fn match_ref_binding(s: &S) -> i32 {
    match *s {
        S { ref a, .. } => *a,
    }
}
