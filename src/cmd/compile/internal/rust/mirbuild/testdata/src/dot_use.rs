// golden: dot_use
#![feature(ergonomic_clones)]
#![allow(incomplete_features)]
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
use std::clone::UseCloned;
#[derive(Clone)]
pub struct U(pub i32);
impl UseCloned for U {}
#[inline(never)]
pub fn dot_use(x: U) -> (U, U) {
    let y = x.use;
    (x, y)
}
