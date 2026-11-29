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
impl Copy for u32 {}
#[lang = "panic_location"]
struct PanicLocation {
    file: &'static str,
    line: u32,
    column: u32,
}
#[lang = "add"]
trait Add<R = Self> {
    type Output;
    fn add(self, r: R)
    -> Self::Output;
}
impl Add for u32 {
    type Output = u32;
    fn add(self, r: u32) -> u32 { self + r }
}
#[lang = "sub"]
trait Sub<R = Self> {
    type Output;
    fn sub(self, r: R)
    -> Self::Output;
}
impl Sub for u32 {
    type Output = u32;
    fn sub(self, r: u32) -> u32 { self - r }
}
#[lang = "panic_const_add_overflow"]
fn pa() -> ! { loop {} }
#[lang = "panic_const_sub_overflow"]
fn ps() -> ! { loop {} }
fn fib(n: u32) -> u32 {
    match n { 0 => 0, 1 => 1, _ => fib(n - 1) + fib(n - 2), }
}
fn ack(m: u32, n: u32) -> u32 {
    match (m, n) {
        (0, _) => n + 1,
        (_, 0) => ack(m - 1, 1),
        _ => ack(m - 1, ack(m, n - 1)),
    }
}
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    unsafe {
        printf("fib %u %u ack %u %u\n\0" as *const str as *const i8, fib(8),
            fib(10), ack(2, 2), ack(3, 3));
    }
    0
}
