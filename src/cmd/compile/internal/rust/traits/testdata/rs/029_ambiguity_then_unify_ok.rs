#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Display {}
trait ToString {}
struct S;
impl Display for S {}
impl<T: Display + ?Sized> ToString for T {}
struct Vec<T>(*const T);
trait Iter { type Item; }
impl<T> Iter for Vec<T> { type Item = T; }
fn mk<T>() -> T { loop {} }
fn need_ts_ref<T: ToString>(t: &T) { loop {} }
fn item_is_u8<I: Iter<Item = u8>>(i: &I) { loop {} }

mod check_0 {
    use super::*;
    fn c() { let x = mk(); need_ts_ref(&x); let _: &S = &x; }
}
mod check_2 {
    use super::*;
    fn c() { let x = mk(); item_is_u8(&x); let _: &Vec<_> = &x; }
}
