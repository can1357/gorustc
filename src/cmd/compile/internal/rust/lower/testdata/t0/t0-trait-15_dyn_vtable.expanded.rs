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
#[lang = "unsize"]
trait Unsize<T: PointeeSized>: PointeeSized { }
#[lang = "coerce_unsized"]
trait CoerceUnsized<T: PointeeSized> { }
impl<'a, 'b: 'a, T: PointeeSized + Unsize<U>, U: PointeeSized>
    CoerceUnsized<&'a U> for &'b T {}
#[lang = "dispatch_from_dyn"]
trait DispatchFromDyn<T> { }
impl<'a, T: PointeeSized + Unsize<U>, U: PointeeSized> DispatchFromDyn<&'a U>
    for &'a T {}
#[lang = "legacy_receiver"]
trait LegacyReceiver { }
impl<T: PointeeSized> LegacyReceiver for &T {}
trait Voice {
    fn number(&self)
    -> i32;
}
struct One;
struct Other(i32);
impl Voice for One {
    fn number(&self) -> i32 { 1 }
}
impl Voice for Other {
    fn number(&self) -> i32 { self.0 }
}
fn through_vtable(x: &dyn Voice) -> i32 { x.number() }
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let a = One;
    let b = Other(88);
    unsafe {
        printf("dyn %d %d %d\n\0" as *const str as *const i8,
            through_vtable(&a), through_vtable(&b),
            (&b as &dyn Voice).number());
    }
    0
}
