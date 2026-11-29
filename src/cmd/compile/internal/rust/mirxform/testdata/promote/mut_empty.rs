pub fn empty() -> &'static mut [i32; 0] { &mut [] }
pub fn nonempty() -> i32 { let r = &mut [1]; r[0] }
