struct S {
    #[allow(dead_code)]
    a: i32,
}
enum E {
    #[allow(dead_code)]
    V,
}
fn f(#[allow(unused)] x: i32) -> i32 {
    #[allow(unused)]
    let y = 1;
    #[allow(unused_parens)]
    (x)
}
