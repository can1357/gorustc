fn f(x: i32) -> i32 {
    if x == 0 { return 1; }
    let _ = loop { break return 2; };
    return x
}
fn g() { return; }
fn h(x: bool) -> i32 { if x { return 1 } 2 }
