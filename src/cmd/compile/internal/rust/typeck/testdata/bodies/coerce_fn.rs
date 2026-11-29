// Function-pointer coercions: reifying fn items, non-capturing closures to
// fn pointers, safe to unsafe fn pointers.
pub fn add1(x: i32) -> i32 {
    x + 1
}
pub fn generic_id<T>(x: T) -> T {
    x
}
pub unsafe fn danger(x: i32) -> i32 {
    x
}

pub fn reify() -> i32 {
    let f: fn(i32) -> i32 = add1;
    f(1)
}

pub fn reify_generic() -> u8 {
    let f: fn(u8) -> u8 = generic_id;
    f(2)
}

pub fn reify_unsafe_target() -> unsafe fn(i32) -> i32 {
    add1
}

pub fn unsafe_item(p: unsafe fn(i32) -> i32) -> unsafe fn(i32) -> i32 {
    let q: unsafe fn(i32) -> i32 = danger;
    p
}

pub fn closure_to_fn() -> i32 {
    let f: fn(i32) -> i32 = |x| x * 2;
    f(3)
}

pub fn closure_to_unsafe_fn() -> unsafe fn() -> u8 {
    || 7
}

pub fn fnptr_to_unsafe(f: fn(i32) -> i32) -> unsafe fn(i32) -> i32 {
    f
}

pub fn pass_fn(f: fn(i32) -> i32) -> i32 {
    f(0)
}
pub fn pass_item() -> i32 {
    pass_fn(add1) + pass_fn(|y| y)
}
