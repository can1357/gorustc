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
impl Copy for u32 {}
#[lang = "drop_glue"]
unsafe fn drop_glue<T: ?Sized>(_: &mut T) {}
#[lang = "sync"]
unsafe trait Sync { }
unsafe impl Sync for i32 {}
const MAGIC: i32 = 1234;
static FIXED: i32 = 56;
static mut CHANGING: i32 = 7;
union Bits {
    u: u32,
    i: i32,
}
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let b = Bits { u: 0xffff_fffe };
    unsafe {
        let before = CHANGING;
        CHANGING = 91;
        printf("storage const=%d static=%d mut=%d->%d union=%d\n\0" as
                    *const str as *const i8, MAGIC, FIXED, before, CHANGING,
            b.i);
    }
    0
}
