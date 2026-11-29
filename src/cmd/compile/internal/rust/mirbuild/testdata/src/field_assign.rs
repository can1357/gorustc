// golden: field_assign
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
pub struct P2 {
    pub a: i32,
    pub d: D,
}
#[inline(never)]
pub fn field_assign(mut p: P2) -> i32 {
    p.a = 1;
    p.d = mk();
    p.d.0 = 2;
    p.a
}
