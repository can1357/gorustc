// golden: loop_match_int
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
#[inline(never)]
pub fn loop_match_int(mut n: i32) -> i32 {
    let mut state = 0u8;
    #[loop_match]
    'a: loop {
        state = 'blk: {
            match state {
                0 => {
                    n += 1;
                    #[const_continue]
                    break 'blk 1;
                }
                1 => {
                    if n > 3 {
                        #[const_continue]
                        break 'blk 2;
                    } else {
                        #[const_continue]
                        break 'blk 0;
                    }
                }
                _ => break 'a,
            }
        };
    }
    n
}
