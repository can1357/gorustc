fn c<F: Fn(i32, u8) -> i32>(f: F) -> i32 { f(1, 2) }
pub fn main(f: fn(i32, u8) -> i32) -> i32 { c(f) }
