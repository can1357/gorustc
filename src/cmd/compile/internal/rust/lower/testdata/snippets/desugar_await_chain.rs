async fn a() -> Option<i32> { Some(1) }
async fn b() -> Option<i32> {
    let x = a().await?;
    let y = async { 2 }.await;
    Some(x + y)
}
