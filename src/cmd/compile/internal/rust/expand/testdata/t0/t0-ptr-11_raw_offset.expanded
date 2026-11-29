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
impl<T: PointeeSized> Copy for *mut T {}
#[rustc_intrinsic]
unsafe fn arith_offset<T>(p: *const T, n: isize) -> *const T;
unsafe fn at<T>(p: *const T, n: isize) -> *const T {
    unsafe { arith_offset(p, n) }
}
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let mut a = [3i32, 6, 9, 12];
    let p = &raw mut a as *mut i32;
    unsafe {
        *p = 4;
        let q = at(p as *const i32, 2);
        printf("pointers %d %d %d\n\0" as *const str as *const i8, *p, *q,
            *at(q, 1));
    }
    0
}
