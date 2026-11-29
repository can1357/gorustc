// golden: match_guard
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
pub fn match_guard(o: Opt) -> i32 {
    match o {
        Opt::Some(n) if n > 0 => n,
        Opt::Some(_) => 1,
        Opt::None => 0,
    }
}
