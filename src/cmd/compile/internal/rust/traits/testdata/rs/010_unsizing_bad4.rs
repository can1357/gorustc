#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

struct MyBox<T: ?Sized>(*const T);
impl<T: ?Sized + Unsize<U>, U: ?Sized> CoerceUnsized<MyBox<U>> for MyBox<T> {}
trait Tr {}
trait Super {}
trait Sub: Super {}
trait Other {}
struct S;
struct S2;
impl Tr for S {}
impl Super for S {}
impl Sub for S {}
struct Wrap<T: ?Sized> { a: u8, t: T }
#[rustc_dyn_incompatible_trait] trait NoDyn {}
impl NoDyn for S {}
fn need_unsize<T: ?Sized + Unsize<U>, U: ?Sized>() { loop {} }

mod check {
    use super::*;
    fn c(x: Box<Box<S>>) -> Box<Box<dyn Tr>> { x }
}
