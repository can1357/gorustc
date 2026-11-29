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
impl Copy for u16 {}
impl Copy for u32 {}
impl Copy for u64 {}
impl Copy for f32 {}
impl Copy for f64 {}
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let a = 42.75f64 as i32;
    let b = 300.9f32 as u16;
    let c = 16777217u32 as f32;
    let d = 9000000000u64 as f64;
    let e = 0xffff_ffd6u32 as i32 as f64;
    unsafe {
        printf("float-int %d %u int-float %.0f %.0f %.0f\n\0" as *const str as
                *const i8, a, b as u32, c as f64, d, e);
    }
    0
}
