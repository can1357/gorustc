// golden: loop_match_enum
#![feature(loop_match)]
#![allow(incomplete_features)]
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
#[derive(Clone, Copy)]
pub enum St {
    A,
    B,
    C,
    Done,
}
#[inline(never)]
pub fn loop_match_enum(mut n: i32) -> i32 {
    let mut state = St::A;
    #[loop_match]
    'a: loop {
        state = 'blk: {
            match state {
                St::A => {
                    #[const_continue]
                    break 'blk St::B;
                }
                St::B | St::C => {
                    n += 1;
                    if n > 3 {
                        #[const_continue]
                        break 'blk St::Done;
                    }
                    #[const_continue]
                    break 'blk St::C;
                }
                St::Done => break 'a,
            }
        };
    }
    n
}
