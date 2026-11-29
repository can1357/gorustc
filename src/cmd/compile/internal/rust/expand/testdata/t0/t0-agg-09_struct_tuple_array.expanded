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
struct Pair {
    i: i32,
    j: i32,
}
fn by_value(Pair { i, j }: Pair) -> (i32, i32) { (j, i) }
fn by_ref(p: &Pair) -> i32 { p.j }
fn array_value([a, b, c, d]: [i32; 4]) -> i32 { a + b + c + d }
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
#[link(name = "c")]
unsafe extern "C" {
    fn printf(f: *const i8, ...)
    -> i32;
}
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 {
    let p = Pair { i: 4, j: 9 };
    let r = by_ref(&p);
    let (x, y) = by_value(p);
    let a = array_value([1, 3, 5, 7]);
    unsafe {
        printf("aggregates ref=%d tuple=%d,%d array=%d\n\0" as *const str as
                *const i8, r, x, y, a);
    }
    0
}
