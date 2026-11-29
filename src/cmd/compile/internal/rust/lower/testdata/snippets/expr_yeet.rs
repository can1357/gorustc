#![feature(yeet_expr)]
fn f(x: i32) -> Result<i32, i32> {
    if x < 0 { do yeet x; }
    Ok(x)
}
