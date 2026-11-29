// golden: fru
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
pub struct S3 {
    pub a: i32,
    pub b: i32,
    pub c: i32,
}
#[inline(never)]
pub fn fru(s: S3) -> S3 {
    S3 { b: 1, ..s }
}
