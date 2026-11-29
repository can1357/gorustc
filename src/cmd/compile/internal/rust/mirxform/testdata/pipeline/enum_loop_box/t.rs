enum E { A(S), B(u8), C }
struct S(i32);
impl Drop for S { fn drop(&mut self) {} }
fn g(x: &i32) -> i32 { *x }
fn h(e: E, b: Box<S>, n: u32) -> i32 {
    let r = &42;
    let mut acc = 0;
    let mut i = 0;
    while i < n { acc += g(r); i += 1; }
    match e { E::A(s) => { let _t = s; } E::B(_) => {}, E::C => {} }
    let _k = *b;
    acc
}
fn main() { h(E::C, Box::new(S(1)), 3); }
// Dumps: rustc -Zdump-mir=h -Cpanic=unwind -Zub-checks=no t.rs
