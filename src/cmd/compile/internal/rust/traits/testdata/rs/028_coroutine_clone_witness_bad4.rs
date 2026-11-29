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

mod check {
    use super::*;
    fn c() { need_send(#[coroutine] || { let r = Rc::<u8>(std::ptr::null()); yield 1u8; let _ = &r; }); }
}
