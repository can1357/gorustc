#![feature(never_patterns, deref_patterns, guard_patterns)]
enum Void {}
fn f(x: Result<i32, Void>) -> i32 {
    match x { Ok(v) => v, Err(!) }
}
fn g(b: Box<i32>) -> i32 {
    match b { deref!(0) => 0, _ => 1 }
}
fn h(x: i32) -> i32 {
    match x { (y if y > 0) => y, _ => 0 }
}
