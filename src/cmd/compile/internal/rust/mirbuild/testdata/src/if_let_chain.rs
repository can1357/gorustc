// golden: if_let_chain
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
pub enum Opt {
    None,
    Some(i32),
}
#[inline(never)]
pub fn if_let_chain(a: Opt, b: Opt) -> i32 {
    if let Opt::Some(x) = a
        && let Opt::Some(y) = b
        && x > y
    {
        x
    } else {
        0
    }
}
