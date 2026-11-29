fn f(x: impl Into<Vec<u8>>, y: Option<impl Clone>) -> Vec<impl Copy> { vec![1] }
fn g(f: impl Fn(i32) -> i32, h: impl FnMut(&str), k: impl FnOnce() -> String) {}
