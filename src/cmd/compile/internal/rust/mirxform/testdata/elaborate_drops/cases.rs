#![allow(unused)]
pub struct S(i32);
impl Drop for S { fn drop(&mut self) {} }
pub struct P { a: S, b: S }
pub enum E { A(S), B(S, S), C }
pub fn static_drop() { let _a = S(1); let _b = S(2); }
pub fn cond_drop(c: bool) { let a = S(1); if c { std::mem::drop(a); } }
pub fn tuple_partial(c: bool) { let t = (S(1), S(2), 3u8); if c { let _x = t.1; } }
pub fn enum_move(e: E) { match e { E::B(x, _) => { let _y = x; } _ => {} } }
pub fn boxed(b: Box<S>, c: bool) { if c { let _x = *b; } }
pub fn box_static() { let _b = Box::new(S(1)); }
pub fn array_move(a: [S; 3]) { let [x, _, _] = a; }
pub fn array_sub(a: [S; 4]) { let [_, ref _r @ .., y] = a; }
pub fn replace(mut x: S) { x = S(5); }
pub fn replace_cond(c: bool) { let mut x; if c { x = S(1); } x = S(2); }
pub fn ladder(c: bool) { let a = S(1); let b = S(2); let p = P { a: S(3), b: S(4) }; if c { std::mem::drop(b); } }
pub fn slice_drop(a: Box<[S]>) { }
fn main() {}
