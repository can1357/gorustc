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
impl Copy for i32 {}
trait Value {
    fn value(&self)
    -> i32;
}
struct Alpha;
struct Beta(i32);
impl Value for Alpha {
    fn value(&self) -> i32 { 14 }
}
impl Value for Beta {
    fn value(&self) -> i32 { self.0 }
}
fn invoke<T: Value>(x: &T) -> i32 { x.value() }
#[lang = "legacy_receiver"]
trait LegacyReceiver { }
impl<T: PointeeSized> LegacyReceiver for &T {}
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    unsafe {
        printf("static trait %d %d %d\n\0" as *const str as *const i8,
            invoke(&Alpha), invoke(&Beta(29)), Beta(41).value());
    }
    0
}
