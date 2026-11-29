// leading comment
fn f(x: i32) -> i32 {
    // inside
    let y = x; // trailing
    /* block */
    let z = /* inline */ y + 1;
    z // tail
}
/// documented
fn g() {}
/* final */
