fn f(x: Option<i32>) -> Option<i32> {
    let c = |y: Option<i32>| -> Option<i32> { Some(y? + 1) };
    c(x)
}
