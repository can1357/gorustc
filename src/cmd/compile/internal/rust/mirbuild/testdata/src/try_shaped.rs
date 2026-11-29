// golden: try_shaped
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
pub enum Flow {
    Continue(i32),
    Break(i32),
}
#[inline(never)]
pub fn try_shaped(f: Flow) -> i32 {
    let v = match f {
        Flow::Continue(v) => v,
        Flow::Break(b) => return b,
    };
    v ^ 1
}
