fn a<F: FnOnce(i32) -> i32>(f: F) -> i32 { f(1) }
pub fn main(f: fn(i32) -> i32) -> i32 { a(f) }
