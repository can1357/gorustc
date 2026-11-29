fn g(a: i32, b: i32) -> i32 { a + b }
struct S { f: fn(i32) -> i32 }
impl S { fn m<T>(&self, t: T) -> T { t } }
fn f(s: S) -> i32 {
    let a = g(1, 2);
    let b = s.m::<u8>(3);
    let c = (s.f)(4);
    let d = (g)(5, 6);
    let e = s.m(s.m(7));
    let h = { g }(1, 2);
    a + c + d + e + h
}
