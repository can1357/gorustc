#![feature(no_core, lang_items)]
#![no_core]
#![no_main]
#![allow(internal_features)]
#[lang = "pointee_sized"]
trait PointeeSized { }
#[lang = "meta_sized"]
trait MetaSized: PointeeSized { }
#[lang = "sized"]
trait Sized: MetaSized { }
#[lang = "copy"]
trait Copy { }
impl Copy for i32 {}
#[lang = "panic_location"]
struct PanicLocation {
    file: &'static str,
    line: u32,
    column: u32,
}
#[lang = "sub"]
trait Sub<R = Self> {
    type Output;
    fn sub(self, r: R)
    -> Self::Output;
}
impl Sub for i32 {
    type Output = i32;
    fn sub(self, r: i32) -> i32 { self - r }
}
#[lang = "panic_const_sub_overflow"]
fn ps() -> ! { loop {} }
unsafe extern "C" fn compare(a: *const u8, b: *const u8) -> i32 {
    unsafe { *(a as *const i32) - *(b as *const i32) }
}
#[link(name = "c")]
unsafe extern "C" {
    fn qsort(base: *mut u8, n: usize, size: usize,
    cmp: unsafe extern "C" fn(*const u8, *const u8) -> i32);
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let mut values = [19i32, 3, 42, 7, 1, 12];
    unsafe { qsort(&raw mut values as *mut i32 as *mut u8, 6, 4, compare); }
    let [a, b, c, d, e, f] = values;
    unsafe {
        printf("qsort %d %d %d %d %d %d\n\0" as *const str as *const i8, a, b,
            c, d, e, f);
    }
    0
}
