#![feature(contracts)]
#![allow(incomplete_features)]
#[core::contracts::requires(x > 0)]
#[core::contracts::ensures(|ret: &i32| *ret > x)]
fn inc(x: i32) -> i32 {
    if x > 100 { return x * 2; }
    x + 1
}
#[core::contracts::ensures(|r: &Option<u8>| r.is_some())]
fn q(v: Option<u8>) -> Option<u8> {
    let w = v?;
    Some(w)
}
#[core::contracts::requires(n != 0)]
fn only_pre(n: u32) -> u32 { 10 / n }
