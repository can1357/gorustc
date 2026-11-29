//@ exit: 23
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
impl Copy for isize {}
impl<T: PointeeSized> Copy for *const T {}
impl<T: PointeeSized> Copy for *mut T {}
#[rustc_intrinsic]
unsafe fn arith_offset<T>(p: *const T, n: isize) -> *const T;
#[link(name = "c")]
unsafe extern "C" {
    fn malloc(n: usize)
    -> *mut u8;
    fn free(p: *mut u8);
    fn printf(f: *const i8, ...)
    -> i32;
    fn exit(code: i32)
    -> !;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    unsafe {
        let mem = malloc(8);
        let p = mem as *mut i32;
        *p = 101;
        *(arith_offset(p as *const i32, 1) as *mut i32) = 202;
        printf("heap %d %d\n\0" as *const str as *const i8, *p,
            *arith_offset(p as *const i32, 1));
        free(mem);
        exit(23)
    }
}
