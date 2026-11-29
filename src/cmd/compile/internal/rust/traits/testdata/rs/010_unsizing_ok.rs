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

mod check_0 {
    use super::*;
    fn c() { need_unsize::<[u8; 4], [u8]>(); }
}
mod check_2 {
    use super::*;
    fn c(b: Box<[u8; 4]>) -> Box<[u8]> { b }
}
mod check_3 {
    use super::*;
    fn c(x: &S) -> &dyn Tr { x }
}
mod check_5 {
    use super::*;
    fn c() { need_unsize::<S, dyn Sub + Send>(); }
}
mod check_6 {
    use super::*;
    fn c(x: &dyn Sub) -> &dyn Super { x }
}
mod check_7 {
    use super::*;
    fn c(x: &dyn Sub) -> &dyn Super { x }
}
mod check_8 {
    use super::*;
    fn c(x: &(dyn Sub + Send)) -> &dyn Sub { x }
}
mod check_11 {
    use super::*;
    fn c(x: &Wrap<[u8; 2]>) -> &Wrap<[u8]> { x }
}
mod check_12 {
    use super::*;
    fn c(x: MyBox<S>) -> MyBox<dyn Tr> { x }
}
