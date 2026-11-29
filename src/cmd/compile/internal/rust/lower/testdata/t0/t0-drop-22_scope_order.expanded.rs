#![feature(no_core, lang_items, auto_traits)]
#![no_core]
#![no_main]
#![allow(internal_features)]
#[lang = "pointee_sized"]
trait PointeeSized { }
#[lang = "meta_sized"]
trait MetaSized: PointeeSized { }
#[lang = "sized"]
trait Sized: MetaSized { }
#[lang = "freeze"]
unsafe auto trait Freeze { }
#[lang = "copy"]
trait Copy { }
impl Copy for i32 {}
#[lang = "legacy_receiver"]
trait LegacyReceiver { }
impl<T: PointeeSized> LegacyReceiver for &mut T {}
#[lang = "drop"]
trait Drop {
    fn drop(&mut self);
}
#[lang = "drop_glue"]
pub unsafe fn drop_glue<T: ?Sized>(_: &mut T) {}
struct Loud(i32);
impl Drop for Loud {
    fn drop(&mut self) {
        unsafe { printf("drop %d\n\0" as *const str as *const i8, self.0); }
    }
}
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let _outer = Loud(1);
    unsafe { printf("drop begin\n\0" as *const str as *const i8); }
    {
        let _inner = Loud(2);
        unsafe { printf("inner alive\n\0" as *const str as *const i8); }
    }
    unsafe { printf("outer alive\n\0" as *const str as *const i8); }
    0
}
