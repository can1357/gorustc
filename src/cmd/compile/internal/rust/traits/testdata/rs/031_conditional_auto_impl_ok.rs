#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

struct MyArc<T: ?Sized>(*const T);
unsafe impl<T: ?Sized + Send + Sync> Send for MyArc<T> {}
struct Cell<T>(T);
impl<T> !Sync for Cell<T> {}
struct Rc<T>(*const T);
impl<T> !Send for Rc<T> {}
fn need_send<T: Send + ?Sized>() { loop {} }
fn need_sync<T: Sync + ?Sized>() { loop {} }
fn gs<T: Send + Sync>() { loop {} }

mod check_0 {
    use super::*;
    fn c() { need_send::<MyArc<u8>>(); }
}
mod check_2 {
    use super::*;
    fn c() { need_send::<MyArc<[u8]>>(); }
}
mod check_3 {
    use super::*;
    fn c() { need_send::<Cell<u8>>(); }
}
mod check_6 {
    use super::*;
    fn c() { need_send::<&'static u8>(); }
}
mod check_7 {
    use super::*;
    fn c<T: Send + Sync>() { need_send::<MyArc<(T, u8)>>(); }
}
