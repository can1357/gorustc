use std::future::Future;
fn f() -> impl Future<Output = i32> {
    async { 1 }
}
fn g(x: i32) -> impl Future<Output = i32> {
    async move { x + f().await }
}
