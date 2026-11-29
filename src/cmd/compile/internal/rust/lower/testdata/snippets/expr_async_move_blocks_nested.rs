async fn f() -> i32 {
    let a = async move { async { 1 }.await + 1 };
    a.await
}
