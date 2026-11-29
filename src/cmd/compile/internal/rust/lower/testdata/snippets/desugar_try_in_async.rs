async fn f(x: Result<i32, String>) -> Result<i32, String> {
    let y = x?;
    Ok(y)
}
