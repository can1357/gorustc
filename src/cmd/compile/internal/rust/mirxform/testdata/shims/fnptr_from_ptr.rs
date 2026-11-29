#![feature(fn_static)]
use std::ops::FnPtr;
pub fn main(f: fn(i32) -> i32) -> fn(i32) -> i32 { unsafe { <fn(i32) -> i32 as FnPtr>::from_ptr(f.as_ptr()) } }
