enum E { A(i32), B(i32), C }
fn f(e: E, x: Option<Option<i32>>) -> i32 {
    let (E::A(n) | E::B(n)) = e else { return 0 };
    match x {
        Some(Some(1 | 2)) | None => 1,
        Some(Some(v @ (3 | 4))) => v,
        Some(_) => 0,
    }
}
