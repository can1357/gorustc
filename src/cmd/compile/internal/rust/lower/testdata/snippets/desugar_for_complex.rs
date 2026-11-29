fn f(v: Vec<(i32, String)>) {
    for (n, s) in v.into_iter().rev() {
        if n == 0 { continue; }
        let _ = s;
    }
    for &x in [1, 2, 3].iter() { let _ = x; }
}
