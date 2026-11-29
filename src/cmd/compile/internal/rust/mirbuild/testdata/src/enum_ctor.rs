// golden: enum_ctor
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
pub enum E {
    A,
    B(i32),
    C { x: i32, y: i32 },
}
#[inline(never)]
pub fn enum_ctor(a: i32) -> (E, E, E, D) {
    (E::A, E::B(a), E::C { y: 2, x: a }, D(a))
}
