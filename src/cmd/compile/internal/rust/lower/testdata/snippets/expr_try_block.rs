#![feature(try_blocks)]
// edition: 2021
fn f(x: Option<i32>) -> Option<i32> {
    let r: Option<i32> = try { x? + 1 };
    r
}
