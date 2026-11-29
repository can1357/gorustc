#[derive(PartialEq)]
struct P { x: i32 }
fn f(p: P) -> bool {
    if p == (P { x: 1 }) { return true; }
    match (P { x: 2 }) { P { x } => x == 2 }
}
