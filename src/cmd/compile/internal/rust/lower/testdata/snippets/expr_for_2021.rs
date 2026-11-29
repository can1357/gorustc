// edition: 2021
fn f(v: &[i32]) -> i32 {
    let mut s = 0;
    for i in 0..10 {
        s += i;
    }
    for x in v {
        s += *x;
    }
    s
}
