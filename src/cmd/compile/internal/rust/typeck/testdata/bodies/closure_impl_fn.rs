// Closures passed to `impl Fn` arguments and called directly.
pub fn apply(f: impl Fn(i32) -> i32, x: i32) -> i32 {
    f(x)
}

pub fn apply_mut<F: FnMut(u8)>(mut f: F) {
    f(1);
    f(2);
}

pub fn closures() -> i32 {
    let k = 10;
    let r = apply(|v| v + k, 5);
    let mut total = 0u8;
    apply_mut(|b| total += b);
    let add = |a: i32, b: i32| a + b;
    add(r, 1)
}
