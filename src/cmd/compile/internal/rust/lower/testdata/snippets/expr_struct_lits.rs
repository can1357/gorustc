#[derive(Default)]
struct S { a: i32, b: i32, c: u8 }
struct T(i32, u8);
struct U;
enum E { V { x: i32 }, W(i32), Z }
impl S {
    fn new(a: i32) -> Self { Self { a, b: 0, c: 0 } }
}
fn f(b: i32) {
    let s1 = S { a: 1, b, c: 2 };
    let s2 = S { a: 1, ..Default::default() };
    let s3 = S { ..s1 };
    let t = T(1, 2);
    let t2 = T { 0: 1, 1: 2 };
    let u = U;
    let e1 = E::V { x: 1 };
    let e2 = E::W(2);
    let e3 = E::Z;
}
