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
fn wc<T: Iter<Item = u8>, U: Iter<Item = T>>() { loop {} }
fn wc2<T>() where T: Iter, <T as Iter>::Item: Iter<Item = bool> { loop {} }

mod check_0 {
    use super::*;
    fn c<T: Iter<Item = u8>, U: Iter<Item = T>>(x: <<U as Iter>::Item as Iter>::Item) -> u8 { x }
}
mod check_1 {
    use super::*;
    fn c<T: Iter<Item = u8>, U: Iter<Item = T>>(x: <U as Iter>::Item) -> T { x }
}
mod check_2 {
    use super::*;
    fn c<T>(x: <<T as Iter>::Item as Iter>::Item) -> bool where T: Iter, <T as Iter>::Item: Iter<Item = bool> { x }
}
mod check_3 {
    use super::*;
    fn c<T: Iter<Item = u8>, U: Iter<Item = T>>() { fn n<X: Iter>() {} n::<T>(); }
}
