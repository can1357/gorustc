// C-variadic calls: extra arguments are checked without expectation.
unsafe extern "C" {
    fn vprint(fmt: *const u8, ...) -> i32;
}

pub fn variadic(p: *const u8, x: i32, y: f64) -> i32 {
    unsafe { vprint(p, x, y, 5u64) }
}
