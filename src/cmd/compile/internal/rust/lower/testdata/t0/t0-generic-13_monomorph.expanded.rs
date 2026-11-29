#![feature(no_core, lang_items, auto_traits)]
#![no_core]
#![no_main]
#![allow(internal_features)]
#[lang = "pointee_sized"]
trait PointeeSized { }
#[lang = "meta_sized"]
trait MetaSized: PointeeSized { }
#[lang = "sized"]
trait Sized: MetaSized { }
#[lang = "freeze"]
unsafe auto trait Freeze { }
#[lang = "copy"]
trait Copy { }
impl Copy for i8 {}
impl Copy for i32 {}
impl Copy for u16 {}
impl Copy for u64 {}
#[lang = "drop_glue"]
unsafe fn drop_glue<T: ?Sized>(_: &mut T) {}
struct Wrap<T> {
    value: T,
}
fn identity<T>(x: T) -> T { x }
fn unwrap<T>(w: Wrap<T>) -> T { w.value }
fn first<T, U>((a, _): (T, U)) -> T { a }
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let a = identity(12i32);
    let b = identity(5000000000u64);
    let c = unwrap(Wrap { value: 33u16 });
    let d = first((77i8, 900u16));
    unsafe {
        printf("generic %d %llu %u %d\n\0" as *const str as *const i8, a, b,
            c as u32, d as i32);
    }
    0
}
