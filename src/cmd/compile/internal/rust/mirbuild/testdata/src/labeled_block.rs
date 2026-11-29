// golden: labeled_block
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
pub fn labeled_block(c: bool) -> i32 {
    let x = 'b: {
        if c {
            break 'b 1;
        }
        2
    };
    x
}
