fn b<F: FnMut(i32) -> i32>(mut f: F) -> i32 { f(1) }
pub fn main(f: fn(i32) -> i32) -> i32 { b(f) }
