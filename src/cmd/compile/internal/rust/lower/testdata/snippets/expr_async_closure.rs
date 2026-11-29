async fn h() {
    let c = async || 1;
    let d = async move |x: i32| x + 1;
    let e = || async { 2 };
    c().await;
}
