fn f(v: &[i32]) -> i32 {
    let mut s = 0;
    for i in 0..10 {
        s += i;
    }
    for x in v {
        s += *x;
    }
    'a: for i in 0..3 {
        for j in 0..3 {
            if i == j { continue 'a; }
            if j > 2 { break 'a; }
        }
    }
    for _ in 0..=2 { }
    for (i, x) in v.iter().enumerate() { s += i as i32 * x; }
    s
}
