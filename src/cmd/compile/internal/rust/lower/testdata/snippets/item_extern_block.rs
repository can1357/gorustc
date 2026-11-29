extern "C" {
    fn abs(x: i32) -> i32;
    fn printf(fmt: *const u8, ...) -> i32;
    static errno: i32;
    static mut environ: *const *const u8;
}
unsafe extern "C" {
    pub safe fn sqrt(x: f64) -> f64;
    pub unsafe fn strlen(s: *const u8) -> usize;
    safe static SAFE: i32;
}
#[link(name = "m")]
extern "system" {}
