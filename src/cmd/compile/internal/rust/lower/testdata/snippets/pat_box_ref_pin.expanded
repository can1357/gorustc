#![feature(prelude_import)]
#![feature(box_patterns)]
extern crate std;
#[prelude_import]
use std::prelude::rust_2024::*;
fn f(b: Box<(i32, i32)>) -> i32 { let deref!((x, y)) = b; x + y }
