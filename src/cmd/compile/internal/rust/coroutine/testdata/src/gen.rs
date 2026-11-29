// gen and async gen blocks, plain coroutines.
#![crate_type = "lib"]
#![feature(gen_blocks, coroutines, coroutine_trait, async_iterator)]

pub fn take_iter<I: Iterator<Item = u32>>(_: I) {}
pub fn take_coro<C: core::ops::Coroutine<u32>>(_: C) {}
pub fn take_async_iter<I: core::async_iter::AsyncIterator<Item = u32>>(_: I) {}

pub async fn noop() {}

// A gen block yielding in a loop.
pub fn counter(n: u32) {
    take_iter(gen move {
        let mut i = 0;
        while i < n {
            yield i;
            i += 1;
        }
    });
}

// An async gen block.
pub fn agen(n: u32) {
    take_async_iter(async gen move {
        noop().await;
        yield n;
        noop().await;
        yield n + 1;
    });
}

// A plain movable coroutine with a resume argument.
pub fn plain() {
    take_coro(#[coroutine] |a: u32| {
        let b = yield a;
        let c = yield b + 1;
        c
    });
}

pub fn use_ref(_: &u32) {}

// An immovable coroutine holding a borrow across a yield.
pub fn immovable() {
    take_coro(#[coroutine] static |a: u32| {
        let x = a;
        let r = &x;
        let _b = yield 1u32;
        use_ref(r);
    });
}
