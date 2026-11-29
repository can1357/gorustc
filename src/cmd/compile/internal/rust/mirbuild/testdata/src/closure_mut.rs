// golden: closure_mut closure_mut-{closure#0}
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
pub fn call_mut<F: FnMut()>(mut f: F) {
    f()
}
#[inline(never)]
pub fn closure_mut() -> i32 {
    let mut n = 0;
    call_mut(|| n += 1);
    n
}
