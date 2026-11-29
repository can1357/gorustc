#![feature(core_intrinsics, const_eval_select)]
#![allow(internal_features)]
use std::intrinsics::const_eval_select;
const fn ct(x: u32, y: bool) -> u32 { if y { x } else { 0 } }
fn rt(x: u32, y: bool) -> u32 { if y { x } else { 1 } }
pub const fn f(x: u32, y: bool) -> u32 {
    const_eval_select((x, y), ct, rt)
}
pub const fn g(t: (u32, bool)) -> u32 {
    const_eval_select(t, ct, rt)
}
