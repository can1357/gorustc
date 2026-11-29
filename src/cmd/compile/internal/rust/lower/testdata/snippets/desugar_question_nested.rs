fn f(x: Option<Option<i32>>) -> Option<i32> {
    let y = x??;
    Some(y)
}
fn g(r: Result<Result<i32, u8>, u8>) -> Result<i32, u8> { r? }
