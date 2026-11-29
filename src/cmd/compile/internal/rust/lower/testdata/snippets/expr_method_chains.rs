fn f(v: Vec<i32>) -> i32 {
    v.iter().map(|x| x * 2).filter(|x| *x > 3).fold(0, |a, b| a + b) + v.iter().copied().max().unwrap_or(0) + v.len() as i32
}
