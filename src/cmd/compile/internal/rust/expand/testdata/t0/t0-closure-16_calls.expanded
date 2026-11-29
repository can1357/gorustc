#![feature(no_core, lang_items, unboxed_closures, rustc_attrs, auto_traits)]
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
#[lang = "tuple_trait"]
trait Tuple { }
#[lang = "legacy_receiver"]
trait LegacyReceiver { }
impl<T: PointeeSized> LegacyReceiver for &T {}
impl<T: PointeeSized> LegacyReceiver for &mut T {}
#[lang = "fn_once"]
#[rustc_paren_sugar]
trait FnOnce<A: Tuple> {
    #[lang = "fn_once_output"]
    type Output;
    extern "rust-call" fn call_once(self, a: A)
    -> Self::Output;
}
#[lang = "fn_mut"]
#[rustc_paren_sugar]
trait FnMut<A: Tuple>: FnOnce<A> {
    extern "rust-call" fn call_mut(&mut self, a: A)
    -> Self::Output;
}
#[lang = "fn"]
#[rustc_paren_sugar]
trait Fn<A: Tuple>: FnMut<A> {
    extern "rust-call" fn call(&self, a: A)
    -> Self::Output;
}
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
fn po() -> ! { loop {} }
#[lang = "drop_glue"]
unsafe fn drop_glue<T: ?Sized>(_: &mut T) {}
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let base = 7;
    let add = |x: i32| base + x;
    let pair = |x: i32, y: i32| x + y;
    let mut state = 10;
    let mut bump = || { state = state + 1; state };
    let a = add(5);
    let b = pair(20, 22);
    let c = bump();
    let d = bump();
    unsafe {
        printf("closures %d %d %d %d\n\0" as *const str as *const i8, a, b, c,
            d);
    }
    0
}
