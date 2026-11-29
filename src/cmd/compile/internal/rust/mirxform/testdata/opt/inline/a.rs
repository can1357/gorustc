#[inline]
fn add(a: i32, b: i32) -> i32 { a.wrapping_add(b) }
pub fn simple(x: i32) -> i32 { add(x, 1) }

#[inline(always)]
fn always(a: u32) -> u32 { a ^ 7 }
#[inline(never)]
fn never(a: u32) -> u32 { a ^ 9 }
pub fn attrs(x: u32) -> u32 { always(x).wrapping_add(never(x)) }

#[inline]
fn gen<T: Copy>(t: T) -> (T, T) { (t, t) }
pub fn generic(x: u8) -> (u8, u8) { gen(x) }
