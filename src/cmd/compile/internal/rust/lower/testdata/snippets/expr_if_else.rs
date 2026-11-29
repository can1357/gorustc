fn f(x: i32) -> i32 {
    if x > 0 { 1 } else if x < 0 { -1 } else { 0 }
}
fn g(x: i32) {
    if x == 1 {
        let y = 2;
    }
    if x == 2 { } else { }
    let z = if x > 3 { 4 } else { 5 };
}
