pub struct S(pub u32);
impl Drop for S { fn drop(&mut self) {} }
pub struct P { pub a: S, pub b: String }
pub enum E { A(S), B(u8), C }
pub struct T(pub i32, pub u8);
pub enum V { X(i32, S), Y }
fn call<F: FnOnce(i32) -> i32>(f: F) -> i32 { f(1) }
fn callm<F: FnMut(i32) -> i32>(mut f: F) -> i32 { f(1) }
fn callr<F: Fn(i32) -> i32>(f: F) -> i32 { f(1) }
fn id(x: i32) -> i32 { x }
pub fn main() {
    let f: fn(i32) -> i32 = id;
    call(f); callm(f); callr(f);
    let s = S(1);
    let c = move |x: i32| x + s.0 as i32;
    call(c);
    let p = P { a: S(2), b: String::new() };
    drop(p);
    drop(E::C);
    drop([S(1), S(2), S(3)]);
    drop((S(1), 5u8, S(2)));
    let b: Box<[S]> = Box::new([S(1)]);
    drop(b);
    drop(Box::new(S(3)));
    let _ = T(1, 2); let _ = V::X(1, S(3));
    let t = (1u8, String::new()).clone();
    let a = [String::new(), String::new()].clone();
    let x = 5; let cl = move || x; let cl2 = cl.clone();
    drop((t, a, cl2));
}
