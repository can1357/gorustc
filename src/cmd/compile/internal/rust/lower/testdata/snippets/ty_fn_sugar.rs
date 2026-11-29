fn f(a: Box<dyn Fn(u8) -> u8>, b: &dyn FnMut(), c: Box<dyn FnOnce(i32, i32) -> (i32, i32)>) {}
fn g<F>(f: F) where F: Fn(&str) -> usize {}
fn h<F: FnOnce() -> R, R>(f: F) -> R { f() }
