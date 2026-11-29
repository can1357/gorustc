enum E { A, B(i32), C { x: i32, y: i32 } }
fn f(e: E) -> i32 {
    match e {
        E::A => 0,
        E::B(n) if n > 0 => n,
        E::B(n @ 1..=5) => n,
        E::B(_) => 1,
        E::C { x, y: 0 } => x,
        E::C { x, .. } => { let z = x; z }
    }
}
fn g(x: i32) -> &'static str {
    match x {
        0 | 1 => "small",
        2..=9 => "digit",
        i32::MIN..=-1 => "neg",
        _ => unsafe { "big" }
    }
}
