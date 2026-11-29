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
#[lang = "panic_location"]
struct PanicLocation {
    file: &'static str,
    line: u32,
    column: u32,
}
#[link(name = "c")]
unsafe extern "C" {
    fn printf(fmt: *const i8, ...)
    -> i32;
}
fn twice(x: i32) -> i32 { x + x }
#[lang = "add"]
trait Add<R = Self> {
    type Output;
    fn add(self, r: R)
    -> Self::Output;
}
impl Add for i32 {
    type Output = i32;
    fn add(self, r: i32) -> i32 { self + r }
}
#[lang = "neg"]
trait Neg {
    type Output;
    fn neg(self)
    -> Self::Output;
}
impl Neg for i32 {
    type Output = i32;
    fn neg(self) -> i32 { -self }
}
impl Neg for i64 {
    type Output = i64;
    fn neg(self) -> i64 { -self }
}
#[lang = "panic_const_add_overflow"]
fn pa() -> ! { loop {} }
#[lang = "panic_const_neg_overflow"]
fn pn() -> ! { loop {} }
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    unsafe {
        printf("ints %d %d %lld %llu\n\0" as *const str as *const i8, -7i32,
            twice(21), -9000000000i64, 18000000000u64);
    }
    0
}
