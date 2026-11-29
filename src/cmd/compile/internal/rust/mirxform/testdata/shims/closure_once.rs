fn a<F: FnOnce(i32) -> i32>(f: F) -> i32 { f(1) }
pub fn main(mut n: i32) -> i32 { let c = |x: i32| { n += x; n }; a(c) }
