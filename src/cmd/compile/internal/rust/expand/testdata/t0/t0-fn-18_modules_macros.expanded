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
mod outer {
    pub mod inner {
        pub fn map(x: i32) -> i32 { match x { 4 => 16, 9 => 81, _ => 0, } }
    }
}
use outer::inner::map;
macro_rules! select { ($x:expr) => {{ let chosen = $x; chosen }}; }
fn indirect(f: fn(i32) -> i32, x: i32) -> i32 { f(x) }
fn through_refs(x: &&i32) -> i32 { **x }
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let x = 4;
    let x = &x;
    let x = &x;
    let f: fn(i32) -> i32 = map;
    unsafe {
        printf("modules %d %d refs=%d macro=%d\n\0" as *const str as
                *const i8, map(9), indirect(f, 4), through_refs(x),
            { let chosen = 73; chosen });
    }
    0
}
