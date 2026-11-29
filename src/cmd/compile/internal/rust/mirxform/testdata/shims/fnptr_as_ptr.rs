#![feature(fn_static)]
use std::ops::FnPtr;
pub fn main(f: fn(i32) -> i32) -> usize { f.addr() }
