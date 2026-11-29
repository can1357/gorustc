// golden: method_autoref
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
pub struct S {
    pub a: i32,
    pub b: bool,
}
impl S {
    #[inline(never)]
    pub fn get(&self) -> i32 {
        self.a
    }
}
#[inline(never)]
pub fn method_autoref(s: S) -> i32 {
    s.get()
}
