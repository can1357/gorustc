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
#[lang = "legacy_receiver"]
trait LegacyReceiver { }
impl<T: PointeeSized> LegacyReceiver for &T {}
#[lang = "index"]
trait Index<I: ?Sized> {
    type Output: ?Sized;
    fn index(&self, i: I)
    -> &Self::Output;
}
impl<T> Index<usize> for [T; 4] {
    type Output = T;
    fn index(&self, i: usize) -> &T { &self[i] }
}
#[lang = "panic_location"]
struct PanicLocation {
    file: &'static str,
    line: u32,
    column: u32,
}
#[lang = "panic_bounds_check"]
fn bounds(_: usize, _: usize) -> ! { loop {} }
fn choose(a: &[i32; 4], i: usize) -> i32 { a[i] }
fn deep(r: &&i32) -> i32 { **r }
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let a = [11, 22, 33, 44];
    let x = choose(&a, 2);
    let rx = &x;
    let rrx = &rx;
    unsafe {
        printf("index=%d deep=%d first=%d\n\0" as *const str as *const i8, x,
            deep(rrx), choose(&a, 0));
    }
    0
}
