fn f() -> i32 {
    let c = |x: i32| { if x > 0 { return x; } 0 };
    c(1)
}
