// Test prelude for the typeck harness: a `#![no_core]` set of lang items,
// traits and impls in the shape of core's, written without macros so that
// both the harness front end and real rustc accept it. Every test body file
// in testdata/bodies is appended to this text to form one crate.
#![feature(no_core, lang_items, rustc_attrs, unboxed_closures, fundamental, auto_traits, negative_impls, intrinsics, decl_macro, trait_alias)]
#![no_core]
#![allow(internal_features, dead_code, unused_variables, unused_mut, unused_assignments, non_camel_case_types, unconditional_recursion, unused_features)]

#[lang = "pointee_sized"]
pub trait PointeeSized {}
#[lang = "meta_sized"]
pub trait MetaSized: PointeeSized {}
#[lang = "sized"]
pub trait Sized: MetaSized {}
#[lang = "freeze"]
pub unsafe auto trait Freeze {}
#[lang = "sync"]
pub unsafe auto trait Sync {}
#[lang = "unpin"]
pub auto trait Unpin {}
#[lang = "tuple_trait"]
pub trait Tuple {}
#[lang = "unsize"]
pub trait Unsize<T: PointeeSized>: PointeeSized {}
#[lang = "coerce_unsized"]
pub trait CoerceUnsized<T: PointeeSized> {}
impl<'a, 'b: 'a, T: PointeeSized + Unsize<U>, U: PointeeSized> CoerceUnsized<&'a U> for &'b T {}
impl<'a, T: PointeeSized + Unsize<U>, U: PointeeSized> CoerceUnsized<&'a mut U> for &'a mut T {}
impl<'a, 'b: 'a, T: PointeeSized + Unsize<U>, U: PointeeSized> CoerceUnsized<&'a U> for &'b mut T {}
impl<T: PointeeSized + Unsize<U>, U: PointeeSized> CoerceUnsized<*const U> for *const T {}
impl<T: PointeeSized + Unsize<U>, U: PointeeSized> CoerceUnsized<*mut U> for *mut T {}
#[lang = "dispatch_from_dyn"]
pub trait DispatchFromDyn<T> {}
impl<'a, T: PointeeSized + Unsize<U>, U: PointeeSized> DispatchFromDyn<&'a U> for &'a T {}
impl<'a, T: PointeeSized + Unsize<U>, U: PointeeSized> DispatchFromDyn<&'a mut U> for &'a mut T {}

#[lang = "legacy_receiver"]
pub trait LegacyReceiver: PointeeSized {}
impl<T: PointeeSized> LegacyReceiver for &T {}
impl<T: PointeeSized> LegacyReceiver for &mut T {}

#[lang = "receiver"]
pub trait Receiver: PointeeSized {
    #[lang = "receiver_target"]
    type Target: ?Sized;
}
impl<P: ?Sized, T: ?Sized> Receiver for P
where
    P: Deref<Target = T>,
{
    type Target = T;
}

#[lang = "deref"]
pub trait Deref: PointeeSized {
    #[lang = "deref_target"]
    type Target: ?Sized;
    fn deref(&self) -> &Self::Target;
}
#[lang = "deref_mut"]
pub trait DerefMut: Deref + PointeeSized {
    fn deref_mut(&mut self) -> &mut Self::Target;
}
impl<T: ?Sized> Deref for &T {
    type Target = T;
    fn deref(&self) -> &T {
        *self
    }
}
impl<T: ?Sized> Deref for &mut T {
    type Target = T;
    fn deref(&self) -> &T {
        *self
    }
}
impl<T: ?Sized> DerefMut for &mut T {
    fn deref_mut(&mut self) -> &mut T {
        *self
    }
}

#[lang = "copy"]
pub trait Copy: Clone {}
#[lang = "clone"]
pub trait Clone: Sized {
    fn clone(&self) -> Self;
}
#[lang = "drop"]
pub trait Drop {
    fn drop(&mut self);
}

#[lang = "fn_once"]
#[rustc_paren_sugar]
pub trait FnOnce<Args: Tuple> {
    #[lang = "fn_once_output"]
    type Output;
    extern "rust-call" fn call_once(self, args: Args) -> Self::Output;
}
#[lang = "fn_mut"]
#[rustc_paren_sugar]
pub trait FnMut<Args: Tuple>: FnOnce<Args> {
    extern "rust-call" fn call_mut(&mut self, args: Args) -> Self::Output;
}
#[lang = "fn"]
#[rustc_paren_sugar]
pub trait Fn<Args: Tuple>: FnMut<Args> {
    extern "rust-call" fn call(&self, args: Args) -> Self::Output;
}

#[lang = "Option"]
pub enum Option<T> {
    #[lang = "None"]
    None,
    #[lang = "Some"]
    Some(T),
}
pub use Option::{None, Some};
impl<T: Copy> Copy for Option<T> {}
impl<T: Clone> Clone for Option<T> {
    fn clone(&self) -> Self {
        match self {
            Option::Some(x) => Option::Some(x.clone()),
            Option::None => Option::None,
        }
    }
}

#[lang = "Range"]
pub struct Range<Idx> {
    pub start: Idx,
    pub end: Idx,
}
#[lang = "RangeFrom"]
pub struct RangeFrom<Idx> {
    pub start: Idx,
}
#[lang = "RangeTo"]
pub struct RangeTo<Idx> {
    pub end: Idx,
}
#[lang = "RangeFull"]
pub struct RangeFull;
#[lang = "RangeToInclusive"]
pub struct RangeToInclusive<Idx> {
    pub end: Idx,
}
#[lang = "RangeInclusive"]
pub struct RangeInclusive<Idx> {
    pub start: Idx,
    pub end: Idx,
    pub exhausted: bool,
}
impl<Idx> RangeInclusive<Idx> {
    #[lang = "range_inclusive_new"]
    pub fn new(start: Idx, end: Idx) -> Self {
        RangeInclusive { start, end, exhausted: false }
    }
}

#[lang = "iterator"]

pub trait Iterator {
    type Item;
    #[lang = "next"]
    fn next(&mut self) -> Option<Self::Item>;
}
pub trait IntoIterator {
    type Item;
    type IntoIter: Iterator<Item = Self::Item>;
    #[lang = "into_iter"]
    fn into_iter(self) -> Self::IntoIter;
}
impl<I: Iterator> IntoIterator for I {
    type Item = I::Item;
    type IntoIter = I;
    fn into_iter(self) -> I {
        self
    }
}

#[lang = "eq"]
pub trait PartialEq<Rhs: ?Sized = Self> {
    fn eq(&self, other: &Rhs) -> bool;
    fn ne(&self, other: &Rhs) -> bool {
        !self.eq(other)
    }
}
#[lang = "partial_ord"]
pub trait PartialOrd<Rhs: ?Sized = Self>: PartialEq<Rhs> {
    fn lt(&self, other: &Rhs) -> bool;
    fn le(&self, other: &Rhs) -> bool;
    fn gt(&self, other: &Rhs) -> bool;
    fn ge(&self, other: &Rhs) -> bool;
}

#[lang = "add"]
pub trait Add<Rhs = Self> {
    type Output;
    fn add(self, rhs: Rhs) -> Self::Output;
}
#[lang = "add_assign"]
pub trait AddAssign<Rhs = Self> {
    fn add_assign(&mut self, rhs: Rhs);
}
#[lang = "sub"]
pub trait Sub<Rhs = Self> {
    type Output;
    fn sub(self, rhs: Rhs) -> Self::Output;
}
#[lang = "sub_assign"]
pub trait SubAssign<Rhs = Self> {
    fn sub_assign(&mut self, rhs: Rhs);
}
#[lang = "mul"]
pub trait Mul<Rhs = Self> {
    type Output;
    fn mul(self, rhs: Rhs) -> Self::Output;
}
#[lang = "mul_assign"]
pub trait MulAssign<Rhs = Self> {
    fn mul_assign(&mut self, rhs: Rhs);
}
#[lang = "div"]
pub trait Div<Rhs = Self> {
    type Output;
    fn div(self, rhs: Rhs) -> Self::Output;
}
#[lang = "div_assign"]
pub trait DivAssign<Rhs = Self> {
    fn div_assign(&mut self, rhs: Rhs);
}
#[lang = "rem"]
pub trait Rem<Rhs = Self> {
    type Output;
    fn rem(self, rhs: Rhs) -> Self::Output;
}
#[lang = "rem_assign"]
pub trait RemAssign<Rhs = Self> {
    fn rem_assign(&mut self, rhs: Rhs);
}
#[lang = "bitand"]
pub trait BitAnd<Rhs = Self> {
    type Output;
    fn bitand(self, rhs: Rhs) -> Self::Output;
}
#[lang = "bitand_assign"]
pub trait BitAndAssign<Rhs = Self> {
    fn bitand_assign(&mut self, rhs: Rhs);
}
#[lang = "bitor"]
pub trait BitOr<Rhs = Self> {
    type Output;
    fn bitor(self, rhs: Rhs) -> Self::Output;
}
#[lang = "bitor_assign"]
pub trait BitOrAssign<Rhs = Self> {
    fn bitor_assign(&mut self, rhs: Rhs);
}
#[lang = "bitxor"]
pub trait BitXor<Rhs = Self> {
    type Output;
    fn bitxor(self, rhs: Rhs) -> Self::Output;
}
#[lang = "bitxor_assign"]
pub trait BitXorAssign<Rhs = Self> {
    fn bitxor_assign(&mut self, rhs: Rhs);
}
#[lang = "shl"]
pub trait Shl<Rhs = Self> {
    type Output;
    fn shl(self, rhs: Rhs) -> Self::Output;
}
#[lang = "shl_assign"]
pub trait ShlAssign<Rhs = Self> {
    fn shl_assign(&mut self, rhs: Rhs);
}
#[lang = "shr"]
pub trait Shr<Rhs = Self> {
    type Output;
    fn shr(self, rhs: Rhs) -> Self::Output;
}
#[lang = "shr_assign"]
pub trait ShrAssign<Rhs = Self> {
    fn shr_assign(&mut self, rhs: Rhs);
}
#[lang = "neg"]
pub trait Neg {
    type Output;
    fn neg(self) -> Self::Output;
}
#[lang = "not"]
pub trait Not {
    type Output;
    fn not(self) -> Self::Output;
}
#[lang = "index"]
pub trait Index<Idx: ?Sized> {
    type Output: ?Sized;
    fn index(&self, index: Idx) -> &Self::Output;
}
#[lang = "index_mut"]
pub trait IndexMut<Idx: ?Sized>: Index<Idx> {
    fn index_mut(&mut self, index: Idx) -> &mut Self::Output;
}
impl<T> Index<usize> for [T] {
    type Output = T;
    fn index(&self, index: usize) -> &T {
        &self[index]
    }
}
impl<T> IndexMut<usize> for [T] {
    fn index_mut(&mut self, index: usize) -> &mut T {
        &mut self[index]
    }
}
impl<T, const N: usize> Index<usize> for [T; N] {
    type Output = T;
    fn index(&self, index: usize) -> &T {
        &self[index]
    }
}
impl<T, const N: usize> IndexMut<usize> for [T; N] {
    fn index_mut(&mut self, index: usize) -> &mut T {
        &mut self[index]
    }
}

impl<T: ?Sized> Copy for &T {}
impl<T: ?Sized> Clone for &T {
    fn clone(&self) -> Self {
        *self
    }
}
impl<T: ?Sized> Copy for *const T {}
impl<T: ?Sized> Clone for *const T {
    fn clone(&self) -> Self {
        *self
    }
}
impl<T: ?Sized> Copy for *mut T {}
impl<T: ?Sized> Clone for *mut T {
    fn clone(&self) -> Self {
        *self
    }
}
impl Copy for ! {}
impl Clone for ! {
    fn clone(&self) -> Self {
        *self
    }
}

impl Copy for i8 {}
impl Clone for i8 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for i8 {
    fn eq(&self, other: &i8) -> bool {
        *self == *other
    }
    fn ne(&self, other: &i8) -> bool {
        *self != *other
    }
}
impl PartialOrd for i8 {
    fn lt(&self, other: &i8) -> bool {
        *self < *other
    }
    fn le(&self, other: &i8) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &i8) -> bool {
        *self > *other
    }
    fn ge(&self, other: &i8) -> bool {
        *self >= *other
    }
}
impl Copy for i16 {}
impl Clone for i16 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for i16 {
    fn eq(&self, other: &i16) -> bool {
        *self == *other
    }
    fn ne(&self, other: &i16) -> bool {
        *self != *other
    }
}
impl PartialOrd for i16 {
    fn lt(&self, other: &i16) -> bool {
        *self < *other
    }
    fn le(&self, other: &i16) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &i16) -> bool {
        *self > *other
    }
    fn ge(&self, other: &i16) -> bool {
        *self >= *other
    }
}
impl Copy for i32 {}
impl Clone for i32 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for i32 {
    fn eq(&self, other: &i32) -> bool {
        *self == *other
    }
    fn ne(&self, other: &i32) -> bool {
        *self != *other
    }
}
impl PartialOrd for i32 {
    fn lt(&self, other: &i32) -> bool {
        *self < *other
    }
    fn le(&self, other: &i32) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &i32) -> bool {
        *self > *other
    }
    fn ge(&self, other: &i32) -> bool {
        *self >= *other
    }
}
impl Copy for i64 {}
impl Clone for i64 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for i64 {
    fn eq(&self, other: &i64) -> bool {
        *self == *other
    }
    fn ne(&self, other: &i64) -> bool {
        *self != *other
    }
}
impl PartialOrd for i64 {
    fn lt(&self, other: &i64) -> bool {
        *self < *other
    }
    fn le(&self, other: &i64) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &i64) -> bool {
        *self > *other
    }
    fn ge(&self, other: &i64) -> bool {
        *self >= *other
    }
}
impl Copy for i128 {}
impl Clone for i128 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for i128 {
    fn eq(&self, other: &i128) -> bool {
        *self == *other
    }
    fn ne(&self, other: &i128) -> bool {
        *self != *other
    }
}
impl PartialOrd for i128 {
    fn lt(&self, other: &i128) -> bool {
        *self < *other
    }
    fn le(&self, other: &i128) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &i128) -> bool {
        *self > *other
    }
    fn ge(&self, other: &i128) -> bool {
        *self >= *other
    }
}
impl Copy for isize {}
impl Clone for isize {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for isize {
    fn eq(&self, other: &isize) -> bool {
        *self == *other
    }
    fn ne(&self, other: &isize) -> bool {
        *self != *other
    }
}
impl PartialOrd for isize {
    fn lt(&self, other: &isize) -> bool {
        *self < *other
    }
    fn le(&self, other: &isize) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &isize) -> bool {
        *self > *other
    }
    fn ge(&self, other: &isize) -> bool {
        *self >= *other
    }
}
impl Copy for u8 {}
impl Clone for u8 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for u8 {
    fn eq(&self, other: &u8) -> bool {
        *self == *other
    }
    fn ne(&self, other: &u8) -> bool {
        *self != *other
    }
}
impl PartialOrd for u8 {
    fn lt(&self, other: &u8) -> bool {
        *self < *other
    }
    fn le(&self, other: &u8) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &u8) -> bool {
        *self > *other
    }
    fn ge(&self, other: &u8) -> bool {
        *self >= *other
    }
}
impl Copy for u16 {}
impl Clone for u16 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for u16 {
    fn eq(&self, other: &u16) -> bool {
        *self == *other
    }
    fn ne(&self, other: &u16) -> bool {
        *self != *other
    }
}
impl PartialOrd for u16 {
    fn lt(&self, other: &u16) -> bool {
        *self < *other
    }
    fn le(&self, other: &u16) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &u16) -> bool {
        *self > *other
    }
    fn ge(&self, other: &u16) -> bool {
        *self >= *other
    }
}
impl Copy for u32 {}
impl Clone for u32 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for u32 {
    fn eq(&self, other: &u32) -> bool {
        *self == *other
    }
    fn ne(&self, other: &u32) -> bool {
        *self != *other
    }
}
impl PartialOrd for u32 {
    fn lt(&self, other: &u32) -> bool {
        *self < *other
    }
    fn le(&self, other: &u32) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &u32) -> bool {
        *self > *other
    }
    fn ge(&self, other: &u32) -> bool {
        *self >= *other
    }
}
impl Copy for u64 {}
impl Clone for u64 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for u64 {
    fn eq(&self, other: &u64) -> bool {
        *self == *other
    }
    fn ne(&self, other: &u64) -> bool {
        *self != *other
    }
}
impl PartialOrd for u64 {
    fn lt(&self, other: &u64) -> bool {
        *self < *other
    }
    fn le(&self, other: &u64) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &u64) -> bool {
        *self > *other
    }
    fn ge(&self, other: &u64) -> bool {
        *self >= *other
    }
}
impl Copy for u128 {}
impl Clone for u128 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for u128 {
    fn eq(&self, other: &u128) -> bool {
        *self == *other
    }
    fn ne(&self, other: &u128) -> bool {
        *self != *other
    }
}
impl PartialOrd for u128 {
    fn lt(&self, other: &u128) -> bool {
        *self < *other
    }
    fn le(&self, other: &u128) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &u128) -> bool {
        *self > *other
    }
    fn ge(&self, other: &u128) -> bool {
        *self >= *other
    }
}
impl Copy for usize {}
impl Clone for usize {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for usize {
    fn eq(&self, other: &usize) -> bool {
        *self == *other
    }
    fn ne(&self, other: &usize) -> bool {
        *self != *other
    }
}
impl PartialOrd for usize {
    fn lt(&self, other: &usize) -> bool {
        *self < *other
    }
    fn le(&self, other: &usize) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &usize) -> bool {
        *self > *other
    }
    fn ge(&self, other: &usize) -> bool {
        *self >= *other
    }
}
impl Copy for f32 {}
impl Clone for f32 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for f32 {
    fn eq(&self, other: &f32) -> bool {
        *self == *other
    }
    fn ne(&self, other: &f32) -> bool {
        *self != *other
    }
}
impl PartialOrd for f32 {
    fn lt(&self, other: &f32) -> bool {
        *self < *other
    }
    fn le(&self, other: &f32) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &f32) -> bool {
        *self > *other
    }
    fn ge(&self, other: &f32) -> bool {
        *self >= *other
    }
}
impl Copy for f64 {}
impl Clone for f64 {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for f64 {
    fn eq(&self, other: &f64) -> bool {
        *self == *other
    }
    fn ne(&self, other: &f64) -> bool {
        *self != *other
    }
}
impl PartialOrd for f64 {
    fn lt(&self, other: &f64) -> bool {
        *self < *other
    }
    fn le(&self, other: &f64) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &f64) -> bool {
        *self > *other
    }
    fn ge(&self, other: &f64) -> bool {
        *self >= *other
    }
}
impl Copy for bool {}
impl Clone for bool {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for bool {
    fn eq(&self, other: &bool) -> bool {
        *self == *other
    }
    fn ne(&self, other: &bool) -> bool {
        *self != *other
    }
}
impl PartialOrd for bool {
    fn lt(&self, other: &bool) -> bool {
        *self < *other
    }
    fn le(&self, other: &bool) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &bool) -> bool {
        *self > *other
    }
    fn ge(&self, other: &bool) -> bool {
        *self >= *other
    }
}
impl Copy for char {}
impl Clone for char {
    fn clone(&self) -> Self {
        *self
    }
}
impl PartialEq for char {
    fn eq(&self, other: &char) -> bool {
        *self == *other
    }
    fn ne(&self, other: &char) -> bool {
        *self != *other
    }
}
impl PartialOrd for char {
    fn lt(&self, other: &char) -> bool {
        *self < *other
    }
    fn le(&self, other: &char) -> bool {
        *self <= *other
    }
    fn gt(&self, other: &char) -> bool {
        *self > *other
    }
    fn ge(&self, other: &char) -> bool {
        *self >= *other
    }
}
impl Add for i8 {
    type Output = i8;
    fn add(self, rhs: i8) -> i8 {
        self + rhs
    }
}
impl AddAssign for i8 {
    fn add_assign(&mut self, rhs: i8) {
        *self += rhs
    }
}
impl Sub for i8 {
    type Output = i8;
    fn sub(self, rhs: i8) -> i8 {
        self - rhs
    }
}
impl SubAssign for i8 {
    fn sub_assign(&mut self, rhs: i8) {
        *self -= rhs
    }
}
impl Mul for i8 {
    type Output = i8;
    fn mul(self, rhs: i8) -> i8 {
        self * rhs
    }
}
impl MulAssign for i8 {
    fn mul_assign(&mut self, rhs: i8) {
        *self *= rhs
    }
}
impl Div for i8 {
    type Output = i8;
    fn div(self, rhs: i8) -> i8 {
        self / rhs
    }
}
impl DivAssign for i8 {
    fn div_assign(&mut self, rhs: i8) {
        *self /= rhs
    }
}
impl Rem for i8 {
    type Output = i8;
    fn rem(self, rhs: i8) -> i8 {
        self % rhs
    }
}
impl RemAssign for i8 {
    fn rem_assign(&mut self, rhs: i8) {
        *self %= rhs
    }
}
impl Add for i16 {
    type Output = i16;
    fn add(self, rhs: i16) -> i16 {
        self + rhs
    }
}
impl AddAssign for i16 {
    fn add_assign(&mut self, rhs: i16) {
        *self += rhs
    }
}
impl Sub for i16 {
    type Output = i16;
    fn sub(self, rhs: i16) -> i16 {
        self - rhs
    }
}
impl SubAssign for i16 {
    fn sub_assign(&mut self, rhs: i16) {
        *self -= rhs
    }
}
impl Mul for i16 {
    type Output = i16;
    fn mul(self, rhs: i16) -> i16 {
        self * rhs
    }
}
impl MulAssign for i16 {
    fn mul_assign(&mut self, rhs: i16) {
        *self *= rhs
    }
}
impl Div for i16 {
    type Output = i16;
    fn div(self, rhs: i16) -> i16 {
        self / rhs
    }
}
impl DivAssign for i16 {
    fn div_assign(&mut self, rhs: i16) {
        *self /= rhs
    }
}
impl Rem for i16 {
    type Output = i16;
    fn rem(self, rhs: i16) -> i16 {
        self % rhs
    }
}
impl RemAssign for i16 {
    fn rem_assign(&mut self, rhs: i16) {
        *self %= rhs
    }
}
impl Add for i32 {
    type Output = i32;
    fn add(self, rhs: i32) -> i32 {
        self + rhs
    }
}
impl AddAssign for i32 {
    fn add_assign(&mut self, rhs: i32) {
        *self += rhs
    }
}
impl Sub for i32 {
    type Output = i32;
    fn sub(self, rhs: i32) -> i32 {
        self - rhs
    }
}
impl SubAssign for i32 {
    fn sub_assign(&mut self, rhs: i32) {
        *self -= rhs
    }
}
impl Mul for i32 {
    type Output = i32;
    fn mul(self, rhs: i32) -> i32 {
        self * rhs
    }
}
impl MulAssign for i32 {
    fn mul_assign(&mut self, rhs: i32) {
        *self *= rhs
    }
}
impl Div for i32 {
    type Output = i32;
    fn div(self, rhs: i32) -> i32 {
        self / rhs
    }
}
impl DivAssign for i32 {
    fn div_assign(&mut self, rhs: i32) {
        *self /= rhs
    }
}
impl Rem for i32 {
    type Output = i32;
    fn rem(self, rhs: i32) -> i32 {
        self % rhs
    }
}
impl RemAssign for i32 {
    fn rem_assign(&mut self, rhs: i32) {
        *self %= rhs
    }
}
impl Add for i64 {
    type Output = i64;
    fn add(self, rhs: i64) -> i64 {
        self + rhs
    }
}
impl AddAssign for i64 {
    fn add_assign(&mut self, rhs: i64) {
        *self += rhs
    }
}
impl Sub for i64 {
    type Output = i64;
    fn sub(self, rhs: i64) -> i64 {
        self - rhs
    }
}
impl SubAssign for i64 {
    fn sub_assign(&mut self, rhs: i64) {
        *self -= rhs
    }
}
impl Mul for i64 {
    type Output = i64;
    fn mul(self, rhs: i64) -> i64 {
        self * rhs
    }
}
impl MulAssign for i64 {
    fn mul_assign(&mut self, rhs: i64) {
        *self *= rhs
    }
}
impl Div for i64 {
    type Output = i64;
    fn div(self, rhs: i64) -> i64 {
        self / rhs
    }
}
impl DivAssign for i64 {
    fn div_assign(&mut self, rhs: i64) {
        *self /= rhs
    }
}
impl Rem for i64 {
    type Output = i64;
    fn rem(self, rhs: i64) -> i64 {
        self % rhs
    }
}
impl RemAssign for i64 {
    fn rem_assign(&mut self, rhs: i64) {
        *self %= rhs
    }
}
impl Add for i128 {
    type Output = i128;
    fn add(self, rhs: i128) -> i128 {
        self + rhs
    }
}
impl AddAssign for i128 {
    fn add_assign(&mut self, rhs: i128) {
        *self += rhs
    }
}
impl Sub for i128 {
    type Output = i128;
    fn sub(self, rhs: i128) -> i128 {
        self - rhs
    }
}
impl SubAssign for i128 {
    fn sub_assign(&mut self, rhs: i128) {
        *self -= rhs
    }
}
impl Mul for i128 {
    type Output = i128;
    fn mul(self, rhs: i128) -> i128 {
        self * rhs
    }
}
impl MulAssign for i128 {
    fn mul_assign(&mut self, rhs: i128) {
        *self *= rhs
    }
}
impl Div for i128 {
    type Output = i128;
    fn div(self, rhs: i128) -> i128 {
        self / rhs
    }
}
impl DivAssign for i128 {
    fn div_assign(&mut self, rhs: i128) {
        *self /= rhs
    }
}
impl Rem for i128 {
    type Output = i128;
    fn rem(self, rhs: i128) -> i128 {
        self % rhs
    }
}
impl RemAssign for i128 {
    fn rem_assign(&mut self, rhs: i128) {
        *self %= rhs
    }
}
impl Add for isize {
    type Output = isize;
    fn add(self, rhs: isize) -> isize {
        self + rhs
    }
}
impl AddAssign for isize {
    fn add_assign(&mut self, rhs: isize) {
        *self += rhs
    }
}
impl Sub for isize {
    type Output = isize;
    fn sub(self, rhs: isize) -> isize {
        self - rhs
    }
}
impl SubAssign for isize {
    fn sub_assign(&mut self, rhs: isize) {
        *self -= rhs
    }
}
impl Mul for isize {
    type Output = isize;
    fn mul(self, rhs: isize) -> isize {
        self * rhs
    }
}
impl MulAssign for isize {
    fn mul_assign(&mut self, rhs: isize) {
        *self *= rhs
    }
}
impl Div for isize {
    type Output = isize;
    fn div(self, rhs: isize) -> isize {
        self / rhs
    }
}
impl DivAssign for isize {
    fn div_assign(&mut self, rhs: isize) {
        *self /= rhs
    }
}
impl Rem for isize {
    type Output = isize;
    fn rem(self, rhs: isize) -> isize {
        self % rhs
    }
}
impl RemAssign for isize {
    fn rem_assign(&mut self, rhs: isize) {
        *self %= rhs
    }
}
impl Add for u8 {
    type Output = u8;
    fn add(self, rhs: u8) -> u8 {
        self + rhs
    }
}
impl AddAssign for u8 {
    fn add_assign(&mut self, rhs: u8) {
        *self += rhs
    }
}
impl Sub for u8 {
    type Output = u8;
    fn sub(self, rhs: u8) -> u8 {
        self - rhs
    }
}
impl SubAssign for u8 {
    fn sub_assign(&mut self, rhs: u8) {
        *self -= rhs
    }
}
impl Mul for u8 {
    type Output = u8;
    fn mul(self, rhs: u8) -> u8 {
        self * rhs
    }
}
impl MulAssign for u8 {
    fn mul_assign(&mut self, rhs: u8) {
        *self *= rhs
    }
}
impl Div for u8 {
    type Output = u8;
    fn div(self, rhs: u8) -> u8 {
        self / rhs
    }
}
impl DivAssign for u8 {
    fn div_assign(&mut self, rhs: u8) {
        *self /= rhs
    }
}
impl Rem for u8 {
    type Output = u8;
    fn rem(self, rhs: u8) -> u8 {
        self % rhs
    }
}
impl RemAssign for u8 {
    fn rem_assign(&mut self, rhs: u8) {
        *self %= rhs
    }
}
impl Add for u16 {
    type Output = u16;
    fn add(self, rhs: u16) -> u16 {
        self + rhs
    }
}
impl AddAssign for u16 {
    fn add_assign(&mut self, rhs: u16) {
        *self += rhs
    }
}
impl Sub for u16 {
    type Output = u16;
    fn sub(self, rhs: u16) -> u16 {
        self - rhs
    }
}
impl SubAssign for u16 {
    fn sub_assign(&mut self, rhs: u16) {
        *self -= rhs
    }
}
impl Mul for u16 {
    type Output = u16;
    fn mul(self, rhs: u16) -> u16 {
        self * rhs
    }
}
impl MulAssign for u16 {
    fn mul_assign(&mut self, rhs: u16) {
        *self *= rhs
    }
}
impl Div for u16 {
    type Output = u16;
    fn div(self, rhs: u16) -> u16 {
        self / rhs
    }
}
impl DivAssign for u16 {
    fn div_assign(&mut self, rhs: u16) {
        *self /= rhs
    }
}
impl Rem for u16 {
    type Output = u16;
    fn rem(self, rhs: u16) -> u16 {
        self % rhs
    }
}
impl RemAssign for u16 {
    fn rem_assign(&mut self, rhs: u16) {
        *self %= rhs
    }
}
impl Add for u32 {
    type Output = u32;
    fn add(self, rhs: u32) -> u32 {
        self + rhs
    }
}
impl AddAssign for u32 {
    fn add_assign(&mut self, rhs: u32) {
        *self += rhs
    }
}
impl Sub for u32 {
    type Output = u32;
    fn sub(self, rhs: u32) -> u32 {
        self - rhs
    }
}
impl SubAssign for u32 {
    fn sub_assign(&mut self, rhs: u32) {
        *self -= rhs
    }
}
impl Mul for u32 {
    type Output = u32;
    fn mul(self, rhs: u32) -> u32 {
        self * rhs
    }
}
impl MulAssign for u32 {
    fn mul_assign(&mut self, rhs: u32) {
        *self *= rhs
    }
}
impl Div for u32 {
    type Output = u32;
    fn div(self, rhs: u32) -> u32 {
        self / rhs
    }
}
impl DivAssign for u32 {
    fn div_assign(&mut self, rhs: u32) {
        *self /= rhs
    }
}
impl Rem for u32 {
    type Output = u32;
    fn rem(self, rhs: u32) -> u32 {
        self % rhs
    }
}
impl RemAssign for u32 {
    fn rem_assign(&mut self, rhs: u32) {
        *self %= rhs
    }
}
impl Add for u64 {
    type Output = u64;
    fn add(self, rhs: u64) -> u64 {
        self + rhs
    }
}
impl AddAssign for u64 {
    fn add_assign(&mut self, rhs: u64) {
        *self += rhs
    }
}
impl Sub for u64 {
    type Output = u64;
    fn sub(self, rhs: u64) -> u64 {
        self - rhs
    }
}
impl SubAssign for u64 {
    fn sub_assign(&mut self, rhs: u64) {
        *self -= rhs
    }
}
impl Mul for u64 {
    type Output = u64;
    fn mul(self, rhs: u64) -> u64 {
        self * rhs
    }
}
impl MulAssign for u64 {
    fn mul_assign(&mut self, rhs: u64) {
        *self *= rhs
    }
}
impl Div for u64 {
    type Output = u64;
    fn div(self, rhs: u64) -> u64 {
        self / rhs
    }
}
impl DivAssign for u64 {
    fn div_assign(&mut self, rhs: u64) {
        *self /= rhs
    }
}
impl Rem for u64 {
    type Output = u64;
    fn rem(self, rhs: u64) -> u64 {
        self % rhs
    }
}
impl RemAssign for u64 {
    fn rem_assign(&mut self, rhs: u64) {
        *self %= rhs
    }
}
impl Add for u128 {
    type Output = u128;
    fn add(self, rhs: u128) -> u128 {
        self + rhs
    }
}
impl AddAssign for u128 {
    fn add_assign(&mut self, rhs: u128) {
        *self += rhs
    }
}
impl Sub for u128 {
    type Output = u128;
    fn sub(self, rhs: u128) -> u128 {
        self - rhs
    }
}
impl SubAssign for u128 {
    fn sub_assign(&mut self, rhs: u128) {
        *self -= rhs
    }
}
impl Mul for u128 {
    type Output = u128;
    fn mul(self, rhs: u128) -> u128 {
        self * rhs
    }
}
impl MulAssign for u128 {
    fn mul_assign(&mut self, rhs: u128) {
        *self *= rhs
    }
}
impl Div for u128 {
    type Output = u128;
    fn div(self, rhs: u128) -> u128 {
        self / rhs
    }
}
impl DivAssign for u128 {
    fn div_assign(&mut self, rhs: u128) {
        *self /= rhs
    }
}
impl Rem for u128 {
    type Output = u128;
    fn rem(self, rhs: u128) -> u128 {
        self % rhs
    }
}
impl RemAssign for u128 {
    fn rem_assign(&mut self, rhs: u128) {
        *self %= rhs
    }
}
impl Add for usize {
    type Output = usize;
    fn add(self, rhs: usize) -> usize {
        self + rhs
    }
}
impl AddAssign for usize {
    fn add_assign(&mut self, rhs: usize) {
        *self += rhs
    }
}
impl Sub for usize {
    type Output = usize;
    fn sub(self, rhs: usize) -> usize {
        self - rhs
    }
}
impl SubAssign for usize {
    fn sub_assign(&mut self, rhs: usize) {
        *self -= rhs
    }
}
impl Mul for usize {
    type Output = usize;
    fn mul(self, rhs: usize) -> usize {
        self * rhs
    }
}
impl MulAssign for usize {
    fn mul_assign(&mut self, rhs: usize) {
        *self *= rhs
    }
}
impl Div for usize {
    type Output = usize;
    fn div(self, rhs: usize) -> usize {
        self / rhs
    }
}
impl DivAssign for usize {
    fn div_assign(&mut self, rhs: usize) {
        *self /= rhs
    }
}
impl Rem for usize {
    type Output = usize;
    fn rem(self, rhs: usize) -> usize {
        self % rhs
    }
}
impl RemAssign for usize {
    fn rem_assign(&mut self, rhs: usize) {
        *self %= rhs
    }
}
impl Add for f32 {
    type Output = f32;
    fn add(self, rhs: f32) -> f32 {
        self + rhs
    }
}
impl AddAssign for f32 {
    fn add_assign(&mut self, rhs: f32) {
        *self += rhs
    }
}
impl Sub for f32 {
    type Output = f32;
    fn sub(self, rhs: f32) -> f32 {
        self - rhs
    }
}
impl SubAssign for f32 {
    fn sub_assign(&mut self, rhs: f32) {
        *self -= rhs
    }
}
impl Mul for f32 {
    type Output = f32;
    fn mul(self, rhs: f32) -> f32 {
        self * rhs
    }
}
impl MulAssign for f32 {
    fn mul_assign(&mut self, rhs: f32) {
        *self *= rhs
    }
}
impl Div for f32 {
    type Output = f32;
    fn div(self, rhs: f32) -> f32 {
        self / rhs
    }
}
impl DivAssign for f32 {
    fn div_assign(&mut self, rhs: f32) {
        *self /= rhs
    }
}
impl Rem for f32 {
    type Output = f32;
    fn rem(self, rhs: f32) -> f32 {
        self % rhs
    }
}
impl RemAssign for f32 {
    fn rem_assign(&mut self, rhs: f32) {
        *self %= rhs
    }
}
impl Add for f64 {
    type Output = f64;
    fn add(self, rhs: f64) -> f64 {
        self + rhs
    }
}
impl AddAssign for f64 {
    fn add_assign(&mut self, rhs: f64) {
        *self += rhs
    }
}
impl Sub for f64 {
    type Output = f64;
    fn sub(self, rhs: f64) -> f64 {
        self - rhs
    }
}
impl SubAssign for f64 {
    fn sub_assign(&mut self, rhs: f64) {
        *self -= rhs
    }
}
impl Mul for f64 {
    type Output = f64;
    fn mul(self, rhs: f64) -> f64 {
        self * rhs
    }
}
impl MulAssign for f64 {
    fn mul_assign(&mut self, rhs: f64) {
        *self *= rhs
    }
}
impl Div for f64 {
    type Output = f64;
    fn div(self, rhs: f64) -> f64 {
        self / rhs
    }
}
impl DivAssign for f64 {
    fn div_assign(&mut self, rhs: f64) {
        *self /= rhs
    }
}
impl Rem for f64 {
    type Output = f64;
    fn rem(self, rhs: f64) -> f64 {
        self % rhs
    }
}
impl RemAssign for f64 {
    fn rem_assign(&mut self, rhs: f64) {
        *self %= rhs
    }
}
impl BitAnd for i8 {
    type Output = i8;
    fn bitand(self, rhs: i8) -> i8 {
        self & rhs
    }
}
impl BitAndAssign for i8 {
    fn bitand_assign(&mut self, rhs: i8) {
        *self &= rhs
    }
}
impl BitOr for i8 {
    type Output = i8;
    fn bitor(self, rhs: i8) -> i8 {
        self | rhs
    }
}
impl BitOrAssign for i8 {
    fn bitor_assign(&mut self, rhs: i8) {
        *self |= rhs
    }
}
impl BitXor for i8 {
    type Output = i8;
    fn bitxor(self, rhs: i8) -> i8 {
        self ^ rhs
    }
}
impl BitXorAssign for i8 {
    fn bitxor_assign(&mut self, rhs: i8) {
        *self ^= rhs
    }
}
impl Shl for i8 {
    type Output = i8;
    fn shl(self, rhs: i8) -> i8 {
        self << rhs
    }
}
impl ShlAssign for i8 {
    fn shl_assign(&mut self, rhs: i8) {
        *self <<= rhs
    }
}
impl Shr for i8 {
    type Output = i8;
    fn shr(self, rhs: i8) -> i8 {
        self >> rhs
    }
}
impl ShrAssign for i8 {
    fn shr_assign(&mut self, rhs: i8) {
        *self >>= rhs
    }
}
impl BitAnd for i16 {
    type Output = i16;
    fn bitand(self, rhs: i16) -> i16 {
        self & rhs
    }
}
impl BitAndAssign for i16 {
    fn bitand_assign(&mut self, rhs: i16) {
        *self &= rhs
    }
}
impl BitOr for i16 {
    type Output = i16;
    fn bitor(self, rhs: i16) -> i16 {
        self | rhs
    }
}
impl BitOrAssign for i16 {
    fn bitor_assign(&mut self, rhs: i16) {
        *self |= rhs
    }
}
impl BitXor for i16 {
    type Output = i16;
    fn bitxor(self, rhs: i16) -> i16 {
        self ^ rhs
    }
}
impl BitXorAssign for i16 {
    fn bitxor_assign(&mut self, rhs: i16) {
        *self ^= rhs
    }
}
impl Shl for i16 {
    type Output = i16;
    fn shl(self, rhs: i16) -> i16 {
        self << rhs
    }
}
impl ShlAssign for i16 {
    fn shl_assign(&mut self, rhs: i16) {
        *self <<= rhs
    }
}
impl Shr for i16 {
    type Output = i16;
    fn shr(self, rhs: i16) -> i16 {
        self >> rhs
    }
}
impl ShrAssign for i16 {
    fn shr_assign(&mut self, rhs: i16) {
        *self >>= rhs
    }
}
impl BitAnd for i32 {
    type Output = i32;
    fn bitand(self, rhs: i32) -> i32 {
        self & rhs
    }
}
impl BitAndAssign for i32 {
    fn bitand_assign(&mut self, rhs: i32) {
        *self &= rhs
    }
}
impl BitOr for i32 {
    type Output = i32;
    fn bitor(self, rhs: i32) -> i32 {
        self | rhs
    }
}
impl BitOrAssign for i32 {
    fn bitor_assign(&mut self, rhs: i32) {
        *self |= rhs
    }
}
impl BitXor for i32 {
    type Output = i32;
    fn bitxor(self, rhs: i32) -> i32 {
        self ^ rhs
    }
}
impl BitXorAssign for i32 {
    fn bitxor_assign(&mut self, rhs: i32) {
        *self ^= rhs
    }
}
impl Shl for i32 {
    type Output = i32;
    fn shl(self, rhs: i32) -> i32 {
        self << rhs
    }
}
impl ShlAssign for i32 {
    fn shl_assign(&mut self, rhs: i32) {
        *self <<= rhs
    }
}
impl Shr for i32 {
    type Output = i32;
    fn shr(self, rhs: i32) -> i32 {
        self >> rhs
    }
}
impl ShrAssign for i32 {
    fn shr_assign(&mut self, rhs: i32) {
        *self >>= rhs
    }
}
impl BitAnd for i64 {
    type Output = i64;
    fn bitand(self, rhs: i64) -> i64 {
        self & rhs
    }
}
impl BitAndAssign for i64 {
    fn bitand_assign(&mut self, rhs: i64) {
        *self &= rhs
    }
}
impl BitOr for i64 {
    type Output = i64;
    fn bitor(self, rhs: i64) -> i64 {
        self | rhs
    }
}
impl BitOrAssign for i64 {
    fn bitor_assign(&mut self, rhs: i64) {
        *self |= rhs
    }
}
impl BitXor for i64 {
    type Output = i64;
    fn bitxor(self, rhs: i64) -> i64 {
        self ^ rhs
    }
}
impl BitXorAssign for i64 {
    fn bitxor_assign(&mut self, rhs: i64) {
        *self ^= rhs
    }
}
impl Shl for i64 {
    type Output = i64;
    fn shl(self, rhs: i64) -> i64 {
        self << rhs
    }
}
impl ShlAssign for i64 {
    fn shl_assign(&mut self, rhs: i64) {
        *self <<= rhs
    }
}
impl Shr for i64 {
    type Output = i64;
    fn shr(self, rhs: i64) -> i64 {
        self >> rhs
    }
}
impl ShrAssign for i64 {
    fn shr_assign(&mut self, rhs: i64) {
        *self >>= rhs
    }
}
impl BitAnd for i128 {
    type Output = i128;
    fn bitand(self, rhs: i128) -> i128 {
        self & rhs
    }
}
impl BitAndAssign for i128 {
    fn bitand_assign(&mut self, rhs: i128) {
        *self &= rhs
    }
}
impl BitOr for i128 {
    type Output = i128;
    fn bitor(self, rhs: i128) -> i128 {
        self | rhs
    }
}
impl BitOrAssign for i128 {
    fn bitor_assign(&mut self, rhs: i128) {
        *self |= rhs
    }
}
impl BitXor for i128 {
    type Output = i128;
    fn bitxor(self, rhs: i128) -> i128 {
        self ^ rhs
    }
}
impl BitXorAssign for i128 {
    fn bitxor_assign(&mut self, rhs: i128) {
        *self ^= rhs
    }
}
impl Shl for i128 {
    type Output = i128;
    fn shl(self, rhs: i128) -> i128 {
        self << rhs
    }
}
impl ShlAssign for i128 {
    fn shl_assign(&mut self, rhs: i128) {
        *self <<= rhs
    }
}
impl Shr for i128 {
    type Output = i128;
    fn shr(self, rhs: i128) -> i128 {
        self >> rhs
    }
}
impl ShrAssign for i128 {
    fn shr_assign(&mut self, rhs: i128) {
        *self >>= rhs
    }
}
impl BitAnd for isize {
    type Output = isize;
    fn bitand(self, rhs: isize) -> isize {
        self & rhs
    }
}
impl BitAndAssign for isize {
    fn bitand_assign(&mut self, rhs: isize) {
        *self &= rhs
    }
}
impl BitOr for isize {
    type Output = isize;
    fn bitor(self, rhs: isize) -> isize {
        self | rhs
    }
}
impl BitOrAssign for isize {
    fn bitor_assign(&mut self, rhs: isize) {
        *self |= rhs
    }
}
impl BitXor for isize {
    type Output = isize;
    fn bitxor(self, rhs: isize) -> isize {
        self ^ rhs
    }
}
impl BitXorAssign for isize {
    fn bitxor_assign(&mut self, rhs: isize) {
        *self ^= rhs
    }
}
impl Shl for isize {
    type Output = isize;
    fn shl(self, rhs: isize) -> isize {
        self << rhs
    }
}
impl ShlAssign for isize {
    fn shl_assign(&mut self, rhs: isize) {
        *self <<= rhs
    }
}
impl Shr for isize {
    type Output = isize;
    fn shr(self, rhs: isize) -> isize {
        self >> rhs
    }
}
impl ShrAssign for isize {
    fn shr_assign(&mut self, rhs: isize) {
        *self >>= rhs
    }
}
impl BitAnd for u8 {
    type Output = u8;
    fn bitand(self, rhs: u8) -> u8 {
        self & rhs
    }
}
impl BitAndAssign for u8 {
    fn bitand_assign(&mut self, rhs: u8) {
        *self &= rhs
    }
}
impl BitOr for u8 {
    type Output = u8;
    fn bitor(self, rhs: u8) -> u8 {
        self | rhs
    }
}
impl BitOrAssign for u8 {
    fn bitor_assign(&mut self, rhs: u8) {
        *self |= rhs
    }
}
impl BitXor for u8 {
    type Output = u8;
    fn bitxor(self, rhs: u8) -> u8 {
        self ^ rhs
    }
}
impl BitXorAssign for u8 {
    fn bitxor_assign(&mut self, rhs: u8) {
        *self ^= rhs
    }
}
impl Shl for u8 {
    type Output = u8;
    fn shl(self, rhs: u8) -> u8 {
        self << rhs
    }
}
impl ShlAssign for u8 {
    fn shl_assign(&mut self, rhs: u8) {
        *self <<= rhs
    }
}
impl Shr for u8 {
    type Output = u8;
    fn shr(self, rhs: u8) -> u8 {
        self >> rhs
    }
}
impl ShrAssign for u8 {
    fn shr_assign(&mut self, rhs: u8) {
        *self >>= rhs
    }
}
impl BitAnd for u16 {
    type Output = u16;
    fn bitand(self, rhs: u16) -> u16 {
        self & rhs
    }
}
impl BitAndAssign for u16 {
    fn bitand_assign(&mut self, rhs: u16) {
        *self &= rhs
    }
}
impl BitOr for u16 {
    type Output = u16;
    fn bitor(self, rhs: u16) -> u16 {
        self | rhs
    }
}
impl BitOrAssign for u16 {
    fn bitor_assign(&mut self, rhs: u16) {
        *self |= rhs
    }
}
impl BitXor for u16 {
    type Output = u16;
    fn bitxor(self, rhs: u16) -> u16 {
        self ^ rhs
    }
}
impl BitXorAssign for u16 {
    fn bitxor_assign(&mut self, rhs: u16) {
        *self ^= rhs
    }
}
impl Shl for u16 {
    type Output = u16;
    fn shl(self, rhs: u16) -> u16 {
        self << rhs
    }
}
impl ShlAssign for u16 {
    fn shl_assign(&mut self, rhs: u16) {
        *self <<= rhs
    }
}
impl Shr for u16 {
    type Output = u16;
    fn shr(self, rhs: u16) -> u16 {
        self >> rhs
    }
}
impl ShrAssign for u16 {
    fn shr_assign(&mut self, rhs: u16) {
        *self >>= rhs
    }
}
impl BitAnd for u32 {
    type Output = u32;
    fn bitand(self, rhs: u32) -> u32 {
        self & rhs
    }
}
impl BitAndAssign for u32 {
    fn bitand_assign(&mut self, rhs: u32) {
        *self &= rhs
    }
}
impl BitOr for u32 {
    type Output = u32;
    fn bitor(self, rhs: u32) -> u32 {
        self | rhs
    }
}
impl BitOrAssign for u32 {
    fn bitor_assign(&mut self, rhs: u32) {
        *self |= rhs
    }
}
impl BitXor for u32 {
    type Output = u32;
    fn bitxor(self, rhs: u32) -> u32 {
        self ^ rhs
    }
}
impl BitXorAssign for u32 {
    fn bitxor_assign(&mut self, rhs: u32) {
        *self ^= rhs
    }
}
impl Shl for u32 {
    type Output = u32;
    fn shl(self, rhs: u32) -> u32 {
        self << rhs
    }
}
impl ShlAssign for u32 {
    fn shl_assign(&mut self, rhs: u32) {
        *self <<= rhs
    }
}
impl Shr for u32 {
    type Output = u32;
    fn shr(self, rhs: u32) -> u32 {
        self >> rhs
    }
}
impl ShrAssign for u32 {
    fn shr_assign(&mut self, rhs: u32) {
        *self >>= rhs
    }
}
impl BitAnd for u64 {
    type Output = u64;
    fn bitand(self, rhs: u64) -> u64 {
        self & rhs
    }
}
impl BitAndAssign for u64 {
    fn bitand_assign(&mut self, rhs: u64) {
        *self &= rhs
    }
}
impl BitOr for u64 {
    type Output = u64;
    fn bitor(self, rhs: u64) -> u64 {
        self | rhs
    }
}
impl BitOrAssign for u64 {
    fn bitor_assign(&mut self, rhs: u64) {
        *self |= rhs
    }
}
impl BitXor for u64 {
    type Output = u64;
    fn bitxor(self, rhs: u64) -> u64 {
        self ^ rhs
    }
}
impl BitXorAssign for u64 {
    fn bitxor_assign(&mut self, rhs: u64) {
        *self ^= rhs
    }
}
impl Shl for u64 {
    type Output = u64;
    fn shl(self, rhs: u64) -> u64 {
        self << rhs
    }
}
impl ShlAssign for u64 {
    fn shl_assign(&mut self, rhs: u64) {
        *self <<= rhs
    }
}
impl Shr for u64 {
    type Output = u64;
    fn shr(self, rhs: u64) -> u64 {
        self >> rhs
    }
}
impl ShrAssign for u64 {
    fn shr_assign(&mut self, rhs: u64) {
        *self >>= rhs
    }
}
impl BitAnd for u128 {
    type Output = u128;
    fn bitand(self, rhs: u128) -> u128 {
        self & rhs
    }
}
impl BitAndAssign for u128 {
    fn bitand_assign(&mut self, rhs: u128) {
        *self &= rhs
    }
}
impl BitOr for u128 {
    type Output = u128;
    fn bitor(self, rhs: u128) -> u128 {
        self | rhs
    }
}
impl BitOrAssign for u128 {
    fn bitor_assign(&mut self, rhs: u128) {
        *self |= rhs
    }
}
impl BitXor for u128 {
    type Output = u128;
    fn bitxor(self, rhs: u128) -> u128 {
        self ^ rhs
    }
}
impl BitXorAssign for u128 {
    fn bitxor_assign(&mut self, rhs: u128) {
        *self ^= rhs
    }
}
impl Shl for u128 {
    type Output = u128;
    fn shl(self, rhs: u128) -> u128 {
        self << rhs
    }
}
impl ShlAssign for u128 {
    fn shl_assign(&mut self, rhs: u128) {
        *self <<= rhs
    }
}
impl Shr for u128 {
    type Output = u128;
    fn shr(self, rhs: u128) -> u128 {
        self >> rhs
    }
}
impl ShrAssign for u128 {
    fn shr_assign(&mut self, rhs: u128) {
        *self >>= rhs
    }
}
impl BitAnd for usize {
    type Output = usize;
    fn bitand(self, rhs: usize) -> usize {
        self & rhs
    }
}
impl BitAndAssign for usize {
    fn bitand_assign(&mut self, rhs: usize) {
        *self &= rhs
    }
}
impl BitOr for usize {
    type Output = usize;
    fn bitor(self, rhs: usize) -> usize {
        self | rhs
    }
}
impl BitOrAssign for usize {
    fn bitor_assign(&mut self, rhs: usize) {
        *self |= rhs
    }
}
impl BitXor for usize {
    type Output = usize;
    fn bitxor(self, rhs: usize) -> usize {
        self ^ rhs
    }
}
impl BitXorAssign for usize {
    fn bitxor_assign(&mut self, rhs: usize) {
        *self ^= rhs
    }
}
impl Shl for usize {
    type Output = usize;
    fn shl(self, rhs: usize) -> usize {
        self << rhs
    }
}
impl ShlAssign for usize {
    fn shl_assign(&mut self, rhs: usize) {
        *self <<= rhs
    }
}
impl Shr for usize {
    type Output = usize;
    fn shr(self, rhs: usize) -> usize {
        self >> rhs
    }
}
impl ShrAssign for usize {
    fn shr_assign(&mut self, rhs: usize) {
        *self >>= rhs
    }
}
impl BitAnd for bool {
    type Output = bool;
    fn bitand(self, rhs: bool) -> bool {
        self & rhs
    }
}
impl BitAndAssign for bool {
    fn bitand_assign(&mut self, rhs: bool) {
        *self &= rhs
    }
}
impl BitOr for bool {
    type Output = bool;
    fn bitor(self, rhs: bool) -> bool {
        self | rhs
    }
}
impl BitOrAssign for bool {
    fn bitor_assign(&mut self, rhs: bool) {
        *self |= rhs
    }
}
impl BitXor for bool {
    type Output = bool;
    fn bitxor(self, rhs: bool) -> bool {
        self ^ rhs
    }
}
impl BitXorAssign for bool {
    fn bitxor_assign(&mut self, rhs: bool) {
        *self ^= rhs
    }
}
impl Neg for i8 {
    type Output = i8;
    fn neg(self) -> i8 {
        -self
    }
}
impl Neg for i16 {
    type Output = i16;
    fn neg(self) -> i16 {
        -self
    }
}
impl Neg for i32 {
    type Output = i32;
    fn neg(self) -> i32 {
        -self
    }
}
impl Neg for i64 {
    type Output = i64;
    fn neg(self) -> i64 {
        -self
    }
}
impl Neg for i128 {
    type Output = i128;
    fn neg(self) -> i128 {
        -self
    }
}
impl Neg for isize {
    type Output = isize;
    fn neg(self) -> isize {
        -self
    }
}
impl Neg for f32 {
    type Output = f32;
    fn neg(self) -> f32 {
        -self
    }
}
impl Neg for f64 {
    type Output = f64;
    fn neg(self) -> f64 {
        -self
    }
}
impl Not for i8 {
    type Output = i8;
    fn not(self) -> i8 {
        !self
    }
}
impl Not for i16 {
    type Output = i16;
    fn not(self) -> i16 {
        !self
    }
}
impl Not for i32 {
    type Output = i32;
    fn not(self) -> i32 {
        !self
    }
}
impl Not for i64 {
    type Output = i64;
    fn not(self) -> i64 {
        !self
    }
}
impl Not for i128 {
    type Output = i128;
    fn not(self) -> i128 {
        !self
    }
}
impl Not for isize {
    type Output = isize;
    fn not(self) -> isize {
        !self
    }
}
impl Not for u8 {
    type Output = u8;
    fn not(self) -> u8 {
        !self
    }
}
impl Not for u16 {
    type Output = u16;
    fn not(self) -> u16 {
        !self
    }
}
impl Not for u32 {
    type Output = u32;
    fn not(self) -> u32 {
        !self
    }
}
impl Not for u64 {
    type Output = u64;
    fn not(self) -> u64 {
        !self
    }
}
impl Not for u128 {
    type Output = u128;
    fn not(self) -> u128 {
        !self
    }
}
impl Not for usize {
    type Output = usize;
    fn not(self) -> usize {
        !self
    }
}
impl Not for bool {
    type Output = bool;
    fn not(self) -> bool {
        !self
    }
}
impl Iterator for Range<i8> {
    type Item = i8;
    fn next(&mut self) -> Option<i8> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
impl Iterator for Range<i16> {
    type Item = i16;
    fn next(&mut self) -> Option<i16> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
impl Iterator for Range<i32> {
    type Item = i32;
    fn next(&mut self) -> Option<i32> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
impl Iterator for Range<i64> {
    type Item = i64;
    fn next(&mut self) -> Option<i64> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
impl Iterator for Range<i128> {
    type Item = i128;
    fn next(&mut self) -> Option<i128> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
impl Iterator for Range<isize> {
    type Item = isize;
    fn next(&mut self) -> Option<isize> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
impl Iterator for Range<u8> {
    type Item = u8;
    fn next(&mut self) -> Option<u8> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
impl Iterator for Range<u16> {
    type Item = u16;
    fn next(&mut self) -> Option<u16> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
impl Iterator for Range<u32> {
    type Item = u32;
    fn next(&mut self) -> Option<u32> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
impl Iterator for Range<u64> {
    type Item = u64;
    fn next(&mut self) -> Option<u64> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
impl Iterator for Range<u128> {
    type Item = u128;
    fn next(&mut self) -> Option<u128> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
impl Iterator for Range<usize> {
    type Item = usize;
    fn next(&mut self) -> Option<usize> {
        if self.start < self.end {
            let n = self.start;
            self.start = n + 1;
            Option::Some(n)
        } else {
            Option::None
        }
    }
}
// Mixed-type operator impls (op_ tests).
impl Shl<u8> for u64 {
    type Output = u64;
    fn shl(self, rhs: u8) -> u64 {
        self << rhs
    }
}
impl Shr<u32> for u64 {
    type Output = u64;
    fn shr(self, rhs: u32) -> u64 {
        self >> rhs
    }
}
impl Shl<u64> for u16 {
    type Output = u16;
    fn shl(self, rhs: u64) -> u16 {
        self << rhs
    }
}
impl ShrAssign<u8> for u32 {
    fn shr_assign(&mut self, rhs: u8) {
        *self >>= rhs;
    }
}
impl<'a> Add<&'a f64> for f64 {
    type Output = f64;
    fn add(self, rhs: &'a f64) -> f64 {
        self + *rhs
    }
}
#[lang = "structural_peq"]
pub trait StructuralPartialEq {}
impl PartialEq for str {
    fn eq(&self, other: &str) -> bool {
        false
    }
}
// ---- end of prelude ----
