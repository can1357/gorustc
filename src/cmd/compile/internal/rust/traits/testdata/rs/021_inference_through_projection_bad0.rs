#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Iter { type Item; }
struct VI<T>(*const T);
impl<T> Iter for VI<T> { type Item = T; }
struct Other;
impl Iter for Other { type Item = u8; }

mod check {
    use super::*;
    fn want<I: Iter<Item = u8>>(_: PhantomData<I>) {} fn c() { want(PhantomData); }
}
