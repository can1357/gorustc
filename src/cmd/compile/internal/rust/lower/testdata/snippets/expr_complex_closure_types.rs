fn apply<F>(f: F) -> i32 where F: Fn(&dyn Fn(i32) -> i32) -> i32 { f(&|x| x) }
fn g() -> i32 { apply(|h| h(1) + h(2)) }
