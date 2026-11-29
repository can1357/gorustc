// golden: closure_by_move closure_by_move-{closure#0}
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
pub fn call0<F: Fn() -> i32>(f: F) -> i32 {
    f()
}
#[inline(never)]
pub fn closure_by_move(p: P2) -> i32 {
    call0(move || p.a)
}
