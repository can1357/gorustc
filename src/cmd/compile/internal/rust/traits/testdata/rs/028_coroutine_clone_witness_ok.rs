#![feature(coroutine_clone)]
#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

struct NC;
fn need_clone<T: Clone>(t: T) { loop {} }
fn need_copy<T: Copy>(t: T) { loop {} }
fn need_send<T: Send>(t: T) { loop {} }
fn need_unpin<T: Unpin>(t: T) { loop {} }
struct Rc<T>(*const T);
impl<T> !Send for Rc<T> {}

mod check_0 {
    use super::*;
    fn c() { let x = 1u8; need_copy(#[coroutine] move || { let y = x; yield 1u8; let _ = y; }); }
}
mod check_1 {
    use super::*;
    fn c() { let x = 1u8; need_clone(#[coroutine] move || { let y = x; yield 1u8; let _ = y; }); }
}
mod check_6 {
    use super::*;
    fn c() { need_unpin(#[coroutine] || { yield 1u8; }); }
}
mod check_8 {
    use super::*;
    fn y<G: Coroutine<(), Yield = Y>, Y>(_: G) -> PhantomData<Y> { PhantomData } fn c() { let _: PhantomData<u8> = y(#[coroutine] || { yield 1u8; }); }
}
