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
macro_rules! copies { ($($t:ty),*)=>{$(impl Copy for $t{})*} }
impl Copy for i8 {}
impl Copy for i16 {}
impl Copy for i32 {}
impl Copy for i64 {}
impl Copy for i128 {}
impl Copy for isize {}
impl Copy for u8 {}
impl Copy for u16 {}
impl Copy for u32 {}
impl Copy for u64 {}
impl Copy for u128 {}
impl Copy for usize {}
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
macro_rules! adds {
    ($($t:ty),*)=>{$(impl Add for
        $t{type Output=$t;fn add(self,r:$t)->$t{self+r}})*}
}
impl Add for i8 {
    type Output = i8;
    fn add(self, r: i8) -> i8 { self + r }
}
impl Add for i16 {
    type Output = i16;
    fn add(self, r: i16) -> i16 { self + r }
}
impl Add for i32 {
    type Output = i32;
    fn add(self, r: i32) -> i32 { self + r }
}
impl Add for i64 {
    type Output = i64;
    fn add(self, r: i64) -> i64 { self + r }
}
impl Add for i128 {
    type Output = i128;
    fn add(self, r: i128) -> i128 { self + r }
}
impl Add for isize {
    type Output = isize;
    fn add(self, r: isize) -> isize { self + r }
}
impl Add for u8 {
    type Output = u8;
    fn add(self, r: u8) -> u8 { self + r }
}
impl Add for u16 {
    type Output = u16;
    fn add(self, r: u16) -> u16 { self + r }
}
impl Add for u32 {
    type Output = u32;
    fn add(self, r: u32) -> u32 { self + r }
}
impl Add for u64 {
    type Output = u64;
    fn add(self, r: u64) -> u64 { self + r }
}
impl Add for u128 {
    type Output = u128;
    fn add(self, r: u128) -> u128 { self + r }
}
impl Add for usize {
    type Output = usize;
    fn add(self, r: usize) -> usize { self + r }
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
    unsafe {
        printf("signed %lld %lld %lld %lld %lld %lld\nunsigned %llu %llu %llu %llu %llu %llu\ncasts %d %u %lld\n\0"
                    as *const str as *const i8, (120i8 + 2i8) as i64,
            (30000i16 + 2i16) as i64, (7i32 + 8i32) as i64,
            (9i64 + 10i64) as i64, (11i128 + 12i128) as i64,
            (13isize + 14isize) as i64, (250u8 + 5u8) as u64,
            (60000u16 + 500u16) as u64, (3000000000u32 + 5u32) as u64,
            40u64 + 2u64, (1u128 + 44u128) as u64, (50usize + 6usize) as u64,
            255u8 as i8 as i32, 65537u32 as u16 as u32,
            0xffff_ffffu32 as i32 as i64);
    }
    0
}
