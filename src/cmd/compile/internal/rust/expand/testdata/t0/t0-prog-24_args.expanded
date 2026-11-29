//@ args: red blue
#![feature(no_core, lang_items, intrinsics)]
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
impl Copy for isize {}
impl<T: PointeeSized> Copy for *const T {}
#[rustc_intrinsic]
unsafe fn arith_offset<T>(p: *const T, n: isize) -> *const T;
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
    fn puts(s: *const i8)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main(argc: i32, argv: *const *const i8) -> i32 {
    unsafe {
        let one = *arith_offset(argv, 1);
        let two = *arith_offset(argv, 2);
        printf("argc=%d args:\n\0" as *const str as *const i8, argc);
        puts(one);
        puts(two);
    }
    0
}
