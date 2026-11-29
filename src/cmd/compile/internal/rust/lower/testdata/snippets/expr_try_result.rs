fn parse(s: &str) -> Result<i32, ()> { Err(()) }
fn f(s: &str) -> Result<i32, ()> {
    let a = parse(s)?;
    let b = parse(s)? + parse(s)?;
    Ok(a + b)
}
fn g(x: Option<i32>) -> Option<i32> {
    let y = x?;
    Some(y + x?)
}
