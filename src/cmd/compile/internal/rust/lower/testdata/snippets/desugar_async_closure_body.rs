async fn run<F: AsyncFn(i32) -> i32>(f: F) -> i32 { f(1).await }
async fn g() -> i32 {
    run(async |x| x + 1).await
}
