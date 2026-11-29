// golden: match_move_drop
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
pub enum DOpt {
    None,
    Some(D),
}
#[inline(never)]
pub fn match_move_drop(o: DOpt) -> i32 {
    match o {
        DOpt::Some(d) => d.0,
        DOpt::None => 0,
    }
}
