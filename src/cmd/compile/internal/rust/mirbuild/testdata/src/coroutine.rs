// golden: coroutine coroutine-{closure#0}
#![feature(coroutines, coroutine_trait, stmt_expr_attributes)]
#![allow(unused)]
pub struct D(pub i32);
impl Drop for D {
    fn drop(&mut self) {}
}
#[inline(never)]
pub fn mk() -> D {
    D(0)
}
#[inline(never)]
pub fn use_d(_d: D) {}
#[inline(never)]
pub fn id(x: i32) -> i32 {
    x
}
#[inline(never)]
pub fn cond() -> bool {
    true
}
#[inline(never)]
pub fn take<T>(_t: T) {}
#[inline(never)]
pub fn coroutine() {
    take(
        #[coroutine]
        || {
            yield 1;
            yield 2;
        },
    );
}
