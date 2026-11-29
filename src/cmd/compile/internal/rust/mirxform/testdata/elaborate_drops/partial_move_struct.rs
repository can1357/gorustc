struct S(i32);
impl Drop for S { fn drop(&mut self) {} }
struct P { a: S, b: S }
fn f(c: bool) {
    let p = P { a: S(1), b: S(2) };
    if c { let _x = p.a; }
}
fn main() { f(true); }
