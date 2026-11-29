#![feature(trivial_bounds)]
#![allow(trivial_bounds)]
pub struct S(u32);
pub fn imp(x: u32, s: S) -> u32 where S: Copy {
    let t = s;
    let u = s;
    t.0 + u.0 + x
}
pub fn ok(x: u32) -> u32 where u32: Copy {
    x + 1
}
