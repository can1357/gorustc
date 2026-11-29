enum E { A(i32, i32), B }
fn f(e: E) -> i32 {
    let E::A(x, y) = e else {
        return -1;
    };
    x + y
}
