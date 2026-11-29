fn f(a: Option<i32>, b: Option<i32>) -> i32 {
    if let Some(x) = a { x } else { 0 }
}
fn g(a: Option<i32>, b: Option<i32>) -> i32 {
    if let Some(x) = a && x > 0 && let Some(y) = b { x + y } else if let None = a { 1 } else { 2 }
}
