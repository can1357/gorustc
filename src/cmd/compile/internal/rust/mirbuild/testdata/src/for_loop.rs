// golden: for_loop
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
pub struct Counter {
    pub n: i32,
}
impl Iterator for Counter {
    type Item = i32;
    fn next(&mut self) -> Option<i32> {
        None
    }
}
#[inline(never)]
pub fn for_loop() -> i32 {
    let mut s = 0;
    for x in (Counter { n: 0 }) {
        s ^= x;
    }
    s
}
