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
impl Copy for i64 {}
#[repr(C)]
struct DivT {
    quot: i32,
    rem: i32,
}
#[repr(C)]
struct LdivT {
    quot: i64,
    rem: i64,
}
#[link(name = "c")]
unsafe extern "C" {
    fn div(n: i32, d: i32)
    -> DivT;
    fn ldiv(n: i64, d: i64)
    -> LdivT;
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    unsafe {
        let a = div(47, 6);
        let b = div(0xffff_ffd1u32 as i32, 6);
        let c = ldiv(9000000007, 10);
        printf("div %d r%d neg %d r%d ldiv %lld r%lld\n\0" as *const str as
                *const i8, a.quot, a.rem, b.quot, b.rem, c.quot, c.rem);
    }
    0
}
