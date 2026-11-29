#![feature(const_precise_live_drops)]
#![allow(unused)]
pub struct S(i32);
impl Drop for S { fn drop(&mut self) {} }
pub const fn unwrap_or_zero(x: Option<S>) -> i32 { match x { Some(s) => { std::mem::forget(s); 1 } None => 0 } }
pub const fn moved(s: (S, i32)) -> S { s.0 }
