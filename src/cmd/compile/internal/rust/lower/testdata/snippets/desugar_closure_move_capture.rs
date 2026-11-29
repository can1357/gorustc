fn f() -> impl FnMut() -> i32 {
    let mut count = 0;
    move || { count += 1; count }
}
