#![feature(rustc_attrs)]
pub struct D(pub u32);
impl Drop for D { #[inline(never)] fn drop(&mut self) { sink(self.0) } }
#[inline(never)]
pub fn sink(_x: u32) {}

#[inline]
fn with_drop(d: D) -> u32 { let x = d.0; sink(x); x }
pub fn drops(d: D) -> u32 { with_drop(d) }

#[inline]
pub fn f(n: u32) -> u32 { if n > 0 { g(n - 1) } else { 0 } }
#[inline]
pub fn g(n: u32) -> u32 { f(n) }

#[track_caller]
#[inline(never)]
pub fn tc_inner(a: u32) -> u32 { a }
#[track_caller]
#[inline]
fn tc(a: u32) -> u32 { tc_inner(a).wrapping_mul(3) }
pub fn track(x: u32) -> u32 { tc(x) }

#[inline]
fn call<F: Fn(u32) -> u32>(f: &F, a: u32) -> u32 { f(a) }
pub fn clo(x: u32) -> u32 { let f = |a: u32| a ^ x; call(&f, 3) }

#[rustc_force_inline]
fn forced(a: u32) -> u32 { sink(a); sink(a); sink(a); sink(a); sink(a); sink(a); sink(a); sink(a); a }
pub fn force(x: u32) -> u32 { forced(x) }

#[inline]
fn prom() -> &'static [u32; 3] { &[1, 2, 3] }
pub fn promoted() -> u32 { prom()[1] }
