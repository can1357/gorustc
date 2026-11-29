fn f(x: Option<i32>) -> i32 {
    match x {
        Some(v) => {
            let w = v * 2;
            w + 1
        }
        None => {
            0
        }
    }
}
fn g(x: i32) {
    match x { _ => {} }
    match x {
        1 => (),
        _ => unsafe {},
    }
}
