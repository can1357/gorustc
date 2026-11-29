#![feature(gen_blocks, async_iterator)]
fn f() -> impl std::async_iter::AsyncIterator<Item = i32> {
    async gen { yield 1; }
}
