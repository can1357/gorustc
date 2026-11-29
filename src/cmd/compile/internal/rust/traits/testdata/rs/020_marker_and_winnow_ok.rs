#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

#[marker] trait Mk {}
impl<T: Copy> Mk for T {}
impl<T: Clone> Mk for T {}
trait Tr {}
struct Vec<T>(*const T);
impl<T> Tr for Vec<T> {}
fn pw<T>() where Vec<T>: Tr { loop {} }
fn need_mk<T: Mk>() { loop {} }

mod check_0 {
    use super::*;
    fn c() { need_mk::<u8>(); }
}
mod check_2 {
    use super::*;
    fn c<T>() where Vec<T>: Tr { fn n<X: Tr>() {} n::<Vec<T>>(); }
}
mod check_3 {
    use super::*;
    fn c() { fn n<X: Tr>() {} n::<Vec<u8>>(); }
}
