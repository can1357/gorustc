#![feature(box_patterns)]
fn f(b: Box<(i32, i32)>) -> i32 {
    let box (x, y) = b;
    x + y
}
