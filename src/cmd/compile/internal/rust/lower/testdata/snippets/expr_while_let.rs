fn f(mut v: Option<i32>) {
    while let Some(x) = v {
        if x > 10 { v = None; } else { v = Some(x + 1); }
    }
    while let Some(x) = v && x > 0 {
        v = None;
    }
}
