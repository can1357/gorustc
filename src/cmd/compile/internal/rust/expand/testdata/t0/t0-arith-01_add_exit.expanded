//@ exit: 42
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
fn add_overflow() -> ! { loop {} }
#[link(name = "c")]
unsafe extern "C" { }
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 { 19 + 23 }
