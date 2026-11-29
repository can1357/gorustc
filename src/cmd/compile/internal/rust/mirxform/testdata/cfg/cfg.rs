#![feature(rustc_attrs)]
#![allow(unused)]
pub struct D(i32);
impl Drop for D { fn drop(&mut self) {} }
#[inline(never)] pub fn g(x: i32) -> i32 { x + 1 }
#[rustc_nounwind] #[inline(never)] pub fn nw(x: i32) -> i32 { x }
extern "C" { fn cfun(x: i32) -> i32; }
extern "C-unwind" { fn cufun(x: i32) -> i32; }

pub fn chain(b: bool) -> i32 {
    let x = if b { g(1) } else { g(2) };
    loop { if x > 3 { break; } }
    x
}
pub fn with_drop(b: bool) -> i32 {
    let d = D(1);
    let r = g(d.0);
    if b { return r; }
    r + 1
}
pub extern "C" fn ext(x: i32) -> i32 { g(x) }
pub fn calls(x: i32) -> i32 { unsafe { nw(x) + cfun(x) + cufun(x) } }
pub fn calls_drop(x: i32) -> i32 { let d = D(x); unsafe { cufun(x) + nw(d.0) } }
pub fn fptr(f: fn(i32) -> i32, x: i32) -> i32 { let d = D(x); f(d.0) }
pub fn zst(x: i32) -> i32 { let u = (); let p = std::marker::PhantomData::<i32>; let y = u; let t = ((), p); x }
pub fn gen_drop<T>(t: T) -> i32 { let x = (1, 2); drop(t); x.0 }
pub fn unused_locals(x: i32) -> i32 { let a = x + 1; let b = a * 2; let c = (x, b); x }
pub fn switch(x: i32) -> i32 { match x { 0 => 1, 1 => 1, _ => 1 } }
