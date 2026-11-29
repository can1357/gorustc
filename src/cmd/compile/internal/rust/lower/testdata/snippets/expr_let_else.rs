fn f(x: Option<i32>) -> i32 {
    let Some(y) = x else { return 0 };
    let Some(z) = x else {
        panic!()
    };
    let (a, b) = (1, 2) else { unreachable!() };
    y + z
}
