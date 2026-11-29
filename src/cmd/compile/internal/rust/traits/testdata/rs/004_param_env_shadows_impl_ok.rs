#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Tr { type A; }
struct S;
impl<T> Tr for T { type A = u8; }
fn with_bound<T: Tr<A = u16>>() { loop {} }
fn plain<T>() { loop {} }

mod check_0 {
    use super::*;
    fn c<T: Tr<A = u16>>() { fn n<X: Tr>() {} n::<T>(); }
}
mod check_1 {
    use super::*;
    fn c<T: Tr<A = u16>>(x: <T as Tr>::A) -> u16 { x }
}
mod check_2 {
    use super::*;
    fn c<T>(x: <T as Tr>::A) -> u8 { x }
}
mod check_3 {
    use super::*;
    fn c(x: <S as Tr>::A) -> u8 { x }
}
