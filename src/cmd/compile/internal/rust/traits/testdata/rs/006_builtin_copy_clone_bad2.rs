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
#[derive(Clone, Copy)]
struct C;
fn need_copy<T: Copy>() { loop {} }
fn need_clone<T: Clone>() { loop {} }
fn gn<T>() { loop {} }
fn gen_copy<T: Copy>() { loop {} }

mod check {
    use super::*;
    fn c() { need_copy::<&'static mut C>(); }
}
