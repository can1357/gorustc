#![allow(unused)]
use std::ops::{Add, Deref};
pub struct P { x: i32 }
impl P { fn get(&self) -> i32 { 0 } }
pub struct W(i32);
impl Deref for W { type Target = i32; fn deref(&self) -> &i32 { &self.0 } }
#[derive(Clone, Copy)] pub struct V(i32);
impl Add for V { type Output = V; fn add(self, o: V) -> V { o } }
pub struct S { a: i32, b: i32 }
pub enum E { A(i32), B }
pub enum C { X, Y = 5, Z }
fn takes(x: &i32) -> i32 { 0 }

fn arith(a: i32, b: i32) -> i32 { let c = a + b * 2; c - a / b }
fn method(p: P) -> i32 { p.get() }
fn derefc(w: &W) -> i32 { takes(w) }
fn clo(a: i32, b: i32) -> i32 { let c1 = || a + 1; let c2 = move || b; c1() + c2() }
fn fru(s: S) -> S { S { a: 1, ..s } }
fn mt(x: E) -> i32 { match x { E::A(n @ 1..=5) | E::A(n @ 10..) if n != 7 => n, E::A(_) => 0, E::B => -1 } }
fn ifl(x: Option<i32>, y: bool) -> i32 { if let Some(v) = x && y { v } else { 0 } }
fn lp() -> i32 { let mut i = 0; 'outer: loop { i += 1; if i > 3 { break 'outer i * 2; } } }
fn idx(a: [i32; 3], s: &[i32]) -> i32 { let x = a[1]; match s { [first, .., last] => *first + *last + x, _ => 0 } }
fn lits(s: &str) -> i32 { let b = b"ab"; let f = 1.5f64; let g = -2.5f32; let c = 'x'; let n = -7i8; match s { "hi" => 1, _ => 0 } }
fn casts(x: i32, p: &[u8; 4]) -> u8 { let a = x as u8; let b = x as f64; let c = p as *const u8; let d = C::Z as isize; let f = takes as fn(&i32) -> i32; let g = p as &[u8]; a }
fn ov(a: V, b: V, x: bool) -> V { let y: i32 = if x { 1 } else { return b }; a + b }
fn main() {}
