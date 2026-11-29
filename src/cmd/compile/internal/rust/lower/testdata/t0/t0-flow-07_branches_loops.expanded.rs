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
#[lang = "legacy_receiver"]
trait LegacyReceiver { }
impl<T: PointeeSized> LegacyReceiver for &T {}
#[lang = "eq"]
trait PartialEq<R: ?Sized = Self> {
    fn eq(&self, r: &R)
    -> bool;
    fn ne(&self, r: &R)
    -> bool;
}
impl PartialEq for i32 {
    fn eq(&self, r: &i32) -> bool { *self == *r }
    fn ne(&self, r: &i32) -> bool { *self != *r }
}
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
#[lang = "panic_const_add_overflow"]
fn po() -> ! { loop {} }
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let mut once = true;
    let mut sum = 0;
    while once { sum = sum + 10; once = false; }
    let mut n = 0;
    let result =
        loop {
            n = n + 1;
            match n {
                2 => continue,
                5 => break sum + n,
                _ => { if n == 3 { sum = sum + 20 } else { sum = sum + 1 } }
            }
        };
    unsafe {
        printf("flow n=%d sum=%d result=%d\n\0" as *const str as *const i8, n,
            sum, result);
    }
    0
}
