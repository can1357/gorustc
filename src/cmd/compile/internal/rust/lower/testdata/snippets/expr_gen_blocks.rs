#![feature(gen_blocks)]
fn f() -> impl Iterator<Item = i32> {
    gen { yield 1; yield 2; }
}
