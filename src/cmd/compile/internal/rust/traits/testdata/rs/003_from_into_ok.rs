#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait From<T>: Sized {}
trait Into<T>: Sized {}
impl<T> From<T> for T {}
impl<T, U: From<T>> Into<U> for T {}
struct A;
struct B;
impl From<A> for B {}
impl From<u8> for u32 {}
impl From<u16> for u32 {}
fn need_into<T: Into<U>, U>() { loop {} }

mod check_0 {
    use super::*;
    fn c() { need_into::<A, B>(); }
}
mod check_1 {
    use super::*;
    fn c() { need_into::<A, A>(); }
}
mod check_3 {
    use super::*;
    fn need<T: From<U>, U>() {} fn c() { need::<B, A>(); }
}
mod check_6 {
    use super::*;
    fn c() { need_into::<u8, u32>(); }
}
