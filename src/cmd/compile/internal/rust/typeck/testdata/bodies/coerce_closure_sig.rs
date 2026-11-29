// Closure signature deduction: from `impl Fn` arguments, `F: FnMut`
// bounds, expected fn pointers, `dyn Fn` objects, and closure return-type
// inference from the body.
pub fn call_impl(f: impl Fn(u8, u16) -> u32) -> u32 {
    f(1, 2)
}
pub fn call_mut<F: FnMut(&mut i32)>(mut f: F) {
    let mut v = 0;
    f(&mut v);
}
pub fn call_once<F>(f: F) -> i64
where
    F: FnOnce(i64) -> i64,
{
    f(4)
}
pub fn call_dyn(f: &dyn Fn(bool) -> bool) -> bool {
    f(true)
}

pub fn from_impl_fn() -> u32 {
    call_impl(|a, b| (a as u32) + (b as u32))
}

pub fn from_fnmut_bound() {
    let mut n = 0;
    call_mut(|x| {
        *x += 1;
        n += 1;
    });
}

pub fn from_where_clause() -> i64 {
    call_once(move |x| x * 2)
}

pub fn from_fn_ptr() -> u8 {
    let f: fn(u8) -> u8 = |v| v;
    f(1)
}

pub fn from_dyn() -> bool {
    call_dyn(&|b| !b)
}

pub fn return_inference() -> i32 {
    let f = |a: i32| {
        if a > 0 {
            return a;
        }
        0
    };
    f(5)
}

pub fn return_annot() -> u16 {
    let g = |x: u16| -> u16 { x + 1 };
    g(1)
}
