// golden: casts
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
#[inline(never)]
pub fn casts(a: i32, f: f64, c: char, b: bool) -> (i64, u8, f32, u32, i32) {
    (a as i64, f as u8, a as f32, c as u32, b as i32)
}
