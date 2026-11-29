//@ exit: 37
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
macro_rules! op {
    ($lang:literal,$tr:ident,$fn:ident,$sym:tt) =>
    {
        #[lang=$lang] trait
        $tr<R=Self>{type Output;fn $fn(self,r:R)->Self::Output;} impl $tr for
        i32{type Output=i32;fn $fn(self,r:i32)->i32{self $sym r}}
    };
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
#[lang = "sub"]
trait Sub<R = Self> {
    type Output;
    fn sub(self, r: R)
    -> Self::Output;
}
impl Sub for i32 {
    type Output = i32;
    fn sub(self, r: i32) -> i32 { self - r }
}
#[lang = "mul"]
trait Mul<R = Self> {
    type Output;
    fn mul(self, r: R)
    -> Self::Output;
}
impl Mul for i32 {
    type Output = i32;
    fn mul(self, r: i32) -> i32 { self * r }
}
#[lang = "div"]
trait Div<R = Self> {
    type Output;
    fn div(self, r: R)
    -> Self::Output;
}
impl Div for i32 {
    type Output = i32;
    fn div(self, r: i32) -> i32 { self / r }
}
#[lang = "rem"]
trait Rem<R = Self> {
    type Output;
    fn rem(self, r: R)
    -> Self::Output;
}
impl Rem for i32 {
    type Output = i32;
    fn rem(self, r: i32) -> i32 { self % r }
}
#[lang = "panic_const_add_overflow"]
fn pa() -> ! { loop {} }
#[lang = "panic_const_sub_overflow"]
fn ps() -> ! { loop {} }
#[lang = "panic_const_mul_overflow"]
fn pm() -> ! { loop {} }
#[lang = "panic_const_div_overflow"]
fn pd() -> ! { loop {} }
#[lang = "panic_const_rem_overflow"]
fn pr() -> ! { loop {} }
#[lang = "panic_const_div_by_zero"]
fn pz() -> ! { loop {} }
#[lang = "panic_const_rem_by_zero"]
fn rz() -> ! { loop {} }
#[link(name = "c")]
unsafe extern "C" { }
#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 { (6 * 8 + 5) / 1 - 11 % 7 - 12 }
