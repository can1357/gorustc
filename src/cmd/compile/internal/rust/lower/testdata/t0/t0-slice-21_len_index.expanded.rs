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
#[lang = "unsize"]
trait Unsize<T: PointeeSized>: PointeeSized { }
#[lang = "coerce_unsized"]
trait CoerceUnsized<T: PointeeSized> { }
impl<'a, 'b: 'a, T: PointeeSized + Unsize<U>, U: PointeeSized>
    CoerceUnsized<&'a U> for &'b T {}
#[lang = "copy"]
trait Copy { }
impl Copy for i32 {}
impl Copy for usize {}
#[lang = "panic_location"]
struct PanicLocation {
    file: &'static str,
    line: u32,
    column: u32,
}
#[lang = "div"]
trait Div<R = Self> {
    type Output;
    fn div(self, r: R)
    -> Self::Output;
}
impl Div for usize {
    type Output = usize;
    fn div(self, r: usize) -> usize { self / r }
}
#[lang = "panic_const_div_overflow"]
fn pd() -> ! { loop {} }
#[lang = "panic_const_div_by_zero"]
fn pz() -> ! { loop {} }
#[rustc_intrinsic]
unsafe fn size_of_val<T: ?Sized>(p: *const T) -> usize;
#[rustc_intrinsic]
unsafe fn arith_offset<T>(p: *const T, n: isize) -> *const T;
fn len(s: &[i32]) -> usize { unsafe { size_of_val(s as *const [i32]) / 4 } }
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
    fn puts(s: *const i8)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let a = [2i32, 4, 6, 8];
    let s: &[i32] = &a;
    let p = s as *const [i32] as *const i32;
    unsafe {
        puts("slice and str literal\0" as *const str as *const i8);
        printf("slice len=%llu edges=%d,%d\n\0" as *const str as *const i8,
            len(s) as u64, *p, *arith_offset(p, 3));
    }
    0
}
