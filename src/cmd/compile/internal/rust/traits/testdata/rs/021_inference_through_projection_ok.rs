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

mod check_0 {
    use super::*;
    fn item<I: Iter<Item = T>, T>(_: I) -> PhantomData<T> { PhantomData } fn c(v: VI<u8>) { let _: PhantomData<u8> = item(v); }
}
mod check_2 {
    use super::*;
    fn item<I: Iter<Item = T>, T>(_: I) -> PhantomData<T> { PhantomData } fn c(v: VI<bool>) { let _ = item(v); }
}
mod check_3 {
    use super::*;
    fn c() { let x: <VI<u16> as Iter>::Item = 0u16; }
}
