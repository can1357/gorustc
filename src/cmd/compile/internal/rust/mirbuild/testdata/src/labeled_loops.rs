// golden: labeled_loops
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
pub fn labeled_loops() -> i32 {
    let mut i = 0;
    'outer: loop {
        loop {
            i += 1;
            if cond() {
                break 'outer;
            }
            if cond() {
                continue 'outer;
            }
        }
    }
    i
}
