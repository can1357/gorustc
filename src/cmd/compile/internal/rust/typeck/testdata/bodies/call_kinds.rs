// Calls: fn items, fn pointers, generic fns with arguments inferred from
// the expected return type, closures called directly (deferred call
// resolution), Fn/FnMut/FnOnce bounds, `&dyn Fn`, `&mut F` (no extra
// autoref), tuple struct and variant constructors.
pub fn id<T>(x: T) -> T {
    x
}

pub fn pair<A, B>(a: A, b: B) -> (A, B) {
    (a, b)
}

pub fn fn_items() -> (u8, (i64, bool)) {
    let a = id(3u8);
    let b: (i64, bool) = pair(1, true);
    (a, b)
}

pub fn fn_ptr(f: fn(u32) -> u32, x: u32) -> u32 {
    let g: fn(u32) -> u32 = f;
    g(f(x))
}

pub fn closure_direct() -> i32 {
    let add = |a, b| a + b;
    let k = 5;
    let mul = |x: i32| x * k;
    mul(add(1, 2))
}

pub fn closure_mut() -> u32 {
    let mut n = 0u32;
    let mut inc = || n += 1;
    inc();
    inc();
    n
}

pub fn call_fn<F: Fn(u8) -> u8>(f: F) -> u8 {
    f(1)
}

pub fn call_fn_mut<F: FnMut()>(mut f: F) {
    f();
}

pub fn call_fn_once<F: FnOnce() -> u16>(f: F) -> u16 {
    f()
}

pub fn call_ref_mut<F: FnMut(i32)>(f: &mut F) {
    f(3);
}

pub fn call_dyn(f: &dyn Fn(i64) -> i64) -> i64 {
    f(2)
}

pub fn generic_callers() -> u8 {
    let a = call_fn(|x| x + 1);
    call_fn_mut(|| {});
    let b = call_fn_once(|| 7);
    a + b as u8
}

pub struct Wrap(u32, bool);

pub enum E {
    A(i8),
    B,
}

pub fn constructors() -> (Wrap, E, E, Option<u8>) {
    let w = Wrap(1, false);
    let mk = Wrap;
    let _w2 = mk(2, true);
    (w, E::A(-1), E::B, Some(4))
}
