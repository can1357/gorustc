// edition: 2021
struct S { a: String, b: String }
fn f(s: S) -> impl FnOnce() -> String { move || s.a }
