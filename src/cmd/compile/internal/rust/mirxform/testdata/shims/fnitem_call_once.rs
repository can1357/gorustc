fn a<F: FnOnce(i32) -> i32>(f: F) -> i32 { f(1) }
fn foo(x: i32) -> i32 { x }
pub fn m() -> i32 { a(foo) }
