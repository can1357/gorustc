fn f(x: Option<i32>) -> bool {
    let v = vec![1, 2, 3];
    let w = vec![0u8; 16];
    let e: Vec<i32> = vec![];
    matches!(x, Some(1..=5)) && matches!(x, Some(n) if n > 0)
}
