fn diverge() -> ! { loop {} }
fn f(x: bool) -> i32 {
    let y: i32 = if x { diverge() } else { 1 };
    y
}
fn g() -> ! { panic!("x") }
