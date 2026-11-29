fn f(v: &[i32]) -> i32 {
    match v {
        [] => 0,
        [x] => *x,
        [a, b] => a + b,
        [first, .., last] => first + last,
    }
}
fn g(a: [i32; 4]) -> i32 {
    let [x, rest @ ..] = a;
    let [.., y] = a;
    let [p, q, ..] = a;
    match &a[..] { [head, tail @ ..] => *head, [] => 0 }
}
