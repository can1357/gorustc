fn f(a: Option<i32>, b: bool) -> i32 {
    if b && let Some(x) = a { x } else if let Some(y) = a && y > 1 { y } else { 0 }
}
